package media

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	// DefaultChatImageCacheEntries is the default entry bound for ChatBitmapCache.
	DefaultChatImageCacheEntries = 32
	// DefaultChatImageCacheBytes is the default decoded-byte bound for ChatBitmapCache.
	DefaultChatImageCacheBytes = 192 << 20
	// DefaultLocalImagePathCacheEntries is the default entry bound for LocalImagePathCache.
	DefaultLocalImagePathCacheEntries = 256
)

// ParseLocalImageCandidate checks whether raw could address a local image file
// (plain path or localhost/empty-host file:// URI) and returns the normalized
// candidate path together with whether it contains percent-escapes.
func ParseLocalImageCandidate(raw string) (candidate string, hasPercent bool, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, false
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "data:image/") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return "", false, false
	}
	if strings.HasPrefix(lower, "file:") {
		u, err := url.Parse(raw)
		if err != nil || u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return "", false, false
		}
		p := u.Path
		if strings.HasPrefix(p, "/") && len(p) >= 3 && p[2] == ':' {
			// file:///C:/...
			p = p[1:]
		}
		raw = filepath.FromSlash(p)
	}
	return raw, strings.Contains(raw, "%"), true
}

type localPathEntry struct {
	raw      string
	resolved string // empty records missing, directory, or non-local path
}

type pathLoadFlight struct {
	done        chan struct{}
	invalidates []func()
}

// LocalImagePathCache caches local file existence checks (including negative
// misses) behind a bounded LRU and singleflight off-UI stat workers.
type LocalImagePathCache struct {
	mu         sync.Mutex
	maxEntries int
	entries    []localPathEntry
	inFlight   map[string]*pathLoadFlight
	statFn     func(string) (os.FileInfo, error)
}

// NewLocalImagePathCache constructs a LocalImagePathCache bounded to maxEntries
// (defaulting to DefaultLocalImagePathCacheEntries when <= 0).
func NewLocalImagePathCache(maxEntries int) *LocalImagePathCache {
	if maxEntries <= 0 {
		maxEntries = DefaultLocalImagePathCacheEntries
	}
	return &LocalImagePathCache{maxEntries: maxEntries}
}

// MaxEntries returns the configured LRU capacity.
func (c *LocalImagePathCache) MaxEntries() int {
	if c == nil || c.maxEntries <= 0 {
		return DefaultLocalImagePathCacheEntries
	}
	return c.maxEntries
}

// Reset clears cached entries and detaches any in-flight lookups (for tests).
func (c *LocalImagePathCache) Reset() {
	c.mu.Lock()
	c.entries = nil
	c.inFlight = nil
	c.mu.Unlock()
}

// Len returns the number of currently cached path entries.
func (c *LocalImagePathCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// SetStatFn overrides the stat function used for cache misses (for tests) and
// returns a function that restores the previous hook.
func (c *LocalImagePathCache) SetStatFn(fn func(string) (os.FileInfo, error)) func() {
	c.mu.Lock()
	prev := c.statFn
	c.statFn = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.statFn = prev
		c.mu.Unlock()
	}
}

func (c *LocalImagePathCache) currentStatFn() func(string) (os.FileInfo, error) {
	c.mu.Lock()
	fn := c.statFn
	c.mu.Unlock()
	if fn != nil {
		return fn
	}
	return os.Stat
}

func (c *LocalImagePathCache) statPath(raw string) string {
	candidate, hasPercent, ok := ParseLocalImageCandidate(raw)
	if !ok {
		return ""
	}
	statFn := c.currentStatFn()
	st, err := statFn(candidate)
	if err != nil && hasPercent {
		// Markdown percent escapes are decoded only after trying the literal
		// local filename, so an actual '%20' in a file name keeps its identity.
		if decoded, decodeErr := url.PathUnescape(candidate); decodeErr == nil && decoded != candidate {
			candidate = decoded
			st, err = statFn(candidate)
		}
	}
	if err != nil || st.IsDir() {
		return ""
	}
	return candidate
}

func (c *LocalImagePathCache) storeLocked(raw, resolved string) {
	capEntries := c.MaxEntries()
	for i, e := range c.entries {
		if e.raw == raw {
			c.entries[i].resolved = resolved
			if i > 0 {
				entry := c.entries[i]
				copy(c.entries[1:i+1], c.entries[:i])
				c.entries[0] = entry
			}
			return
		}
	}
	c.entries = append(c.entries, localPathEntry{})
	copy(c.entries[1:], c.entries)
	c.entries[0] = localPathEntry{raw: raw, resolved: resolved}
	for len(c.entries) > capEntries {
		last := len(c.entries) - 1
		c.entries[last] = localPathEntry{}
		c.entries = c.entries[:last]
	}
}

