package gitwork

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
)

func zhForTest(t *testing.T) {
	t.Helper()
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })
}

func TestPRRefreshAdmissionAndPublication(t *testing.T) {
	c := NewController(HostDeps{})
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if !c.BeginPRRefresh("/repo", false, time.Minute, now) {
		t.Fatal("first refresh was not admitted")
	}
	if c.BeginPRRefresh("/repo", true, time.Minute, now) {
		t.Fatal("concurrent refresh was admitted")
	}
	report := desktopgit.PRReport{OK: true}
	c.FinishPRRefresh("/repo", report, now)
	snap := c.PRSnapshot()
	if snap.Busy || !snap.Report.OK || snap.Root != "/repo" || !snap.At.Equal(now) {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if c.BeginPRRefresh("/repo", false, time.Minute, now.Add(time.Second)) {
		t.Fatal("fresh cache refreshed again")
	}
	if !c.BeginPRRefresh("/repo", true, time.Minute, now.Add(time.Second)) {
		t.Fatal("forced refresh was not admitted")
	}
}

func TestPRRefreshRootAndIntervalStaleness(t *testing.T) {
	c := NewController(HostDeps{})
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if !c.BeginPRRefresh("/one", false, time.Minute, now) {
		t.Fatal("initial refresh was not admitted")
	}
	c.FinishPRRefresh("/one", desktopgit.PRReport{OK: true}, now)
	if !c.BeginPRRefresh("/two", false, time.Minute, now.Add(time.Second)) {
		t.Fatal("root change did not invalidate the cache")
	}
	c.FinishPRRefresh("/two", desktopgit.PRReport{OK: true}, now.Add(time.Second))
	if !c.BeginPRRefresh("/two", false, time.Minute, now.Add(2*time.Minute)) {
		t.Fatal("expired cache did not refresh")
	}
}

func TestPROpenStateAndInvalidate(t *testing.T) {
	c := NewController(HostDeps{})
	if c.TogglePROpen() != true {
		t.Fatal("toggle did not open")
	}
	c.ClosePR()
	if c.PRSnapshot().Open {
		t.Fatal("close left panel open")
	}
	c.SetPROpen(true)
	if !c.PRSnapshot().Open {
		t.Fatal("set open was not published")
	}
	now := time.Now()
	c.BeginPRRefresh("/repo", false, time.Minute, now)
	c.FinishPRRefresh("/repo", desktopgit.PRReport{OK: true}, now)
	c.InvalidatePR()
	if c.PRSnapshot().At != (time.Time{}) {
		t.Fatal("invalidate did not clear cache timestamp")
	}
	if !c.BeginPRRefresh("/repo", false, time.Minute, now) {
		t.Fatal("invalidated cache did not refresh")
	}
}

func TestGitRefreshReturnsBeforeLocalReaderCompletes(t *testing.T) {
	c := NewController(HostDeps{})
	started, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	defer c.CancelRefresh()
	defer unblock.Do(func() { close(release) })
	reader := func(ctx context.Context, root string) (desktopgit.RepositoryStatus, error) {
		close(started)
		select {
		case <-release:
			return desktopgit.RepositoryStatus{IsRepo: true, Branch: "main", Dirty: true}, nil
		case <-ctx.Done():
			return desktopgit.RepositoryStatus{}, ctx.Err()
		}
	}
	go func() { c.RefreshWith("owned-root", reader); close(returned) }()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("frame blocked on the Git reader")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background reader did not start")
	}
	c.mu.Lock()
	owner := c.refresh
	if c.branch != "" || c.repositoryStatus != nil {
		t.Error("read published before its result")
	}
	c.mu.Unlock()
	if owner == nil {
		t.Fatal("missing in-flight local read")
	}
	unblock.Do(func() { close(release) })
	deadline := time.Now().Add(3 * time.Second)
	for {
		if c.Snapshot().Branch == "main" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reader result was not published")
		}
		time.Sleep(time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.branch != "main" || !c.dirty || c.refresh != nil {
		t.Fatal("accepted local result did not publish")
	}
}

func TestGitRefreshRejectsLateRootAndClosedWindowResults(t *testing.T) {
	old := &refreshRead{root: "old", cancel: func() {}}
	current := &refreshRead{root: "current", cancel: func() {}}
	status := &desktopgit.RepositoryStatus{IsRepo: true, Branch: "current"}
	c := NewController(HostDeps{})
	c.refresh = current
	c.checkedRoot = "current"
	c.repositoryStatus = status
	c.branch = "current"

	c.applyRefresh(old, &desktopgit.RepositoryStatus{IsRepo: true, Branch: "late old", Dirty: true})
	if c.refresh != current || c.branch != "current" || c.repositoryStatus != status || c.dirty {
		t.Fatal("a retired root replaced the current caption status")
	}
	c.CancelRefresh()
	c.applyRefresh(current, &desktopgit.RepositoryStatus{IsRepo: true, Branch: "after close"})
	if c.branch != "current" || c.repositoryStatus != status {
		t.Fatal("a closed window accepted the retired read")
	}
}

func TestGitRefreshCannotPublishAcrossMutationAndPreservesErrorDistinction(t *testing.T) {
	owner := &refreshRead{root: "root", cancel: func() {}}
	c := NewController(HostDeps{})
	c.refresh = owner
	c.checkedRoot = "root"
	c.branch = "old"
	c.busy = true

	c.applyRefresh(owner, &desktopgit.RepositoryStatus{IsRepo: true, Branch: "racing read"})
	if c.branch != "old" || c.refresh != nil || !c.checkedAt.IsZero() {
		t.Fatal("a racing mutation accepted its old read or prevented refresh")
	}
	c.busy = false
	c.refresh = owner
	c.applyRefresh(owner, nil) // Failed status is not a verified non-repository.
	if c.branch != "" || c.repositoryStatus != nil {
		t.Fatal("read error fabricated a repository state")
	}
	c.refresh = owner
	c.applyRefresh(owner, &desktopgit.RepositoryStatus{})
	if c.repositoryStatus == nil || c.repositoryStatus.IsRepo {
		t.Fatal("verified non-repository lost Initialize admission")
	}
}

func TestGeneratedCommitAccessorsAndFrameSnapshot(t *testing.T) {
	c := NewController(HostDeps{})
	text := "feat: test"
	c.commitDraft = "prior"
	c.commitGenPending = &text
	c.commitGenerating = true
	c.commitGenErr = "boom"

	if got, ok := c.TakeGeneratedCommitMessage(); !ok || got != text {
		t.Fatalf("take = %q, %v; want %q, true", got, ok, text)
	}
	if got, ok := c.TakeGeneratedCommitMessage(); ok || got != "" {
		t.Fatalf("second take = %q, %v; want empty, false", got, ok)
	}
	if generating, failure := c.CommitGenerationState(); !generating || failure != "boom" {
		t.Fatalf("state = %v, %q; want true, boom", generating, failure)
	}

	next := "fix: generated"
	c.commitGenPending = &next
	snap := c.FrameSnapshot()
	if snap.CommitDraft != next || snap.RawCommitDraft != "prior" {
		t.Fatalf("FrameSnapshot draft=%q raw=%q, want %q/%q", snap.CommitDraft, snap.RawCommitDraft, next, "prior")
	}
	if snap2 := c.FrameSnapshot(); snap2.CommitDraft != "prior" {
		t.Fatalf("pending copy was not consumed once: %q", snap2.CommitDraft)
	}
}

func TestGeneratedCommitAccessorsTolerateNilController(t *testing.T) {
	var c *Controller
	if got, ok := c.TakeGeneratedCommitMessage(); ok || got != "" {
		t.Fatalf("nil take = %q, %v", got, ok)
	}
	if generating, failure := c.CommitGenerationState(); generating || failure != "" {
		t.Fatalf("nil state = %v, %q", generating, failure)
	}
}

func TestGitStatusLineExplainsAFailureWithoutGitWording(t *testing.T) {
	zhForTest(t)
	out := "fatal: not a git repository (or any of the parent directories): .git"
	got := StatusLine("Git fetch OK", "Git 失败", out, errors.New("exit status 128"))
	if !strings.HasPrefix(got, "Git 失败：") {
		t.Fatalf("strip does not name the failed action: %q", got)
	}
	if !strings.Contains(got, "没有完成就退出") {
		t.Fatalf("strip does not explain the cause: %q", got)
	}
	if strings.Contains(got, "桌面运行时") {
		t.Fatalf("strip blames the desktop runtime for a git failure: %q", got)
	}
	for _, raw := range []string{"fatal:", "exit status", "parent directories"} {
		if strings.Contains(got, raw) {
			t.Fatalf("strip leaked %q: %q", raw, got)
		}
	}
}

func TestGitStatusLineKeepsTheSuccessCopy(t *testing.T) {
	if got := StatusLine("Git fetch OK", "Git 失败", "Already up to date.\nsecond line", nil); got != "Already up to date." {
		t.Fatalf("success line = %q", got)
	}
	if got := StatusLine("Git fetch OK", "Git 失败", "", nil); got != "Git fetch OK" {
		t.Fatalf("fallback ok line = %q", got)
	}
}

func TestRunRemoteSingleFlightAndWriteback(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var lastActionMu sync.Mutex
	lastAction := ""
	c := NewController(HostDeps{
		SetLastAction: func(msg string) {
			lastActionMu.Lock()
			lastAction = msg
			lastActionMu.Unlock()
		},
	})
	c.RunRemote("fetch", "/repo", func(ctx context.Context) (string, error) {
		calls.Add(1)
		close(started)
		<-release
		return "Fetched origin", nil
	}, "Fetch OK", "Fetch failed")

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("RunRemote did not start")
	}
	// Concurrent second request must be rejected while busy.
	c.RunRemote("pull", "/repo", func(ctx context.Context) (string, error) {
		calls.Add(1)
		return "", nil
	}, "Pull OK", "Pull failed")
	if !c.Snapshot().Busy || c.Snapshot().Progress == nil {
		t.Fatal("RunRemote did not publish busy and progress state")
	}
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for c.Snapshot().Busy {
		if time.Now().After(deadline) {
			t.Fatal("RunRemote did not settle")
		}
		time.Sleep(time.Millisecond)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected single flight, got %d calls", calls.Load())
	}
	if got := c.Snapshot().Msg; got != "Fetched origin" {
		t.Fatalf("Msg = %q, want Fetched origin", got)
	}
	lastActionMu.Lock()
	gotLast := lastAction
	lastActionMu.Unlock()
	if gotLast != "Fetched origin" {
		t.Fatalf("SetLastAction = %q, want Fetched origin", gotLast)
	}
	c.ClearProgress()
	if c.Snapshot().Progress != nil {
		t.Fatal("ClearProgress did not clear progress handle")
	}

	// Verify CommitWriteback preserves untouched concurrent changes.
	c.SetCommitOpen(false)
	c.CommitWriteback(
		Writeback{CommitOpen: true, CommitDraft: "old", PROpen: false},
		Writeback{CommitOpen: true, CommitDraft: "edited", PROpen: true},
	)
	snap := c.Snapshot()
	if snap.CommitOpen || snap.CommitDraft != "edited" || !snap.PR.Open {
		t.Fatalf("CommitWriteback clobbered untouched field or dropped edited fields: %+v", snap)
	}
	c.CloseCommitStrip()
	if c.Snapshot().CommitOpen || c.Snapshot().CommitGenErr != "" {
		t.Fatal("CloseCommitStrip did not clear open/error")
	}
}

