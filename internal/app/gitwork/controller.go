// Package gitwork owns the title-bar Git status refresh, commit-message
// generation, pull-request panel state and refresh, push review confirmation,
// and remote Git command workflows.
package gitwork

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/state"
)

const (
	// RefreshInterval throttles periodic local repository status checks for the
	// same workspace root.
	RefreshInterval = 3 * time.Second
	// PRRefreshInterval throttles periodic pull-request status checks for the
	// same workspace root.
	PRRefreshInterval = 30 * time.Second
	// CommitGenerationTimeout bounds title-bar commit message generation.
	CommitGenerationTimeout = 60 * time.Second
)

// ConfirmRequest describes an in-app confirmation modal requested by gitwork
// (for example, push destination review).
type ConfirmRequest struct {
	Title        string
	Body         string
	ConfirmLabel string
	CancelLabel  string
	Run          func()
}

// HostDeps supplies host shell capabilities to Controller without coupling
// gitwork to mygo windowing or mainState internals.
type HostDeps struct {
	LifecycleContext   func() context.Context
	Quitting           func() bool
	WorkbenchOperating func() bool
	LocalWorkspace     func(root string) bool
	CapturePRViewOwner func(root string) func() bool
	AskConfirm         func(req ConfirmRequest)
	RunOnMain          func(fn func())
	OpenExternal       func(url string) error
	SetLastAction      func(msg string)
	UpdateWindow       func(win any, fn func())
	InvalidateWindow   func()
	InvalidateStatus   func()
}

// PRSnapshot is the frame-local view of the title-bar pull-request panel. The
// report is treated as immutable after publication by FinishPRRefresh.
type PRSnapshot struct {
	Open   bool
	Busy   bool
	Report desktopgit.PRReport
	Root   string
	At     time.Time
}

// PRReviewCheck is one CI check item in an active inline PR review.
type PRReviewCheck struct {
	Name     string
	State    string
	Bucket   string
	Link     string
	Workflow string
}

// PRReviewSnapshot is the frame-local view of an active inline PR review in
// the right-pane diff workbench.
type PRReviewSnapshot struct {
	Active         bool
	Root           string
	Number         int
	Title          string
	Body           string
	URL            string
	Host           string
	Repository     string
	State          string
	IsDraft        bool
	ReviewDecision string
	Mergeable      string
	HeadRefName    string
	BaseRefName    string
	UpdatedAt      string
	CheckSummary   desktopgit.PRCheckSummary
	Checks         []PRReviewCheck
	ChecksLoaded   bool
	ChecksLoading  bool
	ChecksErr      string
	Patch          string
	PatchTruncated bool
	DiffLoading    bool
	DiffErr        string
	ActionBusy     bool
	ActionErr      string
}

// Snapshot is the frame-local view of all title-bar Git and PR state.
type Snapshot struct {
	Branch           string
	Dirty            bool
	RepositoryStatus *desktopgit.RepositoryStatus
	Msg              string
	Busy             bool
	Progress         *desktopgit.Progress
	CommitOpen       bool
	CommitDraft      string
	RawCommitDraft   string
	CheckedRoot      string
	CheckedAt        time.Time
	CommitGenerating bool
	CommitGenErr     string
	PR               PRSnapshot
	PRReview         PRReviewSnapshot
}

// Writeback captures the user-editable title-bar fields diffed at the end of a
// render frame.
type Writeback struct {
	CommitOpen  bool
	CommitDraft string
	PROpen      bool
}

