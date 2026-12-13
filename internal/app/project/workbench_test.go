package projectctl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/projects"
)

func TestRunMaterialReadsAndWritesResearchHosts(t *testing.T) {
	var mu sync.Mutex
	stored := "example.com\n# allow subdomain"
	var reads, writes int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method  string         `json:"method"`
			RPCID   string         `json:"rpcId"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		path, _ := req.Payload["path"].(string)
		mu.Lock()
		switch req.Method {
		case "store/read":
			reads++
		case "store/write":
			writes++
			stored, _ = req.Payload["text"].(string)
		}
		text := stored
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.RPCID,
			"result": map[string]any{"ok": true, "value": map[string]any{"path": path, "text": text}},
		})
	}))
	defer srv.Close()

	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}, HTTP: srv.Client()}
	mgr := NewManager(HostDeps{
		HostSnapshot:     func() HostSnapshot { return HostSnapshot{Client: client} },
		LifecycleContext: func() context.Context { return context.Background() },
		UpdateWindow: func(_ any, fn func()) {
			if fn != nil {
				fn()
			}
		},
	})
	mgr.mu.Lock()
	mgr.primary.flow.client = client
	mgr.primary.flow.loaded = true
	mgr.primary.flow.loadAttempted = true
	mgr.primary.flow.listing = projectflow.Listing{
		Available: true,
		Projects:  []projectflow.Project{{ID: "p1", Lifecycle: "ready"}},
	}
	mgr.mu.Unlock()

	m := mgr.primary.Model("win")
	m.OnMaterial("p1", "research-hosts.txt")

	waitForCondition(t, 2*time.Second, func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		d := mgr.primary.flow.materials["p1\x00research-hosts.txt"]
		return d != nil && d.Loaded && !mgr.primary.flow.busy
	})

	mgr.mu.Lock()
	draft := mgr.primary.flow.materials["p1\x00research-hosts.txt"]
	if draft == nil || draft.Draft != "example.com\n# allow subdomain" {
		mgr.mu.Unlock()
		t.Fatalf("unexpected read draft: %+v", draft)
	}
	draft.Draft = "docs.golang.org\nexample.com"
	mgr.mu.Unlock()

	// Dirty draft must be protected from reload.
	m = mgr.primary.Model("win")
	m.OnReloadMaterial()
	mgr.mu.Lock()
	if draft.Draft != "docs.golang.org\nexample.com" || draft.Error == "" {
		mgr.mu.Unlock()
		t.Fatalf("dirty draft was not protected on reload: draft=%q err=%q", draft.Draft, draft.Error)
	}
	mgr.mu.Unlock()

	// Save must persist research-hosts.txt via store/write.
	m = mgr.primary.Model("win")
	m.OnSaveMaterial()
	waitForCondition(t, 2*time.Second, func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return !mgr.primary.flow.busy && !draft.Dirty()
	})

	mu.Lock()
	defer mu.Unlock()
	if reads != 1 || writes != 1 || stored != "docs.golang.org\nexample.com" {
		t.Fatalf("unexpected RPC counts or stored content: reads=%d writes=%d stored=%q", reads, writes, stored)
	}
}

func TestObserverModelBindsWorkbenchSearchMemoryAndStableFiles(t *testing.T) {
	client := &dsh.Client{}
	mgr := NewManager(HostDeps{
		HostSnapshot: func() HostSnapshot { return HostSnapshot{Client: client} },
	})
	mgr.mu.Lock()
	mgr.primary.flow.client = client
	mgr.primary.flow.loaded = true
	mgr.primary.flow.loadAttempted = true
	mgr.primary.flow.listing = projectflow.Listing{
		Available: true,
		Projects:  []projectflow.Project{{ID: "p1", CoordinatorSessionID: "lead-1", Lifecycle: "ready"}},
	}
	mgr.mu.Unlock()

	obs := &projects.ObserverState{ProjectID: "p1", CoordinatorSessionID: "lead-1", Section: "tasks"}
	ctrl := mgr.Observer(obs)
	mgr.mu.Lock()
	ctrl.flow.materials = map[string]*projectflow.MaterialDraft{
		"p1\x00charter.md":         {ProjectID: "p1", Path: "charter.md", Saved: "测试规则\n第二行", Draft: "测试规则\n第二行", Loaded: true},
		"p1\x00research-hosts.txt": {ProjectID: "p1", Path: "research-hosts.txt", Saved: "example.com", Draft: "example.com", Loaded: true},
		"p1\x00notes.md":           {ProjectID: "p1", Path: "notes.md", Saved: "not loaded", Loaded: false},
	}
	mgr.mu.Unlock()

	primaryModel := mgr.BindModel("win", "system", false)
	observerModel := primaryModel.ObserverModel(obs)

	if observerModel.SearchMemory == nil {
		t.Fatal("ObserverModel did not bind SearchMemory")
	}
	if len(obs.Workbench.Files) != 2 {
		t.Fatalf("expected 2 loaded projected memory files, got %+v", obs.Workbench.Files)
	}
	if obs.Workbench.Files[0].Name != "charter.md" || obs.Workbench.Files[0].Size != int64(len("测试规则\n第二行")) {
		t.Fatalf("unexpected charter projection: %+v", obs.Workbench.Files[0])
	}
	if obs.Workbench.Files[1].Name != "research-hosts.txt" || obs.Workbench.Files[1].Size != int64(len("example.com")) {
		t.Fatalf("unexpected research-hosts projection: %+v", obs.Workbench.Files[1])
	}
	if obs.Workbench.OnLibraryReload == nil || obs.Workbench.OnMemoryReload == nil || obs.Workbench.OnProjectReload == nil || obs.Workbench.OnClose == nil {
		t.Fatal("ObserverModel did not bind all four workbench callbacks")
	}

	// SearchMemory filters in-memory without error.
	hits, err := observerModel.SearchMemory(projects.MemorySearchRequest{Seq: 1, Query: "example.com"}, obs.Workbench.Files)
	if err != nil || len(hits) != 1 || hits[0].Name != "research-hosts.txt" {
		t.Fatalf("unexpected SearchMemory result: hits=%+v err=%v", hits, err)
	}

	// Re-binding with unchanged material content must keep the same slice header (no version churn).
	firstPtr := &obs.Workbench.Files[0]
	_ = primaryModel.ObserverModel(obs)
	if &obs.Workbench.Files[0] != firstPtr {
		t.Fatal("Workbench.Files slice was replaced despite unchanged MemoryContentVersion")
	}

	// Updating saved content must refresh Workbench.Files.
	mgr.mu.Lock()
	ctrl.flow.materials["p1\x00research-hosts.txt"].Saved = "golang.org"
	mgr.mu.Unlock()
	_ = primaryModel.ObserverModel(obs)
	if !strings.Contains(obs.Workbench.Files[1].Description, "golang.org") || obs.Workbench.Files[1].Size != int64(len("golang.org")) {
		t.Fatalf("Workbench.Files did not update after content change: %+v", obs.Workbench.Files[1])
	}
}

func TestManagerOnEmitRoutesProjectEventsAndRespectsLockInvariant(t *testing.T) {
	clientA := &dsh.Client{}
	clientB := &dsh.Client{}

	var mgr *Manager
	var singleThreadCheck atomic.Bool
	singleThreadCheck.Store(true)
	violations := make(chan string, 1)
	assertUnlocked := func(name string) {
		if mgr == nil || !singleThreadCheck.Load() {
			return
		}
		if hostDepUnderLockOnly(mgr) {
			select {
			case violations <- name:
			default:
			}
		}
	}

	var updateCalls atomic.Int32
	mgr = NewManager(HostDeps{
		HostSnapshot: func() HostSnapshot {
			assertUnlocked("HostSnapshot")
			return HostSnapshot{Client: clientA}
		},
		MainWindow: func() any {
			assertUnlocked("MainWindow")
			return "main-win"
		},
		UpdateWindow: func(_ any, fn func()) {
			assertUnlocked("UpdateWindow")
			updateCalls.Add(1)
			if fn != nil {
				fn()
			}
		},
	})

	mgr.mu.Lock()
	mgr.primary.flow.client = clientA
	mgr.primary.flow.loaded = true
	mgr.primary.flow.loadAttempted = true
	mgr.primary.flow.listing = projectflow.Listing{
		Available: true,
		Projects: []projectflow.Project{
			{ID: "p1", CoordinatorSessionID: "lead-1", Lifecycle: "ready"},
			{ID: "p2", CoordinatorSessionID: "lead-2", Lifecycle: "ready"},
		},
	}
	mgr.mu.Unlock()

	obsP1 := &projects.ObserverState{ProjectID: "p1", CoordinatorSessionID: "lead-1", Section: "tasks"}
	obsP2 := &projects.ObserverState{ProjectID: "p2", CoordinatorSessionID: "lead-2", Section: "tasks"}
	ctrlP1 := mgr.Observer(obsP1)
	ctrlP2 := mgr.Observer(obsP2)
	mgr.mu.Lock()
	ctrlP1.flow.loadAttempted = true
	ctrlP2.flow.loadAttempted = true
	mgr.mu.Unlock()
	primary := mgr.BindModel("main-win", "system", false)
	_ = primary.ObserverModel(obsP1)
	_ = primary.ObserverModel(obsP2)

	var libCalls, memCalls, projCalls, closeCalls int
	var p2Calls int
	obsP1.Workbench.OnLibraryReload = func() { libCalls++ }
	obsP1.Workbench.OnMemoryReload = func() { memCalls++ }
	obsP1.Workbench.OnProjectReload = func() { projCalls++ }
	obsP1.Workbench.OnClose = func() {
		closeCalls++
		mgr.CloseObserver(obsP1)
	}
	obsP2.Workbench.OnLibraryReload = func() { p2Calls++ }
	obsP2.Workbench.OnMemoryReload = func() { p2Calls++ }
	obsP2.Workbench.OnProjectReload = func() { p2Calls++ }
	obsP2.Workbench.OnClose = func() { p2Calls++ }

	// Unknown event, empty projectId, and mismatched client must be ignored.
	mgr.OnEmit(clientA, dsh.EventsEmit{Type: dsh.EventEmit, Event: "project/unknown.event", Args: []json.RawMessage{json.RawMessage(`{"projectId":"p1"}`)}})
	mgr.OnEmit(clientA, dsh.EventsEmit{Type: dsh.EventEmit, Event: "project/memory.updated", Args: []json.RawMessage{json.RawMessage(`{"projectId":""}`)}})
	mgr.OnEmit(clientB, dsh.EventsEmit{Type: dsh.EventEmit, Event: "project/memory.updated", Args: []json.RawMessage{json.RawMessage(`{"projectId":"p1"}`)}})
	if updateCalls.Load() != 0 || libCalls+memCalls+projCalls+closeCalls+p2Calls != 0 {
		t.Fatalf("ignored events triggered updates: updateCalls=%d", updateCalls.Load())
	}

	// All 5 event types with bare, project/, and dsh-project/ prefixes.
	mgr.OnEmit(clientA, dsh.EventsEmit{Type: dsh.EventEmit, Event: "project/library.updated", Args: []json.RawMessage{json.RawMessage(`{"projectId":"p1"}`)}})
	mgr.OnEmit(clientA, dsh.EventsEmit{Type: dsh.EventEmit, Event: "dsh-project/memory.updated", Args: []json.RawMessage{json.RawMessage(`{"projectId":"p1"}`)}})
	mgr.OnEmit(clientA, dsh.EventsEmit{Type: dsh.EventEmit, Event: "project.updated", Args: []json.RawMessage{json.RawMessage(`"p1"`)}})
	mgr.OnEmit(clientA, dsh.EventsEmit{Type: dsh.EventEmit, Event: "project/coordinator.notified", Args: []json.RawMessage{json.RawMessage(`{"projectId":"p1"}`)}})
	mgr.OnEmit(clientA, dsh.EventsEmit{Type: dsh.EventEmit, Event: "dsh-project/project.deleted", Args: []json.RawMessage{json.RawMessage(`{"projectId":"p1"}`)}})

	if libCalls != 1 || memCalls != 1 || projCalls != 2 || closeCalls != 1 || p2Calls != 0 {
		t.Fatalf("unexpected callback counts: lib=%d mem=%d proj=%d close=%d p2=%d", libCalls, memCalls, projCalls, closeCalls, p2Calls)
	}
	if !obsP1.Workbench.ProjectDeleted {
		t.Fatal("expected obsP1.Workbench.ProjectDeleted to be true after project.deleted")
	}

	select {
	case name := <-violations:
		t.Fatalf("%s invoked while Manager.mu was held", name)
	default:
	}
}

func TestWorkbenchMemoryReloadProtectsDirtyDraft(t *testing.T) {
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method  string         `json:"method"`
			RPCID   string         `json:"rpcId"`
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "store/read" {
			reads.Add(1)
		}
		path, _ := req.Payload["path"].(string)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.RPCID,
			"result": map[string]any{"ok": true, "value": map[string]any{"path": path, "text": "from-host"}},
		})
	}))
	defer srv.Close()

	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}, HTTP: srv.Client()}
	mgr := NewManager(HostDeps{
		HostSnapshot:     func() HostSnapshot { return HostSnapshot{Client: client} },
		LifecycleContext: func() context.Context { return context.Background() },
		UpdateWindow: func(_ any, fn func()) {
			if fn != nil {
				fn()
			}
		},
	})
	mgr.mu.Lock()
	mgr.primary.flow.client = client
	mgr.primary.flow.loaded = true
	mgr.primary.flow.loadAttempted = true
	mgr.primary.flow.listing = projectflow.Listing{
		Available: true,
		Projects:  []projectflow.Project{{ID: "p1", CoordinatorSessionID: "lead-1", Lifecycle: "ready"}},
	}
	mgr.mu.Unlock()

	obs := &projects.ObserverState{ProjectID: "p1", CoordinatorSessionID: "lead-1", Section: "tasks"}
	ctrl := mgr.Observer(obs)
	mgr.mu.Lock()
	ctrl.flow.loadAttempted = true
	ctrl.flow.materialKey = "p1\x00charter.md"
	ctrl.flow.materials = map[string]*projectflow.MaterialDraft{
		"p1\x00charter.md": {ProjectID: "p1", Path: "charter.md", Saved: "original", Draft: "unsaved-edit", Loaded: true},
	}
	mgr.mu.Unlock()

	primary := mgr.BindModel("win", "system", false)
	_ = primary.ObserverModel(obs)

	mgr.OnEmit(client, dsh.EventsEmit{
		Type:  dsh.EventEmit,
		Event: "project/memory.updated",
		Args:  []json.RawMessage{json.RawMessage(`{"projectId":"p1"}`)},
	})

	mgr.mu.Lock()
	d := ctrl.flow.materials["p1\x00charter.md"]
	if d.Draft != "unsaved-edit" || d.Error == "" {
		mgr.mu.Unlock()
		t.Fatalf("memory.updated overwrote dirty draft or skipped reload guard: draft=%q err=%q", d.Draft, d.Error)
	}
	mgr.mu.Unlock()
	if reads.Load() != 0 {
		t.Fatalf("expected 0 store/read calls while draft is dirty, got %d", reads.Load())
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}
