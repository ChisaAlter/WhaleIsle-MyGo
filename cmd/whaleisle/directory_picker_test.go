package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/app/dirpicker"
	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/dirpick"
	"whaleisle/internal/ui/i18n"
)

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

func awaitDirectoryPicker(t *testing.T, predicate func() bool) {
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

func directoryBrowserFixture(t *testing.T, handle func(string, map[string]any) (any, error)) (*mainState, *session.Store) {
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
	return &mainState{dshClient: client}, sessions
}

func TestDirectoryPickerRemoteTabPreservesLocalLanding(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.New()
	root := browserRoot()
	s := &mainState{cfgStore: cfg, remoteMachines: remotestore.New()}
	s.dirPickerController().SetState(dirpicker.State{
		Open: true,
		Mode: "workspace",
		Browser: dirpick.BrowserState{
			Parent:     &root,
			ShowHidden: true,
		},
	})
	tt := ui.NewTester(func(c *ui.Context) { s.directoryPickerView(c, nil, sessions, "system", false, nil) }, 900, 700)
	if err := tt.Click("Remote"); err != nil {
		t.Fatal(err)
	}
	st := s.dirPickerController().Snapshot()
	if !st.Browser.Remote || !st.Browser.ShowHidden || st.Browser.Parent != &root {
		t.Fatal("remote page discarded local directory state")
	}
	saveSettingsSectionEvidence(t, tt, "workspace-remote-tab")
	if err := tt.Click("Local"); err != nil {
		t.Fatal(err)
	}
	st = s.dirPickerController().Snapshot()
	if st.Browser.Remote || st.Browser.Parent != &root || !st.Browser.ShowHidden {
		t.Fatal("local page did not restore its original landing")
	}
}

func TestDirectoryPickerRetryUsesFailedPath(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	for _, target := range []string{"", "/unavailable"} {
		t.Run("failed-path="+target, func(t *testing.T) {
			var targetCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					RPCID   string
					Payload struct{ Args map[string]any }
				}
				_ = json.NewDecoder(r.Body).Decode(&q)
				path, _ := q.Payload.Args["path"].(string)
				if path == target && targetCalls.Add(1) == 1 {
					http.Error(w, "temporary scan failure", http.StatusServiceUnavailable)
					return
				}
				if path == "" {
					path = "/home"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": api.DirectoryListing{Path: path}}})
			}))
			defer srv.Close()
			client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
			sessions := session.New()
			sessions.Attach(client, nil)
			s := &mainState{dshClient: client}
			settled := func() bool { return !s.dirPickerController().Snapshot().Loading }
			s.openDirectoryPicker(sessions, nil, "workspace")
			awaitDirectoryPicker(t, settled)
			if target != "" {
				// Keep the successful home listing visible while navigation fails.
				s.dirPickerController().Request(sessions, nil, target, "")
				awaitDirectoryPicker(t, settled)
			}
			st := s.dirPickerController().Snapshot()
			failed := st.Err != "" && st.Path == target
			retained := st.Listing.Path
			if !failed || target != "" && retained != "/home" || target == "" && retained != "" {
				t.Fatalf("failed scan lost retry target or old listing: target=%q listing=%q", target, retained)
			}
			tt := ui.NewTester(func(c *ui.Context) { s.directoryPickerView(c, nil, sessions, "system", false, nil) }, 900, 700)
			if err := tt.Click("Retry"); err != nil {
				t.Fatal(err)
			}
			awaitDirectoryPicker(t, settled)
			want := target
			if want == "" {
				want = "/home"
			}
			st = s.dirPickerController().Snapshot()
			if targetCalls.Load() != 2 || st.Err != "" || st.Listing.Path != want {
				t.Fatalf("retry used retained listing instead of attempted path: calls=%d listing=%q error=%q", targetCalls.Load(), st.Listing.Path, st.Err)
			}
		})
	}
}

func TestDirectoryPickerModalBoundsAndEscape(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	for _, size := range [][2]int{{1000, 700}, {420, 300}} {
		s := &mainState{}
		s.dirPickerController().SetState(dirpicker.State{Open: true, Loading: true})
		sessions := session.New()
		tt := ui.NewTester(func(c *ui.Context) { s.directoryPickerView(c, nil, sessions, "system", false, nil) }, size[0], size[1])
		closeButton, ok := tt.Find("Cancel")
		if !ok || closeButton.X < 24 || closeButton.Y < 24 || closeButton.X+closeButton.W > float32(size[0]-24) || closeButton.Y+closeButton.H > float32(size[1]-24) {
			t.Fatalf("close escaped viewport budget at %v: %+v", size, closeButton)
		}
		if tt.HasText(i18n.T(i18n.KeyDirPickEmpty)) {
			t.Fatal("loading dialog presents a false empty listing")
		}
		tt.Key(0, ui.KeyEscape)
		st := s.dirPickerController().Snapshot()
		if st.Open || st.Loading {
			t.Fatal("Escape failed to dismiss loading directory picker")
		}
	}
}

