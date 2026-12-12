package interaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/state"
)

// questionAnswerItem is one answer record the Host accepts. The pinned 0.2.2
// runtime names this same shape after the projection that carries it, so the
// generated identifier is long; keeping one alias here keeps the call sites
// readable and the wire shape in a single place.
type questionAnswerItem = api.SessionListValueItemsItemProjectionsValuesUserQuestionsSettledItemAnswersItem

// QuestionDeliveryStopped marks an answer whose delivery channel closed before
// it reached the Host. The store records the marker rather than a sentence so
// the UI can localize it; nothing may present progress that nothing can finish.
const QuestionDeliveryStopped = "question.delivery.stopped"

// questionReplyQueuedCode is the Host's answer to an answer it already holds.
// `answer()` throws it instead of steering a second user message, so the reply
// is queued for admission rather than lost, and the fold keeps the Host from
// applying two. It is the one RPC failure that reports delivery: treat it as
// accepted, never as a retryable failure.
const questionReplyQueuedCode = "REPLY_QUEUED"

type projectedQuestion struct {
	CallID    string             `json:"callId"`
	State     string             `json:"state"`
	Questions []userQuestionItem `json:"questions"`
}
type submittedQuestion struct {
	queuedSeen    bool
	asOfSeq       float64
	queueBaseline uint64
}
type questionAnswerAttempt struct {
	token         uint64
	queuedSeen    bool
	queueBaseline uint64
}

// The producer reader returns its actual client, current inbox, and bounded
// per-call queued observations. It is never invoked while Store.mu is held.
type QuestionQueueReader func(string) (*dsh.Client, json.RawMessage, float64, map[string]uint64)
type questionAgentProjection struct {
	active                     []projectedQuestion
	settled                    map[string]bool
	queued                     map[string]bool
	submitted                  map[string]submittedQuestion
	answered                   map[string]bool
	drafts                     map[string]*draftSession
	questionsReady, inboxReady bool
	questionsSeq, inboxSeq     float64
	lastQuestionsRaw           json.RawMessage
	lastInboxRaw               json.RawMessage
	reconciled                 bool
	reconciledAtRev            uint64
	status                     string
	queueObserved              map[string]uint64
	queueReader                QuestionQueueReader
}
type questionRecovery struct {
	agents    map[string]*questionAgentProjection
	epoch     uint64
	nextToken uint64
	inFlight  map[string]questionAnswerAttempt
}

func questionCardID(agentID, callID string) string {
	return "continued-question:" + strconv.Itoa(len(agentID)) + ":" + agentID + callID
}
func (s *Store) questionAgentLocked(agentID string) *questionAgentProjection {
	if s.questionRecovery.agents == nil {
		s.questionRecovery.agents = make(map[string]*questionAgentProjection)
	}
	p := s.questionRecovery.agents[agentID]
	if p == nil {
		p = &questionAgentProjection{settled: map[string]bool{}, queued: map[string]bool{}, submitted: map[string]submittedQuestion{}, answered: map[string]bool{}, drafts: map[string]*draftSession{}}
		s.questionRecovery.agents[agentID] = p
	}
	return p
}

// SyncProjectedQuestions runs before SnapshotForAgent on the UI thread. It does
// not fire another frame. Only the Host's continued projection creates RPC cards;
// a local timeout by itself never guesses that the Host accepted continuation.
func (s *Store) SyncProjectedQuestions(agentID string, questions, inbox json.RawMessage, sequences ...float64) {
	s.syncProjectedQuestions(agentID, questions, inbox, nil, nil, sequences...)
}

func (s *Store) SyncProjectedQuestionSnapshot(agentID string, questions, inbox json.RawMessage, questionsSeq, inboxSeq float64, observed map[string]uint64, reader QuestionQueueReader) {
	s.syncProjectedQuestions(agentID, questions, inbox, observed, reader, questionsSeq, inboxSeq)
}

