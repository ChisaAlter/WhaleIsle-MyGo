package captain

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"whaleisle/internal/desktop/git"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	run("init", "-b", "main")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return repo
}

func TestValidateWorkerCwdRules(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	home, _ := os.UserHomeDir()
	userData := t.TempDir()

	if err := ValidateWorkerCwd(ctx, repo, home, userData); err != nil {
		t.Fatalf("valid repo cwd rejected: %v", err)
	}
	if err := ValidateWorkerCwd(ctx, "", home, userData); err == nil {
		t.Fatal("empty cwd must be rejected")
	}
	if err := ValidateWorkerCwd(ctx, filepath.Join(repo, "missing"), home, userData); err == nil {
		t.Fatal("nonexistent cwd must be rejected")
	}
	if err := ValidateWorkerCwd(ctx, home, home, userData); err == nil {
		t.Fatal("home directory must be rejected")
	}
	if err := ValidateWorkerCwd(ctx, userData, home, userData); err == nil {
		t.Fatal("user-data directory must be rejected")
	}
	if err := ValidateWorkerCwd(ctx, os.TempDir(), home, userData); err == nil {
		t.Fatal("shared temp root must be rejected")
	}
	nonRepo := t.TempDir()
	if err := ValidateWorkerCwd(ctx, nonRepo, home, userData); err == nil {
		t.Fatal("non-git directory must be rejected")
	}
}

func TestPrepareWorktreeCreatesIsolatedBranch(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	userData := t.TempDir()
	x := &Execution{
		DispatchID: "wd-test1",
		Spec:       Spec{Title: "Fix the Flaky Test", Prompt: "x", Cwd: repo, Into: IntoNewWorktree},
	}
	layout, err := PrepareWorktree(ctx, userData, x)
	if err != nil {
		t.Fatal(err)
	}
	if !layout.Isolated || layout.Branch == "" || layout.BaseSHA == "" {
		t.Fatalf("layout: %+v", layout)
	}
	wantBranchPrefix := "captain/wd-test1-fix-the-flaky-test"
	if layout.Branch != wantBranchPrefix {
		t.Fatalf("branch %q, want %q", layout.Branch, wantBranchPrefix)
	}
	if _, err := os.Stat(filepath.Join(layout.WorktreePath, "file.txt")); err != nil {
		t.Fatalf("worktree missing checked-out content: %v", err)
	}
	// The branch tracks the base commit.
	head, err := git.HeadSHA(ctx, layout.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if head != layout.BaseSHA {
		t.Fatalf("worktree head %s != base %s", head, layout.BaseSHA)
	}

	// same-folder rejects isolation and runs in place.
	x2 := &Execution{
		DispatchID: "wd-test2",
		Spec:       Spec{Title: "t", Prompt: "x", Cwd: repo, Into: IntoSameFolder},
	}
	layout2, err := PrepareWorktree(ctx, userData, x2)
	if err != nil {
		t.Fatal(err)
	}
	if layout2.Isolated || layout2.WorktreePath != filepath.Clean(repo) {
		t.Fatalf("same-folder layout: %+v", layout2)
	}

	// An unsafe branch name is refused.
	x3 := &Execution{
		DispatchID: "wd-test3",
		Spec:       Spec{Title: "t", Prompt: "x", Cwd: repo, Into: IntoNewWorktree, BranchName: "-evil"},
	}
	if _, err := PrepareWorktree(ctx, userData, x3); err == nil {
		t.Fatal("unsafe branch name must be rejected")
	}
	// An unsafe baseRef is refused.
	x4 := &Execution{
		DispatchID: "wd-test4",
		Spec:       Spec{Title: "t", Prompt: "x", Cwd: repo, Into: IntoNewWorktree, BaseRef: "--upload-pack=x"},
	}
	if _, err := PrepareWorktree(ctx, userData, x4); err == nil {
		t.Fatal("unsafe baseRef must be rejected")
	}
}

func TestSettleWorktreeEvidenceDiffstat(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	userData := t.TempDir()
	x := &Execution{
		DispatchID: "wd-evi",
		Spec:       Spec{Title: "t", Prompt: "x", Cwd: repo, Into: IntoNewWorktree},
	}
	layout, err := PrepareWorktree(ctx, userData, x)
	if err != nil {
		t.Fatal(err)
	}
	// Commit a change inside the worktree.
	if err := os.WriteFile(filepath.Join(layout.WorktreePath, "file.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = layout.WorktreePath
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("add", ".")
	run("commit", "-m", "change")

	receipt := SettleWorktreeEvidence(ctx, x, layout)
	if receipt == nil {
		t.Fatal("isolated executions must produce worktree evidence")
	}
	if receipt.Head == "" || receipt.Head == receipt.BaseSHA {
		t.Fatalf("head did not move: %+v", receipt)
	}
	if receipt.Ahead != 1 {
		t.Fatalf("ahead count %d, want 1", receipt.Ahead)
	}
	if !strings.Contains(receipt.DiffStat, "1 file changed") {
		t.Fatalf("diffstat %q", receipt.DiffStat)
	}
	if !receipt.Retained {
		t.Fatal("phase 3a retains worktrees for owner review")
	}
	// same-folder executions produce no worktree evidence.
	plain := SettleWorktreeEvidence(ctx, x, &WorktreeLayout{WorktreePath: repo})
	if plain != nil {
		t.Fatal("same-folder must not emit worktree evidence")
	}
}

func TestRemoveWorktreeRetryable(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	userData := t.TempDir()
	x := &Execution{
		DispatchID: "wd-clean",
		Spec:       Spec{Title: "t", Prompt: "x", Cwd: repo, Into: IntoNewWorktree},
	}
	layout, err := PrepareWorktree(ctx, userData, x)
	if err != nil {
		t.Fatal(err)
	}
	row := WorktreeCleanup{DispatchID: x.DispatchID, RepoRoot: layout.RepoRoot, Path: layout.WorktreePath, Branch: layout.Branch}
	if err := removeWorktree(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(layout.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("worktree must be removed: %v", err)
	}
}
