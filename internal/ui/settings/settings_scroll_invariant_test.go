package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/plugininventory"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/dsh"
	"whaleisle/internal/shortcuts"
	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func providerGalleryStore(t *testing.T) *store.Store {
	t.Helper()
	schema := json.RawMessage(`{"uid":1,"refs":{"1":{"type":"object","dict":{"apiKey":2,"baseURL":2,"providers":4}},"2":{"type":"string"},"3":{"type":"number"},"4":{"type":"object","additionalProperties":5},"5":{"type":"object","dict":{"displayName":2,"baseURL":2}}}}`)
	providers := map[string]any{}
	directory := make([]map[string]any, 20)
	for i := range directory {
		route := fmt.Sprintf("provider-%02d", i)
		providers[route] = map[string]any{
			"displayName": fmt.Sprintf("Provider %02d", i),
			"baseURL":     fmt.Sprintf("https://api-%02d.example.invalid/v1", i),
		}
		directory[i] = map[string]any{
			"provider":     route,
			"displayName":  fmt.Sprintf("Provider %02d", i),
			"settingsNs":   "llm-pi-ai",
			"settingsPath": []string{"providers", route},
		}
	}
	s := store.New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://127.0.0.1:1"}, HTTP: &http.Client{Transport: galleryTransport(func(r *http.Request) (*http.Response, error) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch req["method"] {
		case "llm/listConfigurableProviders":
			value = directory
		case "llm/listProviders", "session/modelCatalog":
			value = []any{}
		case "credentials/describe":
			value = map[string]any{}
		default:
			value = map[string]any{
				"writable": true,
				"namespaces": []map[string]any{
					{"ns": "llm-deepseek", "revision": 3, "schema": schema, "value": map[string]any{}},
					{"ns": "llm-pi-ai", "revision": 2, "schema": schema, "value": map[string]any{"providers": providers}},
				},
			}
		}
		b, _ := json.Marshal(map[string]any{"type": "server-response", "rpcId": req["rpcId"], "result": map[string]any{"ok": true, "value": value}})
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}, nil
	})}}, nil)
	s.RefreshDescribe(context.Background())
	s.RefreshProviderDirectory(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for (s.Snapshot().Value.Loading || func() bool { _, l, _ := s.ConfigurableProviders(); return l }()) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(s.Snapshot().Value.Namespaces) != 2 {
		t.Fatalf("unexpected namespaces loaded: %+v", s.Snapshot().Value)
	}
	if dir, loading, err := s.ConfigurableProviders(); loading || err != "" || len(dir) != 20 {
		t.Fatalf("unexpected configurable providers: len=%d loading=%v err=%q", len(dir), loading, err)
	}
	return s
}

func setupGlassGradientFixture(t *testing.T) (wallpapers.Preferences, *theme.Editor, func()) {
	t.Helper()
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	design.SetGlass(true, func(s design.Scheme, p *design.Palette) {
		if s == design.Dark {
			p.SidebarAccent = ui.RGBA(255, 255, 255, 0.08)
		} else {
			p.SidebarAccent = ui.RGBA(0, 0, 0, 0.055)
		}
	})
	prefs := wallpapers.Defaults()
	prefs.Effect = "gradient"
	prefs.EffectExplicit = true
	prefs.Preset = "aurora"
	prefs.Variant = "orbs"
	prefs.Glass = 80
	chrome.ConfigureBackdrop("", prefs)
	ed := theme.NewEditor(theme.Defaults(), func(theme.Preferences) error { return nil })
	cleanup := func() {
		chrome.ConfigureBackdrop("", wallpapers.Defaults())
		design.SetGlass(false, nil)
		i18n.SetLocale(prevLocale)
	}
	t.Cleanup(cleanup)
	return prefs, ed, cleanup
}

