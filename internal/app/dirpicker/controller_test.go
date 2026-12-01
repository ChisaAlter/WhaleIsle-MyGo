package dirpicker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/dirpick"
	"whaleisle/internal/ui/i18n"
)

func awaitPicker(t *testing.T, predicate func() bool) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		if predicate() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("directory picker did not settle")
}

func browserRoot() api.DirectoryListing {
	return api.DirectoryListing{
		Path:    "/",
		Home:    "/",
		Crumbs:  []api.DirectoryListingCrumbsItem{{Name: "/", Path: "/"}},
		Entries: []api.DirectoryListingCrumbsItem{{Name: "Project", Path: "/project"}, {Name: "Other", Path: "/other"}},
	}
}

func browserProject() api.DirectoryListing {
	return api.DirectoryListing{
		Path:    "/project",
		Home:    "/",
		Crumbs:  []api.DirectoryListingCrumbsItem{{Name: "/", Path: "/"}, {Name: "Project", Path: "/project"}},
		Entries: []api.DirectoryListingCrumbsItem{{Name: "Deep", Path: "/project/deep"}},
	}
}

func browserFixture(t *testing.T, handle func(string, map[string]any) (any, error)) (*Controller, *session.Store, context.CancelFunc) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			RPCID   string
			Payload struct{ Args map[string]any }
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		if method != "directoryPicker/list" && method != "directoryPicker/createDirectory" {
			t.Errorf("unexpected endpoint %s", method)
		}
		value, err := handle(method, q.Payload.Args)
		result := map[string]any{"ok": true, "value": value}
		if err != nil {
			result = map[string]any{"ok": false, "error": map[string]any{"code": "directory-picker/unreadable", "message": err.Error()}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": result})
	}))
	t.Cleanup(srv.Close)
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
	sessions := session.New()
	sessions.Attach(client, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ctl := NewController(HostDeps{
		LifecycleContext: func() context.Context { return ctx },
		Client:           func() *dsh.Client { return client },
	})
	return ctl, sessions, cancel
}

func TestImmediateLoadingAndClose(t *testing.T) {
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ RPCID string }
		_ = json.NewDecoder(r.Body).Decode(&q)
		if r.URL.Path != "/api/directoryPicker/list" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		close(entered)
		<-r.Context().Done()
		close(canceled)
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": api.DirectoryListing{Path: "/late"}}})
	}))
	defer srv.Close()
	defer once.Do(func() { close(release) })
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
	sessions := session.New()
	sessions.Attach(client, nil)
	ctl := NewController(HostDeps{Client: func() *dsh.Client { return client }})
	ctl.Open(sessions, nil, "mention")
	st := ctl.Snapshot()
	if !st.Open || !ctl.IsOpen() || !st.Loading || st.Mode != "mention" {
		t.Fatal("directory picker waits for its first listing before opening")
	}
	awaitPicker(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	ctl.Close(nil)
	awaitPicker(t, func() bool {
		select {
		case <-canceled:
			return true
		default:
			return false
		}
	})
	once.Do(func() { close(release) })
	st = ctl.Snapshot()
	if st.Open || ctl.IsOpen() || st.Loading || st.Listing.Path != "" || st.HasCancel {
		t.Fatal("closed directory picker retained request or reopened")
	}
}

func TestSupersededNavigationKeepsLatestListing(t *testing.T) {
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			RPCID   string
			Payload struct{ Args map[string]any }
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		path, _ := q.Payload.Args["path"].(string)
		if path == "" {
			close(entered)
			<-r.Context().Done()
			close(canceled)
			<-release
			path = "/superseded"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": api.DirectoryListing{Path: path}}})
	}))
	defer srv.Close()
	defer once.Do(func() { close(release) })
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
	sessions := session.New()
	sessions.Attach(client, nil)
	ctl := NewController(HostDeps{Client: func() *dsh.Client { return client }})
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	ctl.Request(sessions, nil, "/fresh", "")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Listing.Path == "/fresh"
	})
	awaitPicker(t, func() bool {
		select {
		case <-canceled:
			return true
		default:
			return false
		}
	})
	once.Do(func() { close(release) })
	st := ctl.Snapshot()
	if !st.Open || st.Listing.Path != "/fresh" || st.Err != "" {
		t.Fatal("superseded directory scan overwrote its successor")
	}
}

