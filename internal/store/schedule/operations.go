package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/state"
)

// DeliveryTarget is the bundled Host's stored destination. New targets have
// no stable owning Session until a new_once target's first delivery.
type DeliveryTarget struct {
	Kind      string `json:"kind"`
	SessionID string `json:"sessionId,omitempty"`
	Create    struct {
		CWD         string `json:"cwd,omitempty"`
		AgentPreset string `json:"agentPreset,omitempty"`
	} `json:"create"`
}

func (t DeliveryTarget) known() bool {
	switch t.Kind {
	case "session", "new_once":
		return t.SessionID != ""
	case "new":
		return t.SessionID == ""
	}
	return false
}

// ScheduleDestination is the creation/edit request, not the persisted
// destination. For new sessions the caller never chooses a reserved Session ID.
type ScheduleDestination struct {
	Kind      string              `json:"kind"`
	SessionID string              `json:"sessionId,omitempty"`
	Create    *NewSessionLocation `json:"create,omitempty"`
}

type NewSessionLocation struct {
	CWD         string `json:"cwd,omitempty"`
	AgentPreset string `json:"agentPreset,omitempty"`
}

func (t ScheduleDestination) valid() bool {
	if t.Kind == "session" {
		return strings.TrimSpace(t.SessionID) != "" && t.Create == nil
	}
	return (t.Kind == "new_once" || t.Kind == "new") && t.SessionID == "" &&
		(t.Create == nil || strings.TrimSpace(t.Create.CWD) != "" || strings.TrimSpace(t.Create.AgentPreset) != "")
}

func (t ScheduleDestination) matches(actual DeliveryTarget) bool {
	if !actual.known() || actual.Kind != t.Kind {
		return false
	}
	if t.Kind == "session" {
		return t.SessionID == actual.SessionID
	}
	if t.Create == nil {
		return actual.Create.CWD == "" && actual.Create.AgentPreset == ""
	}
	return actual.Create.CWD == t.Create.CWD && actual.Create.AgentPreset == t.Create.AgentPreset
}

type TaskOperation string

const (
	CreateTask TaskOperation = "create"
	PauseTask  TaskOperation = "pause"
	ResumeTask TaskOperation = "resume"
	RunTask    TaskOperation = "run"
)

// OperationResult is scoped to one authenticated Host and one admission.
type OperationResult struct {
	Operation TaskOperation
	Serial    uint64
	TaskID    string
	Code      string // Empty only after verification of a Host receipt.
}

type OperationInput struct {
	Title, Prompt string
	Timing        json.RawMessage
	Target        ScheduleDestination
}

// scheduleOperationSnapshot binds review to the complete current catalog;
// partially scoped legacy reads do not authorize these mutations.
func (s *Store) operationsAvailableLocked() bool {
	return s.verifiedCleanup && s.client != nil && s.connL.Valid() && !s.busy && !s.loading &&
		s.catalogReady && s.err == nil && s.catalogSettled == s.catalogRequest &&
		s.catalogSettled >= s.operationsReadAfter
}

func (row Entry) managed() bool {
	if row.ID == "" || !row.Target.known() {
		return false
	}
	if row.UpdatedAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, row.UpdatedAt); err != nil {
			return false
		}
	}
	return row.Status == "active" || row.Status == "paused" || row.Status == "inactive"
}

// OperationAllowed provides presentation semantics. StartOperation repeats all
// checks under the authenticated catalog and connection lock.
func OperationAllowed(row Entry, op TaskOperation, now time.Time) bool {
	if !row.managed() || row.ExecutionActive {
		return false
	}
	switch op {
	case PauseTask:
		return row.Status == "active"
	case ResumeTask:
		return row.Status == "paused"
	case RunTask:
		if row.DeliveryFloorEndsAt != "" {
			floor, err := time.Parse(time.RFC3339Nano, row.DeliveryFloorEndsAt)
			if err != nil || floor.After(now) {
				return false
			}
		}
		// Unlike resuming a schedule, a manual run of a paused or ended
		// task is supported and does not re-arm the timer.
		return row.Status == "active" || row.Status == "paused" || row.Status == "inactive"
	}
	return false
}

func (s *Store) catalogEntryLocked(shown Entry, exact bool) bool {
	if s.client == nil || !s.catalogReady || shown.Origin != s.client.Endpoint.Origin {
		return false
	}
	matches := 0
	for _, row := range s.rows {
		if row.ID != shown.ID {
			continue
		}
		if !row.managed() || row.SessionID != shown.SessionID || exact && !bytes.Equal(row.Raw, shown.Raw) {
			return false
		}
		matches++
	}
	return matches == 1
}

