package bots

import (
	"fmt"
	"strings"
)

// routines.go ports the routine runtime rules of control-plane.js and
// routine-runs.js: save/toggle/delete validation, the queue-run pipeline,
// settlement from bridge-forwarded turn-end summaries, missed detection and
// watch bookkeeping. Watch execution (HTTP/command) lives in the app-layer
// scheduler; this package only consumes its result, keeping the domain pure.
//
// Native deviation ledger (all deliberate, documented in the phase report):
// the plugin awaited the in-process wake before answering routine/run; the
// native owner queues the wake handoff for the bridge drain instead, and a
// reported wake failure fails the run with the plugin's failure semantics.

const (
	// MaxRoutineRunHistory mirrors MAX_ROUTINE_RUN_HISTORY (routine-runs.js:17).
	MaxRoutineRunHistory = 50
	// MaxRoutineOutput caps run output text (control-plane.js MAX_ROUTINE_OUTPUT).
	MaxRoutineOutput = 8_000
	// MaxWatchValue caps the watch target (control-plane.js MAX_WATCH_VALUE).
	MaxWatchValue = 4_000
	// MaxWatchTimeoutMs caps the watch timeout (control-plane.js:91).
	MaxWatchTimeoutMs = 300_000
)

// Run terminal/active vocabulary (routine-runs.js:1-15).
const (
	RunQueued      = "queued"
	RunRunning     = "running"
	RunCompleted   = "completed"
	RunFailed      = "failed"
	RunInterrupted = "interrupted"
)

func runActive(status string) bool {
	return status == RunQueued || status == RunRunning
}

// RoutineOccupied mirrors routineOccupied (control-plane.js:82): an active
// outcome, or a pending run whose mail is still in some inbox.
func (s *Service) RoutineOccupied(routine Routine) bool {
	if routine.LastOutcome == RunQueued || routine.LastOutcome == RunRunning {
		return true
	}
	if routine.LastOutcome == RunCompleted || routine.LastOutcome == RunFailed {
		return false
	}
	if routine.PendingRunID == "" {
		return false
	}
	for _, item := range s.Items() {
		for _, mail := range item.Inbox {
			if mail.RoutineID == routine.ID && mail.RunID == routine.PendingRunID {
				return true
			}
		}
	}
	return false
}

// NormalizeRoutineWatch mirrors normalizeRoutineWatch (control-plane.js:86).
func NormalizeRoutineWatch(watch *RoutineWatch) (*RoutineWatch, error) {
	if watch == nil {
		return nil, nil
	}
	if watch.Kind != "url" && watch.Kind != "command" {
		return nil, fmt.Errorf("Invalid routine watch kind.")
	}
	value := strings.TrimSpace(watch.Value)
	if value == "" || len(value) > MaxWatchValue {
		return nil, fmt.Errorf("Invalid routine watch target.")
	}
	if watch.Kind == "url" {
		if _, err := ValidateRoutineWatchURL(value); err != nil {
			return nil, err
		}
	}
	timeout := watch.TimeoutMs
	if timeout == 0 {
		timeout = 15_000
	}
	if timeout < 1 || timeout > MaxWatchTimeoutMs {
		return nil, fmt.Errorf("watch timeout must be between 1 and %d", MaxWatchTimeoutMs)
	}
	return &RoutineWatch{Kind: watch.Kind, Value: value, TimeoutMs: timeout}, nil
}

