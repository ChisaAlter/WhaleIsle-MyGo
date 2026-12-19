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

func TestBackendObjectiveAndTaskSeamNative(t *testing.T) {
	backend, _ := backendWithHost(t)
	profile := ProfileInput{ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a"}
	objective := "keep things green"
	profile.Objective = &objective
	if _, err := backend.svc.SaveProfile(profile, 0); err != nil {
		t.Fatal(err)
	}
	item, _ := backend.svc.Item("bot-a")
	expected := dshapi.DshbotObjectiveStatus{
		Bot: dshapi.DshbotObjectiveBot{
			DshbotCatalogItem:  dshapi.DshbotCatalogItem{ID: "bot-a", SessionID: "session-bot-a", Kind: "bot"},
			Objective:          objective,
			ObjectiveMaxRounds: item.ObjectiveMaxRounds,
		},
		Revision:  item.Revision,
		GoalKnown: true,
	}
	// Start records the control intent; the status view carries it.
	started, err := backend.DshbotControlObjective(t.Context(), dshapi.DshbotObjectiveCommand{Action: "start", Expected: expected})
	if err != nil || !started.Attempted {
		t.Fatalf("start: %v %+v", err, started)
	}
	item, _ = backend.svc.Item("bot-a")
	if item.ObjectiveControl != "started" {
		t.Fatalf("control intent = %q", item.ObjectiveControl)
	}
	// Pause then clear with the fresh revision.
	expected.Revision = item.Revision
	if _, err := backend.DshbotControlObjective(t.Context(), dshapi.DshbotObjectiveCommand{Action: "pause", Expected: expected}); err != nil {
		t.Fatal(err)
	}
	item, _ = backend.svc.Item("bot-a")
	expected.Revision = item.Revision
	if _, err := backend.DshbotControlObjective(t.Context(), dshapi.DshbotObjectiveCommand{Action: "clear", Expected: expected}); err != nil {
		t.Fatal(err)
	}
	item, _ = backend.svc.Item("bot-a")
	if item.Objective != "" || item.ObjectiveControl != "" {
		t.Fatalf("clear: %+v / %q", item.Objective, item.ObjectiveControl)
	}
	// Stale revision on clear conflicts.
	if _, err := backend.svc.SaveProfile(ProfileInput{ID: "bot-a", Name: "Alpha", Objective: &objective}, item.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.DshbotControlObjective(t.Context(), dshapi.DshbotObjectiveCommand{Action: "clear", Expected: dshapi.DshbotObjectiveStatus{
		Bot:       expected.Bot,
		Revision:  1,
		GoalKnown: true,
	}}); err == nil {
		t.Fatal("stale revision must conflict")
	}

	// Task control seam: delegate → user cancel through the typed command.
	if _, err := backend.svc.SaveProfile(ProfileInput{ID: "bot-b", Kind: "bot", Name: "Beta", SessionID: "session-bot-b"}, 0); err != nil {
		t.Fatal(err)
	}
	peer, _ := backend.svc.Item("bot-b")
	if _, err := backend.svc.SaveProfile(ProfileInput{ID: "bot-b", Name: "Beta", AllowedSenderIDs: []string{"bot-a"}}, peer.Revision); err != nil {
		t.Fatal(err)
	}
	delegated, err := backend.svc.DelegateTask("bot-a", "bot-b", "work", nil, "", "")
	if err != nil || !delegated.OK {
		t.Fatalf("delegate: %v %+v", err, delegated)
	}
	cancelled, err := backend.DshbotControlTask(t.Context(), dshapi.DshbotTaskCommand{Action: "cancel", TaskID: delegated.TaskID, BotID: "bot-b"})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.View == nil || cancelled.WakeAccepted {
		t.Fatalf("cancel result: %+v", cancelled)
	}
	found := false
	for _, task := range cancelled.View.Value.Tasks {
		if task.ID == delegated.TaskID && task.Status == TaskCancelled {
			found = true
		}
	}
	if !found {
		t.Fatalf("cancelled task missing from view: %+v", cancelled.View.Value.Tasks)
	}
	// Retry of a cancelled/failed lineage creates a replacement natively.
	retried, err := backend.DshbotControlTask(t.Context(), dshapi.DshbotTaskCommand{Action: "retry", TaskID: delegated.TaskID, BotID: "bot-b", RequestID: "r-1"})
	if err != nil || !retried.Created || retried.OriginalTaskID != delegated.TaskID {
		t.Fatalf("retry: %v %+v", err, retried)
	}
	dupe, err := backend.DshbotControlTask(t.Context(), dshapi.DshbotTaskCommand{Action: "retry", TaskID: delegated.TaskID, BotID: "bot-b", RequestID: "r-1"})
	if err != nil || !dupe.Idempotent || dupe.TaskID != retried.TaskID {
		t.Fatalf("retry dedupe: %v %+v", err, dupe)
	}
}

func TestBackendDispatchA2AActions(t *testing.T) {
	backend, _ := backendWithHost(t)
	for _, profile := range []ProfileInput{
		{ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a"},
		{ID: "bot-b", Kind: "bot", Name: "Beta", SessionID: "session-bot-b"},
	} {
		if _, err := backend.svc.SaveProfile(profile, 0); err != nil {
			t.Fatal(err)
		}
	}
	// send → claim → turn-end cycle through the bridge dispatch surface.
	send, err := backend.DispatchBridged(t.Context(), "a2a/send", "bot-a", json.RawMessage(`{"targetId":"bot-b","text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	var sendOut struct {
		OK   bool `json:"ok"`
		Wake struct {
			SessionID string `json:"sessionId"`
			Relay     bool   `json:"relay"`
		} `json:"wake"`
	}
	if err := json.Unmarshal([]byte(mustJSON(t, send)), &sendOut); err != nil || !sendOut.OK {
		t.Fatalf("send: %v %s", err, send)
	}
	if sendOut.Wake.SessionID != "session-bot-b" || !sendOut.Wake.Relay {
		t.Fatalf("wake plan: %s", send)
	}
	claim, err := backend.DispatchBridged(t.Context(), "inbox/claim", "bot-b", json.RawMessage(`{"sessionId":"session-bot-b","turn":1}`))
	if err != nil {
		t.Fatal(err)
	}
	var claimOut struct {
		Claimed []struct {
			Text string `json:"text"`
		} `json:"claimed"`
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal([]byte(mustJSON(t, claim)), &claimOut); err != nil || len(claimOut.Claimed) != 1 {
		t.Fatalf("claim: %v %s", err, claim)
	}
	if claimOut.Claimed[0].Text != "hi" {
		t.Fatalf("claimed text: %s", claim)
	}
	end, err := backend.DispatchBridged(t.Context(), "inbox/turn-end", "bot-b", json.RawMessage(`{"turn":1,"reasonKind":"completed"}`))
	if err != nil {
		t.Fatal(err)
	}
	var endOut struct {
		Acked int `json:"acked"`
	}
	if err := json.Unmarshal([]byte(mustJSON(t, end)), &endOut); err != nil || endOut.Acked != 1 {
		t.Fatalf("turn-end: %v %s", err, end)
	}
	beta, _ := backend.svc.Item("bot-b")
	if len(beta.Inbox) != 0 {
		t.Fatalf("inbox after ack: %+v", beta.Inbox)
	}
	// Forged recipient in the payload cannot redirect the principal's actions.
	forged, err := backend.DispatchBridged(t.Context(), "inbox/claim", "bot-b", json.RawMessage(`{"sessionId":"session-bot-a","turn":5}`))
	if err != nil {
		t.Fatal(err)
	}
	var forgedOut struct {
		Claimed []any `json:"claimed"`
	}
	if err := json.Unmarshal([]byte(mustJSON(t, forged)), &forgedOut); err != nil {
		t.Fatal(err)
	}
	if len(forgedOut.Claimed) != 0 {
		t.Fatal("forged session id must not claim foreign mail")
	}
	// Drain pending/wake-done round-trip. WakePending is a seam-originated
	// handoff (user task control), not the synchronous send path: delegate,
	// pause and resume through the typed control surface.
	peer, _ := backend.svc.Item("bot-b")
	if _, err := backend.svc.SaveProfile(ProfileInput{ID: "bot-b", Name: "Beta", AllowedSenderIDs: []string{"bot-a"}}, peer.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.DispatchBridged(t.Context(), "a2a/delegate", "bot-a", json.RawMessage(`{"targetId":"bot-b","task":"wake me"}`)); err != nil {
		t.Fatal(err)
	}
	var taskID string
	for _, task := range backend.svc.Tasks() {
		if task.ToID == "bot-b" {
			taskID = task.ID
		}
	}
	if taskID == "" {
		t.Fatal("delegated task missing")
	}
	if _, err := backend.DshbotControlTask(t.Context(), dshapi.DshbotTaskCommand{Action: "pause", TaskID: taskID, BotID: "bot-b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.DshbotControlTask(t.Context(), dshapi.DshbotTaskCommand{Action: "resume", TaskID: taskID, BotID: "bot-b"}); err != nil {
		t.Fatal(err)
	}
	rows, err := backend.DispatchBridged(t.Context(), "drain/pending", "bot-b", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mustJSON(t, rows), "bot-b") {
		t.Fatalf("drain rows: %s", mustJSON(t, rows))
	}
	if _, err := backend.DispatchBridged(t.Context(), "drain/wake-done", "bot-b", json.RawMessage(`{"botId":"bot-b"}`)); err != nil {
		t.Fatal(err)
	}
}