func TestListingFailureAndCreateNavigation(t *testing.T) {
	created := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			RPCID   string
			Payload struct{ Args map[string]any }
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		value := any(api.DirectoryListing{Path: "/home", Entries: []api.DirectoryListingCrumbsItem{{Name: "project", Path: "/home/project"}}})
		if r.URL.Path == "/api/directoryPicker/createDirectory" {
			if q.Payload.Args["path"] != "/home" || q.Payload.Args["name"] != "child" {
				t.Errorf("wrong create target %+v", q.Payload.Args)
			}
			created <- struct{}{}
			value = "/home/child"
		} else if path, _ := q.Payload.Args["path"].(string); path == "/denied" {
			http.Error(w, "directory access denied", http.StatusForbidden)
			return
		} else if path != "" {
			value = api.DirectoryListing{Path: path}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer srv.Close()
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
	sessions := session.New()
	sessions.Attach(client, nil)
	ctl := NewController(HostDeps{Client: func() *dsh.Client { return client }})
	settled := func() bool { return !ctl.Snapshot().Loading }
	ctl.Open(sessions, nil, "")
	awaitPicker(t, settled)
	ctl.Request(sessions, nil, "/denied", "")
	awaitPicker(t, settled)
	st := ctl.Snapshot()
	if !st.Open || st.Err != errcopy.Sentence(errors.New("directory access denied")) || strings.Contains(st.Err, "directory access denied") || st.Listing.Path != "/home" {
		t.Fatalf("failed navigation lost previous listing or error: %+v %s", st.Listing, st.Err)
	}
	ctl.Request(sessions, nil, "/home", "child")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Browser.Creating && !st.Loading
	})
	st = ctl.Snapshot()
	if len(created) != 1 || st.Listing.Path != "/home/child" || st.Err != "" {
		t.Fatalf("create did not select returned Host directory: %+v %s", st.Listing, st.Err)
	}
}

func TestHostChangeIgnoresOldListing(t *testing.T) {
	entered, release, responded := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ RPCID string }
		_ = json.NewDecoder(r.Body).Decode(&q)
		close(entered)
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": api.DirectoryListing{Path: "/old-host"}}})
		close(responded)
	}))
	defer srv.Close()
	defer once.Do(func() { close(release) })
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
	sessions := session.New()
	sessions.Attach(client, nil)
	ctl := NewController(HostDeps{Client: func() *dsh.Client { return client }})
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	sessions.Attach(&dsh.Client{}, nil)
	once.Do(func() { close(release) })
	awaitPicker(t, func() bool {
		select {
		case <-responded:
			return true
		default:
			return false
		}
	})
	if frame, ok := ctl.PrepareFrame(sessions, nil, "system", false, nil); ok || frame != nil {
		t.Fatal("replacement Host kept prior picker frame open")
	}
	st := ctl.Snapshot()
	if st.Open || st.Listing.Path != "" || st.Loading {
		t.Fatal("replacement Host inherited prior listing")
	}
}

func TestMillerSelectAdvanceAndAnchoredNavigation(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	ctl, sessions, _ := browserFixture(t, func(method string, args map[string]any) (any, error) {
		path, _ := args["path"].(string)
		if path == "/project" {
			once.Do(func() { close(entered); <-release })
			return browserProject(), nil
		}
		if path == "/project/deep" {
			return api.DirectoryListing{Path: path, Home: "/", Crumbs: []api.DirectoryListingCrumbsItem{{Path: "/"}, {Path: "/project"}, {Path: path}}}, nil
		}
		return browserRoot(), nil
	})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})
	ctl.Select(sessions, nil, api.DirectoryListingCrumbsItem{Name: "Project", Path: "/project"}, false)
	awaitPicker(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	st := ctl.Snapshot()
	if !st.Loading || st.Browser.Selected == nil || st.Browser.Selected.Path != "/project" || st.Browser.Child != nil || st.Browser.Parent.Path != "/" {
		t.Fatal("left pick did not immediately split and acknowledge selection")
	}
	close(release)
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return st.Browser.Child != nil && st.Browser.Child.Path == "/project"
	})
	ctl.Select(sessions, nil, api.DirectoryListingCrumbsItem{Name: "Deep", Path: "/project/deep"}, true)
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Child != nil && st.Browser.Child.Path == "/project/deep"
	})
	st = ctl.Snapshot()
	if st.Browser.Parent.Path != "/project" || st.Browser.Selected.Path != "/project/deep" {
		t.Fatal("right pick did not move child into parent column")
	}
	ctl.Request(sessions, nil, "/project", "")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent.Path == "/" && st.Browser.Child != nil && st.Browser.Child.Path == "/project"
	})
}