// normalizeContextFrom mirrors normalizeContextFrom (control-plane.js:97):
// keeps 'self' plus ids of other routines owned by the same bot, capped at 3.
func normalizeContextFrom(input []string, hasInput bool, current *Routine, routines []Routine, botID string) []string {
	source := input
	if !hasInput && current != nil {
		source = current.ContextFrom
	}
	candidates := map[string]bool{}
	currentID := ""
	if current != nil {
		currentID = current.ID
	}
	for _, row := range routines {
		if row.ID != currentID && row.BotID == botID {
			candidates[row.ID] = true
		}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, entry := range source {
		entry = strings.TrimSpace(entry)
		if entry == "" || seen[entry] {
			continue
		}
		if entry != "self" && !candidates[entry] {
			continue
		}
		seen[entry] = true
		out = append(out, entry)
		if len(out) == 3 {
			break
		}
	}
	return out
}

// RoutineSaveInput is the owner/editor routine draft. Pointer/flag fields
// distinguish "absent" (keep current) from explicit values on update, like
// the plugin's Object.hasOwn checks.
type RoutineSaveInput struct {
	ID               string
	BotID            string
	Name             string
	Prompt           string
	Schedule         string
	HasSchedule      bool
	IntervalMinutes  int
	HasInterval      bool
	Timezone         string
	MaxRuns          int
	HasMaxRuns       bool
	Enabled          bool
	ContextFrom      []string
	HasContextFrom   bool
	SilentAllowed    bool
	HasSilentAllowed bool
	Watch            *RoutineWatch
	HasWatch         bool
}

// SaveRoutine mirrors routineCommand save (control-plane.js:362-404).
func (s *Service) SaveRoutine(input RoutineSaveInput) (Routine, error) {
	var saved Routine
	err := s.mutate(func(tx *tx) error {
		at := s.nowMs()
		routines := s.routineSliceLocked()
		var current *Routine
		if input.ID != "" {
			if existing, ok := s.routines[input.ID]; ok {
				cp := cloneRoutine(existing)
				current = &cp
			} else {
				return wrapSentinel(ErrNotFound, "Routine not found.")
			}
		}
		if current == nil && len(routines) >= MaxRoutines {
			return fmt.Errorf("Routine limit reached.")
		}
		target, ok := s.items[input.BotID]
		if !ok || target.Kind == "room" {
			return wrapSentinel(ErrNotFound, "Bot is unavailable.")
		}
		var scheduleText string
		var interval int
		var hasInterval bool
		switch {
		case input.HasSchedule:
			scheduleText = input.Schedule
		case input.HasInterval:
			scheduleText = ""
			interval = input.IntervalMinutes
			hasInterval = true
		case current != nil:
			scheduleText = current.Schedule
			interval = current.IntervalMinutes
			hasInterval = current.IntervalMinutes > 0
		}
		zone := input.Timezone
		if zone == "" && current != nil {
			zone = current.Timezone
		}
		schedule, err := NormalizeRoutineSchedule(scheduleText, interval, hasInterval, zone)
		if err != nil {
			return err
		}
		maxRuns := 0
		if input.HasMaxRuns {
			maxRuns = input.MaxRuns
			if maxRuns < 0 || maxRuns > 100000 {
				return fmt.Errorf("run limit must be between 0 and 100000")
			}
		} else if current != nil {
			maxRuns = current.MaxRuns
		}
		if input.Enabled && maxRuns > 0 && current != nil && maxRuns <= current.RunCount {
			return fmt.Errorf("Run limit must exceed the current run count before enabling.")
		}
		name := strings.TrimSpace(input.Name)
		if name == "" || len([]rune(name)) > 120 {
			return fmt.Errorf("routine name is required (max 120 chars)")
		}
		prompt := strings.TrimSpace(input.Prompt)
		if prompt == "" || len([]rune(prompt)) > 8000 {
			return fmt.Errorf("routine prompt is required (max 8000 chars)")
		}
		contextFrom := normalizeContextFrom(input.ContextFrom, input.HasContextFrom, current, routines, input.BotID)
		silentAllowed := true
		if input.HasSilentAllowed {
			silentAllowed = input.SilentAllowed
		} else if current != nil {
			silentAllowed = current.SilentAllowed
		}
		var watch *RoutineWatch
		if input.HasWatch {
			watch, err = NormalizeRoutineWatch(input.Watch)
			if err != nil {
				return err
			}
		} else if current != nil {
			watch = current.Watch
		}
		watchChanged := !watchEqual(watch, currentWatch(current))

		next := Routine{}
		if current != nil {
			next = cloneRoutine(current)
		}
		if next.ID == "" {
			next.ID = newID()
		}
		next.Name = name
		next.BotID = input.BotID
		next.Prompt = prompt
		next.Schedule = schedule.Schedule
		next.Timezone = schedule.Timezone
		next.MaxRuns = maxRuns
		next.IntervalMinutes = schedule.IntervalMinutes
		next.Enabled = input.Enabled
		next.NextRunAt = NextRoutineRun(schedule, at)
		if next.CreatedAt == 0 {
			next.CreatedAt = at
		}
		next.UpdatedAt = at
		next.FailureCount = 0
		next.LastError = ""
		next.ContextFrom = contextFrom
		next.SilentAllowed = silentAllowed
		next.Watch = watch
		if watchChanged {
			next.WatchHash = ""
			next.LastWatchCheckAt = ""
		}
		// A freshly-saved disabled routine interrupts an undelivered queued run
		// (control-plane.js:406-412).
		if !next.Enabled && next.LastOutcome == RunQueued {
			next = updateRoutineRun(next, next.PendingRunID, routineRunPatch{
				Status:   RunInterrupted,
				Error:    "Routine was paused before execution.",
				EndedAt:  at,
				HasError: true,
			})
			next.PendingRunID = ""
			next.LastOutcome = ""
			next.RunSessionID = ""
			next.RunTurn = 0
		}
		tx.putRoutine(next)
		tx.appendAudit(auditRow("routine.save", "", "user", next.BotID, next.Name, at))
		saved = next
		return nil
	})
	return saved, err
}

func currentWatch(current *Routine) *RoutineWatch {
	if current == nil {
		return nil
	}
	return current.Watch
}

func watchEqual(a, b *RoutineWatch) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// ToggleRoutine mirrors the toggle branch (control-plane.js:398-402): flips
// enabled, clears failures, re-arms nextRunAt.
func (s *Service) ToggleRoutine(id string) (Routine, error) {
	var out Routine
	err := s.mutate(func(tx *tx) error {
		current, ok := s.routines[id]
		if !ok {
			return wrapSentinel(ErrNotFound, "Routine not found.")
		}
		at := s.nowMs()
		next := cloneRoutine(current)
		next.Enabled = !current.Enabled
		next.FailureCount = 0
		next.LastError = ""
		schedule, err := ScheduleFromRoutine(next)
		if err != nil {
			return err
		}
		next.NextRunAt = NextRoutineRun(schedule, at)
		next.UpdatedAt = at
		if !next.Enabled && next.LastOutcome == RunQueued {
			next = updateRoutineRun(next, next.PendingRunID, routineRunPatch{
				Status:   RunInterrupted,
				Error:    "Routine was paused before execution.",
				EndedAt:  at,
				HasError: true,
			})
			next.PendingRunID = ""
			next.LastOutcome = ""
			next.RunSessionID = ""
			next.RunTurn = 0
		}
		// Disabling cancels only undelivered durable mail (control-plane.js:417-420).
		if !next.Enabled || current.LastOutcome == RunFailed {
			s.scrubRoutineMailLocked(tx, id)
		}
		tx.putRoutine(next)
		tx.appendAudit(auditRow("routine.toggle", "", "user", next.BotID, next.Name, at))
		out = next
		return nil
	})
	return out, err
}

func (s *Service) scrubRoutineMailLocked(tx *tx, routineID string) {
	for _, itemID := range s.itemOrder {
		item := s.items[itemID]
		if item == nil {
			continue
		}
		kept := item.Inbox[:0]
		changed := false
		for _, mail := range item.Inbox {
			if mail.RoutineID == routineID {
				changed = true
				continue
			}
			kept = append(kept, mail)
		}
		if changed {
			next := cloneItem(item)
			next.Inbox = append([]InboxMail{}, kept...)
			tx.putItem(next)
		}
	}
}

// DeleteRoutine mirrors the delete branch: row removal, mail scrub, audit.
// The notepad file removal is the caller's concern (filesystem ownership).
func (s *Service) DeleteRoutine(id string) (Routine, error) {
	var removed Routine
	err := s.mutate(func(tx *tx) error {
		current, ok := s.routines[id]
		if !ok {
			return wrapSentinel(ErrNotFound, "Routine not found.")
		}
		removed = cloneRoutine(current)
		s.scrubRoutineMailLocked(tx, id)
		tx.deleteRoutine(id)
		tx.appendAudit(auditRow("routine.delete", "", "user", current.BotID, current.Name, s.nowMs()))
		return nil
	})
	return removed, err
}

// --- run history (routine-runs.js port) --------------------------------------

func normalizeRun(input RoutineRun) RoutineRun {
	if input.Trigger != "manual" {
		input.Trigger = "schedule"
	}
	switch input.Status {
	case RunQueued, RunRunning, RunCompleted, RunFailed, RunInterrupted:
	default:
		input.Status = RunQueued
	}
	return input
}

func trimRunHistory(history []RoutineRun) []RoutineRun {
	if len(history) <= MaxRoutineRunHistory {
		return history
	}
	active := map[string]bool{}
	activeCount := 0
	for _, run := range history {
		if runActive(run.Status) {
			active[run.RunID] = true
			activeCount++
		}
	}
	terminalLimit := MaxRoutineRunHistory - activeCount
	if terminalLimit < 0 {
		terminalLimit = 0
	}
	keptTerminal := map[string]bool{}
	if terminalLimit > 0 {
		count := 0
		for index := len(history) - 1; index >= 0 && count < terminalLimit; index-- {
			run := history[index]
			if runActive(run.Status) {
				continue
			}
			keptTerminal[run.RunID] = true
			count++
		}
	}
	out := make([]RoutineRun, 0, MaxRoutineRunHistory)
	for _, run := range history {
		if active[run.RunID] || keptTerminal[run.RunID] {
			out = append(out, run)
		}
	}
	return out
}

type routineRunPatch struct {
	Status    string
	SessionID string
	Turn      int
	Error     string
	HasError  bool
	Output    string
	HasOutput bool
	Silent    bool
	StartedAt int64
	EndedAt   int64
}

func updateRoutineRun(routine Routine, runID string, patch routineRunPatch) Routine {
	if runID == "" {
		return routine
	}
	history := append([]RoutineRun{}, routine.RunHistory...)
	index := -1
	for i, run := range history {
		if run.RunID == runID {
			index = i
			break
		}
	}
	if index < 0 && routine.PendingRunID == runID {
		// Legacy row synthesis (routine-runs.js updateRoutineRun).
		status := RunQueued
		if routine.LastOutcome == RunRunning {
			status = RunRunning
		}
		legacy := normalizeRun(RoutineRun{
			RunID:     runID,
			RoutineID: routine.ID,
			BotID:     routine.BotID,
			Trigger:   "schedule",
			Status:    status,
			SessionID: routine.RunSessionID,
			Turn:      routine.RunTurn,
			Error:     routine.LastError,
			CreatedAt: routine.LastRunAt,
			StartedAt: func() int64 {
				if routine.LastOutcome == RunRunning {
					return routine.LastRunAt
				}
				return 0
			}(),
		})
		history = append(history, legacy)
		index = len(history) - 1
	}
	if index < 0 {
		return routine
	}
	next := history[index]
	if patch.Status != "" {
		next.Status = patch.Status
	}
	if patch.SessionID != "" {
		next.SessionID = patch.SessionID
	}
	if patch.Turn != 0 {
		next.Turn = patch.Turn
	}
	if patch.HasError {
		next.Error = patch.Error
	}
	if patch.HasOutput {
		next.Output = patch.Output
	}
	if patch.Silent {
		next.Silent = true
	}
	if patch.StartedAt != 0 {
		next.StartedAt = patch.StartedAt
	}
	if patch.EndedAt != 0 {
		next.EndedAt = patch.EndedAt
	}
	history[index] = normalizeRun(next)
	routine.RunHistory = trimRunHistory(history)
	return routine
}

func appendRoutineRun(routine Routine, run RoutineRun) Routine {
	run = normalizeRun(run)
	history := make([]RoutineRun, 0, len(routine.RunHistory)+1)
	for _, entry := range routine.RunHistory {
		if entry.RunID != run.RunID {
			history = append(history, entry)
		}
	}
	history = append(history, run)
	routine.RunHistory = trimRunHistory(history)
	return routine
}

// IsSilentResponse mirrors isSilentResponse (routine-runs.js:54): the whole
// trimmed reply, its first line, or its last line being exactly [SILENT].
func IsSilentResponse(text string) bool {
	value := strings.TrimSpace(text)
	if value == "" {
		return false
	}
	if value == "[SILENT]" {
		return true
	}
	lines := strings.Split(value, "\n")
	first := strings.TrimSpace(lines[0])
	last := strings.TrimSpace(lines[len(lines)-1])
	return first == "[SILENT]" || last == "[SILENT]"
}

// --- queue + settle -----------------------------------------------------------

// WatchOutcome is the app-layer watch execution result handed to the domain.
// A failed check is not 'unchanged' (control-plane.js:490): the run queues
// anyway with the error recorded.
type WatchOutcome struct {
	Hash      string
	Content   string
	Error     string
	CheckedAt string // ISO timestamp
}

// RoutineRunResult reports a queued (or immediately failed) run.
type RoutineRunResult struct {
	Queued  bool    `json:"queued"`
	Skipped string  `json:"skipped,omitempty"` // why nothing happened
	RunID   string  `json:"runId,omitempty"`
	Routine Routine `json:"routine"`
}

// QueueRoutineRun mirrors runRoutine's journal mutation (control-plane.js:469-570)
// with the wake as a durable handoff: the bot's WakePending row is set and the
// bridge drain executes it. force bypasses enabled/nextRunAt/watch (manual run).
func (s *Service) QueueRoutineRun(id string, force bool, watch WatchOutcome, notepad string) (RoutineRunResult, error) {
	var result RoutineRunResult
	err := s.mutate(func(tx *tx) error {
		at := s.nowMs()
		current, ok := s.routines[id]
		if !ok {
			return wrapSentinel(ErrNotFound, "Routine not found.")
		}
		routine := cloneRoutine(current)
		if !force && (!routine.Enabled || routine.NextRunAt > at) {
			result.Skipped = "not due"
			result.Routine = routine
			return nil
		}
		if RoutineReachedLimit(routine, routine.RunCount) {
			if force {
				return fmt.Errorf("Routine run limit reached.")
			}
			result.Skipped = "limit"
			result.Routine = routine
			return nil
		}
		if s.RoutineOccupied(routine) {
			result.Skipped = "occupied"
			result.Routine = routine
			return nil
		}
		target, targetOK := s.items[routine.BotID]
		if targetOK && target.Kind == "room" {
			targetOK = false
		}
		// Watch bookkeeping: unchanged skips the run entirely (with nextRunAt
		// re-armed); a failed check records and still queues.
		if !force && routine.Watch != nil && watch.CheckedAt != "" {
			switch {
			case watch.Error != "":
				routine.LastWatchCheckAt = watch.CheckedAt
			case watch.Hash != "" && watch.Hash == routine.WatchHash:
				schedule, err := ScheduleFromRoutine(routine)
				if err == nil {
					routine.NextRunAt = NextRoutineRun(schedule, at)
				}
				routine.LastWatchCheckAt = watch.CheckedAt
				routine.UpdatedAt = at
				tx.putRoutine(routine)
				tx.appendAudit(auditRow("routine.watch_unchanged", "", "user", routine.BotID, routine.Name, at))
				result.Skipped = "watch-unchanged"
				result.Routine = routine
				return nil
			default:
				routine.WatchHash = watch.Hash
				routine.LastWatchCheckAt = watch.CheckedAt
			}
		}
		runID := newID()
		schedule, schedErr := ScheduleFromRoutine(routine)
		trigger := "schedule"
		if force {
			trigger = "manual"
		}
		nextRunCount := routine.RunCount + 1
		queued := appendRoutineRun(routine, RoutineRun{
			RunID:     runID,
			RoutineID: routine.ID,
			BotID:     routine.BotID,
			Trigger:   trigger,
			Status:    RunQueued,
			CreatedAt: at,
		})
		queued.PendingRunID = runID
		queued.LastOutcome = RunQueued
		queued.RunSessionID = ""
		queued.RunTurn = 0
		queued.RunCount = nextRunCount
		queued.LastRunAt = at
		if schedErr == nil {
			once := schedule.Kind == "once"
			queued.Enabled = routine.Enabled && !once && !RoutineReachedLimit(routine, nextRunCount)
			if !force {
				queued.NextRunAt = NextRoutineRun(schedule, at)
			}
		}
		queued.FailureCount = routine.FailureCount
		queued.LastError = watch.Error
		queued.UpdatedAt = at

		if !targetOK {
			// The bot is unavailable: the run fails in the same transaction
			// exactly like the plugin's pre-wake failure path.
			failed := s.failRoutineLocked(tx, queued, runID, "Routine bot is unavailable.", at, queued.NextRunAt, "")
			result.Routine = failed
			result.RunID = runID
			return nil
		}

		// Assemble the routine mail with the contextFrom outputs
		// (control-plane.js:530-540): 'self' maps to the routine's own
		// lastOutput, other entries to same-bot routines, capped at 3.
		previousOutput, contextRows := s.routineContextOutputsLocked(routine)
		contextOutputs := make([]InboxContextOutput, 0, len(contextRows))
		for _, row := range contextRows {
			contextOutputs = append(contextOutputs, InboxContextOutput{Name: row[0], Output: row[1]})
		}
		mail := InboxMail{
			Kind:           "routine",
			RoutineID:      id,
			RunID:          runID,
			FromID:         "user",
			FromName:       routine.Name,
			Text:           routine.Prompt,
			TimestampMs:    at,
			PreviousOutput: previousOutput,
			ContextOutputs: contextOutputs,
			Notepad:        strings.TrimSpace(notepad),
			WatchContent:   clipRunes(strings.TrimSpace(watch.Content), MaxRoutineOutput),
			SilentAllowed:  routine.SilentAllowed,
		}
		// Dedupe: earlier undelivered mail for this routine is replaced
		// (control-plane.js:547-550).
		for _, itemID := range s.itemOrder {
			item := s.items[itemID]
			if item == nil {
				continue
			}
			if item.ID == target.ID {
				next := cloneItem(item)
				kept := make([]InboxMail, 0, len(next.Inbox)+1)
				for _, entry := range next.Inbox {
					if entry.RoutineID != id {
						kept = append(kept, entry)
					}
				}
				kept = append(kept, mail)
				next.Inbox = kept
				next.WakePending = true
				tx.putItem(next)
			} else {
				kept := item.Inbox[:0]
				changed := false
				for _, entry := range item.Inbox {
					if entry.RoutineID == id {
						changed = true
						continue
					}
					kept = append(kept, entry)
				}
				if changed {
					next := cloneItem(item)
					next.Inbox = append([]InboxMail{}, kept...)
					tx.putItem(next)
				}
			}
		}
		tx.putRoutine(queued)
		tx.appendAudit(auditRow("routine.queued", "", "user", routine.BotID, routine.Name, at))
		result.Queued = true
		result.RunID = runID
		result.Routine = queued
		return nil
	})
	return result, err
}

// RoutineWakeInstruction is the exact wake text the plugin uses for routine
// runs (control-plane.js:554).
const RoutineWakeInstruction = "Execute the pending scheduled user instruction in your current dshbot inbox and report its result here. It is not an A2A task: list_tasks does not contain scheduled instructions. If the instruction was withdrawn, do nothing."

// failRoutineLocked mirrors failedRoutine (control-plane.js:154): failure
// counting with the 3-strike disable, run row update, audit.
func (s *Service) failRoutineLocked(tx *tx, routine Routine, runID, lastError string, at int64, nextRunAt int64, output string) Routine {
	failureCount := routine.FailureCount + 1
	withRun := updateRoutineRun(routine, runID, routineRunPatch{
		Status:    RunFailed,
		Error:     lastError,
		HasError:  true,
		EndedAt:   at,
		Output:    output,
		HasOutput: output != "",
	})
	withRun.PendingRunID = ""
	withRun.LastOutcome = RunFailed
	withRun.RunSessionID = ""
	withRun.RunTurn = 0
	if nextRunAt != 0 {
		withRun.NextRunAt = nextRunAt
	}
	withRun.FailureCount = failureCount
	if failureCount >= 3 {
		withRun.Enabled = false
	}
	withRun.LastError = lastError
	withRun.UpdatedAt = at
	tx.putRoutine(withRun)
	tx.appendAudit(auditRow("routine.failed", "", "user", routine.BotID, lastError, at))
	return withRun
}

// FailQueuedRunsForWake mirrors the wake-failure path (control-plane.js:563-570):
// the durable wake handoff came back unaccepted, so every still-queued run of
// the bot fails with the plugin's failure detail.
func (s *Service) FailQueuedRunsForWake(botID, detail string) error {
	return s.mutate(func(tx *tx) error {
		at := s.nowMs()
		for _, routine := range s.routineSliceLocked() {
			if routine.BotID != botID || routine.LastOutcome != RunQueued {
				continue
			}
			s.failRoutineLocked(tx, cloneRoutine(&routine), routine.PendingRunID,
				"Routine wake failed: "+detail, at, 0, "")
		}
		return nil
	})
}

// TurnEndSummary is the bridge-forwarded turn/end data settlement consumes —
// the exact fields settleRuns extracts from snapshotEvents (control-plane.js:575-631).
type TurnEndSummary struct {
	Turn          int    `json:"turn"`
	ReasonKind    string `json:"reasonKind"`
	ReasonMessage string `json:"reasonMessage,omitempty"`
	Time          int64  `json:"time"`
	Output        string `json:"output,omitempty"`
}

// SettleRuns mirrors settleRuns (control-plane.js:575-632). The bridge
// forwards the session's recent turn-end summaries at agent/status idle;
// runs whose turn never ended are interrupted (Host-restart orphan rule).
func (s *Service) SettleRuns(sessionID string, ends []TurnEndSummary) ([]string, error) {
	settled := []string{}
	err := s.mutate(func(tx *tx) error {
		at := s.nowMs()
		byTurn := map[int]TurnEndSummary{}
		for _, end := range ends {
			byTurn[end.Turn] = end
		}
		for _, routine := range s.routineSliceLocked() {
			if routine.LastOutcome != RunRunning || routine.RunSessionID != sessionID {
				continue
			}
			next := cloneRoutine(&routine)
			runID := next.PendingRunID
			end, found := byTurn[next.RunTurn]
			if !found {
				// interruptMissing (control-plane.js:582-588): the Host came
				// back idle without the run's turn ever ending.
				failureCount := next.FailureCount + 1
				interrupted := updateRoutineRun(next, runID, routineRunPatch{
					Status:   RunInterrupted,
					Error:    fmt.Sprintf("Scheduled turn interrupted by Host restart: no matching turn/end for turn %d.", next.RunTurn),
					HasError: true,
					EndedAt:  at,
				})
				interrupted.PendingRunID = ""
				interrupted.LastOutcome = RunFailed
				interrupted.RunSessionID = ""
				interrupted.RunTurn = 0
				interrupted.FailureCount = failureCount
				interrupted.Enabled = false
				interrupted.LastError = fmt.Sprintf("Scheduled turn interrupted by Host restart: no matching turn/end for turn %d.", routine.RunTurn)
				interrupted.UpdatedAt = at
				tx.putRoutine(interrupted)
				tx.appendAudit(auditRow("routine.failed", "", "user", next.BotID, interrupted.LastError, at))
				s.appendWorkNoteLocked(tx, next.BotID,
					fmt.Sprintf("[work] routine %q: interrupted %s", next.Name, clipRunes(interrupted.LastError, 200)))
				settled = append(settled, next.ID)
				continue
			}
			success := end.ReasonKind == "completed"
			failure := ""
			if !success {
				failure = strings.TrimSpace(fmt.Sprintf("Scheduled turn ended: %s. %s", end.ReasonKind, end.ReasonMessage))
			}
			output := strings.TrimSpace(end.Output)
			if len([]rune(output)) > MaxRoutineOutput {
				output = string([]rune(output)[:MaxRoutineOutput])
			}
			status := RunCompleted
			if !success {
				status = RunFailed
			}
			settledRun := updateRoutineRun(next, runID, routineRunPatch{
				Status:    status,
				SessionID: sessionID,
				Turn:      next.RunTurn,
				Error:     failure,
				HasError:  true,
				Output:    output,
				HasOutput: true,
				Silent:    IsSilentResponse(output),
				EndedAt:   end.Time,
			})
			settledRun.PendingRunID = ""
			settledRun.RunSessionID = ""
			settledRun.RunTurn = 0
			if success {
				settledRun.LastOutcome = RunCompleted
				settledRun.FailureCount = 0
			} else {
				settledRun.LastOutcome = RunFailed
				// A failed model turn may already have external side effects:
				// stop, do not auto-retry (control-plane.js:624).
				settledRun.Enabled = false
				settledRun.FailureCount = next.FailureCount + 1
			}
			if output != "" {
				settledRun.LastOutput = output
			}
			settledRun.LastError = failure
			settledRun.UpdatedAt = at
			tx.putRoutine(settledRun)
			tx.appendAudit(auditRow("routine."+status, "", "user", next.BotID, next.Name, at))
			note := fmt.Sprintf("[work] routine %q: %s", next.Name, status)
			if failure != "" {
				note += " " + clipRunes(failure, 200)
			}
			s.appendWorkNoteLocked(tx, next.BotID, note)
			settled = append(settled, next.ID)
		}
		return nil
	})
	return settled, err
}

func clipRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}

