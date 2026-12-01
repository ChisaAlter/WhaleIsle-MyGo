package openui

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"whaleisle/internal/errcopy"
)

const panelDefaultDebounce = 25 * time.Millisecond

type panelOp struct {
	Source string          `json:"source"`
	Order  [3]float64      `json:"order"`
	Append bool            `json:"append"`
	Spec   json.RawMessage `json:"spec"`
}

type panelDurable struct {
	Snapshot   json.RawMessage
	Base       json.RawMessage
	Barrier    *[3]float64
	Operations []panelOp
	Collapsed  bool
	Generation uint64
}

type panelDisk struct {
	Snapshot  json.RawMessage `json:"snapshot"`
	Barrier   *[3]float64     `json:"barrier"`
	Collapsed bool            `json:"collapsed"`
	Version   int             `json:"version"`
}

type panelPersistWaiter struct {
	seq  uint64
	done chan error
}

// PanelView is an immutable snapshot of one conversation's Whale UI panel state
// suitable for lock-free UI rendering.
type PanelView struct {
	Path       string
	Snapshot   json.RawMessage
	Collapsed  bool
	Err        string
	Generation uint64
	Loading    bool
	Retired    bool
}

// PanelState owns the in-memory fold, asynchronous disk load, debounced serial
// persistence, deduplication, and error rollback for one conversation's panel.
type PanelState struct {
	mu                   sync.Mutex
	path                 string
	snapshot             json.RawMessage
	base                 json.RawMessage
	barrier              *[3]float64
	operations           []panelOp
	collapsed            bool
	version              int
	err                  string
	generation           uint64
	lastUsed             time.Time
	retired              bool
	loading              bool
	loadDone             chan struct{}
	durable              panelDurable
	persistSeq           uint64
	persistedSeq         uint64
	lastMarshaled        []byte
	lastWriteSucceeded   bool
	persistWorkerStarted bool
	persistWake          chan struct{}
	flushWake            chan struct{}
	persistWaiters       []panelPersistWaiter
	debounce             time.Duration
	onInvalidate         func()
	persistWrites        uint64
	writeFile            func(path string, raw []byte) error
	readFile             func(path string) ([]byte, error)
}

// PanelCache retains up to 64 recently used PanelState instances keyed by disk
// path; persisted panels are never removed from disk on cache eviction.
type PanelCache struct {
	mu     sync.Mutex
	values map[string]*PanelState
}

// DefaultPanels is the process-wide Whale UI panel store cache.
var DefaultPanels = NewPanelCache()

var (
	panelIOHooksMu   sync.RWMutex
	panelReadFileFn  = os.ReadFile
	panelWriteFileFn = WritePanelFile
)

// NewPanelCache creates an empty panel cache.
func NewPanelCache() *PanelCache {
	return &PanelCache{values: map[string]*PanelState{}}
}

// SetPanelIOHooks overrides the default disk read/write functions (for tests)
// and returns a restore function. Passing nil keeps the current hook.
func SetPanelIOHooks(readFn func(string) ([]byte, error), writeFn func(string, []byte) error) func() {
	panelIOHooksMu.Lock()
	prevRead, prevWrite := panelReadFileFn, panelWriteFileFn
	if readFn != nil {
		panelReadFileFn = readFn
	}
	if writeFn != nil {
		panelWriteFileFn = writeFn
	}
	panelIOHooksMu.Unlock()
	return func() {
		panelIOHooksMu.Lock()
		panelReadFileFn, panelWriteFileFn = prevRead, prevWrite
		panelIOHooksMu.Unlock()
	}
}

func currentPanelReadFileFn() func(string) ([]byte, error) {
	panelIOHooksMu.RLock()
	fn := panelReadFileFn
	panelIOHooksMu.RUnlock()
	return fn
}

func currentPanelWriteFileFn() func(string, []byte) error {
	panelIOHooksMu.RLock()
	fn := panelWriteFileFn
	panelIOHooksMu.RUnlock()
	return fn
}

// Reset clears all cached in-memory panels (for tests).
func (c *PanelCache) Reset() {
	c.mu.Lock()
	c.values = map[string]*PanelState{}
	c.mu.Unlock()
}

