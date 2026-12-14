package gitwork

import (
	"context"
	"errors"
	"strings"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
)

type refreshRead struct {
	root   string
	cancel context.CancelFunc
}

// Refresh starts a non-blocking local repository status check for root when
// idle and stale.
func (c *Controller) Refresh(root string) bool {
	return c.RefreshWith(root, desktopgit.ReadRepositoryStatus)
}

// RefreshWith admits at most one local status read for the current root with a
// ten-second deadline. A replacement cancels the old subprocess and rejects any
// late result.
func (c *Controller) RefreshWith(root string, read func(context.Context, string) (desktopgit.RepositoryStatus, error)) bool {
	if c == nil {
		return false
	}
	root = strings.TrimSpace(root)
	if !c.allowsLocal(root) {
		root = ""
	}
	quitting := c.quitting()
	workbenchBusy := c.workbenchOperating()

	c.mu.Lock()
	if c.busy || workbenchBusy {
		if c.refresh != nil {
			c.refresh.cancel()
			c.refresh = nil
		}
		c.checkedAt = time.Time{}
		c.publishLocked()
		c.mu.Unlock()
		return false
	}
	if quitting || c.refresh != nil && c.refresh.root == root {
		c.mu.Unlock()
		return false
	}
	if root == c.checkedRoot && time.Since(c.checkedAt) < RefreshInterval {
		c.mu.Unlock()
		return false
	}
	if c.refresh != nil {
		c.refresh.cancel()
		c.refresh = nil
	}
	changed := false
	if root != c.checkedRoot {
		c.branch, c.dirty, c.repositoryStatus, c.fileStatuses = "", false, nil, nil
		changed = true
	}
	c.checkedRoot, c.checkedAt = root, time.Now()
	c.publishLocked()
	if root == "" {
		c.mu.Unlock()
		return changed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	owner := &refreshRead{root: root, cancel: cancel}
	c.refresh = owner
	c.mu.Unlock()

	go func() {
		defer cancel()
		if ctx.Err() != nil || !c.allowsLocal(root) {
			c.applyRefresh(owner, nil)
			return
		}
		status, err := read(ctx, root)
		if ctx.Err() != nil || !c.allowsLocal(root) {
			c.applyRefresh(owner, nil)
			return
		}
		var next *desktopgit.RepositoryStatus
		if err == nil {
			next = &status
		} else if errors.Is(err, desktopgit.ErrNotRepo) {
			next = &desktopgit.RepositoryStatus{}
		}
		c.applyRefresh(owner, next)
	}()
	return changed
}

func (c *Controller) applyRefresh(owner *refreshRead, next *desktopgit.RepositoryStatus) {
	if c == nil {
		return
	}
	quitting := c.quitting()
	workbenchBusy := c.workbenchOperating()

	c.mu.Lock()
	if c.refresh != owner || quitting {
		c.mu.Unlock()
		return
	}
	c.refresh = nil
	if c.busy || workbenchBusy {
		c.checkedAt = time.Time{}
		c.publishLocked()
		c.mu.Unlock()
		return
	}
	branch := ""
	if next != nil {
		branch = next.Branch
		if next.IsRepo && branch == "" {
			branch = "HEAD"
		}
	}
	dirty := next != nil && next.Dirty
	sameStatus := (c.repositoryStatus == nil && next == nil) ||
		(c.repositoryStatus != nil && next != nil && c.repositoryStatus.Equal(*next))
	statusChanged := !sameStatus || c.branch != branch || c.dirty != dirty
	c.checkedAt = time.Now()
	c.branch, c.dirty, c.repositoryStatus = branch, dirty, next
	c.fileStatuses = cloneFileStatuses(next)
	c.publishLocked()
	c.mu.Unlock()
	if statusChanged {
		c.invalidateStatus()
	}
}

// ScheduleRefresh triggers a debounced immediate local repository status check
// for root (e.g. after a file tree move, rename, create, or delete), bypassing
// the periodic RefreshInterval throttle while still enforcing allowsLocal.
func (c *Controller) ScheduleRefresh(root string) {
	c.ScheduleRefreshWith(root, MutationRefreshDebounce, desktopgit.ReadRepositoryStatus)
}

// ScheduleRefreshWith schedules a debounced status refresh using read.
func (c *Controller) ScheduleRefreshWith(root string, debounce time.Duration, read func(context.Context, string) (desktopgit.RepositoryStatus, error)) {
	if c == nil || read == nil {
		return
	}
	root = strings.TrimSpace(root)
	if !c.allowsLocal(root) || c.quitting() {
		return
	}
	c.mu.Lock()
	if c.refreshTimer != nil {
		c.refreshTimer.Stop()
		c.refreshTimer = nil
	}
	c.refreshTimerGen++
	gen := c.refreshTimerGen
	if debounce <= 0 {
		c.checkedAt = time.Time{}
		c.mu.Unlock()
		c.RefreshWith(root, read)
		return
	}
	c.refreshTimer = time.AfterFunc(debounce, func() {
		c.mu.Lock()
		if c.refreshTimerGen != gen {
			c.mu.Unlock()
			return
		}
		c.refreshTimer = nil
		c.checkedAt = time.Time{}
		c.mu.Unlock()
		if c.quitting() || !c.allowsLocal(root) {
			return
		}
		c.RefreshWith(root, read)
	})
	c.mu.Unlock()
}

// CancelRefresh cancels and detaches any in-flight repository status read.
func (c *Controller) CancelRefresh() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.refreshTimerGen++
	if c.refreshTimer != nil {
		c.refreshTimer.Stop()
		c.refreshTimer = nil
	}
	if c.refresh != nil {
		c.refresh.cancel()
		c.refresh = nil
	}
	c.mu.Unlock()
}
