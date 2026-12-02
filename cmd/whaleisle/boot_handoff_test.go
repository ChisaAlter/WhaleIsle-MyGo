package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/app/startup"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/media"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/store/session"
	settingsstore "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/boot"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func bootHandoffWallpaperDataURL(t *testing.T, c color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

type bootHandoffFakeHost struct {
	workspace      string
	wallpaperURL   string
	releaseDesc    chan struct{}
	releaseFollow  chan struct{}
	releaseCatalog chan struct{}
	listFail       atomic.Bool

	mu                  sync.Mutex
	descStarted         chan struct{}
	modelCatalogStarted chan struct{}
}

func newBootHandoffFakeHost(workspace, wallpaperURL string, gateDescribe, gateFollow bool) *bootHandoffFakeHost {
	h := &bootHandoffFakeHost{
		workspace:           workspace,
		wallpaperURL:        wallpaperURL,
		releaseDesc:         make(chan struct{}),
		releaseFollow:       make(chan struct{}),
		releaseCatalog:      make(chan struct{}),
		descStarted:         make(chan struct{}, 4),
		modelCatalogStarted: make(chan struct{}, 4),
	}
	close(h.releaseCatalog)
	if !gateDescribe {
		close(h.releaseDesc)
	}
	if !gateFollow {
		close(h.releaseFollow)
	}
	return h
}

func (h *bootHandoffFakeHost) serveHTTP(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			ctx := r.Context()
			var wsMu sync.Mutex
			writeFrame := func(frame dsh.ServerFrame) {
				wsMu.Lock()
				defer wsMu.Unlock()
				_ = wsjson.Write(ctx, c, frame)
			}
			for {
				var f dsh.ClientFrame
				if wsjson.Read(ctx, c, &f) != nil {
					return
				}
				if f.Type != dsh.FrameOpen {
					continue
				}
				switch f.Endpoint {
				case "workspace/follow":
					val, _ := json.Marshal(map[string]any{
						"type": "baseline",
						"value": map[string]any{
							"scratchCwd": h.workspace,
							"items": []map[string]any{{
								"workspaceId": "ws-default",
								"path":        h.workspace,
								"sessionIds":  []string{"auto-first", "saved-target"},
							}},
							"pinnedSessionIds":   []string{},
							"archivedSessionIds": []string{},
						},
					})
					writeFrame(dsh.ServerFrame{Type: dsh.FrameItem, StreamID: f.StreamID, Value: val})
				case "session/follow":
					go func(streamID string, payload json.RawMessage) {
						select {
						case <-h.releaseFollow:
						case <-ctx.Done():
							return
						}
						var req struct {
							SessionID string `json:"sessionId"`
						}
						_ = json.Unmarshal(payload, &req)
						val, _ := json.Marshal(map[string]any{
							"type": "snapshot",
							"records": []map[string]any{{
								"type": "event",
								"event": map[string]any{
									"seq":  1,
									"type": "message/user",
									"data": map[string]any{"content": "restored history for " + req.SessionID},
								},
							}},
						})
						writeFrame(dsh.ServerFrame{Type: dsh.FrameItem, StreamID: streamID, Value: val})
					}(f.StreamID, f.Payload)
				}
			}
		}

		var req struct {
			Method string `json:"method"`
			RPCID  string `json:"rpcId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		method := req.Method
		if method == "" && strings.HasPrefix(r.URL.Path, "/api/") {
			method = strings.TrimPrefix(r.URL.Path, "/api/")
		}
		var value any = map[string]any{}
		switch method {
		case "workspace/initializeDefault":
			value = map[string]any{"workspaceId": "ws-default", "path": h.workspace}
		case "session/list":
			if h.listFail.Load() {
				http.Error(w, "list unavailable", http.StatusBadRequest)
				return
			}
			value = map[string]any{
				"items": []map[string]any{
					{"sessionId": "auto-first", "cwd": h.workspace, "updatedAt": 100},
					{"sessionId": "saved-target", "cwd": h.workspace, "updatedAt": 90},
				},
			}
		case "settings/describe":
			select {
			case h.descStarted <- struct{}{}:
			default:
			}
			select {
			case <-h.releaseDesc:
			case <-r.Context().Done():
				return
			}
			value = map[string]any{
				"hasDocument": true,
				"writable":    true,
				"namespaces": []map[string]any{{
					"ns":       "ui-theme",
					"revision": 1,
					"schema":   map[string]any{"type": "object"},
					"value": map[string]any{
						"preference":       "dark",
						"backgroundEffect": "none",
						"wallpaperBlur":    0,
						"wallpaperPixel":   0,
						"transparent":      true,
						"wallpaperImage":   h.wallpaperURL,
					},
				}},
			}
		case "session/initializeDefaultModel":
			value = map[string]any{}
		case "session/modelCatalog":
			select {
			case h.modelCatalogStarted <- struct{}{}:
			default:
			}
			select {
			case <-h.releaseCatalog:
			case <-r.Context().Done():
				return
			}
			value = map[string]any{
				"default": map[string]any{"provider": "deepseek-official", "model": "deepseek-chat"},
				"groups": []map[string]any{{
					"id":   "deepseek-official",
					"name": "DeepSeek",
					"models": []map[string]any{{
						"id":   "deepseek-chat",
						"name": "DeepSeek Chat",
					}},
				}},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.RPCID,
			"result": map[string]any{"ok": true, "value": value},
		})
	}))
}

func waitBootCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func setupBootHandoffState(t *testing.T, host *bootHandoffFakeHost) (*mainState, *session.Store, *settingsstore.Store, *dsh.Client, *media.Service) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv(paths.EnvUserData, dir)

	prevTheme := theme.CurrentPreferences()
	prevMinimal := renderpolicy.Minimal()
	prevGlass := renderpolicy.Glass()
	renderpolicy.SetMinimal(false)
	renderpolicy.SetGlass(true)
	svc := media.Init(media.Config{Workers: -1})
	t.Cleanup(func() {
		media.Init(media.Config{})
		theme.SetPreferences(prevTheme)
		chrome.ConfigureBackdrop("", wallpapers.Defaults())
		renderpolicy.SetMinimal(prevMinimal)
		renderpolicy.SetGlass(prevGlass)
	})

	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) {
		c.Workspace = host.workspace
		c.Theme = "dark"
		c.WallpaperPath = ""
	}); err != nil {
		t.Fatal(err)
	}

	srv := host.serveHTTP(t)
	t.Cleanup(srv.Close)

	client := dsh.NewGenerationClient(dsh.Endpoint{Origin: srv.URL})
	t.Cleanup(client.Close)
	mux := &dsh.Mux{Endpoint: client.Endpoint, HTTP: client.HTTP}
	t.Cleanup(func() { _ = mux.Close() })

	sessions := session.New()
	setStore := settingsstore.New()
	s := &mainState{
		cfgStore:             cfg,
		sessions:             sessions,
		settings:             setStore,
		dshMuxReady:          true,
		bootStatus:           harness.Status{State: harness.Ready},
		coldLoading:          true,
		themeID:              startupTheme(cfg.Get(), "dark", true),
		resumePendingSession: "saved-target",
		resumeWorkspace:      host.workspace,
	}
	s.seedDesktopDraft()
	t.Cleanup(func() { _ = s.flushPendingConfigWrites() })

	sessions.Attach(client, func() { s.recordStartupWorkspaceReady(sessions) })
	t.Cleanup(sessions.Detach)
	sessions.AttachMux(mux)
	sessions.SetWorkspaceCwd(host.workspace)
	setStore.Attach(client, nil)
	t.Cleanup(setStore.Detach)
	return s, sessions, setStore, client, svc
}

func TestColdLoadingStaysUpUntilWorkbenchBaseline(t *testing.T) {
	ws := t.TempDir()
	host := newBootHandoffFakeHost(ws, "", false, false)
	s, sessions, _, client, _ := setupBootHandoffState(t, host)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := sessions.BeginEvents(ctx, client)
	sessions.FollowWorkspace(ctx)
	waitBootCondition(t, "workspace ready before baseline", func() bool {
		snap := sessions.Snapshot()
		return snap.ClientReady && snap.WorkspaceReady && !snap.ListLoading
	})
	if sessions.WorkbenchBaseline() {
		t.Fatal("expected WorkbenchBaseline() == false before InitializeDefaultWorkspace and OnEventsReady")
	}

	s.recordStartupWorkspaceReady(sessions)
	if !s.coldLoading {
		t.Fatal("recordStartupWorkspaceReady lowered coldLoading before WorkbenchBaseline()")
	}
	if !s.bootPageCovers() {
		t.Fatal("bootPageCovers() turned false before WorkbenchBaseline()")
	}

	start := time.Unix(1000, 0)
	tt := ui.NewTester(func(c *ui.Context) {
		if s.paintColdLoading(c) {
			return
		}
		ui.Box(c).Fill().Background(ui.RGB(255, 0, 0))
	}, 240, 140)
	tt.SetTime(start)
	if !s.coldLoading {
		t.Fatal("paintColdLoading lowered coldLoading while WorkspaceReady && !ListLoading lacked WorkbenchBaseline()")
	}

	// Now complete the authoritative events generation baseline.
	sessions.InitializeDefaultWorkspace(ctx)
	sessions.OnEventsReady(owner)
	waitBootCondition(t, "WorkbenchBaseline", sessions.WorkbenchBaseline)
	s.recordStartupWorkspaceReady(sessions)
	if s.bootPageCovers() {
		t.Fatal("bootPageCovers() stayed true after WorkbenchBaseline armed cold handoff")
	}
}

func TestColdHandoffWaitsForHostSettingsWallpaperAndHistoryThenRevealsOnFirstFrame(t *testing.T) {
	ws := t.TempDir()
	wallURL := bootHandoffWallpaperDataURL(t, color.RGBA{R: 30, G: 110, B: 235, A: 255})
	host := newBootHandoffFakeHost(ws, wallURL, true, true)
	s, sessions, setStore, client, svc := setupBootHandoffState(t, host)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := sessions.BeginEvents(ctx, client)
	sessions.FollowWorkspace(ctx)
	setStore.EnsureLoaded(ctx)
	sessions.InitializeDefaultWorkspace(ctx)
	sessions.OnEventsReady(owner)
	waitBootCondition(t, "WorkbenchBaseline", sessions.WorkbenchBaseline)

	var firstWorkbenchFrame struct {
		seen                 bool
		hostAccepted         bool
		hostWallpaper        string
		selectedID           string
		historyReady         bool
		wallpaperReadyOnDraw bool
		revealActive         bool
	}

	start := time.Unix(2000, 0)
	tt := ui.NewTester(func(c *ui.Context) {
		if s.paintColdLoading(c) {
			return
		}
		defer s.paintBootReveal(c)
		s.syncHostAppearance()
		s.restoreResumeSelection()
		draw := s.wallpaperPainter(s.currentWallpaperConfigPath(), true, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(draw)
		if !firstWorkbenchFrame.seen {
			firstWorkbenchFrame.seen = true
			snap := sessions.Snapshot()
			firstWorkbenchFrame.hostAccepted = s.hostAppearanceAccepted
			firstWorkbenchFrame.hostWallpaper = s.hostWallpaperImage
			firstWorkbenchFrame.selectedID = snap.SelectedID
			firstWorkbenchFrame.historyReady = snap.HistoryReady && !snap.HistoryLoading
			prefs := wallpapers.Defaults()
			if g := s.wallpaperEditor(); g != nil {
				prefs = g.EffectivePreferences()
			}
			firstWorkbenchFrame.wallpaperReadyOnDraw = chrome.PrewarmWallpaper(s.resolvedWallpaperPathFor(s.currentWallpaperConfigPath(), prefs), prefs, 240, 140)
		}
	}, 240, 140)
	tt.SetTime(start)

	// Gate 1: WorkbenchBaseline reached, but Host settings not described and
	// resumed session history still loading -> boot page must stay up.
	if !s.coldLoading || firstWorkbenchFrame.seen {
		t.Fatalf("handoff fired before Host settings/history settled: coldLoading=%v seen=%v", s.coldLoading, firstWorkbenchFrame.seen)
	}
	if s.bootReveal.Active() {
		t.Fatal("bootReveal started while coldLoading was still true")
	}
	if got := sessions.SelectedSessionID(); got != "saved-target" {
		t.Fatalf("restoreResumeSelection did not select saved-target while boot page was up: got %q", got)
	}

	// Release Host settings/describe and session/follow history, while keeping
	// wallpaper decode queued (media.Pending).
	close(host.releaseDesc)
	close(host.releaseFollow)
	waitBootCondition(t, "settings described", func() bool { return setStore.Snapshot().Value.Described })
	waitBootCondition(t, "resumed history ready", func() bool {
		snap := sessions.Snapshot()
		return snap.SelectedID == "saved-target" && snap.HistoryReady && !snap.HistoryLoading
	})
	waitBootCondition(t, "model catalog settled", sessions.ModelCatalogSettled)

	// Gate 2: settings described + history ready + model ready, wallpaper decode still Pending.
	tt.SetTime(start.Add(100 * time.Millisecond))
	if !s.coldLoading || firstWorkbenchFrame.seen {
		t.Fatalf("handoff fired while wallpaper decode was still Pending: coldLoading=%v seen=%v", s.coldLoading, firstWorkbenchFrame.seen)
	}
	if !s.hostAppearanceAccepted || s.hostWallpaperImage != wallURL {
		t.Fatalf("Host appearance not applied during handoff wait: accepted=%v wall=%q", s.hostAppearanceAccepted, s.hostWallpaperImage)
	}
	if svc.Queued() == 0 {
		t.Fatal("PrewarmWallpaper did not enqueue the Host wallpaper decode")
	}

	// Decode wallpaper bitmap + colorMap synchronously -> next frame must hand
	// off seamlessly on the SAME frame and trigger bootReveal.
	svc.RunPending()
	tt.SetTime(start.Add(200 * time.Millisecond))
	firstWorkbenchFrame.revealActive = s.bootReveal.Active()

	if s.coldLoading {
		t.Fatal("coldLoading stayed true after settings, wallpaper and history all settled")
	}
	if !firstWorkbenchFrame.seen {
		t.Fatal("first workbench frame did not render on the handoff frame")
	}
	if !firstWorkbenchFrame.hostAccepted || firstWorkbenchFrame.hostWallpaper != wallURL {
		t.Fatalf("first workbench frame missing Host appearance: %+v", firstWorkbenchFrame)
	}
	if !firstWorkbenchFrame.wallpaperReadyOnDraw {
		t.Fatal("first workbench frame did not have prewarmed wallpaper ready")
	}
	if firstWorkbenchFrame.selectedID != "saved-target" || !firstWorkbenchFrame.historyReady {
		t.Fatalf("first workbench frame missing resumed session history: %+v", firstWorkbenchFrame)
	}
	if !firstWorkbenchFrame.revealActive {
		t.Fatal("bootReveal did not trigger on the seamless handoff frame")
	}

	// Once bootReveal finishes, the underlying pixels must show the blue Host
	// wallpaper (not pure black).
	tt.SetTime(start.Add(200*time.Millisecond + boot.RevealDuration))
	if s.bootReveal.Active() {
		t.Fatal("bootReveal stayed active past RevealDuration")
	}
	px := tt.Image().RGBAAt(120, 70)
	if px.B < 150 || px.R > 80 {
		t.Fatalf("workbench backdrop after reveal is not the decoded Host wallpaper: %+v", px)
	}
}

func TestColdHandoffTimeoutStaysOnBootWithRetryAndRecovers(t *testing.T) {
	i18n.SetLocale("zh")
	defer i18n.SetLocale(i18n.DefaultLocale)

	ws := t.TempDir()
	wallURL := bootHandoffWallpaperDataURL(t, color.RGBA{R: 30, G: 110, B: 235, A: 255})
	host := newBootHandoffFakeHost(ws, wallURL, true, true)
	var releaseOnce sync.Once
	releaseAll := func() {
		releaseOnce.Do(func() {
			close(host.releaseDesc)
			close(host.releaseFollow)
		})
	}
	t.Cleanup(releaseAll)
	s, sessions, setStore, client, svc := setupBootHandoffState(t, host)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.dshMu.Lock()
	s.dshCtx = ctx
	s.dshMu.Unlock()
	owner := sessions.BeginEvents(ctx, client)
	sessions.FollowWorkspace(ctx)
	setStore.EnsureLoaded(ctx)
	sessions.InitializeDefaultWorkspace(ctx)
	sessions.OnEventsReady(owner)
	waitBootCondition(t, "WorkbenchBaseline", sessions.WorkbenchBaseline)

	workbenchPainted := false
	start := time.Unix(3000, 0)
	tt := ui.NewTester(func(c *ui.Context) {
		if s.paintColdLoading(c) {
			return
		}
		defer s.paintBootReveal(c)
		workbenchPainted = true
		ui.Box(c).Fill().Background(ui.RGB(20, 20, 20))
	}, 960, 640)

	tt.SetTime(start)
	if !s.coldLoading || workbenchPainted || s.coldHandoffTimedOut {
		t.Fatalf("handoff fired or timed out prematurely: coldLoading=%v painted=%v timedOut=%v", s.coldLoading, workbenchPainted, s.coldHandoffTimedOut)
	}

	tt.SetTime(start.Add(coldHandoffTimeout - time.Millisecond))
	if !s.coldLoading || workbenchPainted || s.coldHandoffTimedOut {
		t.Fatalf("handoff timed out before coldHandoffTimeout: coldLoading=%v painted=%v timedOut=%v", s.coldLoading, workbenchPainted, s.coldHandoffTimedOut)
	}

	// Past coldHandoffTimeout, boot.View stays mounted with actionable timeout copy and Retry.
	tt.SetTime(start.Add(coldHandoffTimeout))
	if !s.coldLoading || workbenchPainted {
		t.Fatalf("timeout left boot page instead of staying on boot.View: coldLoading=%v painted=%v", s.coldLoading, workbenchPainted)
	}
	if !s.coldHandoffTimedOut {
		t.Fatal("coldHandoffTimedOut stayed false after coldHandoffTimeout")
	}
	if s.bootReveal.Active() {
		t.Fatal("bootReveal activated while still on timed-out boot page")
	}
	if _, ok := tt.Find("界面加载超时，请重试或查看启动诊断。"); !ok {
		t.Fatal("timeout status text not rendered on boot.View")
	}
	if _, ok := tt.Find(i18n.T(boot.KeyRetry)); !ok {
		t.Fatal("retry button not rendered on timed-out boot.View")
	}

	// Once Host settings, history, model catalog and wallpaper decode complete,
	// boot.View recovers seamlessly into the workbench.
	releaseAll()
	waitBootCondition(t, "settings described", func() bool { return setStore.Snapshot().Value.Described })
	waitBootCondition(t, "resumed history ready", func() bool {
		snap := sessions.Snapshot()
		return snap.SelectedID == "saved-target" && snap.HistoryReady && !snap.HistoryLoading
	})
	waitBootCondition(t, "model catalog settled", sessions.ModelCatalogSettled)

	tt.SetTime(start.Add(coldHandoffTimeout + 50*time.Millisecond))
	svc.RunPending()
	tt.SetTime(start.Add(coldHandoffTimeout + 100*time.Millisecond))
	if s.coldLoading || !workbenchPainted {
		t.Fatalf("boot page did not recover after timeout blockers cleared: coldLoading=%v painted=%v", s.coldLoading, workbenchPainted)
	}
	if s.coldHandoffTimedOut {
		t.Fatal("coldHandoffTimedOut stayed true after recovery")
	}
	if !s.bootReveal.Active() {
		t.Fatal("bootReveal did not trigger on timeout recovery handoff")
	}
}

func TestColdHandoffErrorStateStaysOnBootWithRetry(t *testing.T) {
	i18n.SetLocale("zh")
	defer i18n.SetLocale(i18n.DefaultLocale)

	ws := t.TempDir()
	host := newBootHandoffFakeHost(ws, "", false, false)
	host.listFail.Store(true)
	s, sessions, setStore, client, _ := setupBootHandoffState(t, host)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.dshMu.Lock()
	s.dshCtx = ctx
	s.dshMu.Unlock()
	owner := sessions.BeginEvents(ctx, client)
	sessions.FollowWorkspace(ctx)
	sessions.InitializeDefaultWorkspace(ctx)
	sessions.OnEventsReady(owner)
	waitBootCondition(t, "workspace ready and list error", func() bool {
		snap := sessions.Snapshot()
		return snap.WorkspaceReady && snap.ListErr != nil
	})

	workbenchPainted := false
	start := time.Unix(4000, 0)
	tt := ui.NewTester(func(c *ui.Context) {
		if s.paintColdLoading(c) {
			return
		}
		defer s.paintBootReveal(c)
		workbenchPainted = true
		ui.Box(c).Fill().Background(ui.RGB(20, 20, 20))
	}, 960, 640)
	tt.SetTime(start)

	if !s.coldLoading || workbenchPainted {
		t.Fatalf("error state left boot page prematurely: coldLoading=%v painted=%v", s.coldLoading, workbenchPainted)
	}
	if s.coldHandoffArmed {
		t.Fatal("coldHandoffArmed was armed while ListErr != nil")
	}
	wantErr := "无法加载会话列表：" + sessions.Snapshot().ListErr.SentenceText()
	if _, ok := tt.Find(wantErr); !ok {
		t.Fatalf("boot.View missing error copy %q", wantErr)
	}

	host.listFail.Store(false)
	if err := tt.Click(i18n.T(boot.KeyRetry)); err != nil {
		t.Fatalf("click retry: %v", err)
	}

	waitBootCondition(t, "WorkbenchBaseline", sessions.WorkbenchBaseline)
	waitBootCondition(t, "settings described", func() bool { return setStore.Snapshot().Value.Described })
	tt.SetTime(start.Add(50 * time.Millisecond))
	waitBootCondition(t, "resumed history ready", func() bool {
		snap := sessions.Snapshot()
		return snap.SelectedID == "saved-target" && snap.HistoryReady && !snap.HistoryLoading
	})
	waitBootCondition(t, "model catalog settled", sessions.ModelCatalogSettled)
	tt.SetTime(start.Add(100 * time.Millisecond))

	if s.coldLoading || !workbenchPainted {
		t.Fatalf("retry did not recover into workbench: coldLoading=%v painted=%v", s.coldLoading, workbenchPainted)
	}
}

func TestColdHandoffWaitsForModelCatalogBeforeReveal(t *testing.T) {
	ws := t.TempDir()
	host := newBootHandoffFakeHost(ws, "", false, false)
	host.releaseCatalog = make(chan struct{})
	var releaseCatalogOnce sync.Once
	releaseCatalog := func() {
		releaseCatalogOnce.Do(func() {
			close(host.releaseCatalog)
		})
	}
	t.Cleanup(releaseCatalog)
	s, sessions, setStore, client, _ := setupBootHandoffState(t, host)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.dshMu.Lock()
	s.dshCtx = ctx
	s.dshMu.Unlock()
	owner := sessions.BeginEvents(ctx, client)
	sessions.FollowWorkspace(ctx)
	setStore.EnsureLoaded(ctx)
	sessions.InitializeDefaultWorkspace(ctx)
	sessions.OnEventsReady(owner)
	waitBootCondition(t, "WorkbenchBaseline", sessions.WorkbenchBaseline)
	waitBootCondition(t, "settings described", func() bool { return setStore.Snapshot().Value.Described })

	workbenchPainted := false
	start := time.Unix(4500, 0)
	tt := ui.NewTester(func(c *ui.Context) {
		if s.paintColdLoading(c) {
			return
		}
		defer s.paintBootReveal(c)
		workbenchPainted = true
		ui.Box(c).Fill().Background(ui.RGB(20, 20, 20))
	}, 240, 140)
	tt.SetTime(start)

	select {
	case <-host.modelCatalogStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("session/modelCatalog did not start during cold handoff")
	}
	waitBootCondition(t, "resumed history ready", func() bool {
		snap := sessions.Snapshot()
		return snap.SelectedID == "saved-target" && snap.HistoryReady && !snap.HistoryLoading
	})
	tt.SetTime(start.Add(50 * time.Millisecond))
	if !s.coldLoading || workbenchPainted {
		t.Fatalf("handoff fired while model catalog was still in flight: coldLoading=%v painted=%v", s.coldLoading, workbenchPainted)
	}
	if sessions.ModelCatalogSettled() {
		t.Fatal("ModelCatalogSettled() reported true while session/modelCatalog was blocked")
	}

	releaseCatalog()
	waitBootCondition(t, "model catalog settled", sessions.ModelCatalogSettled)
	tt.SetTime(start.Add(100 * time.Millisecond))

	if s.coldLoading || !workbenchPainted {
		t.Fatalf("handoff did not complete after model catalog settled: coldLoading=%v painted=%v", s.coldLoading, workbenchPainted)
	}
	if !s.bootReveal.Active() {
		t.Fatal("bootReveal did not trigger once model catalog settled")
	}
}

func TestSettingsDescribeDeferredToTierBAfterWorkbenchReady(t *testing.T) {
	ws := t.TempDir()
	host := newBootHandoffFakeHost(ws, "", false, false)
	s, sessions, setStore, client, _ := setupBootHandoffState(t, host)

	tracker, plan := s.startupPlan()
	plan.Stagger = 5 * time.Millisecond
	plan.Fallback = 0

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	gen := s.beginStartupGeneration()
	s.queueHostTierB(ctx, gen, client, sessions, nil)
	tracker.Reach(gen, startup.EventsReady)

	select {
	case <-host.descStarted:
		t.Fatal("settings/describe fired on EventsReady instead of waiting for WorkbenchReady")
	case <-time.After(40 * time.Millisecond):
	}
	if setStore.Snapshot().Value.Described {
		t.Fatal("settings store described before WorkbenchReady")
	}

	tracker.Reach(gen, startup.WorkbenchReady)
	select {
	case <-host.descStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("settings/describe did not fire after WorkbenchReady")
	}
	waitBootCondition(t, "settings described via Tier B", func() bool {
		return setStore.Snapshot().Value.Described
	})
}

type criticalPathFakeHost struct {
	workspace              string
	releaseWorkspaceCreate chan struct{}
	workspaceCreateStarted chan struct{}

	mu     sync.Mutex
	counts map[string]int
}

func newCriticalPathFakeHost(workspace string) *criticalPathFakeHost {
	return &criticalPathFakeHost{
		workspace:              workspace,
		releaseWorkspaceCreate: make(chan struct{}),
		workspaceCreateStarted: make(chan struct{}, 4),
		counts:                 map[string]int{},
	}
}

func (h *criticalPathFakeHost) count(method string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.counts[method]
}

func (h *criticalPathFakeHost) serveHTTP(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			ctx := r.Context()
			var wsMu sync.Mutex
			writeFrame := func(frame dsh.ServerFrame) {
				wsMu.Lock()
				defer wsMu.Unlock()
				_ = wsjson.Write(ctx, c, frame)
			}
			for {
				var f dsh.ClientFrame
				if wsjson.Read(ctx, c, &f) != nil {
					return
				}
				if f.Type != dsh.FrameOpen {
					continue
				}
				switch f.Endpoint {
				case "$events":
					val, _ := json.Marshal(map[string]any{
						"type":     "ready",
						"clientId": "test-client",
						"host":     map[string]any{"home": h.workspace},
					})
					writeFrame(dsh.ServerFrame{Type: dsh.FrameItem, StreamID: f.StreamID, Value: val})
				case "workspace/follow":
					val, _ := json.Marshal(map[string]any{
						"type": "baseline",
						"value": map[string]any{
							"scratchCwd":         h.workspace,
							"items":              []map[string]any{},
							"pinnedSessionIds":   []string{},
							"archivedSessionIds": []string{},
						},
					})
					writeFrame(dsh.ServerFrame{Type: dsh.FrameItem, StreamID: f.StreamID, Value: val})
				}
			}
		}

		var req struct {
			Method string `json:"method"`
			RPCID  string `json:"rpcId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		method := req.Method
		if method == "" && strings.HasPrefix(r.URL.Path, "/api/") {
			method = strings.TrimPrefix(r.URL.Path, "/api/")
		}
		h.mu.Lock()
		h.counts[method]++
		h.mu.Unlock()

		var value any = map[string]any{}
		switch method {
		case "workspace/create", "workspace/initializeDefault":
			select {
			case h.workspaceCreateStarted <- struct{}{}:
			default:
			}
			select {
			case <-h.releaseWorkspaceCreate:
			case <-r.Context().Done():
				return
			}
			value = map[string]any{
				"workspace": map[string]any{
					"workspaceId": "ws-default",
					"path":        h.workspace,
					"sessionIds":  []string{},
				},
			}
		case "session/list":
			value = map[string]any{"items": []map[string]any{}}
		case "pluginInventory/list":
			value = map[string]any{"items": []map[string]any{}}
		case "settings/describe":
			value = map[string]any{
				"hasDocument": true,
				"writable":    true,
				"namespaces": []map[string]any{
					{
						"ns":       "permission",
						"revision": 1,
						"schema":   map[string]any{"type": "object"},
						"value":    map[string]any{},
					},
					{
						"ns":       "llm-vision-fallback",
						"revision": 1,
						"schema":   map[string]any{"type": "object"},
						"value":    map[string]any{},
					},
				},
			}
		case "llm/listConfigurableProviders":
			value = []map[string]any{}
		case "authorization/list":
			value = []map[string]any{}
		case "credentials/describeRecords":
			value = []map[string]any{}
		case "session/initializeDefaultModel":
			value = map[string]any{}
		case "session/modelCatalog":
			value = map[string]any{
				"default": map[string]any{"provider": "deepseek-official", "model": "deepseek-vl"},
				"groups": []map[string]any{{
					"id":   "deepseek-official",
					"name": "DeepSeek",
					"models": []map[string]any{{
						"id":              "deepseek-vl",
						"name":            "DeepSeek VL",
						"inputModalities": []string{"text", "image"},
					}},
				}},
			}
		case "skillInventory/list":
			value = map[string]any{
				"skills": []map[string]any{{
					"name":           "startup-skill",
					"source":         "user",
					"userInvocable":  true,
					"modelInvocable": true,
				}},
			}
		case "permissionPresets/catalog":
			value = map[string]any{
				"defaultPreset":  "default",
				"options":        []map[string]any{{"value": "default", "name": "Default"}},
				"defaultOptions": []map[string]any{{"value": "default", "name": "Default"}},
			}
		case "agentPresets/list":
			value = map[string]any{"items": []map[string]any{}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.RPCID,
			"result": map[string]any{"ok": true, "value": value},
		})
	}))
}