func richScrollModel(t *testing.T, prefs wallpapers.Preferences, ed *theme.Editor) (Model, *bool) {
	t.Helper()
	minimal := false
	glassOn := true
	closeToTray := true
	openAtLogin := false
	autoStart := true
	locale := "zh"
	themeName := "deepseek.light"
	ws := "C:/AI/WhaleIsle-MyGo"
	port := "4880"
	showTabs := true
	showArchived := false
	autoAllow := false
	assistant := false
	remote := false
	dshbot := false

	pluginRows := make([]PluginRow, 12)
	invRows := make([]plugininventory.Row, 8)
	for i := range pluginRows {
		pluginRows[i] = PluginRow{
			Name:      fmt.Sprintf("builtin-plugin-%02d", i),
			Status:    "enabled",
			CanToggle: true,
		}
	}
	for i := range invRows {
		invRows[i] = plugininventory.Row{
			Key:         fmt.Sprintf("p/inv-%02d", i),
			EntryID:     fmt.Sprintf("include:tool-%02d", i),
			Module:      fmt.Sprintf("tool-%02d", i),
			Enabled:     "enabled",
			Phase:       "active",
			Title:       json.RawMessage(fmt.Sprintf(`{"zh":"插件能力 %02d","en":"Plugin Tool %02d"}`, i, i)),
			Description: json.RawMessage(`{"zh":"用于测试滚动性能与玻璃卡渲染的插件描述文本。"}`),
		}
	}

	m := fullRailModel()
	m.ThemeID = "deepseek.light"
	m.Store = providerGalleryStore(t)
	m.Desktop = &DesktopAccess{
		Version:          "0.4.0",
		Preferences:      ed,
		Shortcuts:        shortcuts.NewEditor(nil, nil, func(map[string]string) error { return nil }),
		AutoStartDesktop: &autoStart,
		Fields: DesktopFields{
			Workspace:   &ws,
			Port:        &port,
			Theme:       &themeName,
			Locale:      &locale,
			CloseToTray: &closeToTray,
			OpenAtLogin: &openAtLogin,
		},
		OnSetLocale:           func(v string) (string, error) { locale = v; return v, nil },
		OnSetCloseToTray:      func(v bool) (bool, error) { closeToTray = v; return v, nil },
		OnSetAutoStartDesktop: func(v bool) (bool, error) { autoStart = v; return v, nil },
	}
	m.Appearance = &AppearanceAccess{
		Minimal:     &MinimalModeAccess{Enabled: &minimal, OnToggle: func(v bool) error { minimal = v; return nil }},
		Glass:       &GlassThemeAccess{Enabled: &glassOn, OnToggle: func(v bool) error { glassOn = v; return nil }},
		Background:  &WallpaperEditor{Saved: prefs, Prefs: prefs, Save: func(wallpapers.Preferences) error { return nil }},
		Preferences: ed,
		Theme:       &themeName,
		OnSetTheme:  func(v string) error { themeName = v; return nil },
	}
	m.Interface = &InterfaceAccess{
		ShowViewTabs:          &showTabs,
		ShowArchivedList:      &showArchived,
		AutoAllowTools:        &autoAllow,
		DshbotEnabled:         &dshbot,
		OnSetShowArchivedList: func(v bool) (bool, error) { showArchived = v; return v, nil },
		OnSetViewTabs:         func(v bool) (bool, error) { showTabs = v; return v, nil },
		OnSetAutoAllowTools:   func(v bool) (bool, error) { autoAllow = v; return v, nil },
		OnSetDshbot:           func(v bool) { dshbot = v },
	}
	m.Features = &FeaturesAccess{
		AssistantEnabled:       &assistant,
		OnSetAssistant:         func(v bool) { assistant = v },
		RemoteWorkspaceEnabled: &remote,
		OnSetRemoteWorkspace:   func(v bool) { remote = v },
	}
	m.Plugins = &PluginsAccess{
		ClientReady:   true,
		Rows:          pluginRows,
		OnSetDisabled: func(string, bool) {},
		Inventory: &PluginInventoryAccess{
			Snapshot: plugininventory.Snapshot{
				Host:       1,
				Revision:   1,
				Connected:  true,
				Ready:      true,
				SelectedID: "default",
				Presets:    []plugininventory.Preset{{ID: "default", Name: "Default", Default: true, Rows: invRows}},
			},
			OnToggleRow: func(string) {},
		},
	}
	m.Models = &ModelsAccess{
		Labels: []string{"ds/chat", "ds/reasoner", "pi/sonnet", "pi/opus"},
	}
	return m, &minimal
}

func activateSettingsSection(m *Model, sec SectionID) {
	m.ActiveSection = ""
	m.DesktopActive = false
	m.AppearanceActive = false
	m.InterfaceActive = false
	m.ConversationActive = false
	m.FeaturesActive = false
	m.ModelsActive = false
	m.SkillsActive = false
	m.MCPActive = false
	m.PluginsActive = false
	m.AgentPresetsActive = false
	m.AboutActive = false
	m.AccountActive = false
	switch sec {
	case SectionGeneral:
		m.DesktopActive = true
	case SectionAppearance:
		m.AppearanceActive = true
	case SectionInterface:
		m.InterfaceActive = true
	case SectionConversation:
		m.ConversationActive = true
	case SectionFeatures:
		m.FeaturesActive = true
	case SectionModels:
		m.ModelsActive = true
	case SectionSkills:
		m.SkillsActive = true
	case SectionMCP:
		m.MCPActive = true
	case SectionPlugins:
		m.PluginsActive = true
	case SectionAgentPresets:
		m.AgentPresetsActive = true
	case SectionAbout:
		m.AboutActive = true
	}
}