// RequestDeliveryLimit reads the actual limit only when the form is opened.
// It neither probes unverified Hosts nor starts a task. A transient failure is
// visible and the next explicit opening may retry just this read.
func (s *Store) RequestDeliveryLimit() {
	s.mu.Lock()
	if !s.operationsAvailableLocked() || s.deliveryLimitLoading || s.deliveryLimitSeconds > 0 {
		s.mu.Unlock()
		return
	}
	client, lease := s.client, s.connL
	s.deliveryLimitLoading, s.deliveryLimitFailed = true, false
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	go func() {
		var out api.DeliveryLimitsResult
		ctx, cancel := withOperationTimeout(lease)
		defer cancel()
		err := client.Call(ctx, "schedule/deliveryLimits", nil, &out)
		n := int(out.NewSessionIntervalSeconds)
		s.mu.Lock()
		if s.client != client || !lease.Valid() || !s.verifiedCleanup {
			s.mu.Unlock()
			return
		}
		s.deliveryLimitLoading = false
		s.deliveryLimitFailed = err != nil || n < 60 || n > 604800 || float64(n) != out.NewSessionIntervalSeconds
		if !s.deliveryLimitFailed {
			s.deliveryLimitSeconds = n
		}
		s.publishLocked()
		s.mu.Unlock()
		s.fire()
	}()
}

func withOperationTimeout(lease state.Lease) (context.Context, context.CancelFunc) {
	return context.WithTimeout(lease.Context(), 30*time.Second)
}

type admittedOperation struct {
	serial    uint64
	revision  uint64
	request   uint64
	client    *dsh.Client
	lease     state.Lease
	operation TaskOperation
	row       Entry
	input     OperationInput
}

// StartOperation returns a receipt serial only for an explicitly admitted,
// single-use action. Nothing is automatically retried.
func (s *Store) StartOperation(shown ViewState, op TaskOperation, row Entry, input OperationInput) uint64 {
	s.mu.Lock()
	if !shown.OperationsAvailable || shown.ConnectionEpoch != s.connL.Generation() ||
		shown.CatalogRevision != s.catalogRevision || shown.CatalogRequest != s.catalogRequest || !s.operationsAvailableLocked() {
		s.mu.Unlock()
		return 0
	}
	if op == CreateTask {
		if input.Target.Create != nil && input.Target.Create.AgentPreset != "" || input.Title == "" || input.Prompt == "" || !json.Valid(input.Timing) || !input.Target.valid() {
			s.mu.Unlock()
			return 0
		}
	} else if !OperationAllowed(row, op, time.Now()) || !s.catalogEntryLocked(row, true) {
		s.mu.Unlock()
		return 0
	}
	s.operationSequence++
	a := admittedOperation{s.operationSequence, s.catalogRevision, s.catalogRequest, s.client, s.connL, op, row, input}
	s.operationPending = a.serial
	s.operationNotice = nil
	s.operationActive = &OperationResult{Operation: op, Serial: a.serial, TaskID: row.ID}
	s.busy = true
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	go s.runOperation(a)
	return a.serial
}

func (s *Store) operationCurrentLocked(a admittedOperation) bool {
	return s.client == a.client && s.connL == a.lease && a.lease.Valid() && s.operationPending == a.serial && s.verifiedCleanup
}

