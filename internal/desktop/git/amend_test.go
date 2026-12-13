package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAmendMessageOnlyAndAddFile(t *testing.T) {
	dir := initTestRepo(t)
	ctx := context.Background()

	// Read HEAD commit message.
	msg, err := ReadHeadCommitMessage(ctx, dir)
	if err != nil {
		t.Fatalf("ReadHeadCommitMessage: %v", err)
	}
	if msg != "initial commit" {
		t.Fatalf("ReadHeadCommitMessage = %q, want %q", msg, "initial commit")
	}

	// 1. Message-only amend on root commit (clean worktree, 0 paths).
	plan, err := PrepareSelectedAmendCommit(ctx, dir, nil)
	if err != nil {
		t.Fatalf("PrepareSelectedAmendCommit root message-only: %v", err)
	}
	if !plan.Amend {
		t.Fatal("expected plan.Amend == true")
	}
	if !strings.Contains(plan.Patch, "+line1") {
		t.Fatalf("expected root amend patch relative to empty tree, got:\n%s", plan.Patch)
	}
	res, err := CommitSelectedReviewed(ctx, dir, "initial commit (amended)", plan)
	if err != nil {
		t.Fatalf("CommitSelectedReviewed amend root: %v", err)
	}
	if !res.Committed {
		t.Fatal("expected Committed == true")
	}

	// Verify commit count is still 1 and message updated.
	entries, _, err := ListCommits(ctx, dir, 10, 0)
	if err != nil {
		t.Fatalf("ListCommits: %v", err)
	}
	if len(entries) != 1 || entries[0].Subject != "initial commit (amended)" {
		t.Fatalf("unexpected commits after message-only amend: %+v", entries)
	}

	// 2. Add a second commit, then amend it by adding a new file while preserving unselected staging.
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2, err := PrepareSelectedCommit(ctx, dir, []string{"b.txt"}, "")
	if err != nil {
		t.Fatalf("PrepareSelectedCommit b.txt: %v", err)
	}
	if _, err := CommitSelectedReviewed(ctx, dir, "add b", p2); err != nil {
		t.Fatalf("CommitSelectedReviewed b.txt: %v", err)
	}

	// Create c.txt (to be amended into HEAD) and d.txt (staged, NOT selected).
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("c1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d.txt"), []byte("d1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := StagePaths(dir, "d.txt"); err != nil {
		t.Fatalf("StagePaths d.txt: %v", err)
	}

	amendPlan, err := PrepareSelectedAmendCommit(ctx, dir, []string{"c.txt"})
	if err != nil {
		t.Fatalf("PrepareSelectedAmendCommit c.txt: %v", err)
	}
	if !strings.Contains(amendPlan.Summary, "b.txt") || !strings.Contains(amendPlan.Summary, "c.txt") {
		t.Fatalf("amend summary should contain both b.txt and c.txt, got:\n%s", amendPlan.Summary)
	}
	if strings.Contains(amendPlan.Summary, "d.txt") {
		t.Fatalf("amend summary must not include unselected staged d.txt:\n%s", amendPlan.Summary)
	}
	if _, err := CommitSelectedReviewed(ctx, dir, "add b and c", amendPlan); err != nil {
		t.Fatalf("CommitSelectedReviewed amend c.txt: %v", err)
	}

	// Commit count must remain 2; HEAD must contain b.txt and c.txt; d.txt must still be staged.
	entries, _, err = ListCommits(ctx, dir, 10, 0)
	if err != nil {
		t.Fatalf("ListCommits after 2nd amend: %v", err)
	}
	if len(entries) != 2 || entries[0].Subject != "add b and c" {
		t.Fatalf("unexpected commits after file-adding amend: %+v", entries)
	}
	changes, err := Changes(dir)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if len(changes) != 1 || changes[0].Path != "d.txt" || !changes[0].Staged() {
		t.Fatalf("expected only staged d.txt to remain, got %+v", changes)
	}
}

func TestAmendRejectsUnbornAndMergeCommit(t *testing.T) {
	ctx := context.Background()

	// Unborn HEAD.
	unborn := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = unborn
	cmd.Env = append(gitChildEnv(), "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if _, err := PrepareSelectedAmendCommit(ctx, unborn, nil); err == nil {
		t.Fatal("expected error amending unborn HEAD")
	}

	// Merge commit.
	dir := initTestRepo(t)
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(gitChildEnv(), "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("checkout", "-b", "side")
	if err := os.WriteFile(filepath.Join(dir, "side.txt"), []byte("side\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "side.txt")
	run("commit", "-m", "side commit")
	run("checkout", "main")
	if err := os.WriteFile(filepath.Join(dir, "main2.txt"), []byte("main2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "main2.txt")
	run("commit", "-m", "main2 commit")
	run("merge", "--no-ff", "side", "-m", "merge side")

	if _, err := PrepareSelectedAmendCommit(ctx, dir, nil); err == nil {
		t.Fatal("expected error amending a merge commit")
	}
}
