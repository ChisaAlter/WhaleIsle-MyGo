package projects

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/projectflow"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

func workbenchLibraryView(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ensureWorkbenchLibrary(m, o, p)
	ui.Scroll(c.Key("project-library-scroll")).FillWidth().MinWidth(0).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(10).Padding(0, 12, 12, 12).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr("资料", "Library")).Grow(1).MinWidth(0).FontSize(fonttheme.InterfaceSize(14)).FontWeight(600)
				if pButton(c, tr("刷新资料", "Refresh library"), m.Busy || m.OnDocuments == nil).Clicked() {
					m.OnDocuments(p.ID)
				}
			})
			workbenchDocumentsSection(c, m, o, p)
			workbenchMaterialsSection(c, m, o, p)
		})
	})
}

func ensureWorkbenchLibrary(m Model, o *ObserverState, p projectflow.Project) {
	if o.libraryRequested == p.ID || m.OnDocuments == nil {
		return
	}
	if m.Documents != nil && m.Documents.Scope.ProjectID == p.ID {
		o.libraryRequested = p.ID
		return
	}
	o.libraryRequested = p.ID
	m.OnDocuments(p.ID)
}

func workbenchDocumentsSection(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ui.Text(c, tr("项目文档", "Project documents")).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600)
	d := m.Documents
	if d == nil || d.Scope.ProjectID != p.ID {
		ui.Text(c, tr("正在读取资料清单…", "Loading the library…")).FontSize(fonttheme.InterfaceSize(12))
		return
	}
	if d.Error != "" {
		widgets.Alert(c, widgets.AlertOptions{ID: "project-library-docs/" + p.ID, Message: errcopy.SentenceText(d.Error)})
	}
	if d.Loaded && len(d.Docs) == 0 {
		ui.Text(c, tr("此项目还没有独立资料。", "This Project has no standalone documents yet.")).FontSize(fonttheme.InterfaceSize(13))
	}
	for _, entry := range d.Docs {
		entry := entry
		readErr := projectflow.DocumentReadError(entry)
		if pListButton(c, tr("预览文档：", "Preview document: ")+entry.Path, m.Busy || readErr != nil).Clicked() {
			if m.OnDocumentAction != nil {
				m.OnDocumentAction("read", entry.Path)
				o.Workbench.OpenPreview(PreviewDocument, entry.Path)
			}
		}
		ui.Row(c).FillWidth().MinWidth(0).Padding(0, 8).Children(func() {
			ui.Text(c, fmt.Sprintf("%d bytes", entry.Size)).FontSize(fonttheme.InterfaceSize(11))
			if readErr != nil {
				ui.Text(c, errcopy.Sentence(readErr)).FontSize(fonttheme.InterfaceSize(11))
			}
		})
	}
	if o.Workbench.Preview.Kind == PreviewDocument && o.Workbench.Preview.Path != "" {
		ui.Box(c).FillWidth().Height(1).Background(c.Theme().Border)
		ui.Text(c, o.Workbench.Preview.Path).FontSize(fonttheme.InterfaceSize(12)).Selectable()
		switch {
		case d.SelectedPath != o.Workbench.Preview.Path:
			ui.Text(c, tr("正在读取预览…", "Loading preview…")).FontSize(fonttheme.InterfaceSize(12))
		case d.TextLoaded && d.Text == "":
			ui.Text(c, tr("此资料正文为空。", "This document is empty.")).FontSize(fonttheme.InterfaceSize(13))
		case d.TextLoaded:
			ui.Text(c, tr("文档预览", "Document preview")).FontSize(fonttheme.InterfaceSize(11))
			ui.Text(c, d.Text).FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).Selectable()
		case d.Error == "":
			ui.Text(c, tr("正在读取预览…", "Loading preview…")).FontSize(fonttheme.InterfaceSize(12))
		}
	}
}

func workbenchMaterialsSection(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ui.Text(c, tr("项目材料", "Project materials")).Padding(8, 0, 0, 0).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600)
	for _, path := range []string{"charter.md", "preferences.md", "notes.md", "research-hosts.txt"} {
		path := path
		label := materialLabel(path)
		if m.Material != nil && m.Material.ProjectID == p.ID && m.Material.Path == path && m.Material.Dirty() {
			label += " · " + tr("未保存", "unsaved")
		}
		if pListButton(c, tr("预览材料：", "Preview material: ")+label, m.Busy || m.OnMaterial == nil).Clicked() {
			if m.Material != nil && m.Material.ProjectID == p.ID && m.Material.Dirty() && m.Material.Path != path {
				if m.presentation != nil {
					m.presentation.PendingProject = p.ID
					m.presentation.PendingMaterial = path
				}
				return
			}
			m.OnMaterial(p.ID, path)
			o.Workbench.OpenPreview(PreviewMaterial, path)
		}
	}
	d := m.Material
	if d == nil || d.ProjectID != p.ID || o.Workbench.Preview.Kind != PreviewMaterial || o.Workbench.Preview.Path != d.Path {
		return
	}
	ui.Box(c).FillWidth().Height(1).Background(c.Theme().Border)
	ui.Text(c, materialLabel(d.Path)+" · "+d.Path).FontSize(fonttheme.InterfaceSize(12)).Selectable()
	if d.Error != "" {
		widgets.Alert(c, widgets.AlertOptions{ID: "project-library-material/" + p.ID + "/" + d.Path, Message: errcopy.SentenceText(d.Error)})
	}
	if d.Loaded {
		if d.Draft == "" {
			ui.Text(c, tr("此材料为空。", "This material is empty.")).FontSize(fonttheme.InterfaceSize(13))
		} else {
			ui.Text(c, tr("材料预览", "Material preview")).FontSize(fonttheme.InterfaceSize(11))
			ui.Text(c, d.Draft).FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).Selectable()
		}
	} else if d.Error == "" {
		ui.Text(c, tr("正在读取预览…", "Loading preview…")).FontSize(fonttheme.InterfaceSize(12))
	}
}

func workbenchMemoryView(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ui.Text(c, tr("记忆", "Memory")).Padding(12, 12).FontSize(fonttheme.InterfaceSize(14))
}
