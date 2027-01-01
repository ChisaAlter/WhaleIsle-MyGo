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
	"whaleisle/internal/ui/theme"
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
		return w.Operation == nil && w.StashLoaded && len(w.Stashes) == 0 && w.StashRef == ""
	})
}

func TestReconcileStashRefAfterRemoval(t *testing.T) {
	cases := []struct {
		name    string
		initial string
		removed string
		want    string
	}{
		{name: "empty stays empty", initial: "", removed: "stash@{0}", want: ""},
		{name: "same ref clears", initial: "stash@{1}", removed: "stash@{1}", want: ""},
		{name: "higher index shifts down", initial: "stash@{2}", removed: "stash@{0}", want: "stash@{1}"},
		{name: "adjacent higher index shifts down", initial: "stash@{1}", removed: "stash@{0}", want: "stash@{0}"},
		{name: "lower index unchanged", initial: "stash@{0}", removed: "stash@{1}", want: "stash@{0}"},
		{name: "malformed current clears", initial: "bad-ref", removed: "stash@{0}", want: ""},
		{name: "malformed removed clears", initial: "stash@{1}", removed: "bad-ref", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &Workbench{StashRef: tc.initial}
			w.reconcileStashRefAfterRemoval(tc.removed)
			if w.StashRef != tc.want {
				t.Fatalf("reconcileStashRefAfterRemoval(%q) from %q = %q, want %q", tc.removed, tc.initial, w.StashRef, tc.want)
			}
		})
	}
}

