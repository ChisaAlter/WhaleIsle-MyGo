// plan.go is the native owner of room execution plans (Captain Phase 5 —
// the groups plan gate ported onto native rooms). The behavioral spec is the
// portable core of Wisle's vendor/dsh-whale/lib/bots/groups-plan-gate.js and
// groups-plan-runner.js: step validation (member set, unique ids, dependsOn
// DAG, chain depth), deterministic operation ids, attempt-epoch monotonicity,
// single attempt per step (no auto-retry), failure cascading to the remaining
// steps, and journaled restart continuation.
//
// Wiring decisions (lead handoff): plan steps are Captain work items owned by
// the member bot, but execution uses the room's member-turn machinery — the
// room stays the coordination context. The approval item is owner-assigned;
// step items are bot-assigned with prerequisites mapped from dependsOn.
package bots

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf16"
)

// Plan states: pending → approved|rejected → running → completed|failed|stopped.
const (
	PlanPending   = "pending"
	PlanApproved  = "approved"
	PlanRejected  = "rejected"
	PlanRunning   = "running"
	PlanCompleted = "completed"
	PlanFailed    = "failed"
	PlanStopped   = "stopped"
)

// Step states.
const (
	PlanStepPending  = "pending"
	PlanStepRunning  = "running"
	PlanStepDone     = "done"
	PlanStepFailed   = "failed"
	PlanStepCanceled = "canceled"
)

// Plan caps, ported from groups-plan-gate.js: the dependency-chain depth cap
// (MAX_PLAN_DEPTH 6) and the size cap tied to the group member-turn limit so a
// plan can never exceed what one room round budget could even speak.
const (
	PlanMaxDepth        = 6
	PlanMaxSteps        = GroupMaxMemberTurns
	PlanMaxStepID       = 80
	PlanMaxTitle        = 200
	PlanMaxDoneMeans    = 2000
	PlanMaxNote         = 8000
	PlanMaxStepTitle    = 200
	PlanMaxPlansPerRoom = 40
)

// PlanStep is one unit of approved work assigned to a room member bot.
type PlanStep struct {
	ID          string   `json:"id"`
	MemberBotID string   `json:"memberBotId"`
	Title       string   `json:"title"`
	DoneMeans   string   `json:"doneMeans,omitempty"`
	DependsOn   []string `json:"dependsOn,omitempty"`
	Depth       int      `json:"depth"`
	Status      string   `json:"status"`
	// ItemUID is the Captain work item created on approval.
	ItemUID string `json:"itemUid,omitempty"`
	// OperationID is deterministic per revision (groups-plan-gate.js
	// buildPlanStepOperationId): gop-plan-step:<plan>:r<rev>:<step>.
	OperationID string `json:"operationId,omitempty"`
	// AttemptEpoch is monotone per step (groups-plan-runner.js): settles from
	// stale attempts never overwrite newer state.
	AttemptEpoch int    `json:"attemptEpoch,omitempty"`
	Error        string `json:"error,omitempty"`
	StartedAt    int64  `json:"startedAt,omitempty"`
	FinishedAt   int64  `json:"finishedAt,omitempty"`
}

