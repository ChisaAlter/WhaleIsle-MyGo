package interaction

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// ApprovalNoticeTarget is a navigation receipt for one live manual approval.
// It carries no tool name, arguments, reason, or permission to answer.
type ApprovalNoticeTarget struct {
	EventID, AgentID, RequestID    string
	PlanReview, PermissionQuestion bool
	delivery                       *eventsDelivery
}

func (s *Store) CaptureApprovalNotice(eventID string) (ApprovalNoticeTarget, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.approvalNoticeLocked(eventID)
}

func (s *Store) ApprovalNoticeCurrent(target ApprovalNoticeTarget) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.approvalNoticeLocked(target.EventID)
	return ok && current == target
}

func (s *Store) approvalNoticeLocked(eventID string) (ApprovalNoticeTarget, bool) {
	p := s.findPending(eventID)
	delivery := s.eventsDeliveries[eventID]
	if p == nil || p.AgentID == "" || p.Continued || p.Sending || p.Error != nil || p.approvalResolved ||
		s.cancelled[eventID] || s.activeWait[eventID] == 0 || delivery == nil || delivery.ctx.Err() != nil ||
		delivery.waiter == nil || s.waiters[eventID] != delivery.waiter || !s.eventsOwnerCurrentLocked(delivery.owner) {
		return ApprovalNoticeTarget{}, false
	}
	target := ApprovalNoticeTarget{EventID: eventID, AgentID: p.AgentID, RequestID: p.SourceRequestID, delivery: delivery}
	switch p.Event {
	case EventApproval:
		return target, !s.autoAllow
	case EventUserQuestions:
		draft := s.questionDrafts[eventID]
		var live userQuestionsRequest
		// A question draft can be retained by CallID across deliveries. A
		// notification never identifies an older presentation as the live one.
		if draft == nil || draft.hidden || json.Unmarshal([]byte(p.Detail), &live) != nil ||
			!reflect.DeepEqual(live.Questions, draft.req.Questions) {
			return ApprovalNoticeTarget{}, false
		}
		if !draft.planReviewHidden && draft.resolvedPlanReview() != nil {
			target.PlanReview, target.RequestID = true, p.CallID
			return target, true
		}
		if permissionQuestionNotice(live) {
			target.PermissionQuestion, target.RequestID = true, p.CallID
			return target, true
		}
	}
	return ApprovalNoticeTarget{}, false
}

// Only the pinned Host's explicit, live, single blocking approval question
// is an approval notice. This recognizes a presentation; it grants no answer.
func permissionQuestionNotice(req userQuestionsRequest) bool {
	if req.Wait != nil || len(req.Questions) != 1 {
		return false
	}
	q := req.Questions[0]
	intent := q.Intent
	if intent == nil || intent.Kind != "approval" || q.MultiSelect || strings.TrimSpace(q.Detail) == "" {
		return false
	}
	labels := []string{intent.Approve, intent.Reject}
	if intent.Always != "" {
		labels = append(labels, intent.Always)
	}
	if len(labels) != len(q.Options) {
		return false
	}
	for i, label := range labels {
		if strings.TrimSpace(label) == "" || slices.Contains(labels[:i], label) {
			return false
		}
		count := 0
		for _, option := range q.Options {
			if option.Label == label {
				count++
			}
		}
		if count != 1 {
			return false
		}
	}
	return true
}
