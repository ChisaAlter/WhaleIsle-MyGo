package main

import (
	"image/png"
	"os"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/config"
	"whaleisle/internal/shortcuts"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
)

func newCommandPaletteTestState(t *testing.T) *mainState {
	t.Helper()
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &mainState{cfgStore: cfg, applicationMenu: &desktopApplicationMenu{}}
}

func fullTestFrameModel(t *testing.T) (*frame.Model, *map[string]int) {
	t.Helper()
	hits := map[string]int{}
	sizes := frame.DefaultLayout()
	store := session.New()
	m := &frame.Model{
		Sizes:                 &sizes,
		Store:                 store,
		OnCreateSession:       func() { hits["session.new"]++ },
		OnBrowseWorkspace:     func() { hits["workspace.open"]++ },
		OnOpenSettings:        func() { hits["settings.open"]++ },
		OnToggleTools:         func() { hits["tools.toggle"]++ },
		OnToggleTerminal:      func() { hits["terminal.toggle"]++ },
		OnOpenWorkspaceLocal:  func() { hits["workspace.openLocal"]++ },
		OnOpenBrowserPreview:  func() { hits["browser.open"]++ },
		OnOpenHostTerminal:    func() { hits["terminal.host"]++ },
		OnNewHostTerminal:     func() { hits["terminal.new"]++ },
		OnOpenMarket:          func() { hits["market.open"]++ },
		OnOpenSchedule:        func() { hits["schedule.open"]++ },
		OnOpenAssistant:       func() { hits["assistant.open"]++ },
		OnOpenDesktopSettings: func() { hits["launcher.open"]++ },
		OnOpenWorkspaceFiles:  func(frame.WorkspaceFilesTarget) { hits["workspace.files"]++ },
	}
	return m, &hits
}

func TestCommandPaletteCatalogCoversAllRegisteredCommands(t *testing.T) {
	s := newCommandPaletteTestState(t)
	fm, _ := fullTestFrameModel(t)

	items := s.commandPaletteItems(fm, "")
	allCmds := shortcuts.Commands()
	// terminal.find, terminal.focusLeave, terminal.promptPrevious, and terminal.promptNext
	// are dynamically enabled only when a terminal owns focus or has find open.
	wantCount := len(allCmds) - 4
	if len(items) != wantCount {
		gotIDs := make(map[string]bool, len(items))
		for _, it := range items {
			gotIDs[it.ID] = true
		}
		var missing []string
		for _, c := range allCmds {
			if !gotIDs[c.ID] {
				missing = append(missing, c.ID)
			}
		}
		t.Fatalf("commandPaletteItems returned %d items, want %d; missing=%v", len(items), wantCount, missing)
	}

	seen := map[string]bool{}
	for _, it := range items {
		if seen[it.ID] {
			t.Fatalf("duplicate command ID in palette items: %s", it.ID)
		}
		seen[it.ID] = true
		if it.Label == "" || it.Group == "" || it.Keywords == "" {
			t.Fatalf("command %s missing label/group/keywords: %+v", it.ID, it)
		}
	}

	// Verify previously-unbound commands and new commandPalette.open are all present.
	for _, id := range []string{
		"tools.toggle.alternate",
		"settings.mcp",
		"settings.skills",
		"settings.about",
		"window.zoomIn",
		"window.zoomOut",
		"terminal.toggle",
		"commandPalette.open",
	} {
		if !seen[id] {
			t.Errorf("expected command %q in unified command palette catalog", id)
		}
	}
}

