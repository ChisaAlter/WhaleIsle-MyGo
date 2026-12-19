package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/mcpconfig"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/shortcuts"
	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func perfFixtureModels() (general Model, appearance Model) {
	host := bodyFixtureHost()
	editor := theme.NewEditor(theme.Defaults(), func(theme.Preferences) error { return nil })
	minOn, minSuggest := false, true
	glassOn := true
	themeChoice := "system"
	wpPrefs := wallpapers.Preferences{Glass: 80, Blur: 24, Terminal: 90}
	wpEditor := &WallpaperEditor{
		Prefs: wpPrefs,
		Saved: wpPrefs,
		Save:  func(p wallpapers.Preferences) error { wpPrefs = p; return nil },
	}
	closeToTray := false
	autoStart := false
	locale := "zh"
	selectedPreset := ""

	base := fullRailModel()
	base.OnClose = func() {}
	base.Desktop = &DesktopAccess{
		Host:             host,
		Preferences:      editor,
		AutoStartDesktop: &autoStart,
		Fields: DesktopFields{
			Locale:      &locale,
			CloseToTray: &closeToTray,
		},
		OnSetLocale:           func(v string) (string, error) { return v, nil },
		OnSetCloseToTray:      func(v bool) (bool, error) { return v, nil },
		OnSetAutoStartDesktop: func(v bool) (bool, error) { return v, nil },
	}
	base.Appearance = &AppearanceAccess{
		Host: host,
		Minimal: &MinimalModeAccess{
			Enabled:             &minOn,
			Suggestions:         &minSuggest,
			OnToggle:            func(bool) error { return nil },
			OnToggleSuggestions: func(bool) error { return nil },
		},
		Glass: &GlassThemeAccess{
			Enabled:  &glassOn,
			OnToggle: func(bool) error { return nil },
		},
		Background:  wpEditor,
		Preferences: editor,
		Theme:       &themeChoice,
		OnSetTheme:  func(string) error { return nil },
	}
	base.AgentPresets = &AgentPresetsAccess{
		Selected: &selectedPreset,
		Reader:   &AgentPresetReaderAccess{OnSelect: func(uint64, string) {}},
	}
	base.About = &AboutAccess{
		AppName:            "Whale Isle",
		Version:            "dev",
		OnOpenUpdateCenter: func() {},
		OnCheckUpdates:     func() {},
	}
	general = base
	general.DesktopActive = true
	appearance = base
	appearance.DesktopActive = false
	appearance.AppearanceActive = true
	return general, appearance
}

func TestSettingsModalOpenBuildCount(t *testing.T) {
	general, appearance := perfFixtureModels()
	for _, tc := range []struct {
		name string
		m    Model
	}{
		{"general", general},
		{"appearance", appearance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builds := 0
			open := false
			cur := tc.m
			tt := ui.NewTester(func(c *ui.Context) {
				builds++
				if open {
					ModalView(c, cur)
				}
			}, 1440, 900)
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			builds = 0
			open = true
			tt.Frame()
			openBuilds := builds
			builds = 0
			tt.Frame()
			steadyBuilds := builds
			builds = 0
			if tc.name == "general" {
				cur = appearance
			} else {
				cur = general
			}
			tt.Frame()
			switchBuilds := builds
			if openBuilds != 1 || steadyBuilds != 1 || switchBuilds != 1 {
				t.Fatalf("%s build counts = (open=%d, steady=%d, switch=%d), want (1, 1, 1)", tc.name, openBuilds, steadyBuilds, switchBuilds)
			}
		})
	}
}

func BenchmarkSettingsGeneralModalSteady(b *testing.B) {
	general, _ := perfFixtureModels()
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, general)
	}, 1440, 900)
	for range 3 {
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkSettingsAppearanceModalSteady(b *testing.B) {
	_, appearance := perfFixtureModels()
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, appearance)
	}, 1440, 900)
	for range 3 {
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkSettingsSwitchGeneralToAppearance(b *testing.B) {
	general, appearance := perfFixtureModels()
	cur := general
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, cur)
	}, 1440, 900)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			cur = appearance
		} else {
			cur = general
		}
		tt.Frame()
	}
}