// Delete removes one path from the in-memory cache (for reload tests).
func (c *PanelCache) Delete(path string) {
	c.mu.Lock()
	delete(c.values, path)
	c.mu.Unlock()
}

// Get returns the cached PanelState for (root, scope, sessionID), starting an
// off-UI initial disk load on cache miss.
func (c *PanelCache) Get(root, scope, sessionID string, invalidate func()) *PanelState {
	if sessionID == "" {
		return nil
	}
	if scope == "" {
		scope = "local"
	}
	id := Identity(scope, sessionID, "panel", 0)
	key := filepath.Join(root, "whale-ui-panels-v2", id+".json")
	c.mu.Lock()
	if c.values == nil {
		c.values = map[string]*PanelState{}
	}
	if p := c.values[key]; p != nil {
		p.mu.Lock()
		p.lastUsed = time.Now()
		if invalidate != nil {
			p.onInvalidate = invalidate
		}
		p.mu.Unlock()
		c.mu.Unlock()
		return p
	}
	// Cache only idle state; persisted panels are never removed from disk.
	if len(c.values) >= 64 {
		var oldest string
		var at time.Time
		for k, v := range c.values {
			v.mu.Lock()
			used := v.lastUsed
			v.mu.Unlock()
			if oldest == "" || used.Before(at) {
				oldest = k
				at = used
			}
		}
		stale := c.values[oldest]
		stale.mu.Lock()
		stale.retired = true
		stale.generation++
		stale.mu.Unlock()
		delete(c.values, oldest)
	}
	p := &PanelState{
		version:      2,
		generation:   1,
		path:         key,
		lastUsed:     time.Now(),
		loading:      true,
		loadDone:     make(chan struct{}),
		persistWake:  make(chan struct{}, 1),
		flushWake:    make(chan struct{}, 1),
		debounce:     panelDefaultDebounce,
		onInvalidate: invalidate,
		durable:      panelDurable{Generation: 1},
	}
	c.values[key] = p
	c.mu.Unlock()

	go p.runInitialLoad()
	return p
}

// Path returns the panel's disk storage path.
func (p *PanelState) Path() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.path
}

// SetPath overrides the panel's persistence path (for failure rollback tests).
func (p *PanelState) SetPath(path string) {
	p.mu.Lock()
	p.path = path
	p.mu.Unlock()
}

// SetDebounce overrides the persistence debounce interval (for tests).
func (p *PanelState) SetDebounce(d time.Duration) {
	p.mu.Lock()
	p.debounce = d
	p.mu.Unlock()
}

// SetWriteFile overrides the write function for this panel (for tests).
func (p *PanelState) SetWriteFile(fn func(path string, raw []byte) error) {
	p.mu.Lock()
	p.writeFile = fn
	p.mu.Unlock()
}

// PersistIdle reports whether all scheduled writes have settled and the persist
// worker is idle.
func (p *PanelState) PersistIdle() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.persistedSeq == p.persistSeq && !p.persistWorkerStarted
}