func TestCommandPaletteMRUAndCrossLayerDispatch(t *testing.T) {
	s := newCommandPaletteTestState(t)
	fm, hits := fullTestFrameModel(t)

	ui.NewTester(func(c *ui.Context) {
		s.commandPaletteOpen = true
		s.commandPaletteQuery = "mcp"
		if !s.dispatchCommandPaletteAction(c, fm, "settings.mcp") {
			t.Fatal("failed to dispatch application-level command settings.mcp")
		}
		if s.commandPaletteOpen || s.commandPaletteQuery != "" {
			t.Fatalf("expected palette closed and query cleared after dispatch, open=%v query=%q", s.commandPaletteOpen, s.commandPaletteQuery)
		}

		s.commandPaletteOpen = true
		s.commandPaletteQuery = "new"
		if !s.dispatchCommandPaletteAction(c, fm, "session.new") {
			t.Fatal("failed to dispatch page-level command session.new")
		}
	}, 900, 600)

	if !s.currentRoute().IsSettings() || !s.settingsMCPActive {
		t.Fatalf("settings.mcp did not navigate to MCP settings: route=%v mcp=%v", s.currentRoute(), s.settingsMCPActive)
	}
	if (*hits)["session.new"] != 1 {
		t.Fatalf("session.new hit count = %d, want 1", (*hits)["session.new"])
	}

	// Verify MRU order and cap of 6 (and commandPalette.open is not recorded).
	for _, id := range []string{"settings.skills", "settings.about", "window.zoomIn", "window.zoomOut", "window.actualSize", "commandPalette.open"} {
		s.recordCommandPaletteRecent(id)
	}
	gotRecent := s.commandPaletteRecentCopy()
	wantRecent := []string{"window.actualSize", "window.zoomOut", "window.zoomIn", "settings.about", "settings.skills", "session.new"}
	if !slices.Equal(gotRecent, wantRecent) {
		t.Fatalf("MRU = %v, want %v", gotRecent, wantRecent)
	}

	// Empty query projects "Recent" group at top with deduplicated items.
	emptyItems := s.commandPaletteItems(fm, "")
	recentGroup := i18n.T(i18n.KeyCmdPaletteGroupRecent)
	for i, wantID := range wantRecent {
		if emptyItems[i].ID != wantID || emptyItems[i].Group != recentGroup {
			t.Fatalf("emptyItems[%d] = (%s, %s), want (%s, %s)", i, emptyItems[i].ID, emptyItems[i].Group, wantID, recentGroup)
		}
	}

	// Non-empty query keeps functional group and populates RecentRank for tie-breaking.
	queryItems := s.commandPaletteItems(fm, "settings")
	foundRank := map[string]int{}
	for _, it := range queryItems {
		if it.Group == recentGroup {
			t.Fatalf("non-empty query should not emit Recent group header on item %s", it.ID)
		}
		if it.RecentRank > 0 {
			foundRank[it.ID] = it.RecentRank
		}
	}
	if foundRank["window.actualSize"] != 1 || foundRank["settings.skills"] != 5 {
		t.Fatalf("unexpected RecentRank values: %+v", foundRank)
	}
}

func TestCommandPaletteModShiftPToggleAndSuppression(t *testing.T) {
	s := newCommandPaletteTestState(t)
	fm, _ := fullTestFrameModel(t)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			s.registerApplicationCommands(c)
			s.renderCommandPalette(c, fm)
		})
	}, 900, 600)

	// Press Mod+Shift+P to open.
	tt.PhysicalKeyDown("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false, false, false)
	tt.PhysicalKeyUp("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false)
	if !s.commandPaletteOpen {
		t.Fatal("Mod+Shift+P did not open command palette")
	}

	// Press Mod+Shift+P again while palette is open to close it.
	tt.PhysicalKeyDown("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false, false, false)
	tt.PhysicalKeyUp("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false)
	if s.commandPaletteOpen {
		t.Fatal("second Mod+Shift+P did not close command palette")
	}

	// While recording a shortcut, Mod+Shift+P must be suppressed.
	editor := s.pageShortcutEditor()
	editor.BeginRecording("settings.open")
	tt.Frame()
	tt.PhysicalKeyDown("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false, false, false)
	tt.PhysicalKeyUp("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false)
	if s.commandPaletteOpen {
		t.Fatal("command palette opened while shortcut editor was recording")
	}

	// While reset confirmation is pending, Mod+Shift+P must be suppressed.
	editor.CancelRecording()
	editor.RequestReset()
	tt.Frame()
	tt.PhysicalKeyDown("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false, false, false)
	tt.PhysicalKeyUp("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false)
	if s.commandPaletteOpen {
		t.Fatal("command palette opened while shortcut reset was pending")
	}
	editor.CancelReset()

	// While quitting, Mod+Shift+P must be suppressed.
	s.mu.Lock()
	s.quitting = true
	s.mu.Unlock()
	tt.Frame()
	tt.PhysicalKeyDown("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false, false, false)
	tt.PhysicalKeyUp("KeyP", ui.KeyP, ui.Cmd|ui.Shift, false)
	if s.commandPaletteOpen {
		t.Fatal("command palette opened while quitting")
	}
}

func TestCommandPalettePreviewRender(t *testing.T) {
	s := newCommandPaletteTestState(t)
	fm, _ := fullTestFrameModel(t)
	s.recordCommandPaletteRecent("pane.split")
	s.recordCommandPaletteRecent("settings.mcp")
	s.commandPaletteOpen = true

	tt := ui.NewTester(func(c *ui.Context) {
		th := *c.Theme()
		th.Dark = true
		c.SetTheme(&th)
		ui.Box(c).Fill().Background(ui.Hex("#121315")).Children(func() {
			s.renderCommandPalette(c, fm)
		})
	}, 960, 620)
	if !tt.HasText(i18n.T(i18n.KeyCmdPaletteGroupRecent)) {
		t.Fatal("preview did not render Recent group header")
	}
	if !tt.HasText(i18n.T(i18n.KeyCmdPaletteFooterHints)) {
		t.Fatal("preview did not render footer hints")
	}
	if out := os.Getenv("COMMAND_PALETTE_PREVIEW_OUT"); out != "" {
		f, err := os.Create(out)
		if err != nil {
			t.Fatalf("create preview png: %v", err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatalf("encode preview png: %v", err)
		}
	}
}
