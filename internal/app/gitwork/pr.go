package gitwork

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/storelocale"
	"whaleisle/internal/ui/i18n"
)

// PRSnapshot returns the frame-local view of the pull-request panel.
func (c *Controller) PRSnapshot() PRSnapshot {
	if c == nil {
		return PRSnapshot{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return PRSnapshot{
		Open:   c.prOpen,
		Busy:   c.prBusy,
		Report: c.prReport,
		Root:   c.prRoot,
		At:     c.prAt,
	}
}

// SetPROpen sets the pull-request panel visibility.
func (c *Controller) SetPROpen(open bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.prOpen = open
	c.publishLocked()
	c.mu.Unlock()
}

// ClosePR hides the pull-request panel.
func (c *Controller) ClosePR() {
	c.SetPROpen(false)
}

// TogglePROpen toggles the pull-request panel visibility and returns the new
// open state.
func (c *Controller) TogglePROpen() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	c.prOpen = !c.prOpen
	open := c.prOpen
	c.publishLocked()
	c.mu.Unlock()
	return open
}

// BeginPRRefresh admits at most one PR status refresh. A refresh is needed when
// forced, when the workspace root changes, or when the cache reaches interval.
func (c *Controller) BeginPRRefresh(root string, force bool, interval time.Duration, now time.Time) bool {
	if c == nil || root == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prBusy {
		return false
	}
	stale := force || root != c.prRoot || now.Sub(c.prAt) >= interval
	if !stale {
		return false
	}
	c.prBusy = true
	c.publishLocked()
	return true
}

// FinishPRRefresh publishes the immutable PRReport and timestamp for root.
func (c *Controller) FinishPRRefresh(root string, report desktopgit.PRReport, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.prBusy = false
	c.prReport = report
	c.prRoot = root
	c.prAt = now
	c.publishLocked()
	c.mu.Unlock()
}

// InvalidatePR marks the PR cache stale without discarding the last report the
// UI may still render while the replacement is being read.
func (c *Controller) InvalidatePR() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.prAt = time.Time{}
	c.publishLocked()
	c.mu.Unlock()
}

// RefreshPR refreshes the pull-request status report for workspaceRoot off the
// UI thread when stale or forced.
func (c *Controller) RefreshPR(workspaceRoot string, force bool) {
	if c == nil {
		return
	}
	root := strings.TrimSpace(workspaceRoot)
	if !c.allowsLocal(root) || !c.BeginPRRefresh(root, force, PRRefreshInterval, time.Now()) {
		return
	}
	parentCtx := c.lifecycleContext()
	go func() {
		if !c.allowsLocal(root) {
			c.FinishPRRefresh("", desktopgit.PRReport{}, time.Time{})
			c.invalidateWindow()
			return
		}
		rep := desktopgit.PRStatusReport(parentCtx, root)
		if !c.allowsLocal(root) {
			c.FinishPRRefresh("", desktopgit.PRReport{}, time.Time{})
			c.invalidateWindow()
			return
		}
		c.FinishPRRefresh(root, rep, time.Now())
		c.mu.Lock()
		if rep.MissingGH {
			c.msg = i18n.T(i18n.KeyGitPRNoGH)
		} else if rep.Err != "" && !rep.OK {
			log.Printf("git: pr status: %s", rep.Err)
			c.msg = errcopy.SentenceText(rep.Err)
		}
		c.publishLocked()
		c.mu.Unlock()
		c.updateWindow(nil, nil)
	}()
}

// PRView resolves the pull-request URL for root, validates its repository host,
// and opens it externally on the main thread if the workspace owner is current.
func (c *Controller) PRView(root string) {
	if c == nil {
		return
	}
	valid := func() bool { return true }
	if c.deps.CapturePRViewOwner != nil {
		valid = c.deps.CapturePRViewOwner(root)
	}
	if valid == nil || !valid() {
		return
	}
	c.RunRemote("pr-view", root, func(ctx context.Context) (string, error) {
		if !valid() {
			return "", storelocale.Authored(i18n.Pick("工作区已更改，请重新打开 PR。", "The workspace changed. Open the PR again."))
		}
		st := desktopgit.ViewPR(ctx, root)
		if !st.OK {
			return "", errors.New(st.Err)
		}
		if !desktopgit.ValidPullRequestURLForHost(st.URL, st.Host, st.Repository) {
			return "", storelocale.Authored(i18n.Pick("PR 地址与当前仓库不匹配。", "The PR URL does not match this repository."))
		}
		openErr := storelocale.Authored(i18n.Pick("工作区已更改，请重新打开 PR。", "The workspace changed. Open the PR again."))
		openOnMain := func() {
			if valid() && c.allowsLocal(root) && c.deps.OpenExternal != nil {
				openErr = c.deps.OpenExternal(st.URL)
			}
		}
		if c.deps.RunOnMain != nil {
			c.deps.RunOnMain(openOnMain)
		} else {
			openOnMain()
		}
		if openErr != nil {
			return "", openErr
		}
		return st.Summary, nil
	}, i18n.T(i18n.KeyGitPRView), i18n.T(i18n.KeyGitActionFailed))
}

// PRCheckout checks out pull request number in root and invalidates cached
// branch and PR status.
func (c *Controller) PRCheckout(root string, number int) {
	if c == nil {
		return
	}
	c.RunRemote("pr-checkout", root, func(ctx context.Context) (string, error) {
		st := desktopgit.CheckoutPR(ctx, root, number)
		if !st.OK {
			return "", errors.New(st.Err)
		}
		c.mu.Lock()
		c.prAt = time.Time{}
		c.checkedAt = time.Time{}
		c.publishLocked()
		c.mu.Unlock()
		if st.Summary != "" {
			return st.Summary, nil
		}
		return fmt.Sprintf("#%d", number), nil
	}, i18n.T(i18n.KeyGitPRCheckoutOK), i18n.T(i18n.KeyGitActionFailed))
}
