package frame

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/files"
)

func TestQuickOpenShortcutDoesNotMutateDockTabsOrForceRightPane(t *testing.T) {
	store := session.New()
	store.Select("sess-main")
	w := &WorkspacePanes{}
	term := w.leaf("host-terminal")
	w.Root = term
	w.Active, w.route = term.ID, term.Kind
	sizes := DefaultLayout()
	sizes.Workspace = w

	var got []WorkspaceFilesTarget
	model := Model{
		Store:         store,
		Sizes:         &sizes,
		WorkspaceRoot: "/workspace/main",
		RightPaneOpen: false,
		OnOpenQuickOpen: func(target WorkspaceFilesTarget) {
			got = append(got, target)
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		registerPageCommands(c, model)
		ui.Button(c, "Conversation").Focus()
	}, 600, 400)
	tt.Frame()

	pressFramePhysicalKey(tt, ui.Cmd, ui.KeyP, "KeyP")
	if len(got) != 1 {
		t.Fatalf("OnOpenQuickOpen calls = %d, want 1", len(got))
	}
	if got[0].SessionID != "sess-main" || got[0].WorkspaceRoot != "/workspace/main" {
		t.Fatalf("target = %+v", got[0])
	}
	if w.Active != term.ID || w.Root.Kind != "host-terminal" {
		t.Fatalf("Quick Open shortcut mutated dock layout: active=%q root=%q", w.Active, w.Root.Kind)
	}
}

func TestOpenFileResourceRecordsMRUPreservesDraftAndJumpsLine(t *testing.T) {
	root := t.TempDir()
	var lines []string
	for i := 1; i <= 300; i++ {
		lines = append(lines, "line content")
	}
	content := strings.Join(lines, "\n") + "\n"
	for _, rel := range []string{"internal/ui/files/tabs.go", "README.md"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var sharedTabs files.Tabs
	w := &WorkspacePanes{}
	source := files.Model{
		BindingID:     "bind-1",
		WorkspaceRoot: root,
		Tabs:          &sharedTabs,
	}

	handled, err := w.OpenFileResource(source, "internal/ui/files/tabs.go:264")
	if err != nil || !handled {
		t.Fatalf("OpenFileResource tabs.go:264 = (%v, %v)", handled, err)
	}
	if w.pending != nil {
		w.pending()
		w.pending = nil
	}

	// Simulate an unsaved draft on tabs.go.
	pane := w.activeFilePane("bind-1", root)
	if pane == nil || pane.Files == nil {
		t.Fatal("expected active file pane for tabs.go")
	}
	pane.Files.Draft = "unsaved draft line 1\n" + content
	if tab := pane.Files.Tabs.Workspaces[filepath.Clean(root)]; tab != nil && len(tab.Open) > 0 {
		tab.Open[0].Draft = pane.Files.Draft
	}

	// Open README.md, then reopen tabs.go:120; verify MRU order and preserved draft.
	handled, err = w.OpenFileResource(source, "README.md")
	if err != nil || !handled {
		t.Fatalf("OpenFileResource README.md = (%v, %v)", handled, err)
	}
	if w.pending != nil {
		w.pending()
		w.pending = nil
	}

	handled, err = w.OpenFileResource(source, "internal/ui/files/tabs.go:120")
	if err != nil || !handled {
		t.Fatalf("reopen tabs.go:120 = (%v, %v)", handled, err)
	}
	if w.pending != nil {
		w.pending()
		w.pending = nil
	}

	gotMRU := sharedTabs.RecentPaths(root)
	wantMRU := []string{"internal/ui/files/tabs.go", "README.md"}
	if !reflect.DeepEqual(gotMRU, wantMRU) {
		t.Fatalf("MRU = %v, want %v", gotMRU, wantMRU)
	}
	if !strings.HasPrefix(pane.Files.Draft, "unsaved draft line 1") {
		t.Fatalf("unsaved draft was lost on reopen: %q", pane.Files.Draft[:min(40, len(pane.Files.Draft))])
	}
	openFiles, dirtyFiles := w.OpenFileStatuses("bind-1", root)
	if !openFiles["internal/ui/files/tabs.go"] || !dirtyFiles["internal/ui/files/tabs.go"] {
		t.Fatalf("OpenFileStatuses = open:%v dirty:%v", openFiles, dirtyFiles)
	}
	if !w.JumpActiveFileLine(source, 42) {
		t.Fatal("expected JumpActiveFileLine to succeed on active file pane")
	}
}
