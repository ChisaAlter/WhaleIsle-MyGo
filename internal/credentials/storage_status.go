package credentials

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"whaleisle/internal/rootio"
)

// StorageStatus contains format metadata only. It never contains credential
// values and does not decrypt the envelope or test the OS key's availability.
type StorageStatus struct {
	Mode              string
	Backend           string
	SupportedPlatform bool
	Error             string
}

const storageStatusCacheTTL = 5 * time.Second

type storageStatusCacheEntry struct {
	status    StorageStatus
	updatedAt time.Time
}

type storageStatusInflight struct {
	callbacks []func(StorageStatus)
}

var readStorageFile = os.ReadFile

var storageStatusCache struct {
	mu        sync.Mutex
	entries   map[string]storageStatusCacheEntry
	inflight  map[string]*storageStatusInflight
	keyGen    map[string]uint64
	globalGen uint64
}

func storageStatusCacheKey(dir string) string {
	return filepath.Clean(dir)
}

func defaultStorageStatus() StorageStatus {
	return StorageStatus{
		Mode:              "unknown",
		Backend:           credentialOS.backend,
		SupportedPlatform: credentialOS.supported,
	}
}

func storeStorageStatusCacheIfCurrent(dir string, s StorageStatus, expectedGlobal, expectedKey uint64, checkGen bool) {
	key := storageStatusCacheKey(dir)
	storageStatusCache.mu.Lock()
	if checkGen && (storageStatusCache.globalGen != expectedGlobal || storageStatusCache.keyGen[key] != expectedKey) {
		storageStatusCache.mu.Unlock()
		return
	}
	if storageStatusCache.entries == nil {
		storageStatusCache.entries = make(map[string]storageStatusCacheEntry)
	}
	storageStatusCache.entries[key] = storageStatusCacheEntry{
		status:    s,
		updatedAt: time.Now(),
	}
	storageStatusCache.mu.Unlock()
}

func inspectStorageUncached(dir string, root *os.Root) StorageStatus {
	s := defaultStorageStatus()
	var (
		data []byte
		err  error
	)
	if root != nil {
		var f *os.File
		f, err = rootio.OpenVerifiedExclusiveRegularLeaf(root, FileName, os.O_RDONLY, 0)
		if err == nil {
			data, err = io.ReadAll(f)
			_ = f.Close()
		}
	} else {
		data, err = readStorageFile(filepath.Join(dir, FileName))
	}
	if errors.Is(err, fs.ErrNotExist) {
		s.Mode = "missing"
		return s
	}
	if err != nil {
		s.Error = "Credential storage metadata could not be read."
		return s
	}
	kind, err := classifyDocument(data)
	if err != nil {
		s.Error = "Credential storage format is invalid or unsupported."
		return s
	}
	s.Mode = "plaintext"
	if kind == docEnvelope {
		s.Mode = "encrypted"
		var env envelope
		_ = json.Unmarshal(data, &env) // Already structurally validated above.
		if env.Version != credentialOS.version {
			s.SupportedPlatform = false
			if env.Version == KeychainEnvelopeVersion {
				s.Backend = "macOS Keychain + AES-256-GCM"
			} else {
				s.Backend = "Windows DPAPI + AES-256-GCM (safeStorage-v1)"
				if runtime.GOOS == "darwin" {
					s.Backend = "macOS Keychain + Electron safeStorage (AES-128-CBC)"
					s.SupportedPlatform = credentialOS.supported
				}
			}
		}
	}
	return s
}

// InspectStorage reads credential storage metadata synchronously from disk and
// refreshes the in-memory cache if no invalidation superseded this read.
func InspectStorage(dir string) StorageStatus {
	return InspectStorageInRoot(dir, nil)
}

// InspectStorageInRoot reads credential storage metadata strictly inside root when non-nil.
func InspectStorageInRoot(dir string, root *os.Root) StorageStatus {
	targetDir, targetRoot, err := resolveCredentialsRoot(dir, root)
	if err != nil {
		return StorageStatus{Mode: "unknown", Error: err.Error()}
	}
	key := storageStatusCacheKey(targetDir)
	storageStatusCache.mu.Lock()
	startGlobal := storageStatusCache.globalGen
	startKey := storageStatusCache.keyGen[key]
	storageStatusCache.mu.Unlock()
	s := inspectStorageUncached(targetDir, targetRoot)
	storeStorageStatusCacheIfCurrent(targetDir, s, startGlobal, startKey, true)
	return s
}

// InspectStorageCached returns the cached StorageStatus for dir without
// performing any filesystem I/O.
func InspectStorageCached(dir string) (StorageStatus, bool) {
	key := storageStatusCacheKey(dir)
	storageStatusCache.mu.Lock()
	entry, ok := storageStatusCache.entries[key]
	storageStatusCache.mu.Unlock()
	if !ok {
		return StorageStatus{}, false
	}
	return entry.status, true
}

