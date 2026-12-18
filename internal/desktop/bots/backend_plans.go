// backend_plans.go wires the room plan gate to the Captain work-item service.
// The bots service owns the journaled plan state machine; this file owns the
// cross-journal choreography: approval item on submit, step items on approve,
// owner decision, and the bridge-facing execution scan/settle actions.
//
// Atomicity note: the bots journal and the captain journal are separate
// single-writer stores, so cross-service writes cannot be one transaction.
// The ordering here degrades safely: step items are created BEFORE the plan
// decision is journaled (a crash orphans captain items but never runs
// unapproved work — execution keys off the plan journal alone), and the
// approval item closes AFTER (a crash leaves it open for a retry that the
// plan-state check then rejects as already decided).
package bots

import (
	"context"
	"fmt"
	"strings"

	"whaleisle/internal/desktop/captain"
)

// CaptainPlanStore is the slice of the captain service the plan gate needs.
// The concrete *captain.Service satisfies it; tests use a fake.
type CaptainPlanStore interface {
	Apply(cmd captain.Command, p captain.Principal) (captain.Result, error)
	Get(uid string) (captain.Item, error)
	UIDByNumber(number int) string
}

// CaptainStore returns the injected captain handle (nil until the app layer
// attaches it — plan features degrade to a precise error, never a panic).
func (b *Backend) CaptainStore() CaptainPlanStore {
	return b.Captain
}

func (b *Backend) captainRequired() (CaptainPlanStore, error) {
	if b.Captain == nil {
		return nil, fmt.Errorf("bots: plan gate requires the captain work-item service")
	}
	return b.Captain, nil
}