func TestWorkbenchStashPopConflictKeepsStashRefAndSanitizesStatus(t *testing.T) {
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

	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\nstash-conflict-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("stash", "push", "-m", "conflict stash")

	// Commit a conflicting change on main so both apply and pop fail with merge conflict.
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\nmain-conflict-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.txt")
	run("commit", "-m", "feat: conflicting change")

	w := &Workbench{
		Root:                dir,
		Loaded:              true,
		Repository:          true,
		RepositoryToolsOpen: true,
		AgainstHEAD:         true,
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

	waitWorkbenchCondition(t, tt, func() bool {
		return w.StashLoaded && len(w.Stashes) == 1
	})

	if err := tt.Click("View diff"); err != nil {
		t.Fatalf("click View diff: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.StashRef == "stash@{0}" && strings.Contains(text, "+stash-conflict-line")
	})

	if err := tt.Click("Pop"); err != nil {
		t.Fatalf("click Pop: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.Status != "" && !w.isReloading(dir)
	})

	if w.StashRef != "stash@{0}" {
		t.Fatalf("expected StashRef to remain stash@{0} after failed pop, got %q", w.StashRef)
	}
	for _, rawLeak := range []string{"CONFLICT", "Merge conflict", "git stash", "stash entry is kept"} {
		if strings.Contains(w.Status, rawLeak) {
			t.Fatalf("Pop failure status leaked raw git output %q: %q", rawLeak, w.Status)
		}
	}

	// Reset conflicted worktree and verify Apply failure also avoids leaking raw git output.
	run("reset", "--hard", "HEAD")
	w.Status = ""
	tt.Frame()
	if err := tt.Click("Apply"); err != nil {
		t.Fatalf("click Apply: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.Status != ""
	})
	for _, rawLeak := range []string{"CONFLICT", "Merge conflict", "git stash"} {
		if strings.Contains(w.Status, rawLeak) {
			t.Fatalf("Apply failure status leaked raw git output %q: %q", rawLeak, w.Status)
		}
	}
}

func TestWorkbenchStashDropAndPopReconcileStashRefIndex(t *testing.T) {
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

	// Push 3 distinct stashes: oldest becomes stash@{2}, middle stash@{1}, newest stash@{0}.
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\nfirst-stash-change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("stash", "push", "-m", "first")

	if err := os.WriteFile(filepath.Join(dir, "second.txt"), []byte("second-stash-change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("stash", "push", "--include-untracked", "-m", "second")

	if err := os.WriteFile(filepath.Join(dir, "third.txt"), []byte("third-stash-change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("stash", "push", "--include-untracked", "-m", "third")

	w := &Workbench{
		Root:                dir,
		Loaded:              true,
		Repository:          true,
		RepositoryToolsOpen: true,
		AgainstHEAD:         true,
		StashRef:            "stash@{2}",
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
	refreshWithForce(m, true)

	waitWorkbenchCondition(t, tt, func() bool {
		return w.StashLoaded && len(w.Stashes) == 3 && strings.Contains(text, "+first-stash-change")
	})

	// Drop stash@{0} ("third"): viewed stash@{2} must shift to stash@{1} and keep showing +first-stash-change.
	if err := tt.Click("Drop"); err != nil {
		t.Fatalf("click Drop on stash@{0}: %v", err)
	}
	if err := tt.Click("Drop stash"); err != nil {
		t.Fatalf("click confirm Drop stash: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.StashLoaded && len(w.Stashes) == 2 && w.StashRef == "stash@{1}" && strings.Contains(text, "+first-stash-change") && !w.isReloading(dir)
	})

	// Pop stash@{0} ("second"): viewed stash@{1} must shift to stash@{0} and keep showing +first-stash-change.
	if err := tt.Click("Pop"); err != nil {
		t.Fatalf("click Pop on stash@{0}: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.StashLoaded && len(w.Stashes) == 1 && w.StashRef == "stash@{0}" && strings.Contains(text, "+first-stash-change") && !w.isReloading(dir)
	})

	// Drop stash@{0} ("first", currently viewed): StashRef must clear on success.
	if err := tt.Click("Drop"); err != nil {
		t.Fatalf("click Drop on remaining stash@{0}: %v", err)
	}
	if err := tt.Click("Drop stash"); err != nil {
		t.Fatalf("click confirm Drop remaining stash: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.StashLoaded && len(w.Stashes) == 0 && w.StashRef == ""
	})
}

func TestWorkbenchStashDropFailureKeepsStashRefAndSanitizesStatus(t *testing.T) {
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

	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\ndrop-fail\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("stash", "push", "-m", "drop-fail")

	w := &Workbench{
		Root:                dir,
		Loaded:              true,
		Repository:          true,
		RepositoryToolsOpen: true,
		AgainstHEAD:         true,
		StashRef:            "stash@{0}",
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

	waitWorkbenchCondition(t, tt, func() bool {
		return w.StashLoaded && len(w.Stashes) == 1
	})

	// Externally drop stash@{0} so the UI Drop operation fails.
	run("stash", "drop", "stash@{0}")

	if err := tt.Click("Drop"); err != nil {
		t.Fatalf("click Drop: %v", err)
	}
	if err := tt.Click("Drop stash"); err != nil {
		t.Fatalf("click confirm Drop stash: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.Status != ""
	})

	if w.StashRef != "stash@{0}" {
		t.Fatalf("expected StashRef to remain stash@{0} when Drop fails, got %q", w.StashRef)
	}
	for _, rawLeak := range []string{"not a valid reference", "fatal:", "error:", "git stash"} {
		if strings.Contains(w.Status, rawLeak) {
			t.Fatalf("Drop failure status leaked raw git output %q: %q", rawLeak, w.Status)
		}
	}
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

func TestNarrow300DIPStashAndCommitHistoryResponsiveLayout(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	longSummary := "stash@{0} · feat/responsive-diff-layout · tighten narrow sidebar wrapping and metadata width caps"
	longAuthor := "Alexandria Bartholomew-Montgomery-Chatterjee-ExtraordinaryName"
	longSubject := "Refactor diffsurface headers and history cards for narrow sidebars"
	commit := git.CommitEntry{
		Hash:         "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
		ShortHash:    "a1b2c3d",
		Subject:      longSubject,
		Author:       longAuthor,
		RelativeTime: "2 hours ago",
	}

	// Verify full tooltip formatting includes full hash, subject, author, and relative time.
	tip := commitHistoryTooltip(commit)
	for _, want := range []string{commit.Hash, commit.Subject, commit.Author, commit.RelativeTime} {
		if !strings.Contains(tip, want) {
			t.Fatalf("commitHistoryTooltip missing %q: %q", want, tip)
		}
	}

	for _, tc := range []struct {
		name              string
		iface, chat, code float32
	}{
		{name: "default-font", iface: 16, chat: 14, code: 13},
		{name: "24dip-font", iface: 24, chat: 24, code: 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := theme.Defaults()
			p.Interface.Size = tc.iface
			p.Chat.Size = tc.chat
			p.Code.Size = tc.code
			theme.SetPreferences(p)

			w := &Workbench{
				Root:          "/repo",
				Loaded:        true,
				Repository:    true,
				StashLoaded:   true,
				HistoryOpen:   true,
				HistoryLoaded: true,
				Stashes: []git.StashEntry{
					{
						Ref:     "stash@{0}",
						Branch:  "feat/responsive-diff-layout",
						Message: "tighten narrow sidebar wrapping and metadata width caps",
					},
				},
				HistoryCommits: []git.CommitEntry{commit},
			}
			var text, errMsg, pathFilter string
			m := Model{
				Workbench:     w,
				WorkspaceRoot: "/repo",
				ThemeID:       theme.IDSystem,
				Text:          &text,
				ErrMsg:        &errMsg,
				PathFilter:    &pathFilter,
			}

			const narrowW = 300
			tt := ui.NewTester(func(c *ui.Context) {
				theme.ApplyInterface(c)
				ui.Column(c).Fill().MinWidth(0).Gap(8).Padding(8).Children(func() {
					paintStashSection(c, m, c.Theme().Text, c.Theme().TextMuted)
					paintCommitHistory(c, m, c.Theme().Text, c.Theme().TextMuted)
				})
			}, narrowW, 680)
			tt.Frame()

			// 1. Stash entry: summary occupies top row with readable width; 4 action buttons sit below and stay inside 300 DIP.
			summaryRect, ok := tt.Find(longSummary)
			if !ok {
				t.Fatalf("stash summary not found; texts=%v", tt.Texts())
			}
			if summaryRect.W < 180 {
				t.Fatalf("stash summary squashed on 300 DIP: rect=%+v", summaryRect)
			}
			if summaryRect.X+summaryRect.W > float32(narrowW)+0.5 {
				t.Fatalf("stash summary overflowed 300 DIP: rect=%+v", summaryRect)
			}
			stashButtons := make([]struct {
				name string
				rect ui.Rect
			}, 0, 4)
			for _, label := range []string{"View diff", "Apply", "Pop", "Drop"} {
				r, found := tt.Find(label)
				if !found {
					t.Fatalf("stash action button %q not found", label)
				}
				if r.X+r.W > float32(narrowW)+0.5 {
					t.Fatalf("stash action button %q overflowed 300 DIP: rect=%+v", label, r)
				}
				if r.Y < summaryRect.Y+summaryRect.H-0.5 {
					t.Fatalf("stash action button %q overlapped summary row: btn=%+v summary=%+v", label, r, summaryRect)
				}
				stashButtons = append(stashButtons, struct {
					name string
					rect ui.Rect
				}{label, r})
			}
			for i := range stashButtons {
				for j := i + 1; j < len(stashButtons); j++ {
					if rectsOverlap2D(stashButtons[i].rect, stashButtons[j].rect) {
						t.Fatalf("stash buttons %q and %q overlapped: a=%+v b=%+v",
							stashButtons[i].name, stashButtons[j].name, stashButtons[i].rect, stashButtons[j].rect)
					}
				}
			}

			// 2. Commit history top filter bar: filter input has usable width and Refresh stays inside 300 DIP.
			filterRect, ok := tt.Find("Filter commits…")
			if !ok {
				t.Fatalf("commit history filter input not found; texts=%v", tt.Texts())
			}
			if filterRect.W < 90 {
				t.Fatalf("commit history filter input too narrow at 300 DIP: rect=%+v", filterRect)
			}
			if filterRect.X+filterRect.W > float32(narrowW)+0.5 {
				t.Fatalf("commit history filter input overflowed 300 DIP: rect=%+v", filterRect)
			}
			refreshRects := tt.FindAll("Refresh")
			if len(refreshRects) < 2 {
				t.Fatalf("expected Refresh buttons in both stash and commit history, got %d", len(refreshRects))
			}
			for idx, rr := range refreshRects {
				if rr.X+rr.W > float32(narrowW)+0.5 {
					t.Fatalf("Refresh button #%d overflowed 300 DIP: rect=%+v", idx, rr)
				}
			}

			// 3. Commit history row: Subject is not squashed by long Author; Author is capped; RelativeTime stays inside 300 DIP.
			hashRect, ok := tt.Find(commit.ShortHash)
			if !ok {
				t.Fatal("commit short hash not found")
			}
			subjectRect, ok := tt.Find(commit.Subject)
			if !ok {
				t.Fatal("commit subject not found")
			}
			authorRect, ok := tt.Find(commit.Author)
			if !ok {
				t.Fatal("commit author not found")
			}
			timeRect, ok := tt.Find(commit.RelativeTime)
			if !ok {
				t.Fatal("commit relative time not found")
			}
			if subjectRect.W < 110 {
				t.Fatalf("commit subject squashed by author on 300 DIP: subject=%+v hash=%+v", subjectRect, hashRect)
			}
			if authorRect.W > 160.5 {
				t.Fatalf("commit author exceeded MaxWidth(160): author=%+v", authorRect)
			}
			if authorRect.Y < subjectRect.Y+subjectRect.H-0.5 {
				t.Fatalf("commit author should be on second tier below subject: subject=%+v author=%+v", subjectRect, authorRect)
			}
			commitParts := []struct {
				name string
				rect ui.Rect
			}{
				{"hash", hashRect},
				{"subject", subjectRect},
				{"author", authorRect},
				{"time", timeRect},
			}
			for i, a := range commitParts {
				if a.rect.X+a.rect.W > float32(narrowW)+0.5 {
					t.Fatalf("commit part %q overflowed 300 DIP: rect=%+v", a.name, a.rect)
				}
				for j := i + 1; j < len(commitParts); j++ {
					b := commitParts[j]
					if rectsOverlap2D(a.rect, b.rect) {
						t.Fatalf("commit parts %q and %q overlapped: a=%+v b=%+v", a.name, b.name, a.rect, b.rect)
					}
				}
			}
		})
	}
}
