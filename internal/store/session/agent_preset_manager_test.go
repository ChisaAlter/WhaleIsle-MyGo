package session

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
)

func TestAgentPresetManagerPersistDefaultFixture(t *testing.T) {
	var reject atomic.Bool
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RPCID   any `json:"rpcId"`
			Payload struct {
				Args map[string]json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/agentPresets/list"):
			rpcOK(w, body.RPCID, map[string]any{"presets": []map[string]any{{"id": "standard", "isDefault": true}, {"id": "coder", "name": "Coder"}, {"id": "broken", "broken": "missing config"}, {"id": "ptc", "name": "Custom PTC"}, {"id": "minimal", "name": ""}, {"id": "cordis"}, {"id": "unknown"}}})
		case strings.HasSuffix(r.URL.Path, "/settings/describe"):
			rpcOK(w, body.RPCID, map[string]any{"writable": true, "namespaces": []map[string]any{{"ns": "agent-preset-registry", "revision": 7, "value": map[string]any{"selectedDefault": "standard"}}}})
		case strings.HasSuffix(r.URL.Path, "/settings/update"):
			writes.Add(1)
			if string(body.Payload.Args["ns"]) != `"agent-preset-registry"` || string(body.Payload.Args["expectedRevision"]) != "7" {
				t.Errorf("bad args: %+v", body.Payload.Args)
			}
			if reject.Load() {
				http.Error(w, "fixture refusal", 409)
				return
			}
			var patch struct {
				SelectedDefault string `json:"selectedDefault"`
			}
			_ = json.Unmarshal(body.Payload.Args["patch"], &patch)
			rpcOK(w, body.RPCID, map[string]any{"ns": "agent-preset-registry", "revision": 8, "value": map[string]any{"selectedDefault": patch.SelectedDefault}})
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	s := New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	manager := NewAgentPresetManager(s)
	manager.Refresh(context.Background())
	if got := manager.Snapshot(); got.DefaultID != "standard" || len(got.Rows) != 7 || !got.Writable {
		t.Fatalf("load: %+v", got)
	}
	for _, row := range manager.Snapshot().Rows {
		if row.BuiltIn != (row.ID == "standard" || row.ID == "cordis") {
			t.Fatalf("published names and unknown IDs must remain custom: %+v", row)
		}
	}
	manager.SaveDefault(context.Background(), "broken")
	if writes.Load() != 0 || manager.Snapshot().Err == "" {
		t.Fatal("broken preset should be refused before write")
	}
	reject.Store(true)
	manager.SaveDefault(context.Background(), "coder")
	if got := manager.Snapshot(); got.DefaultID != "standard" || got.Err == "" {
		t.Fatalf("failed write changed default: %+v", got)
	}
	reject.Store(false)
	manager.SaveDefault(context.Background(), "coder")
	if got := manager.Snapshot(); got.DefaultID != "coder" || got.Err != "" || got.Revision != 8 {
		t.Fatalf("save: %+v", got)
	}
	if s.Snapshot().SelectedAgentPreset != "" {
		t.Fatal("default save must not change active session preset")
	}
	if got := manager.View(); got.DefaultID != "coder" || got.Err != "" || got.Revision != 8 || len(got.Rows) != 7 {
		t.Fatalf("view mismatch after save: %+v", got)
	}
}

func TestAgentPresetManagerStartAsyncPublishesView(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RPCID   any `json:"rpcId"`
			Payload struct {
				Args map[string]json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/agentPresets/list"):
			rpcOK(w, body.RPCID, map[string]any{"presets": []map[string]any{{"id": "standard", "isDefault": true}, {"id": "coder", "name": "Coder"}}})
		case strings.HasSuffix(r.URL.Path, "/settings/describe"):
			rpcOK(w, body.RPCID, map[string]any{"writable": true, "namespaces": []map[string]any{{"ns": "agent-preset-registry", "revision": 3, "value": map[string]any{"selectedDefault": "standard"}}}})
		case strings.HasSuffix(r.URL.Path, "/settings/update"):
			var patch struct {
				SelectedDefault string `json:"selectedDefault"`
			}
			_ = json.Unmarshal(body.Payload.Args["patch"], &patch)
			rpcOK(w, body.RPCID, map[string]any{"ns": "agent-preset-registry", "revision": 4, "value": map[string]any{"selectedDefault": patch.SelectedDefault}})
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	s := New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	manager := NewAgentPresetManager(s)

	waitFor := func(cond func(AgentPresetManagerState) bool) AgentPresetManagerState {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			v := manager.View()
			if cond(v) {
				return v
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for manager view: %+v", manager.View())
		return AgentPresetManagerState{}
	}

	manager.StartRefresh()
	loaded := waitFor(func(v AgentPresetManagerState) bool { return v.Loaded && !v.Busy })
	if loaded.DefaultID != "standard" || len(loaded.Rows) != 2 || !loaded.Writable {
		t.Fatalf("unexpected loaded view: %+v", loaded)
	}

	manager.StartSaveDefault("coder")
	saved := waitFor(func(v AgentPresetManagerState) bool { return v.DefaultID == "coder" && !v.Busy })
	if saved.Revision != 4 || saved.Err != "" {
		t.Fatalf("unexpected saved view: %+v", saved)
	}
}
