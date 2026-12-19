package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBranchDeleteRenameAndCreateFromCommit(t *testing.T) {
	dir := initNamedBranchRepo(t, "main")
	commitFileTB(t, dir, "base.txt", "v1\n", "initial commit")
	baseHash := runGitTB(t, dir, "rev-parse", "HEAD")

	commitFileTB(t, dir, "base.txt", "v2\n", "second commit")

	ctx := context.Background()

	// Create branch from historical commit.
	if _, err := CreateBranchFromCommitContext(ctx, dir, "from-base", baseHash); err != nil {
		t.Fatalf("CreateBranchFromCommitContext: %v", err)
	}
	if got := runGitTB(t, dir, "branch", "--show-current"); got != "from-base" {
		t.Fatalf("current branch = %q, want from-base", got)
	}
	if got := runGitTB(t, dir, "rev-parse", "HEAD"); got != baseHash {
		t.Fatalf("HEAD = %q, want %q", got, baseHash)
	}

	// Reject invalid branch name and invalid commit hash.
	for _, badName := range []string{"", "--delete", "-f", "a..b", "bad.lock", "trailing/"} {
		if _, err := CreateBranchFromCommitContext(ctx, dir, badName, baseHash); err == nil {
			t.Fatalf("CreateBranchFromCommitContext accepted bad branch name %q", badName)
		}
		if _, err := DeleteBranchContext(ctx, dir, badName, false); err == nil {
			t.Fatalf("DeleteBranchContext accepted bad branch name %q", badName)
		}
		if _, err := RenameBranchContext(ctx, dir, "from-base", badName); err == nil {
			t.Fatalf("RenameBranchContext accepted bad branch name %q", badName)
		}
	}
	for _, badHash := range []string{"", "abc", "--stat", "HEAD", "1234..5678"} {
		if _, err := CreateBranchFromCommitContext(ctx, dir, "good-name", badHash); err == nil {
			t.Fatalf("CreateBranchFromCommitContext accepted bad hash %q", badHash)
		}
	}

	// Rename current branch.
	if _, err := RenameBranchContext(ctx, dir, "from-base", "renamed-base"); err != nil {
		t.Fatalf("RenameBranchContext: %v", err)
	}
	if got := runGitTB(t, dir, "branch", "--show-current"); got != "renamed-base" {
		t.Fatalf("current branch after rename = %q, want renamed-base", got)
	}
	// Reject rename to existing local branch.
	if _, err := RenameBranchContext(ctx, dir, "renamed-base", "main"); err == nil {
		t.Fatal("RenameBranchContext allowed colliding target branch name")
	}

	// Cannot delete current branch.
	if _, err := DeleteBranchContext(ctx, dir, "renamed-base", true); err == nil {
		t.Fatal("DeleteBranchContext allowed deleting currently checked-out branch")
	}

	// Add an unmerged commit on renamed-base, switch back to main.
	commitFileTB(t, dir, "unmerged.txt", "only here\n", "unmerged work")
	if _, err := SwitchBranchContext(ctx, dir, "main"); err != nil {
		t.Fatalf("SwitchBranchContext(main): %v", err)
	}

	// Safe delete (-d) must fail with ErrBranchNotFullyMerged.
	if _, err := DeleteBranchContext(ctx, dir, "renamed-base", false); !errors.Is(err, ErrBranchNotFullyMerged) {
		t.Fatalf("DeleteBranchContext(force=false) err = %v, want ErrBranchNotFullyMerged", err)
	}

	// Force delete (-D) must succeed.
	if _, err := DeleteBranchContext(ctx, dir, "renamed-base", true); err != nil {
		t.Fatalf("DeleteBranchContext(force=true): %v", err)
	}

	// Safe delete (-d) succeeds on a merged branch.
	if _, err := CreateBranchContext(ctx, dir, "merged-branch"); err != nil {
		t.Fatalf("CreateBranchContext: %v", err)
	}
	if _, err := SwitchBranchContext(ctx, dir, "main"); err != nil {
		t.Fatalf("SwitchBranchContext: %v", err)
	}
	if _, err := DeleteBranchContext(ctx, dir, "merged-branch", false); err != nil {
		t.Fatalf("DeleteBranchContext merged branch: %v", err)
	}
}

