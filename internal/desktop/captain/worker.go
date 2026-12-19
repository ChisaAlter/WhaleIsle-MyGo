package captain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/dsh/events"
)

// WorkerHost runs one execution's worker turn against the connected Host.
// The lifecycle mirrors proactive's Host.Run durable-identity rules — the
// session id is chosen and journaled before any Host request, and an
// existing session is observed, never re-prompted — simplified by the fact
// that worker sessions are dedicated: one execution owns the whole session,
// so the first completed turn after submission is the outcome.
type WorkerHost struct{ Client *dsh.Client }

// WorkerTurn is one run's input.
type WorkerTurn struct {
	SessionID string
	RequestID string
	Cwd       string
	Title     string
	Prompt    string
	// RecordPreset, when non-nil, receives the access mode applied to the
	// fresh worker session ("workspace-write" or "default" plus the reason
	// a narrowing was impossible). It fires synchronously before the prompt
	// is submitted and only on the create path — recovery never re-applies
	// or re-records.
	RecordPreset func(preset, note string)
}

// WorkerOutcome is the observed end of the worker turn.
type WorkerOutcome struct {
	Succeeded bool
	Summary   string
	Error     string
	// Interrupted means the session went idle without completing the turn;
	// the caller must settle without resending.
	Interrupted bool
}

