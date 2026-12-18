package bots

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/dsh"
	dshapi "whaleisle/internal/dsh/api"
)

// fakeBotHost is the minimal Host wire double for session lifecycle tests:
// a session registry in memory behind the real RPC envelope.
type fakeBotHost struct {
	mu       sync.Mutex
	server   *httptest.Server
	sessions map[string]map[string]any
	rpcLog   []string
	creates  []map[string]any
}

func newFakeBotHost(t *testing.T) *fakeBotHost {
	t.Helper()
	f := &fakeBotHost{sessions: map[string]map[string]any{}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		f.mu.Lock()
		defer f.mu.Unlock()
		reply := func(value any) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":   "server-response",
				"rpcId":  body["rpcId"],
				"result": map[string]any{"ok": true, "value": value},
			})
		}
		payload, _ := body["payload"].(map[string]any)
		args, _ := payload["args"].(map[string]any)
		req, _ := args["request"].(map[string]any)
		f.rpcLog = append(f.rpcLog, method)
		switch method {
		case "session/list":
			items := []map[string]any{}
			for _, row := range f.sessions {
				out := map[string]any{"sessionId": row["sessionId"]}
				if cwd, ok := row["cwd"]; ok {
					out["cwd"] = cwd
				}
				if pres, ok := row["presentation"]; ok {
					out["projections"] = map[string]any{"values": map[string]any{"sessionListMetadata": map[string]any{"presentation": pres}}}
				}
				items = append(items, out)
			}
			reply(map[string]any{"items": items})
		case "session/create":
			f.creates = append(f.creates, req)
			id, _ := req["sessionId"].(string)
			row := map[string]any{"sessionId": id}
			if cwd, ok := req["cwd"].(string); ok {
				row["cwd"] = cwd
			}
			if pres, ok := req["presentation"].(map[string]any); ok {
				row["presentation"] = pres
			}
			f.sessions[id] = row
			reply(map[string]any{"sessionId": id})
		case "session/setPresentation":
			id, _ := req["sessionId"].(string)
			if row, ok := f.sessions[id]; ok {
				row["presentation"] = req["presentation"]
			}
			reply(map[string]any{"sessionId": id})
		default:
			reply(map[string]any{})
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeBotHost) client() *dsh.Client {
	return &dsh.Client{Endpoint: dsh.Endpoint{Origin: f.server.URL, Cookie: "dsh-auth-x=ok"}}
}

func backendWithHost(t *testing.T) (*Backend, *fakeBotHost) {
	t.Helper()
	service, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := newFakeBotHost(t)
	backend := NewBackend(service)
	backend.HostClient = func() *dsh.Client { return host.client() }
	backend.MemoryHome = func() string { return t.TempDir() }
	return backend, host
}