func TestParentWaitAndLateUpgrade(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	ctl, sessions, _ := browserFixture(t, func(method string, args map[string]any) (any, error) {
		if args["path"] == "/" {
			once.Do(func() { close(entered); <-release })
			return browserRoot(), nil
		}
		return browserProject(), nil
	})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil && st.Browser.Parent.Path == "/project" && st.Browser.Selected == nil
	})
	close(release)
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return st.Browser.Parent.Path == "/" && st.Browser.Selected != nil && st.Browser.Child != nil
	})
}

func TestTypedPreviewWaitsBothLegsAndCancelKeepsLanding(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	ctl, sessions, _ := browserFixture(t, func(method string, args map[string]any) (any, error) {
		path, _ := args["path"].(string)
		if path == "/project/" {
			return browserProject(), nil
		}
		if path == "/" {
			once.Do(func() { close(entered); <-release })
		}
		return browserRoot(), nil
	})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})
	ctl.BeginPath(sessions, nil)
	ctl.EditPath(sessions, nil, "/project/De")
	awaitPicker(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	timer := time.NewTimer(230 * time.Millisecond)
	<-timer.C
	st := ctl.Snapshot()
	if !st.Loading || st.Browser.Parent.Path != "/" || st.Browser.Child != nil {
		t.Fatal("draft preview flashed target alone before parent leg")
	}
	close(release)
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Child != nil
	})
	st = ctl.Snapshot()
	prefix, ok := st.Browser.Prefix()
	if st.Browser.PathDraft == nil || *st.Browser.PathDraft != "/project/De" || !ok || prefix != "De" {
		t.Fatal("preview lost draft or canonicalized prefix binding")
	}
	ctl.CancelPath(sessions, nil)
	st = ctl.Snapshot()
	if st.Browser.PathDraft != nil || st.Browser.Child == nil || st.Browser.Child.Path != "/project" {
		t.Fatal("path cancellation undid already-landed panes")
	}
}

func TestCreateFailureRetryRawNameAndLanding(t *testing.T) {
	const name = " child "
	var creates atomic.Int32
	ctl, sessions, _ := browserFixture(t, func(method string, args map[string]any) (any, error) {
		if method == "directoryPicker/createDirectory" {
			if args["path"] != "/" || args["name"] != name {
				t.Errorf("create changed raw Host arguments %+v", args)
			}
			if creates.Add(1) == 1 {
				return nil, fmt.Errorf("the folder could not be created")
			}
			return "/ child ", nil
		}
		if args["path"] == "/ child " {
			return api.DirectoryListing{Path: "/ child ", Home: "/"}, nil
		}
		return browserRoot(), nil
	})
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})
	ctl.Create(sessions, nil, "/", name)
	awaitPicker(t, func() bool { return !ctl.Snapshot().Browser.Creating })
	st := ctl.Snapshot()
	if st.Browser.FolderDraft == nil || *st.Browser.FolderDraft != name || st.Browser.CreateError == "" || st.Browser.CreateError == "the folder could not be created" || st.Err != "" {
		t.Fatal("create failure lost raw draft, Host message or nested ownership")
	}
	ctl.Create(sessions, nil, "/", name)
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Child != nil && st.Browser.Child.Path == "/ child "
	})
	st = ctl.Snapshot()
	if creates.Load() != 2 || st.Browser.Parent.Path != "/" || st.Browser.Selected.Name != name || st.Browser.FolderDraft != nil || st.Browser.Creating {
		t.Fatal("create retry did not relist parent and select created child")
	}
}

