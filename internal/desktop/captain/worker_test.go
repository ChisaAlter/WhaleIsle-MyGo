package captain

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"whaleisle/internal/dsh"
)

// fakeWorkerHost is a scriptable dsh Host fake: HTTP JSON-RPC plus the mux
// websocket. It records whether a prompt was ever sent so the observe-only
// recovery rule is directly assertable.
type fakeWorkerHost struct {
	t      *testing.T
	mu     sync.Mutex
	server *httptest.Server

	projectionsMissing bool
	sessionRunning     bool
	prompts            int
	createdCwd         string
	renamed            string
	streamEvents       []map[string]any
	promptText         string
	onPrompt           func()
	rpcLog             []string
	catalogOptions     []map[string]any
	permissionFail     bool
	snapshotEvents     []map[string]any
}

func newFakeWorkerHost(t *testing.T) *fakeWorkerHost {
	t.Helper()
	f := &fakeWorkerHost{t: t, projectionsMissing: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		f.handleRPC(w, r)
	})
	mux.HandleFunc(dsh.MuxPath, func(w http.ResponseWriter, r *http.Request) {
		f.handleMux(w, r)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeWorkerHost) client() *dsh.Client {
	return &dsh.Client{Endpoint: dsh.Endpoint{Origin: f.server.URL, Cookie: "dsh-auth-x=ok"}}
}

func (f *fakeWorkerHost) handleRPC(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	reply := func(value any) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  body["rpcId"],
			"result": map[string]any{"ok": true, "value": value},
		})
	}
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	f.mu.Lock()
	defer f.mu.Unlock()
	if method != "session/projections" && method != "session/list" {
		f.rpcLog = append(f.rpcLog, method)
	}
	switch method {
	case "permissionPresets/catalog":
		options := f.catalogOptions
		if options == nil {
			options = []map[string]any{{"value": "workspace-write", "name": "Workspace write"}}
		}
		reply(map[string]any{"options": options})
	case "commands/execute":
		cmdPayload, _ := body["payload"].(map[string]any)
		cmdArgs, _ := cmdPayload["args"].(map[string]any)
		line, _ := cmdArgs["line"].(string)
		f.rpcLog = append(f.rpcLog, "cmd:"+line)
		outcome := map[string]any{"kind": "success"}
		if f.permissionFail {
			outcome = map[string]any{"kind": "error", "text": "denied"}
		}
		reply(map[string]any{"commandId": "permission", "result": outcome})
	case "session/projections":
		if f.projectionsMissing {
			reply(nil)
		} else {
			reply(map[string]any{"kind": "sequenced", "asOfSeq": float64(1), "values": map[string]any{"meta": map[string]any{"sessionId": "ws-x"}}})
		}
	case "session/create":
		payload, _ := body["payload"].(map[string]any)
		args, _ := payload["args"].(map[string]any)
		req, _ := args["request"].(map[string]any)
		f.createdCwd, _ = req["cwd"].(string)
		reply(map[string]any{"sessionId": req["sessionId"]})
	case "session/rename":
		payload, _ := body["payload"].(map[string]any)
		args, _ := payload["args"].(map[string]any)
		req, _ := args["request"].(map[string]any)
		f.renamed, _ = req["title"].(string)
		reply(map[string]any{"ok": true})
	case "session/prompt":
		f.prompts++
		payload, _ := body["payload"].(map[string]any)
		args, _ := payload["args"].(map[string]any)
		req, _ := args["request"].(map[string]any)
		if content, ok := req["content"].([]any); ok {
			for _, raw := range content {
				if encoded, err := json.Marshal(raw); err == nil {
					var part struct {
						Type string `json:"type"`
						Text string `json:"text"`
					}
					if json.Unmarshal(encoded, &part) == nil && part.Type == "text" {
						f.promptText = part.Text
					}
				}
			}
		}
		hook := f.onPrompt
		reply(map[string]any{"accepted": true})
		if hook != nil {
			hook()
		}
	case "session/list":
		reply(map[string]any{"items": []any{map[string]any{"sessionId": "ws-x", "running": f.sessionRunning}}})
	default:
		f.t.Errorf("unexpected rpc %s", method)
		reply(map[string]any{})
	}
}

func (f *fakeWorkerHost) handleMux(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	var open dsh.ClientFrame
	if err := wsjson.Read(r.Context(), c, &open); err != nil {
		return
	}
	write := func(value any) {
		raw, _ := json.Marshal(value)
		_ = wsjson.Write(r.Context(), c, dsh.ServerFrame{Type: dsh.FrameItem, StreamID: open.StreamID, Value: raw})
	}
	f.mu.Lock()
	snapshotEvents := append([]map[string]any(nil), f.snapshotEvents...)
	streamEvents := append([]map[string]any(nil), f.streamEvents...)
	f.mu.Unlock()
	records := []any{}
	for _, event := range snapshotEvents {
		records = append(records, map[string]any{"type": "event", "event": event})
	}
	write(map[string]any{"type": "snapshot", "cursor": float64(len(records)), "hasMore": false, "records": records})
	for _, event := range streamEvents {
		write(map[string]any{"type": "event", "event": event})
	}
	// Keep the socket open briefly so the client consumes the frames.
	time.Sleep(150 * time.Millisecond)
	_ = wsjson.Write(r.Context(), c, dsh.ServerFrame{Type: dsh.FrameEnd, StreamID: open.StreamID})
}