// DueRoutineIDs mirrors the tick scan (control-plane.js:804-806).
func (s *Service) DueRoutineIDs(atMs int64) []string {
	ids := []string{}
	for _, routine := range s.Routines() {
		if routine.Enabled && routine.NextRunAt <= atMs {
			ids = append(ids, routine.ID)
		}
	}
	return ids
}

// RunningSessionIDs mirrors the tick's settlement scan (control-plane.js:799-802).
func (s *Service) RunningSessionIDs() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, routine := range s.Routines() {
		if routine.LastOutcome == RunRunning && routine.RunSessionID != "" && !seen[routine.RunSessionID] {
			seen[routine.RunSessionID] = true
			out = append(out, routine.RunSessionID)
		}
	}
	return out
}

// MissedRoutineIDs mirrors the routine/missed endpoint (control-plane.js:768-772).
func (s *Service) MissedRoutineIDs(atMs int64) []string {
	ids := []string{}
	for _, routine := range s.Routines() {
		if MissedRoutine(routine, atMs) {
			ids = append(ids, routine.ID)
		}
	}
	return ids
}

// routineContextOutputsLocked assembles the contextFrom outputs
// (control-plane.js:530-540); caller must hold the service lock.
func (s *Service) routineContextOutputsLocked(routine Routine) (previousOutput string, contextOutputs [][2]string) {
	for _, entry := range routine.ContextFrom {
		if entry == "self" {
			previousOutput = clipRunes(routine.LastOutput, MaxRoutineOutput)
			continue
		}
		row, ok := s.routines[entry]
		if !ok || row.BotID != routine.BotID || strings.TrimSpace(row.LastOutput) == "" {
			continue
		}
		contextOutputs = append(contextOutputs, [2]string{row.Name, clipRunes(row.LastOutput, MaxRoutineOutput)})
		if len(contextOutputs) == 3 {
			break
		}
	}
	return previousOutput, contextOutputs
}

// appendWorkNoteLocked pushes one work note onto the bot's ring
// (control-plane.js settleRuns pushWorkNote); caller must be inside mutate.
func (s *Service) appendWorkNoteLocked(tx *tx, botID, line string) {
	item, ok := s.items[botID]
	if !ok {
		return
	}
	next := cloneItem(item)
	next.WorkNotes = pushWorkNote(next.WorkNotes, line)
	tx.putItem(next)
}

// routineSliceLocked lists routines in insertion order; caller must hold the lock.
func (s *Service) routineSliceLocked() []Routine {
	out := make([]Routine, 0, len(s.routineOrder))
	for _, id := range s.routineOrder {
		if routine, ok := s.routines[id]; ok {
			out = append(out, *routine)
		}
	}
	return out
}

// RoutineByID returns one routine by id.
func (s *Service) RoutineByID(id string) (Routine, bool) {
	routine, ok := s.routines[id]
	if !ok {
		return Routine{}, false
	}
	return cloneRoutine(routine), true
}
