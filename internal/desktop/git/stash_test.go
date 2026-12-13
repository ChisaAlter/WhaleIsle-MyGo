package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(gitChildEnv(), "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test User")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("line1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "initial commit")
	return dir
}

func TestStashLifecyclePushListShowApplyPopDrop(t *testing.T) {
	dir := initTestRepo(t)
	ctx := context.Background()

	// Empty stash list initially.
	stashes, err := ListStashes(ctx, dir)
	if err != nil {
		t.Fatalf("ListStashes empty: %v", err)
	}
	if len(stashes) != 0 {
		t.Fatalf("expected 0 stashes, got %d", len(stashes))
	}

	// Modify tracked file and create an untracked file.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Push stash with untracked files and message.
	if _, err := PushStash(ctx, dir, "WIP: settings refactor", true); err != nil {
		t.Fatalf("PushStash: %v", err)
	}

	// Worktree should be clean now.
	status, err := ReadRepositoryStatus(ctx, dir)
	if err != nil {
		t.Fatalf("ReadRepositoryStatus: %v", err)
	}
	if status.Dirty {
		t.Fatalf("expected clean worktree after PushStash")
	}

	// List stashes should return stash@{0}.
	stashes, err = ListStashes(ctx, dir)
	if err != nil {
		t.Fatalf("ListStashes: %v", err)
	}
	if len(stashes) != 1 {
		t.Fatalf("expected 1 stash, got %d", len(stashes))
	}
	if stashes[0].Ref != "stash@{0}" || stashes[0].Index != 0 {
		t.Fatalf("unexpected stash ref/index: %+v", stashes[0])
	}
	if !strings.Contains(stashes[0].Message, "WIP: settings refactor") {
		t.Fatalf("expected stash message to contain custom note, got %q", stashes[0].Message)
	}
	if stashes[0].Branch != "main" {
		t.Fatalf("expected stash branch main, got %q", stashes[0].Branch)
	}

	// ShowStashDiff should contain both tracked and untracked changes.
	diff, err := ShowStashDiff(ctx, dir, "stash@{0}", "")
	if err != nil {
		t.Fatalf("ShowStashDiff: %v", err)
	}
	if !strings.Contains(diff, "+line2") || !strings.Contains(diff, "untracked.txt") {
		t.Fatalf("ShowStashDiff missing expected changes:\n%s", diff)
	}

	// Apply (keep stash in stack).
	if _, err := ApplyStash(ctx, dir, "stash@{0}", false); err != nil {
		t.Fatalf("ApplyStash apply: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil || !strings.Contains(string(data), "line2") {
		t.Fatalf("ApplyStash did not restore a.txt: %q err=%v", string(data), err)
	}
	stashes, err = ListStashes(ctx, dir)
	if err != nil || len(stashes) != 1 {
		t.Fatalf("ApplyStash(pop=false) should retain stash, got %d err=%v", len(stashes), err)
	}

	// Drop the stash.
	if _, err := DropStash(ctx, dir, "stash@{0}"); err != nil {
		t.Fatalf("DropStash: %v", err)
	}
	stashes, err = ListStashes(ctx, dir)
	if err != nil || len(stashes) != 0 {
		t.Fatalf("expected 0 stashes after drop, got %d err=%v", len(stashes), err)
	}

	// Push again and test pop.
	if _, err := PushStash(ctx, dir, "pop me", true); err != nil {
		t.Fatalf("PushStash 2: %v", err)
	}
	if _, err := ApplyStash(ctx, dir, "stash@{0}", true); err != nil {
		t.Fatalf("ApplyStash pop: %v", err)
	}
	stashes, err = ListStashes(ctx, dir)
	if err != nil || len(stashes) != 0 {
		t.Fatalf("expected 0 stashes after pop, got %d err=%v", len(stashes), err)
	}
}

func TestStashRejectsInvalidRefs(t *testing.T) {
	dir := initTestRepo(t)
	ctx := context.Background()
	invalidRefs := []string{
		"",
		"--all",
		"-p",
		"stash@{-1}",
		"stash@{0} --force",
		"stash@{abc}",
		"HEAD",
		"stash@{0}\n--exec",
	}
	for _, ref := range invalidRefs {
		if _, err := ShowStashDiff(ctx, dir, ref, ""); err == nil {
			t.Fatalf("ShowStashDiff accepted invalid ref %q", ref)
		}
		if _, err := ApplyStash(ctx, dir, ref, false); err == nil {
			t.Fatalf("ApplyStash accepted invalid ref %q", ref)
		}
		if _, err := DropStash(ctx, dir, ref); err == nil {
			t.Fatalf("DropStash accepted invalid ref %q", ref)
		}
	}
}
