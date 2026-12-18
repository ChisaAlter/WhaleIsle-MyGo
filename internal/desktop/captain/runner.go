package captain

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"whaleisle/internal/desktop/sshremote"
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
	dshHome        string
	sshDialer      sshDialer
	active         map[string]context.CancelFunc
	parkProbes     map[string]time.Duration
	parkProbeAt    map[string]time.Time
	wake           chan struct{}
	done           chan struct{}
	notify         func(error)
}

// NewWorkRunner starts the lifecycle owner. forbiddenRoots carries the
// ValidateWorkerCwd boundary (home, dsh home, user data); dshHome locates the
// dsh-remote mirror registry the ssh carrier binds worker sessions through.
func NewWorkRunner(parent context.Context, service *Service, host WorkerHost, userData string, forbiddenRoots []string, dshHome string, notify func(error)) *WorkRunner {
	ctx, cancel := context.WithCancel(parent)
	r := &WorkRunner{
		ctx: ctx, cancel: cancel, service: service, host: host,
		userData: userData, forbiddenRoots: forbiddenRoots,
		dshHome:     dshHome,
		active:      map[string]context.CancelFunc{},
		parkProbes:  map[string]time.Duration{},
		parkProbeAt: map[string]time.Time{},
		wake:        make(chan struct{}, 1), done: make(chan struct{}),
		notify: notify,
	}
	r.sshDialer = machineConnector{
		remoteRoot:     filepath.Join(dshHome, "remote-workspaces"),
		knownHostsFile: sshremote.KnownHostsPath(userData),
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
		r.reapParked()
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
		ssh := next.Spec.Carrier == CarrierSSH
		go func(dispatchID string) {
			defer func() {
				r.mu.Lock()
				delete(r.active, dispatchID)
				r.mu.Unlock()
				r.Wake()
			}()
			if ssh {
				r.runSSHLifecycle(ctx, dispatchID)
			} else {
				r.runLifecycle(ctx, dispatchID)
			}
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
		RecordPreset: func(preset, note string) {
			r.service.RecordWorkPreset(dispatchID, x.AttemptEpoch, preset, note)
		},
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

// settleOutcome writes the terminal state AND the item outcome in one
// journal transaction through SettleWorkOutcome: the dispatch link, the
// outcome comment, and needs_you on failure land atomically with the receipt
// under the dispatching bots principal, so neither a crash nor a concurrent
// observer can ever see the settled execution without its item outcome.
func (r *WorkRunner) settleOutcome(ctx context.Context, x *Execution, state string, receipt *Receipt, verify *VerifyResult) {
	verifyDisplay := ""
	if len(x.Spec.VerifyArgv) > 0 {
		verifyDisplay = FormatVerifyCommand(x.Spec.VerifyArgv)
	}
	comment := FormatWorkerOutcomeComment(receipt.Passed, verify, verifyDisplay, receipt.VerifyStatus, receipt.Error, x.DispatchID, receipt.Worktree)
	expected := []string{WorkRunning, WorkVerifying, WorkQueued, WorkParked}
	if _, err := r.service.SettleWorkOutcome(x.DispatchID, x.AttemptEpoch, expected, state, receipt, &ItemOutcome{
		Comment:  comment,
		NeedsYou: !receipt.Passed,
	}); err != nil {
		r.changed(err)
		return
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
