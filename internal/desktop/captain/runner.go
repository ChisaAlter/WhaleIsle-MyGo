package captain

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// WorkRunner owns the execution lifecycle for one connected Host, mirroring
// runLocalWorkerLifecycle in execution-engine.js: queued executions are
// started FIFO inside the admission caps, the worker turn runs in the
// isolated worktree, verification gates success, and settlement writes the
// receipt plus the item outcome with the dispatching bot's principal.
// Closing the Host cancels observation; journaled state survives.
type WorkRunner struct {
	mu             sync.Mutex
	ctx            context.Context
	cancel         context.CancelFunc
	service        *Service
	host           WorkerHost
	userData       string
	forbiddenRoots []string
	active         map[string]context.CancelFunc
	wake           chan struct{}
	done           chan struct{}
	notify         func(error)
}

// NewWorkRunner starts the lifecycle owner. forbiddenRoots carries the
// ValidateWorkerCwd boundary (home, dsh home, user data).
func NewWorkRunner(parent context.Context, service *Service, host WorkerHost, userData string, forbiddenRoots []string, notify func(error)) *WorkRunner {
	ctx, cancel := context.WithCancel(parent)
	r := &WorkRunner{
		ctx: ctx, cancel: cancel, service: service, host: host,
		userData: userData, forbiddenRoots: forbiddenRoots,
		active: map[string]context.CancelFunc{},
		wake:   make(chan struct{}, 1), done: make(chan struct{}),
		notify: notify,
	}
	go r.loop()
	return r
}

// Wake nudges the loop, e.g. right after a bridge submission.
func (r *WorkRunner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *WorkRunner) changed(err error) {
	if r.notify != nil && err != nil {
		r.notify(err)
	}
}

// Close cancels all in-flight observation and waits for the loop.
func (r *WorkRunner) Close() {
	r.cancel()
	r.mu.Lock()
	for _, cancel := range r.active {
		cancel()
	}
	r.mu.Unlock()
	<-r.done
}

func (r *WorkRunner) loop() {
	defer close(r.done)
	unsub := r.service.SubscribeWork(r.Wake)
	defer unsub()
	r.recoverStartup()
	for {
		if r.ctx.Err() != nil {
			return
		}
		r.startQueued()
		select {
		case <-r.ctx.Done():
			return
		case <-r.wake:
		case <-time.After(2 * time.Second):
		}
	}
}

// recoverStartup mirrors the restart rules: active executions were already
// interrupted by the service open; here we only retry pending worktree
// cleanups.
func (r *WorkRunner) recoverStartup() {
	for _, row := range r.service.PendingCleanups() {
		if err := r.runCleanup(r.ctx, row); err != nil {
			r.changed(err)
		}
	}
}

// startQueued claims the next admissible queued execution and spawns its
// lifecycle. One pass per wake keeps admission decisions serialized.
func (r *WorkRunner) startQueued() {
	for {
		next := r.service.NextQueuedWork()
		if next == nil {
			return
		}
		r.mu.Lock()
		if _, running := r.active[next.DispatchID]; running {
			r.mu.Unlock()
			return
		}
		ctx, cancel := context.WithCancel(r.ctx)
		r.active[next.DispatchID] = cancel
		r.mu.Unlock()
		go func(dispatchID string) {
			defer func() {
				r.mu.Lock()
				delete(r.active, dispatchID)
				r.mu.Unlock()
				r.Wake()
			}()
			r.runLifecycle(ctx, dispatchID)
		}(next.DispatchID)
		// One claim per pass: admission is reevaluated after the claim so a
		// burst of wakeups cannot oversubscribe a bot.
		return
	}
}

