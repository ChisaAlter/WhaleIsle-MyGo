package projectctl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/state"
	"whaleisle/internal/ui/i18n"
)

func waitProjectFlowIdle(t *testing.T, mgr *Manager, c *Controller) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		busy := c.flow.busy
		mgr.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("Project action did not finish")
}

type rebindFixture struct {
	mgr        *Manager
	controller *Controller
	project    projectflow.Project
	oldDir     string
	chosenDir  string
	choose     func() ([]string, error)
	reject     atomic.Bool

	mu         sync.Mutex
	updateID   string
	updateDir  string
	registered []string
	serverHits int
}

func newRebindFixture(t *testing.T) *rebindFixture {
	t.Helper()
	root := t.TempDir()
	fixture := &rebindFixture{
		oldDir:    filepath.Join(root, "old"),
		chosenDir: filepath.Join(root, "chosen"),
	}
	for _, dir := range []string{fixture.oldDir, fixture.chosenDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fixture.choose = func() ([]string, error) { return []string{fixture.chosenDir}, nil }
	project := projectflow.Project{ID: "project-rebind", Title: "Harbor", Lifecycle: "ready", CoordinatorSessionID: "lead-rebind", CanonicalWorkingDirectory: fixture.oldDir}
	updated := project
	updated.CanonicalWorkingDirectory = fixture.chosenDir
	fixture.project = project

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string         `json:"rpcId"`
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		fixture.mu.Lock()
		fixture.serverHits++
		fixture.mu.Unlock()
		result := map[string]any{"ok": true}
		switch r.URL.Path {
		case "/dsh-project/directory/update":
			if fixture.reject.Load() {
				result = map[string]any{"ok": false, "error": map[string]any{"code": "project/unknown_command", "message": "unknown command"}}
				break
			}
			fixture.mu.Lock()
			fixture.updateID, _ = req.Payload["projectId"].(string)
			fixture.updateDir, _ = req.Payload["workingDirectory"].(string)
			fixture.mu.Unlock()
			result["value"] = map[string]any{"project": updated}
		case "/dsh-project/list":
			result["value"] = map[string]any{"available": true, "projects": []projectflow.Project{updated}}
		default:
			result = map[string]any{"ok": false, "error": map[string]any{"code": "unexpected", "message": "unexpected route"}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": result})
	}))
	t.Cleanup(srv.Close)

	endpoint := harness.Endpoint{Origin: srv.URL}
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}, HTTP: srv.Client()}
	status := harness.Status{State: harness.Ready, Endpoint: endpoint}
	deps := HostDeps{
		HostSnapshot: func() HostSnapshot {
			return HostSnapshot{Client: client, HasSupervisor: true, SupervisorStatus: status}
		},
		OpenDirectoryDialog: func(win any, title, defaultPath string) ([]string, error) {
			if win == nil || title == "" {
				t.Error("native picker lost its window or title")
			}
			if defaultPath != fixture.oldDir {
				t.Errorf("picker start = %q, want existing old project directory %q", defaultPath, fixture.oldDir)
			}
			return fixture.choose()
		},
		EnsureWorkspace: func(ctx context.Context, ep harness.Endpoint, dir string) error {
			if ep != endpoint {
				t.Error("workspace registration crossed Host endpoints")
			}
			fixture.mu.Lock()
			fixture.registered = append(fixture.registered, dir)
			fixture.mu.Unlock()
			return nil
		},
	}
	mgr := NewManager(deps)
	c := mgr.Primary()
	mgr.mu.Lock()
	c.flow = flowState{client: client, expanded: true, listing: projectflow.Listing{Available: true, Projects: []projectflow.Project{project}}}
	mgr.mu.Unlock()
	fixture.mgr, fixture.controller = mgr, c
	return fixture
}