func TestSettingsFormPaneMemoKeyTracksTypographyAndNamespaces(t *testing.T) {
	general, appearance := perfFixtureModels()
	appearance.Appearance.Preferences.Draft.Chat.Size = 18
	appearance.Appearance.Preferences.Draft.Terminal.Size = 15
	appearance.Appearance.Preferences.Saved.Custom = []theme.Family{{ID: "c1", Name: "Custom Alpha"}}

	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, appearance)
	}, 1440, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	if !tt.HasText("18") {
		t.Fatal("initial appearance modal missing chat font size 18")
	}

	appearance.Appearance.Preferences.Draft.Chat.Size = 19
	tt.Frame()
	if !tt.HasText("19") {
		t.Fatal("changing e.Draft.Chat.Size did not invalidate appearance memo")
	}

	var keys []uint64
	snap := store.ViewState{
		SelectedNS: "general",
		Namespaces: []store.Namespace{{NS: "general"}, {NS: "ext.alpha"}},
	}
	probe := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill()
		kApp, okApp := formPaneMemoKey(c, appearance, snap, SectionAppearance, "")
		kGen, okGen := formPaneMemoKey(c, general, snap, SectionGeneral, "")
		if !okApp || !okGen {
			t.Fatalf("expected memo keys to be valid: app=%v gen=%v", okApp, okGen)
		}
		keys = []uint64{kApp, kGen}
	}, 600, 400)
	probe.Frame()
	baseApp, baseGen := keys[0], keys[1]

	checkAppearanceKeyChanges := func(name string, mutate func()) {
		t.Helper()
		mutate()
		probe.Frame()
		if keys[0] == baseApp {
			t.Fatalf("%s did not change SectionAppearance memo key", name)
		}
		baseApp = keys[0]
	}
	checkAppearanceKeyChanges("Draft.Terminal.Size", func() { appearance.Appearance.Preferences.Draft.Terminal.Size = 17 })
	checkAppearanceKeyChanges("Saved.Interface.Family", func() { appearance.Appearance.Preferences.Saved.Interface.Family = "Inter" })
	checkAppearanceKeyChanges("Saved.Code.Family", func() { appearance.Appearance.Preferences.Saved.Code.Family = "JetBrains Mono" })
	checkAppearanceKeyChanges("Saved.Terminal.Family", func() { appearance.Appearance.Preferences.Saved.Terminal.Family = "Cascadia Code" })
	checkAppearanceKeyChanges("Saved.Custom.Name", func() { appearance.Appearance.Preferences.Saved.Custom[0].Name = "Custom Beta" })

	snap.Namespaces[1].NS = "ext.omega"
	probe.Frame()
	if keys[1] == baseGen {
		t.Fatal("changing snap.Namespaces[1].NS did not change SectionGeneral memo key")
	}
}

func TestSettingsAppearanceMemoKeepsBackgroundWiringAndHashesFullState(t *testing.T) {
	_, appearance := perfFixtureModels()
	wpPath := "wall-a.png"
	called := 0
	appearance.Appearance.LowPowerGPU = true
	appearance.Appearance.WallpaperPath = &wpPath
	appearance.Appearance.WallpaperChoices = []string{"wall-a.png", "wall-b.png"}
	appearance.Appearance.OnBrowseWallpaper = func() { called = 1 }
	appearance.Appearance.Background = &WallpaperEditor{}

	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, appearance)
	}, 1440, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	// Swap the browse callback while keeping OnBrowseWallpaper non-nil so the
	// memo key matches; syncAppearanceBackground must still run on memo hit.
	appearance.Appearance.OnBrowseWallpaper = func() { called = 2 }
	tt.Frame()
	if !appearance.Appearance.Background.LowPowerGPU {
		t.Fatal("LowPowerGPU was not wired onto Appearance.Background")
	}
	if appearance.Appearance.Background.ExplicitImage == nil {
		t.Fatal("ExplicitImage was not wired onto Appearance.Background")
	}
	if got := appearance.Appearance.Background.ExplicitImage(); got != "wall-a.png" {
		t.Fatalf("ExplicitImage() mismatch on memo hit: got %q", got)
	}
	if appearance.Appearance.Background.OnBrowse == nil {
		t.Fatal("OnBrowse was not wired onto Appearance.Background")
	}
	appearance.Appearance.Background.OnBrowse()
	if called != 2 {
		t.Fatalf("expected refreshed OnBrowse callback to run on memo hit, got called=%d", called)
	}

	var key uint64
	snap := store.ViewState{SelectedNS: "general"}
	probe := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill()
		var ok bool
		key, ok = formPaneMemoKey(c, appearance, snap, SectionAppearance, "")
		if !ok {
			t.Fatal("expected appearance memo key to be valid")
		}
	}, 600, 400)
	probe.Frame()
	prev := key

	appearance.Appearance.Background.hostFailure = "load failed"
	probe.Frame()
	if key == prev {
		t.Fatal("changing Background.hostFailure did not invalidate appearance memo key")
	}
	prev = key

	appearance.Appearance.Background.Prefs.Blur = 12
	probe.Frame()
	if key == prev {
		t.Fatal("changing Background.Prefs did not invalidate appearance memo key")
	}
	prev = key

	appearance.Appearance.WallpaperChoices[1] = "wall-c.png"
	probe.Frame()
	if key == prev {
		t.Fatal("changing WallpaperChoices element did not invalidate appearance memo key")
	}
}

