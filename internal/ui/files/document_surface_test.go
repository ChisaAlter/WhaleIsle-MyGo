package files

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type fixtureDocumentSurface struct{ visible, closed, recommended bool }

func (s *fixtureDocumentSurface) DocumentViewerRecommended() bool { return s.recommended }
func (s *fixtureDocumentSurface) Alive() bool                     { return !s.closed }
func (s *fixtureDocumentSurface) SetViewport(*mygo.Rectangle)     {}
func (s *fixtureDocumentSurface) SetVisible(v bool)               { s.visible = v }
func (s *fixtureDocumentSurface) Reload()                         {}
func (s *fixtureDocumentSurface) Close() error                    { s.closed = true; return nil }

func TestDesktopFilesNeverAutoSpawnDocumentSurfaceAndCloseOnReturn(t *testing.T) {
	for _, rel := range []string{"go.mod", "README.md", "static/index.html", "internal/task/store.go", "sheet.xlsx"} {
		t.Run(rel, func(t *testing.T) {
			root := t.TempDir()
			preview, draft, problem, status := "hello", "hello", "", ""
			selected := rel
			tab := &FileTab{Path: rel, Preview: preview, Draft: draft, readID: 1}
			tabs := &Tabs{binding: "host/s", boundRoot: root, Workspaces: map[string]*WorkspaceTabs{root: {Open: []*FileTab{tab}, Active: rel}}}
			opens := 0
			var created []*fixtureDocumentSurface
			m := Model{
				BindingID:     "host",
				WorkspaceRoot: root,
				SessionID:     "s",
				Tabs:          tabs,
				SelectedFile:  &selected,
				Preview:       &preview,
				EditDraft:     &draft,
				Editing:       &tab.Editing,
				PreviewErr:    &problem,
				EditStatus:    &status,
				OpenDocumentViewer: func(string) (DocumentSurface, error) {
					opens++
					s := &fixtureDocumentSurface{recommended: true}
					created = append(created, s)
					return s, nil
				},
			}
			prepareDocumentViewer(m)
			if opens != 0 || tab.document.surface != nil || tab.document.enabled {
				t.Fatalf("%s auto-spawned WebView document surface: opens=%d enabled=%v", rel, opens, tab.document.enabled)
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Row(c).Children(func() {
					paintPreviewToolbar(c, m, rel, c.Theme().TextMuted, c.Theme().Border)
				})
			}, 600, 120)
			tt.Frame()
			if opens != 0 || tab.document.surface != nil {
				t.Fatalf("%s toolbar pass auto-spawned WebView: opens=%d", rel, opens)
			}
			// Explicit Document viewer request mounts once, and switching back to Native closes it immediately.
			if err := tt.Click("File options"); err == nil {
				_ = tt.ChooseMenuItem("Document viewer")
				tt.Frame()
			} else {
				// Non-desktop workbook uses the explicit viewer button.
				tab.document.choice = 2
				s := &fixtureDocumentSurface{recommended: true}
				tab.document.surface = s
				tab.document.enabled = true
				created = append(created, s)
			}
			if len(created) > 0 {
				s := created[len(created)-1]
				if err := tt.Click("File options"); err == nil {
					_ = tt.ChooseMenuItem("Native preview")
					tt.Frame()
					if !s.closed || tab.document.surface != nil || tab.document.choice != 1 {
						t.Fatalf("returning to Native preview did not close WebView surface: closed=%v surface=%v choice=%d", s.closed, tab.document.surface, tab.document.choice)
					}
				}
			}
		})
	}
}

func TestB25DocumentSurfaceTabLifetime(t *testing.T) {
	first, second := &fixtureDocumentSurface{visible: true}, &fixtureDocumentSurface{visible: true}
	a := &FileTab{Path: "a.md", Draft: "draft-a", document: documentSurfaceState{surface: first, enabled: true, choice: 2}}
	b := &FileTab{Path: "b.md", Draft: "draft-b", document: documentSurfaceState{surface: second, enabled: true, choice: 2}}
	root := filepath.Clean(filepath.FromSlash("/work"))
	tabs := &Tabs{binding: "host/session", boundRoot: root, Workspaces: map[string]*WorkspaceTabs{root: {Open: []*FileTab{a, b}, Active: "a.md"}}}
	selected := "a.md"
	syncDocumentSurfaces(Model{Tabs: tabs, WorkspaceRoot: root, SelectedFile: &selected})
	if !first.visible || first.closed || !second.closed || b.document.surface != nil || b.document.enabled {
		t.Fatalf("tab switch did not immediately close inactive surface: firstClosed=%v secondClosed=%v bSurface=%v", first.closed, second.closed, b.document.surface)
	}
	tabs.Pause()
	if !first.closed || a.document.surface != nil || a.document.enabled {
		t.Fatalf("Pause did not immediately close document surface: firstClosed=%v aSurface=%v", first.closed, a.document.surface)
	}
	if a.Draft != "draft-a" || b.Draft != "draft-b" {
		t.Fatal("closing document surface discarded file drafts")
	}
	// Entering edit mode immediately closes the active tab's surface.
	third := &fixtureDocumentSurface{visible: true}
	a.document = documentSurfaceState{surface: third, enabled: true, choice: 2}
	a.Editing = true
	syncDocumentSurfaces(Model{Tabs: tabs, WorkspaceRoot: root, SelectedFile: &selected})
	if !third.closed || a.document.surface != nil || a.document.enabled {
		t.Fatalf("entering edit mode did not immediately close document surface: closed=%v surface=%v", third.closed, a.document.surface)
	}
	// SuspendSession immediately closes any live surface.
	a.Editing = false
	fourth := &fixtureDocumentSurface{visible: true}
	a.document = documentSurfaceState{surface: fourth, enabled: true, choice: 2}
	tabs.SuspendSession()
	if !fourth.closed || a.document.surface != nil || a.document.enabled {
		t.Fatalf("SuspendSession did not immediately close document surface: closed=%v surface=%v", fourth.closed, a.document.surface)
	}
	// Host rebind also closes any remaining surface.
	fifth := &fixtureDocumentSurface{visible: true}
	a.document = documentSurfaceState{surface: fifth, enabled: true, choice: 2}
	tabs.Bind("replacement/session", root)
	if !fifth.closed || a.document.surface != nil || a.document.enabled {
		t.Fatal("Host rebind retained old page authority")
	}
}

