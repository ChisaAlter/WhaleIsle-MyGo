package bots

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"whaleisle/internal/desktop/captain"
)

// backend_plan_test.go covers the cross-journal choreography: approval item
// creation on submit, step items with prerequisites/links on approval, the
// owner decision ordering, and the reviewable gate in plan/settle.

type fakeCaptainStore struct {
	items   map[string]*captain.Item
	order   []string
	nextUID int
}

func newFakeCaptainStore() *fakeCaptainStore {
	return &fakeCaptainStore{items: map[string]*captain.Item{}, nextUID: 1}
}

func (f *fakeCaptainStore) Apply(cmd captain.Command, p captain.Principal) (captain.Result, error) {
	switch cmd.Type {
	case captain.CmdCreate:
		uid := "uid-" + strings.Repeat("x", 0) + strings.TrimSpace(strings.ReplaceAll(strings.Trim(strings.Repeat(" ", 0)+string(rune('0'+f.nextUID)), " "), " ", ""))
		uid = "uid-" + string(rune('0'+f.nextUID))
		f.nextUID++
		item := &captain.Item{
			UID: uid, Number: f.nextUID, OwnerBotID: cmd.OwnerBotID,
			Status: captain.StatusPlanned, AssigneeKind: cmd.AssigneeKind,
			Links: cmd.Links, Prerequisites: append([]string(nil), cmd.Prerequisites...),
		}
		if cmd.Title != nil {
			item.Title = *cmd.Title
		}
		if cmd.Description != nil {
			item.Description = *cmd.Description
		}
		if cmd.DoneMeans != nil {
			item.DoneMeans = *cmd.DoneMeans
		}
		if cmd.Status != nil {
			item.Status = *cmd.Status
		}
		f.items[uid] = item
		f.order = append(f.order, uid)
		return captain.Result{Item: item}, nil
	case captain.CmdOwnerAccept:
		item, ok := f.items[cmd.UID]
		if !ok {
			return captain.Result{}, captain.NewError(captain.ErrCodeNotFound, "missing")
		}
		item.Status = captain.StatusDone
		return captain.Result{Item: item}, nil
	case captain.CmdCancel:
		item, ok := f.items[cmd.UID]
		if !ok {
			return captain.Result{}, captain.NewError(captain.ErrCodeNotFound, "missing")
		}
		item.Status = captain.StatusCanceled
		if cmd.Reason != nil {
			item.CloseNote = *cmd.Reason
		}
		return captain.Result{Item: item}, nil
	}
	return captain.Result{}, captain.NewError(captain.ErrCodeInvalidArgument, "unsupported")
}

func (f *fakeCaptainStore) Get(uid string) (captain.Item, error) {
	item, ok := f.items[uid]
	if !ok {
		return captain.Item{}, captain.NewError(captain.ErrCodeNotFound, "missing")
	}
	return *item, nil
}

func (f *fakeCaptainStore) UIDByNumber(number int) string {
	for _, uid := range f.order {
		if f.items[uid].Number == number {
			return uid
		}
	}
	return ""
}

func backendPlanSetup(t *testing.T) (*Service, *Backend, *fakeCaptainStore) {
	t.Helper()
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanBot(t, svc, "bot-b", "beta")
	addPlanRoom(t, svc, "room-1", []string{"bot-a", "bot-b"})
	backend := NewBackend(svc)
	store := newFakeCaptainStore()
	backend.Captain = store
	return svc, backend, store
}