// runLifecycle is the per-execution worker lifecycle, mirroring
// runLocalWorkerLifecycle: prepare isolation, claim, run the turn, verify,
// settle with evidence, record the item outcome.
func (r *WorkRunner) runLifecycle(ctx context.Context, dispatchID string) {
	x, err := r.service.GetWork(dispatchID)
	if err != nil {
		return
	}
	layout, err := PrepareWorktree(ctx, r.userData, x, r.forbiddenRoots...)
	if err != nil {
		r.settleFailure(ctx, x, err.Error())
		return
	}
	claimed, started, err := r.service.ClaimWork(dispatchID, "", layout.RepoRoot, layout.WorktreePath)
	if err != nil || !started {
		// Another path settled or requeued the row; drop the freshly made
		// worktree through the retryable cleanup path.
		if layout.Isolated {
			r.janitorCleanup(context.Background(), layout, dispatchID)
		}
		if err != nil {
			r.changed(err)
		}
		return
	}
	x = claimed

	workerCwd := layout.WorktreePath
	if !layout.Isolated {
		workerCwd = layout.WorktreePath // same-folder: the validated cwd itself
	}
	outcome, runErr := r.host.Run(ctx, WorkerTurn{
		SessionID: x.WorkerSessionID,
		RequestID: workTurnRequestID(x),
		Cwd:       workerCwd,
		Title:     x.Spec.Title,
		Prompt:    FormatWorkerPrompt(x.Spec, workerCwd),
	})
	if runErr != nil {
		if ctx.Err() != nil {
			// Host loss or shutdown: leave the row running; restart recovery
			// interrupts it without resending.
			return
		}
		r.settleFailure(ctx, x, runErr.Error())
		return
	}

	workerSucceeded := outcome.Succeeded
	workerError := outcome.Error
	var verify *VerifyResult
	verifyRequested := len(x.Spec.VerifyArgv) > 0
	if workerSucceeded && verifyRequested {
		if _, err := r.service.TransitionWork(dispatchID, x.AttemptEpoch, WorkRunning, WorkVerifying); err != nil {
			r.changed(err)
			return
		}
		result := RunVerify(ctx, x.Spec.VerifyArgv, workerCwd, VerifyDefaultTimeout)
		verify = &result
	}
	if outcome.Interrupted {
		workerSucceeded = false
		if workerError == "" {
			workerError = "worker turn interrupted"
		}
	}

	passed, verifyStatus, errText := EvaluateTurnOutcome(workerSucceeded, workerError, verify, verifyRequested)
	worktreeEvidence := SettleWorktreeEvidence(ctx, x, layout)
	exitCode := 0
	if !passed {
		exitCode = 1
		if verify != nil && workerSucceeded {
			exitCode = verify.ExitCode
		}
	}
	receipt := &Receipt{
		Passed:       passed,
		ExitCode:     exitCode,
		VerifyStatus: verifyStatus,
		Worktree:     worktreeEvidence,
		Summary:      outcome.Summary,
		TreeDigest:   ComputeTreeDigest(worktreeEvidence, outcome.Summary),
		Error:        errText,
	}
	if verify != nil {
		receipt.VerifyTail = verify.Tail
	}
	state := WorkSucceeded
	if !passed {
		state = WorkFailed
	}
	r.settleOutcome(ctx, x, state, receipt, verify)
}

// workTurnRequestID derives the durable prompt request id for the attempt.
func workTurnRequestID(x *Execution) string {
	return fmt.Sprintf("%s/turn/%d", x.DispatchID, x.AttemptEpoch)
}

// settleFailure is the pre-turn failure path (setup/transport errors).
func (r *WorkRunner) settleFailure(ctx context.Context, x *Execution, errText string) {
	receipt := &Receipt{
		Passed:   false,
		ExitCode: 1,
		Error:    errText,
	}
	if len(x.Spec.VerifyArgv) > 0 {
		receipt.VerifyStatus = "not_run"
	} else {
		receipt.VerifyStatus = "not_requested"
	}
	r.settleOutcome(ctx, x, WorkFailed, receipt, nil)
}

