package interaction

import (
	"context"
	"encoding/json"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// SubmissionScope is supplied by an explicitly opened session occurrence. It
// binds one Host and child; validity is checked again for each user gesture.
type SubmissionScope interface {
	Client() *dsh.Client
	Context() context.Context
	AgentID() string
	Valid() bool
}

// ScopedStore shares drafts and projections, but never the selected parent's
// submission authority. All methods which can send are overridden below.
type ScopedStore struct {
	*Store
	scope   SubmissionScope
	gesture bool
}

func NewScopedStore(s *Store, scope SubmissionScope) *ScopedStore {
	return &ScopedStore{Store: s, scope: scope}
}
func (s *ScopedStore) valid() bool {
	return s != nil && s.Store != nil && s.scope != nil && s.scope.Context() != nil && s.scope.Context().Err() == nil && s.scope.AgentID() != "" && s.scope.Valid()
}
func (s *ScopedStore) pendingLocked(id string) *Pending {
	if id == "" || s.client != s.scope.Client() {
		return nil
	}
	p := s.findPending(id)
	if p == nil || p.AgentID != s.scope.AgentID() {
		return nil
	}
	return p
}
func (s *ScopedStore) allows(id string) bool {
	if !s.valid() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingLocked(id) != nil
}
func (s *ScopedStore) resolveScoped(id string, out dsh.EventResultOutcome) {
	s.resolveScopedDecision(id, out, false)
}

func (s *ScopedStore) resolveScopedDecision(id string, out dsh.EventResultOutcome, freshPlan bool) {
	if !s.valid() {
		return
	}
	s.mu.Lock()
	p := s.pendingLocked(id)
	if p == nil || p.Sending || p.Continued || (freshPlan && p.Error != nil) || s.waiters[id] == nil {
		s.mu.Unlock()
		return
	}
	waiter := s.waiters[id]
	out.Delivery = &dsh.EventDelivery{Client: s.scope.Client(), EventID: id, Context: s.scope.Context(), Valid: func() bool {
		if !s.valid() {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.pendingLocked(id) != nil && s.waiters[id] == waiter
	}}
	p.Sending, p.Error = true, nil
	s.responses[id] = out
	s.closeDupDoneLocked(id)
	select {
	case waiter <- out:
	default:
	}
	s.unlockPublish()
	s.fire()
}
func (s *ScopedStore) ResolveAllow(id string) {
	s = s.forExplicitGesture()
	if s == nil {
		return
	}
	if !s.allows(id) {
		return
	}
	s.mu.Lock()
	p := s.pendingLocked(id)
	approval := p != nil && p.Event == EventApproval
	s.unlockPublish()
	if approval {
		s.resolveScoped(id, approvalOutcome(outcomeAllowedOnce))
	}
}
func (s *ScopedStore) ResolveAllowAlways(id string) { s.ResolveAllow(id) }
func (s *ScopedStore) ResolveDeny(id string) {
	s = s.forExplicitGesture()
	if s == nil {
		return
	}
	if !s.allows(id) {
		return
	}
	s.mu.Lock()
	p := s.pendingLocked(id)
	question := p != nil && p.Event == EventUserQuestions
	s.unlockPublish()
	if question {
		s.resolveScoped(id, dsh.EventResultOutcome{Kind: "rejected", Error: &dsh.EventRejection{Name: "UserQuestionError", Code: "ASK_CANCELLED", Message: "User declined to answer"}})
		return
	}
	s.resolveScoped(id, approvalOutcome(outcomeRejected))
}
func (s *ScopedStore) sendAnswer(id string, answer userQuestionsAnswer, planAction planAttemptMode) {
	if !s.allows(id) {
		return
	}
	s.mu.Lock()
	p := s.pendingLocked(id)
	if p == nil || p.Sending {
		s.unlockPublish()
		return
	}
	continued, agent, call := p.Continued, p.AgentID, p.CallID
	s.unlockPublish()
	if continued {
		s.submitQuestionAnswerWithPlan(s.scope.Context(), agent, call, questionAnswerRPCPayload(answer), s.scope.Client(), func() bool { return s.allows(id) }, planAction)
		return
	}
	raw, err := json.Marshal(answer)
	if err == nil {
		s.resolveScopedDecision(id, dsh.EventResultOutcome{Kind: "result", Value: raw}, planAction == planAttemptFresh)
	}
}
func (s *ScopedStore) ResolveQuestions(id string) {
	s = s.forExplicitGesture()
	if s == nil {
		return
	}
	if !s.allows(id) {
		return
	}
	s.mu.Lock()
	ds := s.questionDrafts[id]
	if ds == nil || planReviewOf(ds.req.Questions) != nil || !ds.answerValid() {
		s.unlockPublish()
		return
	}
	answer := ds.buildAnswer()
	s.unlockPublish()
	s.sendAnswer(id, answer, planAttemptNone)
}
func (s *ScopedStore) ApprovePlanReview(id string) {
	s = s.forExplicitGesture()
	if s == nil {
		return
	}
	if !s.allows(id) {
		return
	}
	s.mu.Lock()
	p, ds := s.pendingLocked(id), s.questionDrafts[id]
	if p == nil || p.Event != EventUserQuestions || p.Sending || p.Error != nil || ds == nil {
		s.unlockPublish()
		return
	}
	review := planReviewOf(ds.req.Questions)
	s.unlockPublish()
	if review != nil {
		s.sendAnswer(id, userQuestionsAnswer{Answers: []userQuestionsAnswerItem{{ID: review.ID, Selected: []string{review.Approve.Label}}}}, planAttemptFresh)
	}
}
func (s *ScopedStore) DismissPlanReview(id string) {
	s = s.forExplicitGesture()
	if s == nil {
		return
	}
	if !s.allows(id) {
		return
	}
	s.mu.Lock()
	p, ds := s.pendingLocked(id), s.questionDrafts[id]
	if p == nil || p.Event != EventUserQuestions || p.Sending || p.Error != nil || ds == nil || planReviewOf(ds.req.Questions) == nil {
		s.unlockPublish()
		return
	}
	if p.CallID != "" {
		if !ds.planReviewHidden || !ds.hidden {
			ds.planReviewHidden = true
			ds.hidden = true
			s.bumpDraftRevLocked()
		}
		s.unlockPublish()
		s.fire()
		return
	}
	s.unlockPublish()
	s.resolveScopedDecision(id, dsh.EventResultOutcome{Kind: "rejected", Error: &dsh.EventRejection{Name: "UserQuestionError", Code: "ASK_CANCELLED", Message: "the user cancelled ask_user_question"}}, true)
}
func (s *ScopedStore) Retry(id string) {
	s = s.forExplicitGesture()
	if s == nil {
		return
	}
	if !s.allows(id) {
		return
	}
	s.mu.Lock()
	p := s.pendingLocked(id)
	if p == nil || p.Error == nil {
		s.unlockPublish()
		return
	}
	if p.Event == EventUserQuestions {
		ds := s.questionDrafts[id]
		if ds != nil && planReviewOf(ds.req.Questions) == nil {
			s.unlockPublish()
			s.ResolveQuestions(id)
			return
		}
	}
	if p.Continued {
		ds := s.questionDrafts[id]
		plan := ds != nil && planReviewOf(ds.req.Questions) != nil
		agent, call := p.AgentID, p.CallID
		s.unlockPublish()
		if plan {
			s.submitQuestionAnswerWithPlan(s.scope.Context(), agent, call, api.AskUserQuestionAnswer{}, s.scope.Client(), func() bool { return s.allows(id) }, planAttemptRetry)
		} else {
			s.ResolveQuestions(id)
		}
		return
	}
	out, ok := s.responses[id]
	s.unlockPublish()
	if ok {
		s.resolveScoped(id, out)
	}
}
func (s *ScopedStore) ContinueQuestion(agent, id, question string) (string, string) {
	s = s.forExplicitGesture()
	if s == nil {
		return "", ""
	}
	if agent != s.scope.AgentID() || !s.allows(id) {
		return "", ""
	}
	return s.continueQuestion(agent, id, question, s.ResolveQuestions)
}
func (s *ScopedStore) SubmitQuestionBatch(agent, id string) (string, string) {
	s = s.forExplicitGesture()
	if s == nil {
		return "", ""
	}
	if agent != s.scope.AgentID() || !s.allows(id) {
		return "", ""
	}
	return s.submitQuestionBatch(agent, id, s.ResolveQuestions)
}
func (s *ScopedStore) SkipQuestionAndContinue(agent, id, question string) (string, string) {
	s = s.forExplicitGesture()
	if s == nil {
		return "", ""
	}
	if agent != s.scope.AgentID() || !s.allows(id) {
		return "", ""
	}
	return s.skipQuestionAndContinue(agent, id, question, s.ResolveQuestions)
}

func (s *ScopedStore) ConsumePlanReviewOpen(agentID, eventID string) bool {
	if !s.valid() || agentID != s.scope.AgentID() || !s.allows(eventID) {
		return false
	}
	return s.Store.ConsumePlanReviewOpen(agentID, eventID)
}

// A retained surface cannot turn an explicit decision into global auto-allow.
func (*ScopedStore) SetAutoAllow(bool) {}

type explicitSubmissionValidity interface{ ExplicitSubmissionValidity() (func() bool, bool) }
type gestureSubmissionScope struct {
	SubmissionScope
	valid func() bool
}

func (s gestureSubmissionScope) Valid() bool { return s.valid != nil && s.valid() }

// Only exported UI gesture methods call this; rendering and queued delivery
// validation never manufacture a new action context.
func (s *ScopedStore) forExplicitGesture() *ScopedStore {
	if s == nil || s.scope == nil {
		return nil
	}
	if s.gesture {
		if s.valid() {
			return s
		}
		return nil
	}
	scope := s.scope
	if source, ok := scope.(explicitSubmissionValidity); ok {
		valid, allowed := source.ExplicitSubmissionValidity()
		if !allowed {
			return nil
		}
		scope = gestureSubmissionScope{SubmissionScope: scope, valid: valid}
	}
	copy := &ScopedStore{Store: s.Store, scope: scope, gesture: true}
	if !copy.valid() {
		return nil
	}
	return copy
}
