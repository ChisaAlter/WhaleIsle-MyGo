package diffsurface

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
)

func initDiffsurfaceTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Tester")
	run("config", "user.email", "tester@example.com")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.txt")
	run("commit", "-m", "feat: initial app")
	return dir
}

func waitWorkbenchCondition(t *testing.T, tt *ui.Tester, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for workbench condition")
}

func TestWorkbenchStashPushDiffDropConfirmAndPushUnlock(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)

	dir := initDiffsurfaceTestRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\nv2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := &Workbench{
		Root:                dir,
		Loaded:              true,
		Repository:          true,
		RepositoryToolsOpen: true,
		AgainstHEAD:         true,
		Changes:             []git.Change{{Path: "app.txt", Index: ' ', Worktree: 'M'}},
		RepositoryStatus: &git.RepositoryStatus{
			IsRepo:      true,
			Branch:      "main",
			Dirty:       true,
			HasOrigin:   true,
			HasUpstream: true,
			Ahead:       1,
		},
	}
	defer w.ClosePane()

	var text, errMsg, pathFilter string
	m := Model{
		Workbench:     w,
		WorkspaceRoot: dir,
		Text:          &text,
		ErrMsg:        &errMsg,
		PathFilter:    &pathFilter,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 1000, 760)

	// Push is disabled due to dirty worktree, and Stash changes… shortcut is visible.
	if w.pushDisabledReason() == "" {
		t.Fatal("expected push to be disabled while worktree is dirty")
	}
	if !tt.HasText("Stash changes…") {
		t.Fatalf("expected Stash changes… shortcut next to blocked push; texts=%v", tt.Texts())
	}

	// Open stash creation form, fill message, and push stash.
	if err := tt.Click("Stash changes…"); err != nil {
		t.Fatalf("click Stash changes…: %v", err)
	}
	if !w.StashCreateOpen {
		t.Fatal("expected StashCreateOpen to be true")
	}
	w.StashMessage = "WIP: unlock push"
	tt.Frame()
	if err := tt.Click("Stash changes"); err != nil {
		t.Fatalf("click Stash changes submit: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.StashLoaded && len(w.Stashes) == 1 && !w.isDirty()
	})

	// Worktree is now clean and stash@{0} is listed.
	if w.Stashes[0].Ref != "stash@{0}" {
		t.Fatalf("unexpected stash ref: %+v", w.Stashes[0])
	}

	// Preview stash diff in main patch view.
	if err := tt.Click("View diff"); err != nil {
		t.Fatalf("click View diff: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.StashRef == "stash@{0}" && strings.Contains(text, "+v2")
	})
	if !tt.HasText("Worktree changes") {
		t.Fatal("expected Worktree changes return button when viewing stash diff")
	}

	// Drop requires confirmation dialog first.
	if err := tt.Click("Drop"); err != nil {
		t.Fatalf("click Drop: %v", err)
	}
	if w.StashDropTarget == nil || !tt.HasText("Drop stash entry?") {
		t.Fatal("expected drop stash confirmation dialog")
	}
	if err := tt.Click("Drop stash"); err != nil {
		t.Fatalf("click confirm Drop stash: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.StashLoaded && len(w.Stashes) == 0
	})
}

func TestWorkbenchAmendCleanWorktreeAndPushedWarning(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)

	dir := initDiffsurfaceTestRepo(t)
	w := &Workbench{
		Root:        dir,
		Loaded:      true,
		Repository:  true,
		AgainstHEAD: true,
		RepositoryStatus: &git.RepositoryStatus{
			IsRepo:      true,
			Branch:      "main",
			Dirty:       false,
			HasOrigin:   true,
			HasUpstream: true,
			Ahead:       0,
		},
	}
	defer w.ClosePane()

	var text, errMsg, pathFilter string
	m := Model{
		Workbench:     w,
		WorkspaceRoot: dir,
		Text:          &text,
		ErrMsg:        &errMsg,
		PathFilter:    &pathFilter,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 1000, 760)

	// Commit button must be enabled even on a clean worktree.
	if reason := w.commitDisabledReason(); reason != "" {
		t.Fatalf("commitDisabledReason() on clean repo = %q, want empty", reason)
	}
	if err := tt.Click("Commit…"); err != nil {
		t.Fatalf("click Commit…: %v", err)
	}
	if !w.CommitOpen {
		t.Fatal("expected Commit dialog to open on clean worktree")
	}

	// Toggle Amend on: asynchronously backfills HEAD message and shows pushed-history warning.
	if err := tt.Click("Amend last commit (Amend)"); err != nil {
		t.Fatalf("click Amend checkbox: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Commit != nil && w.Commit.headMessageTask == nil && w.Message == "feat: initial app"
	})
	if !tt.HasText("This commit has already been pushed to upstream") {
		t.Fatalf("expected pushed-history warning when HasUpstream && Ahead == 0; texts=%v", tt.Texts())
	}
	if tt.HasText("Review commit and push…") {
		t.Fatal("ordinary push button must be hidden/disabled when amending an already-pushed HEAD")
	}

	// Edit message, review amend, and confirm.
	w.Message = "feat: amended initial app"
	tt.Frame()
	if err := tt.Click("Review amend…"); err != nil {
		t.Fatalf("click Review amend…: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Commit != nil && w.Commit.Plan != nil && w.Commit.Plan.Amend
	})
	if err := tt.Click("Confirm amend commit"); err != nil {
		t.Fatalf("click Confirm amend commit: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.Commit != nil && !w.Commit.Amend
	})

	commits, _, err := git.ListCommits(context.Background(), dir, 10, 0)
	if err != nil {
		t.Fatalf("ListCommits: %v", err)
	}
	if len(commits) != 1 || commits[0].Subject != "feat: amended initial app" {
		t.Fatalf("expected 1 commit with amended subject, got %+v", commits)
	}
}

