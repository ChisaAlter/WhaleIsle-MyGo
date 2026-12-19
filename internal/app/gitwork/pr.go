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
	c.mu.Lock()
	refreshFn := c.refreshPRFn
	c.mu.Unlock()
	if refreshFn == nil {
		refreshFn = desktopgit.PRStatusReport
	}
	go func() {
		if !c.allowsLocal(root) {
			c.FinishPRRefresh("", desktopgit.PRReport{}, time.Time{})
			c.invalidateWindow()
			return
		}
		rep := refreshFn(parentCtx, root)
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

// PRReviewSnapshot returns a copy of the active inline PR review state.
func (c *Controller) PRReviewSnapshot() PRReviewSnapshot {
	if c == nil {
		return PRReviewSnapshot{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return clonePRReviewSnapshot(c.prReview)
}

func clonePRReviewSnapshot(s PRReviewSnapshot) PRReviewSnapshot {
	if len(s.Checks) > 0 {
		s.Checks = append([]PRReviewCheck(nil), s.Checks...)
	}
	return s
}

// ClosePRReview exits inline PR review mode and cancels any in-flight gh
// subprocesses so stale results cannot pollute the next workspace or view.
func (c *Controller) ClosePRReview() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.prReviewGen++
	c.prChecksGen++
	c.prActionGen++
	cancelReview := c.prReviewCancel
	cancelChecks := c.prChecksCancel
	cancelAction := c.prActionCancel
	c.prReviewCancel = nil
	c.prChecksCancel = nil
	c.prActionCancel = nil
	wasActive := c.prReview.Active
	c.prReview = PRReviewSnapshot{}
	c.publishLocked()
	c.mu.Unlock()

	if cancelReview != nil {
		cancelReview()
	}
	if cancelChecks != nil {
		cancelChecks()
	}
	if cancelAction != nil {
		cancelAction()
	}
	if wasActive {
		c.invalidateWindow()
	}
}

func (c *Controller) findPRInfoLocked(root string, number int) (desktopgit.PRInfo, bool) {
	if c.prRoot != root {
		return desktopgit.PRInfo{}, false
	}
	if c.prReport.Current != nil && c.prReport.Current.Number == number {
		return *c.prReport.Current, true
	}
	for _, list := range [][]desktopgit.PRInfo{c.prReport.NeedsReview, c.prReport.CreatedBy, c.prReport.Recent} {
		for _, item := range list {
			if item.Number == number {
				return item, true
			}
		}
	}
	return desktopgit.PRInfo{}, false
}

// OpenPRReview opens PR number in the right-pane diff workbench, loading
// metadata, unified diff, and CI checks asynchronously under generation guards.
func (c *Controller) OpenPRReview(root string, number int) {
	if c == nil || number <= 0 {
		return
	}
	root = strings.TrimSpace(root)
	if !c.allowsLocal(root) {
		return
	}
	parentCtx := c.lifecycleContext()
	reviewCtx, cancelReview := context.WithCancel(parentCtx)
	checksCtx, cancelChecks := context.WithCancel(parentCtx)

	c.mu.Lock()
	prevReviewCancel := c.prReviewCancel
	prevChecksCancel := c.prChecksCancel
	c.prReviewGen++
	c.prChecksGen++
	reviewGen := c.prReviewGen
	checksGen := c.prChecksGen
	c.prReviewCancel = cancelReview
	c.prChecksCancel = cancelChecks

	seed := PRReviewSnapshot{
		Active:        true,
		Root:          root,
		Number:        number,
		CheckSummary:  desktopgit.PRChecksNone,
		DiffLoading:   true,
		ChecksLoading: true,
	}
	if info, ok := c.findPRInfoLocked(root, number); ok {
		seed.Title = info.Title
		seed.Body = info.Body
		seed.URL = info.URL
		seed.State = info.State
		seed.IsDraft = info.IsDraft
		seed.ReviewDecision = info.ReviewDecision
		seed.Mergeable = info.Mergeable
		seed.HeadRefName = info.HeadRefName
		seed.BaseRefName = info.BaseRefName
		seed.UpdatedAt = info.UpdatedAt
		seed.CheckSummary = info.CheckSummary()
	}
	c.prReview = seed
	detailFn := c.fetchPRDetailFn
	diffFn := c.fetchPRDiffFn
	checksFn := c.fetchPRChecksFn
	c.publishLocked()
	c.mu.Unlock()

	if prevReviewCancel != nil {
		prevReviewCancel()
	}
	if prevChecksCancel != nil {
		prevChecksCancel()
	}
	c.invalidateWindow()

	if detailFn == nil {
		detailFn = desktopgit.FetchPRDetail
	}
	if diffFn == nil {
		diffFn = desktopgit.FetchPRDiff
	}
	if checksFn == nil {
		checksFn = desktopgit.FetchPRChecks
	}

	// Fetch PR metadata detail (including body and verified host/repo) and
	// unified diff concurrently; cancel reviewCtx only after both complete.
	go func() {
		defer cancelReview()
		detailDone := make(chan struct{})
		go func() {
			defer close(detailDone)
			if !c.allowsLocal(root) {
				return
			}
			st := detailFn(reviewCtx, root, number)
			if !c.allowsLocal(root) {
				return
			}
			c.mu.Lock()
			if c.prReviewGen != reviewGen || !c.prReview.Active || c.prReview.Root != root || c.prReview.Number != number {
				c.mu.Unlock()
				return
			}
			if st.OK && st.Info != nil {
				info := *st.Info
				c.prReview.Title = info.Title
				c.prReview.Body = info.Body
				c.prReview.URL = st.URL
				c.prReview.Host = st.Host
				c.prReview.Repository = st.Repository
				c.prReview.State = info.State
				c.prReview.IsDraft = info.IsDraft
				c.prReview.ReviewDecision = info.ReviewDecision
				c.prReview.Mergeable = info.Mergeable
				c.prReview.HeadRefName = info.HeadRefName
				c.prReview.BaseRefName = info.BaseRefName
				c.prReview.UpdatedAt = info.UpdatedAt
				if !c.prReview.ChecksLoaded {
					c.prReview.CheckSummary = info.CheckSummary()
				}
			}
			c.publishLocked()
			c.mu.Unlock()
			c.updateWindow(nil, nil)
		}()

		if c.allowsLocal(root) {
			res := diffFn(reviewCtx, root, number)
			if c.allowsLocal(root) {
				c.mu.Lock()
				if c.prReviewGen == reviewGen && c.prReview.Active && c.prReview.Root == root && c.prReview.Number == number {
					c.prReview.DiffLoading = false
					if res.OK {
						c.prReview.Patch = res.Patch
						c.prReview.PatchTruncated = res.Truncated
						c.prReview.DiffErr = ""
					} else {
						c.prReview.Patch = ""
						c.prReview.PatchTruncated = false
						c.prReview.DiffErr = errcopy.SentenceText(res.Err)
					}
					c.publishLocked()
				}
				c.mu.Unlock()
				c.updateWindow(nil, nil)
			}
		}
		<-detailDone
	}()

	// Fetch per-check details independently.
	go func() {
		defer cancelChecks()
		c.runPRChecksLoad(checksCtx, checksGen, root, number, checksFn)
	}()
}

// LoadPRChecks refreshes per-check CI details for PR number in root.
func (c *Controller) LoadPRChecks(root string, number int) {
	if c == nil || number <= 0 {
		return
	}
	root = strings.TrimSpace(root)
	if !c.allowsLocal(root) {
		return
	}
	parentCtx := c.lifecycleContext()
	checksCtx, cancelChecks := context.WithCancel(parentCtx)

	c.mu.Lock()
	prevChecksCancel := c.prChecksCancel
	c.prChecksGen++
	checksGen := c.prChecksGen
	c.prChecksCancel = cancelChecks
	if c.prReview.Active && c.prReview.Root == root && c.prReview.Number == number {
		c.prReview.ChecksLoading = true
		c.prReview.ChecksErr = ""
	}
	checksFn := c.fetchPRChecksFn
	c.publishLocked()
	c.mu.Unlock()

	if prevChecksCancel != nil {
		prevChecksCancel()
	}
	c.invalidateWindow()

	if checksFn == nil {
		checksFn = desktopgit.FetchPRChecks
	}
	go func() {
		defer cancelChecks()
		c.runPRChecksLoad(checksCtx, checksGen, root, number, checksFn)
	}()
}

func (c *Controller) runPRChecksLoad(ctx context.Context, gen uint64, root string, number int, checksFn func(context.Context, string, int) desktopgit.PRChecksResult) {
	if !c.allowsLocal(root) {
		return
	}
	res := checksFn(ctx, root, number)
	if !c.allowsLocal(root) {
		return
	}
	c.mu.Lock()
	if c.prChecksGen != gen || !c.prReview.Active || c.prReview.Root != root || c.prReview.Number != number {
		c.mu.Unlock()
		return
	}
	c.prReview.ChecksLoading = false
	if res.OK {
		items := make([]PRReviewCheck, 0, len(res.Checks))
		for _, ch := range res.Checks {
			items = append(items, PRReviewCheck{
				Name:     ch.Name,
				State:    ch.State,
				Bucket:   ch.Bucket,
				Link:     ch.Link,
				Workflow: ch.Workflow,
			})
		}
		c.prReview.Checks = items
		c.prReview.CheckSummary = res.Summary
		c.prReview.ChecksLoaded = true
		c.prReview.ChecksErr = ""
		if res.Host != "" {
			c.prReview.Host = res.Host
		}
		if res.Repository != "" {
			c.prReview.Repository = res.Repository
		}
	} else {
		c.prReview.ChecksErr = errcopy.SentenceText(res.Err)
	}
	c.publishLocked()
	c.mu.Unlock()
	c.updateWindow(nil, nil)
}

// MarkPRReady marks draft pull request number as ready for review via `gh pr ready`.
func (c *Controller) MarkPRReady(root string, number int) {
	if c == nil || number <= 0 {
		return
	}
	root = strings.TrimSpace(root)
	if !c.allowsLocal(root) {
		return
	}
	parentCtx := c.lifecycleContext()
	actionCtx, cancelAction := context.WithTimeout(parentCtx, desktopgit.DefaultPRTimeout)

	c.mu.Lock()
	if c.prReview.ActionBusy {
		c.mu.Unlock()
		cancelAction()
		return
	}
	prevActionCancel := c.prActionCancel
	c.prActionGen++
	actionGen := c.prActionGen
	c.prActionCancel = cancelAction
	c.prReview.ActionBusy = true
	c.prReview.ActionErr = ""
	readyFn := c.markPRReadyFn
	c.publishLocked()
	c.mu.Unlock()

	if prevActionCancel != nil {
		prevActionCancel()
	}
	c.invalidateWindow()

	if readyFn == nil {
		readyFn = desktopgit.MarkPRReady
	}
	go func() {
		defer cancelAction()
		if !c.allowsLocal(root) {
			c.clearPRActionBusy(actionGen)
			return
		}
		st := readyFn(actionCtx, root, number)
		if !c.allowsLocal(root) {
			c.clearPRActionBusy(actionGen)
			return
		}
		var msg string
		ok := st.OK
		if ok {
			msg = i18n.Pick(fmt.Sprintf("已将 #%d 转为可审阅", number), fmt.Sprintf("Marked #%d ready for review", number))
		} else {
			msg = errcopy.SentenceText(st.Err)
		}
		c.mu.Lock()
		if c.prActionGen == actionGen {
			c.prReview.ActionBusy = false
			if ok {
				c.prReview.ActionErr = ""
				if c.prReview.Active && c.prReview.Root == root && c.prReview.Number == number {
					c.prReview.IsDraft = false
				}
				if c.prRoot == root && c.prReport.Current != nil && c.prReport.Current.Number == number {
					updated := *c.prReport.Current
					updated.IsDraft = false
					c.prReport.Current = &updated
				}
				c.prAt = time.Time{}
			} else {
				c.prReview.ActionErr = msg
			}
			c.msg = msg
			c.publishLocked()
		}
		c.mu.Unlock()

		c.setLastAction(msg)
		if ok {
			c.RefreshPR(root, true)
		}
		c.updateWindow(nil, nil)
	}()
}

// EditPR updates the title and body of pull request number via `gh pr edit`.
func (c *Controller) EditPR(root string, number int, title, body string) {
	if c == nil || number <= 0 {
		return
	}
	root = strings.TrimSpace(root)
	if !c.allowsLocal(root) {
		return
	}
	title = strings.TrimSpace(title)
	if title == "" || strings.ContainsAny(title, "\r\n") {
		msg := i18n.Pick("请输入单行 PR 标题。", "Enter a single-line PR title.")
		c.mu.Lock()
		c.prReview.ActionErr = msg
		c.msg = msg
		c.publishLocked()
		c.mu.Unlock()
		c.invalidateWindow()
		return
	}
	parentCtx := c.lifecycleContext()
	actionCtx, cancelAction := context.WithTimeout(parentCtx, desktopgit.DefaultPRTimeout)

	c.mu.Lock()
	if c.prReview.ActionBusy {
		c.mu.Unlock()
		cancelAction()
		return
	}
	prevActionCancel := c.prActionCancel
	c.prActionGen++
	actionGen := c.prActionGen
	c.prActionCancel = cancelAction
	c.prReview.ActionBusy = true
	c.prReview.ActionErr = ""
	editFn := c.editPRFn
	c.publishLocked()
	c.mu.Unlock()

	if prevActionCancel != nil {
		prevActionCancel()
	}
	c.invalidateWindow()

	if editFn == nil {
		editFn = desktopgit.EditPR
	}
	go func() {
		defer cancelAction()
		if !c.allowsLocal(root) {
			c.clearPRActionBusy(actionGen)
			return
		}
		st := editFn(actionCtx, root, number, title, body)
		if !c.allowsLocal(root) {
			c.clearPRActionBusy(actionGen)
			return
		}
		var msg string
		ok := st.OK
		if ok {
			msg = i18n.Pick(fmt.Sprintf("已更新 PR #%d", number), fmt.Sprintf("Updated PR #%d", number))
		} else {
			msg = errcopy.SentenceText(st.Err)
		}
		c.mu.Lock()
		if c.prActionGen == actionGen {
			c.prReview.ActionBusy = false
			if ok {
				c.prReview.ActionErr = ""
				if c.prReview.Active && c.prReview.Root == root && c.prReview.Number == number {
					c.prReview.Title = title
					c.prReview.Body = body
				}
				c.prAt = time.Time{}
			} else {
				c.prReview.ActionErr = msg
			}
			c.msg = msg
			c.publishLocked()
		}
		c.mu.Unlock()

		c.setLastAction(msg)
		if ok {
			c.RefreshPR(root, true)
		}
		c.updateWindow(nil, nil)
	}()
}

func (c *Controller) clearPRActionBusy(gen uint64) {
	c.mu.Lock()
	if c.prActionGen == gen {
		c.prReview.ActionBusy = false
		c.publishLocked()
	}
	c.mu.Unlock()
	c.invalidateWindow()
}

// OpenPRURL opens a verified PR URL in the external browser on the main thread.
func (c *Controller) OpenPRURL(root, rawURL, host, repo string) {
	if c == nil || !c.allowsLocal(strings.TrimSpace(root)) {
		return
	}
	if !desktopgit.ValidPullRequestURLForHost(rawURL, host, repo) {
		msg := i18n.Pick("PR 地址与当前仓库不匹配。", "The PR URL does not match this repository.")
		c.mu.Lock()
		c.prReview.ActionErr = msg
		c.msg = msg
		c.publishLocked()
		c.mu.Unlock()
		c.invalidateWindow()
		return
	}
	c.openVerifiedExternalURL(root, rawURL)
}

// OpenPRCheckURL opens a verified CI check URL in the external browser on the main thread.
func (c *Controller) OpenPRCheckURL(root, rawURL, host, repo string) {
	if c == nil || !c.allowsLocal(strings.TrimSpace(root)) {
		return
	}
	if !desktopgit.ValidPRCheckURLForHost(rawURL, host, repo) {
		msg := i18n.Pick("检查链接与当前仓库主机不匹配。", "The check link does not match this repository host.")
		c.mu.Lock()
		c.prReview.ActionErr = msg
		c.msg = msg
		c.publishLocked()
		c.mu.Unlock()
		c.invalidateWindow()
		return
	}
	c.openVerifiedExternalURL(root, rawURL)
}

func (c *Controller) openVerifiedExternalURL(root, rawURL string) {
	var openErr error
	openOnMain := func() {
		if c.allowsLocal(root) && c.deps.OpenExternal != nil {
			openErr = c.deps.OpenExternal(rawURL)
		}
	}
	if c.deps.RunOnMain != nil {
		c.deps.RunOnMain(openOnMain)
	} else {
		openOnMain()
	}
	if openErr != nil {
		msg := errcopy.Sentence(openErr)
		c.mu.Lock()
		c.prReview.ActionErr = msg
		c.msg = msg
		c.publishLocked()
		c.mu.Unlock()
		c.invalidateWindow()
	}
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
