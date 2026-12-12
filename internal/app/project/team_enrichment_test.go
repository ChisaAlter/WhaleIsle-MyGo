package projectctl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/projects"
)

func readySessionStore(t *testing.T, client *dsh.Client, selectedID string) *session.Store {
	t.Helper()
	store := session.New()
	store.Select(selectedID)
	store.Attach(client, func() {})
	store.RefreshList(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := store.RenderSnapshot()
		if snap.ClientReady && !snap.ListLoading && snap.ListErr == nil && len(snap.Items) > 0 {
			return store
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session store did not become ready: %+v", store.RenderSnapshot())
	return store
}

func TestTeamModelBackgroundPollSkipsSessionListAndReusesInactiveModels(t *testing.T) {
	var mu sync.Mutex
	listCalls := 0
	projCalls := map[string]int{}
	modelVersion := "v1"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string         `json:"rpcId"`
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch r.URL.Path {
		case "/api/session/list":
			mu.Lock()
			listCalls++
			mu.Unlock()
			value = map[string]any{
				"items": []any{
					map[string]any{"sessionId": "lead", "running": false},
					map[string]any{"sessionId": "active-worker", "running": true},
					map[string]any{"sessionId": "inactive-worker", "running": false},
				},
			}
		case "/dsh-project/detail":
			value = map[string]any{
				"project": map[string]any{
					"id":                   "p1",
					"coordinatorSessionId": "lead",
					"lifecycle":            "ready",
					"activity":             map[string]any{"state": "running", "runningJobSessionIds": []string{"active-worker"}},
				},
				"workers": []any{
					map[string]any{"sessionId": "active-worker", "phase": "running", "activeRunId": "run-1"},
					map[string]any{"sessionId": "inactive-worker", "phase": "idle"},
				},
			}
		case "/api/session/projections":
			args := req.Payload["args"].(map[string]any)
			request := args["request"].(map[string]any)
			sid := request["sessionId"].(string)
			mu.Lock()
			projCalls[sid]++
			ver := modelVersion
			mu.Unlock()
			values := map[string]any{
				"modelSelection": map[string]any{
					"next": map[string]any{"model": sid + "-" + ver},
				},
			}
			if sid == "lead" {
				values["agentTeam"] = map[string]any{
					"members": []any{
						map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"},
						map[string]any{"id": "active-worker", "name": "active", "role": "teammate", "phase": "active"},
						map[string]any{"id": "inactive-worker", "name": "inactive", "role": "teammate", "phase": "active"},
					},
					"tasks": []any{},
				}
			}
			value = map[string]any{"values": values}
		default:
			value = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.RPCID,
			"result": map[string]any{"ok": true, "value": value},
		})
	}))
	defer srv.Close()

	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}, HTTP: srv.Client()}
	store := readySessionStore(t, client, "lead")

	// Reset counters after session store bootstrap.
	mu.Lock()
	listCalls = 0
	projCalls = map[string]int{}
	mu.Unlock()

	mgr := NewManager(HostDeps{
		HostSnapshot: func() HostSnapshot { return HostSnapshot{Client: client} },
		Sessions:     func() *session.Store { return store },
		UpdateWindow: func(_ any, fn func()) { fn() },
	})
	mgr.mu.Lock()
	mgr.primary.flow.client = client
	mgr.primary.flow.loaded = true
	mgr.primary.flow.listing = projectflow.Listing{
		Available: true,
		Projects: []projectflow.Project{{
			ID:                   "p1",
			CoordinatorSessionID: "lead",
			Lifecycle:            "ready",
		}},
	}
	mgr.mu.Unlock()

	// Initial TeamModel read.
	_ = mgr.TeamModel("win", client, "p1")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m := mgr.TeamModel("win", client, "p1")
		if m.Overview != nil && !m.Loading {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mu.Lock()
	if listCalls != 0 {
		t.Fatalf("expected initial TeamModel read to skip session/list when store is ready, got %d calls", listCalls)
	}
	if projCalls["lead"] != 1 || projCalls["active-worker"] != 1 || projCalls["inactive-worker"] != 1 {
		t.Fatalf("unexpected initial projection calls: %+v", projCalls)
	}
	modelVersion = "v2"
	projCalls = map[string]int{}
	mu.Unlock()

	// Simulate 5-second background poll.
	mgr.mu.Lock()
	mgr.projectTeams["p1"].lastRead = time.Now().Add(-6 * time.Second)
	mgr.mu.Unlock()

	_ = mgr.TeamModel("win", client, "p1")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		loading := mgr.projectTeams["p1"].loading
		mgr.mu.Unlock()
		if !loading {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mu.Lock()
	if listCalls != 0 {
		t.Fatalf("expected 5s background poll to skip session/list, got %d calls", listCalls)
	}
	if projCalls["lead"] != 1 {
		t.Fatalf("expected lead fetched once on background poll, got %d", projCalls["lead"])
	}
	if projCalls["active-worker"] != 1 {
		t.Fatalf("expected active-worker refreshed on background poll, got %d", projCalls["active-worker"])
	}
	if projCalls["inactive-worker"] != 0 {
		t.Fatalf("expected inactive-worker skipped on background poll, got %d", projCalls["inactive-worker"])
	}
	mu.Unlock()

	m := mgr.TeamModel("win", client, "p1")
	if m.Overview == nil || m.Overview.Team == nil {
		t.Fatal("expected populated overview after background poll")
	}
	if !m.Overview.Team.StatusKnown {
		t.Fatal("expected StatusKnown=true when local session store supplied running status")
	}
	labels := map[string]string{}
	for _, member := range m.Overview.Team.Members {
		labels[member.ID] = member.ModelLabel
	}
	if labels["lead"] != "lead-v2" || labels["active-worker"] != "active-worker-v2" || labels["inactive-worker"] != "inactive-worker-v1" {
		t.Fatalf("unexpected model labels after background poll: %+v", labels)
	}

	// Explicit manual refresh before 5s should re-fetch all non-lead members including inactive-worker.
	mu.Lock()
	modelVersion = "v3"
	projCalls = map[string]int{}
	mu.Unlock()

	m.OnRefresh()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		loading := mgr.projectTeams["p1"].loading
		mgr.mu.Unlock()
		if !loading {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mu.Lock()
	if projCalls["inactive-worker"] != 1 || projCalls["active-worker"] != 1 || projCalls["lead"] != 1 {
		t.Fatalf("expected explicit manual refresh to re-fetch all members, got %+v", projCalls)
	}
	mu.Unlock()
}

func TestOrdinaryTeamAndRefreshSnapshotSkipListAndScopeInactiveMembers(t *testing.T) {
	var mu sync.Mutex
	listCalls := 0
	projCalls := map[string]int{}
	modelVersion := "v1"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string         `json:"rpcId"`
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch r.URL.Path {
		case "/api/session/list":
			mu.Lock()
			listCalls++
			mu.Unlock()
			value = map[string]any{
				"items": []any{
					map[string]any{"sessionId": "lead", "running": false},
					map[string]any{"sessionId": "active-1", "running": true},
					map[string]any{"sessionId": "idle-1", "running": false},
				},
			}
		case "/dsh-project/list":
			value = map[string]any{
				"available": true,
				"projects": []any{
					map[string]any{"id": "p1", "coordinatorSessionId": "lead", "lifecycle": "ready"},
				},
			}
		case "/dsh-project/detail":
			value = map[string]any{
				"project": map[string]any{
					"id":                   "p1",
					"coordinatorSessionId": "lead",
					"lifecycle":            "ready",
					"activity":             map[string]any{"state": "running", "runningJobSessionIds": []string{"active-1"}},
				},
				"workers": []any{
					map[string]any{"sessionId": "active-1", "phase": "running", "activeRunId": "run-1"},
					map[string]any{"sessionId": "idle-1", "phase": "idle"},
				},
			}
		case "/api/session/projections":
			args := req.Payload["args"].(map[string]any)
			request := args["request"].(map[string]any)
			sid := request["sessionId"].(string)
			mu.Lock()
			projCalls[sid]++
			ver := modelVersion
			mu.Unlock()
			values := map[string]any{
				"modelSelection": map[string]any{
					"next": map[string]any{"model": sid + "-" + ver},
				},
			}
			if sid == "lead" {
				values["agentTeam"] = map[string]any{
					"members": []any{
						map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"},
						map[string]any{"id": "active-1", "name": "active", "role": "teammate", "phase": "active"},
						map[string]any{"id": "idle-1", "name": "idle", "role": "teammate", "phase": "active"},
					},
					"tasks": []any{},
				}
			}
			value = map[string]any{"values": values}
		default:
			value = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.RPCID,
			"result": map[string]any{"ok": true, "value": value},
		})
	}))
	defer srv.Close()

	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}, HTTP: srv.Client()}
	store := readySessionStore(t, client, "lead")

	mu.Lock()
	listCalls = 0
	projCalls = map[string]int{}
	mu.Unlock()

	mgr := NewManager(HostDeps{
		HostSnapshot: func() HostSnapshot { return HostSnapshot{Client: client} },
		Sessions:     func() *session.Store { return store },
		UpdateWindow: func(_ any, fn func()) { fn() },
	})

	// 1. OrdinaryTeamModel initial load + 5s background refresh.
	_ = mgr.OrdinaryTeamModel("win")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m := mgr.OrdinaryTeamModel("win")
		if m.Team != nil && !m.Loading {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if listCalls != 0 {
		t.Fatalf("expected OrdinaryTeamModel to skip session/list, got %d", listCalls)
	}
	modelVersion = "v2"
	projCalls = map[string]int{}
	mu.Unlock()

	mgr.mu.Lock()
	mgr.ordinaryTeam.lastRead = time.Now().Add(-6 * time.Second)
	mgr.mu.Unlock()

	m := mgr.OrdinaryTeamModel("win")
	m.OnRefresh()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		loading := mgr.ordinaryTeam.loading
		mgr.mu.Unlock()
		if !loading {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if listCalls != 0 {
		t.Fatalf("expected OrdinaryTeamModel background refresh to skip session/list, got %d", listCalls)
	}
	if projCalls["lead"] != 1 || projCalls["active-1"] != 1 || projCalls["idle-1"] != 0 {
		t.Fatalf("unexpected OrdinaryTeamModel background projection calls: %+v", projCalls)
	}
	mu.Unlock()

	// 2. Controller.refreshSnapshot background poll.
	mu.Lock()
	modelVersion = "v3"
	projCalls = map[string]int{}
	mu.Unlock()

	obs := &projects.ObserverState{ProjectID: "p1", CoordinatorSessionID: "lead", Section: "team"}
	ctrl := mgr.Observer(obs)
	loop := &refreshLoop{client: client}
	mgr.mu.Lock()
	ctrl.flow.client = client
	ctrl.flow.loaded = true
	ctrl.flow.observerOpen = true
	ctrl.flow.observerSection = "team"
	ctrl.flow.teamID = "p1"
	ctrl.flow.refreshLoop = loop
	ctrl.flow.team = &projectflow.Overview{
		Team: &projectflow.TeamProjection{
			Members: []projectflow.TeamMember{
				{ID: "lead", Role: "lead", ModelLabel: "lead-v1"},
				{ID: "active-1", Role: "teammate", ModelLabel: "active-1-v1"},
				{ID: "idle-1", Role: "teammate", ModelLabel: "idle-1-v1"},
			},
		},
	}
	mgr.mu.Unlock()

	if !ctrl.refreshSnapshot(context.Background(), "win", loop) {
		t.Fatal("refreshSnapshot returned false")
	}
	mu.Lock()
	if listCalls != 0 {
		t.Fatalf("expected refreshSnapshot to skip session/list, got %d", listCalls)
	}
	if projCalls["lead"] != 1 || projCalls["active-1"] != 1 || projCalls["idle-1"] != 0 {
		t.Fatalf("unexpected refreshSnapshot projection calls: %+v", projCalls)
	}
	mu.Unlock()

	mgr.mu.Lock()
	gotTeam := ctrl.flow.team.Team
	mgr.mu.Unlock()
	gotLabels := map[string]string{}
	for _, member := range gotTeam.Members {
		gotLabels[member.ID] = member.ModelLabel
	}
	if gotLabels["lead"] != "lead-v3" || gotLabels["active-1"] != "active-1-v3" || gotLabels["idle-1"] != "idle-1-v1" {
		t.Fatalf("unexpected refreshSnapshot labels: %+v", gotLabels)
	}
}

func TestTeamModelCountKnownFalseWhenLocalAndSessionListUnavailable(t *testing.T) {
	var listAttempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string         `json:"rpcId"`
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/session/list" {
			listAttempts.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":   "server-response",
				"rpcId":  req.RPCID,
				"result": map[string]any{"ok": false, "error": map[string]any{"message": "list unavailable"}},
			})
			return
		}
		var value any
		switch r.URL.Path {
		case "/dsh-project/detail":
			value = map[string]any{
				"project": map[string]any{"id": "p1", "coordinatorSessionId": "lead", "lifecycle": "ready"},
			}
		case "/api/session/projections":
			value = map[string]any{
				"values": map[string]any{
					"agentTeam": map[string]any{
						"members": []any{map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"}},
						"tasks":   []any{},
					},
				},
			}
		default:
			value = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.RPCID,
			"result": map[string]any{"ok": true, "value": value},
		})
	}))
	defer srv.Close()

	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}, HTTP: srv.Client()}
	// Store is NOT attached (ClientReady=false), so refreshTeamAction must fall back to session/list.
	store := session.New()
	store.Select("lead")

	mgr := NewManager(HostDeps{
		HostSnapshot: func() HostSnapshot { return HostSnapshot{Client: client} },
		Sessions:     func() *session.Store { return store },
		UpdateWindow: func(_ any, fn func()) { fn() },
	})
	mgr.mu.Lock()
	mgr.primary.flow.client = client
	mgr.primary.flow.loaded = true
	mgr.primary.flow.listing = projectflow.Listing{
		Available: true,
		Projects:  []projectflow.Project{{ID: "p1", CoordinatorSessionID: "lead", Lifecycle: "ready"}},
	}
	mgr.mu.Unlock()

	_ = mgr.TeamModel("win", client, "p1")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m := mgr.TeamModel("win", client, "p1")
		if m.Overview != nil && !m.Loading {
			if m.Overview.Team.StatusKnown {
				t.Fatal("expected StatusKnown=false when both local session store and session/list are unavailable")
			}
			if m.CountKnown {
				t.Fatal("expected CountKnown=false when both local session store and session/list are unavailable")
			}
			if listAttempts.Load() == 0 {
				t.Fatal("expected fallback session/list call when local session store is not ready")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for TeamModel load")
}
