package captain

import (
	"crypto/rand"
	"fmt"
	"strings"
)

// ListWork returns executions for one bot (or all when botID is empty),
// oldest first, mirroring the bot_work_list ordering. openOnly filters out
// terminal states.
func (s *Service) ListWork(botID string, openOnly bool) []*Execution {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*Execution{}
	for _, id := range s.execOrder {
		x := s.executions[id]
		if botID != "" && x.BotID != botID {
			continue
		}
		if openOnly && x.Terminal() {
			continue
		}
		dup := *x
		out = append(out, &dup)
	}
	return out
}

// GetWork reads one execution by dispatch id.
func (s *Service) GetWork(dispatchID string) (*Execution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return nil, fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	dup := *x
	return &dup, nil
}

// admissionLocked counts active (running/verifying) executions, mirroring
// activeCount in work-store-executions.js.
func (s *Service) admissionLocked(botID string) (botActive, globalActive int) {
	for _, x := range s.executions {
		if !x.Active() {
			continue
		}
		globalActive++
		if x.BotID == botID {
			botActive++
		}
	}
	return botActive, globalActive
}

// NextQueuedWork returns the oldest queued execution that fits inside both
// concurrency caps, or nil. FIFO per the phase-3a admission design.
func (s *Service) NextQueuedWork() *Execution {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.execOrder {
		x := s.executions[id]
		if x.State != WorkQueued {
			continue
		}
		botActive, globalActive := s.admissionLocked(x.BotID)
		if botActive >= WorkMaxPerBot || globalActive >= WorkMaxGlobal {
			return nil
		}
		dup := *x
		return &dup
	}
	return nil
}

// ClaimWork moves a queued execution to running inside the concurrency caps,
// journaled with a freshly drawn worker session id BEFORE any Host request
// uses it — the durable-identity rule of proactive's runner. The attempt
// epoch increments on every claim so late callbacks of a superseded attempt
// cannot overwrite newer state. started is false when admission still blocks.
// SSHSetupFacts journals the ssh carrier's setup facts with the claim in one
// commit: the remote home probed once, the remote worktree path, and the
// captain mirror binding the worker session cwd's into.
type SSHSetupFacts struct {
	RemoteHome string
	RemoteWT   string
	MirrorDir  string
}

func (s *Service) ClaimWork(dispatchID, workerSessionID, repoRoot, worktreePath string, sshSetup ...SSHSetupFacts) (*Execution, bool, error) {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return nil, false, fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	if x.State != WorkQueued {
		dup := *x
		return &dup, false, nil
	}
	botActive, globalActive := s.admissionLocked(x.BotID)
	if botActive >= WorkMaxPerBot || globalActive >= WorkMaxGlobal {
		dup := *x
		return &dup, false, nil
	}
	next := *x
	next.State = WorkRunning
	next.AttemptEpoch++
	if workerSessionID == "" {
		workerSessionID = "ws-" + rand.Text()
	}
	next.WorkerSessionID = workerSessionID
	next.RepoRoot = repoRoot
	next.WorktreePath = worktreePath
	if len(sshSetup) > 0 {
		next.RemoteHome = sshSetup[0].RemoteHome
		next.RemoteWT = sshSetup[0].RemoteWT
		next.MirrorDir = sshSetup[0].MirrorDir
	}
	next.UpdatedAt = s.now().UnixMilli()
	if err := s.commit(record{Type: "execution", Execution: &next}); err != nil {
		return nil, false, err
	}
	s.executions[dispatchID] = &next
	s.version.Add(1)
	s.notifySubsLocked()
	dup := next
	return &dup, true, nil
}

// TransitionWork applies a conditional state change keyed by
// (dispatchID, attemptEpoch, expected state): a mismatch is a no-op success,
// mirroring transitionExecutionState's guard against late callbacks.
func (s *Service) TransitionWork(dispatchID string, epoch int, expected, next string) (*Execution, error) {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return nil, fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	if x.AttemptEpoch != epoch || x.State != expected {
		dup := *x
		return &dup, nil
	}
	updated := *x
	updated.State = next
	updated.UpdatedAt = s.now().UnixMilli()
	if err := s.commit(record{Type: "execution", Execution: &updated}); err != nil {
		return nil, err
	}
	s.executions[dispatchID] = &updated
	s.version.Add(1)
	s.notifySubsLocked()
	dup := updated
	return &dup, nil
}

