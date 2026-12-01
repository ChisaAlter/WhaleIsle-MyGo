package provideroauth

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"whaleisle/internal/dsh"
)

type recordingCaller struct {
	calls   []string
	args    []map[string]any
	values  map[string]any
	err     error
	errOnce bool
}

func (c *recordingCaller) Call(ctx context.Context, method string, args, out any) error {
	c.calls = append(c.calls, method)
	if m, ok := args.(map[string]any); ok {
		c.args = append(c.args, m)
	} else {
		c.args = append(c.args, nil)
	}
	if c.err != nil {
		return c.err
	}
	if out != nil {
		value := c.values[method]
		b, _ := json.Marshal(value)
		return json.Unmarshal(b, out)
	}
	return nil
}

type fakeRPCStream struct {
	items     []json.RawMessage
	err       error
	cancelled bool
}

func (s *fakeRPCStream) Recv(context.Context) (json.RawMessage, error) {
	if len(s.items) == 0 {
		if s.err != nil {
			return nil, s.err
		}
		return nil, dsh.ErrStreamEnd
	}
	item := s.items[0]
	s.items = s.items[1:]
	return item, nil
}
func (s *fakeRPCStream) Cancel() { s.cancelled = true }

type fakeStreamOpener struct {
	stream   *fakeRPCStream
	endpoint string
	payload  map[string]any
	err      error
}

func (o *fakeStreamOpener) Open(ctx context.Context, endpoint string, payload any) (rpcStream, error) {
	o.endpoint = endpoint
	o.payload, _ = payload.(map[string]any)
	if o.err != nil {
		return nil, o.err
	}
	return o.stream, nil
}

func TestRPCHostUnaryPayloadsAndUnavailableClassification(t *testing.T) {
	caller := &recordingCaller{values: map[string]any{
		"authorization/list":          []any{map[string]any{"key": "llm-pi-ai/openai-codex", "label": "ChatGPT", "methods": []any{map[string]any{"id": "oauth", "label": "ChatGPT"}}, "inFlight": false}},
		"credentials/describeRecords": map[string]any{"llm-pi-ai/openai-codex": map[string]any{"configured": true, "kind": "oauth", "writable": true}},
	}}
	host := NewRPCHostWithInterfaces(caller, nil)
	flows, err := host.List(context.Background())
	if err != nil || len(flows) != 1 || flows[0].Key != CredentialKey("openai-codex") || flows[0].Methods[0].ID != "oauth" {
		t.Fatalf("list decode wrong: %+v %v", flows, err)
	}
	records, err := host.DescribeRecords(context.Background(), []Key{CredentialKey("openai-codex")})
	if err != nil || !records[CredentialKey("openai-codex")].Configured || !records[CredentialKey("openai-codex")].Writable {
		t.Fatalf("record decode wrong: %+v %v", records, err)
	}
	answer := "redirect"
	if err := host.RespondPrompt(context.Background(), "p1", &answer); err != nil {
		t.Fatal(err)
	}
	if err := host.Cancel(context.Background(), CredentialKey("openai-codex")); err != nil {
		t.Fatal(err)
	}
	if err := host.DeleteRecord(context.Background(), CredentialKey("openai-codex")); err != nil {
		t.Fatal(err)
	}
	want := []string{"authorization/list", "credentials/describeRecords", "authorization/respondPrompt", "authorization/cancel", "credentials/deleteRecord"}
	if !reflect.DeepEqual(caller.calls, want) {
		t.Fatalf("calls %v", caller.calls)
	}
	if !reflect.DeepEqual(caller.args[1], map[string]any{"keys": []string{"llm-pi-ai/openai-codex"}}) {
		t.Fatalf("describe args %#v", caller.args[1])
	}
	if !reflect.DeepEqual(caller.args[2], map[string]any{"promptId": "p1", "answer": &answer}) {
		t.Fatalf("respond args %#v", caller.args[2])
	}

	caller.err = &dsh.Error{Code: "gateway/method-unavailable", Message: "No active Remote method"}
	_, err = host.List(context.Background())
	if !errors.Is(err, ErrAuthorizationUnavailable) {
		t.Fatalf("method-unavailable was not typed unavailable: %v", err)
	}
	caller.err = &dsh.HTTPError{Op: "authorization/list", Status: 404}
	_, err = host.List(context.Background())
	if !errors.Is(err, ErrAuthorizationUnavailable) {
		t.Fatalf("missing route was not typed unavailable: %v", err)
	}
}

func TestRPCHostStartStreamPayloadAndEventDecode(t *testing.T) {
	items := []json.RawMessage{
		json.RawMessage(`{"type":"notice","notice":{"message":"Finish sign-in","url":"https://auth.openai.com/a","code":"ABC-DEF"}}`),
		json.RawMessage(`{"type":"prompt","promptId":"p1","prompt":{"kind":"select","message":"Choose","options":[{"id":"team","label":"Team","description":"Workspace"}]}}`),
		json.RawMessage(`{"type":"prompt-withdrawn","promptId":"p1"}`),
		json.RawMessage(`{"type":"done","status":"authorized"}`),
	}
	stream := &fakeRPCStream{items: items}
	opener := &fakeStreamOpener{stream: stream}
	host := NewRPCHostWithInterfaces(&recordingCaller{}, opener)
	var events []Event
	err := host.Start(context.Background(), CredentialKey("openai-codex"), "oauth", func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatal(err)
	}
	if opener.endpoint != "authorization/start" || !reflect.DeepEqual(opener.payload, map[string]any{"args": map[string]any{"key": "llm-pi-ai/openai-codex", "method": "oauth"}}) {
		t.Fatalf("stream open wrong: %s %#v", opener.endpoint, opener.payload)
	}
	if len(events) != 4 || events[0].Notice == nil || *events[0].Notice.URL != "https://auth.openai.com/a" || events[1].Prompt == nil || events[1].Prompt.Options[0].ID != "team" || events[2].PromptID != "p1" || events[3].Status != StatusAuthorized {
		t.Fatalf("events decoded wrong: %+v", events)
	}
	if !stream.cancelled {
		t.Fatal("stream was not cancelled at end")
	}
}

func TestRPCHostRejectsMalformedTerminalAndClassifiesStreamFailure(t *testing.T) {
	opener := &fakeStreamOpener{stream: &fakeRPCStream{items: []json.RawMessage{json.RawMessage(`{"type":"done","status":"opened"}`)}}}
	host := NewRPCHostWithInterfaces(&recordingCaller{}, opener)
	err := host.Start(context.Background(), CredentialKey("openai"), "oauth", func(Event) {})
	var wire *Error
	if !errors.As(err, &wire) || wire.Kind != ErrorInvalidWire {
		t.Fatalf("unknown terminal was not rejected at the seam: %v", err)
	}
	opener.err = &dsh.StreamFailure{Code: "gateway/invocation-unavailable", Message: "authorization service is absent"}
	err = host.Start(context.Background(), CredentialKey("openai"), "oauth", func(Event) {})
	if !errors.Is(err, ErrAuthorizationUnavailable) {
		t.Fatalf("absent stream service was not unavailable: %v", err)
	}
}
