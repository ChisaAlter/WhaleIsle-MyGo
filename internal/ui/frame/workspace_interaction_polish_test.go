package frame

import (
	"runtime"
	"testing"
)

func TestWorkspaceCaptionUsesLivePanelBindings(t *testing.T) {
	termKey := "Y"
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		// On non-desktop platforms, internal/shortcuts uses its fallback grammar
		// which reserves Y for redo; use a non-reserved, non-default letter while
		// keeping Mod+Shift+Y coverage intact on Windows and macOS.
		termKey = "T"
	}
	m := Model{PageShortcutBindings: map[string]string{
		"terminal.toggle": "Mod+Shift+" + termKey, "tools.toggle": "", "tools.toggle.alternate": "Mod+Shift+U", "sidebar.right.toggle": "",
	}}
	mod := "Ctrl"
	if runtime.GOOS == "darwin" {
		mod = "Cmd"
	}
	term, right := m.WorkspacePanelShortcuts()
	if term != mod+"+Shift+"+termKey || right != mod+"+Shift+U" {
		t.Fatalf("custom bindings: terminal=%q, surfaces=%q", term, right)
	}
	m.PageShortcutBindings["terminal.toggle"] = "Mod+B" // conflicts with left sidebar
	m.PageShortcutBindings["tools.toggle.alternate"] = ""
	if term, right = m.WorkspacePanelShortcuts(); term != "" || right != "" {
		t.Fatalf("advertised unavailable bindings: terminal=%q surfaces=%q", term, right)
	}
}

func TestWorkspaceContextFocusFollowsTargetTab(t *testing.T) {
	tt, w, sizes := paneChromeFixture(500)
	files := w.Root
	w.selectKind(files, "diff")
	tt.Frame()
	if err := tt.RightClick(dockTabTitle(files)); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(paneLabel("选中面板", "Focus pane")); err != nil {
		t.Fatal(err)
	}
	route := "diff"
	prepareWorkspace(Model{Sizes: sizes, RightPaneOpen: true, RightPaneTab: &route})
	if w.Active != files.ID || w.focusedResource != files.ID || route != "files" {
		t.Fatalf("context focus: active=%q keyboard=%q route=%q", w.Active, w.focusedResource, route)
	}
}

func TestWorkspaceDockFileTitlesAreDistinctInTheVisibleGroup(t *testing.T) {
	file := func(id, resource string) *WorkspacePane {
		return &WorkspacePane{Kind: "files", ID: id, Files: &WorkspaceFileState{ResourcePath: resource}}
	}
	files := []*WorkspacePane{
		file("api", "long/workspace/api/pkg/main.go"),
		file("cli", "long\\workspace\\cli\\pkg\\main.go"),
		file("root", "main.go"),
		file("unique", "docs/README.md"),
		file("float", "elsewhere/README.md"),
	}
	files[4].Float = &WorkspaceFloat{}
	got := dockFileTabTitles(files)
	if len(got) != 3 || got[files[0]] != "api/pkg/main.go" || got[files[1]] != "cli/pkg/main.go" || got[files[2]] != "./main.go" {
		t.Fatalf("disambiguation=%v", got)
	}
	tt, w, _ := paneChromeFixture(880)
	selected := w.Root
	selected.Files = files[0].Files
	setDockTabs(selected, []*WorkspacePane{selected, files[1], files[3]})
	tt.Frame()
	for _, label := range []string{"api/pkg/main.go", "cli/pkg/main.go", "README.md"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("missing resource chip %q; visible=%v", label, tt.Texts())
		}
	}
}
