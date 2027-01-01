package projects

import (
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

func workbenchLibraryView(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ensureWorkbenchLibrary(m, o, p)
	ui.Scroll(c.Key("project-library-scroll")).FillWidth().MinWidth(0).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2.5)).Padding(0, design.Sp(3), design.Sp(3), design.Sp(3)).Children(func() {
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
	if o.LibraryRequested == p.ID || m.OnDocuments == nil {
		return
	}
	if m.Documents != nil && m.Documents.Scope.ProjectID == p.ID {
		o.LibraryRequested = p.ID
		return
	}
	o.LibraryRequested = p.ID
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
		ui.Row(c).FillWidth().MinWidth(0).Padding(0, design.Sp(2)).Children(func() {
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
		default:
			ui.Text(c, tr("文档预览暂不可用。", "Document preview is unavailable.")).FontSize(fonttheme.InterfaceSize(12))
		}
	}
}

func workbenchMaterialsSection(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ui.Text(c, tr("项目材料", "Project materials")).Padding(design.Sp(2), 0, 0, 0).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600)
	for _, path := range []string{"charter.md", "preferences.md", "notes.md", "research-hosts.txt"} {
		path := path
		label := materialLabel(path)
		if m.Material != nil && m.Material.ProjectID == p.ID && m.Material.Path == path && m.Material.Dirty() {
			label += " · " + tr("未保存", "unsaved")
		}
		if pListButton(c, tr("预览材料：", "Preview material: ")+label, m.Busy || m.OnMaterial == nil).Clicked() {
			if m.Material != nil && m.Material.ProjectID == p.ID && m.Material.Dirty() && m.Material.Path != path {
				if pres := presentationOf(m); pres != nil {
					pres.PendingProject = p.ID
					pres.PendingMaterial = path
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
	ensureWorkbenchMemoryMaterial(m, o, p)
	ui.Scroll(c.Key("project-memory-scroll")).FillWidth().MinWidth(0).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2.5)).Padding(0, design.Sp(3), design.Sp(3), design.Sp(3)).Children(func() {
			ui.Text(c, tr("共享记忆", "Shared memory")).FontSize(fonttheme.InterfaceSize(14)).FontWeight(600)
			ui.Text(c, tr("搜索记忆名称与说明。Host 搜索不可用时会明确降级为本地匹配。", "Search memory names and descriptions. If Host search is unavailable, MyGo clearly degrades to local matching.")).FontSize(fonttheme.InterfaceSize(12))
			pInput(c, &o.Workbench.Memory.Query, coss.InputOptions{Size: coss.InputSM, Label: tr("搜索项目记忆", "Search project memory"), Placeholder: tr("搜索记忆…", "Search memory…")}).FillWidth()
			advanceWorkbenchMemorySearch(c, m, o)
			if o.Workbench.Memory.Searching {
				ui.Text(c, tr("正在搜索记忆…", "Searching memory…")).FontSize(fonttheme.InterfaceSize(12))
			}
			if o.Workbench.Memory.Error != "" {
				widgets.Alert(c, widgets.AlertOptions{ID: "project-memory-search/" + p.ID, Message: o.Workbench.Memory.Error})
			}
			workbenchMemoryResults(c, o)
			ui.Box(c).FillWidth().Height(1).Background(c.Theme().Border)
			ui.Text(c, tr("项目规则", "Project rules")).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600)
			if m.Material == nil || m.Material.ProjectID != p.ID {
				ui.Text(c, tr("正在读取项目规则…", "Loading project rules…")).FontSize(fonttheme.InterfaceSize(12))
				return
			}
			editorModel := m
			original := m.OnMaterial
			editorModel.OnMaterial = func(id, path string) {
				if m.Material != nil && m.Material.Dirty() && m.Material.Path != path {
					if pres := presentationOf(m); pres != nil {
						pres.PendingProject = id
						pres.PendingMaterial = path
					}
					return
				}
				if original != nil {
					original(id, path)
				}
			}
			root := ui.Column(c.Key("project-memory-material:" + p.ID)).FillWidth().MinWidth(0).Gap(design.Sp(2.5))
			root.Children(func() { materialBody(c, editorModel, root) })
		})
	})
}

func ensureWorkbenchMemoryMaterial(m Model, o *ObserverState, p projectflow.Project) {
	if o.MemoryRequested == p.ID || m.OnMaterial == nil {
		return
	}
	if m.Material != nil && m.Material.ProjectID == p.ID {
		o.MemoryRequested = p.ID
		return
	}
	o.MemoryRequested = p.ID
	m.OnMaterial(p.ID, "charter.md")
}

func advanceWorkbenchMemorySearch(c *ui.Context, m Model, o *ObserverState) {
	now := c.Now()
	req, ok := o.Workbench.SyncMemorySearch(now)
	if !ok {
		if delay, wait := o.Workbench.MemorySearchWakeDelay(now); wait {
			c.After(delay)
		}
		return
	}
	files := append([]MemoryFile(nil), o.Workbench.Files...)
	results, err := []MemoryFile(nil), error(nil)
	if m.SearchMemory != nil {
		results, err = m.SearchMemory(req, files)
	} else {
		err = errors.New("project memory search is unavailable")
	}
	o.Workbench.AcceptMemorySearch(req.Seq, results, err)
}

func workbenchMemoryResults(c *ui.Context, o *ObserverState) {
	files := o.Workbench.Files
	active := strings.TrimSpace(o.Workbench.Memory.Query) != ""
	if o.Workbench.Memory.Results != nil {
		files = o.Workbench.Memory.Results
	}
	if len(files) == 0 {
		if active && o.Workbench.Memory.Results != nil && !o.Workbench.Memory.Searching {
			ui.Text(c, tr("没有匹配的记忆。", "No memory matches this search.")).FontSize(fonttheme.InterfaceSize(13))
		} else if !active {
			ui.Text(c, tr("此项目还没有可列出的共享记忆文件。", "This Project has no shared memory files listed yet.")).FontSize(fonttheme.InterfaceSize(13))
		}
		return
	}
	for _, file := range files {
		title := file.Name
		if file.Pinned {
			title = "📌 " + title
		}
		ui.Text(c, title).FontSize(fonttheme.InterfaceSize(13)).FontWeight(500)
		if file.Description != "" {
			ui.Text(c, file.Description).FontSize(fonttheme.InterfaceSize(12))
		}
		meta := fmt.Sprintf("%d bytes", file.Size)
		if file.EstimatedTokens > 0 {
			meta += fmt.Sprintf(tr(" · 约%d tokens", " · ~%d tokens"), file.EstimatedTokens)
		}
		ui.Text(c, meta).FontSize(fonttheme.InterfaceSize(11))
	}
}
