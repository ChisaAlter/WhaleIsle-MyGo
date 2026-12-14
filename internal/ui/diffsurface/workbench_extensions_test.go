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

func TestWorkbenchBranchLifecycleDialogsAndForceDelete(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)

	dir := initDiffsurfaceTestRepo(t)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// Create an unmerged feature branch and a mergeable branch.
	run("checkout", "-b", "feat/unmerged")
	if err := os.WriteFile(filepath.Join(dir, "unmerged.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "unmerged.txt")
	run("commit", "-m", "feat: unmerged work")

	run("checkout", "main")
	run("checkout", "-b", "feat/to-merge")
	if err := os.WriteFile(filepath.Join(dir, "merged.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "merged.txt")
	run("commit", "-m", "feat: mergeable")
	run("checkout", "main")

	w := &Workbench{
		Root:                dir,
		Loaded:              true,
		Repository:          true,
		RepositoryToolsOpen: true,
		BranchesOpen:        true,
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
	w.reloadBranches()
	waitWorkbenchCondition(t, tt, func() bool {
		return len(w.Branches) == 3
	})

	// 1. Rename feat/unmerged -> feat/renamed.
	w.BranchRenameTarget = "feat/unmerged"
	w.BranchRenameInput = "feat/renamed"
	tt.Frame()
	if err := tt.Click("Rename branch"); err != nil {
		t.Fatalf("click Rename branch: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.branchesRequest == nil && isLocalBranchTaken(w.Branches, "feat/renamed")
	})

	// 2. Safe delete (-d) on unmerged branch reopens dialog in force-delete mode.
	w.BranchDeleteTarget = "feat/renamed"
	w.BranchDeleteForce = false
	tt.Frame()
	if err := tt.Click("Delete branch"); err != nil {
		t.Fatalf("click Delete branch: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.BranchDeleteTarget == "feat/renamed" && w.BranchDeleteForce
	})
	if !tt.HasText("Force delete unmerged branch?") {
		t.Fatalf("expected force delete confirmation prompt; texts=%v", tt.Texts())
	}
	if err := tt.Click("Force delete branch"); err != nil {
		t.Fatalf("click Force delete branch: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.branchesRequest == nil && !isLocalBranchTaken(w.Branches, "feat/renamed")
	})

	// 3. Merge feat/to-merge into main via confirmation dialog.
	w.BranchMergeTarget = "feat/to-merge"
	tt.Frame()
	if err := tt.Click("Merge branch"); err != nil {
		t.Fatalf("click Merge branch: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.branchesRequest == nil
	})
	if _, err := os.Stat(filepath.Join(dir, "merged.txt")); err != nil {
		t.Fatalf("expected merged.txt after merge: %v", err)
	}
}

func TestWorkbenchDivergedPullRebaseUnlocksPushAndConflictBannerRecovery(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)

	runIn := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	remote := t.TempDir()
	runIn(remote, "init", "--bare", "-b", "main")
	dir := initDiffsurfaceTestRepo(t)
	runIn(dir, "remote", "add", "origin", remote)
	runIn(dir, "push", "-u", "origin", "main")
	runIn(dir, "remote", "set-head", "origin", "main")

	// Push an upstream commit from a peer clone.
	peer := t.TempDir()
	runIn(peer, "clone", remote, ".")
	runIn(peer, "config", "user.name", "Peer")
	runIn(peer, "config", "user.email", "peer@example.com")
	if err := os.WriteFile(filepath.Join(peer, "remote.txt"), []byte("remote\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(peer, "add", "remote.txt")
	runIn(peer, "commit", "-m", "feat: upstream commit")
	runIn(peer, "push", "origin", "main")

	// Create a diverging local commit and fetch so Ahead=1, Behind=1.
	if err := os.WriteFile(filepath.Join(dir, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(dir, "add", "local.txt")
	runIn(dir, "commit", "-m", "feat: local commit")
	runIn(dir, "fetch", "origin")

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
	w.reloadRepositoryStatusForce(true)
	waitWorkbenchCondition(t, tt, func() bool {
		return w.RepositoryStatus != nil && w.RepositoryStatus.Behind == 1 && w.RepositoryStatus.Ahead == 1
	})

	if w.pushDisabledReason() == "" {
		t.Fatal("expected push to be disabled while behind upstream")
	}
	if !tt.HasText("Pull --rebase…") || !tt.HasText("Pull --no-rebase…") {
		t.Fatalf("expected Pull --rebase… and Pull --no-rebase… buttons; texts=%v", tt.Texts())
	}

	// Execute Pull --rebase via confirmation dialog.
	if err := tt.Click("Pull --rebase…"); err != nil {
		t.Fatalf("click Pull --rebase…: %v", err)
	}
	if err := tt.Click("Pull --rebase"); err != nil {
		t.Fatalf("confirm Pull --rebase: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.repositoryStatusRequest == nil && w.RepositoryStatus != nil && w.RepositoryStatus.Behind == 0
	})
	if reason := w.pushDisabledReason(); reason != "" {
		t.Fatalf("expected push unlocked after Pull --rebase, got disabled reason %q", reason)
	}

	// Create a merge conflict and verify top in-progress banner + Abort dialog recovery.
	runIn(dir, "checkout", "-b", "conflict-branch")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("branch-version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(dir, "add", "app.txt")
	runIn(dir, "commit", "-m", "feat: branch edit")
	runIn(dir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("main-version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(dir, "add", "app.txt")
	runIn(dir, "commit", "-m", "feat: main edit")

	_, _ = git.MergeBranchContext(context.Background(), dir, "conflict-branch")
	w.reloadRepositoryStatusForce(true)
	waitWorkbenchCondition(t, tt, func() bool {
		return w.RepositoryStatus != nil && w.RepositoryStatus.InProgressOp == git.OperationMerge && w.RepositoryStatus.UnmergedCount == 1
	})
	if !tt.HasText("In progress: Merge (1 conflicted files)") {
		t.Fatalf("expected in-progress conflict banner; texts=%v", tt.Texts())
	}
	if err := tt.Click("Abort…"); err != nil {
		t.Fatalf("click Abort…: %v", err)
	}
	if err := tt.Click("Abort operation"); err != nil {
		t.Fatalf("confirm Abort operation: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && w.repositoryStatusRequest == nil && w.RepositoryStatus != nil && w.RepositoryStatus.InProgressOp == git.OperationNone
	})
}

func TestWorkbenchCommitDetailCardCopySHAAndCommitActions(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)

	origCopy := writeClipboardText
	var copied string
	writeClipboardText = func(text string) {
		copied = text
	}
	defer func() { writeClipboardText = origCopy }()

	dir := initDiffsurfaceTestRepo(t)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "feature.txt")
	run("commit", "-m", "feat: rich commit\n\nFull commit explanation body.")
	richHash := run("rev-parse", "HEAD")

	w := &Workbench{
		Root:        dir,
		Loaded:      true,
		Repository:  true,
		HistoryOpen: true,
		AgainstHEAD: true,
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
	w.requestCommitHistory(false, true)
	waitWorkbenchCondition(t, tt, func() bool {
		return w.HistoryLoaded && len(w.HistoryCommits) == 2
	})

	// Select commit and verify CommitDetail card loads full body and Copy full SHA works.
	target := w.HistoryCommits[0]
	if err := tt.Click(target.ShortHash + " " + target.Subject); err != nil {
		t.Fatalf("click commit row: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.CommitDetail != nil && strings.Contains(w.CommitDetail.Body, "Full commit explanation body.")
	})
	if !tt.HasText("Full commit explanation body.") {
		t.Fatalf("expected full commit body in detail card; texts=%v", tt.Texts())
	}
	if err := tt.Click("Copy full SHA"); err != nil {
		t.Fatalf("click Copy full SHA: %v", err)
	}
	if copied != richHash {
		t.Fatalf("clipboard text = %q, want %q", copied, richHash)
	}
	if !strings.Contains(w.Status, richHash) {
		t.Fatalf("expected copied SHA feedback containing %q, got %q", richHash, w.Status)
	}

	// Create branch from the initial commit via dialog.
	initial := w.HistoryCommits[1]
	w.CommitBranchTarget = &initial
	w.CommitBranchName = "from-initial"
	tt.Frame()
	if err := tt.Click("Create and switch"); err != nil {
		t.Fatalf("click Create and switch: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		return w.Operation == nil && run("branch", "--show-current") == "from-initial"
	})

	// Cherry-pick richHash onto from-initial via dialog.
	w.CommitCherryPickTarget = &target
	tt.Frame()
	if err := tt.Click("Confirm cherry-pick"); err != nil {
		t.Fatalf("click Confirm cherry-pick: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		_, err := os.Stat(filepath.Join(dir, "feature.txt"))
		return w.Operation == nil && err == nil
	})

	// Revert the cherry-picked commit via dialog.
	pickedHash := run("rev-parse", "HEAD")
	pickedEntry := git.CommitEntry{Hash: pickedHash, ShortHash: pickedHash[:7], Subject: target.Subject}
	w.CommitRevertTarget = &pickedEntry
	tt.Frame()
	if err := tt.Click("Confirm revert"); err != nil {
		t.Fatalf("click Confirm revert: %v", err)
	}
	waitWorkbenchCondition(t, tt, func() bool {
		_, err := os.Stat(filepath.Join(dir, "feature.txt"))
		return w.Operation == nil && os.IsNotExist(err)
	})
}