func TestGitRefreshSkipsInvalidateWhenStatusUnchanged(t *testing.T) {
	var invalidations atomic.Int32
	c := NewController(HostDeps{
		InvalidateStatus: func() { invalidations.Add(1) },
	})
	owner1 := &refreshRead{root: "/repo"}
	c.mu.Lock()
	c.refresh = owner1
	c.mu.Unlock()

	first := desktopgit.RepositoryStatus{IsRepo: true, Branch: "main", Dirty: true, Ahead: 1}
	c.applyRefresh(owner1, &first)
	if got := invalidations.Load(); got != 1 {
		t.Fatalf("first status publication invalidations = %d, want 1", got)
	}

	owner2 := &refreshRead{root: "/repo"}
	c.mu.Lock()
	c.refresh = owner2
	c.mu.Unlock()

	unchanged := desktopgit.RepositoryStatus{IsRepo: true, Branch: "main", Dirty: true, Ahead: 1}
	c.applyRefresh(owner2, &unchanged)
	if got := invalidations.Load(); got != 1 {
		t.Fatalf("unchanged status refresh invalidations = %d, want 1", got)
	}

	owner3 := &refreshRead{root: "/repo"}
	c.mu.Lock()
	c.refresh = owner3
	c.mu.Unlock()

	changed := desktopgit.RepositoryStatus{IsRepo: true, Branch: "main", Dirty: false, Ahead: 2}
	c.applyRefresh(owner3, &changed)
	if got := invalidations.Load(); got != 2 {
		t.Fatalf("changed status refresh invalidations = %d, want 2", got)
	}

	owner4 := &refreshRead{root: "/repo"}
	c.mu.Lock()
	c.refresh = owner4
	c.mu.Unlock()
	filesChanged := desktopgit.RepositoryStatus{
		IsRepo: true,
		Branch: "main",
		Dirty:  true,
		Ahead:  2,
		Files:  map[string]desktopgit.FileStatusCode{"src/a.go": desktopgit.FileStatusModified},
	}
	c.applyRefresh(owner4, &filesChanged)
	if got := invalidations.Load(); got != 3 {
		t.Fatalf("file-level change invalidations = %d, want 3", got)
	}
	if snap := c.Published(); snap.FileStatuses["src/a.go"] != byte(desktopgit.FileStatusModified) {
		t.Fatalf("published FileStatuses = %+v", snap.FileStatuses)
	}

	owner5 := &refreshRead{root: "/repo"}
	c.mu.Lock()
	c.refresh = owner5
	c.mu.Unlock()
	filesMoved := desktopgit.RepositoryStatus{
		IsRepo: true,
		Branch: "main",
		Dirty:  true,
		Ahead:  2,
		Files:  map[string]desktopgit.FileStatusCode{"pkg/a.go": desktopgit.FileStatusModified},
	}
	c.applyRefresh(owner5, &filesMoved)
	if got := invalidations.Load(); got != 4 {
		t.Fatalf("moved file status change invalidations = %d, want 4", got)
	}
}