func (c *LocalImagePathCache) runFlight(raw string, flight *pathLoadFlight) string {
	resolved := c.statPath(raw)
	c.mu.Lock()
	if c.inFlight[raw] == flight {
		c.storeLocked(raw, resolved)
		delete(c.inFlight, raw)
	}
	close(flight.done)
	invalidates := flight.invalidates
	flight.invalidates = nil
	c.mu.Unlock()

	for _, fn := range invalidates {
		if fn != nil {
			fn()
		}
	}
	return resolved
}

// Cached checks the bounded LRU + negative cache and starts a background
// singleflight stat on misses, invoking invalidate upon completion.
func (c *LocalImagePathCache) Cached(raw string, invalidate func()) (string, bool) {
	raw = strings.TrimSpace(raw)
	if _, _, ok := ParseLocalImageCandidate(raw); !ok {
		return "", false
	}
	c.mu.Lock()
	for i, entry := range c.entries {
		if entry.raw != raw {
			continue
		}
		copy(c.entries[1:i+1], c.entries[:i])
		c.entries[0] = entry
		c.mu.Unlock()
		return entry.resolved, false
	}
	if flight := c.inFlight[raw]; flight != nil {
		if invalidate != nil && len(flight.invalidates) < 16 {
			flight.invalidates = append(flight.invalidates, invalidate)
		}
		c.mu.Unlock()
		return "", true
	}
	if c.inFlight == nil {
		c.inFlight = make(map[string]*pathLoadFlight)
	}
	flight := &pathLoadFlight{done: make(chan struct{})}
	if invalidate != nil {
		flight.invalidates = []func(){invalidate}
	}
	c.inFlight[raw] = flight
	c.mu.Unlock()

	go c.runFlight(raw, flight)
	return "", true
}

// Resolve synchronously resolves raw through the cache and shared singleflight.
func (c *LocalImagePathCache) Resolve(raw string) string {
	raw = strings.TrimSpace(raw)
	if _, _, ok := ParseLocalImageCandidate(raw); !ok {
		return ""
	}
	for {
		c.mu.Lock()
		for i, entry := range c.entries {
			if entry.raw != raw {
				continue
			}
			copy(c.entries[1:i+1], c.entries[:i])
			c.entries[0] = entry
			c.mu.Unlock()
			return entry.resolved
		}
		if flight := c.inFlight[raw]; flight != nil {
			done := flight.done
			c.mu.Unlock()
			<-done
			continue
		}
		if c.inFlight == nil {
			c.inFlight = make(map[string]*pathLoadFlight)
		}
		flight := &pathLoadFlight{done: make(chan struct{})}
		c.inFlight[raw] = flight
		c.mu.Unlock()

		return c.runFlight(raw, flight)
	}
}

type chatBitmapEntry struct {
	path  string
	bmp   *ui.Bitmap // nil records a file that could not be read or decoded
	bytes int
}

type bitmapLoadFlight struct {
	done        chan struct{}
	invalidates []func()
}

// ChatBitmapCache keeps decoded bitmaps of recently drawn local images bounded
// by count and decoded byte size, decoding off-UI via singleflight workers.
type ChatBitmapCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	entries    []chatBitmapEntry // most recently used first
	bytes      int
	inFlight   map[string]*bitmapLoadFlight
	readFileFn func(string) ([]byte, error)
}

// NewChatBitmapCache constructs a ChatBitmapCache bounded by entry count and
// decoded byte budget.
func NewChatBitmapCache(maxEntries, maxBytes int) *ChatBitmapCache {
	if maxEntries <= 0 {
		maxEntries = DefaultChatImageCacheEntries
	}
	if maxBytes <= 0 {
		maxBytes = DefaultChatImageCacheBytes
	}
	return &ChatBitmapCache{maxEntries: maxEntries, maxBytes: maxBytes}
}

// MaxEntries returns the configured entry cap.
func (c *ChatBitmapCache) MaxEntries() int {
	if c == nil || c.maxEntries <= 0 {
		return DefaultChatImageCacheEntries
	}
	return c.maxEntries
}

