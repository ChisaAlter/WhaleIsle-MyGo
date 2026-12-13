package frame

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/browserpreview"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// State-only fixture: no renderer, native surfaces, Host connection or PTY.
func TestWorkspaceDockTabsState(t *testing.T) {
	w := &WorkspacePanes{}
	w.syncRoute("files")
	files := w.Root
	changes := w.selectKind(files, "diff")
	changes.Diff = &WorkspaceDiffState{Path: "retained.go"}
	browser := w.selectKind(changes, "browser")
	if w.Root != browser || w.Active != browser.ID {
		t.Fatal("new resource did not become active")
	}
	assertOrder := func(active *WorkspacePane, want ...string) {
		t.Helper()
		tabs := active.dockTabs()
		if len(tabs) != len(want) {
			t.Fatalf("tab count = %d; want %d", len(tabs), len(want))
		}
		for i, tab := range tabs {
			if tab.ID != want[i] {
				t.Fatalf("tab %d = %s; want %s", i, tab.ID, want[i])
			}
		}
	}
	assertOrder(w.Root, files.ID, changes.ID, browser.ID)
	if w.visible("files") || w.visible("diff") || !w.visible("browser") {
		t.Fatal("inactive tabs are reported visible")
	}
	restored, err := RestoreWorkspacePanes(w.Export())
	if err != nil {
		t.Fatal(err)
	}
	assertOrder(restored.Root, files.ID, changes.ID, browser.ID)
	if restored.Active != browser.ID || restored.Root.DockIndex != 2 || restored.Root.find(changes.ID).Diff.Path != "retained.go" {
		t.Fatal("active tab or inactive resource state was not restored")
	}
	// Controller identity and terminal source identity survive both sorts of move.
	controller := &browserpreview.Controller{}
	browser.browser = controller
	if !w.MoveWorkspaceTab(browser.ID, files.ID, 0) {
		t.Fatal("same-pane reorder rejected")
	}
	assertOrder(w.Root, browser.ID, files.ID, changes.ID)
	if w.Root != browser || browser.browser != controller {
		t.Fatal("reorder replaced resource occurrence")
	}
	terminal := w.leaf("host-terminal")
	terminal.TerminalSource = "existing-host-occurrence"
	w.Root = &WorkspacePane{ID: w.leaf("").ID, Axis: "horizontal", Ratio: 0.37, First: browser, Second: terminal}
	if !w.MoveWorkspaceTab(browser.ID, terminal.ID, 1) {
		t.Fatal("cross-pane move rejected")
	}
	if w.Root.First != files || w.Root.Second != browser || w.Root.Ratio != 0.37 {
		t.Fatal("move changed split geometry or selected the wrong resource")
	}
	assertOrder(w.Root.First, files.ID, changes.ID)
	assertOrder(w.Root.Second, terminal.ID, browser.ID)
	if browser.browser != controller || w.Root.find(browser.ID) != browser || terminal.TerminalSource != "existing-host-occurrence" {
		t.Fatal("cross-pane move cloned resource state")
	}
	if !w.MoveWorkspaceTab(files.ID, browser.ID, 2) || !w.MoveWorkspaceTab(changes.ID, browser.ID, 3) {
		t.Fatal("remaining source tabs did not move")
	}
	if w.Root.First != nil || w.Root != changes {
		t.Fatal("empty source split did not collapse")
	}
	assertOrder(w.Root, terminal.ID, browser.ID, files.ID, changes.ID)
	if w.Root.find(browser.ID) != browser || browser.browser != controller || w.Active != changes.ID {
		t.Fatal("collapse lost resource identity or active tab")
	}
	legacy := json.RawMessage(`{"root":{"id":"workspace-pane-1","kind":"files"},"active":"workspace-pane-1","next":1}`)
	old, err := RestoreWorkspacePanes(legacy)
	if err != nil {
		t.Fatal(err)
	}
	assertOrder(old.Root, "workspace-pane-1")
	if old.Root.Kind != "files" || old.Active != old.Root.ID {
		t.Fatal("legacy single leaf did not restore")
	}
}

func TestWorkspaceDockTabsScrollActiveIntoViewAndEllipsis(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	i18n.SetLocale(i18n.LocaleZH)

	t1 := &WorkspacePane{ID: "tab-1", Kind: "files", Files: &WorkspaceFileState{ResourcePath: "internal/store/session/very_long_store_filename_for_ellipsis.go"}}
	t2 := &WorkspacePane{ID: "tab-2", Kind: "files", Files: &WorkspaceFileState{ResourcePath: "cmd/whaleisle/main.go"}}
	t3 := &WorkspacePane{ID: "tab-3", Kind: "files", Files: &WorkspaceFileState{ResourcePath: "internal/server/routes.go"}}
	t4 := &WorkspacePane{ID: "tab-4", Kind: "files", Files: &WorkspaceFileState{ResourcePath: "internal/server/handlers.go"}}
	t5 := &WorkspacePane{ID: "tab-5", Kind: "host-terminal"}
	t6 := &WorkspacePane{ID: "tab-6", Kind: "diff"}
	setDockTabs(t1, []*WorkspacePane{t1, t2, t3, t4, t5, t6})
	panes := &WorkspacePanes{Root: t1, Active: t1.ID}
	sizes := DefaultLayout()
	sizes.Workspace = panes

	tt := ui.NewTester(func(c *ui.Context) {
		active := panes.Root.find(panes.Active)
		if active == nil {
			active = panes.Root
		}
		m := Model{Sizes: &sizes, workspacePane: active, ThemeID: theme.IDDeepseekLight}
		workspaceDockTabStrip(c, m)
	}, 360, 60)
	tt.Frame()

	firstChip, ok1 := tt.Find(dockTabTitle(t1))
	if !ok1 || firstChip.W > 164.5 {
		t.Fatalf("first long filename chip bounds unexpected: ok=%v rect=%+v", ok1, firstChip)
	}
	stripRect, okStrip := tt.Find(archiveText("工作区面板标题栏", "Workspace pane header"))
	if !okStrip {
		t.Fatal("workspace pane header missing")
	}

	// Activate trailing diff tab; strip should scroll it into visible viewport.
	panes.activateDockTab(t6.ID)
	tt.Frame()
	tt.Frame()
	diffChip, okDiff := tt.Find(dockTabTitle(t6))
	if !okDiff {
		t.Fatalf("active diff tab not found in texts=%q", tt.Texts())
	}
	if diffChip.X < stripRect.X || diffChip.X+diffChip.W > stripRect.X+stripRect.W {
		t.Fatalf("active trailing diff tab remained offscreen: chip=%+v strip=%+v", diffChip, stripRect)
	}
}