func TestScheduleRefreshDebouncesAndRespectsAllowsLocal(t *testing.T) {
	var calls atomic.Int32
	done := make(chan struct{}, 2)
	reader := func(ctx context.Context, root string) (desktopgit.RepositoryStatus, error) {
		calls.Add(1)
		done <- struct{}{}
		return desktopgit.RepositoryStatus{
			IsRepo: true,
			Branch: "main",
			Dirty:  true,
			Files:  map[string]desktopgit.FileStatusCode{"moved.go": desktopgit.FileStatusRenamed},
		}, nil
	}

	// Remote/blocked workspace must not trigger any local Git read.
	blocked := NewController(HostDeps{
		LocalWorkspace: func(string) bool { return false },
	})
	t.Cleanup(blocked.CancelRefresh)
	blocked.ScheduleRefreshWith("/remote-repo", 5*time.Millisecond, reader)
	time.Sleep(25 * time.Millisecond)
	if got := calls.Load(); got != 0 {
		t.Fatalf("blocked workspace triggered %d reads, want 0", got)
	}

	// Rapid mutations coalesce into a single refresh and bypass the 3s RefreshInterval.
	c := NewController(HostDeps{
		LocalWorkspace: func(string) bool { return true },
	})
	t.Cleanup(c.CancelRefresh)
	c.SeedStatus("/local-repo", &desktopgit.RepositoryStatus{IsRepo: true, Branch: "main"}, time.Now())

	c.ScheduleRefreshWith("/local-repo", 20*time.Millisecond, reader)
	c.ScheduleRefreshWith("/local-repo", 20*time.Millisecond, reader)
	c.ScheduleRefreshWith("/local-repo", 20*time.Millisecond, reader)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("debounced ScheduleRefreshWith did not fire")
	}
	time.Sleep(40 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("coalesced reads = %d, want 1", got)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if c.Published().FileStatuses["moved.go"] == byte(desktopgit.FileStatusRenamed) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := c.Published().FileStatuses["moved.go"]; got != byte(desktopgit.FileStatusRenamed) {
		t.Fatalf("FileStatuses[moved.go] = %q, want R", got)
	}
}

