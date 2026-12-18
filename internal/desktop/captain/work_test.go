package captain

import (
	"strings"
	"testing"
)

func testSpec() Spec {
	return Spec{
		Title:  "Fix the flaky test",
		Prompt: "Investigate and fix the flake in pkg/foo.",
		Cwd:    "/tmp/workrepo",
		Into:   IntoNewWorktree,
	}
}

func openWorkService(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	svc, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return svc, dir
}

func TestWorkSubmitValidationAndIdempotency(t *testing.T) {
	svc, _ := openWorkService(t)

	if _, err := svc.SubmitWork(Spec{}, "", "", "bot-a"); err == nil {
		t.Fatal("empty spec must be rejected")
	}
	bad := testSpec()
	bad.Into = IntoSameFolder
	bad.BaseRef = "main"
	if _, err := svc.SubmitWork(bad, "", "", "bot-a"); err == nil || !strings.Contains(err.Error(), "same-folder") {
		t.Fatalf("same-folder with baseRef must be rejected: %v", err)
	}
	badCarrier := testSpec()
	badCarrier.Carrier = "cloud"
	if _, err := svc.SubmitWork(badCarrier, "", "", "bot-a"); err == nil {
		t.Fatal("non-local carrier must be rejected in 3a")
	}
	badVerify := testSpec()
	badVerify.VerifyArgv = []string{"sh", "-c", "echo hi"}
	if _, err := svc.SubmitWork(badVerify, "", "", "bot-a"); err == nil {
		t.Fatal("shell interpreter verifyArgv must be rejected")
	}

	x, err := svc.SubmitWork(testSpec(), "", "req-1", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if x.State != WorkQueued || x.AttemptEpoch != 0 || x.DispatchID == "" {
		t.Fatalf("unexpected fresh execution: %+v", x)
	}

	// Same requestId + same spec replays the original row.
	again, err := svc.SubmitWork(testSpec(), "", "req-1", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if again.DispatchID != x.DispatchID {
		t.Fatalf("idempotent replay returned %s, want %s", again.DispatchID, x.DispatchID)
	}

	// Same requestId + different spec conflicts.
	changed := testSpec()
	changed.Title = "A different task"
	if _, err := svc.SubmitWork(changed, "", "req-1", "bot-a"); err == nil {
		t.Fatal("digest mismatch must conflict")
	} else if domErr, ok := err.(*Error); !ok || domErr.Code != ErrCodeIdempotencyConflict {
		t.Fatalf("want idempotency_conflict, got %v", err)
	}

	// A different bot reusing the requestId is independent.
	other, err := svc.SubmitWork(testSpec(), "", "req-1", "bot-b")
	if err != nil {
		t.Fatal(err)
	}
	if other.DispatchID == x.DispatchID {
		t.Fatal("receipts must be namespaced per bot")
	}
}

func TestWorkAdmissionFIFOAndCaps(t *testing.T) {
	svc, _ := openWorkService(t)
	ids := []string{}
	for i := 0; i < WorkMaxPerBot+2; i++ {
		x, err := svc.SubmitWork(testSpec(), "", "", "bot-a")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x.DispatchID)
	}
	// Fill the per-bot cap.
	for i := 0; i < WorkMaxPerBot; i++ {
		_, started, err := svc.ClaimWork(ids[i], "", "", "")
		if err != nil || !started {
			t.Fatalf("claim %d: started=%v err=%v", i, started, err)
		}
	}
	// The fourth stays queued while the bot is at cap.
	if next := svc.NextQueuedWork(); next != nil {
		t.Fatalf("over-cap execution must not be offered, got %s", next.DispatchID)
	}
	if _, started, _ := svc.ClaimWork(ids[WorkMaxPerBot], "", "", ""); started {
		t.Fatal("over-cap claim must be refused")
	}
	// Freeing one slot offers the oldest queued execution (FIFO).
	if _, err := svc.SettleWork(ids[0], 1, []string{WorkRunning}, WorkSucceeded, &Receipt{Passed: true}); err != nil {
		t.Fatal(err)
	}
	next := svc.NextQueuedWork()
	if next == nil || next.DispatchID != ids[WorkMaxPerBot] {
		t.Fatalf("FIFO order violated: %+v", next)
	}
	// A different bot is not blocked by bot-a's queue.
	other, err := svc.SubmitWork(testSpec(), "", "", "bot-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, started, _ := svc.ClaimWork(other.DispatchID, "", "", ""); !started {
		t.Fatal("per-bot cap must not leak across bots")
	}
}

func TestWorkConditionalTransitions(t *testing.T) {
	svc, _ := openWorkService(t)
	x, err := svc.SubmitWork(testSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	claimed, started, err := svc.ClaimWork(x.DispatchID, "", "", "")
	if err != nil || !started {
		t.Fatal("claim failed")
	}
	if claimed.WorkerSessionID == "" || claimed.AttemptEpoch != 1 {
		t.Fatalf("claim must journal session id and epoch: %+v", claimed)
	}
	// A stale epoch can't move the row.
	stale, err := svc.TransitionWork(x.DispatchID, 0, WorkRunning, WorkVerifying)
	if err != nil {
		t.Fatal(err)
	}
	if stale.State != WorkRunning {
		t.Fatalf("stale epoch transitioned state to %s", stale.State)
	}
	// The correct epoch moves running → verifying.
	moved, err := svc.TransitionWork(x.DispatchID, 1, WorkRunning, WorkVerifying)
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != WorkVerifying {
		t.Fatalf("want verifying, got %s", moved.State)
	}
	// A settle expecting only running is a no-op now.
	noOp, err := svc.SettleWork(x.DispatchID, 1, []string{WorkRunning}, WorkFailed, &Receipt{})
	if err != nil {
		t.Fatal(err)
	}
	if noOp.State != WorkVerifying {
		t.Fatalf("stale settle overwrote state: %s", noOp.State)
	}
	// The correct conditional settle lands the receipt.
	settled, err := svc.SettleWork(x.DispatchID, 1, []string{WorkRunning, WorkVerifying}, WorkSucceeded, &Receipt{Passed: true})
	if err != nil {
		t.Fatal(err)
	}
	if settled.State != WorkSucceeded || settled.Receipt == nil || !settled.Receipt.Passed {
		t.Fatalf("settle failed: %+v", settled)
	}
	if settled.Receipt.SettledAt == 0 {
		t.Fatal("settled receipt must carry a timestamp")
	}
}

func TestWorkRestartInterruptsActive(t *testing.T) {
	svc, dir := openWorkService(t)
	queued, err := svc.SubmitWork(testSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	running, err := svc.SubmitWork(testSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, started, _ := svc.ClaimWork(running.DispatchID, "", "", ""); !started {
		t.Fatal("claim failed")
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Replay preserves the pre-restart states.
	if got, _ := reopened.GetWork(queued.DispatchID); got.State != WorkQueued {
		t.Fatalf("queued replay: %s", got.State)
	}
	if got, _ := reopened.GetWork(running.DispatchID); got.State != WorkRunning {
		t.Fatalf("running replay: %s", got.State)
	}
	interrupted := reopened.InterruptActiveWork()
	if len(interrupted) != 1 || interrupted[0].DispatchID != running.DispatchID {
		t.Fatalf("interrupt pass: %+v", interrupted)
	}
	if got, _ := reopened.GetWork(running.DispatchID); got.State != WorkInterrupted {
		t.Fatalf("restart must interrupt running rows: %s", got.State)
	}
	if got, _ := reopened.GetWork(queued.DispatchID); got.State != WorkQueued {
		t.Fatalf("queued rows survive restart: %s", got.State)
	}
	// The interrupt itself is durable.
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := again.GetWork(running.DispatchID); got.State != WorkInterrupted {
		t.Fatalf("interrupted state must replay: %s", got.State)
	}
	if again.InterruptActiveWork() != nil && len(again.InterruptActiveWork()) != 0 {
		t.Fatal("second interrupt pass must be a no-op")
	}
}

func TestWorkJournalRoundTripReceipts(t *testing.T) {
	svc, dir := openWorkService(t)
	x, err := svc.SubmitWork(testSpec(), "", "req-9", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, started, _ := svc.ClaimWork(x.DispatchID, "", "", ""); !started {
		t.Fatal("claim failed")
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The idempotency receipt replays: same requestId returns the original row.
	replay, err := reopened.SubmitWork(testSpec(), "", "req-9", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if replay.DispatchID != x.DispatchID {
		t.Fatalf("replayed receipt dispatch %s, want %s", replay.DispatchID, x.DispatchID)
	}
	// The running state and session id survive exactly.
	got, err := reopened.GetWork(x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != WorkRunning || got.WorkerSessionID == "" {
		t.Fatalf("round trip: %+v", got)
	}
}

func TestWorkCleanupRowsRetryable(t *testing.T) {
	svc, dir := openWorkService(t)
	row := WorktreeCleanup{DispatchID: "wd-x", RepoRoot: "/repo", Path: "/wt/wd-x", Branch: "captain/x"}
	if err := svc.JournalWorktreeCleanup(row); err != nil {
		t.Fatal(err)
	}
	if pending := svc.PendingCleanups(); len(pending) != 1 {
		t.Fatalf("pending: %+v", pending)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if pending := reopened.PendingCleanups(); len(pending) != 1 || pending[0].Path != "/wt/wd-x" {
		t.Fatalf("cleanup rows must survive restart: %+v", pending)
	}
	if err := reopened.MarkCleanupDone("wd-x"); err != nil {
		t.Fatal(err)
	}
	if pending := reopened.PendingCleanups(); len(pending) != 0 {
		t.Fatalf("done rows must retire: %+v", pending)
	}
}

func TestFormatWorkerOutcomeComment(t *testing.T) {
	pass := FormatWorkerOutcomeComment(true, &VerifyResult{ExitCode: 0}, "npm test", "passed", "", "wd-1", nil)
	if !strings.Contains(pass, "实证校验通过") || !strings.Contains(pass, "npm test") {
		t.Fatalf("pass comment: %s", pass)
	}
	fail := FormatWorkerOutcomeComment(false, &VerifyResult{ExitCode: 3, Tail: "boom"}, "go test ./...", "failed", "", "wd-1", nil)
	if !strings.Contains(fail, "实证校验失败") || !strings.Contains(fail, "boom") {
		t.Fatalf("fail comment: %s", fail)
	}
	noVerify := FormatWorkerOutcomeComment(true, nil, "", "not_requested", "", "wd-1", nil)
	if !strings.Contains(noVerify, "dispatchId=wd-1") {
		t.Fatalf("no-verify comment: %s", noVerify)
	}
	turnFail := FormatWorkerOutcomeComment(false, nil, "", "not_requested", "context dead", "wd-1", nil)
	if !strings.Contains(turnFail, "Worker 执行失败：context dead") {
		t.Fatalf("turn failure comment: %s", turnFail)
	}
	worktree := &WorktreeReceipt{Path: "/wt/x", Branch: "captain/x", Retained: true, Ahead: 2}
	withNote := FormatWorkerOutcomeComment(true, nil, "", "not_requested", "", "wd-1", worktree)
	if !strings.Contains(withNote, "已保留隔离 Worktree") {
		t.Fatalf("retained note missing: %s", withNote)
	}
}

func TestEvaluateTurnOutcomeMapping(t *testing.T) {
	passed, status, errText := EvaluateTurnOutcome(true, "", nil, false)
	if !passed || status != "not_requested" || errText != "" {
		t.Fatalf("no-verify success: %v %s %s", passed, status, errText)
	}
	passed, status, _ = EvaluateTurnOutcome(true, "", &VerifyResult{ExitCode: 0}, true)
	if !passed || status != "passed" {
		t.Fatalf("verify pass: %v %s", passed, status)
	}
	passed, status, errText = EvaluateTurnOutcome(true, "", &VerifyResult{ExitCode: 2}, true)
	if passed || status != "failed" || !strings.Contains(errText, "verify_failed(exit=2)") {
		t.Fatalf("verify fail: %v %s %s", passed, status, errText)
	}
	passed, _, errText = EvaluateTurnOutcome(false, "turn died", nil, false)
	if passed || errText != "turn died" {
		t.Fatalf("turn failure: %v %s", passed, errText)
	}
}
