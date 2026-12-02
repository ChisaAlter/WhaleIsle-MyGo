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
	a := &FileTab{Path: "a.md", document: documentSurfaceState{surface: first, enabled: true}}
	b := &FileTab{Path: "b.md", document: documentSurfaceState{surface: second, enabled: true}}
	root := filepath.Clean(filepath.FromSlash("/work"))
	tabs := &Tabs{binding: "host/session", boundRoot: root, Workspaces: map[string]*WorkspaceTabs{root: {Open: []*FileTab{a, b}, Active: "a.md"}}}
	selected := "a.md"
	syncDocumentSurfaces(Model{Tabs: tabs, WorkspaceRoot: root, SelectedFile: &selected})
	if !first.visible || second.visible || second.closed {
		t.Fatal("switch did not retain hidden tab")
	}
	tabs.Pause()
	if first.visible || first.closed {
		t.Fatal("pause did not retain hidden surface")
	}
	tabs.Bind("replacement/session", root)
	if !first.closed || !second.closed || a.document.enabled {
		t.Fatal("Host rebind retained old page authority")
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