// Reset clears cached bitmaps, byte accounting, and detached in-flight entries.
func (c *ChatBitmapCache) Reset() {
	c.mu.Lock()
	c.entries = nil
	c.bytes = 0
	c.inFlight = nil
	c.mu.Unlock()
}

// Stats returns the current cached entry count and tracked decoded bytes.
func (c *ChatBitmapCache) Stats() (count, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}

// EntryAt returns the entry at LRU index i (0 is most recently used).
func (c *ChatBitmapCache) EntryAt(i int) (path string, bmp *ui.Bitmap, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i < 0 || i >= len(c.entries) {
		return "", nil, false
	}
	e := c.entries[i]
	return e.path, e.bmp, true
}

// SetReadFileFn overrides the file read function used for cache misses (for
// tests) and returns a function that restores the previous hook.
func (c *ChatBitmapCache) SetReadFileFn(fn func(string) ([]byte, error)) func() {
	c.mu.Lock()
	prev := c.readFileFn
	c.readFileFn = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.readFileFn = prev
		c.mu.Unlock()
	}
}

func (c *ChatBitmapCache) currentReadFileFn() func(string) ([]byte, error) {
	c.mu.Lock()
	fn := c.readFileFn
	c.mu.Unlock()
	if fn != nil {
		return fn
	}
	return os.ReadFile
}

func (c *ChatBitmapCache) decodeFile(path string) (*ui.Bitmap, int) {
	data, err := c.currentReadFileFn()(path)
	if err != nil {
		return nil, 0
	}
	decoded, err := ui.DecodeBitmap(data)
	if err != nil {
		return nil, 0
	}
	w, h := decoded.Size()
	return decoded, 4 * w * h
}

func (c *ChatBitmapCache) storeLocked(entry chatBitmapEntry) {
	capEntries := c.MaxEntries()
	capBytes := c.maxBytes
	if capBytes <= 0 {
		capBytes = DefaultChatImageCacheBytes
	}
	for i, existing := range c.entries {
		if existing.path != entry.path {
			continue
		}
		c.bytes -= existing.bytes
		copy(c.entries[1:i+1], c.entries[:i])
		c.entries[0] = entry
		c.bytes += entry.bytes
		for len(c.entries) > 1 && (len(c.entries) > capEntries || c.bytes > capBytes) {
			last := len(c.entries) - 1
			c.bytes -= c.entries[last].bytes
			c.entries[last] = chatBitmapEntry{}
			c.entries = c.entries[:last]
		}
		return
	}
	c.entries = append(c.entries, chatBitmapEntry{})
	copy(c.entries[1:], c.entries)
	c.entries[0] = entry
	c.bytes += entry.bytes
	for len(c.entries) > 1 && (len(c.entries) > capEntries || c.bytes > capBytes) {
		last := len(c.entries) - 1
		c.bytes -= c.entries[last].bytes
		c.entries[last] = chatBitmapEntry{}
		c.entries = c.entries[:last]
	}
}

func (c *ChatBitmapCache) runFlight(path string, flight *bitmapLoadFlight) *ui.Bitmap {
	bmp, size := c.decodeFile(path)
	c.mu.Lock()
	if c.inFlight[path] == flight {
		c.storeLocked(chatBitmapEntry{path: path, bmp: bmp, bytes: size})
		delete(c.inFlight, path)
	}
	close(flight.done)
	invalidates := flight.invalidates
	flight.invalidates = nil
	c.mu.Unlock()

	for _, fn := range invalidates {
		if fn != nil {
			fn()
		}
	}
	return bmp
}

// Cached returns the cached bitmap (or nil on negative cache) without doing
// disk I/O on the caller's goroutine. On cache miss it spawns a singleflight
// background decode and invokes invalidate when ready.
func (c *ChatBitmapCache) Cached(path string, invalidate func()) (*ui.Bitmap, bool) {
	if path == "" {
		return nil, false
	}
	c.mu.Lock()
	for i, entry := range c.entries {
		if entry.path != path {
			continue
		}
		// A failed read keeps its slot too, so a missing file is not statted
		// and opened again every frame; it is retried once it ages out.
		copy(c.entries[1:i+1], c.entries[:i])
		c.entries[0] = entry
		c.mu.Unlock()
		return entry.bmp, false
	}
	if flight := c.inFlight[path]; flight != nil {
		if invalidate != nil && len(flight.invalidates) < 16 {
			flight.invalidates = append(flight.invalidates, invalidate)
		}
		c.mu.Unlock()
		return nil, true
	}
	if c.inFlight == nil {
		c.inFlight = make(map[string]*bitmapLoadFlight)
	}
	flight := &bitmapLoadFlight{done: make(chan struct{})}
	if invalidate != nil {
		flight.invalidates = []func(){invalidate}
	}
	c.inFlight[path] = flight
	c.mu.Unlock()

	go c.runFlight(path, flight)
	return nil, true
}

