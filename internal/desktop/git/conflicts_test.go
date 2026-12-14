package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func runGitAllowFail(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = nonInteractiveGitEnv()
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func setupMergeConflictRepo(t *testing.T) string {
	t.Helper()
	dir := initNamedBranchRepo(t, "main")
	commitFileTB(t, dir, "app.txt", "header\nline-a\nc1\nc2\nc3\nc4\nc5\nline-b\nfooter\n", "base")
	runGitTB(t, dir, "checkout", "-b", "feature")
	commitFileTB(t, dir, "app.txt", "header\nfeature-a\nc1\nc2\nc3\nc4\nc5\nfeature-b\nfooter\n", "feature edit")
	runGitTB(t, dir, "checkout", "main")
	commitFileTB(t, dir, "app.txt", "header\nmain-a\nc1\nc2\nc3\nc4\nc5\nmain-b\nfooter\n", "main edit")
	_, err := runGitAllowFail(t, dir, "merge", "feature")
	if err == nil {
		t.Fatal("expected merge conflict, but merge succeeded")
	}
	return dir
}

func TestChangeConflictClassification(t *testing.T) {
	cases := []struct {
		xy         string
		conflicted bool
		kind       string
		staged     bool
		unstaged   bool
	}{
		{"UU", true, "both-modified", false, false},
		{"AA", true, "both-added", false, false},
		{"DD", true, "both-deleted", false, false},
		{"AU", true, "added-by-us", false, false},
		{"UA", true, "added-by-them", false, false},
		{"DU", true, "deleted-by-us", false, false},
		{"UD", true, "deleted-by-them", false, false},
		{"M ", false, "", true, false},
		{" M", false, "", false, true},
		{"MM", false, "", true, true},
		{"A ", false, "", true, false},
		{"??", false, "", false, true},
	}
	for _, tc := range cases {
		c := Change{Path: "file.txt", Index: tc.xy[0], Worktree: tc.xy[1]}
		if c.Conflicted() != tc.conflicted {
			t.Errorf("%q Conflicted() = %v, want %v", tc.xy, c.Conflicted(), tc.conflicted)
		}
		if c.ConflictKind() != tc.kind {
			t.Errorf("%q ConflictKind() = %q, want %q", tc.xy, c.ConflictKind(), tc.kind)
		}
		if c.Staged() != tc.staged {
			t.Errorf("%q Staged() = %v, want %v", tc.xy, c.Staged(), tc.staged)
		}
		if c.Unstaged() != tc.unstaged {
			t.Errorf("%q Unstaged() = %v, want %v", tc.xy, c.Unstaged(), tc.unstaged)
		}
	}
}

func TestParseConflictHunksTwoWayAndDiff3(t *testing.T) {
	twoWay := "before\n<<<<<<< HEAD\nours1\nours2\n=======\ntheirs1\n>>>>>>> feature\nafter\n"
	hunks := ParseConflictHunks(twoWay)
	if len(hunks) != 1 {
		t.Fatalf("got %d hunks, want 1", len(hunks))
	}
	h := hunks[0]
	if h.StartLine != 2 || h.SepLine != 5 || h.EndLine != 7 || h.BaseLine != 0 {
		t.Fatalf("unexpected hunk lines: %+v", h)
	}
	if h.OursLabel != "HEAD" || h.TheirsLabel != "feature" {
		t.Fatalf("unexpected labels: ours=%q theirs=%q", h.OursLabel, h.TheirsLabel)
	}
	if strings.Join(h.OursLines, ",") != "ours1,ours2" || strings.Join(h.TheirsLines, ",") != "theirs1" {
		t.Fatalf("unexpected bodies: ours=%v theirs=%v", h.OursLines, h.TheirsLines)
	}

	diff3 := "top\r\n<<<<<<< HEAD\r\nours\r\n||||||| base\r\nancestor\r\n=======\r\ntheirs\r\n>>>>>>> topic\r\nbottom\r\n"
	hunks3 := ParseConflictHunks(diff3)
	if len(hunks3) != 1 {
		t.Fatalf("got %d diff3 hunks, want 1", len(hunks3))
	}
	h3 := hunks3[0]
	if h3.StartLine != 2 || h3.BaseLine != 4 || h3.SepLine != 6 || h3.EndLine != 8 {
		t.Fatalf("unexpected diff3 lines: %+v", h3)
	}
	if h3.BaseLabel != "base" || strings.Join(h3.BaseLines, ",") != "ancestor" {
		t.Fatalf("unexpected diff3 base: label=%q lines=%v", h3.BaseLabel, h3.BaseLines)
	}

	// Verify CRLF preservation when resolving a diff3 hunk.
	resolved, err := applyConflictHunkChoice(diff3, h3, ConflictBoth)
	if err != nil {
		t.Fatalf("applyConflictHunkChoice failed: %v", err)
	}
	want := "top\r\nours\r\ntheirs\r\nbottom\r\n"
	if resolved != want {
		t.Fatalf("resolved CRLF = %q, want %q", resolved, want)
	}

	// Unclosed markers should be ignored safely.
	unclosed := "<<<<<<< HEAD\nonly ours\n=======\nno end\n"
	if got := ParseConflictHunks(unclosed); len(got) != 0 {
		t.Fatalf("expected 0 hunks for unclosed conflict, got %d", len(got))
	}
}

func TestRepositoryStatusOperationStatesAndConflicts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	ctx := context.Background()

	t.Run("merge conflict", func(t *testing.T) {
		dir := setupMergeConflictRepo(t)
		st, err := ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus: %v", err)
		}
		if st.Operation != OperationMerge {
			t.Fatalf("Operation = %q, want %q", st.Operation, OperationMerge)
		}
		if st.ConflictedCount != 1 {
			t.Fatalf("ConflictedCount = %d, want 1", st.ConflictedCount)
		}
		if !st.Dirty {
			t.Fatal("expected Dirty = true during merge conflict")
		}
		if st.CanPush() || st.CanCreatePR() {
			t.Fatal("CanPush and CanCreatePR must be false during merge conflict")
		}
	})

	t.Run("rebase conflict with summary", func(t *testing.T) {
		dir := initNamedBranchRepo(t, "main")
		commitFileTB(t, dir, "r.txt", "base\n", "base")
		runGitTB(t, dir, "checkout", "-b", "topic")
		commitFileTB(t, dir, "r.txt", "topic-1\n", "topic 1")
		commitFileTB(t, dir, "extra.txt", "topic-2\n", "topic 2")
		runGitTB(t, dir, "checkout", "main")
		commitFileTB(t, dir, "r.txt", "main-1\n", "main 1")
		runGitTB(t, dir, "checkout", "topic")
		_, err := runGitAllowFail(t, dir, "rebase", "main")
		if err == nil {
			t.Fatal("expected rebase conflict")
		}
		st, err := ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus: %v", err)
		}
		if st.Operation != OperationRebase {
			t.Fatalf("Operation = %q, want %q", st.Operation, OperationRebase)
		}
		if st.OperationSummary != "1/2" {
			t.Fatalf("OperationSummary = %q, want %q", st.OperationSummary, "1/2")
		}
		if st.ConflictedCount != 1 {
			t.Fatalf("ConflictedCount = %d, want 1", st.ConflictedCount)
		}
	})

	t.Run("cherry-pick conflict", func(t *testing.T) {
		dir := initNamedBranchRepo(t, "main")
		commitFileTB(t, dir, "cp.txt", "base\n", "base")
		runGitTB(t, dir, "checkout", "-b", "side")
		commitFileTB(t, dir, "cp.txt", "side\n", "side change")
		sideHash := runGitTB(t, dir, "rev-parse", "HEAD")
		runGitTB(t, dir, "checkout", "main")
		commitFileTB(t, dir, "cp.txt", "main\n", "main change")
		_, err := runGitAllowFail(t, dir, "cherry-pick", sideHash)
		if err == nil {
			t.Fatal("expected cherry-pick conflict")
		}
		st, err := ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus: %v", err)
		}
		if st.Operation != OperationCherryPick {
			t.Fatalf("Operation = %q, want %q", st.Operation, OperationCherryPick)
		}
		if st.ConflictedCount != 1 {
			t.Fatalf("ConflictedCount = %d, want 1", st.ConflictedCount)
		}
	})

	t.Run("revert conflict", func(t *testing.T) {
		dir := initNamedBranchRepo(t, "main")
		commitFileTB(t, dir, "rv.txt", "v1\n", "c1")
		commitFileTB(t, dir, "rv.txt", "v2\n", "c2")
		c2 := runGitTB(t, dir, "rev-parse", "HEAD")
		commitFileTB(t, dir, "rv.txt", "v3\n", "c3")
		_, err := runGitAllowFail(t, dir, "revert", c2)
		if err == nil {
			t.Fatal("expected revert conflict")
		}
		st, err := ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus: %v", err)
		}
		if st.Operation != OperationRevert {
			t.Fatalf("Operation = %q, want %q", st.Operation, OperationRevert)
		}
		if st.ConflictedCount != 1 {
			t.Fatalf("ConflictedCount = %d, want 1", st.ConflictedCount)
		}
	})
}