// Run creates or attaches the durable worker session, submits the prompt at
// most once, and follows the session until the turn ends.
func (h WorkerHost) Run(ctx context.Context, in WorkerTurn) (WorkerOutcome, error) {
	if h.Client == nil {
		return WorkerOutcome{}, errors.New("worker Host is unavailable")
	}
	if in.SessionID == "" || in.RequestID == "" {
		return WorkerOutcome{}, errors.New("worker session and request identity are required")
	}
	var projections api.SessionProjectionsValue
	err := h.Client.Call(ctx, "session/projections", map[string]any{"request": map[string]any{"sessionId": in.SessionID}}, &projections)
	missing := err == nil && len(projections.Values) == 0
	if err != nil {
		var remote *dsh.Error
		if !errors.As(err, &remote) || remote.Code != "session/not-found" {
			return WorkerOutcome{}, err
		}
		missing = true
	}
	promptNeeded := false
	if missing {
		cwd := in.Cwd
		request := api.SessionCreateRequest{SessionId: &in.SessionID, Cwd: &cwd}
		var created api.SessionCreateValue
		if err := h.Client.Call(ctx, "session/create", map[string]any{"request": request}, &created); err != nil {
			return WorkerOutcome{}, err
		}
		if created.SessionId != in.SessionID {
			return WorkerOutcome{}, errors.New("Host did not preserve worker Session identity")
		}
		var renamed api.SessionRenameValue
		if err := h.Client.Call(ctx, "session/rename", map[string]any{"request": map[string]string{"sessionId": in.SessionID, "title": "Worker · " + in.Title}}, &renamed); err != nil {
			return WorkerOutcome{}, err
		}
		preset, note := ApplyWorkerPermissionPreset(ctx, h.Client, in.SessionID)
		if in.RecordPreset != nil {
			in.RecordPreset(preset, note)
		}
		promptNeeded = true
	}

	mux := &dsh.Mux{Endpoint: h.Client.Endpoint, HTTP: h.Client.HTTP}
	defer mux.Close()
	if err := mux.Dial(ctx); err != nil {
		return WorkerOutcome{}, err
	}
	address, _ := json.Marshal(map[string]string{"kind": "session", "sessionId": in.SessionID})
	maxMessages := float64(500)
	stream, err := mux.Open(ctx, "session/follow", map[string]any{"args": map[string]any{"request": api.SessionFollowRequest{Address: address, MaxMessages: &maxMessages, TurnWindow: &api.SessionPageRequestTurnWindow{MinMessages: 50, MinTurns: 2}}}})
	if err != nil {
		return WorkerOutcome{}, err
	}
	defer stream.Cancel()
	raw, err := stream.Recv(ctx)
	if err != nil {
		return WorkerOutcome{}, err
	}
	var snapshot struct {
		Type    string `json:"type"`
		Records []struct {
			Type  string          `json:"type"`
			Event json.RawMessage `json:"event"`
		} `json:"records"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.Type != "snapshot" {
		return WorkerOutcome{}, fmt.Errorf("worker history did not return an opening snapshot")
	}
	observed := workerObservation{requestID: in.RequestID}
	for _, r := range snapshot.Records {
		if r.Type == "event" {
			observed.apply(r.Event)
		}
	}
	if observed.done {
		return observed.outcome(), nil
	}
	// Recovery path: the session exists with our prompt already submitted.
	// Never resend — an idle session without the completed turn is an
	// interrupted execution, per the observe-only rule.
	if !promptNeeded && !observed.done {
		var list api.SessionListValue
		if err := h.Client.Call(ctx, "session/list", map[string]any{"_request": api.SessionListRequest{}}, &list); err != nil {
			return WorkerOutcome{}, err
		}
		running := false
		for _, item := range list.Items {
			if item.SessionId == in.SessionID {
				running = item.Running
			}
		}
		if !running && !observed.found {
			return WorkerOutcome{
				Interrupted: true,
				Error:       "The worker Session is idle without a completed turn for this execution. The prompt was not resent.",
			}, nil
		}
	}
	if promptNeeded {
		part, _ := json.Marshal(map[string]string{"type": "text", "text": in.Prompt})
		var accepted api.SessionPromptValue
		request := api.SessionPromptRequest{SessionId: in.SessionID, RequestId: in.RequestID, Mode: "queue", Content: []json.RawMessage{part}}
		if err := h.Client.Call(ctx, "session/prompt", map[string]any{"request": request}, &accepted); err != nil {
			return WorkerOutcome{}, err
		}
		if !accepted.Accepted {
			return WorkerOutcome{}, errors.New("worker prompt was not accepted")
		}
	}
	for {
		raw, err := stream.Recv(ctx)
		if err != nil {
			return WorkerOutcome{}, err
		}
		var frame struct {
			Type  string          `json:"type"`
			Event json.RawMessage `json:"event"`
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			return WorkerOutcome{}, err
		}
		if frame.Type == "event" {
			observed.apply(frame.Event)
		}
		if observed.done {
			return observed.outcome(), nil
		}
	}
}

// StopWorker mirrors proactive Host.Stop.
func (h WorkerHost) StopWorker(ctx context.Context, sessionID string) error {
	var result api.SessionCancelValue
	if err := h.Client.Call(ctx, "session/cancel", map[string]any{"request": api.SessionCancelRequest{SessionId: sessionID}}, &result); err != nil {
		return err
	}
	if !result.Accepted {
		return errors.New("Host did not accept worker cancellation")
	}
	return nil
}

// workerObservation tracks the worker turn. The session is dedicated to one
// execution, so the first turn/end after the prompt belongs to it; the
// rpcId match pins the turn when the submit echo is visible.
type workerObservation struct {
	requestID         string
	currentTurn, turn float64
	found, done       bool
	reason, detail    string
	summary           []string
}

func (o *workerObservation) apply(raw json.RawMessage) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return
	}
	switch head.Type {
	case "turn/start":
		var e events.TurnStart
		if json.Unmarshal(raw, &e) == nil {
			o.currentTurn = e.Data.Turn
		}
	case "user/message":
		var e events.UserMessage
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		var source struct {
			RPCID string `json:"rpcId"`
		}
		if json.Unmarshal(e.Data.Source, &source) == nil && source.RPCID == o.requestID {
			o.found = true
			o.turn = o.currentTurn
		}
	case "assistant/message":
		var e events.AssistantMessage
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		if o.found && e.Data.Turn != o.turn {
			return
		}
		for _, part := range e.Data.Message.Content {
			var text struct{ Type, Text string }
			if json.Unmarshal(part, &text) == nil && text.Type == "text" && text.Text != "" {
				o.summary = append(o.summary, text.Text)
			}
		}
	case "turn/end":
		var e events.TurnEnd
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		if o.found && e.Data.Turn != o.turn {
			return
		}
		var reason struct{ Kind, Message string }
		_ = json.Unmarshal(e.Data.Reason, &reason)
		o.done, o.reason, o.detail = true, reason.Kind, reason.Message
		if o.detail == "" && reason.Kind != "completed" {
			o.detail = string(e.Data.Reason)
		}
	}
}

func (o workerObservation) outcome() WorkerOutcome {
	summary := strings.Join(o.summary, "\n\n")
	if o.reason == "completed" {
		return WorkerOutcome{Succeeded: true, Summary: summary}
	}
	return WorkerOutcome{Summary: summary, Error: o.detail}
}