func TestEnteredPathPreservesWhitespaceAndErrorsStaySilentForPreview(t *testing.T) {
	var entered atomic.Bool
	ctl, sessions, _ := browserFixture(t, func(method string, args map[string]any) (any, error) {
		path, _ := args["path"].(string)
		if path == "/trailing " {
			entered.Store(true)
			return api.DirectoryListing{Path: path, Home: "/"}, nil
		}
		if path == "/denied/" {
			return nil, fmt.Errorf("preview unavailable")
		}
		if path != "" {
			t.Errorf("unexpected rewritten path %q", path)
		}
		return browserRoot(), nil
	})
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})
	ctl.BeginPath(sessions, nil)
	ctl.EditPath(sessions, nil, "/denied/name")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return st.Browser.ScanWindow >= 2 && !st.Loading
	})
	st := ctl.Snapshot()
	if st.Err != "" || st.Browser.Parent.Path != "/" || st.Browser.PathDraft == nil {
		t.Fatal("failed speculative path scan replaced panes or surfaced an error")
	}
	ctl.Request(sessions, nil, "/trailing ", "")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Listing.Path == "/trailing "
	})
	if !entered.Load() {
		t.Fatal("submitted path was trimmed before Host")
	}
}

func TestClosedCreationCannotRepopulateReopenedFlow(t *testing.T) {
	entered, release, responded := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	var lists atomic.Int32
	ctl, sessions, _ := browserFixture(t, func(method string, args map[string]any) (any, error) {
		if method == "directoryPicker/createDirectory" {
			close(entered)
			<-release
			defer close(responded)
			return "/late-created", nil
		}
		lists.Add(1)
		if args["path"] != nil {
			t.Errorf("old create issued follow-up after close: %+v", args)
		}
		return browserRoot(), nil
	})
	defer once.Do(func() { close(release) })
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})
	ctl.mu.Lock()
	ctl.browser.ShowHidden = true
	ctl.mu.Unlock()
	ctl.Create(sessions, nil, "/", "late")
	awaitPicker(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	ctl.Close(nil)
	ctl.Open(sessions, nil, "mention")
	once.Do(func() { close(release) })
	awaitPicker(t, func() bool {
		select {
		case <-responded:
			return true
		default:
			return false
		}
	})
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})
	st := ctl.Snapshot()
	if !st.Open || st.Mode != "mention" || st.Browser.ShowHidden || st.Browser.Creating || st.Browser.FolderDraft != nil || st.Browser.Selected != nil || lists.Load() != 2 {
		t.Fatal("old creation contaminated freshly reopened browser")
	}
}

func TestRenderMergePreservesSameRequestCommit(t *testing.T) {
	root := browserRoot()
	draft := "original draft"
	ctl := NewController(HostDeps{})
	ctl.SetState(State{
		Open: true,
		Browser: dirpick.BrowserState{
			Parent:      &root,
			FolderDraft: &draft,
			FocusEdit:   true,
		},
	})
	sessions := session.New()
	op := ctl.beginScan(sessions, nil)
	if op == nil {
		t.Fatal("could not capture picker scope")
	}
	defer op.finish()
	before := ctl.Snapshot().Browser
	edited := before.Clone()
	edited.ShowHidden = true
	*edited.FolderDraft = "typed in stale frame"
	edited.FocusEdit = false
	child := browserProject()
	if !op.commit(func(b *dirpick.BrowserState) {
		b.Child = &child
		b.Creating = true
		b.CreateError = "new Host failure"
		b.FocusEdit = true
		ctl.loading = false
	}) {
		t.Fatal("same-request completion rejected")
	}
	ctl.MergeUI(op.request, before, edited)
	st := ctl.Snapshot()
	if st.Browser.Child != &child || !st.Browser.Creating || st.Browser.CreateError != "new Host failure" || !st.Browser.FocusEdit || *st.Browser.FolderDraft != "original draft" || !st.Browser.ShowHidden {
		t.Fatal("render merge lost same-request Host state or UI toggle")
	}
	op.commit(func(b *dirpick.BrowserState) { b.Creating = false })
	before = ctl.Snapshot().Browser
	edited = before.Clone()
	edited.FolderDraft = nil
	edited.CreateError = ""
	edited.PathHadFocus = true
	ctl.MergeUI(op.request, before, edited)
	st = ctl.Snapshot()
	if st.Browser.FolderDraft != nil || st.Browser.CreateError != "" || st.Browser.Child != &child || !st.Browser.PathHadFocus {
		t.Fatal("UI nested cancel did not merge independently of Host panes")
	}
}

