package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewedHunkRoundTripPreservesWorktreeAndOtherStaging(t *testing.T) {
	root := makeHunkTestRepo(t)
	putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(false))
	putHunkTestFile(t, root, "other.txt", "unrelated staged change\n")
	hunkTestGit(t, root, "add", "--", "other.txt")
	ctx := t.Context()
	for i := 0; i < 2; i++ {
		patch := readHunkTestPatch(t, root, false)
		review, err := PrepareHunkReview(ctx, root, "notes.txt", patch, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplyReviewedHunk(ctx, review); err != nil {
			t.Fatal(err)
		}
		staged := readHunkTestPatch(t, root, true)
		unstaged := readHunkTestPatch(t, root, false)
		if !strings.Contains(staged, "first addition") || (i == 0 && (strings.Contains(staged, "last replacement") || !strings.Contains(unstaged, "last replacement"))) {
			t.Fatalf("wrong staged and unstaged portions: staged=%q unstaged=%q", staged, unstaged)
		}
	}
	putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(true))
	worktree := shadowHunkTestFile(t, root, "notes.txt")
	stagedBefore := readHunkTestPatch(t, root, true)
	// The first hunk adds a line and moves all subsequent new-side coordinates.
	// Reversing it must still leave the later staged hunk at its correct location.
	review, err := PrepareHunkReview(ctx, root, "notes.txt", stagedBefore, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyReviewedHunk(ctx, review); err != nil {
		t.Fatal(err)
	}
	staged := readHunkTestPatch(t, root, true)
	unstaged := readHunkTestPatch(t, root, false)
	if strings.Contains(staged, "first addition") || !strings.Contains(staged, "last replacement") ||
		!strings.Contains(unstaged, "first addition") || !strings.Contains(unstaged, "unstaged third change") {
		t.Fatalf("unstage touched a different hunk: staged=%q unstaged=%q", staged, unstaged)
	}
	if !bytes.Equal(worktree, shadowHunkTestFile(t, root, "notes.txt")) {
		t.Fatal("worktree changed")
	}
	if got := hunkTestGit(t, root, "show", ":other.txt"); got != "unrelated staged change\n" {
		t.Fatalf("an unrelated index entry changed: %q", got)
	}
}

func TestReviewedHunkRefusesStaleIndexAndUnshownWorktree(t *testing.T) {
	for _, which := range []string{"index", "unstaged side of a staged review", "already stale at review"} {
		t.Run(which, func(t *testing.T) {
			root := makeHunkTestRepo(t)
			ctx := t.Context()
			putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(false))
			staged := which == "unstaged side of a staged review"
			if staged {
				hunkTestGit(t, root, "add", "--", "notes.txt")
			}
			patch := readHunkTestPatch(t, root, staged)
			if which == "already stale at review" {
				putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(true))
				if _, err := PrepareHunkReview(ctx, root, "notes.txt", patch, 0, false); !errors.Is(err, ErrHunkStale) {
					t.Fatalf("stale displayed selection accepted: %v", err)
				}
				return
			}
			review, err := PrepareHunkReview(ctx, root, "notes.txt", patch, 0, staged)
			if err != nil {
				t.Fatal(err)
			}
			if staged {
				putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(true))
				if after := readHunkTestPatch(t, root, true); after != patch {
					t.Fatal("test must mutate only the unshown working side")
				}
			} else {
				putHunkTestFile(t, root, "other.txt", "added independently after review\n")
				hunkTestGit(t, root, "add", "--", "other.txt")
			}
			index := shadowHunkTestFile(t, root, ".git/index")
			worktree := shadowHunkTestFile(t, root, "notes.txt")
			if err := ApplyReviewedHunk(ctx, review); !errors.Is(err, ErrHunkStale) {
				t.Fatalf("stale %s accepted: %v", which, err)
			}
			if !bytes.Equal(index, shadowHunkTestFile(t, root, ".git/index")) || !bytes.Equal(worktree, shadowHunkTestFile(t, root, "notes.txt")) {
				t.Fatal("stale rejection modified the index or worktree")
			}
		})
	}
}

