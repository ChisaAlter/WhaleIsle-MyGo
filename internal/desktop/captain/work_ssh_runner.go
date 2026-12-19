package captain

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/desktop/sshremote"
)

// The ssh carrier lifecycle. Every step is idempotent so a resumed parked
// execution simply re-enters the same lifecycle: the remote worktree is
// reused when it already exists, the worker turn is protected by the
// durable-session observe-never-resend rule, verification re-runs freely,
// and settlement is a conditional no-op when a newer state won the race.

// sshLayout is the prepared remote isolation for one ssh execution.
type sshLayout struct {
	RemoteHome string
	RemoteWT   string
	MirrorDir  string
	Branch     string
	BaseRef    string
	BaseSHA    string
	Reused     bool
}

// sshWorktreeRoot is the app-owned remote root every captain worktree lives
// under on the machine: $HOME/.whaleisle-captain/worktrees/.
func sshWorktreeRoot(remoteHome, dispatchID string) string {
	return strings.TrimRight(remoteHome, "/\\") + "/.whaleisle-captain/worktrees/" + dispatchID
}

// prepareSSH validates and creates (or reuses) the remote worktree plus the
// captain mirror binding the worker session. Transport failures bubble up as
// IsTransportError for the parking decision; everything else is a plain
// failure.
func (r *WorkRunner) prepareSSH(ctx context.Context, ex SSHExecutor, x *Execution) (*sshLayout, error) {
	repo := x.SSH.RemoteRepo
	isRepo, err := sshIsGitWorkTree(ctx, ex, repo)
	if err != nil {
		return nil, err
	}
	if !isRepo {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("remote path %q is not a git work tree", repo))
	}
	home, err := sshProbeHome(ctx, ex)
	if err != nil {
		return nil, err
	}
	baseRef := strings.TrimSpace(x.Spec.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	}
	if !git.ValidateBaseRef(baseRef) {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("baseRef %q is not a safe revision", x.Spec.BaseRef))
	}
	branch := strings.TrimSpace(x.Spec.BranchName)
	if branch == "" {
		branch = defaultWorkBranch(x)
	}
	if strings.HasSuffix(branch, "/") || strings.Contains(branch, "//") {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("branchName %q is not a valid git branch name", branch))
	}
	if _, _, code, fmtErr := sshRun(ctx, ex, shellJoin([]string{"git", "check-ref-format", "--branch", branch})); fmtErr != nil {
		return nil, fmtErr
	} else if code != 0 {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("branchName %q is not a valid git branch name", branch))
	}
	resolvedBase := baseRef
	head, err := sshRevParse(ctx, ex, repo, baseRef)
	if err != nil {
		if IsTransportError(err) {
			return nil, err
		}
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("baseRef %q does not resolve on the remote machine", baseRef))
	}
	resolvedBase = head
	wt := sshWorktreeRoot(home, x.DispatchID)
	layout := &sshLayout{RemoteHome: home, RemoteWT: wt, Branch: branch, BaseRef: baseRef, BaseSHA: resolvedBase}
	exists, err := sshPathExists(ctx, ex, wt)
	if err != nil {
		return nil, err
	}
	if exists {
		// Resume path: the worktree of this dispatch already exists, so the
		// earlier attempt created it — reuse, never recreate.
		layout.Reused = true
	} else {
		if err := sshWorktreeAdd(ctx, ex, repo, wt, branch, resolvedBase); err != nil {
			return nil, err
		}
	}
	return layout, nil
}

// ensureCaptainMirror writes the worker session's mirror binding in
// dsh-remote's exact meta format so the bundled plugin routes rw_* tools of
// that session to the remote worktree.
func (r *WorkRunner) ensureCaptainMirror(x *Execution, layout *sshLayout) (string, error) {
	root := filepath.Join(r.dshHome, "remote-workspaces")
	return sshremote.WriteCaptainMirror(root, x.DispatchID, sshremote.MirrorBinding{
		Host: x.SSH.Host, Port: x.SSH.Port, Username: x.SSH.Username,
	}, layout.RemoteWT)
}

// removeCaptainMirror best-effort removes the captain mirror at lifecycle
// end; user mirrors are never matched by the prefix guard.
func (r *WorkRunner) removeCaptainMirror(x *Execution) {
	if strings.TrimSpace(x.MirrorDir) == "" {
		return
	}
	root := filepath.Join(r.dshHome, "remote-workspaces")
	_ = sshremote.RemoveCaptainMirror(root, x.MirrorDir)
}

