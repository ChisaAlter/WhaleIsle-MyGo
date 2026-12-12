package main

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	panel "whaleisle/internal/store/custompanel"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

type companionWindowFixture struct {
	panel                    *desktopCompanion
	shows, restores, focuses int
	focused, destroyed       bool
	onClose                  func()
}

func (w *companionWindowFixture) Show()             { w.shows++ }
func (w *companionWindowFixture) Restore()          { w.restores++ }
func (w *companionWindowFixture) Focus()            { w.focuses++; w.focused = true }
func (w *companionWindowFixture) IsFocused() bool   { return w.focused }
func (w *companionWindowFixture) IsDestroyed() bool { return w.destroyed }
func (w *companionWindowFixture) Update(fn func())  { fn() }
func (w *companionWindowFixture) OnClosed(fn func()) func() {
	w.onClose = fn
	return func() { w.onClose = nil }
}
func (w *companionWindowFixture) Destroy() {
	w.destroyed = true
	w.focused = false
	if w.onClose != nil {
		w.onClose()
	}
}

func TestNativeDesktopCompanionTrayToWorkbench(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)
	s := &mainState{}
	live := desktopCompanionSnapshot{
		scope:   desktopCompanionScope{generation: 1, workspace: "fixture-workspace-A"},
		current: "a", title: "Current fixture",
		tabs: []session.WorkspaceSessionTab{{ID: "b", Title: "Second fixture"}},
	}
	var selected []string
	live.selectTab = func(id string) bool {
		if id != "b" {
			t.Fatalf("unexpected selection %q", id)
		}
		selected = append(selected, id)
		live.current, live.title = "b", "Second fixture"
		return true
	}
	var windows []*companionWindowFixture
	var reveals []bool
	launch := func() {
		s.openDesktopCompanionWith(func() desktopCompanionSnapshot { return live }, func(p *desktopCompanion) desktopCompanionSurface {
			w := &companionWindowFixture{panel: p}
			windows = append(windows, w)
			return w
		}, func(openTab bool) { reveals = append(reveals, openTab) })
	}
	menu := buildDesktopTrayMenu(desktopTrayActions{companion: launch, canOpenCompanion: true})
	var entry *mygo.MenuItem
	for _, item := range menu.Items() {
		if item.ID == "workspace-panel" {
			entry = item
		}
	}
	if entry == nil || entry.Disabled || len(windows) != 0 {
		t.Fatal("the explicit tray entry must not start or reveal a window on setup")
	}
	entry.Click(entry, nil)
	entry.Click(entry, nil)
	if len(windows) != 1 || windows[0].shows != 2 || windows[0].restores != 2 || windows[0].focuses != 2 || len(reveals) != 0 {
		t.Fatal("re-opening did not reuse and focus only the independent panel")
	}
	w := windows[0]
	tt := ui.NewTester(w.panel.view, 490, 500)
	if !tt.HasText("Second fixture") {
		t.Fatal("confirmed workspace tab is missing")
	}
	w.focused = false
	tt.Frame()
	if tt.HasText("Second fixture") || tt.HasText("Current fixture (current in workbench)") {
		t.Fatal("unfocused panel exposed session titles")
	}
	w.Focus()
	tt.Frame()
	if err := tt.Click("Second fixture"); err != nil {
		t.Fatal(err)
	}
	if len(selected) != 0 || len(reveals) != 0 {
		t.Fatal("choosing a row changed Host selection or revealed the main window")
	}
	if err := tt.Click("Open selected tab in workbench"); err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || len(reveals) != 1 || !reveals[0] || !w.destroyed || s.desktopCompanionPanel != nil {
		t.Fatal("explicit activation must navigate once, reveal the main window, and release the panel")
	}

	entry.Click(entry, nil)
	w = windows[1]
	live.scope.workspace = "fixture-workspace-B"
	s.refreshDesktopCompanion()
	w.panel.navigate("b")
	if !w.destroyed || s.desktopCompanionPanel != nil || len(reveals) != 1 || len(selected) != 1 {
		t.Fatal("a workspace change must retire the active or stale panel without navigation")
	}
	entry.Click(entry, nil)
	w = windows[2]
	tt = ui.NewTester(w.panel.view, 490, 500)
	if err := tt.Click("Return to workbench"); err != nil {
		t.Fatal(err)
	}
	if len(reveals) != 2 || reveals[1] || len(selected) != 1 || !w.destroyed || s.desktopCompanionPanel != nil {
		t.Fatal("returning from the panel must not select another session")
	}

	entry.Click(entry, nil)
	w = windows[3]
	live.scope.generation++
	stale := ui.NewTester(w.panel.view, 490, 500)
	if stale.HasText("Second fixture (current in workbench)") {
		t.Fatal("a replacement Host exposed the old workspace")
	}
	w.panel.navigate("")
	if !w.destroyed || len(reveals) != 2 || s.desktopCompanionPanel != nil {
		t.Fatal("stale Host action stayed active or raised the main window")
	}
	entry.Click(entry, nil)
	w = windows[4]
	tt = ui.NewTester(w.panel.view, 490, 500)
	if err := tt.Click("Close panel"); err != nil {
		t.Fatal(err)
	}
	if !w.destroyed || len(reveals) != 2 || s.desktopCompanionPanel != nil {
		t.Fatal("closing the panel changed the main workbench")
	}
	exerciseNativePanelDock(t, s)
}