func TestSettingsBodyEmitsZeroBlurOpEffectsAcrossAllSections(t *testing.T) {
	prefs, ed, _ := setupGlassGradientFixture(t)
	m, _ := richScrollModel(t, prefs, ed)

	sections := []SectionID{
		SectionAppearance,
		SectionGeneral,
		SectionInterface,
		SectionConversation,
		SectionFeatures,
		SectionModels,
		SectionSkills,
		SectionMCP,
		SectionPlugins,
		SectionAgentPresets,
		SectionAbout,
	}

	for _, sec := range sections {
		t.Run(string(sec), func(t *testing.T) {
			activateSettingsSection(&m, sec)
			tt := ui.NewTester(func(c *ui.Context) {
				design.Bind(c, design.Light, ui.RGB(77, 107, 254), ui.RGB(255, 255, 255))
				paint := chrome.WallpaperBackgroundPainter("", prefs, true)
				ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) }).Children(func() {
					View(c, m)
				})
			}, 960, 620)
			tt.SetTime(time.Unix(1000, 0))
			for _, fx := range tt.SceneEffects() {
				if fx.Blur > 0 {
					t.Fatalf("section %s emitted blur OpEffect inside settings body (want 0; only static ModalGlassMaterial may blur): %+v", sec, tt.SceneEffects())
				}
			}
		})
	}
}

