package bots

import (
	"strings"
	"testing"
)

// plan_test.go covers the room plan gate: validation (members, caps, depth,
// cycles, ids), journaled state transitions and revisions, dependency-ordered
// single-flight execution, failure cascade, stale-epoch settle rejection and
// restart continuation, plus the recovery-tail classification.

func planTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	svc, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return svc
}

func addPlanBot(t *testing.T, svc *Service, id, name string) {
	t.Helper()
	_, err := svc.SaveProfile(ProfileInput{
		ID: id, Name: name, SessionID: "session-" + id,
	}, 0)
	if err != nil {
		t.Fatalf("save bot %s: %v", id, err)
	}
}

func addPlanRoom(t *testing.T, svc *Service, roomID string, members []string) {
	t.Helper()
	err := svc.mutate(func(tx *tx) error {
		tx.putItem(Item{
			ID: roomID, Kind: "room", SessionID: "room-session-" + roomID,
			Name: "crew", MemberBotIDs: members,
		})
		return nil
	})
	if err != nil {
		t.Fatalf("add room: %v", err)
	}
}

func planSubmission(steps ...PlanStepSubmission) PlanSubmission {
	return PlanSubmission{Title: "build the thing", Steps: steps}
}

func TestPlanValidationHappyPath(t *testing.T) {
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanBot(t, svc, "bot-b", "beta")
	addPlanRoom(t, svc, "room-1", []string{"bot-a", "bot-b"})

	plan, err := svc.SubmitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{MemberBotID: "bot-a", Title: "first"},
		PlanStepSubmission{MemberBotID: "bot-b", Title: "second", DependsOn: []string{"step-1"}, DoneMeans: "tests pass"},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if plan.Status != PlanPending {
		t.Fatalf("status = %s", plan.Status)
	}
	if len(plan.Steps) != 2 {
		t.Fatalf("steps = %d", len(plan.Steps))
	}
	// Fallback ids and deterministic operation ids.
	if plan.Steps[0].ID != "step-1" || plan.Steps[1].ID != "step-2" {
		t.Fatalf("ids = %q %q", plan.Steps[0].ID, plan.Steps[1].ID)
	}
	want := "gop-plan-step:" + plan.ID + ":r1:step-1"
	if plan.Steps[0].OperationID != want {
		t.Fatalf("operation id = %q want %q", plan.Steps[0].OperationID, want)
	}
	if plan.Steps[1].Depth != 2 {
		t.Fatalf("chain depth = %d want 2", plan.Steps[1].Depth)
	}
}

func TestPlanValidationRejections(t *testing.T) {
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanBot(t, svc, "bot-b", "beta")
	addPlanRoom(t, svc, "room-1", []string{"bot-a", "bot-b"})

	cases := []struct {
		name string
		sub  PlanSubmission
		want string
	}{
		{"no steps", PlanSubmission{Title: "x"}, "at least one step"},
		{"non member", planSubmission(PlanStepSubmission{MemberBotID: "bot-z", Title: "x"}), "non-member bot"},
		{"missing title", planSubmission(PlanStepSubmission{MemberBotID: "bot-a"}), "missing a title"},
		{"duplicate ids", planSubmission(
			PlanStepSubmission{ID: "same", MemberBotID: "bot-a", Title: "x"},
			PlanStepSubmission{ID: "same", MemberBotID: "bot-b", Title: "y"},
		), "duplicate plan step id"},
		{"self dependency", planSubmission(
			PlanStepSubmission{ID: "s1", MemberBotID: "bot-a", Title: "x", DependsOn: []string{"s1"}},
		), "depends on itself"},
		{"unknown dependency", planSubmission(
			PlanStepSubmission{ID: "s1", MemberBotID: "bot-a", Title: "x", DependsOn: []string{"ghost"}},
		), "unknown step"},
		{"dependency cycle", planSubmission(
			PlanStepSubmission{ID: "s1", MemberBotID: "bot-a", Title: "x", DependsOn: []string{"s2"}},
			PlanStepSubmission{ID: "s2", MemberBotID: "bot-b", Title: "y", DependsOn: []string{"s1"}},
		), "cycle"},
		{"too many steps", func() PlanSubmission {
			sub := PlanSubmission{Title: "x"}
			for i := 0; i < PlanMaxSteps+1; i++ {
				sub.Steps = append(sub.Steps, PlanStepSubmission{MemberBotID: "bot-a", Title: "x"})
			}
			return sub
		}(), "exceeding the"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.SubmitRoomPlan("room-1", tc.sub)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v want substring %q", err, tc.want)
			}
		})
	}
	// Depth cap: chain of 7 exceeds 6.
	deep := PlanSubmission{Title: "deep"}
	for i := 1; i <= 7; i++ {
		step := PlanStepSubmission{
			ID:          strings.ReplaceAll("s-N", "N", strings.TrimSpace(strings.Repeat("", 0))+string(rune('0'+i))),
			MemberBotID: "bot-a", Title: "x",
		}
		if i > 1 {
			step.DependsOn = []string{"s-" + string(rune('0'+i-1))}
		}
		deep.Steps = append(deep.Steps, step)
	}
	_, err := svc.SubmitRoomPlan("room-1", deep)
	if err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("depth err = %v", err)
	}
}