// Controller owns all title-bar Git status, PR panel, commit-strip, and remote
// command state and orchestration.
//
// Lock ordering rule: mu is a strict leaf lock. Never hold mu while invoking
// HostDeps callbacks, running Git subprocesses, or calling window updates.
type Controller struct {
	deps HostDeps
	pub  state.Published[Snapshot]

	mu               sync.Mutex
	branch           string
	dirty            bool
	repositoryStatus *desktopgit.RepositoryStatus
	msg              string
	busy             bool
	progress         *desktopgit.Progress
	commitOpen       bool
	commitDraft      string
	checkedRoot      string
	checkedAt        time.Time
	refresh          *refreshRead

	prOpen         bool
	prBusy         bool
	prReport       desktopgit.PRReport
	prRoot         string
	prAt           time.Time
	prReview       PRReviewSnapshot
	prReviewGen    uint64
	prReviewCancel context.CancelFunc
	prChecksGen    uint64
	prChecksCancel context.CancelFunc
	prActionGen    uint64
	prActionCancel context.CancelFunc

	// Optional hooks for deterministic unit tests (nil in production).
	fetchPRDetailFn func(ctx context.Context, root string, number int) desktopgit.PRStatus
	fetchPRDiffFn   func(ctx context.Context, root string, number int) desktopgit.PRDiffResult
	fetchPRChecksFn func(ctx context.Context, root string, number int) desktopgit.PRChecksResult
	markPRReadyFn   func(ctx context.Context, root string, number int) desktopgit.PRStatus
	editPRFn        func(ctx context.Context, root string, number int, title, body string) desktopgit.PRStatus
	refreshPRFn     func(ctx context.Context, root string) desktopgit.PRReport

	commitGenerating bool
	commitGenErr     string
	commitGenPending *string
}

// NewController constructs a gitwork Controller backed by HostDeps.
func NewController(deps HostDeps) *Controller {
	return &Controller{deps: deps}
}