// Load synchronously decodes or returns the cached bitmap for path.
func (c *ChatBitmapCache) Load(path string) *ui.Bitmap {
	if path == "" {
		return nil
	}
	for {
		c.mu.Lock()
		for i, entry := range c.entries {
			if entry.path != path {
				continue
			}
			copy(c.entries[1:i+1], c.entries[:i])
			c.entries[0] = entry
			c.mu.Unlock()
			return entry.bmp
		}
		if flight := c.inFlight[path]; flight != nil {
			done := flight.done
			c.mu.Unlock()
			<-done
			continue
		}
		if c.inFlight == nil {
			c.inFlight = make(map[string]*bitmapLoadFlight)
		}
		flight := &bitmapLoadFlight{done: make(chan struct{})}
		c.inFlight[path] = flight
		c.mu.Unlock()

		return c.runFlight(path, flight)
	}
}

// ReloadFetched retires any failed-decode negative entry for path before
// decoding freshly fetched bytes, allowing explicit retries to recover.
func (c *ChatBitmapCache) ReloadFetched(path string) *ui.Bitmap {
	c.mu.Lock()
	for i, entry := range c.entries {
		if entry.path == path && entry.bmp == nil {
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			break
		}
	}
	c.mu.Unlock()
	return c.Load(path)
}

// AttachmentLoad captures the settled or pending fetch result for one
// session-authorized attachment key.
type AttachmentLoad struct {
	Path string
	Err  error
}

// AttachmentLoadCache suppresses per-frame fetches and retains a failed state
// until the user explicitly retries. Replacing the fetcher resets old work.
type AttachmentLoadCache struct {
	mu      sync.Mutex
	entries map[string]*AttachmentLoad
}

// NewAttachmentLoadCache creates an empty AttachmentLoadCache.
func NewAttachmentLoadCache() *AttachmentLoadCache {
	return &AttachmentLoadCache{entries: make(map[string]*AttachmentLoad)}
}

// Reset discards all cached and in-flight attachment entries.
func (a *AttachmentLoadCache) Reset() {
	a.mu.Lock()
	a.entries = make(map[string]*AttachmentLoad)
	a.mu.Unlock()
}

// Retry removes one entry so the next Ensure triggers a fresh fetch.
func (a *AttachmentLoadCache) Retry(id string) {
	a.mu.Lock()
	delete(a.entries, id)
	a.mu.Unlock()
}

// Seed installs a pre-settled attachment entry (used by deterministic fixtures).
func (a *AttachmentLoadCache) Seed(id, path string, err error) {
	a.mu.Lock()
	if a.entries == nil {
		a.entries = make(map[string]*AttachmentLoad)
	}
	a.entries[id] = &AttachmentLoad{Path: path, Err: err}
	a.mu.Unlock()
}

// Ensure returns the current snapshot for id and starts a 30s-bounded fetch on
// a background goroutine if no entry exists yet, calling invalidate on settle.
func (a *AttachmentLoadCache) Ensure(id string, fetch func(context.Context, string) (string, error), invalidate func()) AttachmentLoad {
	a.mu.Lock()
	if state := a.entries[id]; state != nil {
		snapshot := *state
		a.mu.Unlock()
		return snapshot
	}
	if a.entries == nil {
		a.entries = make(map[string]*AttachmentLoad)
	}
	pending := &AttachmentLoad{}
	a.entries[id] = pending
	a.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		path, err := fetch(ctx, id)
		if err == nil && path == "" {
			err = fmt.Errorf("empty attachment response")
		}
		a.mu.Lock()
		current := a.entries[id] == pending
		if current {
			pending.Path, pending.Err = path, err
		}
		a.mu.Unlock()
		if current && invalidate != nil {
			invalidate()
		}
	}()
	return AttachmentLoad{}
}