// park transitions the execution to parked when err is transport-class and
// reports whether it did. step names the lifecycle phase the failure hit.
func (r *WorkRunner) park(x *Execution, step string, err error) bool {
	if !IsTransportError(err) {
		return false
	}
	expected := []string{WorkQueued, WorkRunning, WorkVerifying}
	if _, parkErr := r.service.ParkWork(x.DispatchID, x.AttemptEpoch, expected, "node_offline", step); parkErr != nil {
		r.changed(parkErr)
	}
	return true
}

// runSSHLifecycle is the ssh carrier's per-execution lifecycle. It is entered
// both for fresh queued executions (from startQueued) and for resumed parked
// ones (from the parking reaper) — every step being idempotent makes the
// re-entry safe.
func (r *WorkRunner) runSSHLifecycle(ctx context.Context, dispatchID string) {
	x, err := r.service.GetWork(dispatchID)
	if err != nil || x.SSH == nil {
		return
	}
	ex, err := r.sshDialer.executor(ctx, *x.SSH)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		if r.park(x, "start", err) {
			return
		}
		r.settleFailure(ctx, x, err.Error())
		return
	}
	defer ex.Close()

	layout, err := r.prepareSSH(ctx, ex, x)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		if r.park(x, "start", err) {
			return
		}
		r.settleFailure(ctx, x, err.Error())
		return
	}
	mirrorDir, err := r.ensureCaptainMirror(x, layout)
	if err != nil {
		r.settleFailure(ctx, x, err.Error())
		return
	}
	layout.MirrorDir = mirrorDir

	if x.State == WorkQueued {
		claimed, started, err := r.service.ClaimWork(dispatchID, "", "", "", SSHSetupFacts{
			RemoteHome: layout.RemoteHome, RemoteWT: layout.RemoteWT, MirrorDir: layout.MirrorDir,
		})
		if err != nil || !started {
			if err != nil {
				r.changed(err)
			}
			return
		}
		x = claimed
	}

	// Worker turn: the session cwd is the captain mirror, which binds every
	// rw_* tool call of the session to the remote worktree.
	outcome, runErr := r.host.Run(ctx, WorkerTurn{
		SessionID: x.WorkerSessionID,
		RequestID: workTurnRequestID(x),
		Cwd:       layout.MirrorDir,
		Title:     x.Spec.Title,
		Prompt:    FormatWorkerPromptSSH(x.Spec, x.SSH, layout.RemoteWT),
		RecordPreset: func(preset, note string) {
			r.service.RecordWorkPreset(dispatchID, x.AttemptEpoch, preset, note)
		},
	})
	if runErr != nil {
		if ctx.Err() != nil {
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
		result, vErr := r.verifySSH(ctx, ex, x, layout.RemoteWT)
		if vErr != nil {
			if ctx.Err() != nil {
				return
			}
			if r.park(x, "verify", vErr) {
				return
			}
			r.settleFailure(ctx, x, vErr.Error())
			return
		}
		verify = &result
	}
	if outcome.Interrupted {
		workerSucceeded = false
		if workerError == "" {
			workerError = "worker turn interrupted"
		}
	}

	passed, verifyStatus, errText := EvaluateTurnOutcome(workerSucceeded, workerError, verify, verifyRequested)
	evidence, evErr := r.settleSSHEvidence(ctx, ex, layout)
	if evErr != nil {
		if ctx.Err() != nil {
			return
		}
		if r.park(x, "settle", evErr) {
			return
		}
		// Evidence failure must not lose the outcome itself; settle without it.
		evidence = nil
	}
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
		Worktree:     evidence,
		Summary:      outcome.Summary,
		TreeDigest:   ComputeTreeDigest(evidence, outcome.Summary),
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

// verifySSH runs the allowlisted verify argv in the remote worktree with the
// same timeout and output cap as the local runner (verification.js). The argv
// was validated at submit; the shell line quotes every word.
func (r *WorkRunner) verifySSH(ctx context.Context, ex SSHExecutor, x *Execution, remoteWT string) (VerifyResult, error) {
	result := VerifyResult{}
	verifyCtx, cancel := context.WithTimeout(ctx, VerifyDefaultTimeout)
	defer cancel()
	stdout, stderr, code, err := ex.Exec(verifyCtx, shellInDir(remoteWT, x.Spec.VerifyArgv))
	if err != nil {
		if verifyCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			// A verify timeout is a failing verification, not an offline
			// machine: matching RunVerify, it must not park the execution.
			result.ExitCode = -1
			result.Error = fmt.Sprintf("verification timed out after %s", VerifyDefaultTimeout) // detail-ok: verification evidence payload for the outcome comment, not view state
			return result, nil
		}
		return result, err
	}
	result.ExitCode = code
	combined := strings.TrimSpace(stdout + "\n" + stderr)
	if len(combined) > 1600 {
		combined = combined[len(combined)-1600:]
	}
	result.Tail = combined
	return result, nil
}

