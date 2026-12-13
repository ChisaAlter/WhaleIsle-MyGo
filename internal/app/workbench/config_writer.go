package workbench

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"whaleisle/internal/config"
	"whaleisle/internal/errcopy"
	settingsstore "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

// DefaultAsyncConfigDebounce is the default debounce window for coalescing
// high-frequency preference writes onto disk.
const DefaultAsyncConfigDebounce = 120 * time.Millisecond

type asyncConfigOp struct {
	merge bool
	fn    func(*config.Config)
}

// AsyncConfigWriter serializes high-frequency preference writes onto a single
// debounced background writer so UI clicks never block on NTFS fsync. Pending
// edits remain immediately visible to callers via Effective(store), and Flush
// drains all queued edits synchronously before exit or Host restart.
type AsyncConfigWriter struct {
	mu        sync.Mutex
	cond      *sync.Cond
	store     *config.Store
	debounce  time.Duration
	onError   func(error)
	onSettled func()

	pending     []asyncConfigOp
	inFlight    []asyncConfigOp
	timer       *time.Timer
	writing     bool
	flushQueued bool
	closed      bool
	lastErr     error
	wg          sync.WaitGroup
}

// NewAsyncConfigWriter constructs a debounced background writer for store.
func NewAsyncConfigWriter(store *config.Store, debounce time.Duration, onError func(error)) *AsyncConfigWriter {
	if debounce <= 0 {
		debounce = DefaultAsyncConfigDebounce
	}
	w := &AsyncConfigWriter{
		store:    store,
		debounce: debounce,
		onError:  onError,
	}
	w.cond = sync.NewCond(&w.mu)
	return w
}

// Store returns the underlying config store bound to this writer.
func (w *AsyncConfigWriter) Store() *config.Store {
	if w == nil {
		return nil
	}
	return w.store
}

// SetOnSettled registers a callback invoked asynchronously after a write batch
// drains.
func (w *AsyncConfigWriter) SetOnSettled(fn func()) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.onSettled = fn
	w.mu.Unlock()
}

// EnqueueUpdate schedules fn to run inside store.Update off the UI thread.
func (w *AsyncConfigWriter) EnqueueUpdate(fn func(*config.Config)) {
	w.enqueue(asyncConfigOp{merge: false, fn: fn})
}

// TryEnqueueUpdate schedules fn inside store.Update if the writer is open.
func (w *AsyncConfigWriter) TryEnqueueUpdate(fn func(*config.Config)) bool {
	return w.tryEnqueue(asyncConfigOp{merge: false, fn: fn})
}

// EnqueueMerge schedules fn to run inside store.Merge off the UI thread.
func (w *AsyncConfigWriter) EnqueueMerge(fn func(*config.Config)) {
	w.enqueue(asyncConfigOp{merge: true, fn: fn})
}

// TryEnqueueMerge schedules fn inside store.Merge if the writer is open.
func (w *AsyncConfigWriter) TryEnqueueMerge(fn func(*config.Config)) bool {
	return w.tryEnqueue(asyncConfigOp{merge: true, fn: fn})
}

func (w *AsyncConfigWriter) enqueue(op asyncConfigOp) {
	_ = w.tryEnqueue(op)
}

func (w *AsyncConfigWriter) tryEnqueue(op asyncConfigOp) bool {
	if w == nil || op.fn == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.store == nil {
		return false
	}
	w.pending = append(w.pending, op)
	if w.timer != nil {
		w.timer.Reset(w.debounce)
		return true
	}
	w.timer = time.AfterFunc(w.debounce, func() {
		go w.drain()
	})
	return true
}

// Effective returns store.Get() overlaid with any in-flight and queued
// optimistic mutations so UI frames observe the latest preference immediately.
func (w *AsyncConfigWriter) Effective(store *config.Store) config.Config {
	if store == nil {
		return config.Defaults()
	}
	cfg := store.Get()
	if w == nil {
		return cfg
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.store != store {
		return cfg
	}
	for _, op := range w.inFlight {
		op.fn(&cfg)
	}
	for _, op := range w.pending {
		op.fn(&cfg)
	}
	return cfg
}

func (w *AsyncConfigWriter) drain() {
	w.mu.Lock()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	if w.writing {
		w.mu.Unlock()
		return
	}
	w.writing = true
	w.drainLocked()
	w.writing = false
	w.cond.Broadcast()
	w.mu.Unlock()
}

// drainLocked writes queued batches sequentially while releasing w.mu across
// disk I/O so new UI clicks never stall waiting for an fsync in progress.
// REQUIRES: w.mu held and w.writing == true.
func (w *AsyncConfigWriter) drainLocked() {
	// The UI may call Flush while holding its own state lock. Never wait for
	// a window invalidation while holding this lock or the writer flag.
	if w.onSettled != nil {
		onSettled := w.onSettled
		defer func() { go onSettled() }()
	}
	for len(w.pending) > 0 {
		if w.timer != nil {
			w.timer.Stop()
			w.timer = nil
		}
		batch := w.pending
		w.pending = nil
		w.inFlight = batch
		store := w.store
		onErr := w.onError
		w.mu.Unlock()

		var batchErr error
		var retry []asyncConfigOp
		if store != nil {
			// Partition contiguous Update vs Merge ops while preserving order.
			i := 0
			for i < len(batch) {
				merge := batch[i].merge
				j := i + 1
				for j < len(batch) && batch[j].merge == merge {
					j++
				}
				slice := batch[i:j]
				apply := func(c *config.Config) {
					for _, op := range slice {
						op.fn(c)
					}
				}
				var err error
				if merge {
					err = store.Merge(apply)
				} else {
					err = store.Update(apply)
				}
				if err != nil {
					batchErr = err
					if onErr != nil {
						onErr(err)
					} else {
						log.Printf("async config save: %v", err)
					}
					retry = batch[i:]
					break
				}
				i = j
			}
		}

		w.mu.Lock()
		w.inFlight = nil
		w.lastErr = batchErr
		if batchErr != nil {
			// Preserve only the uncommitted suffix, before newer UI edits. Do
			// not spin on a full disk or retry a CAS conflict as a merge.
			w.pending = append(retry, w.pending...)
			return
		}
	}
}

// SaveStatus returns whether edits are still only applied in memory and the
// last write error retained until the pending batch succeeds.
func (w *AsyncConfigWriter) SaveStatus() (bool, error) {
	if w == nil {
		return false, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.pending) > 0 || len(w.inFlight) > 0, w.lastErr
}

// Flush synchronously persists all pending mutations and waits for any active
// background write to finish. Safe to call before quit, relaunch, or restart.
func (w *AsyncConfigWriter) Flush() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushLocked()
}