func (s *Store) runOperation(a admittedOperation) {
	notice := OperationResult{Operation: a.operation, Serial: a.serial, TaskID: a.row.ID}
	s.mu.Lock()
	current := s.operationCurrentLocked(a) && s.catalogRevision == a.revision && s.catalogRequest == a.request
	s.mu.Unlock()
	if !current {
		notice.Code = "stale"
		s.finishOperation(a, notice, false)
		return
	}
	ctx, cancel := withOperationTimeout(a.lease)
	defer cancel()
	mayHaveWritten := false
	var out json.RawMessage
	var err error
	switch a.operation {
	case CreateTask:
		target, _ := json.Marshal(a.input.Target)
		request := api.ScheduleCreateRequest{Title: a.input.Title, Prompt: a.input.Prompt, Timing: a.input.Timing, Target: target}
		mayHaveWritten = true
		err = a.client.Call(ctx, "schedule/create", map[string]any{"request": request}, &out)
	case PauseTask, ResumeTask:
		request := scheduleEditRequest(a.row, "update", map[string]any{"patch": map[string]any{"active": a.operation == ResumeTask}})
		mayHaveWritten = true
		err = a.client.Call(ctx, "schedule/edit", map[string]any{"request": request}, &out)
	case RunTask:
		request := map[string]any{"request": api.ScheduleRunRequest{Id: a.row.ID}}
		// The rc.5 run endpoint accepts only a task ID, not a revision.
		// Preflight the saved rule/destination without claiming server CAS.
		var reread json.RawMessage
		err = a.client.Call(ctx, "schedule/view", request, &reread)
		fresh, verifyErr := committedEntry(reread, a.row.ID)
		if err != nil || verifyErr != nil || !sameRunBaseline(a.row, fresh) || !OperationAllowed(fresh, RunTask, time.Now()) {
			notice.Code = "stale"
			s.finishOperation(a, notice, true)
			return
		}
		s.mu.Lock()
		current = s.operationCurrentLocked(a) && s.catalogRevision == a.revision && s.catalogRequest == a.request
		s.mu.Unlock()
		if !current {
			notice.Code = "stale"
			s.finishOperation(a, notice, false)
			return
		}
		mayHaveWritten = true
		err = a.client.Call(ctx, "schedule/run", request, &out)
	}
	var fresh Entry
	if err == nil {
		fresh, err = committedEntry(out, a.row.ID)
	}
	if err != nil {
		notice.Code = "unverified"
		var fault *ResultError
		if errors.As(err, &fault) {
			switch fault.Code {
			case "schedule_conflict", "schedule_not_found":
				notice.Code = "stale"
			case "schedule_execution_pending":
				notice.Code = "pending"
			}
		}
	} else if !fresh.managed() {
		notice.Code = "unverified"
	} else {
		switch a.operation {
		case CreateTask:
			rrule := expectedRRule(a.input.Timing)
			if !a.input.Target.matches(fresh.Target) || fresh.Status != "active" || strings.TrimSpace(fresh.Title) != a.input.Title ||
				strings.TrimSpace(fresh.Prompt) != a.input.Prompt || rrule != "" && expectedRRule(fresh.Raw) != rrule {
				notice.Code = "unverified"
			} else {
				notice.TaskID = fresh.ID
			}
		case PauseTask, ResumeTask:
			if a.operation == PauseTask && fresh.Status != "paused" ||
				a.operation == ResumeTask && fresh.Status != "active" {
				notice.Code = "unverified"
			}
		case RunTask:
			_, scheduledErr := time.Parse(time.RFC3339Nano, fresh.LatestScheduledAt)
			_, deliveredErr := time.Parse(time.RFC3339Nano, fresh.LatestDeliveredAt)
			if fresh.LatestMessageID == "" || fresh.LatestMessageID == a.row.LatestMessageID || fresh.LatestSessionID == "" ||
				scheduledErr != nil || deliveredErr != nil || a.row.SessionID != "" && fresh.LatestSessionID != a.row.SessionID {
				notice.Code = "unverified"
			}
		}
	}
	s.finishOperation(a, notice, mayHaveWritten)
}

func (s *Store) finishOperation(a admittedOperation, notice OperationResult, readAfter bool) {
	s.mu.Lock()
	if !s.operationCurrentLocked(a) {
		s.mu.Unlock()
		return
	}
	s.busy = false
	s.operationPending = 0
	s.operationActive = nil
	s.operationNotice = &notice
	if readAfter {
		s.operationsReadAfter = s.catalogRequest + 1
	}
	sid := s.sessionID
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	if readAfter {
		s.Refresh(a.lease.Context(), sid)
	}
}

// The view and catalog contain transient metadata (for example execution
// state); compare the exact saved rule and destination alongside its revision.
func sameRunBaseline(a, b Entry) bool {
	if !b.managed() || a.UpdatedAt != b.UpdatedAt || a.Target != b.Target || a.Status != b.Status ||
		a.LatestMessageID != b.LatestMessageID {
		return false
	}
	before, beforeErr := RuleSnapshot(a.Raw)
	after, afterErr := RuleSnapshot(b.Raw)
	return beforeErr == nil && afterErr == nil && bytes.Equal(before, after)
}

// RRULE content lines are normalized by rc.5 only for whitespace at line
// boundaries. An acknowledgement must carry the same authored rule, not a
// replacement schedule with the same title.
func expectedRRule(raw json.RawMessage) string {
	var out struct{ Kind, RRule string }
	if json.Unmarshal(raw, &out) != nil || out.Kind != "rrule" {
		return ""
	}
	return strings.TrimSpace(out.RRule)
}

// committedEntry reads the shipped flat result, retaining the old wrapper for
// previously supported fixtures/runtimes. A success for a different ID is not
// an acknowledgement of this task.
func committedEntry(raw json.RawMessage, id string) (Entry, error) {
	if err := resultError(raw); err != nil {
		return Entry{}, err
	}
	var wrapper struct {
		Record json.RawMessage `json:"record"`
	}
	_ = json.Unmarshal(raw, &wrapper)
	if len(bytes.TrimSpace(wrapper.Record)) != 0 {
		raw = wrapper.Record
	}
	row := parseScheduleList([]json.RawMessage{raw})[0]
	if row.ID == "" || id != "" && row.ID != id {
		return Entry{}, fmt.Errorf("schedule returned no matching committed record")
	}
	return row, nil
}

func (s *Store) resetOperationsLocked() {
	s.operationPending, s.operationsReadAfter, s.operationNotice, s.operationActive = 0, 0, nil, nil
	s.deliveryLimitSeconds, s.deliveryLimitLoading, s.deliveryLimitFailed = 0, false, false
}