func (s *Store) syncProjectedQuestions(agentID string, questions, inbox json.RawMessage, observed map[string]uint64, reader QuestionQueueReader, sequences ...float64) {
	if strings.TrimSpace(agentID) == "" {
		return
	}
	s.mu.Lock()
	p := s.questionAgentLocked(agentID)
	observedChanged := false
	if reader != nil {
		p.queueReader = reader
		if !maps.Equal(p.queueObserved, observed) {
			p.queueObserved = cloneQuestionQueueObservations(observed)
			observedChanged = true
		}
	}
	hasSeq := len(sequences) == 2
	questionsChanged := false
	if len(questions) != 0 && (!hasSeq || !p.questionsReady || sequences[0] >= p.questionsSeq) {
		if p.questionsReady && bytes.Equal(p.lastQuestionsRaw, questions) {
			if hasSeq && sequences[0] > p.questionsSeq {
				p.questionsSeq = sequences[0]
				questionsChanged = true
			}
		} else {
			s.projectedQuestionParseCount.Add(1)
			var face struct {
				Active  []projectedQuestion `json:"active"`
				Settled []struct {
					CallID string `json:"callId"`
				} `json:"settled"`
			}
			if json.Unmarshal(questions, &face) == nil && face.Active != nil {
				p.active, p.questionsReady = face.Active, true
				if hasSeq {
					p.questionsSeq = sequences[0]
				}
				p.lastQuestionsRaw = append(p.lastQuestionsRaw[:0], questions...)
				p.settled = make(map[string]bool, len(face.Settled))
				for _, row := range face.Settled {
					p.settled[row.CallID] = true
				}
				questionsChanged = true
			}
		}
	}
	inboxSeq := float64(0)
	if hasSeq {
		inboxSeq = sequences[1]
	}
	inboxChanged, inboxParsed := applyProjectedQuestionInbox(p, inbox, inboxSeq, hasSeq)
	if inboxParsed {
		s.projectedQuestionParseCount.Add(1)
	}
	pubVer := s.pub.Load()
	pubUpToDate := pubVer != nil && pubVer.Value.draftRev == s.draftRev
	if !questionsChanged && !inboxChanged && !observedChanged && p.reconciled && p.reconciledAtRev == s.reconcileRev && pubUpToDate {
		s.mu.Unlock()
		return
	}
	s.reconcileProjectedQuestionsLocked(agentID)
	p.reconciled = true
	p.reconciledAtRev = s.reconcileRev
	s.unlockPublish()
}

func cloneQuestionQueueObservations(in map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(in))
	for id, ordinal := range in {
		out[id] = ordinal
	}
	return out
}

func applyProjectedQuestionInbox(p *questionAgentProjection, inbox json.RawMessage, seq float64, hasSeq bool) (changed bool, parsed bool) {
	if len(inbox) != 0 && (!hasSeq || !p.inboxReady || seq >= p.inboxSeq) {
		if p.inboxReady && bytes.Equal(p.lastInboxRaw, inbox) {
			if hasSeq && seq > p.inboxSeq {
				p.inboxSeq = seq
				return true, false
			}
			return false, false
		}
		parsed = true
		var lanes map[string]json.RawMessage
		if json.Unmarshal(inbox, &lanes) == nil {
			queued := make(map[string]bool)
			valid, found := true, false
			for _, key := range []string{"next-step", "next-turn"} {
				raw, ok := lanes[key]
				if !ok {
					continue
				}
				found = true
				var rows []struct {
					Source struct {
						Kind   string `json:"kind"`
						CallID string `json:"callId"`
					} `json:"source"`
				}
				if json.Unmarshal(raw, &rows) != nil {
					valid = false
					break
				}
				for _, row := range rows {
					if row.Source.Kind == "user-question-reply" && row.Source.CallID != "" {
						queued[row.Source.CallID] = true
					}
				}
			}
			if valid && found {
				p.queued, p.inboxReady = queued, true
				if hasSeq {
					p.inboxSeq = seq
				}
				p.lastInboxRaw = append(p.lastInboxRaw[:0], inbox...)
				return true, parsed
			}
		}
	}
	return false, parsed
}

