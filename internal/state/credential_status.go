package state

import "sync"

// CredentialStorageStatus contains format metadata only. It never contains
// credential values and does not decrypt the envelope or test OS key availability.
type CredentialStorageStatus struct {
	Mode              string
	Backend           string
	SupportedPlatform bool
	Error             string
}

var (
	defaultCredentialStatusMu sync.RWMutex
	defaultCredentialStatusFn func() CredentialStorageStatus
)

// RegisterDefaultCredentialStorageStatus registers the platform metadata
// fallback used before the first async storage probe completes.
func RegisterDefaultCredentialStorageStatus(fn func() CredentialStorageStatus) {
	defaultCredentialStatusMu.Lock()
	defaultCredentialStatusFn = fn
	defaultCredentialStatusMu.Unlock()
}

func defaultCredentialStorageStatus() CredentialStorageStatus {
	defaultCredentialStatusMu.RLock()
	fn := defaultCredentialStatusFn
	defaultCredentialStatusMu.RUnlock()
	if fn != nil {
		return fn()
	}
	return CredentialStorageStatus{Mode: "unknown"}
}

// CredentialStorageStatusProbe owns the asynchronous credential storage
// inspection lifecycle for a UI surface so view code reads prepared snapshots
// without spawning goroutines in the build path.
type CredentialStorageStatusProbe struct {
	mu      sync.Mutex
	started bool
	loading bool
	loaded  bool
	seq     uint64
	status  CredentialStorageStatus
}

// State returns the latest probe state without blocking on disk I/O.
func (p *CredentialStorageStatusProbe) State() (started, loading, loaded bool, status CredentialStorageStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	status = p.status
	if status.Mode == "" {
		status = defaultCredentialStorageStatus()
	}
	return p.started, p.loading, p.loaded, status
}

// Start runs read off the caller thread, guarding against overlapping stale
// completions via a monotonic sequence number, and invokes onDone once updated.
func (p *CredentialStorageStatusProbe) Start(read func() CredentialStorageStatus, onDone func()) {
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
		current := p.seq == seq
		if current {
			p.status = result
			p.loading = false
			p.loaded = true
		}
		p.mu.Unlock()
		if current && onDone != nil {
			onDone()
		}
	}()
}
