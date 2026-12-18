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

// Owner-action tests run against real temporary git repositories: an
// execution is driven through prepare/claim/settle exactly like the runner
// does, then the owner inspect/merge/discard/stop actions act on it.

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

type ownerFixture struct {
	svc      *Service
	x        *Execution
	itemUID  string
	repo     string
	userData string
	layout   *WorktreeLayout
}

// newOwnerFixture builds a succeeded isolated execution with one committed
// worktree change ("two\n" appended to file.txt).
func newOwnerFixture(t *testing.T) *ownerFixture {
	t.Helper()
	ctx := context.Background()
	repo := initTestRepo(t)
	userData := t.TempDir()
	svc, err := Open(userData)
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("tracked")}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}
	x, err := svc.SubmitWork(workSpecIn(repo), item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	fx := &ownerFixture{svc: svc, itemUID: item.Item.UID, repo: repo, userData: userData}
	fx.driveToSettled(t, ctx, x, func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "add", ".")
		gitRun(t, dir, "commit", "-m", "work")
	})
	return fx
}

// driveToSettled runs the runner's exact preparation/claim/settle steps with
// the given worktree mutation, ending in a succeeded execution.
func (fx *ownerFixture) driveToSettled(t *testing.T, ctx context.Context, x *Execution, mutate func(dir string)) {
	t.Helper()
	layout, err := PrepareWorktree(ctx, fx.userData, x)
	if err != nil {
		t.Fatal(err)
	}
	fx.layout = layout
	claimed, started, err := fx.svc.ClaimWork(x.DispatchID, "ws-1", layout.RepoRoot, layout.WorktreePath)
	if err != nil || !started {
		t.Fatalf("claim: %v started=%v", err, started)
	}
	if mutate != nil {
		mutate(layout.WorktreePath)
	}
	receipt := &Receipt{
		Passed:       true,
		VerifyStatus: "not_requested",
		Summary:      "done",
		Worktree:     SettleWorktreeEvidence(ctx, claimed, layout),
	}
	settled, err := fx.svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying, WorkQueued}, WorkSucceeded, receipt, &ItemOutcome{Comment: "ok"})
	if err != nil {
		t.Fatal(err)
	}
	if settled.State != WorkSucceeded {
		t.Fatalf("state: %s", settled.State)
	}
	fx.x = settled
}