func TestSubmitRoomPlanCreatesApprovalItem(t *testing.T) {
	_, backend, store := backendPlanSetup(t)
	result, err := backend.submitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{MemberBotID: "bot-a", Title: "one"},
		PlanStepSubmission{MemberBotID: "bot-b", Title: "two", DependsOn: []string{"step-1"}},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if result["ok"] != true {
		t.Fatalf("result = %v", result)
	}
	itemUID, _ := result["approvalItemUid"].(string)
	if itemUID == "" {
		t.Fatal("no approval item")
	}
	item, err := store.Get(itemUID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// Owner-assigned needs_you with the plan link and the step listing.
	if item.AssigneeKind != captain.AssigneeOwner || item.Status != captain.StatusNeedsYou {
		t.Fatalf("item = %+v", item)
	}
	if len(item.Links) != 1 || item.Links[0].Kind != "plan" {
		t.Fatalf("links = %+v", item.Links)
	}
	if !strings.HasPrefix(item.Title, "批准计划：") {
		t.Fatalf("title = %q", item.Title)
	}
	if !strings.Contains(item.Description, "bot-a") || !strings.Contains(item.Description, "two") {
		t.Fatalf("description missing steps: %q", item.Description)
	}
	// The plan journal carries the linkage.
	planID, _ := result["planId"].(string)
	plan, ok := backend.svc.RoomPlanByApprovalItem(itemUID)
	if !ok || plan.ID != planID {
		t.Fatalf("approval linkage missing: %+v", plan)
	}
}

func TestDecideRoomPlanApproveCreatesStepItems(t *testing.T) {
	_, backend, store := backendPlanSetup(t)
	result, err := backend.submitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{ID: "first", MemberBotID: "bot-a", Title: "one", DoneMeans: "tests pass"},
		PlanStepSubmission{ID: "second", MemberBotID: "bot-b", Title: "two", DependsOn: []string{"first"}},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	planID, _ := result["planId"].(string)
	decided, err := backend.DecideRoomPlan(context.Background(), planID, true, "")
	if err != nil {
		t.Fatalf("decide: %v", err)
	}
	if decided.Status != PlanRunning {
		t.Fatalf("status = %s", decided.Status)
	}
	// One item per step, owned by the member bot, plan-linked, prerequisites
	// mapped from dependsOn.
	uids := map[string]string{}
	for _, step := range decided.Steps {
		if step.ItemUID == "" {
			t.Fatalf("step %s has no item", step.ID)
		}
		uids[step.ID] = step.ItemUID
		item, err := store.Get(step.ItemUID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if item.OwnerBotID != step.MemberBotID {
			t.Fatalf("step item owner = %s want %s", item.OwnerBotID, step.MemberBotID)
		}
		if item.AssigneeKind != captain.AssigneeBot {
			t.Fatalf("step item assignee = %s", item.AssigneeKind)
		}
		wantLink := "plan:" + planID + "/" + step.ID
		if len(item.Links) != 1 || item.Links[0].Ref != wantLink {
			t.Fatalf("step item links = %+v want %s", item.Links, wantLink)
		}
	}
	second, err := store.Get(uids["second"])
	if err != nil {
		t.Fatalf("get second: %v", err)
	}
	if len(second.Prerequisites) != 1 || second.Prerequisites[0] != uids["first"] {
		t.Fatalf("prerequisites = %+v want [%s]", second.Prerequisites, uids["first"])
	}
	first, _ := store.Get(uids["first"])
	if first.DoneMeans != "tests pass" {
		t.Fatalf("doneMeans = %q", first.DoneMeans)
	}
	// The approval item is closed.
	approval, err := store.Get(decided.ApprovalItemUID)
	if err != nil {
		t.Fatalf("approval: %v", err)
	}
	if approval.Status != captain.StatusDone {
		t.Fatalf("approval status = %s", approval.Status)
	}
}

func TestDecideRoomPlanReject(t *testing.T) {
	_, backend, store := backendPlanSetup(t)
	result, err := backend.submitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{MemberBotID: "bot-a", Title: "one"},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	planID, _ := result["planId"].(string)
	decided, err := backend.DecideRoomPlan(context.Background(), planID, false, "wrong approach")
	if err != nil {
		t.Fatalf("decide: %v", err)
	}
	if decided.Status != PlanRejected || decided.RejectReason != "wrong approach" {
		t.Fatalf("decided = %+v", decided)
	}
	// No step items on rejection: only the approval item exists, canceled.
	if len(store.order) != 1 {
		t.Fatalf("items = %d want 1", len(store.order))
	}
	approval, _ := store.Get(decided.ApprovalItemUID)
	if approval.Status != captain.StatusCanceled || approval.CloseNote != "wrong approach" {
		t.Fatalf("approval = %+v", approval)
	}
}

func TestPlanSettleReviewableGate(t *testing.T) {
	svc, backend, store := backendPlanSetup(t)
	result, err := backend.submitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{ID: "solo", MemberBotID: "bot-a", Title: "one"},
	))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	planID, _ := result["planId"].(string)
	if _, err := backend.DecideRoomPlan(context.Background(), planID, true, ""); err != nil {
		t.Fatalf("decide: %v", err)
	}
	steps, err := svc.PlanNext()
	if err != nil || len(steps) != 1 {
		t.Fatalf("scan: %v %+v", err, steps)
	}
	// The member turn completed but the item is still planned — the settle
	// must fail the step honestly (doneMeans is unverifiable).
	payload, _ := json.Marshal(map[string]any{
		"planId": planID, "stepId": "solo", "epoch": 1, "success": true,
	})
	if _, err := backend.DispatchBridged(context.Background(), "plan/settle", "", payload); err != nil {
		t.Fatalf("settle: %v", err)
	}
	plan, _ := svc.RoomPlanByID(planID)
	if plan.Steps[0].Status != PlanStepFailed {
		t.Fatalf("step = %+v", plan.Steps[0])
	}
	if !strings.Contains(plan.Steps[0].Error, "not reviewable") {
		t.Fatalf("error = %q", plan.Steps[0].Error)
	}
	if plan.Status != PlanFailed {
		t.Fatalf("plan = %s", plan.Status)
	}

	// Fresh plan: with the item in needs_you the settle completes the step.
	result2, err := backend.submitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{ID: "solo", MemberBotID: "bot-a", Title: "one"},
	))
	if err != nil {
		t.Fatalf("submit2: %v", err)
	}
	planID2, _ := result2["planId"].(string)
	if _, err := backend.DecideRoomPlan(context.Background(), planID2, true, ""); err != nil {
		t.Fatalf("decide2: %v", err)
	}
	if _, err := svc.PlanNext(); err != nil {
		t.Fatalf("scan2: %v", err)
	}
	plan2, _ := svc.RoomPlanByID(planID2)
	item, _ := store.Get(plan2.Steps[0].ItemUID)
	item.Status = captain.StatusNeedsYou
	store.items[item.UID] = &item
	payload2, _ := json.Marshal(map[string]any{
		"planId": planID2, "stepId": "solo", "epoch": 1, "success": true,
	})
	if _, err := backend.DispatchBridged(context.Background(), "plan/settle", "", payload2); err != nil {
		t.Fatalf("settle2: %v", err)
	}
	final, _ := svc.RoomPlanByID(planID2)
	if final.Steps[0].Status != PlanStepDone {
		t.Fatalf("step = %+v", final.Steps[0])
	}
}

func TestPlanSubmitRequiresCaptain(t *testing.T) {
	svc := planTestService(t)
	addPlanBot(t, svc, "bot-a", "alpha")
	addPlanRoom(t, svc, "room-1", []string{"bot-a"})
	backend := NewBackend(svc) // no captain attached
	_, err := backend.submitRoomPlan("room-1", planSubmission(
		PlanStepSubmission{MemberBotID: "bot-a", Title: "one"},
	))
	if err == nil || !strings.Contains(err.Error(), "captain") {
		t.Fatalf("err = %v", err)
	}
}