func TestWorkbenchCommitHistoryFilterPaginateAndReturn(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)

	dir := initDiffsurfaceTestRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "second.txt"), []byte("hello history\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "second.txt")
	run("commit", "-m", "fix: race condition in loader")

	// Also make a local unstaged edit so we can verify inline Stage/Unstage are hidden in commit view.
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\nlocal edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := &Workbench{
		Root:        dir,
		Loaded:      true,
		Repository:  true,
		AgainstHEAD: true,
		Changes:     []git.Change{{Path: "app.txt", Index: ' ', Worktree: 'M'}},
	}
	defer w.ClosePane()

	var text, errMsg, pathFilter string
	m := Model{
		Workbench:     w,
		WorkspaceRoot: dir,
		Text:          &text,
		ErrMsg:        &errMsg,
		PathFilter:    &pathFilter,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 1000, 760)

	if err := tt.Click("Commit history…"); err != nil {
		t.Fatalf("click Commit history…: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.HistoryLoaded && len(w.HistoryCommits) == 2
	})

	// Keyword filter hides non-matching commits.
	w.HistoryQuery = "race condition"
	tt.Frame()
	if !tt.HasText("fix: race condition in loader") || tt.HasText("feat: initial app") {
		t.Fatalf("filter did not narrow commit list; texts=%v", tt.Texts())
	}

	// Click matching commit row to load single-commit diff.
	target := w.HistoryCommits[0]
	if err := tt.Click(target.ShortHash + " " + target.Subject); err != nil {
		t.Fatalf("click commit row: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.CommitRef == target.Hash && strings.Contains(text, "+hello history")
	})
	if !w.isReadOnlyDiffScope() {
		t.Fatal("expected read-only diff scope while viewing a historical commit")
	}

	// Return to worktree diff.
	if err := tt.Click("Worktree changes"); err != nil {
		t.Fatalf("click Worktree changes: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.CommitRef == "" && strings.Contains(text, "+local edit")
	})
}

func TestWorkbenchExtensionsCancelOnClosePaneAndRootSwitch(t *testing.T) {
	origOps := gitOps
	defer func() { gitOps = origOps }()

	var stashCanceled, historyCanceled, headMsgCanceled atomic.Bool
	stashStarted := make(chan struct{}, 1)
	historyStarted := make(chan struct{}, 1)
	headMsgStarted := make(chan struct{}, 1)

	gitOps.listStashes = func(ctx context.Context, root string) ([]git.StashEntry, error) {
		select {
		case stashStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		stashCanceled.Store(true)
		return nil, ctx.Err()
	}
	gitOps.listCommits = func(ctx context.Context, root string, limit, skip int) ([]git.CommitEntry, bool, error) {
		select {
		case historyStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		historyCanceled.Store(true)
		return nil, false, ctx.Err()
	}
	gitOps.readHeadCommitMessage = func(ctx context.Context, root string) (string, error) {
		select {
		case headMsgStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		headMsgCanceled.Store(true)
		return "", ctx.Err()
	}

	w := &Workbench{Root: "/repo-a", Loaded: true, Repository: true}
	w.reloadStashesForce(true)
	w.requestCommitHistory(false, true)
	w.requestHeadCommitMessage("/repo-a")

	<-stashStarted
	<-historyStarted
	<-headMsgStarted

	// ClosePane must cancel and drain all 3 in-flight tasks without hanging.
	done := make(chan struct{})
	go func() {
		w.ClosePane()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ClosePane hung waiting for canceled stash/history/head-message tasks")
	}
	if !stashCanceled.Load() || !historyCanceled.Load() || !headMsgCanceled.Load() {
		t.Fatalf("expected all tasks canceled: stash=%v history=%v headMsg=%v",
			stashCanceled.Load(), historyCanceled.Load(), headMsgCanceled.Load())
	}

	// Verify root switch resets history/stash/commit-diff state cleanly.
	w2 := &Workbench{
		Root:            "/repo-a",
		Loaded:          true,
		Repository:      true,
		CommitRef:       "1234567",
		CommitShortHash: "1234567",
		StashRef:        "stash@{0}",
		HistoryCommits:  []git.CommitEntry{{Hash: "1234567", ShortHash: "1234567", Subject: fmt.Sprintf("old %d", 1)}},
		Stashes:         []git.StashEntry{{Ref: "stash@{0}"}},
	}
	w2.resetStateForRoot("/repo-b", nil)
	if w2.Root != "/repo-b" || w2.CommitRef != "" || w2.StashRef != "" || len(w2.HistoryCommits) != 0 || len(w2.Stashes) != 0 {
		t.Fatalf("resetStateForRoot leaked prior repository state: %+v", w2)
	}
}