// View returns an immutable snapshot of the panel's current state.
func (p *PanelState) View() PanelView {
	if p == nil {
		return PanelView{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return PanelView{
		Path:       p.path,
		Snapshot:   cloneRawJSON(p.snapshot),
		Collapsed:  p.collapsed,
		Err:        p.err,
		Generation: p.generation,
		Loading:    p.loading,
		Retired:    p.retired,
	}
}

// GenerationMatches reports whether p is still at generation.
func (p *PanelState) GenerationMatches(generation uint64) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation == generation
}

// WaitLoaded waits for the initial asynchronous disk load to complete.
func (p *PanelState) WaitLoaded() {
	if p != nil && p.loadDone != nil {
		<-p.loadDone
	}
}

func cloneRawJSON(src json.RawMessage) json.RawMessage {
	if src == nil {
		return nil
	}
	return append(json.RawMessage(nil), src...)
}

func cloneBarrier(b *[3]float64) *[3]float64 {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

func clonePanelOps(ops []panelOp) []panelOp {
	if len(ops) == 0 {
		return nil
	}
	out := make([]panelOp, len(ops))
	for i, op := range ops {
		out[i] = panelOp{
			Source: op.Source,
			Order:  op.Order,
			Append: op.Append,
			Spec:   cloneRawJSON(op.Spec),
		}
	}
	return out
}

func (p *PanelState) runInitialLoad() {
	p.mu.Lock()
	path := p.path
	readFn := p.readFile
	p.mu.Unlock()
	if readFn == nil {
		readFn = currentPanelReadFileFn()
	}

	raw, err := readFn(path)

	p.mu.Lock()
	var inv func()
	// Apply initial disk state only if no newer in-memory mutation arrived while loading.
	if p.persistSeq == 0 && !p.retired {
		if err == nil {
			var loaded panelDisk
			if len(raw) > MaxProgramBytes*2 || json.Unmarshal(raw, &loaded) != nil || loaded.Version != 2 || (len(loaded.Snapshot) > 0 && string(loaded.Snapshot) != "null" && !validPanelSpec(loaded.Snapshot)) {
				p.snapshot = nil
				p.barrier = nil
				p.err = "Saved Whale UI panel is invalid"
			} else {
				p.snapshot = cloneRawJSON(loaded.Snapshot)
				p.barrier = cloneBarrier(loaded.Barrier)
				p.collapsed = loaded.Collapsed
				p.lastMarshaled, _ = json.Marshal(loaded)
				p.lastWriteSucceeded = true
			}
			p.base = cloneRawJSON(p.snapshot)
		} else if !os.IsNotExist(err) {
			p.err = errcopy.Sentence(err)
		}
		p.durable = panelDurable{
			Snapshot:   cloneRawJSON(p.snapshot),
			Base:       cloneRawJSON(p.base),
			Barrier:    cloneBarrier(p.barrier),
			Collapsed:  p.collapsed,
			Generation: p.generation,
		}
	}
	p.loading = false
	close(p.loadDone)
	inv = p.onInvalidate
	p.mu.Unlock()

	if inv != nil {
		inv()
	}
}

func orderCmp(a, b [3]float64) int {
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func validPanelSpec(raw json.RawMessage) bool {
	var s struct {
		Items []json.RawMessage `json:"items"`
	}
	return len(raw) <= MaxProgramBytes && json.Unmarshal(raw, &s) == nil && s.Items != nil
}

func mergePanel(a, b json.RawMessage) (json.RawMessage, error) {
	if len(a) == 0 || string(a) == "null" {
		return append(json.RawMessage(nil), b...), nil
	}
	var left, right map[string]json.RawMessage
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return nil, errors.New("invalid panel spec")
	}
	var x, y []json.RawMessage
	_ = json.Unmarshal(left["items"], &x)
	_ = json.Unmarshal(right["items"], &y)
	// Match desktop tab append: same labelled tabs receive additional children.
	var lt, rt struct {
		Type string                       `json:"type"`
		Tabs []map[string]json.RawMessage `json:"tabs"`
	}
	tabs := len(x) == 1 && len(y) == 1 && json.Unmarshal(x[0], &lt) == nil && json.Unmarshal(y[0], &rt) == nil && lt.Type == "tabs" && rt.Type == "tabs"
	if tabs {
		for _, t := range rt.Tabs {
			found := false
			for _, u := range lt.Tabs {
				if string(t["label"]) == string(u["label"]) {
					var uiItems, tiItems []json.RawMessage
					_ = json.Unmarshal(u["items"], &uiItems)
					_ = json.Unmarshal(t["items"], &tiItems)
					u["items"], _ = json.Marshal(append(uiItems, tiItems...))
					found = true
					break
				}
			}
			if !found {
				lt.Tabs = append(lt.Tabs, t)
			}
		}
		x[0], _ = json.Marshal(lt)
	} else {
		x = append(x, y...)
	}
	left["items"], _ = json.Marshal(x)
	if _, ok := left["title"]; !ok {
		if title, ok := right["title"]; ok {
			left["title"] = title
		}
	}
	return json.Marshal(left)
}

func (p *PanelState) marshalDiskLocked() ([]byte, error) {
	diskBarrier := p.barrier
	if len(p.operations) > 0 {
		v := p.operations[len(p.operations)-1].Order
		diskBarrier = &v
	}
	disk := panelDisk{
		Snapshot:  p.snapshot,
		Barrier:   diskBarrier,
		Collapsed: p.collapsed,
		Version:   p.version,
	}
	return json.Marshal(disk)
}

// WritePanelFile atomically writes raw panel JSON to path via temp file,
// fsync, and rename.
func WritePanelFile(path string, raw []byte) error {
	if path == "" {
		return errors.New("panel storage unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".panel-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if err = file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err = file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (p *PanelState) ensureChannelsLocked() {
	if p.persistWake == nil {
		p.persistWake = make(chan struct{}, 1)
	}
	if p.flushWake == nil {
		p.flushWake = make(chan struct{}, 1)
	}
}

func notifyNonBlocking(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (p *PanelState) schedulePersistLocked() {
	p.ensureChannelsLocked()
	p.persistSeq++
	if !p.persistWorkerStarted {
		p.persistWorkerStarted = true
		go p.runPersistWorker()
	}
	notifyNonBlocking(p.persistWake)
}

func (p *PanelState) resolveWaitersLocked(upTo uint64, err error) {
	kept := p.persistWaiters[:0]
	for _, w := range p.persistWaiters {
		if w.seq <= upTo {
			w.done <- err
		} else {
			kept = append(kept, w)
		}
	}
	p.persistWaiters = kept
}

func (p *PanelState) snapshotDurableLocked() panelDurable {
	return panelDurable{
		Snapshot:   cloneRawJSON(p.snapshot),
		Base:       cloneRawJSON(p.base),
		Barrier:    cloneBarrier(p.barrier),
		Operations: clonePanelOps(p.operations),
		Collapsed:  p.collapsed,
		Generation: p.generation,
	}
}

func (p *PanelState) restoreDurableLocked() {
	p.snapshot = cloneRawJSON(p.durable.Snapshot)
	p.base = cloneRawJSON(p.durable.Base)
	p.barrier = cloneBarrier(p.durable.Barrier)
	p.operations = clonePanelOps(p.durable.Operations)
	p.collapsed = p.durable.Collapsed
	if !p.retired {
		p.generation = p.durable.Generation
	}
}

func (p *PanelState) runPersistWorker() {
	for {
		p.mu.Lock()
		if p.persistSeq == p.persistedSeq && len(p.persistWaiters) == 0 {
			p.persistWorkerStarted = false
			p.mu.Unlock()
			return
		}
		debounce := p.debounce
		flushing := len(p.persistWaiters) > 0
		p.ensureChannelsLocked()
		wakeCh := p.persistWake
		flushCh := p.flushWake
		p.mu.Unlock()

		if debounce > 0 && !flushing {
			deadline := time.Now().Add(debounce * 4)
			timer := time.NewTimer(debounce)
		debounceWait:
			for {
				select {
				case <-timer.C:
					break debounceWait
				case <-flushCh:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					break debounceWait
				case <-wakeCh:
					rem := time.Until(deadline)
					if rem <= 0 {
						if !timer.Stop() {
							select {
							case <-timer.C:
							default:
							}
						}
						break debounceWait
					}
					wait := debounce
					if rem < wait {
						wait = rem
					}
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(wait)
				}
			}
		}

		// Drain any coalesced wake signals before reading the latest state.
	drainWake:
		for {
			select {
			case <-wakeCh:
			case <-flushCh:
			default:
				break drainWake
			}
		}

		p.mu.Lock()
		if p.persistSeq == p.persistedSeq {
			p.resolveWaitersLocked(p.persistedSeq, nil)
			p.mu.Unlock()
			continue
		}
		targetSeq := p.persistSeq
		path := p.path
		writeFn := p.writeFile
		if writeFn == nil {
			writeFn = currentPanelWriteFileFn()
		}
		raw, err := p.marshalDiskLocked()
		candidate := p.snapshotDurableLocked()
		if err == nil && p.lastWriteSucceeded && bytes.Equal(raw, p.lastMarshaled) {
			p.persistedSeq = targetSeq
			p.durable = candidate
			p.err = ""
			p.resolveWaitersLocked(targetSeq, nil)
			p.mu.Unlock()
			continue
		}
		p.mu.Unlock()

		if err == nil {
			err = writeFn(path, raw)
		}

		p.mu.Lock()
		p.persistWrites++
		p.persistedSeq = targetSeq
		var inv func()
		if err == nil {
			p.lastMarshaled = raw
			p.lastWriteSucceeded = true
			p.durable = candidate
			if p.persistSeq == targetSeq {
				p.err = ""
			}
		} else {
			if p.persistSeq == targetSeq {
				p.restoreDurableLocked()
				p.err = errcopy.Sentence(err)
				inv = p.onInvalidate
			}
		}
		p.resolveWaitersLocked(targetSeq, err)
		p.mu.Unlock()

		if inv != nil {
			inv()
		}
	}
}

// Flush immediately runs pending debounced writes and returns the persist result.
func (p *PanelState) Flush() error {
	if p == nil {
		return nil
	}
	p.WaitLoaded()
	p.mu.Lock()
	if p.persistSeq == p.persistedSeq {
		p.mu.Unlock()
		return nil
	}
	p.ensureChannelsLocked()
	ch := make(chan error, 1)
	p.persistWaiters = append(p.persistWaiters, panelPersistWaiter{seq: p.persistSeq, done: ch})
	if !p.persistWorkerStarted {
		p.persistWorkerStarted = true
		go p.runPersistWorker()
	}
	notifyNonBlocking(p.flushWake)
	notifyNonBlocking(p.persistWake)
	p.mu.Unlock()
	return <-ch
}

// Publish folds one panel operation at (source, order) and schedules
// asynchronous persistence.
func (p *PanelState) Publish(source string, order [3]float64, raw json.RawMessage) error {
	op, err := ValidatePanelOperation(raw)
	if err != nil {
		return err
	}
	if source == "" || order[0] < 0 || order[1] < 0 || order[2] < 0 {
		return errors.New("panel source has no conversation position")
	}
	p.WaitLoaded()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retired {
		return errors.New("Whale UI panel cache owner retired")
	}
	for _, old := range p.operations {
		if old.Source == source && old.Append == op.Append && orderCmp(old.Order, order) == 0 && string(old.Spec) == string(op.Spec) {
			return nil
		}
	}
	if p.barrier != nil && orderCmp(order, *p.barrier) <= 0 {
		return nil
	}
	ops := make([]panelOp, 0, len(p.operations)+1)
	for _, old := range p.operations {
		if old.Source != source {
			ops = append(ops, old)
		}
	}
	ops = append(ops, panelOp{source, order, op.Append, op.Spec})
	sort.SliceStable(ops, func(i, j int) bool {
		c := orderCmp(ops[i].Order, ops[j].Order)
		return c < 0 || c == 0 && ops[i].Source < ops[j].Source
	})
	snapshot := p.base
	for _, item := range ops {
		if item.Append {
			snapshot, err = mergePanel(snapshot, item.Spec)
			if err != nil {
				return err
			}
		} else {
			snapshot = item.Spec
		}
	}
	if !validPanelSpec(snapshot) || len("root = Col([Genui("+string(snapshot)+")])") > MaxProgramBytes {
		return errors.New("merged Whale UI panel exceeds source budget")
	}
	p.snapshot = snapshot
	p.operations = ops
	p.generation++
	p.err = ""
	p.schedulePersistLocked()
	return nil
}

// Current reports whether p has visible uncollapsed panel content.
func (p *PanelState) Current() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.retired && !p.collapsed && len(p.snapshot) > 0 && string(p.snapshot) != "null"
}

// Clear removes the panel content and advances the replay barrier.
func (p *PanelState) Clear() error {
	p.WaitLoaded()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.operations) > 0 {
		v := p.operations[len(p.operations)-1].Order
		p.barrier = &v
	}
	p.snapshot = nil
	p.base = nil
	p.operations = nil
	p.generation++
	p.err = ""
	p.schedulePersistLocked()
	return nil
}

// ToggleCollapsed flips the panel's collapsed state and schedules persistence.
func (p *PanelState) ToggleCollapsed() {
	p.mu.Lock()
	p.collapsed = !p.collapsed
	p.generation++
	p.err = ""
	p.schedulePersistLocked()
	p.mu.Unlock()
}