func (s *Store) reconcileProjectedQuestionsLocked(agentID string) {
	p := s.questionRecovery.agents[agentID]
	if p == nil || !p.questionsReady || !p.inboxReady {
		return
	}
	desired := make(map[string]projectedQuestion)
	active := make(map[string]bool)
	states := make(map[string]string)
	for _, row := range p.active {
		if row.CallID == "" {
			continue
		}
		active[row.CallID] = true
		states[row.CallID] = row.State
		id := questionCardID(agentID, row.CallID)
		if attempt, sending := s.questionRecovery.inFlight[id]; sending && (p.queued[row.CallID] || p.queueObserved[row.CallID] > attempt.queueBaseline) {
			attempt.queuedSeen = true
			s.questionRecovery.inFlight[id] = attempt
		}
		if submission, ok := p.submitted[row.CallID]; ok {
			submission.queuedSeen = submission.queuedSeen || p.queueObserved[row.CallID] > submission.queueBaseline
			if p.queued[row.CallID] {
				submission.queuedSeen = true
				p.submitted[row.CallID] = submission
			} else if submission.queuedSeen || (p.questionsSeq > submission.asOfSeq && p.inboxSeq > submission.asOfSeq) {
				delete(p.submitted, row.CallID)
				s.reconcileRev++
				if p.status != "" {
					p.status = ""
				}
				s.bumpDraftRevLocked()
			} // A discarded queued reply becomes answerable again.
		}
		_, submitted := p.submitted[row.CallID]
		if row.State == "continued" && len(row.Questions) > 0 && !p.queued[row.CallID] && !p.settled[row.CallID] && !p.answered[row.CallID] && !submitted {
			desired[row.CallID] = row
		}
	}
	for callID := range p.submitted {
		if !active[callID] || p.settled[callID] {
			delete(p.submitted, callID)
			s.reconcileRev++
			// The queued notice describes a reply that has not been admitted, so
			// it must not outlive the fence that made it true.
			if p.status == "queued" {
				p.status = ""
			}
			s.bumpDraftRevLocked()
		}
	}
	s.pruneQuestionDraftsLocked(agentID, active)
	// The Host projection, not the HTTP outcome receipt, owns foreground
	// completion. A continued call reuses its draft through the RPC channel;
	// a confirmed closed call removes it. An older empty baseline cannot
	// withdraw a live request that it has never observed.
	for _, pending := range append([]Pending(nil), s.pending...) {
		if pending.AgentID != agentID || pending.Event != EventUserQuestions || pending.Continued || pending.CallID == "" {
			continue
		}
		live := s.findPending(pending.EventID)
		if active[pending.CallID] {
			live.questionSeen = true
		}
		if states[pending.CallID] == "continued" || p.settled[pending.CallID] || live.questionSeen && !active[pending.CallID] {
			waiter := s.waiters[pending.EventID]
			delete(s.waiters, pending.EventID)
			s.markCancelledLocked(pending.EventID)
			s.dropPending(pending.EventID)
			if waiter != nil {
				select {
				case waiter <- dsh.EventResultOutcome{Kind: "next"}:
				default:
				}
			}
			s.persistQuestionDrafts()
		}
	}
	// Recovered rows may be withdrawn, but a live waterfall keeps its own lifecycle.
	for _, pending := range append([]Pending(nil), s.pending...) {
		if pending.AgentID == agentID && pending.Continued {
			if _, ok := desired[pending.CallID]; !ok {
				s.dropPending(pending.EventID)
			}
		}
	}
	for _, row := range p.active {
		if _, ok := desired[row.CallID]; !ok {
			continue
		}
		exists := false
		for _, pending := range s.pending {
			if pending.AgentID == agentID && pending.Event == EventUserQuestions && pending.CallID == row.CallID {
				exists = true
				break
			}
		}
		if exists {
			continue
		}
		req := userQuestionsRequest{CallID: row.CallID, Questions: row.Questions}
		id := questionCardID(agentID, row.CallID)
		draft := p.drafts[row.CallID]
		if draft == nil {
			draft = newDraftSession(req)
			s.restoreQuestionDraftLocked(agentID, row.CallID, draft)
			p.drafts[row.CallID] = draft
		}
		s.questionDrafts[id] = draft
		s.bumpDraftRevLocked()
		_, sending := s.questionRecovery.inFlight[id]
		s.pending = append(s.pending, Pending{EventID: id, Event: EventUserQuestions, AgentID: agentID, CallID: row.CallID, Title: questionCardTitle(req), Continued: true, Sending: sending})
	}
}