// settleSSHEvidence collects the retained-worktree receipt facts remotely:
// head, diffstat and ahead count against base.
func (r *WorkRunner) settleSSHEvidence(ctx context.Context, ex SSHExecutor, layout *sshLayout) (*WorktreeReceipt, error) {
	receipt := &WorktreeReceipt{
		Path:     layout.RemoteWT,
		Branch:   layout.Branch,
		BaseRef:  layout.BaseRef,
		BaseSHA:  layout.BaseSHA,
		Retained: true,
	}
	head, err := sshRevParse(ctx, ex, layout.RemoteWT, "HEAD")
	if err != nil {
		return nil, err
	}
	receipt.Head = head
	base := layout.BaseSHA
	if base == "" {
		base = layout.BaseRef
	}
	if base != "" {
		stat, ahead, err := sshDiffStatShort(ctx, ex, layout.RemoteWT, base)
		if err != nil {
			return nil, err
		}
		receipt.DiffStat = stat
		receipt.Ahead = ahead
	}
	return receipt, nil
}

// --- parking reaper ---

// The probe backoff bounds: probe quickly after the first park, doubling to
// two minutes while the app runs (execution-parking.js's retry-with-backoff).
var (
	parkProbeMin = 10 * time.Second
	parkProbeMax = 2 * time.Minute
)

// reapParked scans parked executions once per loop pass: past the deadline
// the execution expires failed (releasing the slot, atomic item outcome);
// otherwise the machine is probed with per-execution backoff and a reachable
// one resumes into its lifecycle.
func (r *WorkRunner) reapParked() {
	now := time.Now()
	for _, x := range r.service.ListParkedWork() {
		if x.SSH == nil {
			continue
		}
		if x.ParkedDeadline > 0 && now.UnixMilli() >= x.ParkedDeadline {
			r.expireParked(r.ctx, x)
			continue
		}
		r.mu.Lock()
		_, running := r.active[x.DispatchID]
		probe, probed := r.parkProbes[x.DispatchID]
		if !probed {
			probe = parkProbeMin / 2 // first probe quickly after the park
		}
		last := r.parkProbeAt[x.DispatchID]
		r.mu.Unlock()
		if running || now.Sub(last) < probe {
			continue
		}
		r.mu.Lock()
		r.parkProbeAt[x.DispatchID] = now
		next := probe * 2
		if next > parkProbeMax {
			next = parkProbeMax
		}
		r.parkProbes[x.DispatchID] = next
		r.mu.Unlock()
		go r.probeAndResume(x)
	}
}

// probeAndResume dials the parked machine once; reachable means the lifecycle
// re-enters (conditional resume first so a concurrent settle wins the race).
func (r *WorkRunner) probeAndResume(x *Execution) {
	ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
	defer cancel()
	ex, err := r.sshDialer.executor(ctx, *x.SSH)
	if err != nil {
		return // still unreachable; the backoff schedule retries
	}
	ex.Close()
	resumed, ok, err := r.service.ResumeWork(x.DispatchID, x.AttemptEpoch)
	if err != nil || !ok || (resumed.State != WorkRunning && resumed.State != WorkQueued) {
		return
	}
	r.mu.Lock()
	if _, running := r.active[x.DispatchID]; running {
		r.mu.Unlock()
		return
	}
	delete(r.parkProbes, x.DispatchID)
	delete(r.parkProbeAt, x.DispatchID)
	lctx, lcancel := context.WithCancel(r.ctx)
	r.active[x.DispatchID] = lcancel
	r.mu.Unlock()
	go func() {
		defer func() {
			r.mu.Lock()
			delete(r.active, x.DispatchID)
			r.mu.Unlock()
			r.Wake()
		}()
		r.runSSHLifecycle(lctx, x.DispatchID)
	}()
}

// expireParked settles a deadline-exceeded parked execution failed with
// park_deadline_exceeded, atomically writing the item outcome
// (expireParkedExecution in execution-parking.js).
func (r *WorkRunner) expireParked(ctx context.Context, x *Execution) {
	receipt := &Receipt{
		Passed:   false,
		ExitCode: 1,
		Error:    ParkDeadlineExceeded,
	}
	if len(x.Spec.VerifyArgv) > 0 {
		receipt.VerifyStatus = "not_run"
	} else {
		receipt.VerifyStatus = "not_requested"
	}
	r.settleOutcome(ctx, x, WorkFailed, receipt, nil)
	r.mu.Lock()
	delete(r.parkProbes, x.DispatchID)
	delete(r.parkProbeAt, x.DispatchID)
	r.mu.Unlock()
}
