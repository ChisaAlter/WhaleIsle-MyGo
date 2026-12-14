package frame

import (
	"context"
	"path/filepath"
	"testing"

	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/store/session"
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

func TestRightPaneFileModelHostOnlyDoesNotBindLocalWorkspaceFS(t *testing.T) {
	root := t.TempDir()
	tabs := &files.Tabs{}
	store := session.New()

	t.Run("remote unavailable skips WorkspaceFS", func(t *testing.T) {
		fm := rightPaneFileModel(nil, Model{
			Store:          store,
			WorkspaceRoot:  root,
			FileBindingID:  "remote-binding",
			FileTabs:       tabs,
			GitUnavailable: "remote workspace",
		}, "files", false, nil)
		if !fm.HostOnly {
			t.Fatal("expected HostOnly=true when workspace is not verified local")
		}
		if fm.WorkspaceFS != nil {
			t.Fatalf("expected nil WorkspaceFS in HostOnly mode, got %T", fm.WorkspaceFS)
		}
	})

	t.Run("unverified scope callback skips WorkspaceFS", func(t *testing.T) {
		fm := rightPaneFileModel(nil, Model{
			Store:           store,
			WorkspaceRoot:   root,
			FileBindingID:   "unverified-binding",
			FileTabs:        tabs,
			GitScopeCurrent: func() bool { return false },
		}, "files", false, nil)
		if !fm.HostOnly {
			t.Fatal("expected HostOnly=true when GitScopeCurrent reports false")
		}
		if fm.WorkspaceFS != nil {
			t.Fatalf("expected nil WorkspaceFS when scope is unverified, got %T", fm.WorkspaceFS)
		}
	})

	t.Run("plan and resource-only modes skip WorkspaceFS", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			tab          string
			resourceOnly bool
		}{
			{name: "plan tab", tab: "plan", resourceOnly: false},
			{name: "resource only", tab: "files", resourceOnly: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fm := rightPaneFileModel(nil, Model{
					Store:         store,
					WorkspaceRoot: root,
					FileBindingID: "local-binding",
					FileTabs:      tabs,
				}, tc.tab, tc.resourceOnly, nil)
				if fm.HostOnly {
					t.Fatal("expected local mode to keep HostOnly=false")
				}
				if fm.WorkspaceFS != nil {
					t.Fatalf("expected nil WorkspaceFS for %s, got %T", tc.name, fm.WorkspaceFS)
				}
			})
		}
	})

	t.Run("verified local tree mode binds WorkspaceFS", func(t *testing.T) {
		statusMap := files.NewGitStatusMap(map[string]byte{"main.go": 'M'})
		refreshed := false
		fm := rightPaneFileModel(nil, Model{
			Store:              store,
			WorkspaceRoot:      root,
			FileBindingID:      "local-binding",
			FileTabs:           tabs,
			FileGitStatus:      statusMap,
			OnRefreshGitStatus: func() { refreshed = true },
			GitScopeCurrent:    func() bool { return true },
		}, "files", false, nil)
		if fm.HostOnly {
			t.Fatal("expected HostOnly=false for verified local workspace")
		}
		if fm.WorkspaceFS == nil {
			t.Fatal("expected local tree mode to bind WorkspaceFS")
		}
		if fm.GitStatus != statusMap {
			t.Fatal("expected local tree mode to project FileGitStatus")
		}
		if fm.OnGitStatusMutated == nil {
			t.Fatal("expected local tree mode to wire OnGitStatusMutated")
		}
		fm.OnGitStatusMutated()
		if !refreshed {
			t.Fatal("expected OnGitStatusMutated to invoke OnRefreshGitStatus")
		}
	})

	t.Run("HostOnly strips FileGitStatus and OnRefreshGitStatus", func(t *testing.T) {
		statusMap := files.NewGitStatusMap(map[string]byte{"main.go": 'M'})
		fm := rightPaneFileModel(nil, Model{
			Store:              store,
			WorkspaceRoot:      root,
			FileBindingID:      "remote-binding",
			FileTabs:           tabs,
			FileGitStatus:      statusMap,
			OnRefreshGitStatus: func() {},
			GitUnavailable:     "remote workspace",
		}, "files", false, nil)
		if fm.GitStatus != nil {
			t.Fatal("expected HostOnly mode to strip GitStatus")
		}
		if fm.OnGitStatusMutated != nil {
			t.Fatal("expected HostOnly mode to strip OnGitStatusMutated")
		}
	})
}

func TestProjectFileModelHostOnlyClearsWorkspaceFS(t *testing.T) {
	root := t.TempDir()
	localFS := workspacefs.BindWorkspaceFS(root, nil)
	target := &projectflow.FileTarget{
		ProjectID:            "proj-1",
		CoordinatorSessionID: "coord-1",
		Root:                 root,
		CanonicalPath:        filepath.Join(root, "report.md"),
	}

	t.Run("remote reader clears WorkspaceFS", func(t *testing.T) {
		state := &WorkspaceFileState{
			ProjectTarget:  target,
			projectBinding: "remote-host/coord-1",
			projectAccess: &ProjectFileAccess{
				Valid: func() bool { return true },
				Model: files.Model{
					WorkspaceFS: localFS,
					ReadRemoteContext: func(context.Context, string) (string, error) {
						return "remote content", nil
					},
				},
			},
		}
		fm := state.projectFileModel()
		if !fm.HostOnly {
			t.Fatal("expected HostOnly=true when ReadRemoteContext is set")
		}
		if fm.WorkspaceFS != nil {
			t.Fatalf("expected projectFileModel to clear WorkspaceFS in HostOnly mode, got %T", fm.WorkspaceFS)
		}
	})

	t.Run("explicit HostOnly clears WorkspaceFS", func(t *testing.T) {
		state := &WorkspaceFileState{
			ProjectTarget:  target,
			projectBinding: "remote-host/coord-1",
			projectAccess: &ProjectFileAccess{
				Valid: func() bool { return true },
				Model: files.Model{
					HostOnly:    true,
					WorkspaceFS: localFS,
				},
			},
		}
		fm := state.projectFileModel()
		if !fm.HostOnly {
			t.Fatal("expected HostOnly=true to be preserved")
		}
		if fm.WorkspaceFS != nil {
			t.Fatalf("expected projectFileModel to clear WorkspaceFS when HostOnly is set, got %T", fm.WorkspaceFS)
		}
	})
}