func (s *Store) rememberQuestionDraftLocked(eventID string) {
	pending := s.findPending(eventID)
	if pending == nil || pending.Event != EventUserQuestions || pending.CallID == "" {
		return
	}
	if draft := s.questionDrafts[eventID]; draft != nil {
		s.questionAgentLocked(pending.AgentID).drafts[pending.CallID] = draft
	}
}
func (s *Store) liveQuestionDraftLocked(agentID, callID string, req userQuestionsRequest) *draftSession {
	if callID == "" {
		return newDraftSession(req)
	}
	p := s.questionAgentLocked(agentID)
	id := questionCardID(agentID, callID)
	if recovered := s.findPending(id); recovered != nil && recovered.Continued {
		s.dropPending(id)
	}
	draft := p.drafts[callID]
	if draft == nil {
		draft = newDraftSession(req)
		s.restoreQuestionDraftLocked(agentID, callID, draft)
		p.drafts[callID] = draft
	}
	return draft
}
func (s *Store) resetQuestionRecoveryLocked() {
	s.retainQuestionDraftsLocked()
	hadState := len(s.questionHistory) > 0 || len(s.questionRecovery.agents) > 0
	s.questionHistory = nil
	for _, p := range append([]Pending(nil), s.pending...) {
		if p.Continued {
			s.dropPending(p.EventID)
		}
	}
	epoch := s.questionRecovery.epoch + 1
	s.questionRecovery = questionRecovery{epoch: epoch}
	s.reconcileRev++
	if hadState {
		s.bumpDraftRevLocked()
	}
}

func (s *Store) resolveContinuedQuestions(eventID string, answer userQuestionsAnswer) {
	s.mu.Lock()
	p := s.findPending(eventID)
	if p == nil || !p.Continued {
		s.unlockPublish()
		return
	}
	agentID, callID := p.AgentID, p.CallID
	s.unlockPublish()
	s.AnswerUserQuestionsRPC(context.Background(), agentID, callID, questionAnswerRPCPayload(answer))
}

func questionAnswerRPCPayload(answer userQuestionsAnswer) api.AskUserQuestionAnswer {
	out := api.AskUserQuestionAnswer{Answers: make([]questionAnswerItem, 0, len(answer.Answers))}
	for _, item := range answer.Answers {
		out.Answers = append(out.Answers, questionAnswerItem{Id: item.ID, Selected: item.Selected, Custom: item.Custom})
	}
	return out
}

// submitQuestionAnswer is exclusive with the live waterfall and preserves failed
// submissions for explicit retry. A delivery the Host reports is fenced
// immediately until inbox echo, including the reply it already holds queued.
func (s *Store) submitQuestionAnswer(ctx context.Context, agentID, callID string, answer api.AskUserQuestionAnswer) {
	s.submitQuestionAnswerBound(ctx, agentID, callID, answer, nil, nil)
}

func (s *Store) submitQuestionAnswerBound(ctx context.Context, agentID, callID string, answer api.AskUserQuestionAnswer, boundClient *dsh.Client, valid func() bool) {
	s.submitQuestionAnswerWithPlan(ctx, agentID, callID, answer, boundClient, valid, planAttemptNone)
}