// InspectStorageAsync returns immediately without blocking the caller on disk
// I/O. When a fresh cached entry exists (within storageStatusCacheTTL), it is
// returned directly. Otherwise the stale cached value (or a default unknown
// status) is returned immediately and a deduplicated background refresh runs
// disk inspection, updating the cache only if no InvalidateStorageStatusCache
// occurred while the read was in flight.
func InspectStorageAsync(dir string, onUpdate func(StorageStatus)) StorageStatus {
	targetDir, targetRoot, err := resolveCredentialsRoot(dir, nil)
	if err != nil {
		return StorageStatus{Mode: "unknown", Error: err.Error()}
	}
	key := storageStatusCacheKey(targetDir)
	now := time.Now()
	storageStatusCache.mu.Lock()
	entry, ok := storageStatusCache.entries[key]
	if ok && now.Sub(entry.updatedAt) < storageStatusCacheTTL {
		storageStatusCache.mu.Unlock()
		return entry.status
	}
	current := defaultStorageStatus()
	if ok {
		current = entry.status
	}
	if storageStatusCache.inflight == nil {
		storageStatusCache.inflight = make(map[string]*storageStatusInflight)
	}
	req, running := storageStatusCache.inflight[key]
	if !running {
		req = &storageStatusInflight{}
		storageStatusCache.inflight[key] = req
	}
	if onUpdate != nil {
		req.callbacks = append(req.callbacks, onUpdate)
	}
	startGlobal := storageStatusCache.globalGen
	startKey := storageStatusCache.keyGen[key]
	storageStatusCache.mu.Unlock()

	if !running {
		go func() {
			fresh := inspectStorageUncached(targetDir, targetRoot)
			storageStatusCache.mu.Lock()
			if storageStatusCache.globalGen == startGlobal && storageStatusCache.keyGen[key] == startKey {
				if storageStatusCache.entries == nil {
					storageStatusCache.entries = make(map[string]storageStatusCacheEntry)
				}
				storageStatusCache.entries[key] = storageStatusCacheEntry{
					status:    fresh,
					updatedAt: time.Now(),
				}
			}
			callbacks := req.callbacks
			if storageStatusCache.inflight[key] == req {
				delete(storageStatusCache.inflight, key)
			}
			storageStatusCache.mu.Unlock()
			for _, cb := range callbacks {
				if cb != nil {
					cb(fresh)
				}
			}
		}()
	}
	return current
}

// PrefetchStorageStatus warms the storage status cache on a background
// goroutine so the first About-page render hits cache with zero I/O.
func PrefetchStorageStatus(dir string) {
	_ = InspectStorageAsync(dir, nil)
}

// InvalidateStorageStatusCache clears cached metadata for dir (or all dirs when
// dir is empty) and advances the invalidation generation so an in-flight read
// started earlier cannot repopulate stale metadata.
func InvalidateStorageStatusCache(dir string) {
	storageStatusCache.mu.Lock()
	if dir == "" {
		storageStatusCache.globalGen++
		storageStatusCache.entries = nil
		storageStatusCache.inflight = nil
	} else {
		key := storageStatusCacheKey(dir)
		if storageStatusCache.keyGen == nil {
			storageStatusCache.keyGen = make(map[string]uint64)
		}
		storageStatusCache.keyGen[key]++
		delete(storageStatusCache.entries, key)
		delete(storageStatusCache.inflight, key)
	}
	storageStatusCache.mu.Unlock()
}

// StorageStatusProbe owns the asynchronous credential storage inspection
// lifecycle for a UI surface so view code reads prepared snapshots without
// spawning goroutines in the build path.
type StorageStatusProbe struct {
	mu      sync.Mutex
	started bool
	loading bool
	loaded  bool
	seq     uint64
	status  StorageStatus
}

// State returns the latest probe state without blocking on disk I/O.
func (p *StorageStatusProbe) State() (started, loading, loaded bool, status StorageStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	status = p.status
	if status.Mode == "" {
		status = defaultStorageStatus()
	}
	return p.started, p.loading, p.loaded, status
}

// Start runs read off the caller thread, guarding against overlapping stale
// completions via a monotonic sequence number, and invokes onDone once updated.
func (p *StorageStatusProbe) Start(read func() StorageStatus, onDone func()) {
	if p == nil || read == nil {
		return
	}
	p.mu.Lock()
	p.started = true
	p.loading = true
	p.seq++
	seq := p.seq
	p.mu.Unlock()
	go func() {
		result := read()
		p.mu.Lock()
		if p.seq == seq {
			p.status = result
			p.loaded = true
			p.loading = false
		}
		p.mu.Unlock()
		if onDone != nil {
			onDone()
		}
	}()
}
