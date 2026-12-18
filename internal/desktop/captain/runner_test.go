package captain

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// runnerFixture wires a service, a fake Host and a WorkRunner against a real
// git repository so the whole lifecycle — queue, claim, turn, verify, settle,
// item outcome — runs end to end.
type runnerFixture struct {
	svc    *Service
	fake   *fakeWorkerHost
	runner *WorkRunner
	repo   string
	notify []error
	mu     sync.Mutex
}

func newRunnerFixture(t *testing.T) *runnerFixture {
	t.Helper()
	repo := initTestRepo(t)
	userData := t.TempDir()
	svc, err := Open(userData)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeWorkerHost(t)
	fx := &runnerFixture{svc: svc, fake: fake, repo: repo}
	runner := NewWorkRunner(context.Background(), svc, WorkerHost{Client: fake.client()}, userData, nil, userData, func(err error) {
		fx.mu.Lock()
		fx.notify = append(fx.notify, err)
		fx.mu.Unlock()
	})
	t.Cleanup(runner.Close)
	fx.runner = runner
	return fx
}

func (fx *runnerFixture) waitState(t *testing.T, dispatchID, want string) *Execution {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		x, err := fx.svc.GetWork(dispatchID)
		if err == nil && x.State == want {
			return x
		}
		time.Sleep(20 * time.Millisecond)
	}
	x, _ := fx.svc.GetWork(dispatchID)
	t.Fatalf("execution never reached %s: %+v; notify=%v", want, x, fx.notify)
	return nil
}

func workSpecIn(repo string) Spec {
	return Spec{
		Title: "Fix the flake", Prompt: "do it", Cwd: repo, Into: IntoNewWorktree,
	}
}

func TestRunnerLifecycleSettlesAndCommentsItem(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.fake.streamEvents = turnEvents("x", "worker summary text")
	// turnEvents uses the execution-derived request id; matching by rpcId is
	// optional in a dedicated session, so any id works here.

	item, err := fx.svc.Apply(Command{
		Type: CmdCreate, OwnerBotID: "bot-a",
		Title: ptr("tracked item"),
	}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}

	x, err := fx.svc.SubmitWork(workSpecIn(fx.repo), item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	if settled.Receipt == nil || !settled.Receipt.Passed {
		t.Fatalf("receipt: %+v", settled.Receipt)
	}
	if settled.Receipt.VerifyStatus != "not_requested" {
		t.Fatalf("verify status: %s", settled.Receipt.VerifyStatus)
	}
	if settled.Receipt.Summary != "worker summary text" {
		t.Fatalf("summary: %q", settled.Receipt.Summary)
	}
	if settled.Receipt.TreeDigest == "" {
		t.Fatal("tree digest missing")
	}
	if settled.Receipt.Worktree == nil || !settled.Receipt.Worktree.Retained {
		t.Fatalf("retained worktree evidence missing: %+v", settled.Receipt.Worktree)
	}
	if _, err := os.Stat(settled.Receipt.Worktree.Path); err != nil {
		t.Fatalf("retained worktree must exist on disk: %v", err)
	}
	// The item gained the dispatch link and the outcome comment.
	view, err := fx.svc.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	foundLink := false
	for _, link := range view.Item.Links {
		if link.Kind == LinkDispatch && link.Ref == x.DispatchID {
			foundLink = true
		}
	}
	if !foundLink {
		t.Fatalf("dispatch link missing: %+v", view.Item.Links)
	}
	foundComment := false
	for _, ev := range view.Events {
		if ev.Kind == EventCommented {
			if text, ok := ev.Data["text"].(string); ok && strings.Contains(text, "Worker 已完成执行") {
				foundComment = true
			}
		}
	}
	if !foundComment {
		t.Fatalf("outcome comment missing: %+v", view.Events)
	}
	if view.Item.Status != StatusPlanned {
		// passing workers do not move the item to needs_you
		if view.Item.Status == StatusNeedsYou {
			t.Fatal("passing execution must not raise needs_you")
		}
	}
}

func TestRunnerFailedVerifyMovesItemNeedsYou(t *testing.T) {
	fakeRepoInitGit(t)
	fx := newRunnerFixture(t)
	fx.fake.streamEvents = turnEvents("x", "claimed done")
	// go vet of a missing package exits non-zero — a real failing verify.
	spec := workSpecIn(fx.repo)
	spec.VerifyArgv = []string{"go", "vet", "./definitely-missing-pkg"}

	item, err := fx.svc.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("verify me")}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}
	x, err := fx.svc.SubmitWork(spec, item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkFailed)
	if settled.Receipt.VerifyStatus != "failed" {
		t.Fatalf("verify status: %+v", settled.Receipt)
	}
	if settled.Receipt.Passed {
		t.Fatal("failed verification must not pass")
	}
	view, err := fx.svc.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	if view.Item.Status != StatusNeedsYou {
		t.Fatalf("failed execution must move the item to needs_you: %s", view.Item.Status)
	}
}

func TestRunnerWorkerFailureSkipsVerify(t *testing.T) {
	fx := newRunnerFixture(t)
	events := turnEvents("x", "")
	events[3] = map[string]any{"type": "turn/end", "data": map[string]any{
		"turn": float64(1), "reason": map[string]any{"kind": "error", "message": "boom"},
	}}
	fakeEvents := events
	fx.fake.streamEvents = fakeEvents
	spec := workSpecIn(fx.repo)
	spec.VerifyArgv = []string{"go", "test", "./..."} // valid but must never run
	x, err := fx.svc.SubmitWork(spec, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkFailed)
	if !strings.Contains(settled.Receipt.Error, "boom") {
		t.Fatalf("turn error missing: %+v", settled.Receipt)
	}
}

func TestRunnerSameFolderRunsInPlace(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")
	spec := workSpecIn(fx.repo)
	spec.Into = IntoSameFolder
	x, err := fx.svc.SubmitWork(spec, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	if settled.Receipt.Worktree != nil {
		t.Fatal("same-folder executions carry no worktree evidence")
	}
	fx.fake.mu.Lock()
	cwd := fx.fake.createdCwd
	fx.fake.mu.Unlock()
	if cwd != filepath.Clean(fx.repo) {
		t.Fatalf("worker cwd %q, want the repo itself", cwd)
	}
}

func fakeRepoInitGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

func ptr(s string) *string { return &s }
