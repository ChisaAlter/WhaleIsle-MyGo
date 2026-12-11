package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func splitTestHunks(diffText string) []string {
	lines := strings.Split(strings.TrimSuffix(diffText, "\n"), "\n")
	var header []string
	var hunks [][]string
	var cur []string
	inHunk := false
	for _, line := range lines {
		if strings.HasPrefix(line, "@@") {
			if inHunk && len(cur) > 0 {
				hunks = append(hunks, cur)
			}
			inHunk = true
			cur = []string{line}
			continue
		}
		if !inHunk {
			header = append(header, line)
		} else {
			cur = append(cur, line)
		}
	}
	if inHunk && len(cur) > 0 {
		hunks = append(hunks, cur)
	}
	out := make([]string, 0, len(hunks))
	for _, h := range hunks {
		combined := append(append([]string(nil), header...), h...)
		out = append(out, strings.Join(combined, "\n")+"\n")
	}
	return out
}

func multiHunkFixture(t *testing.T) (string, func(...string) string, func(string, string)) {
	t.Helper()
	root, run, write := diffFixture(t)
	var base []string
	for i := 1; i <= 30; i++ {
		base = append(base, "line-"+string(rune('A'+(i-1)%26))+"-"+strings.Repeat("x", 2))
	}
	base[0] = "alpha-orig"
	base[14] = "middle-orig"
	base[29] = "omega-orig"
	write("multi.txt", strings.Join(base, "\n")+"\n")
	run("add", "multi.txt")
	run("commit", "-m", "add multi")

	edited := append([]string(nil), base...)
	edited[0] = "alpha-new"
	edited[14] = "middle-new"
	edited[29] = "omega-new"
	write("multi.txt", strings.Join(edited, "\n")+"\n")
	return root, run, write
}

func TestStageAndUnstageSingleHunkPreservesOtherHunks(t *testing.T) {
	root, run, _ := multiHunkFixture(t)
	unstaged := run("diff", "--no-color", "--", "multi.txt")
	hunks := splitTestHunks(unstaged)
	if len(hunks) != 3 {
		t.Fatalf("expected 3 hunks, got %d:\n%s", len(hunks), unstaged)
	}

	if err := StageHunk(root, "multi.txt", hunks[0]); err != nil {
		t.Fatalf("StageHunk failed: %v", err)
	}
	staged := run("diff", "--cached", "--no-color", "--", "multi.txt")
	if !strings.Contains(staged, "+alpha-new") || strings.Contains(staged, "+middle-new") || strings.Contains(staged, "+omega-new") {
		t.Fatalf("staged diff did not isolate hunk 0:\n%s", staged)
	}
	remaining := run("diff", "--no-color", "--", "multi.txt")
	if strings.Contains(remaining, "+alpha-new") || !strings.Contains(remaining, "+middle-new") || !strings.Contains(remaining, "+omega-new") {
		t.Fatalf("unstaged diff did not preserve hunks 1 and 2:\n%s", remaining)
	}

	stagedHunks := splitTestHunks(staged)
	if len(stagedHunks) != 1 {
		t.Fatalf("expected 1 staged hunk, got %d", len(stagedHunks))
	}
	if err := UnstageHunk(root, "multi.txt", stagedHunks[0]); err != nil {
		t.Fatalf("UnstageHunk failed: %v", err)
	}
	if got := strings.TrimSpace(run("diff", "--cached", "--no-color", "--", "multi.txt")); got != "" {
		t.Fatalf("expected empty staged diff after unstage, got:\n%s", got)
	}
	content, err := os.ReadFile(filepath.Join(root, "multi.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "alpha-new") || !strings.Contains(string(content), "middle-new") || !strings.Contains(string(content), "omega-new") {
		t.Fatalf("unstage modified working tree contents:\n%s", string(content))
	}
}

func TestDiscardHunkReviewedRevertsOnlyTargetHunkAndRejectsDrift(t *testing.T) {
	root, run, write := multiHunkFixture(t)
	unstaged := run("diff", "--no-color", "--", "multi.txt")
	hunks := splitTestHunks(unstaged)
	if len(hunks) != 3 {
		t.Fatalf("expected 3 hunks, got %d", len(hunks))
	}

	// Stage hunk 0 first to confirm discarding hunk 1 preserves staged changes too.
	if err := StageHunk(root, "multi.txt", hunks[0]); err != nil {
		t.Fatal(err)
	}
	remaining := splitTestHunks(run("diff", "--no-color", "--", "multi.txt"))
	if len(remaining) != 2 {
		t.Fatalf("expected 2 unstaged hunks, got %d", len(remaining))
	}

	plan, err := PrepareDiscardHunkContext(context.Background(), root, "multi.txt", remaining[0])
	if err != nil {
		t.Fatalf("PrepareDiscardHunkContext failed: %v", err)
	}
	if plan.Path != "multi.txt" || !strings.HasPrefix(plan.Header, "@@") {
		t.Fatalf("unexpected plan metadata: %+v", plan)
	}

	// Simulate an external edit after review: DiscardHunkReviewed must reject drift.
	raw, err := os.ReadFile(filepath.Join(root, "multi.txt"))
	if err != nil {
		t.Fatal(err)
	}
	write("multi.txt", strings.Replace(string(raw), "omega-new", "omega-external", 1))
	if err := DiscardHunkReviewed(root, plan); err == nil {
		t.Fatal("expected DiscardHunkReviewed to reject file drift after review")
	}

	// Restore and re-prepare, then discard middle hunk cleanly.
	write("multi.txt", string(raw))
	plan, err = PrepareDiscardHunkContext(context.Background(), root, "multi.txt", remaining[0])
	if err != nil {
		t.Fatalf("re-prepare failed: %v", err)
	}
	if err := DiscardHunkReviewed(root, plan); err != nil {
		t.Fatalf("DiscardHunkReviewed failed: %v", err)
	}

	after, err := os.ReadFile(filepath.Join(root, "multi.txt"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(after)
	if !strings.Contains(text, "alpha-new") {
		t.Fatalf("staged hunk 0 was lost:\n%s", text)
	}
	if !strings.Contains(text, "middle-orig") || strings.Contains(text, "middle-new") {
		t.Fatalf("middle hunk was not reverted:\n%s", text)
	}
	if !strings.Contains(text, "omega-new") {
		t.Fatalf("remaining hunk 2 was lost:\n%s", text)
	}
}

func TestHunkPrimitivesRejectInvalidInputs(t *testing.T) {
	root, _, write := diffFixture(t)
	write("untracked.txt", "hello\n")

	if err := StageHunk(root, "../escape.txt", "@@ -1 +1 @@\n-a\n+b\n"); err == nil {
		t.Error("StageHunk accepted path traversal")
	}
	if err := UnstageHunk(root, "a.txt", "   "); err == nil {
		t.Error("UnstageHunk accepted empty patch")
	}
	if _, err := PrepareDiscardHunkContext(context.Background(), root, "untracked.txt", "diff --git a/untracked.txt b/untracked.txt\n--- a/untracked.txt\n+++ b/untracked.txt\n@@ -1 +1 @@\n-a\n+b\n"); err == nil {
		t.Error("PrepareDiscardHunkContext accepted untracked file")
	}
	if err := DiscardHunkReviewed(root, HunkDiscardPlan{Path: "a.txt", Patch: "@@ -1 +1 @@\n"}); err == nil {
		t.Error("DiscardHunkReviewed accepted unreviewed plan without token")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PrepareDiscardHunkContext(canceled, root, "a.txt", "patch"); err == nil {
		t.Error("PrepareDiscardHunkContext ignored canceled context")
	}
}
