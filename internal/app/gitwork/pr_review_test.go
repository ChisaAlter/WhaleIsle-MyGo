package gitwork

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
)

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestPRSummaryDraftAndCIStatus(t *testing.T) {
	rep := desktopgit.PRReport{
		OK: true,
		Current: &desktopgit.PRInfo{
			Number: 12,
			State:  "OPEN",
		},
	}
	if got := PRSummary(rep); got != "#12 OPEN" {
		t.Fatalf("plain = %q, want %q", got, "#12 OPEN")
	}

	rep.Current.IsDraft = true
	rep.Current.StatusCheckRollup = []desktopgit.PRStatusCheckRollupItem{
		{Status: "COMPLETED", Conclusion: "SUCCESS"},
	}
	if got := PRSummary(rep); got != "#12 DRAFT · CI ✓" {
		t.Fatalf("draft passing = %q", got)
	}

	rep.Current.IsDraft = false
	rep.Current.StatusCheckRollup = []desktopgit.PRStatusCheckRollupItem{
		{Status: "COMPLETED", Conclusion: "FAILURE"},
	}
	if got := PRSummary(rep); got != "#12 OPEN · CI ✗" {
		t.Fatalf("failing = %q", got)
	}

	rep.Current.StatusCheckRollup = []desktopgit.PRStatusCheckRollupItem{
		{Status: "IN_PROGRESS"},
	}
	if got := PRSummary(rep); got != "#12 OPEN · CI …" {
		t.Fatalf("pending = %q", got)
	}
}

func TestOpenPRReviewLoadsDetailDiffAndChecks(t *testing.T) {
	c := NewController(HostDeps{})
	c.fetchPRDetailFn = func(ctx context.Context, root string, number int) desktopgit.PRStatus {
		return desktopgit.PRStatus{
			OK:         true,
			URL:        "https://github.com/org/repo/pull/7",
			Host:       "github.com",
			Repository: "org/repo",
			Info: &desktopgit.PRInfo{
				Number:         7,
				Title:          "Inline review",
				Body:           "Details",
				URL:            "https://github.com/org/repo/pull/7",
				State:          "OPEN",
				IsDraft:        true,
				ReviewDecision: "REVIEW_REQUIRED",
				Mergeable:      "MERGEABLE",
				HeadRefName:    "feat/pr",
				BaseRefName:    "main",
			},
		}
	}
	c.fetchPRDiffFn = func(ctx context.Context, root string, number int) desktopgit.PRDiffResult {
		return desktopgit.PRDiffResult{OK: true, Patch: "diff --git a/a.go b/a.go\n+ok\n"}
	}
	c.fetchPRChecksFn = func(ctx context.Context, root string, number int) desktopgit.PRChecksResult {
		return desktopgit.PRChecksResult{
			OK:      true,
			Summary: desktopgit.PRChecksPassing,
			Checks: []desktopgit.PRCheck{
				{Name: "unit", State: "SUCCESS", Bucket: "pass", Link: "https://github.com/org/repo/actions/runs/1", Workflow: "CI"},
			},
		}
	}

	c.OpenPRReview("/repo", 7)
	waitUntil(t, 2*time.Second, func() bool {
		s := c.PRReviewSnapshot()
		return s.Active && !s.DiffLoading && !s.ChecksLoading && s.Body == "Details"
	}, "PR review did not finish loading")

	s := c.PRReviewSnapshot()
	if s.Number != 7 || s.Title != "Inline review" || !s.IsDraft || s.Patch == "" || len(s.Checks) != 1 || s.CheckSummary != desktopgit.PRChecksPassing {
		t.Fatalf("unexpected review snapshot: %+v", s)
	}
}

