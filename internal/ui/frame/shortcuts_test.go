package frame

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	termui "whaleisle/internal/ui/terminal"
)

func TestPageCommandsRespectInputOwnership(t *testing.T) {
	settings, folders, panels, terminals, customKeys := 0, 0, 0, 0, 0
	text, mode := "", "page"
	modal := false
	model := Model{Store: session.New(),
		OnOpenSettings: func() { settings++ }, OnBrowseWorkspace: func() { folders++ },
		OnToggleTools: func() { panels++ }, OnToggleTerminal: func() { terminals++ },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		registerPageCommands(c, model)
		switch mode {
		case "page":
			ui.Button(c, "Page").Focus()
		case "editor":
			ui.TextInput(c, &text).Label("Editor").Focus()
		case "custom":
			ui.Column(c).Focusable().Focus().HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputKeyDown {
					customKeys++
					return true
				}
				return false
			})
		}
		ui.DialogBase(c, &modal, func(backdrop, panel ui.Element) { panel.Children(func() { ui.Button(c, "Dialog").Focus() }) })
	}, 600, 400)
	for _, chord := range []struct {
		mods ui.Modifiers
		key  ui.Key
		code string
	}{
		{ui.Cmd, ui.KeyComma, "Comma"}, {ui.Cmd, ui.KeyO, "KeyO"}, {ui.Cmd, ui.KeyBackslash, "Backslash"},
		{ui.Cmd | ui.Alt, ui.KeyB, "KeyB"}, {ui.Cmd, ui.KeyBackquote, "Backquote"},
	} {
		pressFramePhysicalKey(tt, chord.mods, chord.key, chord.code)
	}
	wantTerminals := 1
	if runtime.GOOS == "darwin" {
		wantTerminals = 0 // macOS leaves its system window-switching chord unbound by default.
	}
	if settings != 1 || folders != 1 || panels != 2 || terminals != wantTerminals {
		t.Fatalf("dispatch: %d %d %d %d", settings, folders, panels, terminals)
	}
	pressFramePhysicalKey(tt, 0, ui.KeyO, "KeyO")
	pressFramePhysicalKey(tt, ui.Cmd|ui.Shift, ui.KeyComma, "Comma")
	if folders != 1 || settings != 1 {
		t.Fatal("unbound chord was captured")
	}
	mode = "editor"
	tt.Frame()
	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyComma, "Comma")
	tt.Compose("ni", 2)
	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyO, "KeyO")
	tt.Type("你")
	if settings != 2 || folders != 1 || text != "你" {
		t.Fatalf("editor/IME: settings=%d folders=%d text=%q", settings, folders, text)
	}
	mode = "custom"
	tt.Frame()
	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyBackquote, "Backquote")
	if runtime.GOOS == "darwin" {
		if terminals != 0 || customKeys != 1 {
			t.Fatalf("darwin unbound chord should reach custom input: terminal=%d keys=%d", terminals, customKeys)
		}
		// A bound page command still takes precedence over custom input on macOS.
		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyBackslash, "Backslash")
		if panels != 3 || customKeys != 1 {
			t.Fatalf("darwin bound command stolen by custom input: panels=%d keys=%d", panels, customKeys)
		}
	} else if terminals != wantTerminals+1 || customKeys != 0 {
		t.Fatalf("custom input stolen: terminal=%d keys=%d", terminals, customKeys)
	}
	mode = "page"
	modal = true
	tt.Frame()
	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyComma, "Comma")
	if settings != 2 {
		t.Fatal("modal command escaped")
	}
	modal = false
	tt.Frame()
	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyComma, "Comma")
	if settings != 3 {
		t.Fatal("page command did not recover after modal")
	}
}

func TestGlobalSearchShortcutFocusesActualDrawerOrSidebarInput(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		width        int
	}{{"phone", i18n.LocaleZH, 360}, {"desktop", i18n.LocaleEN, 768}} {
		t.Run(tc.name, func(t *testing.T) {
			prior := i18n.Locale()
			i18n.SetLocale(tc.locale)
			defer i18n.SetLocale(prior)
			sizes := DefaultLayout()
			sizes.Sidebar = 0
			query, focus := "", false
			model := Model{Sizes: &sizes, Store: session.New(), SessionSearch: &query, SessionSearchFocus: &focus,
				PageShortcutBindings: map[string]string{"session.search": "Mod+Shift+K"}}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					registerPageCommands(c, model)
					navigation := func() {
						snap := model.Store.Published().Value
						snap.WorkspaceReady, snap.ScratchCwd = true, "/scratch"
						snap.Items = []session.Item{{SessionID: "old-meeting", Title: "Meeting history", Cwd: "/scratch"}}
						navigationViewPtr(c, &model, snap)
					}
					sidebarColumns(c, &sizes, navigation, func() { ui.Text(c, "Conversation area") })
				})
			}, tc.width, 820)
			if !sizes.sidebarCollapsed() {
				t.Fatal("fixture did not start with a collapsed sidebar")
			}
			pressFramePhysicalKey(tt, ui.Cmd|ui.Shift, ui.KeyK, "KeyK")
			if sizes.sidebarCollapsed() || focus || !tt.Focused(i18n.T(i18n.KeySidebarSearch)) {
				t.Fatalf("search chord did not focus the real search input: collapsed=%v request=%v", sizes.sidebarCollapsed(), focus)
			}
			tt.Type("meeting")
			if query != "meeting" {
				t.Fatalf("typing went somewhere other than session search: %q", query)
			}
			tt.Key(0, ui.KeyDown)
			if !tt.Focused("Open search result old-meeting") {
				t.Fatal("drawer search did not give focus to the existing session result")
			}
			tt.Key(0, ui.KeyEscape)
			if sizes.sidebarCollapsed() || query != "" || !tt.Focused(i18n.T(i18n.KeySidebarSearch)) {
				t.Fatalf("escape should close search before the surrounding drawer: collapsed=%v query=%q", sizes.sidebarCollapsed(), query)
			}
			if tc.name == "phone" {
				tt.Key(0, ui.KeyEscape)
				if !sizes.sidebarCollapsed() || !tt.Focused(i18n.T(i18n.KeySidebarExpand)) {
					t.Fatal("second Escape did not close the drawer and restore its opener")
				}
			}
		})
	}
}