func turnEvents(requestID string, reply string) []map[string]any {
	return []map[string]any{
		{"type": "turn/start", "data": map[string]any{"turn": float64(1)}},
		{"type": "user/message", "data": map[string]any{"source": map[string]any{"rpcId": requestID}, "turn": float64(1)}},
		{"type": "assistant/message", "data": map[string]any{
			"turn": float64(1),
			"message": map[string]any{
				"role":    "assistant",
				"content": []any{map[string]any{"type": "text", "text": reply}},
			},
		}},
		{"type": "turn/end", "data": map[string]any{"turn": float64(1), "reason": map[string]any{"kind": "completed"}}},
	}
}

func TestWorkerRunHappyPathCreatesSessionOnce(t *testing.T) {
	fake := newFakeWorkerHost(t)
	fake.streamEvents = turnEvents("wd-1/turn/1", "all done")
	host := WorkerHost{Client: fake.client()}
	out, err := host.Run(context.Background(), WorkerTurn{
		SessionID: "ws-x", RequestID: "wd-1/turn/1",
		Cwd: "/tmp/repo", Title: "fix flake", Prompt: "do it",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Succeeded || out.Summary != "all done" {
		t.Fatalf("outcome: %+v", out)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.prompts != 1 {
		t.Fatalf("prompts sent: %d", fake.prompts)
	}
	if fake.createdCwd != "/tmp/repo" {
		t.Fatalf("session cwd %q", fake.createdCwd)
	}
	if fake.renamed != "Worker · fix flake" {
		t.Fatalf("rename %q", fake.renamed)
	}
}

func TestWorkerRunFailedTurnReportsError(t *testing.T) {
	fake := newFakeWorkerHost(t)
	events := turnEvents("wd-1/turn/1", "partial")
	events[3] = map[string]any{"type": "turn/end", "data": map[string]any{
		"turn": float64(1), "reason": map[string]any{"kind": "error", "message": "model exploded"},
	}}
	fake.streamEvents = events
	host := WorkerHost{Client: fake.client()}
	out, err := host.Run(context.Background(), WorkerTurn{
		SessionID: "ws-x", RequestID: "wd-1/turn/1", Cwd: "/tmp/repo", Title: "t", Prompt: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Succeeded {
		t.Fatal("failed turn must not succeed")
	}
	if !strings.Contains(out.Error, "model exploded") {
		t.Fatalf("error detail: %q", out.Error)
	}
	if out.Summary != "partial" {
		t.Fatalf("partial summary retained: %q", out.Summary)
	}
}

func TestWorkerRecoveryObservesWithoutResend(t *testing.T) {
	fake := newFakeWorkerHost(t)
	// The session already exists and its completed turn is in history:
	// recovery must observe it and never prompt again.
	fake.projectionsMissing = false
	fake.snapshotEvents = turnEvents("wd-1/turn/1", "finished earlier")
	host := WorkerHost{Client: fake.client()}
	out, err := host.Run(context.Background(), WorkerTurn{
		SessionID: "ws-x", RequestID: "wd-1/turn/1", Cwd: "/tmp/repo", Title: "t", Prompt: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Succeeded {
		t.Fatalf("recovery outcome: %+v", out)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.prompts != 0 {
		t.Fatalf("recovery must not resend: %d prompts", fake.prompts)
	}
	if fake.createdCwd != "" {
		t.Fatal("recovery must not recreate the session")
	}
}

func TestWorkerRecoveryIdleSessionIsInterrupted(t *testing.T) {
	fake := newFakeWorkerHost(t)
	fake.projectionsMissing = false
	fake.sessionRunning = false
	// History carries neither our prompt nor any turn end.
	host := WorkerHost{Client: fake.client()}
	out, err := host.Run(context.Background(), WorkerTurn{
		SessionID: "ws-x", RequestID: "wd-1/turn/1", Cwd: "/tmp/repo", Title: "t", Prompt: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Interrupted {
		t.Fatalf("idle session without result must interrupt: %+v", out)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.prompts != 0 {
		t.Fatalf("interrupted recovery must not resend: %d prompts", fake.prompts)
	}
}

func (f *fakeWorkerHost) lastPrompt() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.promptText
}

func (f *fakeWorkerHost) rpcSequence() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rpcLog...)
}