func TestReviewedHunkFileHeaderRejectsBinaryRenameAndAddition(t *testing.T) {
	for _, source := range []string{
		"diff --git a/notes.txt b/notes.txt\nindex 1..2 100644\nBinary files a/notes.txt and b/notes.txt differ\n",
		"diff --git a/old.txt b/notes.txt\nsimilarity index 95%\nrename from old.txt\nrename to notes.txt\n--- a/old.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-old\n+new\n",
		"diff --git a/notes.txt b/notes.txt\nnew file mode 100644\nindex 0..2\n--- /dev/null\n+++ b/notes.txt\n@@ -0,0 +1 @@\n+new\n",
	} {
		if CanReviewHunkSource("notes.txt", source) {
			t.Fatalf("unsupported patch offered an action: %q", source)
		}
	}
}

func TestDiscardReviewedHunkPreservesOtherHunksAndIndex(t *testing.T) {
	root := makeHunkTestRepo(t)
	ctx := t.Context()
	// Stage one change on line 03 first so the index differs from HEAD.
	stagedContent := strings.Replace(baselineHunkTestFile(), "line 03\n", "line 03\nstaged keep\n", 1)
	putHunkTestFile(t, root, "notes.txt", stagedContent)
	hunkTestGit(t, root, "add", "--", "notes.txt")
	putHunkTestFile(t, root, "other.txt", "unrelated staged change\n")
	hunkTestGit(t, root, "add", "--", "other.txt")

	// Add 3 unstaged hunks on top of the staged content (lines ~10, ~28, ~49).
	workContent := strings.Replace(stagedContent, "line 10\n", "unstaged hunk one\n", 1)
	workContent = strings.Replace(workContent, "line 28\n", "unstaged hunk two\n", 1)
	workContent = strings.Replace(workContent, "line 49\n", "unstaged hunk three\n", 1)
	putHunkTestFile(t, root, "notes.txt", workContent)

	indexBefore := shadowHunkTestFile(t, root, ".git/index")
	patch := readHunkTestPatch(t, root, false)

	// Prepare and discard only the second hunk (ordinal 1).
	review, err := PrepareHunkDiscard(ctx, root, "notes.txt", patch, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Cross-action guard: ApplyReviewedHunk must reject a discard plan.
	if err := ApplyReviewedHunk(ctx, review); !errors.Is(err, ErrHunkUnsupported) {
		t.Fatalf("ApplyReviewedHunk accepted discard plan: %v", err)
	}
	if err := DiscardReviewedHunk(ctx, review); err != nil {
		t.Fatal(err)
	}

	gotWork := string(shadowHunkTestFile(t, root, "notes.txt"))
	if !strings.Contains(gotWork, "staged keep") {
		t.Fatalf("discard lost staged content in worktree: %q", gotWork)
	}
	if !strings.Contains(gotWork, "unstaged hunk one") || !strings.Contains(gotWork, "unstaged hunk three") {
		t.Fatalf("discard touched other unstaged hunks: %q", gotWork)
	}
	if strings.Contains(gotWork, "unstaged hunk two") || !strings.Contains(gotWork, "line 28\n") {
		t.Fatalf("selected hunk was not reverted: %q", gotWork)
	}
	if !bytes.Equal(indexBefore, shadowHunkTestFile(t, root, ".git/index")) {
		t.Fatal("single-hunk discard modified the Git index")
	}
	if got := hunkTestGit(t, root, "show", ":other.txt"); got != "unrelated staged change\n" {
		t.Fatalf("unrelated index entry changed: %q", got)
	}
}

func TestDiscardReviewedHunkRefusesConcurrentDrift(t *testing.T) {
	for _, drift := range []string{"worktree", "index", "head"} {
		t.Run(drift, func(t *testing.T) {
			root := makeHunkTestRepo(t)
			ctx := t.Context()
			putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(false))
			patch := readHunkTestPatch(t, root, false)
			review, err := PrepareHunkDiscard(ctx, root, "notes.txt", patch, 0)
			if err != nil {
				t.Fatal(err)
			}
			switch drift {
			case "worktree":
				putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(true))
			case "index":
				putHunkTestFile(t, root, "other.txt", "staged drift\n")
				hunkTestGit(t, root, "add", "--", "other.txt")
			case "head":
				putHunkTestFile(t, root, "other.txt", "head drift\n")
				hunkTestGit(t, root, "add", "--", "other.txt")
				hooks := filepath.Join(root, ".git", "empty-hooks")
				hunkTestGit(t, root, "-c", "core.hooksPath="+hooks, "-c", "user.name=Local fixture",
					"-c", "user.email=fixture@example.invalid", "-c", "commit.gpgSign=false", "commit", "-qm", "drift")
			}
			worktreeBefore := shadowHunkTestFile(t, root, "notes.txt")
			if err := DiscardReviewedHunk(ctx, review); !errors.Is(err, ErrHunkStale) {
				t.Fatalf("stale %s drift accepted: %v", drift, err)
			}
			if !bytes.Equal(worktreeBefore, shadowHunkTestFile(t, root, "notes.txt")) {
				t.Fatalf("stale rejection modified working file on %s drift", drift)
			}
		})
	}
}

