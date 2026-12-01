package provideroauth

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"whaleisle/internal/dsh"
)

type rpcCaller interface {
	Call(context.Context, string, any, any) error
}

type rpcStream interface {
	Recv(context.Context) (json.RawMessage, error)
	Cancel()
}

// StreamOpener is the small mux surface authorization/start needs. Tests can
// fake it without standing up a websocket; production uses RPCHostMux.
type StreamOpener interface {
	Open(ctx context.Context, endpoint string, payload any) (rpcStream, error)
}

type muxDialer interface {
	Dial(context.Context) error
}

type muxAdapter struct{ mux *dsh.Mux }

func (a muxAdapter) Dial(ctx context.Context) error { return a.mux.Dial(ctx) }
func (a muxAdapter) Open(ctx context.Context, endpoint string, payload any) (rpcStream, error) {
	return a.mux.Open(ctx, endpoint, payload)
}

// RPCHostMux adapts the production shared mux to StreamOpener.
func RPCHostMux(mux *dsh.Mux) StreamOpener {
	if mux == nil {
		return nil
	}
	return muxAdapter{mux: mux}
}

// RPCHost calls the authorization and credential-record wire methods that are
// not present in the runtime-0.2.2-rc2 generated API. Payload decoding stops at
// this boundary; UI and controller code never consume raw RPC maps.
type RPCHost struct {
	client rpcCaller
	mux    StreamOpener
}

func NewRPCHost(client *dsh.Client, mux *dsh.Mux) *RPCHost {
	if client == nil {
		return &RPCHost{mux: RPCHostMux(mux)}
	}
	return &RPCHost{client: client, mux: RPCHostMux(mux)}
}

func NewRPCHostWithInterfaces(client rpcCaller, mux StreamOpener) *RPCHost {
	return &RPCHost{client: client, mux: mux}
}

func classifyRPCFailure(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var httpErr *dsh.HTTPError
	if errors.As(err, &httpErr) && httpErr.Status == 404 {
		return unavailableError(op, err)
	}
	code, message := "", err.Error()
	var rpcErr *dsh.Error
	if errors.As(err, &rpcErr) {
		code, message = rpcErr.Code, rpcErr.Message
	}
	var streamErr *dsh.StreamFailure
	if errors.As(err, &streamErr) {
		code, message = streamErr.Code, streamErr.Message
	}
	lower := strings.ToLower(message)
	if code == "gateway/method-unavailable" || code == "gateway/invocation-unavailable" ||
		strings.Contains(lower, "service is absent") || strings.Contains(lower, "no active remote method") {
		return unavailableError(op, err)
	}
	return hostError(op, code, message, err)
}

func (h *RPCHost) unary(ctx context.Context, method string, args any, out any) error {
	if h == nil || h.client == nil {
		return unavailableError(method, errors.New("host RPC client is not attached"))
	}
	if err := h.client.Call(ctx, method, args, out); err != nil {
		return classifyRPCFailure(method, err)
	}
	return nil
}

type wireFlow struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Methods []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	} `json:"methods"`
	InFlight bool `json:"inFlight"`
}

