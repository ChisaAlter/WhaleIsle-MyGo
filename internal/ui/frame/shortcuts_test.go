package frame

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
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
			if !tt.Focused(archiveText("打开搜索结果 ", "Open search result ") + "old-meeting") {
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

func TestWorkspaceFilesShortcutRoutesFocusedPaneAndSubagent(t *testing.T) {
	t.Run("focused split docked pane opens files in its dock group", func(t *testing.T) {
		store := session.New()
		store.Select("sess-main")
		w := &WorkspacePanes{}
		left := w.leaf("files")
		right := w.leaf("host-terminal")
		w.Root = &WorkspacePane{ID: "split-1", Axis: "row", Ratio: 0.5, First: left, Second: right}
		w.Active, w.route = left.ID, left.Kind
		sizes := DefaultLayout()
		sizes.Workspace = w

		var got []WorkspaceFilesTarget
		model := Model{
			Store:         store,
			Sizes:         &sizes,
			WorkspaceRoot: "/workspace/main",
			RightPaneOpen: true,
			OnOpenWorkspaceFiles: func(target WorkspaceFilesTarget) {
				got = append(got, target)
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			registerPageCommands(c, model)
			ui.Column(c).FocusBind(&w.focusedResource, right.ID).Children(func() {
				ui.Button(c, "Right Terminal").Focus()
			})
		}, 600, 400)
		tt.Frame()

		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		if len(got) != 1 {
			t.Fatalf("OnOpenWorkspaceFiles calls = %d, want 1", len(got))
		}
		if got[0].PaneID == "" || got[0].PaneID == left.ID || got[0].PaneID == right.ID {
			t.Fatalf("opened pane ID = %q, want new files tab in right split group (left=%q right=%q)", got[0].PaneID, left.ID, right.ID)
		}
		opened := w.Root.find(got[0].PaneID)
		if opened == nil || opened.Kind != "files" {
			t.Fatalf("opened pane = %+v, want kind=files", opened)
		}
		if w.Root.dockGroup(opened.ID) != w.Root.dockGroup(right.ID) {
			t.Fatalf("opened files tab was not placed in focused split dock group")
		}
		if w.focusPending != opened.ID || w.Active != opened.ID {
			t.Fatalf("focusPending=%q active=%q, want %q", w.focusPending, w.Active, opened.ID)
		}
		if got[0].SessionID != "sess-main" || got[0].RootSessionID != "sess-main" || got[0].WorkspaceRoot != "/workspace/main" {
			t.Fatalf("target = %+v", got[0])
		}
	})

	t.Run("focused docked subagentchat and authorized project file extract metadata", func(t *testing.T) {
		store := session.New()
		store.Select("sess-main")
		w := &WorkspacePanes{}
		addr := session.AgentSessionAddress{Kind: "subagent", ParentSessionID: "sess-main", ChildSessionID: "sess-child-dock", Mode: "continuable"}
		subPane := w.leaf("subagentchat")
		subPane.SubagentChat = &SubagentChatPaneState{Root: "sess-main", Address: addr, Title: "Worker"}
		authPane := w.leaf("files")
		authPane.Files = &WorkspaceFileState{
			ProjectTarget: &projectflow.FileTarget{
				ProjectID:            "proj-1",
				CoordinatorSessionID: "sess-coord",
				CanonicalPath:        "/workspace/proj/main.go",
				Root:                 "/workspace/proj",
			},
		}
		w.Root = &WorkspacePane{ID: "split-2", Axis: "row", Ratio: 0.5, First: subPane, Second: authPane}
		w.Active, w.route = subPane.ID, subPane.Kind
		sizes := DefaultLayout()
		sizes.Workspace = w

		focusID := subPane.ID
		var got []WorkspaceFilesTarget
		model := Model{
			Store:         store,
			Sizes:         &sizes,
			WorkspaceRoot: "/workspace/main",
			RightPaneOpen: true,
			OnOpenWorkspaceFiles: func(target WorkspaceFilesTarget) {
				got = append(got, target)
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			registerPageCommands(c, model)
			ui.Column(c).FocusBind(&w.focusedResource, focusID).Children(func() {
				ui.Button(c, "Focused Pane").Focus()
			})
		}, 600, 400)
		tt.Frame()

		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		if len(got) != 1 {
			t.Fatalf("subagentchat calls = %d, want 1", len(got))
		}
		if got[0].SessionID != "sess-child-dock" || got[0].RootSessionID != "sess-main" || got[0].SubagentAddress != addr {
			t.Fatalf("subagentchat target = %+v", got[0])
		}
		if w.focusPending != got[0].PaneID {
			t.Fatalf("subagentchat focusPending = %q, want %q", w.focusPending, got[0].PaneID)
		}

		focusID = authPane.ID
		tt.Frame()
		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		if len(got) != 2 {
			t.Fatalf("authorized project file calls = %d, want 2", len(got))
		}
		if got[1].SessionID != "sess-coord" || got[1].RootSessionID != "sess-coord" || got[1].WorkspaceRoot != "/workspace/proj" {
			t.Fatalf("authorized project file target = %+v", got[1])
		}
		if got[1].PaneID == authPane.ID || w.focusPending != got[1].PaneID {
			t.Fatalf("authorized project file opened pane=%q focusPending=%q authPane=%q", got[1].PaneID, w.focusPending, authPane.ID)
		}
	})

	t.Run("focused floating files pane raises without duplicate dock tab", func(t *testing.T) {
		store := session.New()
		store.Select("sess-main")
		w := &WorkspacePanes{}
		dockPane := w.leaf("host-terminal")
		floatFiles := w.leaf("files")
		floatFiles.Float = &WorkspaceFloat{X: 40, Y: 40, Width: 360, Height: 260, Order: 1}
		otherFloat := w.leaf("browser")
		otherFloat.Float = &WorkspaceFloat{X: 80, Y: 80, Width: 360, Height: 260, Order: 5}
		setDockTabs(dockPane, []*WorkspacePane{dockPane, floatFiles, otherFloat})
		w.Root = dockPane
		w.Active, w.route = otherFloat.ID, otherFloat.Kind
		sizes := DefaultLayout()
		sizes.Workspace = w

		var got []WorkspaceFilesTarget
		model := Model{
			Store:         store,
			Sizes:         &sizes,
			WorkspaceRoot: "/workspace/main",
			RightPaneOpen: true,
			OnOpenWorkspaceFiles: func(target WorkspaceFilesTarget) {
				got = append(got, target)
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			registerPageCommands(c, model)
			ui.Column(c).FocusBind(&w.focusedResource, floatFiles.ID).Children(func() {
				ui.Button(c, "Floating Files").Focus()
			})
		}, 600, 400)
		tt.Frame()

		beforeTabs := len(dockPane.dockTabs())
		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		if len(got) != 1 {
			t.Fatalf("floating files calls = %d, want 1", len(got))
		}
		if got[0].PaneID != floatFiles.ID {
			t.Fatalf("floating files PaneID = %q, want %q", got[0].PaneID, floatFiles.ID)
		}
		if floatFiles.Float.Order <= otherFloat.Float.Order {
			t.Fatalf("floating files was not raised: order=%d other=%d", floatFiles.Float.Order, otherFloat.Float.Order)
		}
		if w.Active != floatFiles.ID || w.focusPending != floatFiles.ID {
			t.Fatalf("floating files active=%q focusPending=%q, want %q", w.Active, w.focusPending, floatFiles.ID)
		}
		if afterTabs := len(dockPane.dockTabs()); afterTabs != beforeTabs {
			t.Fatalf("floating files created duplicate dock tab: before=%d after=%d", beforeTabs, afterTabs)
		}
	})

	t.Run("minimized float and hidden dock tab do not hijack Mod+P", func(t *testing.T) {
		store := session.New()
		store.Select("sess-main")
		w := &WorkspacePanes{}
		visibleDock := w.leaf("host-terminal")
		hiddenDock := w.leaf("subagentchat")
		hiddenDock.SubagentChat = &SubagentChatPaneState{
			Root:    "sess-main",
			Address: session.AgentSessionAddress{Kind: "subagent", ParentSessionID: "sess-main", ChildSessionID: "sess-hidden"},
		}
		minFloat := w.leaf("subagentchat")
		minFloat.Float = &WorkspaceFloat{X: 40, Y: 40, Width: 300, Height: 200, Minimized: true}
		minFloat.SubagentChat = &SubagentChatPaneState{
			Root:    "sess-main",
			Address: session.AgentSessionAddress{Kind: "subagent", ParentSessionID: "sess-main", ChildSessionID: "sess-minimized"},
		}
		setDockTabs(visibleDock, []*WorkspacePane{visibleDock, hiddenDock, minFloat})
		w.Root = visibleDock
		w.Active, w.route = visibleDock.ID, visibleDock.Kind
		sizes := DefaultLayout()
		sizes.Workspace = w

		focusID := minFloat.ID
		var got []WorkspaceFilesTarget
		model := Model{
			Store:         store,
			Sizes:         &sizes,
			WorkspaceRoot: "/workspace/main",
			RightPaneOpen: true,
			OnOpenWorkspaceFiles: func(target WorkspaceFilesTarget) {
				got = append(got, target)
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			registerPageCommands(c, model)
			ui.Column(c).FocusBind(&w.focusedResource, focusID).Children(func() {
				ui.Button(c, "Background Pane").Focus()
			})
		}, 600, 400)
		tt.Frame()

		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		focusID = hiddenDock.ID
		tt.Frame()
		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		if len(got) != 2 {
			t.Fatalf("calls = %d, want 2", len(got))
		}
		for i, target := range got {
			if target.PaneID != "" || target.SessionID != "sess-main" || target.RootSessionID != "sess-main" {
				t.Fatalf("case %d hijacked by background pane: %+v", i, target)
			}
		}
	})

	t.Run("active main subagent conversation and nil workspace fallback", func(t *testing.T) {
		store := session.New()
		store.Select("sess-main")
		w := &WorkspacePanes{}
		addr := session.AgentSessionAddress{Kind: "subagent", ParentSessionID: "sess-main", ChildSessionID: "sess-child-main", Mode: "continuable"}
		childPane := &WorkspacePane{
			ID:           "main-child",
			Kind:         "subagentchat",
			SubagentChat: &SubagentChatPaneState{Root: "sess-main", Address: addr, Title: "Main Child"},
		}
		w.conversation = &mainChildConversation{Pane: childPane, Owner: store, Binding: store.PlanHistoryBinding()}
		sizes := DefaultLayout()
		sizes.Workspace = w

		var got []WorkspaceFilesTarget
		model := Model{
			Store:         store,
			Sizes:         &sizes,
			WorkspaceRoot: "/workspace/main",
			OnOpenWorkspaceFiles: func(target WorkspaceFilesTarget) {
				got = append(got, target)
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			registerPageCommands(c, model)
			ui.Button(c, "Main Surface").Focus()
		}, 600, 400)
		tt.Frame()

		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		if len(got) != 1 {
			t.Fatalf("main subagent calls = %d, want 1", len(got))
		}
		if got[0].PaneID != "main-child" || got[0].SessionID != "sess-child-main" || got[0].RootSessionID != "sess-main" || got[0].SubagentAddress != addr {
			t.Fatalf("main subagent target = %+v", got[0])
		}

		model.Sizes = nil
		tt.Frame()
		pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
		if len(got) != 2 {
			t.Fatalf("nil sizes fallback calls = %d, want 2", len(got))
		}
		if got[1].PaneID != "" || got[1].SessionID != "sess-main" || got[1].RootSessionID != "sess-main" || got[1].WorkspaceRoot != "/workspace/main" {
			t.Fatalf("nil sizes fallback target = %+v", got[1])
		}
	})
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