func TestPrepareHunkDiscardRejectsUnsafePathsAndStagePlanMismatch(t *testing.T) {
	root := makeHunkTestRepo(t)
	ctx := t.Context()
	putHunkTestFile(t, root, "notes.txt", changedHunkTestFile(false))
	patch := readHunkTestPatch(t, root, false)

	// Stage plan must be rejected by DiscardReviewedHunk.
	stageReview, err := PrepareHunkReview(ctx, root, "notes.txt", patch, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := DiscardReviewedHunk(ctx, stageReview); !errors.Is(err, ErrHunkUnsupported) {
		t.Fatalf("DiscardReviewedHunk accepted stage plan: %v", err)
	}

	// .git metadata path must be rejected.
	if _, err := PrepareHunkDiscard(ctx, root, ".git/config", patch, 0); err == nil {
		t.Fatal("expected .git metadata path to be rejected")
	}

	// Symlink replacement must be rejected.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte(changedHunkTestFile(false)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "notes.txt")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if _, err := PrepareHunkDiscard(ctx, root, "notes.txt", patch, 0); err == nil {
		t.Fatal("expected symlink target to be rejected")
	}
}

func readHunkTestPatch(t *testing.T, root string, staged bool) string {
	t.Helper()
	patch, err := DiffScopeContext(context.Background(), root, "notes.txt", staged)
	if err != nil {
		t.Fatal(err)
	}
	return patch
}

func makeHunkTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_TEMPLATE_DIR", t.TempDir())
	hunkTestGit(t, root, "init", "-q")
	hooks := filepath.Join(root, ".git", "empty-hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	hunkTestGit(t, root, "config", "--local", "core.autocrlf", "false")
	hunkTestGit(t, root, "config", "--local", "core.splitIndex", "false")
	hunkTestGit(t, root, "config", "--local", "diff.context", "3")
	hunkTestGit(t, root, "config", "--local", "diff.mnemonicPrefix", "false")
	putHunkTestFile(t, root, "notes.txt", baselineHunkTestFile())
	putHunkTestFile(t, root, "other.txt", "unrelated base\n")
	hunkTestGit(t, root, "add", "--", "notes.txt", "other.txt")
	hunkTestGit(t, root, "-c", "core.hooksPath="+hooks, "-c", "user.name=Local fixture",
		"-c", "user.email=fixture@example.invalid", "-c", "commit.gpgSign=false", "commit", "-qm", "fixture")
	return root
}

func hunkTestGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = root, gitChildEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func baselineHunkTestFile() string {
	var s strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&s, "line %02d\n", i)
	}
	return s.String()
}

func changedHunkTestFile(third bool) string {
	s := strings.Replace(baselineHunkTestFile(), "line 03\n", "line 03\nfirst addition\n", 1)
	s = strings.Replace(s, "line 49\n", "last replacement\n", 1)
	if third {
		s = strings.Replace(s, "line 28\n", "unstaged third change\n", 1)
	}
	return s
}

func putHunkTestFile(t *testing.T, root, path, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func shadowHunkTestFile(t *testing.T, root, name string) []byte {
	t.Helper()
	bytes, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return bytes
}