func TestInspectWorkFields(t *testing.T) {
	ctx := context.Background()
	fx := newOwnerFixture(t)
	ins, err := fx.svc.InspectWork(ctx, fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if !ins.Isolated || ins.Branch != fx.layout.Branch {
		t.Fatalf("inspection isolation: %+v", ins)
	}
	if ins.RepoRoot == "" || ins.WorktreePath != fx.layout.WorktreePath {
		t.Fatalf("paths: %+v", ins)
	}
	if ins.TargetOid == "" || ins.CandidateOid == "" || ins.TreeOid == "" {
		t.Fatalf("oids missing: %+v", ins)
	}
	if ins.TargetOid == ins.CandidateOid {
		t.Fatal("candidate must differ from target after the worktree commit")
	}
	if ins.TargetBranch == "" {
		t.Fatal("target branch missing")
	}
	if ins.Ahead != 1 {
		t.Fatalf("ahead: %d", ins.Ahead)
	}
	if ins.DiffStat == "" {
		t.Fatal("diffstat missing")
	}
	if ins.WorktreeDirty {
		t.Fatal("committed worktree must not be dirty")
	}
	if !ins.RepoClean {
		t.Fatal("untouched repo must be clean")
	}
	if ins.AlreadyMerged {
		t.Fatal("unmerged branch must not report already merged")
	}
	// The candidate tree id matches the worktree HEAD tree.
	tree, err := git.TreeOfCommit(ctx, fx.repo, ins.CandidateOid)
	if err != nil {
		t.Fatal(err)
	}
	if tree != ins.TreeOid {
		t.Fatalf("tree oid %s != %s", tree, ins.TreeOid)
	}
}

func TestMergeWorkHappyPath(t *testing.T) {
	ctx := context.Background()
	fx := newOwnerFixture(t)
	ins, err := fx.svc.InspectWork(ctx, fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := fx.svc.MergeWork(ctx, fx.x.DispatchID, ins.TargetOid, ins.TreeOid)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if !outcome.Merged || outcome.AlreadyMerged {
		t.Fatalf("outcome: %+v", outcome)
	}
	if outcome.CommitOid == "" {
		t.Fatal("merge commit oid missing")
	}
	// --no-ff: the new HEAD is a merge commit with two parents.
	parents := gitRun(t, fx.repo, "rev-list", "--parents", "-n", "1", "HEAD")
	if len(strings.Fields(parents)) != 3 {
		t.Fatalf("merge commit must have two parents: %q", parents)
	}
	subject := gitRun(t, fx.repo, "log", "-1", "--format=%s")
	if !strings.HasPrefix(subject, "Merge captain work #1 ") {
		t.Fatalf("merge message %q", subject)
	}
	// The worktree content landed on main.
	content, err := os.ReadFile(filepath.Join(fx.repo, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "two") {
		t.Fatalf("merged content missing: %q", content)
	}
	// Worktree and branch reclaimed.
	if _, err := os.Stat(fx.layout.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("worktree must be removed: %v", err)
	}
	if _, err := git.BranchHead(ctx, fx.repo, fx.layout.Branch); err == nil {
		t.Fatal("branch must be deleted")
	}
	// Execution row journaled the merge; the item was auto-accepted.
	x, err := fx.svc.GetWork(fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if x.Merged == nil || x.Merged.CommitOid != outcome.CommitOid {
		t.Fatalf("merged info: %+v", x.Merged)
	}
	if !outcome.ItemAccepted {
		t.Fatalf("item must be auto-accepted: %+v", outcome)
	}
	view, err := fx.svc.ShowItem(fx.itemUID, "")
	if err != nil {
		t.Fatal(err)
	}
	if view.Item.Status != StatusDone {
		t.Fatalf("item status: %s", view.Item.Status)
	}
	// A repeated merge is an idempotent already-merged replay.
	again, err := fx.svc.MergeWork(ctx, fx.x.DispatchID, ins.TargetOid, ins.TreeOid)
	if err != nil {
		t.Fatal(err)
	}
	if !again.AlreadyMerged {
		t.Fatalf("repeated merge must be a no-op replay: %+v", again)
	}
}

func TestMergeWorkCASRefusals(t *testing.T) {
	ctx := context.Background()
	fx := newOwnerFixture(t)
	ins, err := fx.svc.InspectWork(ctx, fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	// Target drift: advance main after the inspection.
	if err := os.WriteFile(filepath.Join(fx.repo, "other.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, fx.repo, "add", ".")
	gitRun(t, fx.repo, "commit", "-m", "target moved")
	if _, err := fx.svc.MergeWork(ctx, fx.x.DispatchID, ins.TargetOid, ins.TreeOid); err == nil {
		t.Fatal("target drift must be refused")
	} else if coded, ok := err.(*Error); !ok || coded.Code != ErrCodeWorkChanged {
		t.Fatalf("drift error: %v", err)
	}
	// Fresh inspection passes the target CAS now; the tree CAS still fails
	// with a bogus expectation.
	ins2, err := fx.svc.InspectWork(ctx, fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.MergeWork(ctx, fx.x.DispatchID, ins2.TargetOid, "0000000000000000000000000000000000000000"); err == nil {
		t.Fatal("tree mismatch must be refused")
	} else if coded, ok := err.(*Error); !ok || coded.Code != ErrCodeWorkChanged {
		t.Fatalf("tree error: %v", err)
	}
}

func TestMergeWorkDirtyRepoRefused(t *testing.T) {
	ctx := context.Background()
	fx := newOwnerFixture(t)
	ins, err := fx.svc.InspectWork(ctx, fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fx.repo, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.MergeWork(ctx, fx.x.DispatchID, ins.TargetOid, ins.TreeOid); err == nil {
		t.Fatal("dirty repo must be refused")
	} else if coded, ok := err.(*Error); !ok || coded.Code != ErrCodeDirtyTargetWorktree {
		t.Fatalf("dirty error: %v", err)
	}
}

func TestMergeWorkConflictAborts(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	userData := t.TempDir()
	svc, err := Open(userData)
	if err != nil {
		t.Fatal(err)
	}
	x, err := svc.SubmitWork(workSpecIn(repo), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	fx := &ownerFixture{svc: svc, repo: repo, userData: userData}
	// The worktree rewrites file.txt one way...
	fx.driveToSettled(t, ctx, x, func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("worktree version\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "add", ".")
		gitRun(t, dir, "commit", "-m", "worktree edit")
	})
	// ...and main rewrites the same lines another way.
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("main version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-m", "main edit")
	headBefore := gitRun(t, repo, "rev-parse", "HEAD")

	ins, err := svc.InspectWork(ctx, fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := svc.MergeWork(ctx, fx.x.DispatchID, ins.TargetOid, ins.TreeOid)
	if err == nil {
		t.Fatal("conflicting merge must fail")
	}
	coded, ok := err.(*Error)
	if !ok || coded.Code != ErrCodePublishConflict {
		t.Fatalf("conflict error: %v", err)
	}
	if len(outcome.ConflictFiles) == 0 || outcome.ConflictFiles[0] != "file.txt" {
		t.Fatalf("conflict files: %+v", outcome.ConflictFiles)
	}
	// The abort left the repository exactly as it was: same HEAD, no merge
	// in progress, clean tree.
	if head := gitRun(t, repo, "rev-parse", "HEAD"); head != headBefore {
		t.Fatalf("HEAD moved despite abort: %s", head)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); !os.IsNotExist(statErr) {
		t.Fatal("MERGE_HEAD must be gone after abort")
	}
	clean, err := git.RepoClean(ctx, repo)
	if err != nil || !clean {
		t.Fatalf("repo must be clean after abort: %v clean=%v", err, clean)
	}
	if x, err := svc.GetWork(fx.x.DispatchID); err != nil || x.Merged != nil {
		t.Fatal("execution must not be marked merged")
	}
}

func TestMergeWorkAcceptBlockedReportsReason(t *testing.T) {
	ctx := context.Background()
	fx := newOwnerFixture(t)
	// An open prerequisite blocks owner_accept: the merge still succeeds but
	// the item stays open with the reason reported.
	prereq, err := fx.svc.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("prereq")}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}
	// Prerequisites attach at create time in the item domain; rewrite the
	// tracked item as dependent on the open prerequisite.
	if _, err := fx.svc.Apply(Command{
		Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("replacement"),
		Prerequisites: []string{prereq.Item.UID}, RequestID: "dep-create",
	}, BotPrincipal("bot-a")); err != nil {
		t.Fatal(err)
	}
	fx.svc.mu.Lock()
	depUID := ""
	for uid, it := range fx.svc.items {
		if len(it.Prerequisites) > 0 {
			depUID = uid
		}
	}
	fx.svc.executions[fx.x.DispatchID].ItemUID = depUID
	fx.itemUID = depUID
	fx.svc.mu.Unlock()
	ins, err := fx.svc.InspectWork(ctx, fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := fx.svc.MergeWork(ctx, fx.x.DispatchID, ins.TargetOid, ins.TreeOid)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Merged {
		t.Fatal("merge itself must succeed")
	}
	if outcome.ItemAccepted {
		t.Fatal("accept must be blocked by the open prerequisite")
	}
	if outcome.AcceptBlockedReason == "" {
		t.Fatal("block reason missing")
	}
}

func TestDiscardWorkReclaimsAndComments(t *testing.T) {
	ctx := context.Background()
	fx := newOwnerFixture(t)
	if err := fx.svc.DiscardWork(ctx, fx.userData, fx.x.DispatchID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fx.layout.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("worktree must be removed: %v", err)
	}
	if _, err := git.BranchHead(ctx, fx.repo, fx.layout.Branch); err == nil {
		t.Fatal("branch must be deleted")
	}
	x, err := fx.svc.GetWork(fx.x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if !x.Discarded {
		t.Fatal("execution must be marked discarded")
	}
	view, err := fx.svc.ShowItem(fx.itemUID, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range view.Events {
		if ev.Kind == EventCommented {
			if text, ok := ev.Data["text"].(string); ok && strings.Contains(text, "已丢弃") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("discard item comment missing")
	}
	// Idempotent replay.
	if err := fx.svc.DiscardWork(ctx, fx.userData, fx.x.DispatchID); err != nil {
		t.Fatalf("repeated discard must be a no-op: %v", err)
	}
}

func TestDiscardWorkRefusesPathOutsideRoot(t *testing.T) {
	ctx := context.Background()
	fx := newOwnerFixture(t)
	// White-box: point the execution's worktree path outside the captain
	// root, as a corrupt or foreign journal row could.
	fx.svc.mu.Lock()
	fx.svc.executions[fx.x.DispatchID].WorktreePath = filepath.Join(fx.repo, "elsewhere")
	fx.svc.mu.Unlock()
	if err := fx.svc.DiscardWork(ctx, fx.userData, fx.x.DispatchID); err == nil {
		t.Fatal("paths outside the captain worktrees root must be refused")
	}
	if _, err := os.Stat(fx.layout.WorktreePath); err != nil {
		t.Fatal("the real worktree must remain untouched")
	}
}

func TestStopWorkQueuedAndRunning(t *testing.T) {
	// Queued: canceled immediately, no host cancel needed, item outcome
	// committed atomically (comment + needs_you visible right away).
	svc, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("q")}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}
	x, err := svc.SubmitWork(workSpecIn(t.TempDir()), item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	stopped, hostCancel, err := svc.StopWork(x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.State != WorkCanceled || hostCancel {
		t.Fatalf("queued stop: state=%s hostCancel=%v", stopped.State, hostCancel)
	}
	view, err := svc.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	if view.Item.Status != StatusNeedsYou {
		t.Fatalf("stopped execution must move the item to needs_you atomically: %s", view.Item.Status)
	}

	// Running: the conditional cancel settles and asks for the host cancel.
	x2, err := svc.SubmitWork(workSpecIn(t.TempDir()), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, started, err := svc.ClaimWork(x2.DispatchID, "ws-9", "", ""); err != nil || !started {
		t.Fatalf("claim: %v", err)
	}
	stopped2, hostCancel2, err := svc.StopWork(x2.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped2.State != WorkCanceled || !hostCancel2 {
		t.Fatalf("running stop: state=%s hostCancel=%v", stopped2.State, hostCancel2)
	}
	// A late success settle of the same attempt is a no-op now.
	late, err := svc.SettleWorkOutcome(x2.DispatchID, stopped2.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying, WorkQueued}, WorkSucceeded, &Receipt{Passed: true}, &ItemOutcome{Comment: "late"})
	if err != nil {
		t.Fatal(err)
	}
	if late.State != WorkCanceled {
		t.Fatalf("late settle must not overwrite the owner cancel: %s", late.State)
	}
	// Terminal executions are untouched.
	again, hostCancel3, err := svc.StopWork(x2.DispatchID)
	if err != nil || hostCancel3 || again.State != WorkCanceled {
		t.Fatalf("terminal stop must be a no-op: %v %v %s", err, hostCancel3, again.State)
	}
}
