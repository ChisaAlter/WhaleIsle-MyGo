package frame

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"whaleisle/internal/ui/files"
)

func TestOpenFileResourceAtLinePreservesExistingUnsavedDraft(t *testing.T) {
	root := t.TempDir()
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = "line content"
	}
	filePath := filepath.Join(root, "sample.go")
	if err := os.WriteFile(filePath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := &WorkspacePanes{}
	w.syncRoute("files")
	t.Cleanup(w.DisposeContent)

	source := files.Model{
		BindingID:     "test-binding",
		WorkspaceRoot: root,
	}

	// Open at line 12 first.
	handled, err := w.OpenFileResource(source, "sample.go:12")
	if err != nil || !handled {
		t.Fatalf("OpenFileResource(sample.go:12) = (%v, %v), want (true, nil)", handled, err)
	}
	if w.pending != nil {
		w.pending()
		w.pending = nil
	}
	var pane *WorkspacePane
	w.Root.eachResource(func(n *WorkspacePane) {
		if n.Kind == "files" && n.Files != nil && n.Files.ResourcePath == "sample.go" {
			pane = n
		}
	})
	if pane == nil {
		t.Fatal("expected files pane for sample.go")
	}

	// Simulate an unsaved editor draft on the already-open tab.
	const draft = "unsaved draft line 1\nunsaved draft line 2\nunsaved draft line 3\n"
	pane.Files.Editing = true
	pane.Files.Draft = draft
	var tab *files.FileTab
	if ws := pane.Files.Tabs.Workspaces[filepath.Clean(root)]; ws != nil {
		for _, item := range ws.Open {
			if item.Path == "sample.go" {
				tab = item
				tab.Editing = true
				tab.Draft = draft
			}
		}
	}

	// Jump to line 3 on the already-open file: must preserve unsaved draft.
	handled, err = w.OpenFileResource(source, "sample.go:3")
	if err != nil || !handled {
		t.Fatalf("second OpenFileResource(sample.go:3) = (%v, %v), want (true, nil)", handled, err)
	}
	if pane.Files.Draft != draft {
		t.Fatalf("unsaved draft was overwritten: %q", pane.Files.Draft)
	}
	if tab != nil && tab.Draft != draft {
		t.Fatalf("tab draft mismatch: %q", tab.Draft)
	}
}
