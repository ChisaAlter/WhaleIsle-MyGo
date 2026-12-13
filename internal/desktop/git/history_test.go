package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestListCommitsPaginationAndShowCommitDiff(t *testing.T) {
	dir := initTestRepo(t)
	ctx := context.Background()

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(gitChildEnv(), "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	// Create 4 additional commits (total 5).
	for i := 2; i <= 5; i++ {
		name := fmt.Sprintf("file%d.txt", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fmt.Sprintf("content %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", name)
		run("commit", "-m", fmt.Sprintf("commit %d", i))
	}

	// First page: limit=3, skip=0 -> 3 entries, hasMore=true.
	page1, hasMore1, err := ListCommits(ctx, dir, 3, 0)
	if err != nil {
		t.Fatalf("ListCommits page1: %v", err)
	}
	if len(page1) != 3 || !hasMore1 {
		t.Fatalf("page1 len=%d hasMore=%v, want 3 true", len(page1), hasMore1)
	}
	if page1[0].Subject != "commit 5" || page1[2].Subject != "commit 3" {
		t.Fatalf("unexpected page1 subjects: %+v", page1)
	}
	if page1[0].Author != "Test User" || page1[0].ShortHash == "" || page1[0].RelativeTime == "" {
		t.Fatalf("missing commit metadata: %+v", page1[0])
	}

	// Second page: limit=3, skip=3 -> 2 entries, hasMore=false.
	page2, hasMore2, err := ListCommits(ctx, dir, 3, 3)
	if err != nil {
		t.Fatalf("ListCommits page2: %v", err)
	}
	if len(page2) != 2 || hasMore2 {
		t.Fatalf("page2 len=%d hasMore=%v, want 2 false", len(page2), hasMore2)
	}
	if page2[0].Subject != "commit 2" || page2[1].Subject != "initial commit" {
		t.Fatalf("unexpected page2 subjects: %+v", page2)
	}

	// ShowCommitDiff for commit 5.
	diff, err := ShowCommitDiff(ctx, dir, page1[0].Hash, "")
	if err != nil {
		t.Fatalf("ShowCommitDiff: %v", err)
	}
	if !strings.Contains(diff, "file5.txt") || !strings.Contains(diff, "+content 5") {
		t.Fatalf("ShowCommitDiff missing expected patch:\n%s", diff)
	}

	// ShowCommitDiff with path filter.
	filtered, err := ShowCommitDiff(ctx, dir, page1[0].Hash, "a.txt")
	if err != nil {
		t.Fatalf("ShowCommitDiff filtered: %v", err)
	}
	if strings.TrimSpace(filtered) != "" {
		t.Fatalf("expected empty diff for untouched path, got:\n%s", filtered)
	}
}

func TestListCommitsUnbornHeadReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = dir
	cmd.Env = append(gitChildEnv(), "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	entries, hasMore, err := ListCommits(context.Background(), dir, 30, 0)
	if err != nil {
		t.Fatalf("ListCommits unborn HEAD: %v", err)
	}
	if len(entries) != 0 || hasMore {
		t.Fatalf("expected empty unborn HEAD, got %d hasMore=%v", len(entries), hasMore)
	}
}

func TestShowCommitDiffRejectsInvalidHashes(t *testing.T) {
	dir := initTestRepo(t)
	ctx := context.Background()
	for _, bad := range []string{"", "abc", "--stat", "HEAD", "1234..5678", "zzzzzz", "abcdef --stat"} {
		if _, err := ShowCommitDiff(ctx, dir, bad, ""); err == nil {
			t.Fatalf("ShowCommitDiff accepted invalid hash %q", bad)
		}
	}
}