// Rendering an existing Project consults the directory cache, which owns its
// own manager lock. The UI thread must not wait on its own snapshot lock.
func TestExistingProjectModelReturnsWithDirectoryStatus(t *testing.T) {
	client := &dsh.Client{}
	mgr := NewManager(HostDeps{HostSnapshot: func() HostSnapshot { return HostSnapshot{Client: client} }})
	controller := mgr.Primary()
	folder := "/fixture/project"
	controller.flow = flowState{
		client: client, loaded: true, loadAttempted: true,
		listing: projectflow.Listing{Available: true, Projects: []projectflow.Project{
			{ID: "existing", CanonicalWorkingDirectory: folder},
		}},
		directoryChecks: map[string]*directoryCheck{directoryKey(folder): {reason: "missing"}},
	}
	status := make(chan string, 1)
	go func() {
		status <- controller.Model(nil).ProjectDirectoryReasons["existing"]
	}()
	select {
	case reason := <-status:
		if reason != "missing" {
			t.Fatalf("lost directory status on render: %q", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rendering an existing Project blocked on its directory check")
	}
}

func TestRebindPickerStartFallsBackToWorkspace(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "existing")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(root, "workspace")
	if got := rebindPickerStart(existing, workspace); got != existing {
		t.Fatalf("existing project directory start = %q", got)
	}
	if got := rebindPickerStart(filepath.Join(root, "missing"), workspace); got != workspace {
		t.Fatalf("missing project directory start = %q", got)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := rebindPickerStart(file, workspace); got != workspace {
		t.Fatalf("file project path start = %q", got)
	}
}

func TestProjectRebindDirectoryPicksRegistersWritesAndRefreshes(t *testing.T) {
	fixture := newRebindFixture(t)
	fixture.controller.runAction("win", "rebind-directory", fixture.project.ID, "")
	waitProjectFlowIdle(t, fixture.mgr, fixture.controller)

	fixture.mu.Lock()
	updateID, updateDir := fixture.updateID, fixture.updateDir
	registered := append([]string(nil), fixture.registered...)
	hits := fixture.serverHits
	fixture.mu.Unlock()
	if updateID != fixture.project.ID || updateDir != fixture.chosenDir {
		t.Fatalf("directory/update payload = %q %q", updateID, updateDir)
	}
	if len(registered) != 1 || registered[0] != fixture.chosenDir {
		t.Fatalf("workspace registrations = %v", registered)
	}
	if hits != 2 {
		t.Fatalf("server hits = %d, want directory/update plus authoritative list refresh", hits)
	}

	fixture.mgr.mu.Lock()
	flow := fixture.controller.flow
	fixture.mgr.mu.Unlock()
	if flow.err != nil {
		t.Fatalf("successful rebind stored failure %+v", flow.err)
	}
	if len(flow.listing.Projects) != 1 || flow.listing.Projects[0].CanonicalWorkingDirectory != fixture.chosenDir {
		t.Fatalf("listing did not refresh to rebound directory: %+v", flow.listing.Projects)
	}
}

func TestProjectRebindDirectoryCancelIsQuiet(t *testing.T) {
	fixture := newRebindFixture(t)
	fixture.choose = func() ([]string, error) { return nil, nil }
	fixture.controller.runAction("win", "rebind-directory", fixture.project.ID, "")
	waitProjectFlowIdle(t, fixture.mgr, fixture.controller)

	fixture.mu.Lock()
	hits := fixture.serverHits
	fixture.mu.Unlock()
	if hits != 0 {
		t.Fatalf("cancelled picker transmitted %d Project RPCs", hits)
	}
	fixture.mgr.mu.Lock()
	flow := fixture.controller.flow
	fixture.mgr.mu.Unlock()
	if flow.err != nil {
		t.Fatalf("cancelled picker created an error banner %+v", flow.err)
	}
	if flow.listing.Projects[0].CanonicalWorkingDirectory != fixture.oldDir {
		t.Fatal("cancelled picker changed Project state")
	}
}

func TestProjectRebindDirectoryHostRejectionIsHonest(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	fixture := newRebindFixture(t)
	fixture.reject.Store(true)
	fixture.controller.runAction("win", "rebind-directory", fixture.project.ID, "")
	waitProjectFlowIdle(t, fixture.mgr, fixture.controller)

	fixture.mgr.mu.Lock()
	fault := fixture.controller.flow.err
	listing := fixture.controller.flow.listing
	fixture.mgr.mu.Unlock()
	if got := fault.SentenceText(); got != "This Host cannot update a Project directory yet." {
		t.Fatalf("Host rejection copy = %q (fault %+v)", got, fault)
	}
	if listing.Projects[0].CanonicalWorkingDirectory != fixture.oldDir {
		t.Fatal("Host rejection changed the local Project listing")
	}
}

func TestNormalizeRebindDirectoryErrorUsesActionScopedCopy(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	for _, err := range []error{
		&pluginrpc.RPCError{Code: "project/unknown_command", Message: "unknown command"},
		&pluginrpc.HTTPError{StatusCode: 404, Plugin: "dsh-project", Method: "directory/update"},
		&pluginrpc.HTTPError{StatusCode: 405, Plugin: "dsh-project", Method: "directory/update"},
	} {
		normalized := normalizeRebindDirectoryError(err)
		if got := state.FaultOf(normalized).SentenceText(); got != "This Host cannot update a Project directory yet." {
			t.Fatalf("%T copy = %q", err, got)
		}
	}
	busy := normalizeRebindDirectoryError(&pluginrpc.RPCError{Code: "project/directory_busy", Message: "Stop background work before changing this Project directory."})
	if busy.Error() != "DIRECTORY_BUSY" {
		t.Fatalf("directory busy did not reduce to its stable code: %q", busy.Error())
	}
	if got := state.FaultOf(busy).SentenceText(); got != "Stop background work before changing this Project directory." {
		t.Fatalf("directory busy copy = %q", got)
	}
	missing := normalizeRebindDirectoryError(&pluginrpc.RPCError{Code: "project/directory_missing", Message: "This folder cannot be found."})
	if got := state.FaultOf(missing).SentenceText(); got != "This folder cannot be found. Choose an existing project folder." {
		t.Fatalf("directory missing copy = %q", got)
	}
}