// SettleWork terminally settles an execution with its receipt, conditional on
// (epoch, expected states). expected lists the states a settle may overwrite
// (running/verifying for a finished attempt; queued for a pre-start cancel).
// A stale settle is a no-op returning the current row.
func (s *Service) SettleWork(dispatchID string, epoch int, expected []string, state string, receipt *Receipt) (*Execution, error) {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return nil, fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	matched := x.AttemptEpoch == epoch
	if matched {
		matched = false
		for _, want := range expected {
			if x.State == want {
				matched = true
				break
			}
		}
	}
	if !matched {
		dup := *x
		return &dup, nil
	}
	if receipt != nil && receipt.SettledAt == 0 {
		receipt.SettledAt = s.now().UnixMilli()
	}
	updated := *x
	updated.State = state
	updated.Receipt = receipt
	updated.UpdatedAt = s.now().UnixMilli()
	if err := s.commit(record{Type: "execution", Execution: &updated}); err != nil {
		return nil, err
	}
	s.executions[dispatchID] = &updated
	s.version.Add(1)
	s.notifySubsLocked()
	dup := updated
	return &dup, nil
}

// InterruptActiveWork marks every running/verifying execution interrupted on
// service open: the Host turn cannot be resumed or re-sent safely after a
// restart, mirroring execution-engine.js startup recovery. Queued rows stay
// queued. The interruption and its item outcome comment commit in ONE
// journal transaction per execution so a crash can never leave the execution
// interrupted without the owner-visible explanation. Returns the interrupted
// rows for diagnostics.
func (s *Service) InterruptActiveWork() []*Execution {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	interrupted := []*Execution{}
	for _, id := range s.execOrder {
		x := s.executions[id]
		// Parked rows stay parked: the machine may simply be unreachable and
		// the parking reaper resumes or expires them — interrupting them here
		// would lose the execution Wisle's parking exists to preserve.
		if x.State != WorkRunning && x.State != WorkVerifying {
			continue
		}
		updated := *x
		updated.State = WorkInterrupted
		updated.UpdatedAt = s.now().UnixMilli()
		updated.Receipt = &Receipt{
			Passed:    false,
			ExitCode:  -1,
			Error:     "The worker turn did not finish before the app stopped. The turn was not resent; inspect the session before retrying.",
			SettledAt: updated.UpdatedAt,
		}
		records := []record{{Type: "execution", Execution: &updated}}
		comment := fmt.Sprintf("Worker 执行中断：应用重启前执行未完成（dispatchId=%s）。执行未自动重发；如需继续请重新分派。", x.DispatchID)
		itemRecords, receiptRecords, tx := s.outcomeRecordsLocked(x, &ItemOutcome{
			Comment:       comment,
			RequestSuffix: "interrupted",
		}, false)
		records = append(records, itemRecords...)
		records = append(records, receiptRecords...)
		if err := s.commit(records...); err != nil {
			return interrupted
		}
		if tx != nil {
			tx.publish()
		}
		s.storeReceiptsLocked(receiptRecords)
		s.executions[id] = &updated
		s.version.Add(1)
		s.notifySubsLocked()
		dup := updated
		interrupted = append(interrupted, &dup)
	}
	return interrupted
}

// JournalWorktreeCleanup persists a pending removal before the delete runs;
// replay keeps it until MarkCleanupDone. Crash-safe teardown mirroring
// worktree-runner.js's DB-persisted cleanup.
func (s *Service) JournalWorktreeCleanup(row WorktreeCleanup) error {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	row.Done = false
	if err := s.commit(record{Type: "worktree.cleanup", Cleanup: &row}); err != nil {
		return err
	}
	dup := row
	s.cleanups[row.DispatchID] = &dup
	return nil
}

// MarkCleanupDone retires a cleanup row after the remove succeeded.
func (s *Service) MarkCleanupDone(dispatchID string) error {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.cleanups[dispatchID]
	if !ok || row.Done {
		return nil
	}
	updated := *row
	updated.Done = true
	if err := s.commit(record{Type: "worktree.cleanup", Cleanup: &updated}); err != nil {
		return err
	}
	s.cleanups[dispatchID] = &updated
	return nil
}

// PendingCleanups lists unfinished worktree removals for restart retry.
func (s *Service) PendingCleanups() []WorktreeCleanup {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []WorktreeCleanup{}
	for _, row := range s.cleanups {
		if !row.Done {
			out = append(out, *row)
		}
	}
	return out
}

// slugify mirrors execution-engine.js's branch slug derivation.
func slugify(text string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if ok {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

// RecordWorkPreset journals the worker session's applied access mode on the
// execution, conditional on the attempt epoch so a late record from a
// previous attempt cannot overwrite a newer one. A stale record is a no-op.
func (s *Service) RecordWorkPreset(dispatchID string, epoch int, preset, note string) {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok || x.AttemptEpoch != epoch || x.Terminal() {
		return
	}
	updated := *x
	updated.PermissionPreset = preset
	updated.PermissionNote = note
	updated.UpdatedAt = s.now().UnixMilli()
	if err := s.commit(record{Type: "execution", Execution: &updated}); err != nil {
		return
	}
	s.executions[dispatchID] = &updated
	s.version.Add(1)
	s.notifySubsLocked()
}
