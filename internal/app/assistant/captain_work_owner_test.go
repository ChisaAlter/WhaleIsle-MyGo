package assistantctl

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"whaleisle/internal/desktop/captain"
)

// Owner work-action tests: the serialized async writes and the version-keyed
// inspect cache. Git repos are real temp repos like the domain tests.

func workGitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	return repo
}

// settleOneExecution drives one execution to succeeded with a committed
// worktree change, mirroring the runner's steps.
func settleOneExecution(t *testing.T, service *captain.Service, userData, repo string) *captain.Execution {
	t.Helper()
	ctx := context.Background()
	x, err := service.SubmitWork(captain.Spec{
		Title: "w", Prompt: "p", Cwd: repo, Into: captain.IntoNewWorktree, Carrier: captain.CarrierLocal,
	}, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	layout, err := captain.PrepareWorktree(ctx, userData, x)
	if err != nil {
		t.Fatal(err)
	}
	claimed, started, err := service.ClaimWork(x.DispatchID, "ws-1", layout.RepoRoot, layout.WorktreePath)
	if err != nil || !started {
		t.Fatalf("claim: %v", err)
	}
	if err := os.WriteFile(filepath.Join(layout.WorktreePath, "f.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = layout.WorktreePath
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("add", ".")
	git("commit", "-m", "work")
	settled, err := service.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{captain.WorkRunning, captain.WorkVerifying, captain.WorkQueued}, captain.WorkSucceeded,
		&captain.Receipt{Passed: true, Worktree: captain.SettleWorktreeEvidence(ctx, claimed, layout)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return settled
}

func awaitAction(t *testing.T, svc *Service) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for svc.CaptainWriteState().Busy {
		if time.Now().After(deadline) {
			t.Fatal("action busy flag stuck")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The busy flag clears inside the goroutine before invalidate fires; give
	// the result store a beat.
	time.Sleep(20 * time.Millisecond)
}

func TestCaptainMergeActionMergesAndReports(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	service := svc.CaptainService()
	repo := workGitRepo(t)
	x := settleOneExecution(t, service, dir, repo)

	view := svc.CaptainWorkInspection(x.DispatchID, nil)
	deadline := time.Now().Add(10 * time.Second)
	for view.Loading {
		if time.Now().After(deadline) {
			t.Fatal("inspection never loaded")
		}
		time.Sleep(10 * time.Millisecond)
		view = svc.CaptainWorkInspection(x.DispatchID, nil)
	}
	if view.Error != "" || view.Inspection == nil {
		t.Fatalf("inspection: err=%q", view.Error)
	}
	if view.Inspection.TreeOid == "" || view.Inspection.TargetOid == "" {
		t.Fatalf("inspection missing oids: %+v", view.Inspection)
	}

	svc.MergeCaptainWork(x.DispatchID, view.Inspection.TargetOid, view.Inspection.TreeOid, nil)
	awaitAction(t, svc)
	result := svc.CaptainWorkActionResult()
	if result.Error != "" {
		t.Fatalf("merge action error: %q", result.Error)
	}
	if result.MergeOutcome == nil || !result.MergeOutcome.Merged {
		t.Fatalf("merge outcome: %+v", result.MergeOutcome)
	}
	work, err := service.GetWork(x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if work.Merged == nil {
		t.Fatal("execution must be journaled merged")
	}
}

func TestCaptainWorkInspectionCachedPerVersion(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	service := svc.CaptainService()
	repo := workGitRepo(t)
	x := settleOneExecution(t, service, dir, repo)

	// First call fetches; repeated frame calls while in flight all report
	// loading without spawning more fetches.
	first := svc.CaptainWorkInspection(x.DispatchID, nil)
	if !first.Loading {
		t.Fatal("first call must fetch")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		view := svc.CaptainWorkInspection(x.DispatchID, nil)
		if !view.Loading {
			if view.Inspection == nil {
				t.Fatalf("no inspection: %q", view.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fetch stuck")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Cached: the next call returns the data synchronously.
	cached := svc.CaptainWorkInspection(x.DispatchID, nil)
	if cached.Loading || cached.Inspection == nil {
		t.Fatal("second call must hit the cache")
	}
	// A service mutation invalidates the cache: next call fetches again.
	if _, err := service.Apply(captain.Command{Type: captain.CmdCreate, Title: strptrForTest("x"), OwnerBotID: "bot-a", RequestID: "ver-bump"}, captain.BotPrincipal("bot-a")); err != nil {
		t.Fatal(err)
	}
	refetch := svc.CaptainWorkInspection(x.DispatchID, nil)
	if !refetch.Loading {
		t.Fatal("version change must invalidate the cache")
	}
}

func strptrForTest(s string) *string { return &s }

func TestCaptainStopActionQueued(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	service := svc.CaptainService()
	x, err := service.SubmitWork(captain.Spec{
		Title: "w", Prompt: "p", Cwd: t.TempDir(), Into: captain.IntoSameFolder, Carrier: captain.CarrierLocal,
	}, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	svc.StopCaptainWork(x.DispatchID, nil)
	awaitAction(t, svc)
	if result := svc.CaptainWorkActionResult(); result.Error != "" {
		t.Fatalf("stop error: %q", result.Error)
	}
	stopped, err := service.GetWork(x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.State != captain.WorkCanceled {
		t.Fatalf("state: %s", stopped.State)
	}
}

func TestCaptainDiscardActionReclaims(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	service := svc.CaptainService()
	repo := workGitRepo(t)
	x := settleOneExecution(t, service, dir, repo)
	worktreePath := x.WorktreePath
	svc.DiscardCaptainWork(x.DispatchID, nil)
	awaitAction(t, svc)
	if result := svc.CaptainWorkActionResult(); result.Error != "" {
		t.Fatalf("discard error: %q", result.Error)
	}
	if _, err := os.Stat(worktreePath); !os.IsNotExist(err) {
		t.Fatalf("worktree must be reclaimed: %v", err)
	}
	work, err := service.GetWork(x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if !work.Discarded {
		t.Fatal("execution must be marked discarded")
	}
}
