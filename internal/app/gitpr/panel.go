package gitpr

import (
	"sync"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
)

// Snapshot is the frame-local view of the title-bar pull-request panel. The
// report is treated as immutable after publication by FinishRefresh.
type Snapshot struct {
	Open   bool
	Busy   bool
	Report desktopgit.PRReport
	Root   string
	At     time.Time
}

// Controller owns the pull-request panel's visibility, refresh in-flight bit,
// and cached report. It does not shell out itself; the shell adapter starts
// the git read after BeginRefresh admits it and publishes through FinishRefresh.
type Controller struct {
	mu     sync.Mutex
	open   bool
	busy   bool
	report desktopgit.PRReport
	root   string
	at     time.Time
}

func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Snapshot{Open: c.open, Busy: c.busy, Report: c.report, Root: c.root, At: c.at}
}

func (c *Controller) SetOpen(open bool) {
	c.mu.Lock()
	c.open = open
	c.mu.Unlock()
}

func (c *Controller) Close() {
	c.SetOpen(false)
}

func (c *Controller) ToggleOpen() bool {
	c.mu.Lock()
	c.open = !c.open
	open := c.open
	c.mu.Unlock()
	return open
}

// BeginRefresh admits at most one refresh. A refresh is needed when forced,
// when the workspace root changes, or when the cache reaches interval.
func (c *Controller) BeginRefresh(root string, force bool, interval time.Duration, now time.Time) bool {
	if root == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy {
		return false
	}
	stale := force || root != c.root || now.Sub(c.at) >= interval
	if !stale {
		return false
	}
	c.busy = true
	return true
}

func (c *Controller) FinishRefresh(root string, report desktopgit.PRReport, now time.Time) {
	c.mu.Lock()
	c.busy = false
	c.report = report
	c.root = root
	c.at = now
	c.mu.Unlock()
}

// Invalidate marks the cache stale without discarding the last report the UI
// may still render while the replacement is being read.
func (c *Controller) Invalidate() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}
