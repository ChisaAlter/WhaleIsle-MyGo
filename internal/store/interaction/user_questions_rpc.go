package interaction

import (
	"context"
	"encoding/json"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// AttachClient binds an optional dsh client for userQuestions/* RPC (waterfall remains primary).
func (s *Store) AttachClient(client *dsh.Client, mux *dsh.Mux) {
	s.mu.Lock()
	if s.client != client || s.mux != mux {
		s.retireEventsDeliveryLocked(s.eventsDeliveryOwner)
	}
	if s.client != client {
		s.resetQuestionRecoveryLocked()
	}
	s.client = client
	s.mux = mux
	s.unlockPublish()
}

// AnswerUserQuestionsRPC submits a recovered continued question. Live requests
// retain their waterfall outcome contract and never send a duplicate RPC.
func (s *Store) AnswerUserQuestionsRPC(ctx context.Context, agentID, callID string, answer api.AskUserQuestionAnswer) {
	s.submitQuestionAnswer(ctx, agentID, callID, answer)
}

type questionDeadline struct {
	ctx                  context.Context
	client               *dsh.Client
	agentID, id, eventID string
	holding              bool
}

func (s *Store) questionDeadlineLocked(d *questionDeadline) *questionWaitState {
	ds := s.questionDrafts[d.eventID]
	if d.ctx.Err() != nil || s.client != d.client || ds == nil || ds.wait.host != d || ds.wait.held {
		return nil
	}
	return &ds.wait
}

func (s *Store) holdQuestionTimeoutLocked(d *questionDeadline) {
	if s.questionDeadlineLocked(d) == nil || d.client == nil || d.holding {
		return
	}
	d.holding = true
	go func() {
		ctx, cancel := context.WithTimeout(d.ctx, 10*time.Second)
		defer cancel()
		var held api.HoldTimeoutResult
		err := d.client.Call(ctx, "userQuestions/holdTimeout", map[string]string{"agentId": d.agentID, "id": d.id}, &held)
		s.mu.Lock()
		d.holding = false
		s.mu.Unlock()
		if err == nil && held {
			s.endQuestionTimeout(d)
		}
	}()
}

func (s *Store) endQuestionTimeout(d *questionDeadline) {
	s.mu.Lock()
	w := s.questionDeadlineLocked(d)
	if w == nil {
		s.mu.Unlock()
		return
	}
	w.active, w.held = false, true
	w.deadline = time.Time{}
	s.bumpDraftRevLocked()
	s.unlockPublish()
	s.fire()
}

func (s *Store) watchQuestionTimeout(mux *dsh.Mux, d *questionDeadline) {
	if mux == nil || mux.Dial(d.ctx) != nil {
		return
	}
	stream, err := mux.Open(d.ctx, "userQuestions/watchTimeout", map[string]any{"args": map[string]string{"agentId": d.agentID, "id": d.id}})
	if err != nil {
		return
	}
	defer stream.Cancel()
	for {
		raw, err := stream.Recv(d.ctx)
		if err != nil {
			return
		}
		var event struct {
			Held        bool   `json:"held"`
			RemainingMs *int64 `json:"remainingMs"`
		}
		if json.Unmarshal(raw, &event) != nil {
			return
		}
		if event.Held {
			s.endQuestionTimeout(d)
			return
		}
		if event.RemainingMs == nil || *event.RemainingMs < 0 || *event.RemainingMs > 2147483647 {
			return
		}
		s.mu.Lock()
		w := s.questionDeadlineLocked(d)
		if w == nil || w.active {
			s.mu.Unlock()
			return
		}
		w.active = true
		w.deadline = time.Now().Add(time.Duration(*event.RemainingMs) * time.Millisecond)
		deadline := w.deadline
		s.bumpDraftRevLocked()
		s.unlockPublish()
		s.fire()
		go s.repaintQuestionDeadline(d, deadline)
	}
}

func (s *Store) repaintQuestionDeadline(d *questionDeadline, deadline time.Time) {
	for delay := time.Until(deadline); delay > 0; delay = time.Until(deadline) {
		timer := time.NewTimer(min(delay, time.Second))
		select {
		case <-d.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			s.mu.Lock()
			active := s.questionDeadlineLocked(d) != nil
			s.mu.Unlock()
			if !active {
				return
			}
			s.fire()
		}
	}
}

// attachQuestionWait holds the timed Host claim until answer, cancellation, or timeout.
func (s *Store) attachQuestionWait(ctx context.Context, mux *dsh.Mux, agentID, callID, eventID string) {
	if mux == nil || callID == "" {
		return
	}
	go func() {
		if err := mux.Dial(ctx); err != nil {
			return
		}
		stream, err := mux.Open(ctx, "userQuestions/attachWait", map[string]any{"args": map[string]any{"agentId": agentID, "callId": callID}})
		if err != nil {
			return
		}
		defer stream.Cancel()
		raw, err := stream.Recv(ctx)
		if err != nil {
			return
		}
		var wait api.AttachWaitResult
		if json.Unmarshal(raw, &wait) != nil || wait.RemainingMs < 0 || wait.RemainingMs > 2147483647 {
			return
		}
		claimCtx, cancelClaim := context.WithCancel(ctx)
		defer cancelClaim()
		go s.runQuestionWait(claimCtx, agentID, callID, eventID, time.Duration(wait.RemainingMs)*time.Millisecond)
		// attachWait closes only after Host acceptance/withdrawal. Returning
		// the local waterfall answer must not dispose this foreground claim.
		// Observe the close while the countdown runs rather than leaving an
		// unread stream alive until a local timer happens to finish.
		for {
			if _, err := stream.Recv(ctx); err != nil {
				return
			}
		}
	}()
}