// flushLocked drains all pending mutations while w.mu is held.
func (w *AsyncConfigWriter) flushLocked() error {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	for w.writing {
		w.cond.Wait()
	}
	if len(w.pending) > 0 {
		w.writing = true
		w.drainLocked()
		w.writing = false
		w.cond.Broadcast()
	}
	return w.lastErr
}

// FlushAsync schedules a non-blocking flush of any retained writes while the
// writer remains open, coalescing duplicate triggers.
func (w *AsyncConfigWriter) FlushAsync() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed || w.store == nil || w.flushQueued {
		w.mu.Unlock()
		return
	}
	w.flushQueued = true
	w.wg.Add(1)
	w.mu.Unlock()
	go func() {
		defer w.wg.Done()
		w.mu.Lock()
		w.flushQueued = false
		if !w.closed {
			_ = w.flushLocked()
		}
		w.mu.Unlock()
	}()
}

// Close rejects further enqueues, flushes all accepted pending writes, and
// prevents further background timers.
func (w *AsyncConfigWriter) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	w.closed = true
	err := w.flushLocked()
	w.mu.Unlock()
	w.wg.Wait()
	return err
}

// DesktopConfigSaveRequest describes one asynchronous explicit desktop settings
// save off the UI thread.
type DesktopConfigSaveRequest struct {
	Writer            *AsyncConfigWriter
	Store             *config.Store
	RestartPolicy     config.RestartPreferences
	Apply             func(*config.Config)
	IsStale           func() bool
	RegisterLoginItem func(openAtLogin bool) error
	OnSaveError       func(message string)
	OnCommitted       func(cfg config.Config, loginErr error)
}

// SaveDesktopConfigAsync flushes prior queued writes, persists the explicit
// form save, checks restart-policy persistence, updates OS open-at-login
// registration, and reports completion off the UI thread.
func SaveDesktopConfigAsync(req DesktopConfigSaveRequest) {
	if req.Store == nil || req.Apply == nil {
		return
	}
	go func() {
		if req.Writer != nil {
			_ = req.Writer.Flush()
		}
		if req.IsStale != nil && req.IsStale() {
			return
		}
		if err := req.Store.Update(req.Apply); err != nil {
			if req.OnSaveError != nil {
				req.OnSaveError(errcopy.Sentence(err))
			}
			return
		}
		cfg := req.Store.Get()
		if config.RestartPreferencesFrom(cfg) != req.RestartPolicy {
			if req.OnSaveError != nil {
				req.OnSaveError(i18n.T(i18n.KeyCmdRestartPolicyNotSaved))
			}
			return
		}
		if req.IsStale != nil && req.IsStale() {
			return
		}
		var loginErr error
		if req.RegisterLoginItem != nil {
			if err := req.RegisterLoginItem(cfg.OpenAtLogin); err != nil {
				loginErr = err
				log.Println("openAtLogin:", err)
			}
		}
		if req.OnCommitted != nil {
			req.OnCommitted(cfg, loginErr)
		}
	}()
}

// HydrateViewTabsAsync reads the harness view-tabs preference once and migrates
// it into the local config store off the UI thread.
func HydrateViewTabsAsync(
	setStore *settingsstore.Store,
	hydrated *atomic.Bool,
	applyDraft func(on bool) (cfgStore *config.Store),
	migrate func(*config.Store, bool) error,
	onUpdated func(),
) {
	if setStore == nil || hydrated == nil || hydrated.Load() {
		return
	}
	on, ok := setStore.ViewTabsEnabled()
	if !ok || !hydrated.CompareAndSwap(false, true) {
		return
	}
	go func() {
		var cfgStore *config.Store
		if applyDraft != nil {
			cfgStore = applyDraft(on)
		}
		if cfgStore != nil && migrate != nil {
			if err := migrate(cfgStore, !on); err != nil {
				log.Printf("desktop: migrate view tabs setting: %v", err)
				hydrated.Store(false)
				return
			}
		}
		if onUpdated != nil {
			onUpdated()
		}
	}()
}
