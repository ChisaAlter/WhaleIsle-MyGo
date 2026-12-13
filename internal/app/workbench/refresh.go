package workbench

import (
	"sync"
	"time"
)

// DefaultStoreRefreshCoalesceWindow is the default frame coalescing window for
// high-frequency store/SSE refresh notifications.
const DefaultStoreRefreshCoalesceWindow = 16 * time.Millisecond

// StoreRefreshCoalescer batches high-frequency store/SSE notifications into at
// most one UI flush per window while flushing leading-edge and terminal/urgent
// transitions immediately.
type StoreRefreshCoalescer struct {
	mu        sync.Mutex
	window    time.Duration
	now       func() time.Time
	onFlush   func()
	lastFlush time.Time
	pending   bool
	timer     *time.Timer
	closed    bool
}

// NewStoreRefreshCoalescer constructs a coalescer with the given window and
// flush callback.
func NewStoreRefreshCoalescer(window time.Duration, onFlush func()) *StoreRefreshCoalescer {
	if window <= 0 {
		window = DefaultStoreRefreshCoalesceWindow
	}
	return &StoreRefreshCoalescer{
		window:  window,
		now:     time.Now,
		onFlush: onFlush,
	}
}

// SetNow overrides the clock function for deterministic tests.
func (c *StoreRefreshCoalescer) SetNow(now func() time.Time) {
	if c == nil || now == nil {
		return
	}
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

// Notify schedules a coalesced flush. When urgent is true (e.g., terminal
// stream completion, error, or interactive approval), or when at least window
// has elapsed since the previous flush, Notify flushes immediately.
func (c *StoreRefreshCoalescer) Notify(urgent bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	now := c.now()
	elapsed := time.Duration(0)
	hasPrev := !c.lastFlush.IsZero()
	if hasPrev {
		elapsed = now.Sub(c.lastFlush)
	}
	if urgent || !hasPrev || elapsed >= c.window {
		if c.timer != nil {
			c.timer.Stop()
			c.timer = nil
		}
		c.pending = false
		c.lastFlush = now
		fn := c.onFlush
		c.mu.Unlock()
		if fn != nil {
			fn()
		}
		return
	}
	c.pending = true
	if c.timer == nil {
		delay := c.window - elapsed
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		c.timer = time.AfterFunc(delay, c.flushFromTimer)
	}
	c.mu.Unlock()
}

func (c *StoreRefreshCoalescer) flushFromTimer() {
	c.mu.Lock()
	if c.closed {
		c.timer = nil
		c.pending = false
		c.mu.Unlock()
		return
	}
	c.timer = nil
	if !c.pending {
		c.mu.Unlock()
		return
	}
	c.pending = false
	c.lastFlush = c.now()
	fn := c.onFlush
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Close cancels any scheduled flush timer and suppresses future notifications.
func (c *StoreRefreshCoalescer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.pending = false
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()
}

// StoreRefreshDispatcher coordinates quiet (RunOnMain) and redraw (win.Update)
// store refreshes so an already-pending quiet refresh never drops a subsequent
// redraw-worthy transition (e.g. a startup error or handoff completion).
type StoreRefreshDispatcher struct {
	mu           sync.Mutex
	queuedQuiet  bool
	queuedRedraw bool
}

// Dispatch queues either a quiet maintenance pass or a full redraw pass without
// dropping redraw-worthy transitions behind an already-queued quiet pass.
func (d *StoreRefreshDispatcher) Dispatch(needsRedraw bool, scheduleQuiet, scheduleRedraw func()) {
	d.mu.Lock()
	if needsRedraw {
		if d.queuedRedraw {
			d.mu.Unlock()
			return
		}
		d.queuedRedraw = true
		d.mu.Unlock()
		if scheduleRedraw != nil {
			scheduleRedraw()
		}
		return
	}
	if d.queuedQuiet || d.queuedRedraw {
		d.mu.Unlock()
		return
	}
	d.queuedQuiet = true
	d.mu.Unlock()
	if scheduleQuiet != nil {
		scheduleQuiet()
	}
}

// DispatchAsyncQuiet schedules a quiet maintenance callback asynchronously
// (typically invoking mygo.RunOnMain off the coalescer callback goroutine) or
// a redraw callback synchronously.
func (d *StoreRefreshDispatcher) DispatchAsyncQuiet(needsRedraw bool, runQuiet, scheduleRedraw func()) {
	d.Dispatch(needsRedraw, func() {
		if runQuiet != nil {
			go runQuiet()
		}
	}, scheduleRedraw)
}

// BeginWork clears the in-flight queue flag when the scheduled work begins.
func (d *StoreRefreshDispatcher) BeginWork(fromRedraw bool) {
	d.mu.Lock()
	if fromRedraw {
		d.queuedRedraw = false
	} else {
		d.queuedQuiet = false
	}
	d.mu.Unlock()
}
