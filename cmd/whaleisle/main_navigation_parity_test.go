package main

import (
	"image/color"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/paths"
	"whaleisle/internal/product"
	"whaleisle/internal/shortcutprefs"
	"whaleisle/internal/shortcuts"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
)

func TestMainNavigationRendersCurrentRouteAndCommittedShortcut(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })
	profile := "desktop:" + shortcutPlatform()
	var savedShortcuts []byte
	prefs := shortcutprefs.New(profile, func() ([]byte, error) { return append([]byte(nil), savedShortcuts...), nil }, func(data []byte) error {
		savedShortcuts = append([]byte(nil), data...)
		return nil
	})
	prefs.SetDefinitions("native", shortcuts.SharedDefinitions(profile))
	store := session.New()
	cfgStore, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &mainState{sessions: store, shortcutPreferences: prefs, cfgStore: cfgStore}
	sizes := frame.DefaultLayout()
	query, rename, draft := "", "", ""
	tt := ui.NewTester(func(c *ui.Context) {
		s.withMainNavigation(c, true, &frame.Model{
			Store: store, Sizes: &sizes, ThemeID: "deepseek.light", SessionSearch: &query,
			RenameSessionID: &rename, RenameDraft: &draft,
		}, func() { ui.Text(c, "Resident conversation fixture") })
	}, 1200, 800)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	labels := []string{i18n.T(i18n.KeySidebarMarket), i18n.T(i18n.KeySidebarSchedule), i18n.T(i18n.KeySidebarAssistant)}
	idle, hovered := map[string]color.RGBA{}, map[string]color.RGBA{}
	for _, label := range labels {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatal("missing navigation", label)
		}
		tt.Move(1199, 700)
		idle[label] = tt.Image().RGBAAt(258, int(r.Y+11))
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		hovered[label] = tt.Image().RGBAAt(258, int(r.Y+11))
		if hovered[label] == idle[label] {
			t.Fatal("navigation hover absent", label)
		}
	}
	check := func(selected int) {
		t.Helper()
		tt.Move(1199, 700)
		tt.Frame()
		for index, label := range labels {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatal("missing navigation", label)
			}
			got := tt.Image().RGBAAt(258, int(r.Y+11))
			if index == selected {
				if got == idle[label] {
					t.Fatalf("selected%d row%d paint=%v matched idle", selected, index, got)
				}
				if got == hovered[label] {
					t.Fatalf("selected%d row%d paint=%v must differ from hover %v", selected, index, got, hovered[label])
				}
			} else if got != idle[label] {
				t.Fatalf("selected%d row%d paint=%v want=%v", selected, index, got, idle[label])
			}
		}
	}
	for index, label := range labels {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		// Whale's source sidebar action opens its canonical conversation, not
		// the separate native management panel. Without a ready Host it stays
		// on the conversation and reports that readiness is required.
		if s.currentRoute().IsMarket() != (index == 0) || s.currentRoute().IsSchedule() != (index == 1) || s.assistantService().Open() {
			t.Fatal("real route callback did not select its panel")
		}
		if index == 2 {
			check(-1)
		} else {
			check(index)
		}
	}
	if runtime.GOOS != "darwin" {
		if err := tt.Click(product.Name); err != nil {
			t.Fatal(err)
		}
		if !s.currentRoute().IsConversation() || s.assistantService().Open() {
			t.Fatal("brand action did not reveal the conversation")
		}
		check(-1)
	}
	label := i18n.T(i18n.KeySidebarNewSessionFallback)
	now := time.Unix(3000, 0)
	tt.SetTime(now)
	r, ok := tt.Find(label)
	if !ok {
		t.Fatal("new session missing")
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if after, ok := tt.Find(label); !ok || after != r {
		t.Fatalf("hovering new session shifted layout: %+v -> %+v", r, after)
	}
	tt.SetTime(now.Add(time.Second))
	display := func() string {
		return shortcuts.FormatDisplay(shortcuts.Resolve(s.pageShortcutBindings())["session.new"].String())
	}
	initialHint := display()
	if !tt.HasText(initialHint) {
		t.Fatalf("initial shared default not displayed in tooltip: %v", tt.Texts())
	}
	binding := &shortcutprefs.Binding{Code: "F8", Modifiers: []string{"primary", "alt"}}
	result := prefs.Apply("native", prefs.Accepted().Revision, []shortcutprefs.Edit{{Type: "set", ID: "session.new", Binding: binding}})
	if result.Status != "saved" {
		if result.Snapshot.Error != nil {
			t.Fatalf("fixture preference edit status=%s error=%s issue=%s", result.Status, *result.Snapshot.Error, result.Issue)
		}
		t.Fatalf("fixture preference edit=%+v", result)
	}
	tt.SetTime(now.Add(1500 * time.Millisecond))
	customHint := display()
	if !tt.HasText(customHint) || tt.HasText(initialHint) {
		t.Fatal("committed binding edit did not reach visible tooltip hint")
	}
	result = prefs.Apply("native", prefs.Accepted().Revision, []shortcutprefs.Edit{{Type: "set", ID: "session.new", Binding: nil}})
	if result.Status != "saved" {
		t.Fatalf("fixture unbind=%+v", result)
	}
	tt.SetTime(now.Add(2000 * time.Millisecond))
	if tt.HasText(customHint) {
		t.Fatal("committed unbind retained stale tooltip hint")
	}
}