func searchPerfProviderStore(tb testing.TB) *store.Store {
	tb.Helper()
	schema := json.RawMessage(`{"uid":1,"refs":{"1":{"type":"object","dict":{"apiKey":2,"baseURL":2}},"2":{"type":"string"}}}`)
	s := store.New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://127.0.0.1:1"}, HTTP: &http.Client{Transport: galleryTransport(func(r *http.Request) (*http.Response, error) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := map[string]any{"ok": true, "value": map[string]any{"writable": true, "namespaces": []map[string]any{
			{"ns": "llm-openai", "revision": 1, "schema": schema, "value": map[string]any{"baseURL": "https://api.openai.com/v1"}},
			{"ns": "llm-anthropic", "revision": 1, "schema": schema, "value": map[string]any{"baseURL": "https://api.anthropic.com"}},
			{"ns": "llm-deepseek-account", "revision": 1, "schema": schema, "user": map[string]any{"models": []any{"deepseek-chat"}}, "value": map[string]any{"models": []any{"deepseek-chat"}}},
		}}}
		switch req["method"] {
		case "llm/listConfigurableProviders":
			result = map[string]any{"ok": true, "value": []map[string]any{
				{"provider": "openai", "displayName": "OpenAI", "settingsNs": "llm-openai"},
				{"provider": "anthropic", "displayName": "Anthropic", "settingsNs": "llm-anthropic"},
				{"provider": "deepseek-account", "displayName": "DeepSeek Account", "settingsNs": "llm-deepseek-account"},
			}}
		case "llm/listProviders":
			result = map[string]any{"ok": true, "value": []map[string]any{
				{"id": "openai"},
				{"id": "anthropic"},
				{"id": "deepseek-account"},
			}}
		case "session/modelCatalog":
			result = map[string]any{"ok": true, "value": map[string]any{"providers": []any{}}}
		}
		rec := httptest.NewRecorder()
		_ = json.NewEncoder(rec).Encode(map[string]any{"type": "server-response", "rpcId": req["rpcId"], "result": result})
		return rec.Result(), nil
	})}}, nil)
	s.RefreshDescribe(context.Background())
	s.EnsureProviderDirectory(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		loadingDescribe := s.Snapshot().Value.Loading
		_, loadingDir, _ := s.ConfigurableProviders()
		if !loadingDescribe && !loadingDir {
			break
		}
		time.Sleep(time.Millisecond)
	}
	return s
}

func searchPerfFixtureModel(tb testing.TB) Model {
	tb.Helper()
	general, _ := perfFixtureModels()
	general.Store = searchPerfProviderStore(tb)
	general.Desktop.Shortcuts = shortcuts.NewEditor(shortcuts.Defaults(), nil, func(map[string]string) error { return nil })
	general.MCP = &MCPAccess{
		HasListRPC: true,
		Servers: []MCPServerRow{
			{ID: "fs-local", ServerName: "Filesystem Server", Origin: "managed", Enabled: true, Writable: true, Summary: "stdio · npx mcp-fs"},
			{ID: "github", ServerName: "GitHub MCP", Origin: "managed", Enabled: true, Writable: true, Summary: "HTTP · https://mcp.github.example"},
		},
		Catalog: &MCPCatalogAccess{
			Snapshot: mcpconfig.Snapshot{
				Rows: []api.McpServerSnapshotServersItem{
					{Id: "fs-local", Origin: "managed", Enabled: true, Spec: json.RawMessage(`{"serverName":"Filesystem Server","transport":"stdio","command":"npx"}`)},
					{Id: "github", Origin: "managed", Enabled: true, Spec: json.RawMessage(`{"serverName":"GitHub MCP","transport":"streamable-http","url":"https://mcp.github.example"}`)},
				},
			},
		},
	}
	general.Skills = &SkillsAccess{
		Skills: []SkillRow{
			{Name: "deploy-helper", Source: "user-dsh", Description: "Deploy production release safely", Groups: []string{"Backend"}},
			{Name: "lint-runner", Source: "bundled", Description: "Run repository linters", Groups: []string{"Quality"}},
		},
	}
	return general
}