func TestResolveConflictHunkAndContinueMerge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	ctx := context.Background()
	dir := setupMergeConflictRepo(t)

	// DiffConflictsContext should include app.txt with conflict markers.
	diffOut, err := DiffConflictsContext(ctx, dir, "")
	if err != nil {
		t.Fatalf("DiffConflictsContext: %v", err)
	}
	if !strings.Contains(diffOut, "diff --git a/app.txt b/app.txt") || !strings.Contains(diffOut, "<<<<<<<") {
		t.Fatalf("DiffConflictsContext missing expected conflict patch:\n%s", diffOut)
	}

	cf, err := ReadConflictFile(ctx, dir, "app.txt")
	if err != nil {
		t.Fatalf("ReadConflictFile: %v", err)
	}
	if len(cf.Hunks) != 2 {
		t.Fatalf("got %d hunks, want 2", len(cf.Hunks))
	}

	// Stale token must be rejected.
	if _, err := ResolveConflictHunk(ctx, dir, "app.txt", 0, ConflictOurs, "bad-token"); !errors.Is(err, ErrConflictStale) {
		t.Fatalf("expected ErrConflictStale, got %v", err)
	}

	// Resolve first hunk with ours.
	after1, err := ResolveConflictHunk(ctx, dir, "app.txt", 0, ConflictOurs, cf.Token)
	if err != nil {
		t.Fatalf("ResolveConflictHunk(0): %v", err)
	}
	if len(after1.Hunks) != 1 {
		t.Fatalf("expected 1 remaining hunk, got %d", len(after1.Hunks))
	}

	// Resolve second hunk with both; last hunk auto-stages the file.
	after2, err := ResolveConflictHunk(ctx, dir, "app.txt", 0, ConflictBoth, after1.Token)
	if err != nil {
		t.Fatalf("ResolveConflictHunk(last): %v", err)
	}
	if len(after2.Hunks) != 0 {
		t.Fatalf("expected 0 remaining hunks, got %d", len(after2.Hunks))
	}

	data, err := os.ReadFile(filepath.Join(dir, "app.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantContent := "header\nmain-a\nc1\nc2\nc3\nc4\nc5\nmain-b\nfeature-b\nfooter\n"
	if string(data) != wantContent {
		t.Fatalf("file content =\n%q\nwant:\n%q", string(data), wantContent)
	}

	// Status should now show 0 conflicts but merge still in progress.
	st, err := ReadRepositoryStatus(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Operation != OperationMerge || st.ConflictedCount != 0 {
		t.Fatalf("status = (%q, %d), want (merge, 0)", st.Operation, st.ConflictedCount)
	}

	// ContinueOperation completes the merge commit non-interactively.
	if _, err := ContinueOperation(ctx, dir); err != nil {
		t.Fatalf("ContinueOperation: %v", err)
	}
	stAfter, err := ReadRepositoryStatus(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if stAfter.Operation != OperationNone || stAfter.ConflictedCount != 0 {
		t.Fatalf("status after continue = (%q, %d), want (none, 0)", stAfter.Operation, stAfter.ConflictedCount)
	}
}

func TestResolveConflictFileAndAbort(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	ctx := context.Background()

	t.Run("accept theirs and continue", func(t *testing.T) {
		dir := setupMergeConflictRepo(t)
		cf, err := ReadConflictFile(ctx, dir, "app.txt")
		if err != nil {
			t.Fatal(err)
		}
		if err := ResolveConflictFile(ctx, dir, "app.txt", ConflictTheirs, cf.Token); err != nil {
			t.Fatalf("ResolveConflictFile(theirs): %v", err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "app.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "feature-a") || strings.Contains(string(data), "main-a") {
			t.Fatalf("unexpected content after theirs: %q", string(data))
		}
		if _, err := ContinueOperation(ctx, dir); err != nil {
			t.Fatalf("ContinueOperation: %v", err)
		}
	})

	t.Run("delete file", func(t *testing.T) {
		dir := setupMergeConflictRepo(t)
		cf, err := ReadConflictFile(ctx, dir, "app.txt")
		if err != nil {
			t.Fatal(err)
		}
		if err := ResolveConflictFile(ctx, dir, "app.txt", ConflictDelete, cf.Token); err != nil {
			t.Fatalf("ResolveConflictFile(delete): %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "app.txt")); !os.IsNotExist(err) {
			t.Fatalf("expected app.txt to be deleted, stat err = %v", err)
		}
	})

	t.Run("abort merge", func(t *testing.T) {
		dir := setupMergeConflictRepo(t)
		if _, err := AbortOperation(ctx, dir); err != nil {
			t.Fatalf("AbortOperation: %v", err)
		}
		st, err := ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if st.Operation != OperationNone || st.ConflictedCount != 0 {
			t.Fatalf("status after abort = (%q, %d), want (none, 0)", st.Operation, st.ConflictedCount)
		}
		// Calling ContinueOperation with no operation in progress returns ErrNoInProgressOperation.
		if _, err := ContinueOperation(ctx, dir); !errors.Is(err, ErrNoInProgressOperation) {
			t.Fatalf("expected ErrNoInProgressOperation, got %v", err)
		}
	})

	t.Run("manual edit and mark resolved plus progress failure details", func(t *testing.T) {
		dir := setupMergeConflictRepo(t)
		// Continuing while unresolved must fail and record details on Progress.
		prog := NewProgress(dir, "Continuing", nil)
		pCtx := WithProgress(ctx, prog)
		if _, err := ContinueOperation(pCtx, dir); err == nil {
			t.Fatal("expected ContinueOperation to fail while conflicts remain")
		}
		if strings.TrimSpace(prog.View().Details) == "" {
			t.Fatal("expected failure details to be recorded on Progress")
		}

		// Manual edit + MarkConflictResolved.
		if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("manual\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := MarkConflictResolved(ctx, dir, "app.txt"); err != nil {
			t.Fatalf("MarkConflictResolved: %v", err)
		}
		if _, err := ContinueOperation(ctx, dir); err != nil {
			t.Fatalf("ContinueOperation after MarkConflictResolved: %v", err)
		}
	})
}

func TestConflictPathSecurityBoundaries(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	ctx := context.Background()
	dir := setupMergeConflictRepo(t)

	if err := os.MkdirAll(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"",
		".",
		"../outside.txt",
		".git/HEAD",
		"a/.git/config",
		"subdir",
		"a\\b.txt",
		"c:evil.txt",
		filepath.Join(dir, "app.txt"),
	} {
		if _, err := ReadConflictFile(ctx, dir, bad); err == nil {
			t.Errorf("ReadConflictFile(%q) succeeded, want error", bad)
		}
		if err := MarkConflictResolved(ctx, dir, bad); err == nil {
			t.Errorf("MarkConflictResolved(%q) succeeded, want error", bad)
		}
	}

	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(filepath.Join(dir, "app.txt"), link); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConflictFile(ctx, dir, "link.txt"); err == nil {
			t.Fatal("ReadConflictFile allowed symlink, want error")
		}
	}
}