func TestOpenPRReviewDiscardsStaleGenerationAndCancelsOnClose(t *testing.T) {
	c := NewController(HostDeps{})
	firstStarted := make(chan struct{})
	firstCanceled := make(chan struct{})
	releaseFirst := make(chan struct{})

	c.fetchPRDetailFn = func(ctx context.Context, root string, number int) desktopgit.PRStatus {
		return desktopgit.PRStatus{OK: true, Info: &desktopgit.PRInfo{Number: number, Title: "PR"}}
	}
	c.fetchPRChecksFn = func(ctx context.Context, root string, number int) desktopgit.PRChecksResult {
		return desktopgit.PRChecksResult{OK: true, Summary: desktopgit.PRChecksNone}
	}
	c.fetchPRDiffFn = func(ctx context.Context, root string, number int) desktopgit.PRDiffResult {
		if number == 1 {
			close(firstStarted)
			select {
			case <-ctx.Done():
				close(firstCanceled)
			case <-releaseFirst:
			}
			return desktopgit.PRDiffResult{OK: true, Patch: "stale-patch-1"}
		}
		return desktopgit.PRDiffResult{OK: true, Patch: "fresh-patch-2"}
	}

	c.OpenPRReview("/repo", 1)
	<-firstStarted
	c.OpenPRReview("/repo", 2)

	select {
	case <-firstCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("opening PR #2 did not cancel PR #1 context")
	}
	waitUntil(t, 2*time.Second, func() bool {
		s := c.PRReviewSnapshot()
		return s.Number == 2 && !s.DiffLoading && s.Patch == "fresh-patch-2"
	}, "PR #2 did not settle cleanly")

	c.ClosePRReview()
	if s := c.PRReviewSnapshot(); s.Active || s.Patch != "" {
		t.Fatalf("ClosePRReview left active state: %+v", s)
	}
}

func TestMarkPRReadyAndEditPR(t *testing.T) {
	var refreshed atomic.Int32
	c := NewController(HostDeps{})
	c.FinishPRRefresh("/repo", desktopgit.PRReport{
		OK:      true,
		Current: &desktopgit.PRInfo{Number: 10, Title: "Old", State: "OPEN", IsDraft: true},
	}, time.Now())
	c.prReview = PRReviewSnapshot{Active: true, Root: "/repo", Number: 10, Title: "Old", Body: "OldBody", IsDraft: true}

	c.refreshPRFn = func(ctx context.Context, root string) desktopgit.PRReport {
		refreshed.Add(1)
		return desktopgit.PRReport{OK: true}
	}
	c.markPRReadyFn = func(ctx context.Context, root string, number int) desktopgit.PRStatus {
		return desktopgit.PRStatus{OK: true, Summary: "ready"}
	}
	c.editPRFn = func(ctx context.Context, root string, number int, title, body string) desktopgit.PRStatus {
		return desktopgit.PRStatus{OK: true, Summary: "updated"}
	}

	c.MarkPRReady("/repo", 10)
	waitUntil(t, 2*time.Second, func() bool {
		s := c.PRReviewSnapshot()
		return !s.ActionBusy && !s.IsDraft
	}, "MarkPRReady did not clear IsDraft")

	c.EditPR("/repo", 10, "New Title", "New Body")
	waitUntil(t, 2*time.Second, func() bool {
		s := c.PRReviewSnapshot()
		return !s.ActionBusy && s.Title == "New Title" && s.Body == "New Body"
	}, "EditPR did not update title/body")

	if refreshed.Load() < 1 {
		t.Fatalf("expected PR refresh after mutation, got %d", refreshed.Load())
	}
}

func TestPRReviewRejectsNonLocalWorkspace(t *testing.T) {
	var called atomic.Int32
	c := NewController(HostDeps{
		LocalWorkspace: func(root string) bool { return false },
	})
	c.fetchPRDiffFn = func(ctx context.Context, root string, number int) desktopgit.PRDiffResult {
		called.Add(1)
		return desktopgit.PRDiffResult{OK: true, Patch: "should-not-run"}
	}
	c.markPRReadyFn = func(ctx context.Context, root string, number int) desktopgit.PRStatus {
		called.Add(1)
		return desktopgit.PRStatus{OK: true}
	}
	c.editPRFn = func(ctx context.Context, root string, number int, title, body string) desktopgit.PRStatus {
		called.Add(1)
		return desktopgit.PRStatus{OK: true}
	}

	c.OpenPRReview("/remote", 5)
	c.LoadPRChecks("/remote", 5)
	c.MarkPRReady("/remote", 5)
	c.EditPR("/remote", 5, "T", "B")
	time.Sleep(20 * time.Millisecond)

	if called.Load() != 0 {
		t.Fatalf("non-local workspace invoked %d hooks", called.Load())
	}
	if c.PRReviewSnapshot().Active {
		t.Fatal("non-local workspace activated PR review")
	}
}