func setupCriticalPathState(t *testing.T, host *criticalPathFakeHost) (*mainState, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv(paths.EnvUserData, dir)

	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) {
		c.Workspace = host.workspace
		c.WallpaperPath = ""
	}); err != nil {
		t.Fatal(err)
	}
	srv := host.serveHTTP(t)
	t.Cleanup(srv.Close)

	s := &mainState{
		cfgStore:    cfg,
		coldLoading: true,
	}
	_, plan := s.startupPlan()
	plan.Stagger = 5 * time.Millisecond
	plan.Fallback = 0
	t.Cleanup(s.stopDSH)
	return s, srv
}

func TestStartupCriticalPathBlocksPreWorkbenchRPCsAndDedupsTierB(t *testing.T) {
	ws := t.TempDir()
	host := newCriticalPathFakeHost(ws)
	released := false
	t.Cleanup(func() {
		if !released {
			close(host.releaseWorkspaceCreate)
		}
	})
	s, srv := setupCriticalPathState(t, host)

	s.syncDialogue(harness.Status{
		State:    harness.Ready,
		Endpoint: harness.Endpoint{Origin: srv.URL},
	})

	// Wait until $events ready arrived, workspace/create is in flight, and
	// both workspace/follow baseline and session/list have settled while
	// WorkbenchBaseline() is still false.
	select {
	case <-host.workspaceCreateStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for workspace/create to start")
	}
	waitBootCondition(t, "workspace baseline + session/list settled before workspace/create completes", func() bool {
		if s.sessions == nil {
			return false
		}
		v := s.sessions.Published().Value
		return v.ClientReady && v.WorkspaceReady && !v.ListLoading && host.count("session/list") >= 1
	})
	if s.sessions.WorkbenchBaseline() {
		t.Fatal("WorkbenchBaseline() became true while workspace/create was still blocked")
	}

	time.Sleep(60 * time.Millisecond)
	for _, method := range []string{
		"pluginInventory/list",
		"settings/describe",
		"authorization/list",
		"llm/listConfigurableProviders",
		"session/initializeDefaultModel",
		"session/modelCatalog",
		"skillInventory/list",
		"permissionPresets/catalog",
	} {
		if got := host.count(method); got != 0 {
			t.Fatalf("%s fired %d times before WorkbenchBaseline() completed, want 0", method, got)
		}
	}

	// Release workspace/create -> WorkbenchBaseline() completes -> WorkbenchReady
	// unlocks market inventory and staggered Tier B jobs.
	released = true
	close(host.releaseWorkspaceCreate)

	waitBootCondition(t, "WorkbenchBaseline and Tier B jobs settled", func() bool {
		return s.sessions.WorkbenchBaseline() &&
			host.count("pluginInventory/list") >= 1 &&
			host.count("settings/describe") >= 1 &&
			host.count("authorization/list") >= 1 &&
			host.count("llm/listConfigurableProviders") >= 1 &&
			host.count("session/initializeDefaultModel") >= 1 &&
			host.count("session/modelCatalog") >= 1 &&
			host.count("skillInventory/list") >= 1 &&
			host.count("permissionPresets/catalog") >= 1 &&
			len(s.settings.VisionSnapshot().Routes) == 1 &&
			len(s.sessions.Snapshot().SkillOptions) == 1
	})

	// Let any trailing Tier B stagger tick settle before asserting dedupe counts.
	time.Sleep(80 * time.Millisecond)
	if got := host.count("session/modelCatalog"); got != 1 {
		t.Fatalf("session/modelCatalog called %d times during startup, want 1", got)
	}
	if got := host.count("skillInventory/list"); got != 1 {
		t.Fatalf("skillInventory/list called %d times during startup, want 1", got)
	}
}

