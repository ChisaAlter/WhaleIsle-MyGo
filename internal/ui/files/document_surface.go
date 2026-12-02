package files

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/coss"
)

// DocumentSurface is an exact-Host child owned by one native file tab. The live
// Cordis document owner supplies registry subscriptions, selection and renderers.
// It never receives native bindings or another tab's read/draft state.
type DocumentSurface interface {
	Alive() bool
	DocumentViewerRecommended() bool
	SetViewport(*mygo.Rectangle)
	SetVisible(bool)
	Reload()
	Close() error
}

type documentSurfaceState struct {
	surface   DocumentSurface
	enabled   bool
	choice    int // 0 automatic, 1 native, 2 original document owner
	attempted bool
	workbook  bool // explicit full-workbook choice requires its live capability
}

func (t *FileTab) closeDocumentSurface() {
	if t.document.surface != nil {
		_ = t.document.surface.Close()
		t.document.surface = nil
	}
	t.document.enabled = false
	t.document.attempted = false
}

func (t *Tabs) hideDocumentSurfaces() {
	if t == nil {
		return
	}
	for _, workspace := range t.Workspaces {
		if workspace != nil {
			for _, tab := range workspace.Open {
				if tab.document.surface != nil {
					tab.document.surface.SetVisible(false)
				}
			}
		}
	}
}

func syncDocumentSurfaces(m Model) {
	if m.Tabs == nil {
		return
	}
	active := selectedTab(m)
	for _, workspace := range m.Tabs.Workspaces {
		if workspace != nil {
			for _, tab := range workspace.Open {
				if tab.document.surface != nil && (tab != active || !tab.document.enabled || tab.Editing) {
					tab.document.surface.SetVisible(false)
				}
			}
		}
	}
}

func paintDocumentViewerButton(c *ui.Context, m Model) {
	prepareDocumentViewer(m)
	tab := selectedTab(m)
	if tab == nil || tab.deliverySource != nil || m.OpenDocumentViewer == nil {
		return
	}
	paintDocumentViewerChoices(c, m, tab)
}

// Preparing the selected viewer is independent of whether its chooser is shown.
// Route A prohibits keeping resident WebView2 instances for native workspace
// text, markdown, HTML source, image, delimited or workbook files; explicit
// viewer choices still mount on demand and close cleanly on return to native.
func prepareDocumentViewer(m Model) {
	tab := selectedTab(m)
	if tab == nil || tab.deliverySource != nil || m.OpenDocumentViewer == nil {
		return
	}
	if desktopDelimitedDefault(tab) || (tab.document.choice == 0 && (desktopFileToolbar(m, tab.Path) || isTablePreviewPath(tab.Path))) {
		tab.document.enabled = false
		if tab.document.surface != nil {
			choice := tab.document.choice
			tab.closeDocumentSurface()
			tab.document.choice = choice
		}
		return
	}
	if !tab.document.attempted && !tab.Editing {
		tab.document.attempted = true
		surface, err := m.OpenDocumentViewer(tab.Path)
		if err == nil {
			tab.document.surface = surface
		}
	}
	tab.document.enabled = tabDocumentSurfaceEnabled(tab)
	if !tab.document.enabled && tab.document.surface != nil {
		tab.document.surface.SetVisible(false)
	}
}

func paintDocumentViewerChoices(c *ui.Context, m Model, tab *FileTab) {
	title := label("选择预览器", "Choose viewer")
	if isTablePreviewPath(tab.Path) && workbookViewerAvailable(tab.document.surface) {
		title = label("完整表格预览", "Full workbook viewer")
	}
	if tab.document.enabled {
		title = label("返回原生预览", "Native preview")
	}
	if coss.Button(c, title, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Disabled: tab.Editing}).Clicked() {
		if tab.document.enabled {
			tab.closeDocumentSurface()
			tab.document.choice = 1
			return
		}
		if tab.document.surface == nil || !tab.document.surface.Alive() {
			surface, err := m.OpenDocumentViewer(tab.Path)
			if err != nil {
				setFileError(m, err)
				return
			}
			tab.document.surface = surface
			tab.document.attempted = true
		}
		tab.document.choice = 2
		tab.document.workbook = isTablePreviewPath(tab.Path) && workbookViewerAvailable(tab.document.surface)
		tab.document.enabled = tabDocumentSurfaceEnabled(tab)
	}
	if tab.document.choice != 0 && coss.Button(c, label("自动选择", "Auto viewer"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM}).Clicked() {
		tab.document.choice = 0
		tab.document.enabled = tabDocumentSurfaceEnabled(tab)
		if !tab.document.enabled && tab.document.surface != nil {
			tab.closeDocumentSurface()
		}
	}

}

func paintDocumentSurface(c *ui.Context, m Model) bool {
	tab := selectedTab(m)
	if tab == nil || !tab.document.enabled || tab.Editing {
		return false
	}
	surface := tab.document.surface
	if surface == nil || !surface.Alive() {
		tab.document.enabled = false
		setFileStatus(m, label("预览器已关闭，请重新打开。", "Viewer closed; choose a viewer again."))
		return false
	}
	box := ui.Column(c).Key("file-document-viewer").Fill().MinWidth(0).MinHeight(0)
	bounds := box.Bounds()
	surface.SetViewport(&mygo.Rectangle{X: int(bounds.X), Y: int(bounds.Y), Width: int(bounds.W), Height: int(bounds.H)})
	surface.SetVisible(bounds.W > 0 && bounds.H > 0)
	box.Children(func() { ui.Text(c, label("正在载入资源预览器…", "Loading resource viewer…")) })
	return true
}

// Desktop-file claims delimited text before the Host's builtin spreadsheet
// fallback. Its recommendation must not replace the default editable source;
// an explicit viewer choice still opens that existing document owner.
func tabDocumentSurfaceEnabled(tab *FileTab) bool {
	if tab == nil || desktopDelimitedDefault(tab) {
		return false
	}
	return documentSurfaceEnabled(tab.document)
}

func desktopDelimitedDefault(tab *FileTab) bool {
	return tab.document.choice == 0 && workspacefs.IsCSVPath(tab.Path)
}

func documentSurfaceEnabled(state documentSurfaceState) bool {
	if state.surface == nil || !state.surface.Alive() {
		return false
	}
	if state.choice == 2 && state.workbook && !workbookViewerAvailable(state.surface) {
		return false
	}
	return state.choice == 2 || (state.choice == 0 && state.surface.DocumentViewerRecommended())
}

// Optional capability keeps generic document owners and native-only surfaces
// compatible. A filename alone never establishes a live workbook renderer.
func workbookViewerAvailable(surface DocumentSurface) bool {
	available, ok := surface.(interface{ WorkbookViewerAvailable() bool })
	return ok && surface.Alive() && available.WorkbookViewerAvailable()
}