func exerciseNativePanelDock(t *testing.T, s *mainState) {
	t.Helper()
	root := t.TempDir()
	store, err := panel.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	scope := panel.Scope{Host: "owned-host", Bot: "owned-bot"}
	definition := panel.Definition{Title: "Saved reading", Width: 280, Height: 160, Columns: 1,
		Widgets: []panel.Widget{{ID: "value", Kind: "text", Text: "Owned reading"}, {ID: "action", Kind: "action", Label: "Prepare report", Text: "fixture only"}}}
	firstID, err := store.Create(scope, definition)
	if err != nil {
		t.Fatal(err)
	}
	definition.Title, definition.Widgets[0].Text = "Follow-up panel", "Follow-up reading"
	secondID, err := store.Create(scope, definition)
	if err != nil {
		t.Fatal(err)
	}
	definition.Title, definition.Widgets[0].Text = "Foreign panel", "Foreign reading"
	if _, err := store.Create(panel.Scope{Host: "unrelated-host", Bot: "owned-bot"}, definition); err != nil {
		t.Fatal(err)
	}
	store, err = panel.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	dock := &desktopToolDockSnapshot{owner: desktopToolDockOwner{bound: session.WorkspaceToolDockOwner{
		SessionID: "bot-conversation", HostScope: "owned-host"}, bot: scope, store: store}, botLabel: "Owned Bot"}
	var reads, created int
	var opened []desktopToolDockRoute
	const workspaceA, workspaceB = "fixture-workspace-A", "fixture-workspace-B"
	dock.readPanels = func() []panel.Instance {
		reads++
		return store.DockPanels(scope, workspaceA)
	}
	dock.movePanel = func(id string, delta int) error {
		return store.MoveDockPanel(scope, workspaceA, id, delta)
	}
	dock.open = func(route desktopToolDockRoute) bool {
		opened = append(opened, route)
		return true
	}
	live := desktopCompanionSnapshot{scope: desktopCompanionScope{generation: 1, workspace: dock.owner}, dock: dock}
	var window *companionWindowFixture
	launch := func() {
		s.openDesktopCompanionWith(func() desktopCompanionSnapshot { return live }, func(p *desktopCompanion) desktopCompanionSurface {
			created++
			window = &companionWindowFixture{panel: p}
			return window
		}, nil)
	}
	disabled := buildDesktopTrayMenu(desktopTrayActions{toolDock: launch}).ItemByID("panel-dock")
	if disabled == nil || !disabled.Disabled {
		t.Fatal("a dock without a current Host must be unavailable")
	}
	disabled.Click(disabled, nil)
	item := buildDesktopTrayMenu(desktopTrayActions{toolDock: launch, canOpenToolDock: true}).ItemByID("panel-dock")
	if item == nil || item.Disabled || window != nil || reads != 0 || len(opened) != 0 {
		t.Fatal("building a tray menu must not start, read or reveal a panel dock")
	}
	item.Click(item, nil)
	item.Click(item, nil)
	if created != 1 || !window.panel.toolDock || len(opened) != 0 {
		t.Fatal("repeated explicit opening must reuse only the dock window")
	}
	tt := ui.NewTester(window.panel.view, 490, 500)
	if !tt.HasText("Owned reading") || tt.HasText("Foreign reading") || tt.HasText("Open files in workbench") {
		t.Fatal("dock did not restore only the selected Bot's persisted panels and allowed routes")
	}
	_ = tt.Click("Prepare report")
	window.panel.activateToolDock(toolDockFiles)
	window.panel.activateToolDock("arbitrary-plugin")
	if len(opened) != 0 {
		t.Fatal("preview, unowned workspace or unknown plugin must not trigger a route")
	}
	for _, label := range []string{"Arrange panels", "Follow-up panel", "Move up"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if store.DockPanels(scope, workspaceA)[0].Definition.ID != secondID ||
		store.DockPanels(scope, workspaceB)[0].Definition.ID != firstID ||
		store.Snapshot(scope).Value.Instances[0].Definition.ID != firstID ||
		len(opened) != 0 {
		t.Fatal("arranging must change only the current dock layout, not another workspace, the Bot editor, or navigation")
	}
	window.focused = false
	before := reads
	tt.Frame()
	window.panel.moveToolDockPanel(secondID, 1)
	window.panel.activateToolDock(toolDockBotPanels)
	if tt.HasText("Owned reading") || tt.HasText("Owned Bot") || reads != before || len(opened) != 0 ||
		store.DockPanels(scope, workspaceA)[0].Definition.ID != secondID {
		t.Fatal("a blurred dock must neither show nor read panel data, write a layout, or navigate")
	}

	window.Focus()
	tt.Frame()
	if err := tt.Click("Done arranging"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Open Bot panels in workbench"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != toolDockBotPanels || !window.destroyed {
		t.Fatal("explicit native Bot route should run once and close the floating dock")
	}
	store, err = panel.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	dock.owner.store = store
	live.scope.workspace = dock.owner
	item.Click(item, nil)
	tt = ui.NewTester(window.panel.view, 490, 500)
	if got := store.DockPanels(scope, workspaceA); len(got) != 2 || got[0].Definition.ID != secondID ||
		!tt.HasText("Follow-up reading") || window.panel.arrange.active {
		t.Fatal("explicit reopen should restore scoped order from disk, not start editing or open another route")
	}
	if err := tt.Click("Arrange panels"); err != nil {
		t.Fatal(err)
	}
	stale := window
	live.scope.generation++
	stale.panel.moveToolDockPanel(secondID, 1)
	s.refreshDesktopCompanion()
	stale.panel.activateToolDock(toolDockBotPanels)
	if !stale.destroyed || len(opened) != 1 || s.desktopCompanionPanel != nil ||
		store.DockPanels(scope, workspaceA)[0].Definition.ID != secondID {
		t.Fatal("a replacement Host must close the old dock without routing or writing its layout")
	}
	if err := store.Remove(scope, firstID); err != nil {
		t.Fatal(err)
	}
	if got := store.DockPanels(scope, workspaceA); len(got) != 1 || got[0].Definition.ID != secondID {
		t.Fatal("an obsolete layout ID resurrected a removed panel")
	}

	workspace := &desktopToolDockSnapshot{owner: desktopToolDockOwner{bound: session.WorkspaceToolDockOwner{
		SessionID: "workspace-conversation", HostScope: "owned-host", WorkspaceTools: true}}, open: dock.open}
	live = desktopCompanionSnapshot{scope: desktopCompanionScope{generation: 2, workspace: workspace.owner}, dock: workspace}
	item.Click(item, nil)
	tt = ui.NewTester(window.panel.view, 390, 460)
	if tt.HasText("Owned reading") || tt.HasText("Open Bot panels in workbench") || !tt.HasText("Open changes in workbench") {
		t.Fatal("workspace view should expose only its own native resources")
	}
	if err := tt.Click("Open files in workbench"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 2 || opened[1] != toolDockFiles || !window.destroyed {
		t.Fatal("the workspace route did not preserve the allowed file viewer destination")
	}
}