// settleOutcome writes the terminal state and records the item outcome,
// mirroring settleExecution plus recordWorkerItemOutcome: the dispatch link,
// the outcome comment, and needs_you on failure — all with the dispatching
// bot's principal.
func (r *WorkRunner) settleOutcome(ctx context.Context, x *Execution, state string, receipt *Receipt, verify *VerifyResult) {
	expected := []string{WorkRunning, WorkVerifying, WorkQueued}
	settled, err := r.service.SettleWork(x.DispatchID, x.AttemptEpoch, expected, state, receipt)
	if err != nil {
		r.changed(err)
		return
	}
	if settled.State != state {
		// A newer state won the race; the late settle is a no-op.
		return
	}
	r.recordItemOutcome(x, receipt, verify)
}

// recordItemOutcome mirrors recordWorkerItemOutcome in worktree-runner.js:
// link + comment on the tracked item, needs_you on failure. Errors surface
// through notify but never rewrite the settled execution.
func (r *WorkRunner) recordItemOutcome(x *Execution, receipt *Receipt, verify *VerifyResult) {
	if x.ItemUID == "" {
		return
	}
	principal := BotPrincipal(x.BotID)
	verifyDisplay := ""
	if len(x.Spec.VerifyArgv) > 0 {
		verifyDisplay = FormatVerifyCommand(x.Spec.VerifyArgv)
	}
	comment := FormatWorkerOutcomeComment(receipt.Passed, verify, verifyDisplay, receipt.VerifyStatus, receipt.Error, x.DispatchID, receipt.Worktree)

	if _, err := r.service.Apply(Command{
		Type:      CmdLink,
		UID:       x.ItemUID,
		RequestID: x.DispatchID + "/link",
		Links:     []Link{{Kind: LinkDispatch, Ref: x.DispatchID}},
	}, principal); err != nil {
		if domErr, ok := err.(*Error); !ok || domErr.Code != ErrCodeNotFound {
			r.changed(fmt.Errorf("worker outcome link: %w", err))
		}
		return // no item means no outcome comment either
	}
	status := ""
	if !receipt.Passed {
		status = StatusNeedsYou
	}
	if _, err := r.service.Apply(Command{
		Type:      CmdComment,
		UID:       x.ItemUID,
		RequestID: x.DispatchID + "/outcome",
		Text:      &comment,
	}, principal); err != nil {
		r.changed(fmt.Errorf("worker outcome comment: %w", err))
	}
	if status != "" {
		if _, err := r.service.Apply(Command{
			Type:      CmdUpdate,
			UID:       x.ItemUID,
			RequestID: x.DispatchID + "/needs-you",
			Status:    &status,
		}, principal); err != nil {
			r.changed(fmt.Errorf("worker outcome needs_you: %w", err))
		}
	}
}

// janitorCleanup journals and runs the removal of a worktree whose execution
// never started, mirroring the DB-persisted teardown of worktree-runner.js.
func (r *WorkRunner) janitorCleanup(ctx context.Context, layout *WorktreeLayout, dispatchID string) {
	row := WorktreeCleanup{
		DispatchID: dispatchID,
		RepoRoot:   layout.RepoRoot,
		Path:       layout.WorktreePath,
		Branch:     layout.Branch,
	}
	if err := r.service.JournalWorktreeCleanup(row); err != nil {
		r.changed(err)
		return
	}
	if err := r.runCleanup(ctx, row); err != nil {
		r.changed(err)
	}
}

func (r *WorkRunner) runCleanup(ctx context.Context, row WorktreeCleanup) error {
	if row.Path == "" || row.RepoRoot == "" {
		return r.service.MarkCleanupDone(row.DispatchID)
	}
	if err := removeWorktree(ctx, row); err != nil {
		return err
	}
	return r.service.MarkCleanupDone(row.DispatchID)
}

// ErrWorkCanceled is returned to observers when the Host is lost mid-turn.
var ErrWorkCanceled = errors.New("worker host connection closed")
