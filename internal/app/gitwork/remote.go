package gitwork

import (
	"context"
	"fmt"
	"strings"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/i18n"
)

// Fetch runs `git fetch` in root under single-flight remote tracking.
func (c *Controller) Fetch(root string) {
	c.RunRemote("fetch", root, func(ctx context.Context) (string, error) {
		return desktopgit.FetchContext(ctx, root)
	}, i18n.T(i18n.KeyGitFetchOK), i18n.T(i18n.KeyGitActionFailed))
}

// Pull runs `git pull` in root under single-flight remote tracking.
func (c *Controller) Pull(root string) {
	c.RunRemote("pull", root, func(ctx context.Context) (string, error) {
		return desktopgit.PullContext(ctx, root)
	}, i18n.T(i18n.KeyGitPullOK), i18n.T(i18n.KeyGitActionFailed))
}

// Push opens the in-app push destination review before pushing root.
func (c *Controller) Push(root string) {
	c.ReviewPush(root)
}

// ReviewPush prepares a push plan for root and opens the in-app confirmation
// modal bound to the verified branch and remote destination.
func (c *Controller) ReviewPush(root string) {
	if !c.allowsLocal(strings.TrimSpace(root)) {
		return
	}
	plan, err := desktopgit.PreparePush(root)
	if err != nil {
		c.mu.Lock()
		c.msg = errcopy.Sentence(err)
		c.publishLocked()
		c.mu.Unlock()
		c.updateWindow(nil, nil)
		return
	}
	message := fmt.Sprintf("%s → %s/%s\n%s", plan.Branch, plan.Remote, plan.Target, plan.URL)
	message += "\n\n" + i18n.T(i18n.KeyCmdPushReviewCommitted)
	if plan.DefaultBranch {
		message += "\n" + i18n.T(i18n.KeyCmdPushReviewDefaultBranch)
	}
	if c.deps.AskConfirm == nil {
		return
	}
	c.deps.AskConfirm(ConfirmRequest{
		Title:        i18n.T(i18n.KeyCmdConfirmPushDestination),
		Body:         message,
		ConfirmLabel: i18n.T(i18n.KeyCmdConfirmPush),
		CancelLabel:  i18n.T(i18n.KeyCmdCancel),
		Run: func() {
			c.RunRemote("push", root, func(ctx context.Context) (string, error) {
				return desktopgit.PushReviewedContext(ctx, root, plan)
			}, i18n.T(i18n.KeyGitPushOK), i18n.T(i18n.KeyGitActionFailed))
		},
	})
}

// RunRemote executes a single-flight Git remote or PR command off the UI thread
// with progress reporting, status-line formatting, and refresh invalidation.
func (c *Controller) RunRemote(action, root string, run func(context.Context) (string, error), okLabel, failLabel string) {
	if c == nil {
		return
	}
	root = strings.TrimSpace(root)
	if !c.allowsLocal(root) || run == nil {
		return
	}
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return
	}
	c.busy = true
	c.msg = ""
	progress := desktopgit.NewProgress(root, action+"…", c.invalidateWindow)
	c.progress = progress
	c.publishLocked()
	c.mu.Unlock()

	go func() {
		if !c.allowsLocal(root) {
			c.mu.Lock()
			c.busy = false
			if c.progress == progress {
				c.progress = nil
			}
			c.publishLocked()
			c.mu.Unlock()
			c.invalidateWindow()
			return
		}
		ctx, cancel := context.WithTimeout(desktopgit.WithProgress(context.Background(), progress), desktopgit.DefaultCommandTimeout)
		defer cancel()
		out, err := run(ctx)
		msg := StatusLine(okLabel, failLabel, out, err)
		if err != nil {
			progress.RecordFailureDetails(out, err)
		}
		progress.Finish(msg, err != nil)
		c.CancelRefresh()
		current := c.allowsLocal(root)
		c.mu.Lock()
		c.busy = false
		c.checkedAt = time.Time{}
		if current {
			c.msg = msg
		} else if c.progress == progress {
			c.progress = nil
		}
		c.publishLocked()
		c.mu.Unlock()
		if current {
			c.setLastAction(msg)
		}
		c.updateWindow(nil, nil)
	}()
}