// planApprovalDescription renders the owner-facing step listing.
func planApprovalDescription(plan RoomPlan, roomName string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "房间「%s」的机器人提交了执行计划（第 %d 版）。\n\n", roomName, plan.Revision)
	if plan.Note != "" {
		fmt.Fprintf(&sb, "%s\n\n", plan.Note)
	}
	for i, step := range plan.Steps {
		fmt.Fprintf(&sb, "%d. [%s] %s", i+1, step.MemberBotID, step.Title)
		if len(step.DependsOn) > 0 {
			fmt.Fprintf(&sb, "（依赖 %s）", strings.Join(step.DependsOn, ", "))
		}
		if step.DoneMeans != "" {
			fmt.Fprintf(&sb, "\n   完成标准：%s", step.DoneMeans)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// createPlanApprovalItem creates the owner-facing approval item. OwnerBotID
// is the first step's member bot (items exist per owner bot; the pane shows
// it for the room's member bots through the plan link).
func (b *Backend) createPlanApprovalItem(store CaptainPlanStore, plan RoomPlan, room Item) (string, error) {
	if len(plan.Steps) == 0 {
		return "", fmt.Errorf("bots: plan has no steps")
	}
	title := "批准计划：" + plan.Title
	desc := planApprovalDescription(plan, room.Name)
	status := captain.StatusNeedsYou
	question := "批准这个计划吗？批准后各步骤会在房间里依次执行。"
	result, err := store.Apply(captain.Command{
		Type:         captain.CmdCreate,
		OwnerBotID:   plan.Steps[0].MemberBotID,
		Title:        &title,
		Description:  &desc,
		Status:       &status,
		AssigneeKind: captain.AssigneeOwner,
		Text:         &question,
		Links:        []captain.Link{{Kind: captain.LinkPlan, Ref: "plan:" + plan.ID}},
	}, captain.OwnerPrincipal())
	if err != nil {
		return "", err
	}
	return result.Item.UID, nil
}

// createPlanStepItems creates one captain item per step with prerequisites
// mapped from dependsOn. Returns stepID → itemUID.
func (b *Backend) createPlanStepItems(store CaptainPlanStore, plan RoomPlan) (map[string]string, error) {
	uids := map[string]string{}
	for _, step := range plan.Steps {
		title := step.Title
		desc := fmt.Sprintf("房间执行计划「%s」第 %d 版的步骤 %s。", plan.Title, plan.Revision, step.ID)
		status := captain.StatusPlanned
		prereqs := []string{}
		for _, dep := range step.DependsOn {
			if uid, ok := uids[dep]; ok {
				prereqs = append(prereqs, uid)
			}
		}
		cmd := captain.Command{
			Type:          captain.CmdCreate,
			OwnerBotID:    step.MemberBotID,
			Title:         &title,
			Description:   &desc,
			Status:        &status,
			AssigneeKind:  captain.AssigneeBot,
			Prerequisites: prereqs,
			Links:         []captain.Link{{Kind: captain.LinkPlan, Ref: "plan:" + plan.ID + "/" + step.ID}},
		}
		if step.DoneMeans != "" {
			doneMeans := step.DoneMeans
			cmd.DoneMeans = &doneMeans
		}
		result, err := store.Apply(cmd, captain.OwnerPrincipal())
		if err != nil {
			return nil, fmt.Errorf("bots: creating captain item for step %s: %w", step.ID, err)
		}
		uids[step.ID] = result.Item.UID
	}
	return uids, nil
}

// DecideRoomPlan is the owner seam entry (UI buttons on the approval item).
// It creates the step items, journals the decision, then closes the approval
// item — in that order so a crash never executes unapproved work.
func (b *Backend) DecideRoomPlan(ctx context.Context, planID string, approve bool, reason string) (RoomPlan, error) {
	store, err := b.captainRequired()
	if err != nil {
		return RoomPlan{}, err
	}
	plan, ok := b.svc.RoomPlanByID(planID)
	if !ok {
		return RoomPlan{}, fmt.Errorf("bots: plan %q not found", planID)
	}
	if plan.Status != PlanPending {
		return RoomPlan{}, fmt.Errorf("bots: plan %q is %s, not pending", planID, plan.Status)
	}
	stepUIDs := map[string]string{}
	if approve {
		stepUIDs, err = b.createPlanStepItems(store, plan)
		if err != nil {
			return RoomPlan{}, err
		}
	}
	decided, err := b.svc.CompletePlanDecision(planID, approve, reason, stepUIDs)
	if err != nil {
		return RoomPlan{}, err
	}
	// Close the approval item best-effort: approved → owner_accept (done),
	// rejected → cancel with the reason. Failure leaves the item open; the
	// plan-state check on retry reports the decision honestly.
	if decided.ApprovalItemUID != "" {
		if approve {
			_, _ = store.Apply(captain.Command{Type: captain.CmdOwnerAccept, UID: decided.ApprovalItemUID}, captain.OwnerPrincipal())
		} else {
			note := strings.TrimSpace(reason)
			if note == "" {
				note = "计划被驳回"
			}
			_, _ = store.Apply(captain.Command{Type: captain.CmdCancel, UID: decided.ApprovalItemUID, Reason: &note}, captain.OwnerPrincipal())
		}
	}
	return decided, nil
}

// submitRoomPlan handles the bridge's plan/submit action: validate + journal
// the plan, then create the approval item in the captain journal.
func (b *Backend) submitRoomPlan(roomID string, sub PlanSubmission) (map[string]any, error) {
	store, err := b.captainRequired()
	if err != nil {
		return nil, err
	}
	plan, err := b.svc.SubmitRoomPlan(roomID, sub)
	if err != nil {
		return nil, err
	}
	room, ok := b.svc.Item(roomID)
	if !ok {
		return nil, fmt.Errorf("bots: room %q not found", roomID)
	}
	itemUID, err := b.createPlanApprovalItem(store, plan, room)
	if err != nil {
		return nil, fmt.Errorf("bots: creating the approval item: %w", err)
	}
	if err := b.svc.AttachPlanApprovalItem(plan.ID, itemUID); err != nil {
		return nil, err
	}
	plan.ApprovalItemUID = itemUID
	return map[string]any{
		"ok": true, "planId": plan.ID, "revision": plan.Revision,
		"status": plan.Status, "approvalItemUid": itemUID,
		"steps": len(plan.Steps),
	}, nil
}

// planStepReviewable reports whether the step's item reached a reviewable
// state: needs_you (submitted for review) or done. Ported from the handoff's
// completion gate — a member turn that ends without its item reviewable is
// not verifiable against doneMeans, so the step fails honestly.
func planStepReviewable(store CaptainPlanStore, itemUID string) (bool, string) {
	if store == nil || itemUID == "" {
		// No item wired (legacy/decision-before-items): the member turn's own
		// completion is the whole evidence.
		return true, ""
	}
	item, err := store.Get(itemUID)
	if err != nil {
		return false, "item unreadable: " + err.Error() // detail-ok: settle failure detail string, never view state
	}
	switch item.Status {
	case captain.StatusNeedsYou, captain.StatusDone:
		return true, ""
	}
	return false, fmt.Sprintf("item #%d is %s, not submitted for review", item.Number, item.Status)
}