func TestBranchMergeAndRebaseCleanAndConflictRecovery(t *testing.T) {
	ctx := context.Background()

	t.Run("merge clean and conflict abort/continue", func(t *testing.T) {
		dir := initNamedBranchRepo(t, "main")
		commitFileTB(t, dir, "shared.txt", "line1\n", "base")

		runGitTB(t, dir, "checkout", "-b", "feat-clean")
		commitFileTB(t, dir, "clean.txt", "clean\n", "feat clean")

		runGitTB(t, dir, "checkout", "main")
		if _, err := MergeBranchContext(ctx, dir, "feat-clean"); err != nil {
			t.Fatalf("MergeBranchContext clean: %v", err)
		}

		// Create conflicting branch.
		runGitTB(t, dir, "checkout", "-b", "feat-conflict")
		commitFileTB(t, dir, "shared.txt", "from-feature\n", "feat edit")
		runGitTB(t, dir, "checkout", "main")
		commitFileTB(t, dir, "shared.txt", "from-main\n", "main edit")

		if _, err := MergeBranchContext(ctx, dir, "feat-conflict"); err == nil {
			t.Fatal("expected merge conflict error")
		}
		status, err := ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus: %v", err)
		}
		if status.InProgressOp != OperationMerge || status.UnmergedCount != 1 {
			t.Fatalf("status = (op=%q, unmerged=%d), want (merge, 1)", status.InProgressOp, status.UnmergedCount)
		}
		if status.CanPush() || status.CanCreatePR() {
			t.Fatal("CanPush/CanCreatePR must be false during merge conflict")
		}

		// Continue before resolving conflicts must fail.
		if _, err := ContinueOperationContext(ctx, dir); err == nil {
			t.Fatal("ContinueOperationContext succeeded while conflicts remained")
		}

		// Abort restores clean state.
		if _, err := AbortOperationContext(ctx, dir); err != nil {
			t.Fatalf("AbortOperationContext: %v", err)
		}
		status, err = ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus after abort: %v", err)
		}
		if status.InProgressOp != OperationNone || status.UnmergedCount != 0 {
			t.Fatalf("after abort status = (op=%q, unmerged=%d), want clean", status.InProgressOp, status.UnmergedCount)
		}

		// Re-trigger conflict, resolve, stage, and continue.
		if _, err := MergeBranchContext(ctx, dir, "feat-conflict"); err == nil {
			t.Fatal("expected merge conflict error")
		}
		if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("resolved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTB(t, dir, "add", "shared.txt")
		if _, err := ContinueOperationContext(ctx, dir); err != nil {
			t.Fatalf("ContinueOperationContext after resolve: %v", err)
		}
		status, err = ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus after continue: %v", err)
		}
		if status.InProgressOp != OperationNone || status.UnmergedCount != 0 {
			t.Fatalf("after continue status = (op=%q, unmerged=%d), want clean", status.InProgressOp, status.UnmergedCount)
		}
	})

	t.Run("rebase clean and conflict abort/continue", func(t *testing.T) {
		dir := initNamedBranchRepo(t, "main")
		commitFileTB(t, dir, "shared.txt", "line1\n", "base")

		runGitTB(t, dir, "checkout", "-b", "topic")
		commitFileTB(t, dir, "topic.txt", "topic\n", "topic change")

		runGitTB(t, dir, "checkout", "main")
		commitFileTB(t, dir, "main.txt", "main\n", "main change")

		runGitTB(t, dir, "checkout", "topic")
		if _, err := RebaseBranchContext(ctx, dir, "main"); err != nil {
			t.Fatalf("RebaseBranchContext clean: %v", err)
		}

		// Conflicting rebase.
		commitFileTB(t, dir, "shared.txt", "topic-conflict\n", "topic shared edit")
		runGitTB(t, dir, "checkout", "main")
		commitFileTB(t, dir, "shared.txt", "main-conflict\n", "main shared edit")
		runGitTB(t, dir, "checkout", "topic")

		if _, err := RebaseBranchContext(ctx, dir, "main"); err == nil {
			t.Fatal("expected rebase conflict error")
		}
		status, err := ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus during rebase: %v", err)
		}
		if status.InProgressOp != OperationRebase || status.UnmergedCount != 1 {
			t.Fatalf("status = (op=%q, unmerged=%d), want (rebase, 1)", status.InProgressOp, status.UnmergedCount)
		}

		// Abort rebase.
		if _, err := AbortOperationContext(ctx, dir); err != nil {
			t.Fatalf("AbortOperationContext rebase: %v", err)
		}
		status, err = ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus after rebase abort: %v", err)
		}
		if status.InProgressOp != OperationNone || status.UnmergedCount != 0 {
			t.Fatalf("after rebase abort status = (op=%q, unmerged=%d), want clean", status.InProgressOp, status.UnmergedCount)
		}

		// Re-trigger rebase conflict, resolve, stage, and continue.
		if _, err := RebaseBranchContext(ctx, dir, "main"); err == nil {
			t.Fatal("expected rebase conflict error")
		}
		if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("rebased-resolved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTB(t, dir, "add", "shared.txt")
		if _, err := ContinueOperationContext(ctx, dir); err != nil {
			t.Fatalf("ContinueOperationContext rebase: %v", err)
		}
		status, err = ReadRepositoryStatus(ctx, dir)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus after rebase continue: %v", err)
		}
		if status.InProgressOp != OperationNone || status.UnmergedCount != 0 {
			t.Fatalf("after rebase continue status = (op=%q, unmerged=%d), want clean", status.InProgressOp, status.UnmergedCount)
		}
	})
}