// Production commands consume physical surface codes. Logical-only Tester.Key
// deliberately supplies no code and remains appropriate for native edit commands.
func pressFramePhysicalKey(tt *ui.Tester, mods ui.Modifiers, key ui.Key, code string) {
	tt.PhysicalKeyDown(code, key, mods, false, false, false)
	tt.PhysicalKeyUp(code, key, mods, false)
}

func TestTerminalFindShortcutDispatchesOnlyWhenTerminalFocused(t *testing.T) {
	p := termui.Open("", false)
	defer p.Close()
	if pageCommandEnabled(&Model{Terminal: p}, false, "terminal.find") {
		t.Fatal("terminal.find should be disabled when no terminal pane is focused")
	}
	h := &termui.HostState{}
	if pageCommandEnabled(&Model{HostTerminalUI: h}, false, "terminal.find") {
		t.Fatal("terminal.find should be disabled when Host terminal has no active session")
	}
	// Verify terminal scope registration allows dispatching inside a TerminalShortcutScope element.
	mods := ui.Cmd | ui.Shift
	if runtime.GOOS == "darwin" {
		mods = ui.Cmd
	}
	triggered := false
	tt := ui.NewTester(func(c *ui.Context) {
		termBox := ui.Box(c).Focusable().Focus().Label("Terminal")
		ui.TerminalShortcutScope(termBox)
		if c.PhysicalShortcut(mods, "KeyF", "", "terminal.find-test", "terminal") {
			triggered = true
		}
	}, 400, 200)
	pressFramePhysicalKey(tt, mods, ui.KeyF, "KeyF")
	if !triggered {
		t.Fatal("terminal.find physical shortcut did not trigger inside TerminalShortcutScope")
	}
}

func TestPageCommandsSuppressedWhenShortcutInputCaptured(t *testing.T) {
	settingsCalls, closeModalCalls, closeWindowCalls, recorderKeys := 0, 0, 0, 0
	closeKey := ui.KeyW
	closeCode := "KeyW"
	var overrides map[string]string
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		// Fallback grammar reserves Mod+W; rebind page.close for non-desktop test hosts.
		closeKey = ui.KeyF9
		closeCode = "F9"
		overrides = map[string]string{"page.close": "Mod+F9"}
	}
	model := Model{
		Store:                 session.New(),
		PageShortcutBindings:  overrides,
		ShortcutInputCaptured: true,
		OnOpenSettings:        func() { settingsCalls++ },
		OnCloseForegroundModal: func() bool {
			closeModalCalls++
			return true
		},
		OnCloseWindow: func() { closeWindowCalls++ },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		registerPageCommands(c, model)
		ui.Column(c).Focusable().Focus().HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown {
				recorderKeys++
				return true
			}
			return false
		})
	}, 600, 400)

	// While captured (recording or reset confirmation), page.close and settings.open
	// must not fire, and the key reaches the focused input handler.
	pressFramePhysicalKey(tt, ui.Cmd, closeKey, closeCode)
	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyComma, "Comma")
	if closeModalCalls != 0 || closeWindowCalls != 0 || settingsCalls != 0 {
		t.Fatalf("page commands fired while ShortcutInputCaptured: closeModal=%d closeWindow=%d settings=%d", closeModalCalls, closeWindowCalls, settingsCalls)
	}
	if recorderKeys != 2 {
		t.Fatalf("captured keys did not reach focused handler: got %d, want 2", recorderKeys)
	}

	// Once released, page commands resume normal dispatch.
	model.ShortcutInputCaptured = false
	tt.Frame()
	pressFramePhysicalKey(tt, ui.Cmd, closeKey, closeCode)
	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyComma, "Comma")
	if closeModalCalls != 1 || settingsCalls != 1 {
		t.Fatalf("page commands did not resume after release: closeModal=%d settings=%d", closeModalCalls, settingsCalls)
	}
}