func TestWorkspaceFilesShortcutRoutesFromExclusivePanelsInPrimaryAndFallback(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	profile := "desktop:" + shortcutPlatform()
	prefs := shortcutprefs.New(profile, func() ([]byte, error) { return nil, nil }, func([]byte) error { return nil })
	prefs.SetDefinitions("native", shortcuts.SharedDefinitions(profile))
	store := session.New()
	store.Select("sess-main")
	cfgStore, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &mainState{sessions: store, shortcutPreferences: prefs, cfgStore: cfgStore}
	s.selectMainPanel("plugins")
	if !s.currentRoute().IsMarket() {
		t.Fatal("expected market exclusive panel before triggering workspace.files")
	}
	sizes := frame.DefaultLayout()
	query, rename, draft := "", "", ""
	tt := ui.NewTester(func(c *ui.Context) {
		s.withMainNavigation(c, true, &frame.Model{
			Store: store, Sizes: &sizes, ThemeID: "deepseek.light", WorkspaceRoot: "/workspace/main",
			SessionSearch: &query, RenameSessionID: &rename, RenameDraft: &draft,
		}, func() { ui.Button(c, "Plugins surface").Focus() })
		s.paintQuickOpenOverlay(c, store, &s.fileTabs, sizes.Workspace, "bind-1", "sess-main", "/workspace/main", nil, false)
	}, 1200, 800)
	tt.PhysicalKeyDown("KeyP", ui.KeyP, ui.Cmd, false, false, false)
	tt.PhysicalKeyUp("KeyP", ui.KeyP, ui.Cmd, false)
	tt.Frame()
	if !s.currentRoute().IsMarket() {
		t.Fatalf("withMainNavigation Mod+P should keep exclusive panel active while Quick Open is open: route=%v", s.currentRoute())
	}
	if !s.quickOpen.Open {
		t.Fatal("withMainNavigation Mod+P did not open Quick Open overlay")
	}
	s.mu.Lock()
	open, gotTarget := s.filesPaneOpen, s.workspaceFilesTarget
	s.mu.Unlock()
	if open {
		t.Fatalf("withMainNavigation Mod+P should not force right files pane open: filesPaneOpen=%v", open)
	}
	if gotTarget.SessionID != "sess-main" || gotTarget.RootSessionID != "sess-main" || gotTarget.WorkspaceRoot != "/workspace/main" {
		t.Fatalf("withMainNavigation Mod+P target = %+v", gotTarget)
	}

	// Mod+W closes the foreground Quick Open overlay via closeForegroundModal without closing the window.
	tt.PhysicalKeyDown("KeyW", ui.KeyW, ui.Cmd, false, false, false)
	tt.PhysicalKeyUp("KeyW", ui.KeyW, ui.Cmd, false)
	tt.Frame()
	if s.quickOpen.Open {
		t.Fatal("Mod+W did not close foreground Quick Open overlay")
	}

	s.selectMainPanel("schedule")
	if !s.currentRoute().IsSchedule() {
		t.Fatal("expected schedule exclusive panel before fallback callback")
	}
	s.mu.Lock()
	s.filesPaneOpen = false
	s.rightPaneTab = "diff"
	s.mu.Unlock()
	localOpen := false
	localTab := "diff"
	wantTarget := frame.WorkspaceFilesTarget{
		PaneID:        "workspace-pane-9",
		SessionID:     "sess-child",
		RootSessionID: "sess-main",
		SubagentAddress: session.AgentSessionAddress{
			Kind:            "subagent",
			ParentSessionID: "sess-main",
			ChildSessionID:  "sess-child",
			Mode:            "continuable",
		},
		WorkspaceRoot: "/workspace/proj",
	}
	fallback := s.fallbackOpenWorkspaceFiles(&localOpen, &localTab)
	fallback(wantTarget)
	if !s.currentRoute().IsConversation() {
		t.Fatalf("fallback callback did not call selectMainPanel(\"\"): route=%v", s.currentRoute())
	}
	s.mu.Lock()
	open, tab, gotTarget := s.filesPaneOpen, s.rightPaneTab, s.workspaceFilesTarget
	s.mu.Unlock()
	if !open || tab != "files" || !localOpen || localTab != "files" {
		t.Fatalf("fallback callback sync: state=(%v,%q) local=(%v,%q)", open, tab, localOpen, localTab)
	}
	if gotTarget != wantTarget {
		t.Fatalf("fallback callback target = %+v, want %+v", gotTarget, wantTarget)
	}
}