func (h *RPCHost) List(ctx context.Context) ([]Flow, error) {
	var raw []wireFlow
	if err := h.unary(ctx, "authorization/list", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	flows := make([]Flow, 0, len(raw))
	for _, item := range raw {
		flow := Flow{Key: Key(item.Key), Label: item.Label, InFlight: item.InFlight}
		for _, method := range item.Methods {
			flow.Methods = append(flow.Methods, Method{ID: method.ID, Label: method.Label})
		}
		flows = append(flows, flow)
	}
	return flows, nil
}

type wireNotice struct {
	Message string  `json:"message"`
	URL     *string `json:"url"`
	Code    *string `json:"code"`
}

type wirePromptOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type wirePrompt struct {
	Kind        string             `json:"kind"`
	Message     string             `json:"message"`
	Placeholder string             `json:"placeholder"`
	Options     []wirePromptOption `json:"options"`
}

type wireEvent struct {
	Type     string          `json:"type"`
	Notice   *wireNotice     `json:"notice"`
	PromptID string          `json:"promptId"`
	Prompt   json.RawMessage `json:"prompt"`
	Status   string          `json:"status"`
	Code     string          `json:"code"`
	Message  string          `json:"message"`
}

func decodeEvent(raw json.RawMessage) (Event, error) {
	var wire wireEvent
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Event{}, invalidWireError("authorization/start", "authorization event was not valid JSON")
	}
	switch wire.Type {
	case EventNotice:
		if wire.Notice == nil {
			return Event{}, invalidWireError("authorization/start", "authorization notice missing payload")
		}
		return Event{Kind: EventNotice, Notice: &Notice{Message: wire.Notice.Message, URL: wire.Notice.URL, Code: wire.Notice.Code}}, nil
	case EventPrompt:
		if wire.PromptID == "" || len(wire.Prompt) == 0 {
			return Event{}, invalidWireError("authorization/start", "authorization prompt missing payload")
		}
		var prompt wirePrompt
		if err := json.Unmarshal(wire.Prompt, &prompt); err != nil {
			return Event{}, invalidWireError("authorization/start", "authorization prompt payload was not valid JSON")
		}
		if prompt.Kind != "text" && prompt.Kind != "secret" && prompt.Kind != "select" || prompt.Message == "" {
			return Event{}, invalidWireError("authorization/start", "authorization prompt kind or message was invalid")
		}
		out := Prompt{ID: wire.PromptID, Kind: prompt.Kind, Message: prompt.Message, Placeholder: prompt.Placeholder}
		for _, option := range prompt.Options {
			out.Options = append(out.Options, PromptOption{ID: option.ID, Label: option.Label, Description: option.Description})
		}
		if prompt.Kind == "select" && len(out.Options) == 0 {
			return Event{}, invalidWireError("authorization/start", "authorization select prompt had no options")
		}
		return Event{Kind: EventPrompt, Prompt: &out}, nil
	case EventPromptWithdrawn:
		if wire.PromptID == "" {
			return Event{}, invalidWireError("authorization/start", "withdrawn authorization prompt missing id")
		}
		return Event{Kind: EventPromptWithdrawn, PromptID: wire.PromptID}, nil
	case EventDone:
		if wire.Status != StatusAuthorized && wire.Status != StatusCancelled {
			return Event{}, invalidWireError("authorization/start", "authorization settlement had an unknown status")
		}
		return Event{Kind: EventDone, Status: wire.Status}, nil
	case EventError:
		return Event{Kind: EventError, Code: wire.Code, Message: wire.Message}, nil
	default:
		return Event{}, invalidWireError("authorization/start", "authorization event type was unknown")
	}
}

func (h *RPCHost) Start(ctx context.Context, key Key, method string, emit func(Event)) error {
	if h == nil || h.mux == nil {
		return unavailableError("authorization/start", errors.New("host mux is not attached"))
	}
	if dialer, ok := h.mux.(muxDialer); ok {
		if err := dialer.Dial(ctx); err != nil {
			return classifyRPCFailure("authorization/start", err)
		}
	}
	stream, err := h.mux.Open(ctx, "authorization/start", map[string]any{"args": map[string]any{"key": string(key), "method": method}})
	if err != nil {
		return classifyRPCFailure("authorization/start", err)
	}
	defer stream.Cancel()
	for {
		raw, err := stream.Recv(ctx)
		if err != nil {
			if errors.Is(err, dsh.ErrStreamEnd) {
				return nil
			}
			return classifyRPCFailure("authorization/start", err)
		}
		event, decodeErr := decodeEvent(raw)
		if decodeErr != nil {
			return decodeErr
		}
		emit(event)
	}
}

func (h *RPCHost) Cancel(ctx context.Context, key Key) error {
	return h.unary(ctx, "authorization/cancel", map[string]any{"key": string(key)}, nil)
}

func (h *RPCHost) RespondPrompt(ctx context.Context, promptID string, answer *string) error {
	return h.unary(ctx, "authorization/respondPrompt", map[string]any{"promptId": promptID, "answer": answer}, nil)
}

func (h *RPCHost) DescribeRecords(ctx context.Context, keys []Key) (map[Key]Record, error) {
	wireKeys := make([]string, 0, len(keys))
	for _, key := range keys {
		wireKeys = append(wireKeys, string(key))
	}
	var raw map[string]struct {
		Configured bool   `json:"configured"`
		Kind       string `json:"kind"`
		Writable   bool   `json:"writable"`
	}
	if err := h.unary(ctx, "credentials/describeRecords", map[string]any{"keys": wireKeys}, &raw); err != nil {
		return nil, err
	}
	out := make(map[Key]Record, len(raw))
	for key, record := range raw {
		out[Key(key)] = Record{Configured: record.Configured, Writable: record.Writable}
	}
	return out, nil
}

func (h *RPCHost) DeleteRecord(ctx context.Context, key Key) error {
	return h.unary(ctx, "credentials/deleteRecord", map[string]any{"key": string(key)}, nil)
}