func TestDocumentViewerNeverAutoSpawnsForOfficeOrEmptySession(t *testing.T) {
	cases := []struct {
		name      string
		rel       string
		sessionID string
	}{
		{name: "doc", rel: "spec.doc", sessionID: "s"},
		{name: "docx", rel: "spec.docx", sessionID: "s"},
		{name: "xls", rel: "budget.xls", sessionID: "s"},
		{name: "xlsx", rel: "budget.xlsx", sessionID: "s"},
		{name: "empty-session", rel: "notes.md", sessionID: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			preview, draft, problem, status := "hello", "unsaved", "", ""
			selected := tc.rel
			tab := &FileTab{Path: tc.rel, Preview: preview, Draft: draft, readID: 1}
			tabs := &Tabs{binding: "host/" + tc.sessionID, boundRoot: root, Workspaces: map[string]*WorkspaceTabs{root: {Open: []*FileTab{tab}, Active: tc.rel}}}
			opens := 0
			var created []*fixtureDocumentSurface
			m := Model{
				BindingID:     "host",
				WorkspaceRoot: root,
				SessionID:     tc.sessionID,
				Tabs:          tabs,
				SelectedFile:  &selected,
				Preview:       &preview,
				EditDraft:     &draft,
				Editing:       &tab.Editing,
				PreviewErr:    &problem,
				EditStatus:    &status,
				OpenDocumentViewer: func(string) (DocumentSurface, error) {
					opens++
					s := &fixtureDocumentSurface{recommended: true}
					created = append(created, s)
					return s, nil
				},
			}
			prepareDocumentViewer(m)
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Row(c).Children(func() {
					paintDocumentViewerButton(c, m)
				})
			}, 600, 120)
			tt.Frame()
			if opens != 0 || tab.document.surface != nil || tab.document.enabled {
				t.Fatalf("%s auto-spawned document viewer during paint: opens=%d surface=%v enabled=%v", tc.name, opens, tab.document.surface, tab.document.enabled)
			}
			// Explicit button click mounts the viewer on demand.
			if err := tt.Click(label("选择预览器", "Choose viewer")); err != nil {
				t.Fatalf("%s explicit viewer click failed: %v", tc.name, err)
			}
			if opens != 1 || len(created) != 1 || !tab.document.enabled || created[0].closed {
				t.Fatalf("%s explicit viewer did not open: opens=%d enabled=%v", tc.name, opens, tab.document.enabled)
			}
			// Pausing immediately closes the explicitly opened surface while preserving draft.
			tabs.Pause()
			if !created[0].closed || tab.document.surface != nil || tab.document.enabled || tab.Draft != "unsaved" {
				t.Fatalf("%s Pause did not close surface or lost draft: closed=%v surface=%v draft=%q", tc.name, created[0].closed, tab.document.surface, tab.Draft)
			}
		})
	}
}

func TestB25AutomaticExtensionAndNativeOverride(t *testing.T) {
	surface := &fixtureDocumentSurface{}
	state := documentSurfaceState{surface: surface}
	if documentSurfaceEnabled(state) {
		t.Fatal("native fallback lost without extension")
	}
	surface.recommended = true
	if !documentSurfaceEnabled(state) {
		t.Fatal("matching extension did not win automatically")
	}
	state.choice = 1
	if documentSurfaceEnabled(state) {
		t.Fatal("explicit native choice ignored")
	}
	state.choice = 0
	surface.recommended = false
	if documentSurfaceEnabled(state) {
		t.Fatal("unregistered extension retained automatic surface")
	}
	state.choice = 2
	if !documentSurfaceEnabled(state) {
		t.Fatal("explicit original viewer unavailable")
	}
}