func TestBackendCreateBotCreatesManagedSession(t *testing.T) {
	backend, host := backendWithHost(t)
	result, err := backend.DshbotCreateBot(t.Context(), dshapi.DshbotBotCreateCommand{
		ID:        "bot-a",
		SessionID: "session-bot-a",
		Draft: dshapi.DshbotBotDraft{
			Name:       "Alpha",
			ScratchCwd: "C:/scratch",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Attempted {
		t.Fatal("create must be attempted")
	}
	// Exactly one create with the fixed session identity and the managed
	// presentation owner prefix the UI is keyed on.
	if len(host.creates) != 1 {
		t.Fatalf("creates = %v", host.creates)
	}
	create := host.creates[0]
	if create["sessionId"] != "session-bot-a" {
		t.Fatalf("create = %v", create)
	}
	pres, _ := create["presentation"].(map[string]any)
	if pres["owner"] != "dshbot:bot-a" {
		t.Fatalf("presentation owner = %v", pres)
	}
	if pres["composer"] != "managed" {
		t.Fatalf("composer = %v", pres)
	}
	// Catalog view carries the bot.
	if !strings.Contains(mustJSON(t, result.Catalog), "bot-a") {
		t.Fatalf("catalog = %v", result.Catalog)
	}
}

func TestBackendCreateRollsBackWhenSessionFails(t *testing.T) {
	service, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend := NewBackend(service)
	backend.MemoryHome = func() string { return t.TempDir() }
	// No host client: creation must roll the profile back.
	backend.HostClient = func() *dsh.Client { return nil }
	_, err = backend.DshbotCreateBot(t.Context(), dshapi.DshbotBotCreateCommand{
		ID: "bot-a", SessionID: "session-bot-a",
		Draft: dshapi.DshbotBotDraft{Name: "Alpha", ScratchCwd: "C:/scratch"},
	})
	if err == nil {
		t.Fatal("host-less creation must fail")
	}
	if _, ok := service.Item("bot-a"); ok {
		t.Fatal("rolled-back creation must not keep the profile")
	}
}

func TestEnsureProfileSessionRebindValidatesCwd(t *testing.T) {
	_, host := backendWithHost(t)
	item := Item{ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a"}
	cwd := "C:/scratch"
	host.sessions["session-bot-a"] = map[string]any{"sessionId": "session-bot-a", "cwd": cwd}
	created, err := EnsureProfileSession(t.Context(), host.client(), &item, cwd, nil)
	if err != nil || created {
		t.Fatalf("rebind created=%v err=%v", created, err)
	}
	// Mismatched cwd refuses, never replaces.
	host.sessions["session-bot-a"] = map[string]any{"sessionId": "session-bot-a", "cwd": "C:/other"}
	if _, err := EnsureProfileSession(t.Context(), host.client(), &item, cwd, nil); err == nil {
		t.Fatal("cwd mismatch must refuse the rebind")
	}
}

func TestReconcileManagedSessionsRepairsPresentation(t *testing.T) {
	host := newFakeBotHost(t)
	host.sessions["session-bot-a"] = map[string]any{
		"sessionId":    "session-bot-a",
		"presentation": map[string]any{"owner": "wrong", "title": "wrong"},
	}
	items := []Item{{ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a"}}
	report := ReconcileManagedSessions(t.Context(), host.client(), items)
	if report.Applied != 1 {
		t.Fatalf("report = %+v", report)
	}
	row := host.sessions["session-bot-a"]
	pres, _ := row["presentation"].(map[string]any)
	if pres["owner"] != "dshbot:bot-a" {
		t.Fatalf("presentation = %v", pres)
	}
	// A second pass is a no-op.
	report = ReconcileManagedSessions(t.Context(), host.client(), items)
	if report.Applied != 0 || report.Unchanged != 1 {
		t.Fatalf("second report = %+v", report)
	}
}

func TestBackendMemoryGateAndApply(t *testing.T) {
	backend, _ := backendWithHost(t)
	if _, err := backend.svc.SaveProfile(ProfileInput{ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a"}, 0); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	backend.MemoryHome = func() string { return home }
	// Writes refuse while the gate is inactive (dshbot still owns the files).
	if _, err := backend.ApplyMemoryTool("bot-a", []MemoryOp{{Op: "add", Track: "bot", Text: "first"}}); err == nil {
		t.Fatal("inactive memory gate must refuse writes")
	}
	backend.svc.ActivateMemoryWrites()
	result, err := backend.ApplyMemoryTool("bot-a", []MemoryOp{{Op: "add", Track: "bot", Text: "first"}})
	if err != nil {
		t.Fatal(err)
	}
	if result["ok"] != true || !strings.Contains(result["detail"].(string), "Notes:") {
		t.Fatalf("result = %v", result)
	}
	// The persona snapshot serves the written entry, scanned.
	out, err := backend.DispatchBridged(t.Context(), "persona", "bot-a", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mustJSON(t, out), "first") {
		t.Fatalf("persona = %v", out)
	}
}

func TestBackendDeferredMethodsNameTheirPhase(t *testing.T) {
	backend, _ := backendWithHost(t)
	if _, err := backend.DshbotControlObjective(t.Context(), dshapi.DshbotObjectiveCommand{}); err == nil || !strings.Contains(err.Error(), "objective") {
		t.Fatalf("objective err = %v", err)
	}
	if _, err := backend.DshbotCreateRoom(t.Context(), dshapi.DshbotRoomCreateCommand{}); err == nil || !strings.Contains(err.Error(), "room") {
		t.Fatalf("room err = %v", err)
	}
	if err := backend.DshbotCommand(t.Context(), "memory/search", nil, nil); err == nil || !strings.Contains(err.Error(), "generic endpoint") {
		t.Fatalf("generic err = %v", err)
	}
}

func TestBackendGuardCheckEvaluatesPolicy(t *testing.T) {
	backend, _ := backendWithHost(t)
	input := ProfileInput{ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a"}
	if _, err := backend.svc.SaveProfile(input, 0); err != nil {
		t.Fatal(err)
	}
	// Restrict tools to run_code only through the write path.
	item, _ := backend.svc.Item("bot-a")
	item.Capabilities.Tools = CapabilityGroup{Mode: "selected", Names: []string{"run_code"}}
	// The guard mirrors capabilities.js: selected-mode denies unlisted tools.
	deny := CapabilityDenial(item, "read_file", "")
	if !strings.Contains(deny, "read_file") {
		t.Fatalf("deny = %q", deny)
	}
	if CapabilityDenial(item, "run_code", "") != "" {
		t.Fatal("listed tool must pass")
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func strptr(s string) *string { return &s }

// Compile-time conformance proof for both seam implementations.
var (
	_ pluginrpc.DshbotBackend = (*Backend)(nil)
	_ pluginrpc.DshbotBackend = (*pluginrpc.Client)(nil)
)