func TestPullRebaseAndPullMergeOnDivergedUpstream(t *testing.T) {
	ctx := context.Background()

	setupDiverged := func(t *testing.T, conflict bool) string {
		t.Helper()
		work, remote := initRepoWithOrigin(t, "main")

		// Push an upstream commit from a second clone.
		peer := t.TempDir()
		runGitTB(t, peer, "clone", remote, ".")
		runGitTB(t, peer, "config", "user.email", "peer@test.local")
		runGitTB(t, peer, "config", "user.name", "peer")
		runGitTB(t, peer, "config", "commit.gpgsign", "false")
		if conflict {
			commitFileTB(t, peer, "README.md", "upstream-conflict\n", "upstream edit")
		} else {
			commitFileTB(t, peer, "upstream.txt", "upstream\n", "upstream commit")
		}
		runGitTB(t, peer, "push", "origin", "main")

		// Make a diverging local commit in work and fetch so Behind=1, Ahead=1.
		if conflict {
			commitFileTB(t, work, "README.md", "local-conflict\n", "local edit")
		} else {
			commitFileTB(t, work, "local.txt", "local\n", "local commit")
		}
		runGitTB(t, work, "fetch", "origin")
		return work
	}

	t.Run("PullRebase resolves divergence and unlocks push", func(t *testing.T) {
		work := setupDiverged(t, false)
		before, err := ReadRepositoryStatus(ctx, work)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus before: %v", err)
		}
		if before.Ahead != 1 || before.Behind != 1 || before.CanPush() {
			t.Fatalf("before = (ahead=%d, behind=%d, canPush=%v), want (1, 1, false)", before.Ahead, before.Behind, before.CanPush())
		}
		// Standard Pull (--ff-only) must still fail on divergence.
		if _, err := Pull(work); err == nil {
			t.Fatal("expected ff-only Pull to fail on diverged history")
		}
		if _, err := PullRebaseContext(ctx, work); err != nil {
			t.Fatalf("PullRebaseContext: %v", err)
		}
		after, err := ReadRepositoryStatus(ctx, work)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus after: %v", err)
		}
		if after.Behind != 0 || after.Ahead != 1 || !after.CanPush() {
			t.Fatalf("after = (ahead=%d, behind=%d, canPush=%v), want (1, 0, true)", after.Ahead, after.Behind, after.CanPush())
		}
	})

	t.Run("PullMerge resolves divergence and unlocks push", func(t *testing.T) {
		work := setupDiverged(t, false)
		if _, err := PullMergeContext(ctx, work); err != nil {
			t.Fatalf("PullMergeContext: %v", err)
		}
		after, err := ReadRepositoryStatus(ctx, work)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus after: %v", err)
		}
		if after.Behind != 0 || after.Ahead < 2 || !after.CanPush() {
			t.Fatalf("after = (ahead=%d, behind=%d, canPush=%v), want (>=2, 0, true)", after.Ahead, after.Behind, after.CanPush())
		}
	})

	t.Run("PullRebase conflict enters rebase state and aborts cleanly", func(t *testing.T) {
		work := setupDiverged(t, true)
		if _, err := PullRebaseContext(ctx, work); err == nil {
			t.Fatal("expected PullRebase conflict error")
		}
		status, err := ReadRepositoryStatus(ctx, work)
		if err != nil {
			t.Fatalf("ReadRepositoryStatus: %v", err)
		}
		if status.InProgressOp != OperationRebase || status.UnmergedCount != 1 {
			t.Fatalf("status = (op=%q, unmerged=%d), want (rebase, 1)", status.InProgressOp, status.UnmergedCount)
		}
		if _, err := AbortOperationContext(ctx, work); err != nil {
			t.Fatalf("AbortOperationContext: %v", err)
		}
	})
}

