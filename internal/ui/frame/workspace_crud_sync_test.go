package frame

import (
	"path/filepath"
	"testing"

	"whaleisle/internal/ui/files"
)

func TestWorkspacePanesCRUDRenameAndDeleteSync(t *testing.T) {
	root := t.TempDir()
	const binding = "local-host"

	cleanPane := &WorkspacePane{
		ID:   "pane-clean",
		Kind: "files",
		Files: &WorkspaceFileState{
			ResourcePath:   "pkg/a.go",
			Selected:       "pkg/a.go",
			Preview:        "package pkg\n",
			Draft:          "package pkg\n",
			previewBinding: binding,
			previewRoot:    root,
			Expanded:       map[string]bool{"pkg": true},
			Tabs: files.Tabs{
				Workspaces: map[string]*files.WorkspaceTabs{
					filepath.Clean(root): {
						Active: "pkg/a.go",
						Open:   []*files.FileTab{{Path: "pkg/a.go", Preview: "package pkg\n", Draft: "package pkg\n"}},
					},
				},
			},
		},
	}
	dirtyPane := &WorkspacePane{
		ID:   "pane-dirty",
		Kind: "files",
		Files: &WorkspaceFileState{
			ResourcePath:   "pkg/b.go",
			Selected:       "pkg/b.go",
			Preview:        "original",
			Draft:          "unsaved draft",
			Editing:        true,
			previewBinding: binding,
			previewRoot:    root,
			Tabs: files.Tabs{
				Workspaces: map[string]*files.WorkspaceTabs{
					filepath.Clean(root): {
						Active: "pkg/b.go",
						Open:   []*files.FileTab{{Path: "pkg/b.go", Preview: "original", Draft: "unsaved draft", Editing: true}},
					},
				},
			},
		},
	}

	w := &WorkspacePanes{
		Root:   cleanPane,
		Active: cleanPane.ID,
	}
	setDockTabs(cleanPane, []*WorkspacePane{cleanPane, dirtyPane})

	if !w.HasUnsavedFilePath(binding, root, "pkg") {
		t.Fatal("expected HasUnsavedFilePath(pkg) to detect dirty pane")
	}
	if w.HasUnsavedFilePath(binding, root, "pkg/a.go") {
		t.Fatal("clean file unexpectedly reported as unsaved")
	}

	// Rename parent directory pkg -> internal/pkg: both panes migrate and dirty draft stays intact.
	w.MigrateRenamedFilePath(binding, root, "pkg", "internal/pkg")
	if cleanPane.Files.ResourcePath != "internal/pkg/a.go" || cleanPane.Files.Selected != "internal/pkg/a.go" {
		t.Fatalf("cleanPane did not migrate: %+v", cleanPane.Files)
	}
	if dirtyPane.Files.ResourcePath != "internal/pkg/b.go" || dirtyPane.Files.Draft != "unsaved draft" {
		t.Fatalf("dirtyPane lost path or draft: %+v", dirtyPane.Files)
	}
	if dirtyTab := dirtyPane.Files.Tabs.Workspaces[filepath.Clean(root)].Open[0]; dirtyTab.Path != "internal/pkg/b.go" || dirtyTab.Draft != "unsaved draft" {
		t.Fatalf("dirtyTab did not migrate cleanly: %+v", dirtyTab)
	}

	// Delete directory internal/pkg: clean pane is disposed, dirty pane stays open with status note.
	w.HandleDeletedFilePath(binding, root, "internal/pkg")
	if w.Root.find(cleanPane.ID) != nil {
		t.Fatal("clean pane was not disposed on delete")
	}
	retained := w.Root.find(dirtyPane.ID)
	if retained == nil {
		t.Fatal("dirty pane was unexpectedly disposed on delete")
	}
	if retained.Files.Draft != "unsaved draft" || retained.Files.Status == "" {
		t.Fatalf("retained dirty pane missing draft or status notice: %+v", retained.Files)
	}
}