func TestSettingsSearchFormPaneMemoKeyInvalidation(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	m := searchPerfFixtureModel(t)
	snap := m.Store.Published().Value
	query := "字体"

	var key uint64
	var ok bool
	probe := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill()
		key, ok = formPaneMemoKey(c, m, snap, SectionGeneral, query)
	}, 600, 400)
	probe.Frame()
	if !ok {
		t.Fatal("expected formPaneMemoKey to return ok=true when search query is non-empty")
	}
	prev := key

	checkChanges := func(name string, mutate func()) {
		t.Helper()
		mutate()
		probe.Frame()
		if !ok {
			t.Fatalf("%s returned ok=false for search formPaneMemoKey", name)
		}
		if key == prev {
			t.Fatalf("%s did not invalidate search formPaneMemoKey", name)
		}
		prev = key
	}

	checkChanges("query", func() { query = "背景" })
	checkChanges("locale", func() { i18n.SetLocale(i18n.LocaleEN) })
	checkChanges("font size", func() { m.Appearance.Preferences.Saved.Interface.Size = 18 })
	checkChanges("MCP server", func() { m.MCP.Servers[0].ServerName = "Filesystem Server v2" })
	checkChanges("MCP catalog", func() { m.MCP.Catalog.Snapshot.Rows[0].Enabled = false })
	checkChanges("skill", func() { m.Skills.Skills[0].Description = "Deploy staging release safely" })
	checkChanges("shortcut draft", func() { *m.Desktop.Shortcuts.Draft("sidebar.toggle") = "Mod+Shift+B" })
	checkChanges("model provider store", func() {
		m.Store = store.New()
		snap = m.Store.Published().Value
	})
	checkChanges("system dark", func() { m.SystemDark = !m.SystemDark })

	// Nil-safety check with zero Model and nil sub-accessors.
	for _, nilModel := range []Model{
		{},
		{Desktop: &DesktopAccess{}, MCP: &MCPAccess{}, Skills: &SkillsAccess{}, Models: &ModelsAccess{}},
	} {
		m = nilModel
		snap = store.ViewState{}
		probe.Frame()
		if !ok {
			t.Fatal("expected formPaneMemoKey to remain ok=true and nil-safe for sparse Model")
		}
	}
}

func BenchmarkSettingsSearchFrame_Steady(b *testing.B) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	b.Cleanup(func() { i18n.SetLocale(previous) })

	m := searchPerfFixtureModel(b)
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
	}, 1440, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click("搜索设置"); err != nil {
		b.Fatal(err)
	}
	tt.Type("字体")
	for range 3 {
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkSettingsSearchFrame_Hover(b *testing.B) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	b.Cleanup(func() { i18n.SetLocale(previous) })

	m := searchPerfFixtureModel(b)
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
	}, 1440, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click("搜索设置"); err != nil {
		b.Fatal(err)
	}
	tt.Type("字体")
	rect, ok := tt.Find("界面字体")
	if !ok {
		b.Fatalf("search result 界面字体 not found: %v", tt.Texts())
	}
	for range 2 {
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
		} else {
			tt.Move(rect.X+rect.W/2+4, rect.Y+rect.H/2)
		}
		tt.Frame()
	}
}

func BenchmarkSettingsSearchFrame_QueryChange(b *testing.B) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	b.Cleanup(func() { i18n.SetLocale(previous) })

	m := searchPerfFixtureModel(b)
	queries := []string{"字体", "背景"}
	activeQuery := queries[0]
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
	}, 1440, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click("搜索设置"); err != nil {
		b.Fatal(err)
	}
	tt.Type(activeQuery)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		next := queries[i%len(queries)]
		if next != activeQuery {
			tt.Key(0, ui.KeyBackspace)
			tt.Key(0, ui.KeyBackspace)
			tt.Type(next)
			activeQuery = next
		}
		tt.Frame()
	}
}