func (s *Store) submitQuestionAnswerWithPlan(ctx context.Context, agentID, callID string, answer api.AskUserQuestionAnswer, boundClient *dsh.Client, valid func() bool, action planAttemptMode) {
	if valid != nil && !valid() {
		return
	}
	agentID, callID = strings.TrimSpace(agentID), strings.TrimSpace(callID)
	id := questionCardID(agentID, callID)
	s.mu.Lock()
	reader := s.questionAgentLocked(agentID).queueReader
	readerClient, readerEpoch := s.client, s.questionRecovery.epoch
	s.unlockPublish()
	var queueClient *dsh.Client
	var queueInbox json.RawMessage
	var queueSeq float64
	var queueObserved map[string]uint64
	if reader != nil {
		queueClient, queueInbox, queueSeq, queueObserved = reader(agentID)
	}
	s.mu.Lock()
	if reader != nil && (readerClient != s.client || readerEpoch != s.questionRecovery.epoch || queueClient != s.client) {
		s.unlockPublish()
		return
	}
	p := s.findPending(id)
	if ctx.Err() != nil || s.client == nil || (boundClient != nil && s.client != boundClient) || p == nil || !p.Continued || p.Sending {
		s.unlockPublish()
		return
	}
	projection := s.questionAgentLocked(agentID)
	if reader != nil {
		if _, parsed := applyProjectedQuestionInbox(projection, queueInbox, queueSeq, true); parsed {
			s.projectedQuestionParseCount.Add(1)
		}
		projection.queueObserved = cloneQuestionQueueObservations(queueObserved)
	}
	if projection.queued[callID] || projection.settled[callID] || projection.answered[callID] {
		s.unlockPublish()
		return
	}
	if _, submitted := projection.submitted[callID]; submitted {
		s.unlockPublish()
		return
	}
	if _, sending := s.questionRecovery.inFlight[id]; sending {
		s.unlockPublish()
		return
	}
	draft := s.questionDrafts[id]
	plan := draft != nil && draft.resolvedPlanReview() != nil
	switch {
	case plan && action == planAttemptRetry && p.Error != nil && p.planReply != nil:
		answer = *p.planReply
	case plan && action == planAttemptFresh && p.Error == nil && p.planReply == nil:
		p.planReply = &answer
	case !plan && action == planAttemptNone:
		// The usual late question path is unchanged.
	default:
		s.unlockPublish()
		return
	}
	s.questionRecovery.nextToken++
	token, epoch, client := s.questionRecovery.nextToken, s.questionRecovery.epoch, s.client
	asOfSeq := max(projection.questionsSeq, projection.inboxSeq)
	if s.questionRecovery.inFlight == nil {
		s.questionRecovery.inFlight = make(map[string]questionAnswerAttempt)
	}
	s.questionRecovery.inFlight[id] = questionAnswerAttempt{token: token, queueBaseline: projection.queueObserved[callID]}
	p.Sending, p.Error = true, nil
	if projection.status != "" {
		projection.status = ""
		s.bumpDraftRevLocked()
	}
	s.unlockPublish()
	s.fire()
	go func() {
		var accepted api.AnswerResult
		var err error
		if valid != nil && !valid() {
			err = fmt.Errorf("interaction authority expired")
		}
		if err == nil {
			err = client.Call(ctx, "userQuestions/answer", map[string]any{"agentId": agentID, "callId": callID, "answer": answer}, &accepted)
		}
		queued := dshErrorCode(err) == questionReplyQueuedCode
		if queued {
			err = nil
		}
		// A queue/discard pair may never have been painted. Read the current
		// producer inbox as well as its observations before interpreting this
		// receipt, so a still-queued answer is not mistaken for a discard.
		if reader != nil {
			queueClient, queueInbox, queueSeq, queueObserved = reader(agentID)
		}
		s.mu.Lock()
		attempt := s.questionRecovery.inFlight[id]
		if s.client != client || s.questionRecovery.epoch != epoch || attempt.token != token {
			// A superseded attempt must not leave the card claiming progress.
			// With no attempt left in flight nothing else can finish this send,
			// so report it instead of spinning; a newer attempt owns the flag.
			s.releaseStalledAnswerLocked(id)
			s.unlockPublish()
			s.fire()
			return
		}
		delete(s.questionRecovery.inFlight, id)
		p = s.findPending(id)
		projection = s.questionAgentLocked(agentID)
		if reader != nil {
			if queueClient != client {
				err = fmt.Errorf("question projection owner expired")
			} else {
				if _, parsed := applyProjectedQuestionInbox(projection, queueInbox, queueSeq, true); parsed {
					s.projectedQuestionParseCount.Add(1)
				}
				projection.queueObserved = cloneQuestionQueueObservations(queueObserved)
				attempt.queuedSeen = attempt.queuedSeen || queueObserved[callID] > attempt.queueBaseline
			}
		}
		if err != nil {
			if p != nil {
				p.Sending, p.Error = false, state.FaultOf(err)
			}
		} else if !accepted && !queued {
			// A negative RPC result is not an answered projection. Keep the
			// draft and visible failure until the Host's projection settles it.
			if p != nil {
				p.Sending, p.Error = false, state.FaultText("This question is no longer answerable")
				if plan {
					p.planReply = nil
					p.Error = state.FaultText(PlanReplyNoLongerAccepted)
				}
			}
		} else {
			// A queued echo can already have been discarded before this RPC
			// response arrives. Preserve the attempt's observed queue history,
			// so the late receipt cannot suppress the now-answerable call.
			projection.submitted[callID] = submittedQuestion{queuedSeen: attempt.queuedSeen || projection.queued[callID], asOfSeq: asOfSeq, queueBaseline: attempt.queueBaseline}
			s.reconcileRev++
			if queued {
				// The reply waits for the agent to admit it, so the notice may
				// not read as a confirmation that the agent has it.
				projection.status = "queued"
			} else {
				projection.status = "submitted"
			}
			s.bumpDraftRevLocked()
			s.dropPending(id)
			s.reconcileProjectedQuestionsLocked(agentID)
		}
		s.unlockPublish()
		s.fire()
	}()
}

// dshErrorCode names the Host's own failure code. Anything the transport
// itself synthesized carries none, which is what separates a Host refusal the
// caller can interpret from a channel that never reached it.
func dshErrorCode(err error) string {
	var hostErr *dsh.Error
	if errors.As(err, &hostErr) {
		return hostErr.Code
	}
	return ""
}