func waitRunRemoteIdle(t *testing.T, c *Controller) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for c.Snapshot().Busy {
		if time.Now().After(deadline) {
			t.Fatal("RunRemote did not settle")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRunRemoteRecordsFailureDetailsWithoutLeakingStatusLine(t *testing.T) {
	zhForTest(t)

	t.Run("non-subprocess error populates details", func(t *testing.T) {
		c := NewController(HostDeps{})
		c.RunRemote("fetch", "/repo", func(ctx context.Context) (string, error) {
			return "", errors.New("fatal: write lock busy; exit status 128")
		}, "Git 获取完成", "Git 失败")
		waitRunRemoteIdle(t, c)

		snap := c.Snapshot()
		if snap.Progress == nil {
			t.Fatal("expected progress handle")
		}
		ps := snap.Progress.Snapshot()
		if !ps.Done || !ps.Failed {
			t.Fatalf("expected failed done progress, got %+v", ps)
		}
		if ps.Details != "fatal: write lock busy; exit status 128" {
			t.Fatalf("Progress.Details = %q", ps.Details)
		}
		for _, raw := range []string{"fatal:", "exit status"} {
			if strings.Contains(snap.Msg, raw) || strings.Contains(ps.Phase, raw) {
				t.Fatalf("StatusLine/Phase leaked raw wording %q: msg=%q phase=%q", raw, snap.Msg, ps.Phase)
			}
		}
	})

	t.Run("prior output plus secondary validation error merges cleanly", func(t *testing.T) {
		c := NewController(HostDeps{})
		c.RunRemote("pr-view", "/repo", func(ctx context.Context) (string, error) {
			if p := c.Snapshot().Progress; p != nil {
				p.SetDetails(`{"url":"https://evil.example/pr/1"}`)
			}
			return `{"url":"https://evil.example/pr/1"}`, errors.New("The PR URL does not match this repository.")
		}, "查看 PR", "Git 失败")
		waitRunRemoteIdle(t, c)

		ps := c.Snapshot().Progress.Snapshot()
		want := "{\"url\":\"https://evil.example/pr/1\"}\nThe PR URL does not match this repository."
		if ps.Details != want {
			t.Fatalf("Progress.Details = %q, want %q", ps.Details, want)
		}
	})

	t.Run("success path does not pollute details", func(t *testing.T) {
		c := NewController(HostDeps{})
		c.RunRemote("fetch", "/repo", func(ctx context.Context) (string, error) {
			return "Already up to date.", nil
		}, "Git 获取完成", "Git 失败")
		waitRunRemoteIdle(t, c)

		ps := c.Snapshot().Progress.Snapshot()
		if !ps.Done || ps.Failed {
			t.Fatalf("expected successful done progress, got %+v", ps)
		}
		if ps.Details != "" {
			t.Fatalf("success path should not pollute Details, got %q", ps.Details)
		}
	})
}