func TestSettingsModalScrollZeroRebuildsAndConstantOpEffects(t *testing.T) {
	prefs, ed, _ := setupGlassGradientFixture(t)
	m, minimal := richScrollModel(t, prefs, ed)

	for _, tc := range []struct {
		name         string
		sec          SectionID
		hoverTarget  string
		bottomTarget string
		clickAfter   func()
	}{
		{
			name:         "appearance",
			sec:          SectionAppearance,
			hoverTarget:  "开启极简模式",
			bottomTarget: "更多字体设置",
		},
		{
			name:         "plugins",
			sec:          SectionPlugins,
			hoverTarget:  "插件能力 00",
			bottomTarget: "builtin-plugin-11",
		},
		{
			name:         "models",
			sec:          SectionModels,
			hoverTarget:  "Provider 00",
			bottomTarget: "Provider 19",
		},
		{
			name:         "general",
			sec:          SectionGeneral,
			hoverTarget:  "关闭窗口时",
			bottomTarget: "快捷键",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*minimal = false
			activateSettingsSection(&m, tc.sec)

			tt := ui.NewTester(func(c *ui.Context) {
				design.Bind(c, design.Light, ui.RGB(77, 107, 254), ui.RGB(255, 255, 255))
				paint := chrome.WallpaperBackgroundPainter("", prefs, true)
				ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) }).Children(func() {
					ModalView(c, m)
				})
			}, 1080, 560)
			t0 := time.Unix(1000, 0)
			tt.SetTime(t0)
			tt.SetTime(t0.Add(time.Second))

			// Baseline OpEffect invariant: at most 1 static modal blur effect plus
			// static ambient background, never any inner card/pill blur.
			baseFX := tt.SceneEffects()
			blurCount := 0
			for _, fx := range baseFX {
				if fx.Blur > 0 {
					blurCount++
				}
			}
			if blurCount != 1 {
				t.Fatalf("%s expected exactly 1 static modal blur OpEffect, got %d: %+v", tc.name, blurCount, baseFX)
			}

			beforeTop, ok := tt.Find(tc.hoverTarget)
			if !ok || beforeTop.W <= 0 || beforeTop.H <= 0 {
				t.Fatalf("%s initial hover target %q not visible: ok=%v rect=%+v", tc.name, tc.hoverTarget, ok, beforeTop)
			}

			// Hover over an interactive element in the scrollable right pane.
			hoverRect := beforeTop
			px, py := hoverRect.X+hoverRect.W/2, hoverRect.Y+hoverRect.H/2
			if px < 320 {
				px = 600
			}
			if py < 120 {
				py = 240
			}
			tt.Move(px, py)
			tt.Frame()

			assertEffectsUnchanged := func(stepDesc string) {
				t.Helper()
				cur := tt.SceneEffects()
				if len(cur) != len(baseFX) {
					t.Fatalf("%s SceneEffects count changed (%d -> %d): %+v", stepDesc, len(baseFX), len(cur), cur)
				}
				for i := range cur {
					if cur[i] != baseFX[i] {
						t.Fatalf("%s SceneEffects[%d] drifted: got=%+v want=%+v", stepDesc, i, cur[i], baseFX[i])
					}
				}
			}

			// 1. Discrete smooth wheel over hovered controls: 0 rebuilds + 0 OpEffect drift.
			tt.SetSmoothWheel(true)
			for tick := range 3 {
				tt.DispatchScroll(px, py, 0, 90, false)
				for frame := range 32 {
					rebuilt, more := tt.StepSurfaceFrame(16 * time.Millisecond)
					if rebuilt {
						t.Fatalf("%s discrete wheel tick %d frame %d rebuilt view", tc.name, tick, frame)
					}
					assertEffectsUnchanged(fmt.Sprintf("%s discrete[%d,%d]", tc.name, tick, frame))
					if !more {
						break
					}
				}
			}

			// 2. Precise trackpad/wheel over hovered controls: 0 rebuilds + 0 OpEffect drift.
			preciseSteps := 15
			if tc.sec == SectionAppearance {
				preciseSteps = 80
			}
			for step := range preciseSteps {
				tt.DispatchScroll(px, py, 0, 36, true)
				rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
				if rebuilt {
					t.Fatalf("%s Precise wheel step %d rebuilt view", tc.name, step)
				}
				assertEffectsUnchanged(fmt.Sprintf("%s precise[%d]", tc.name, step))
				if tc.sec == SectionAppearance {
					if r, found := tt.Find(tc.bottomTarget); found && r.W > 0 && r.H > 0 && r.Y >= 80 && r.Y+r.H <= 460 {
						break
					}
				}
			}

			tt.SettleScroll()
			afterTop, okTop := tt.Find(tc.hoverTarget)
			if tc.sec != SectionGeneral {
				if okTop && afterTop.H > 0 && afterTop.Y >= beforeTop.Y-100 {
					t.Fatalf("%s expected real scroll offset shift: beforeY=%v afterRect=%+v", tc.name, beforeTop.Y, afterTop)
				}
			}
			if tc.sec == SectionAppearance {
				if tt.HasText("文本字体") {
					t.Fatal("unexpected expanded font family row before click")
				}
				btnRect, found := tt.Find(tc.bottomTarget)
				if !found || btnRect.W <= 0 || btnRect.H <= 0 || btnRect.Y < 80 || btnRect.Y+btnRect.H > 460 {
					t.Fatalf("after scrolling Appearance, expected %q cleanly inside viewport [80..460], got ok=%v rect=%+v", tc.bottomTarget, found, btnRect)
				}
				if err := tt.Click(tc.bottomTarget); err != nil {
					t.Fatalf("post-scroll click %q: %v", tc.bottomTarget, err)
				}
				tt.Frame()
				if !tt.HasText("文本字体") {
					t.Fatalf("post-scroll click on %q did not hit and expand font family controls", tc.bottomTarget)
				}

				// 3. Scrollbar thumb drag upward from bottom: 0 rebuilds + 0 OpEffect drift.
				thumb, okThumb := tt.ScrollThumbRect("设置内容")
				if !okThumb {
					t.Fatal("settings vertical scrollbar thumb not found")
				}
				dragX := thumb.X + thumb.W/2
				dragY := thumb.Y + thumb.H/2
				tt.Move(dragX, dragY)
				tt.Frame()
				tt.DispatchPointerDown(dragX, dragY)
				tt.Frame()
				if !tt.ScrollDragging() {
					t.Fatalf("expected scrollbar thumb press at (%v,%v) inside %+v to start scrollDrag", dragX, dragY, thumb)
				}
				stepDelta := max(float32(12), (dragY-thumb.H/2-60)/14)
				for step := 1; step <= 15; step++ {
					tt.DispatchPointerMove(dragX, dragY-float32(step)*stepDelta)
					rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
					if rebuilt {
						t.Fatalf("appearance scrollbar drag step %d rebuilt view", step)
					}
					assertEffectsUnchanged(fmt.Sprintf("appearance scrollbar-drag[%d]", step))
				}
				tt.DispatchPointerUp(dragX, dragY-15*stepDelta)
				tt.Frame()
				afterDragThumb, okDragThumb := tt.ScrollThumbRect("设置内容")
				if !okDragThumb || afterDragThumb.Y >= thumb.Y-10 {
					t.Fatalf("expected scrollbar upward drag to move thumb up from %+v, got ok=%v rect=%+v", thumb, okDragThumb, afterDragThumb)
				}
				afterDragTop, okDragTop := tt.Find(tc.hoverTarget)
				if !okDragTop || afterDragTop.H <= 0 {
					t.Fatalf("expected scrollbar upward drag to reveal top control %q, got ok=%v rect=%+v", tc.hoverTarget, okDragTop, afterDragTop)
				}
			}
		})
	}
}