func TestCommitDetailCherryPickAndRevert(t *testing.T) {
	ctx := context.Background()
	dir := initNamedBranchRepo(t, "main")
	commitFileTB(t, dir, "app.txt", "v1\n", "feat: base\n\nDetailed body line 1\nDetailed body line 2")
	baseHash := runGitTB(t, dir, "rev-parse", "HEAD")

	detail, err := GetCommitDetailContext(ctx, dir, baseHash)
	if err != nil {
		t.Fatalf("GetCommitDetailContext: %v", err)
	}
	if detail.Hash != baseHash || detail.Subject != "feat: base" || detail.AuthorName != "test" || detail.AuthorEmail != "test@test.local" {
		t.Fatalf("unexpected CommitDetail: %+v", detail)
	}
	if !strings.Contains(detail.Body, "Detailed body line 1") || !strings.Contains(detail.Body, "Detailed body line 2") {
		t.Fatalf("CommitDetail missing body: %q", detail.Body)
	}

	// Create a feature branch with a single-parent commit and cherry-pick it onto main.
	runGitTB(t, dir, "checkout", "-b", "side")
	commitFileTB(t, dir, "picked.txt", "hello\n", "feat: side commit")
	sideHash := runGitTB(t, dir, "rev-parse", "HEAD")

	runGitTB(t, dir, "checkout", "main")
	if _, err := CherryPickContext(ctx, dir, sideHash); err != nil {
		t.Fatalf("CherryPickContext: %v", err)
	}
	pickedHash := runGitTB(t, dir, "rev-parse", "HEAD")
	if _, err := os.Stat(filepath.Join(dir, "picked.txt")); err != nil {
		t.Fatalf("expected picked.txt after cherry-pick: %v", err)
	}

	// Revert the cherry-picked commit.
	if _, err := RevertCommitContext(ctx, dir, pickedHash); err != nil {
		t.Fatalf("RevertCommitContext: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "picked.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected picked.txt removed after revert, err=%v", err)
	}

	// Create a merge commit (2 parents) and verify CherryPick and Revert reject it.
	runGitTB(t, dir, "checkout", "-b", "merge-src")
	commitFileTB(t, dir, "m1.txt", "m1\n", "m1")
	runGitTB(t, dir, "checkout", "main")
	commitFileTB(t, dir, "m2.txt", "m2\n", "m2")
	runGitTB(t, dir, "merge", "--no-ff", "--no-edit", "merge-src")
	mergeHash := runGitTB(t, dir, "rev-parse", "HEAD")

	if _, err := CherryPickContext(ctx, dir, mergeHash); !errors.Is(err, ErrMergeCommitUnsupported) {
		t.Fatalf("CherryPickContext merge commit err = %v, want ErrMergeCommitUnsupported", err)
	}
	if _, err := RevertCommitContext(ctx, dir, mergeHash); !errors.Is(err, ErrMergeCommitUnsupported) {
		t.Fatalf("RevertCommitContext merge commit err = %v, want ErrMergeCommitUnsupported", err)
	}

	// Conflict on cherry-pick -> OperationCherryPick -> AbortOperationContext.
	runGitTB(t, dir, "checkout", "-b", "cp-conflict")
	commitFileTB(t, dir, "app.txt", "cp-side\n", "side edit app")
	cpHash := runGitTB(t, dir, "rev-parse", "HEAD")
	runGitTB(t, dir, "checkout", "main")
	commitFileTB(t, dir, "app.txt", "main-side\n", "main edit app")

	if _, err := CherryPickContext(ctx, dir, cpHash); err == nil {
		t.Fatal("expected cherry-pick conflict error")
	}
	status, err := ReadRepositoryStatus(ctx, dir)
	if err != nil {
		t.Fatalf("ReadRepositoryStatus during cherry-pick: %v", err)
	}
	if status.InProgressOp != OperationCherryPick || status.UnmergedCount != 1 {
		t.Fatalf("status = (op=%q, unmerged=%d), want (cherry-pick, 1)", status.InProgressOp, status.UnmergedCount)
	}
	if _, err := AbortOperationContext(ctx, dir); err != nil {
		t.Fatalf("AbortOperationContext cherry-pick: %v", err)
	}
}