func TestEditPathCancelsOnLifecycleShutdown(t *testing.T) {
	var previewCalls atomic.Int32
	ctl, sessions, cancelLifecycle := browserFixture(t, func(method string, args map[string]any) (any, error) {
		if path, _ := args["path"].(string); path == "/project/" {
			previewCalls.Add(1)
			return browserProject(), nil
		}
		return browserRoot(), nil
	})
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})
	ctl.BeginPath(sessions, nil)
	ctl.EditPath(sessions, nil, "/project/De")
	cancelLifecycle()
	awaitPicker(t, func() bool { return !ctl.Snapshot().HasCancel })
	time.Sleep(300 * time.Millisecond)
	if got := previewCalls.Load(); got != 0 {
		t.Fatalf("preview scan ran after lifecycle shutdown: calls=%d", got)
	}
}

func TestConcurrentCreateAdmitsSingleFlight(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })

	var creates atomic.Int32
	ctl, sessions, _ := browserFixture(t, func(method string, args map[string]any) (any, error) {
		if method == "directoryPicker/createDirectory" {
			creates.Add(1)
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			return "/single-flight", nil
		}
		if args["path"] == "/single-flight" {
			return api.DirectoryListing{Path: "/single-flight", Home: "/"}, nil
		}
		return browserRoot(), nil
	})
	ctl.Open(sessions, nil, "workspace")
	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})

	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ctl.Create(sessions, nil, "/", "single-flight")
		}()
	}
	close(start)
	wg.Wait()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("createDirectory RPC never started")
	}
	releaseOnce.Do(func() { close(release) })

	awaitPicker(t, func() bool {
		st := ctl.Snapshot()
		return !st.Browser.Creating && !st.Loading && st.Browser.Child != nil
	})
	if got := creates.Load(); got != 1 {
		t.Fatalf("concurrent Create admitted %d flights, want 1", got)
	}
}

func TestSetNativeModePersistsAndOpenNativeValidatesAgainstHost(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)

	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			RPCID   string
			Payload struct{ Args map[string]any }
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		path, _ := q.Payload.Args["path"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":  "server-response",
			"rpcId": q.RPCID,
			"result": map[string]any{
				"ok":    true,
				"value": api.DirectoryListing{Path: path, Home: "/"},
			},
		})
	}))
	defer srv.Close()

	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
	sessions := session.New()
	sessions.Attach(client, nil)

	picked := make(chan string, 1)
	ctl := NewController(HostDeps{
		Config:              func() *config.Store { return cfg },
		Client:              func() *dsh.Client { return client },
		NativeModeSupported: func() bool { return true },
		WindowAlive:         func(win any) bool { return win != nil },
		UpdateWindow: func(_ any, fn func()) {
			if fn != nil {
				fn()
			}
		},
		OpenNativeDialog: func(_ any, _, _ string) ([]string, error) {
			return []string{"/workspace/chosen"}, nil
		},
	})

	root := browserRoot()
	ctl.SetState(State{
		Open:           true,
		Mode:           "workspace",
		HostGeneration: sessions.ComposerHostGeneration(),
		Browser:        dirpick.BrowserState{Parent: &root},
	})
	ctl.SetNativeMode(sessions, "fake-win", true)
	st := ctl.Snapshot()
	if st.Err != "" || !st.Browser.UseNative || !cfg.Get().DirectoryPickerUseNative {
		t.Fatalf("SetNativeMode failed: err=%q useNative=%v cfg=%v", st.Err, st.Browser.UseNative, cfg.Get().DirectoryPickerUseNative)
	}

	ctl.OpenNative(sessions, "fake-win", func(mode, path string) {
		if mode == "workspace" {
			picked <- path
		}
	})
	select {
	case got := <-picked:
		if got != "/workspace/chosen" {
			t.Fatalf("picked %q, want /workspace/chosen", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OpenNative did not deliver picked path")
	}
	if ctl.IsOpen() {
		t.Fatal("OpenNative left picker open after picking")
	}
}