func TestDeferredSettingsControllersLoadOnDemandBeforeWorkbenchReady(t *testing.T) {
	ws := t.TempDir()
	host := newCriticalPathFakeHost(ws)
	t.Cleanup(func() { close(host.releaseWorkspaceCreate) })
	s, srv := setupCriticalPathState(t, host)

	s.syncDialogue(harness.Status{
		State:    harness.Ready,
		Endpoint: harness.Endpoint{Origin: srv.URL},
	})
	select {
	case <-host.workspaceCreateStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for workspace/create")
	}
	time.Sleep(40 * time.Millisecond)
	if host.count("settings/describe") != 0 || host.count("llm/listConfigurableProviders") != 0 || host.count("authorization/list") != 0 {
		t.Fatalf("settings controllers ran eagerly before on-demand access or WorkbenchReady: describe=%d providers=%d oauth=%d",
			host.count("settings/describe"), host.count("llm/listConfigurableProviders"), host.count("authorization/list"))
	}

	// Simulate opening Settings/Models across multiple frames before WorkbenchReady:
	// each deferred controller must load on demand once without bursting duplicates.
	for range 3 {
		_ = s.referencedCredentialsAccess()
		_ = s.providerDiscoveryAccess()
		_ = s.providerOAuthAccess()
	}
	waitBootCondition(t, "on-demand deferred settings controllers ready", func() bool {
		return s.settingsReferencedCredentials.Snapshot().Ready &&
			s.settingsProviderDiscovery.Snapshot().Ready &&
			s.settingsProviderOAuth.Snapshot().Ready
	})
	if got := host.count("authorization/list"); got != 1 {
		t.Fatalf("on-demand providerOAuthAccess triggered authorization/list %d times, want 1", got)
	}
	if got := host.count("llm/listConfigurableProviders"); got != 2 {
		t.Fatalf("on-demand referencedCredentials + providerDiscovery triggered llm/listConfigurableProviders %d times, want 2", got)
	}
}