// RoomPlan is the journaled plan aggregate.
type RoomPlan struct {
	ID       string     `json:"id"`
	RoomID   string     `json:"roomId"`
	Revision int        `json:"revision"`
	Title    string     `json:"title"`
	Note     string     `json:"note,omitempty"`
	Status   string     `json:"status"`
	Steps    []PlanStep `json:"steps"`
	// ApprovalItemUID is the owner-facing Captain item created on submit.
	ApprovalItemUID string `json:"approvalItemUid,omitempty"`
	RejectReason    string `json:"rejectReason,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
	DecidedAt       int64  `json:"decidedAt,omitempty"`
	FinishedAt      int64  `json:"finishedAt,omitempty"`
}

// PlanSubmission is the bridge tool payload.
type PlanSubmission struct {
	PlanID string               `json:"planId,omitempty"` // set when revising a rejected plan
	Title  string               `json:"title"`
	Note   string               `json:"note,omitempty"`
	Steps  []PlanStepSubmission `json:"steps"`
}

// PlanStepSubmission is one step of the bridge tool payload.
type PlanStepSubmission struct {
	ID          string   `json:"id,omitempty"`
	MemberBotID string   `json:"memberBotId"`
	Title       string   `json:"title"`
	DoneMeans   string   `json:"doneMeans,omitempty"`
	DependsOn   []string `json:"dependsOn,omitempty"`
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

func limitUTF16(value, field string, max int) error {
	if utf16Len(value) > max {
		return fmt.Errorf("bots: plan %s exceeds %d utf-16 code units", field, max)
	}
	return nil
}

// validatePlanSteps ports validatePlanSteps + assertNoPlanCycles from
// groups-plan-gate.js: non-empty, size cap, member-set enforcement, unique
// ids with step-N fallback, dependsOn dedupe/self-loop/unknown-ref rejection,
// dependency-DAG cycle detection, and the effective chain-depth cap. The
// Wisle bot-delegation cycle check does not map (there is no coordinator
// delegation chain in rooms) and neither do paused/stopped target checks —
// room membership is the whole gate here, matching the handoff's portable
// core.
func validatePlanSteps(sub PlanSubmission, memberIDs []string) ([]PlanStep, error) {
	if len(sub.Steps) == 0 {
		return nil, fmt.Errorf("bots: plan must include at least one step")
	}
	if len(sub.Steps) > PlanMaxSteps {
		return nil, fmt.Errorf("bots: plan has %d steps, exceeding the %d-step cap", len(sub.Steps), PlanMaxSteps)
	}
	members := map[string]bool{}
	for _, id := range memberIDs {
		members[id] = true
	}
	byID := map[string]bool{}
	out := make([]PlanStep, 0, len(sub.Steps))
	for i, raw := range sub.Steps {
		id := strings.TrimSpace(raw.ID)
		if id == "" {
			id = fmt.Sprintf("step-%d", i+1)
		}
		if len(id) > PlanMaxStepID {
			return nil, fmt.Errorf("bots: plan step id %q exceeds %d characters", id, PlanMaxStepID)
		}
		if byID[id] {
			return nil, fmt.Errorf("bots: duplicate plan step id %q", id)
		}
		byID[id] = true
		botID := strings.TrimSpace(raw.MemberBotID)
		if !members[botID] {
			return nil, fmt.Errorf("bots: plan step %s targets non-member bot %q", id, botID)
		}
		title := strings.TrimSpace(raw.Title)
		if title == "" {
			return nil, fmt.Errorf("bots: plan step %s is missing a title", id)
		}
		if err := limitUTF16(title, "step title", PlanMaxStepTitle); err != nil {
			return nil, err
		}
		if err := limitUTF16(raw.DoneMeans, "step doneMeans", PlanMaxDoneMeans); err != nil {
			return nil, err
		}
		deps := []string{}
		seen := map[string]bool{}
		for _, dep := range raw.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" || seen[dep] {
				continue
			}
			seen[dep] = true
			deps = append(deps, dep)
		}
		out = append(out, PlanStep{
			ID: id, MemberBotID: botID, Title: title,
			DoneMeans: strings.TrimSpace(raw.DoneMeans),
			DependsOn: deps, Status: PlanStepPending, Depth: 1,
		})
	}
	// Reference integrity.
	index := map[string]*PlanStep{}
	for i := range out {
		index[out[i].ID] = &out[i]
	}
	for _, step := range out {
		for _, dep := range step.DependsOn {
			if dep == step.ID {
				return nil, fmt.Errorf("bots: plan step %s depends on itself", dep)
			}
			if !byID[dep] {
				return nil, fmt.Errorf("bots: plan step %s depends on unknown step %q", step.ID, dep)
			}
		}
	}
	// DAG cycle detection (hasGraphCycle three-color dfs).
	color := map[string]int{}
	var visit func(id string) bool
	visit = func(id string) bool {
		color[id] = 1
		step := index[id]
		if step != nil {
			for _, next := range step.DependsOn {
				state := color[next]
				if state == 1 || (state == 0 && visit(next)) {
					return true
				}
			}
		}
		color[id] = 2
		return false
	}
	for _, step := range out {
		if color[step.ID] == 0 && visit(step.ID) {
			return nil, fmt.Errorf("bots: step dependency cycle detected in plan")
		}
	}
	// Effective chain depth (chainDepth memoized in the spec): the longest
	// dependency chain plus one, capped at PlanMaxDepth.
	memo := map[string]int{}
	var chain func(id string) int
	chain = func(id string) int {
		if d, ok := memo[id]; ok {
			return d
		}
		step := index[id]
		eff := 1
		for _, dep := range step.DependsOn {
			if byID[dep] && chain(dep)+1 > eff {
				eff = chain(dep) + 1
			}
		}
		memo[id] = eff
		return eff
	}
	for i := range out {
		eff := chain(out[i].ID)
		if eff > PlanMaxDepth {
			return nil, fmt.Errorf("bots: plan dependency chain depth %d exceeds max depth %d", eff, PlanMaxDepth)
		}
		out[i].Depth = eff
	}
	return out, nil
}

// planOperationID is buildPlanStepOperationId's room-scoped analog.
func planOperationID(planID string, revision int, stepID string) string {
	return fmt.Sprintf("gop-plan-step:%s:r%d:%s", planID, revision, stepID)
}

func newPlanID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return "rp-" + hex.EncodeToString(buf)
}

// --- service queries ---------------------------------------------------------

// RoomPlans returns the plans of one room, oldest first.
func (s *Service) RoomPlans(roomID string) []RoomPlan {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []RoomPlan{}
	for _, id := range s.roomPlanOrder {
		p := s.roomPlans[id]
		if p == nil || p.RoomID != roomID {
			continue
		}
		out = append(out, *p)
	}
	return out
}

// RoomPlan returns one plan by id.
func (s *Service) RoomPlanByID(planID string) (RoomPlan, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.roomPlans[planID]
	if !ok {
		return RoomPlan{}, false
	}
	return *p, true
}

// RoomPlanByApprovalItem finds the plan behind one approval item uid.
func (s *Service) RoomPlanByApprovalItem(itemUID string) (RoomPlan, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.roomPlanOrder {
		p := s.roomPlans[id]
		if p != nil && p.ApprovalItemUID == itemUID {
			return *p, true
		}
	}
	return RoomPlan{}, false
}

// SubmitRoomPlan validates and journals a new plan (or a new revision of a
// rejected one). The approval item uid is attached later by the backend —
// captain writes cannot happen inside this journal transaction.
func (s *Service) SubmitRoomPlan(roomID string, sub PlanSubmission) (RoomPlan, error) {
	s.mu.Lock()
	room, ok := s.items[roomID]
	if !ok || room.Kind != "room" {
		s.mu.Unlock()
		return RoomPlan{}, fmt.Errorf("bots: room %q not found", roomID)
	}
	members := append([]string(nil), room.MemberBotIDs...)
	s.mu.Unlock()

	steps, err := validatePlanSteps(sub, members)
	if err != nil {
		return RoomPlan{}, err
	}
	title := strings.TrimSpace(sub.Title)
	if title == "" {
		return RoomPlan{}, fmt.Errorf("bots: plan title is required")
	}
	if err := limitUTF16(title, "title", PlanMaxTitle); err != nil {
		return RoomPlan{}, err
	}
	if err := limitUTF16(sub.Note, "note", PlanMaxNote); err != nil {
		return RoomPlan{}, err
	}

	var plan RoomPlan
	err = s.mutate(func(t *tx) error {
		revision := 1
		planID := newPlanID()
		if strings.TrimSpace(sub.PlanID) != "" {
			prior, ok := s.roomPlans[strings.TrimSpace(sub.PlanID)]
			if !ok || prior.RoomID != roomID {
				return fmt.Errorf("bots: plan %q not found for revision", sub.PlanID)
			}
			if prior.Status != PlanRejected {
				return fmt.Errorf("bots: only a rejected plan can be revised (status %s)", prior.Status)
			}
			planID = prior.ID
			revision = prior.Revision + 1
		} else {
			count := 0
			for _, id := range s.roomPlanOrder {
				if p := s.roomPlans[id]; p != nil && p.RoomID == roomID {
					count++
				}
			}
			if count >= PlanMaxPlansPerRoom {
				return fmt.Errorf("bots: room already has %d plans", PlanMaxPlansPerRoom)
			}
		}
		for i := range steps {
			steps[i].OperationID = planOperationID(planID, revision, steps[i].ID)
			steps[i].AttemptEpoch = 1
		}
		now := s.nowMs()
		plan = RoomPlan{
			ID: planID, RoomID: roomID, Revision: revision,
			Title: title, Note: strings.TrimSpace(sub.Note),
			Status: PlanPending, Steps: steps,
			CreatedAt: now, UpdatedAt: now,
		}
		t.putRoomPlan(plan)
		return nil
	})
	if err != nil {
		return RoomPlan{}, err
	}
	return plan, nil
}

// AttachPlanApprovalItem records the approval item uid once the backend has
// created it in the captain journal.
func (s *Service) AttachPlanApprovalItem(planID, itemUID string) error {
	return s.mutate(func(t *tx) error {
		p, ok := s.roomPlans[planID]
		if !ok {
			return fmt.Errorf("bots: plan %q not found", planID)
		}
		cp := *p
		cp.ApprovalItemUID = itemUID
		cp.UpdatedAt = s.nowMs()
		t.putRoomPlan(cp)
		return nil
	})
}

// CompletePlanDecision applies the owner decision atomically with the step
// item uids the backend prepared. approve=false records the reason.
func (s *Service) CompletePlanDecision(planID string, approve bool, reason string, stepItemUIDs map[string]string) (RoomPlan, error) {
	var out RoomPlan
	err := s.mutate(func(t *tx) error {
		p, ok := s.roomPlans[planID]
		if !ok {
			return fmt.Errorf("bots: plan %q not found", planID)
		}
		if p.Status != PlanPending {
			return fmt.Errorf("bots: plan %q is %s, not pending", planID, p.Status)
		}
		cp := *p
		cp.Steps = append([]PlanStep(nil), p.Steps...)
		now := s.nowMs()
		cp.UpdatedAt = now
		cp.DecidedAt = now
		if approve {
			cp.Status = PlanRunning
			for i := range cp.Steps {
				if uid, ok := stepItemUIDs[cp.Steps[i].ID]; ok {
					cp.Steps[i].ItemUID = uid
				}
			}
		} else {
			cp.Status = PlanRejected
			cp.RejectReason = strings.TrimSpace(reason)
		}
		t.putRoomPlan(cp)
		out = cp
		return nil
	})
	return out, err
}

// PlanExecutable is one step the bridge should run as a member turn.
type PlanExecutable struct {
	PlanID        string `json:"planId"`
	Revision      int    `json:"revision"`
	StepID        string `json:"stepId"`
	RoomID        string `json:"roomId"`
	RoomSessionID string `json:"roomSessionId"`
	MemberBotID   string `json:"memberBotId"`
	Title         string `json:"title"`
	DoneMeans     string `json:"doneMeans,omitempty"`
	PlanTitle     string `json:"planTitle"`
	ItemUID       string `json:"itemUid,omitempty"`
	OperationID   string `json:"operationId"`
	AttemptEpoch  int    `json:"attemptEpoch"`
	// Resume marks a restart continuation: the bridge must check the member
	// session for an existing turn of this operation id before resending.
	Resume bool `json:"resume,omitempty"`
}

// PlanNext is the sessionless execution scan the bridge polls. For every room
// with a running plan it applies the single in-flight rule: a running step
// with a live in-flight member turn waits; a running step without one is
// re-issued with Resume (restart continuation — groups-plan-runner.js
// resumeExecutingPlan); otherwise the next dependency-ready pending step
// starts. Completion is journaled when no steps remain open.
func (s *Service) PlanNext() ([]PlanExecutable, error) {
	out := []PlanExecutable{}
	err := s.mutate(func(t *tx) error {
		for _, planID := range s.roomPlanOrder {
			p := s.roomPlans[planID]
			if p == nil || p.Status != PlanRunning {
				continue
			}
			room, ok := s.items[p.RoomID]
			if !ok || room.Kind != "room" {
				continue
			}
			rt := s.roomRuntimeLocked(p.RoomID)
			cp := *p
			cp.Steps = append([]PlanStep(nil), p.Steps...)
			dirty := false

			runningIdx := -1
			for i := range cp.Steps {
				if cp.Steps[i].Status == PlanStepRunning {
					runningIdx = i
					break
				}
			}
			if runningIdx >= 0 {
				step := &cp.Steps[runningIdx]
				if rt.InFlight == nil {
					// No live in-flight: the member turn either never started,
					// crashed mid-flight, or settled without reporting. The
					// runner's continuation rule applies: re-issue with Resume
					// and a bumped attempt epoch so stale settles can't land.
					step.AttemptEpoch++
					step.StartedAt = s.nowMs()
					rt.InFlight = &RoomInFlight{BotID: step.MemberBotID, ThreadID: step.OperationID, Epoch: rt.Epoch, StartedAt: s.nowMs()}
					rt.UpdatedAt = s.nowMs()
					t.putRoomRuntime(*rt)
					dirty = true
					out = append(out, executable(cp, room.SessionID, *step, true))
				}
				// in-flight live → wait, nothing to emit.
			} else {
				next := nextExecutableStep(cp)
				if next >= 0 {
					step := &cp.Steps[next]
					step.Status = PlanStepRunning
					step.StartedAt = s.nowMs()
					rt.InFlight = &RoomInFlight{BotID: step.MemberBotID, ThreadID: step.OperationID, Epoch: rt.Epoch, StartedAt: s.nowMs()}
					rt.UpdatedAt = s.nowMs()
					t.putRoomRuntime(*rt)
					dirty = true
					out = append(out, executable(cp, room.SessionID, *step, false))
				} else {
					terminal := true
					allDone := true
					for i := range cp.Steps {
						switch cp.Steps[i].Status {
						case PlanStepDone:
						case PlanStepFailed, PlanStepCanceled:
							allDone = false
						default:
							terminal = false
						}
					}
					if terminal {
						if allDone {
							cp.Status = PlanCompleted
						} else {
							cp.Status = PlanFailed
						}
						cp.FinishedAt = s.nowMs()
						dirty = true
					}
				}
			}
			if dirty {
				cp.UpdatedAt = s.nowMs()
				t.putRoomPlan(cp)
			}
		}
		return nil
	})
	return out, err
}

func executable(p RoomPlan, roomSessionID string, step PlanStep, resume bool) PlanExecutable {
	return PlanExecutable{
		PlanID: p.ID, Revision: p.Revision, StepID: step.ID,
		RoomID: p.RoomID, RoomSessionID: roomSessionID,
		MemberBotID: step.MemberBotID, Title: step.Title,
		DoneMeans: step.DoneMeans, PlanTitle: p.Title,
		ItemUID: step.ItemUID, OperationID: step.OperationID,
		AttemptEpoch: step.AttemptEpoch, Resume: resume,
	}
}

// nextExecutableStep returns the first pending step whose dependencies are
// all done, or -1. Submission order is the tiebreak (groups-plan-runner.js
// executes in array order within each dependency wave).
func nextExecutableStep(p RoomPlan) int {
	status := map[string]string{}
	for _, step := range p.Steps {
		status[step.ID] = step.Status
	}
	for i, step := range p.Steps {
		if step.Status != PlanStepPending {
			continue
		}
		ready := true
		for _, dep := range step.DependsOn {
			if status[dep] != PlanStepDone {
				ready = false
				break
			}
		}
		if ready {
			return i
		}
	}
	return -1
}

// SettlePlanStepOutcome records a member-turn outcome for one step. The
// attempt-epoch guard (groups-plan-runner.js recordPlanStepResult) rejects
// stale settles. A failed step fails the plan and cancels the remaining
// pending steps with the cascade reason; a done step unblocks its dependents
// on the next PlanNext scan.
func (s *Service) SettlePlanStepOutcome(planID, stepID string, epoch int, success bool, errorText string) (RoomPlan, error) {
	var out RoomPlan
	err := s.mutate(func(t *tx) error {
		p, ok := s.roomPlans[planID]
		if !ok {
			return fmt.Errorf("bots: plan %q not found", planID)
		}
		cp := *p
		cp.Steps = append([]PlanStep(nil), p.Steps...)
		idx := -1
		for i := range cp.Steps {
			if cp.Steps[i].ID == stepID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("bots: plan %q has no step %q", planID, stepID)
		}
		step := &cp.Steps[idx]
		if step.Status != PlanStepRunning {
			// Already terminal — a stale duplicate settle is a no-op.
			out = cp
			return nil
		}
		if epoch < step.AttemptEpoch {
			// stale_attempt_epoch: an older continuation lost the race.
			out = cp
			return nil
		}
		now := s.nowMs()
		step.FinishedAt = now
		if success {
			step.Status = PlanStepDone
			step.Error = ""
		} else {
			step.Status = PlanStepFailed
			step.Error = strings.TrimSpace(errorText)
			cp.Status = PlanFailed
			cp.FinishedAt = now
			reason := fmt.Sprintf("plan failed at step %s", step.ID)
			for i := range cp.Steps {
				if cp.Steps[i].Status == PlanStepPending {
					cp.Steps[i].Status = PlanStepCanceled
					cp.Steps[i].Error = reason
					cp.Steps[i].FinishedAt = now
				}
			}
		}
		// The in-flight is settled; clear it when it points at this step's
		// operation so the next scan can start the dependent wave.
		rt := s.roomRuntimeLocked(cp.RoomID)
		if rt.InFlight != nil && rt.InFlight.ThreadID == step.OperationID {
			cleared := *rt
			cleared.InFlight = nil
			t.putRoomRuntime(cleared)
		}
		cp.UpdatedAt = now
		t.putRoomPlan(cp)
		out = cp
		return nil
	})
	return out, err
}

// ReconcilePlans counts plans still in motion at startup. Running steps whose
// in-flight record is absent are picked up by the next PlanNext scan
// automatically, so no mutation is needed here — the scan itself is the
// continuation (groups-plan-runner.js resumeExecutingPlan).
func (s *Service) ReconcilePlans() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, id := range s.roomPlanOrder {
		p := s.roomPlans[id]
		if p != nil && p.Status == PlanRunning {
			count++
		}
	}
	return count
}