func TestPlanDecisionTransitionsAndRevisions(t *testing.T) {
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanRoom(t, svc, "room-1", []string{"bot-a"})

	plan, err := svc.SubmitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{MemberBotID: "bot-a", Title: "only step"},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	// Rejection requires pending state.
	decided, err := svc.CompletePlanDecision(plan.ID, false, "not what I want", nil)
	if err != nil {
		t.Fatalf("reject: %v", err)
	}
	if decided.Status != PlanRejected || decided.RejectReason != "not what I want" {
		t.Fatalf("decided = %+v", decided)
	}
	// A second decision is rejected — the state machine is one-shot.
	if _, err := svc.CompletePlanDecision(plan.ID, true, "", nil); err == nil {
		t.Fatal("second decision accepted")
	}
	// Revision: resubmit the same plan id — revision increments, operation ids rekey.
	revised, err := svc.SubmitRoomPlan("room-1", PlanSubmission{
		PlanID: plan.ID, Title: "build the thing v2",
		Steps: []PlanStepSubmission{{MemberBotID: "bot-a", Title: "only step"}},
	})
	if err != nil {
		t.Fatalf("revise: %v", err)
	}
	if revised.Revision != 2 {
		t.Fatalf("revision = %d", revised.Revision)
	}
	if !strings.Contains(revised.Steps[0].OperationID, ":r2:") {
		t.Fatalf("operation id not rekeyed: %s", revised.Steps[0].OperationID)
	}
	// A non-rejected plan cannot be revised.
	if _, err := svc.SubmitRoomPlan("room-1", PlanSubmission{
		PlanID: plan.ID, Title: "x",
		Steps: []PlanStepSubmission{{MemberBotID: "bot-a", Title: "x"}},
	}); err == nil {
		t.Fatal("revision of a pending plan accepted")
	}
}

func approvePlan(t *testing.T, svc *Service, planID string) RoomPlan {
	t.Helper()
	decided, err := svc.CompletePlanDecision(planID, true, "", nil)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	return decided
}