func TestDirectoryBrowserEditorEscapeMaskAndNestedEscapeOwnership(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	root := browserRoot()
	draft := "/"
	s := &mainState{}
	s.dirPickerController().SetState(dirpicker.State{
		Open: true,
		Browser: dirpick.BrowserState{
			Parent:    &root,
			PathDraft: &draft,
			FocusPath: true,
		},
	})
	sessions := session.New()
	tt := ui.NewTester(func(c *ui.Context) { s.directoryPickerView(c, nil, sessions, "system", false, nil) }, 900, 700)
	st := s.dirPickerController().Snapshot()
	if !st.Open || st.Browser.PathDraft == nil {
		t.Fatalf("editor lost during initial modal focus: open=%v browser=%+v", st.Open, st.Browser)
	}
	tt.Key(0, ui.KeyEscape)
	st = s.dirPickerController().Snapshot()
	if !st.Open || st.Browser.PathDraft != nil {
		t.Fatalf("Escape closed browser instead of its path editor: open=%v browser=%+v", st.Open, st.Browser)
	}
	if err := tt.Click("Edit path"); err != nil {
		t.Fatal(err)
	}
	tt.ClickAt(4, 4)
	if s.dirPickerOpen() {
		t.Fatal("mask click canceled only the path instead of closing browser")
	}
	s.dirPickerController().SetState(dirpicker.State{
		Open: true,
		Browser: dirpick.BrowserState{
			Parent:      &root,
			FolderDraft: &draft,
		},
	})
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	st = s.dirPickerController().Snapshot()
	if !st.Open || st.Browser.FolderDraft != nil {
		t.Fatal("nested Escape escaped both modal layers")
	}
}

func TestDirectoryPickerNativeModeAndWorkspacePersistMergeExternalConfigEdit(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) { c.SidebarWidth = 280 }); err != nil {
		t.Fatal(err)
	}
	other, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Update(func(c *config.Config) { c.SidebarWidth = 312 }); err != nil {
		t.Fatal(err)
	}
	root := browserRoot()
	sessions := session.New()

	// Unsupported platform seam: SetNativeMode must be a no-op and leave config untouched.
	unsupported := &mainState{
		cfgStore:                     cfg,
		dirPickerNativeModeSupported: func() bool { return false },
	}
	unsupported.dirPickerController().SetState(dirpicker.State{
		Open:    true,
		Mode:    "workspace",
		Browser: dirpick.BrowserState{Parent: &root},
	})
	unsupported.dirPickerController().SetNativeMode(sessions, nil, true)
	if st := unsupported.dirPickerController().Snapshot(); st.Err != "" || st.Browser.UseNative || cfg.Get().DirectoryPickerUseNative {
		t.Fatalf("unsupported native mode modified state or config: useNative=%v err=%q cfg=%+v", st.Browser.UseNative, st.Err, cfg.Get())
	}

	s := &mainState{
		cfgStore:                     cfg,
		dirPickerNativeModeSupported: func() bool { return true },
	}
	s.dirPickerController().SetState(dirpicker.State{
		Open:    true,
		Mode:    "workspace",
		Browser: dirpick.BrowserState{Parent: &root},
	})
	s.dirPickerController().SetNativeMode(sessions, nil, true)
	st := s.dirPickerController().Snapshot()
	if st.Err != "" || !st.Browser.UseNative || !cfg.Get().DirectoryPickerUseNative || cfg.Get().SidebarWidth != 312 {
		t.Fatalf("native mode failed or clobbered external config: useNative=%v err=%q cfg=%+v", st.Browser.UseNative, st.Err, cfg.Get())
	}
	if err := other.Merge(func(c *config.Config) { c.TerminalHeight = 300 }); err != nil {
		t.Fatal(err)
	}
	if err := s.persistRegisteredWorkspace(`C:\AI\WhaleIsle-MyGo`); err != nil {
		t.Fatalf("persistRegisteredWorkspace after external config edit: %v", err)
	}
	reloaded, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Get()
	if !got.DirectoryPickerUseNative || got.Workspace != `C:\AI\WhaleIsle-MyGo` || got.SidebarWidth != 312 || got.TerminalHeight != 300 {
		t.Fatalf("merged config lost fields: %+v", got)
	}
}

func TestDirectoryPickerEditPathCancelsOnLifecycleShutdown(t *testing.T) {
	var previewCalls atomic.Int32
	s, sessions := directoryBrowserFixture(t, func(method string, args map[string]any) (any, error) {
		if path, _ := args["path"].(string); path == "/project/" {
			previewCalls.Add(1)
			return browserProject(), nil
		}
		return browserRoot(), nil
	})
	s.openDirectoryPicker(sessions, nil, "workspace")
	awaitDirectoryPicker(t, func() bool {
		st := s.dirPickerController().Snapshot()
		return !st.Loading && st.Browser.Parent != nil
	})

	s.dirPickerController().BeginPath(sessions, nil)
	s.dirPickerController().EditPath(sessions, nil, "/project/De")

	s.mu.Lock()
	cancelLifecycle := s.lifecycleCancel
	s.mu.Unlock()
	if cancelLifecycle == nil {
		t.Fatal("EditPath did not attach to mainState lifecycle context")
	}
	cancelLifecycle()

	awaitDirectoryPicker(t, func() bool {
		return !s.dirPickerController().Snapshot().HasCancel
	})
	time.Sleep(300 * time.Millisecond)
	if got := previewCalls.Load(); got != 0 {
		t.Fatalf("preview scan ran after lifecycle shutdown: calls=%d", got)
	}
}