func (c *Controller) lifecycleContext() context.Context {
	if c != nil && c.deps.LifecycleContext != nil {
		if ctx := c.deps.LifecycleContext(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func (c *Controller) quitting() bool {
	return c != nil && c.deps.Quitting != nil && c.deps.Quitting()
}

// InvalidateWorkspaceScope lets an asynchronous scope read refresh the UI.
func (c *Controller) InvalidateWorkspaceScope() { c.invalidateWindow() }

func (c *Controller) allowsLocal(root string) bool {
	return c != nil && root != "" && (c.deps.LocalWorkspace == nil || c.deps.LocalWorkspace(root))
}

func (c *Controller) workbenchOperating() bool {
	return c != nil && c.deps.WorkbenchOperating != nil && c.deps.WorkbenchOperating()
}

func (c *Controller) updateWindow(win any, fn func()) {
	if c != nil && c.deps.UpdateWindow != nil {
		c.deps.UpdateWindow(win, fn)
		return
	}
	if fn != nil {
		fn()
	}
}

func (c *Controller) invalidateWindow() {
	if c != nil && c.deps.InvalidateWindow != nil {
		c.deps.InvalidateWindow()
	}
}

func (c *Controller) invalidateStatus() {
	if c != nil && c.deps.InvalidateStatus != nil {
		c.deps.InvalidateStatus()
		return
	}
	c.invalidateWindow()
}

func (c *Controller) setLastAction(msg string) {
	if c != nil && c.deps.SetLastAction != nil {
		c.deps.SetLastAction(msg)
	}
}

func (c *Controller) snapshotLocked() Snapshot {
	return Snapshot{
		Branch:           c.branch,
		Dirty:            c.dirty,
		RepositoryStatus: c.repositoryStatus,
		Msg:              c.msg,
		Busy:             c.busy,
		Progress:         c.progress,
		CommitOpen:       c.commitOpen,
		CommitDraft:      c.commitDraft,
		RawCommitDraft:   c.commitDraft,
		CheckedRoot:      c.checkedRoot,
		CheckedAt:        c.checkedAt,
		CommitGenerating: c.commitGenerating,
		CommitGenErr:     c.commitGenErr,
		PR: PRSnapshot{
			Open:   c.prOpen,
			Busy:   c.prBusy,
			Report: c.prReport,
			Root:   c.prRoot,
			At:     c.prAt,
		},
		PRReview: clonePRReviewSnapshot(c.prReview),
	}
}

func (c *Controller) publishLocked() {
	c.pub.Publish(c.snapshotLocked())
}

// Published returns the latest published Git and PR snapshot without locking.
func (c *Controller) Published() Snapshot {
	if c == nil {
		return Snapshot{}
	}
	if v := c.pub.Load(); v != nil {
		return v.Value
	}
	return Snapshot{}
}

// Snapshot returns a non-consuming copy of the current Git and PR state.
func (c *Controller) Snapshot() Snapshot {
	if c == nil {
		return Snapshot{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

// FrameSnapshot captures all Git and PR state for a single UI frame and
// consumes any pending generated commit message at most once so a worker
// finishing mid-frame cannot be overwritten by that frame's draft writeback.
func (c *Controller) FrameSnapshot() Snapshot {
	if c == nil {
		return Snapshot{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := c.snapshotLocked()
	if c.commitGenPending != nil {
		snap.CommitDraft = *c.commitGenPending
		c.commitGenPending = nil
	}
	return snap
}

// StatusCurrent reports whether status is still the latest verified repository
// status for root.
func (c *Controller) StatusCurrent(root string, status *desktopgit.RepositoryStatus) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkedRoot == root && c.repositoryStatus == status
}

// SeedStatus sets the cached repository status for root (used by deterministic
// frame and caption tests).
func (c *Controller) SeedStatus(root string, status *desktopgit.RepositoryStatus, checkedAt time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.checkedRoot = root
	c.checkedAt = checkedAt
	c.repositoryStatus = status
	if status != nil {
		c.branch = status.Branch
		if status.IsRepo && c.branch == "" {
			c.branch = "HEAD"
		}
		c.dirty = status.Dirty
	} else {
		c.branch = ""
		c.dirty = false
	}
	c.publishLocked()
	c.mu.Unlock()
}

// ClearProgress dismisses the completed or active progress strip handle.
func (c *Controller) ClearProgress() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.progress = nil
	c.publishLocked()
	c.mu.Unlock()
}

// CloseCommitStrip closes the title-bar commit strip and clears any generation
// error without discarding the user's draft.
func (c *Controller) CloseCommitStrip() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.commitOpen = false
	c.commitGenErr = ""
	c.publishLocked()
	c.mu.Unlock()
}

// SetCommitOpen sets whether the title-bar commit strip is open.
func (c *Controller) SetCommitOpen(open bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.commitOpen = open
	c.publishLocked()
	c.mu.Unlock()
}

// CommitWriteback applies only the title-bar fields modified during the frame,
// preserving untouched concurrent callback updates.
func (c *Controller) CommitWriteback(start, cur Writeback) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if cur.CommitOpen != start.CommitOpen {
		c.commitOpen = cur.CommitOpen
	}
	if cur.CommitDraft != start.CommitDraft {
		c.commitDraft = cur.CommitDraft
	}
	if cur.PROpen != start.PROpen {
		c.prOpen = cur.PROpen
	}
	c.publishLocked()
	c.mu.Unlock()
}

// StatusLine formats the git status strip's single status line. A failure names
// the cause and next step via errcopy while raw git wording stays in the log.
func StatusLine(actionOK, actionFail string, out string, err error) string {
	if err != nil {
		log.Printf("git: %s: %v", actionFail, err)
		if line := FirstLine(out); line != "" {
			log.Printf("git: %s output: %s", actionFail, line)
		}
		return errcopy.Under(actionFail, err)
	}
	if out != "" {
		return FirstLine(out)
	}
	return actionOK
}

// FirstLine returns the trimmed first line of s.
func FirstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// PRSummary formats the compact pull-request badge summary for rep, including
// draft state and CI check rollup status when available.
func PRSummary(rep desktopgit.PRReport) string {
	if rep.MissingGH {
		return ""
	}
	if rep.Current != nil {
		p := *rep.Current
		var base string
		if p.Number > 0 && p.IsDraft {
			base = fmt.Sprintf("#%d DRAFT", p.Number)
		} else if p.Number > 0 && strings.TrimSpace(p.State) != "" {
			base = fmt.Sprintf("#%d %s", p.Number, p.State)
		} else {
			base = desktopgit.FormatPRInfo(p)
		}
		if base == "" {
			return ""
		}
		switch p.CheckSummary() {
		case desktopgit.PRChecksPassing:
			return base + " · CI ✓"
		case desktopgit.PRChecksFailing:
			return base + " · CI ✗"
		case desktopgit.PRChecksPending:
			return base + " · CI …"
		default:
			return base
		}
	}
	return ""
}