func TestPlanExecutionDependencyOrderAndCompletion(t *testing.T) {
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanBot(t, svc, "bot-b", "beta")
	addPlanRoom(t, svc, "room-1", []string{"bot-a", "bot-b"})

	plan, err := svc.SubmitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{ID: "first", MemberBotID: "bot-a", Title: "one"},
		PlanStepSubmission{ID: "second", MemberBotID: "bot-b", Title: "two", DependsOn: []string{"first"}},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	approvePlan(t, svc, plan.ID)

	// Scan 1: the dependency-free first step starts; the dependent waits.
	steps, err := svc.PlanNext()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(steps) != 1 || steps[0].StepID != "first" {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[0].Resume {
		t.Fatal("first dispatch must not be a resume")
	}
	// Scan 2: in-flight live → nothing new.
	steps, err = svc.PlanNext()
	if err != nil {
		t.Fatalf("scan2: %v", err)
	}
	if len(steps) != 0 {
		t.Fatalf("in-flight overwritten: %+v", steps)
	}
	// Settle first done → scan starts second.
	if _, err := svc.SettlePlanStepOutcome(plan.ID, "first", 1, true, ""); err != nil {
		t.Fatalf("settle first: %v", err)
	}
	steps, err = svc.PlanNext()
	if err != nil {
		t.Fatalf("scan3: %v", err)
	}
	if len(steps) != 1 || steps[0].StepID != "second" {
		t.Fatalf("dependent not started: %+v", steps)
	}
	if _, err := svc.SettlePlanStepOutcome(plan.ID, "second", 1, true, ""); err != nil {
		t.Fatalf("settle second: %v", err)
	}
	// Terminal sweep: all done → plan completes on the next scan.
	if _, err := svc.PlanNext(); err != nil {
		t.Fatalf("scan4: %v", err)
	}
	final, _ := svc.RoomPlanByID(plan.ID)
	if final.Status != PlanCompleted {
		t.Fatalf("final status = %s", final.Status)
	}
}

func TestPlanFailureCascade(t *testing.T) {
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanBot(t, svc, "bot-b", "beta")
	addPlanRoom(t, svc, "room-1", []string{"bot-a", "bot-b"})

	plan, err := svc.SubmitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{ID: "first", MemberBotID: "bot-a", Title: "one"},
		PlanStepSubmission{ID: "second", MemberBotID: "bot-b", Title: "two", DependsOn: []string{"first"}},
		PlanStepSubmission{ID: "third", MemberBotID: "bot-b", Title: "three"},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	approvePlan(t, svc, plan.ID)
	steps, _ := svc.PlanNext()
	// first and third are both dependency-free but single-flight per room:
	// exactly one starts per scan.
	if len(steps) != 1 {
		t.Fatalf("single flight violated: %+v", steps)
	}
	started := steps[0].StepID
	if _, err := svc.SettlePlanStepOutcome(plan.ID, started, 1, false, "member exploded"); err != nil {
		t.Fatalf("settle: %v", err)
	}
	final, _ := svc.RoomPlanByID(plan.ID)
	if final.Status != PlanFailed {
		t.Fatalf("status = %s", final.Status)
	}
	for _, step := range final.Steps {
		switch step.ID {
		case started:
			if step.Status != PlanStepFailed || step.Error != "member exploded" {
				t.Fatalf("failed step = %+v", step)
			}
		default:
			if step.Status != PlanStepCanceled {
				t.Fatalf("step %s = %s, want canceled", step.ID, step.Status)
			}
			if !strings.Contains(step.Error, "plan failed at step") {
				t.Fatalf("cascade reason missing: %+v", step)
			}
		}
	}
}

func TestPlanRestartContinuation(t *testing.T) {
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanRoom(t, svc, "room-1", []string{"bot-a"})

	plan, err := svc.SubmitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{ID: "solo", MemberBotID: "bot-a", Title: "one"},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	approvePlan(t, svc, plan.ID)
	steps, _ := svc.PlanNext()
	if len(steps) != 1 {
		t.Fatalf("no start: %+v", steps)
	}
	// Simulate a crash: the in-flight row dies with the process (startup
	// reconcile clears it) but the step stays running.
	if err := svc.ReconcileRoomRuntimes(); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	// Next scan re-issues with Resume and a bumped attempt epoch.
	steps, err = svc.PlanNext()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(steps) != 1 || !steps[0].Resume {
		t.Fatalf("no resume continuation: %+v", steps)
	}
	if steps[0].AttemptEpoch != 2 {
		t.Fatalf("epoch = %d want 2", steps[0].AttemptEpoch)
	}
	// A stale settle from attempt 1 is rejected; the epoch-2 settle lands.
	if _, err := svc.SettlePlanStepOutcome(plan.ID, "solo", 1, false, "stale"); err != nil {
		t.Fatalf("stale settle: %v", err)
	}
	current, _ := svc.RoomPlanByID(plan.ID)
	if current.Steps[0].Status != PlanStepRunning {
		t.Fatalf("stale settle mutated state: %+v", current.Steps[0])
	}
	if _, err := svc.SettlePlanStepOutcome(plan.ID, "solo", 2, true, ""); err != nil {
		t.Fatalf("settle: %v", err)
	}
	current, _ = svc.RoomPlanByID(plan.ID)
	if current.Steps[0].Status != PlanStepDone {
		t.Fatalf("step = %+v", current.Steps[0])
	}
}

func TestPlanJournalReplay(t *testing.T) {
	dir := t.TempDir()
	svc, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanRoom(t, svc, "room-1", []string{"bot-a"})
	plan, err := svc.SubmitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{MemberBotID: "bot-a", Title: "x"},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	// Reopen: plans survive verbatim.
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	loaded, ok := reopened.RoomPlanByID(plan.ID)
	if !ok {
		t.Fatal("plan lost across replay")
	}
	if loaded.Title != plan.Title || len(loaded.Steps) != 1 || loaded.Steps[0].OperationID != plan.Steps[0].OperationID {
		t.Fatalf("loaded = %+v", loaded)
	}
}

// --- recovery tail ------------------------------------------------------------

func recoveryEvent(typ string, data map[string]any) roomEvent {
	return roomEvent{"type": typ, "data": data}
}

func TestRecoveryTailComplete(t *testing.T) {
	events := []roomEvent{
		recoveryEvent("turn/start", map[string]any{"turn": float64(1)}),
		recoveryEvent("step/start", map[string]any{"step": float64(1)}),
		recoveryEvent("tool/call", map[string]any{"callId": "c1"}),
		recoveryEvent("tool/result", map[string]any{"message": map[string]any{"source": map[string]any{"callId": "c1"}}}),
		recoveryEvent("step/end", map[string]any{}),
		recoveryEvent("turn/end", map[string]any{"turn": float64(1), "reason": map[string]any{"kind": "completed"}}),
	}
	tail := RecoverMemberTail(events)
	if tail.Kind != RecoveryComplete {
		t.Fatalf("kind = %s", tail.Kind)
	}
	directive := DirectMemberRecovery(events, false)
	if directive.Action != "proceed" {
		t.Fatalf("action = %s", directive.Action)
	}
}

func TestRecoveryTailPendingInteraction(t *testing.T) {
	// Open turn, one unresolved tool call carrying a live approval — the
	// bridge must wait, never resend.
	events := []roomEvent{
		recoveryEvent("turn/start", map[string]any{"turn": float64(2)}),
		recoveryEvent("step/start", map[string]any{"step": float64(1)}),
		recoveryEvent("assistant/message", map[string]any{"message": map[string]any{
			"content": []any{map[string]any{"type": "tool-call", "id": "c1"}},
		}}),
		recoveryEvent("tool/call", map[string]any{"callId": "c1"}),
		recoveryEvent("approval/asked", map[string]any{"id": "ap1", "callId": "c1"}),
	}
	tail := RecoverMemberTail(events)
	if tail.Kind != RecoveryPending {
		t.Fatalf("kind = %s want pending", tail.Kind)
	}
	if tail.Pending == nil || tail.Pending.Kind != "approval" || tail.Pending.CallID != "c1" {
		t.Fatalf("pending = %+v", tail.Pending)
	}
	directive := DirectMemberRecovery(events, false)
	if directive.Action != "wait" {
		t.Fatalf("action = %s want wait", directive.Action)
	}
	// A decided approval clears the pending state.
	events = append(events, recoveryEvent("approval/decided", map[string]any{"id": "ap1", "outcome": "allowed-once"}))
	if RecoverMemberTail(events).Kind == RecoveryPending {
		t.Fatal("decided approval still pending")
	}
}

func TestRecoveryTailInterruptedAndUnknownExternal(t *testing.T) {
	// Open turn, unresolved non-interactive tool call — the outcome is
	// unknowable, so the plugin classifies unknown-external, not interrupted
	// (recoveryTail: any unresolved call without an interaction).
	events := []roomEvent{
		recoveryEvent("turn/start", map[string]any{"turn": float64(1)}),
		recoveryEvent("step/start", map[string]any{"step": float64(1)}),
		recoveryEvent("tool/call", map[string]any{"callId": "c1"}),
	}
	tail := RecoverMemberTail(events)
	if tail.Kind != RecoveryUnknownExternal {
		t.Fatalf("kind = %s", tail.Kind)
	}
	directive := DirectMemberRecovery(events, false)
	if directive.Action != "fail" || directive.Code != "MEMBER_EXTERNAL_OUTCOME_UNKNOWN" {
		t.Fatalf("directive = %+v", directive)
	}
	// A bare open turn with nothing unresolved is the genuine interrupted
	// case (the model was cut off mid-generation).
	interrupted := []roomEvent{
		recoveryEvent("turn/start", map[string]any{"turn": float64(1)}),
		recoveryEvent("step/start", map[string]any{"step": float64(1)}),
	}
	if got := RecoverMemberTail(interrupted); got.Kind != RecoveryInterrupted {
		t.Fatalf("bare kind = %s", got.Kind)
	}
	// The stopped-with-no-unresolved-calls upgrade: bare turn/start.
	bare := []roomEvent{
		recoveryEvent("turn/start", map[string]any{"turn": float64(1)}),
		recoveryEvent("step/start", map[string]any{"step": float64(1)}),
	}
	if got := DirectMemberRecovery(bare, true).Action; got != "proceed" {
		t.Fatalf("stopped upgrade action = %s", got)
	}
	if got := DirectMemberRecovery(bare, false).Action; got != "fail" {
		t.Fatalf("non-stopped bare action = %s", got)
	}
}
