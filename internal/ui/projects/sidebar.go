package projects

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// View keeps navigation in the sidebar while reader/editor routes occupy their
// own modal layer. Collapsing the section never withdraws an open route.
func View(c *ui.Context, m Model) {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	fg, muted := chrome.Color(colors.FG), chrome.Color(colors.Muted)
	visible := filteredProjects(m.Listing.Projects, m.SearchQuery, m.History)
	// Keep the first-load and first-create entry reachable before any Project
	// exists. Host availability is established independently of expanding it.
	section := ui.Column(c).FillWidth().MinWidth(0).Padding(design.Sp(2), 0).Gap(design.Sp(1))
	m.Presentation = ui.Local(section, "project-presentation", newProjectPresentation)
	section.Children(func() {
		if m.Expanded && (len(m.Listing.Projects) > 0 || m.SearchQuery != "") {
			projectFilterControls(c, &m)
		}
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
			category := coss.Button(c, "", coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonLG,
				Label:   "Project",
				Content: func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
						projectIcon(c, "chevron", 14, muted, m.Expanded)
						label := "Project"
						if m.History {
							label += " · " + tr("已归档", "Archived")
						}
						ui.Text(c, label).FontSize(theme.InterfaceSize(14)).TextColor(muted).MinWidth(0).SingleLine()
						if len(visible) > 0 {
							ui.Text(c, fmt.Sprint(len(visible))).FontSize(theme.InterfaceSize(11)).TextColor(muted).Padding(0, design.Sp(1.5)).Radius(design.Sp(2.25)).Background(chrome.Color(colors.Hover))
						}
					})
				},
			}).Grow(1).MinWidth(0).PaddingX(design.Sp(1)).Justify(ui.Start)
			if category.Clicked() && m.OnToggle != nil {
				m.OnToggle()
			}
			add := pIconButton(c, "project-add", tr("添加项目…", "Add Project…"), m.Busy || !m.Listing.Available || m.Workspace == "", func() { projectIcon(c, "add", 16, muted, false) })
			if add.Clicked() && m.OnCreate != nil {
				m.OnCreate()
			}
			projectIconButton(c, "project-options", tr("项目选项", "Project options"), "more", muted).Menu(func(menu *ui.Menu) {
				label := tr("显示已归档项目", "Show archived projects")
				if m.History {
					label = tr("显示未归档项目", "Show unarchived projects")
				}
				if menu.Item(label).Chosen() && m.OnHistory != nil {
					m.OnHistory(!m.History)
					if !m.Expanded && m.OnToggle != nil {
						m.OnToggle()
					}
				}
			})
		})
		if !m.Expanded && len(m.Listing.Projects) == 0 && !m.History && m.SearchQuery == "" {
			ui.Text(c, tr("添加项目目录，开始持续对话。", "Add a project directory to start a continuing conversation.")).FontSize(theme.InterfaceSize(12)).TextColor(muted).Padding(design.Sp(2))
		}
		if !m.Expanded {
			return
		}
		if m.Error != "" {
			ui.Text(c, m.Error).FontSize(theme.InterfaceSize(12)).TextColor(fg)
		}
		if m.RefreshNote != "" {
			ui.Text(c, m.RefreshNote).FontSize(theme.InterfaceSize(11)).TextColor(muted)
		}
		if m.Loaded && !m.Listing.Available {
			ui.Text(c, tr("项目当前不可用，请刷新重试。", "Projects are unavailable; refresh to retry.")).FontSize(theme.InterfaceSize(12)).TextColor(muted)
		}
		if !m.Listing.Available && len(m.Listing.Projects) == 0 {
			ui.Text(c, tr("添加项目目录，开始持续对话。", "Add a project directory to start a continuing conversation.")).FontSize(theme.InterfaceSize(12)).TextColor(muted).Padding(design.Sp(2))
		}
		if m.Loaded && m.Listing.Available && !m.Busy && len(visible) == 0 {
			if !m.History && m.SearchQuery == "" {
				add := ui.ButtonBase(c).Label(tr("添加 Project…", "Add Project…")).FillWidth().MinWidth(0).Padding(design.Sp(3)).Margin(design.Sp(1), 0).Radius(theme.ContextRadii(c).MD).Border(design.BorderWidth, chrome.Color(colors.Border)).Background(ui.Transparent).Cursor(ui.CursorPointer)
				if add.Hovered() {
					add.Background(chrome.Color(colors.Hover))
				}
				add.Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).AlignItems(ui.Start).Children(func() {
						ui.Box(c).Size(28, 28).Radius(design.RadiusMD).Background(chrome.Color(colors.Pressed)).AlignItems(ui.Center).Justify(ui.Center).Children(func() { projectIcon(c, "add", 16, fg, false) })
						ui.Column(c).Grow(1).MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
							ui.Text(c, tr("添加 Project…", "Add Project…")).FontSize(theme.InterfaceSize(14)).FontWeight(500).FixedLineHeight(20)
							ui.Text(c, tr("添加项目目录，开始持续对话。", "Add a project directory to start a continuing conversation.")).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(12)).FixedLineHeight(18).TextColor(muted)
						})
					})
				})
				if add.Clicked() && m.OnCreate != nil {
					m.OnCreate()
				}
			} else {
				ui.Text(c, projectEmptyLabel(m)).FontSize(theme.InterfaceSize(12)).TextColor(muted).Padding(design.Sp(2))
			}
		}
		for _, p := range visible {
			projectSidebarRow(c.Key(m.ObserverHost+"/"+p.ID), m, p, projectDirectoryLabel(p, visible), colors)
		}
	})
	projectModals(c, m)
}

const (
	projectRowActionWidth = float32(28)
	projectTitleFadeWidth = float32(14)
)

// applyProjectTitleFadeOverflow prepares paint-only right-edge clipping and
// fading for project sidebar titles behind the hover menu button.
func applyProjectTitleFadeOverflow(el ui.Element, insetRight, fadeRight float32) {
	if !el.Valid() || insetRight <= 0 {
		return
	}
	el.FadeOverflowRight(insetRight, fadeRight)
}

func projectSidebarRow(c *ui.Context, m Model, p projectflow.Project, directory string, colors theme.Colors) {
	fg, muted := chrome.Color(colors.FG), chrome.Color(colors.Muted)
	if p.Lifecycle == "archived" {
		fg = chrome.Color(colors.Caption)
		muted = fg
	}
	row := ui.Row(c).FillWidth().MinWidth(0).MinHeight(36).Padding(0, design.Sp(1), 0, design.Sp(2)).Gap(design.Sp(1)).Radius(theme.ContextRadii(c).MD).AlignItems(ui.Center)
	selected := p.CoordinatorSessionID != "" && p.CoordinatorSessionID == m.SelectedSession
	if selected {
		row.Background(chrome.Color(colors.Pressed))
	} else if row.Hovered() || row.FocusWithin() {
		row.Background(chrome.Color(colors.Hover))
	}
	menu := func(menu *ui.Menu) { projectRowMenu(menu, m, p) }
	row.ContextMenu(menu)
	statusSlotW := ui.Local(row, "status-slot-width", func() float32 { return 0 })
	row.Children(func() {
		var titleText, dirText ui.Element
		open := ui.ButtonBase(c).Label(p.Title).Tooltip(p.Title+"\n"+p.CanonicalWorkingDirectory).Grow(1).MinWidth(0).MinHeight(36).Padding(design.Sp(1.5), 0).BorderWidth(0).Background(ui.Transparent).Cursor(ui.CursorPointer).Disabled(m.Busy || !m.Listing.Available)
		open.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				folderInk := muted
				if selected {
					folderInk = fg
				}
				projectIcon(c, "folder", 16, folderInk, false)
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					titleText = ui.Text(c, p.Title).FontSize(theme.InterfaceSize(14)).TextColor(fg).MinWidth(0).FillWidth().SingleLine()
					if selected {
						titleText.FontWeight(500)
					}
					if directory != "" {
						dirText = ui.Text(c, directory).FontSize(theme.InterfaceSize(12)).TextColor(muted).MinWidth(0).FillWidth().SingleLine()
					}
				})
			})
		})
		if open.Clicked() && m.OnOpen != nil {
			m.OnOpen(p.ID)
		}
		status := projectSidebarStatus(p)
		showMenu := row.Hovered() || row.FocusWithin()
		var statusRow ui.Element
		if status != "" {
			ink := muted
			if p.Lifecycle != "archived" {
				switch p.Activity.State {
				case "running", "arranging", "active", "queued":
					ink = chrome.Color(colors.Accent)
				case "blocked", "paused", "summaryFailed", "pendingSummary", "needsReview":
					ink = design.ProjectWarningInk
				}
			}
			statusRow = ui.Row(c).Gap(design.Sp(1)).MaxWidth(96).MinWidth(0).AlignItems(ui.Center).Tooltip(fmt.Sprintf("%s · %d %s · %d %s", stateLabel(p.Activity.State), p.Activity.Running, tr("进行中", "running"), p.Activity.Queued, tr("排队中", "queued"))).Children(func() {
				ui.Box(c).Size(6, 6).Shrink(0).Radius(design.Sp(0.75)).Background(ink)
				ui.Text(c, status).FontSize(theme.InterfaceSize(12)).FixedLineHeight(18).TextColor(ink).MinWidth(0).SingleLine()
			})
			statusRow.ObserveLayout(func(r ui.Rect) { *statusSlotW = r.W + 4 })
		} else {
			*statusSlotW = 0
		}
		var more ui.Element
		ui.Row(c).Absolute().Right(4).Top(0).Bottom(0).AlignItems(ui.Center).Children(func() {
			more = pIconButton(c, "project-row-menu", tr("更多：", "More: ")+p.Title, m.Busy, func() { projectIcon(c, "more", 16, muted, false) })
			if pres := presentationOf(m); pres != nil {
				handle := pres.Rows[p.ID]
				if handle == nil {
					handle = &ui.Handle{}
					pres.Rows[p.ID] = handle
				}
				more.Bind(handle)
			}
			more.Menu(menu)
		})
		moreVisible := showMenu || more.Focused() || more.MenuOpen()
		if !moreVisible {
			more.Opacity(0)
		} else {
			if statusRow.Valid() {
				statusRow.Opacity(0).PassThrough()
			}
			insetRight := max(float32(0), projectRowActionWidth+4-*statusSlotW)
			applyProjectTitleFadeOverflow(titleText, insetRight, projectTitleFadeWidth)
			applyProjectTitleFadeOverflow(dirText, insetRight, projectTitleFadeWidth)
		}
	})
}

func projectRowMenu(menu *ui.Menu, m Model, p projectflow.Project) {
	markOrigin := func() {
		if pres := presentationOf(m); pres != nil {
			pres.Origin = p.ID
		}
	}
	blocked := m.Busy || !m.Listing.Available
	if menu.Item(tr("重命名", "Rename")).Disabled(blocked).Chosen() && m.OnBeginRename != nil {
		markOrigin()
		m.OnBeginRename(p)
	}
	if menu.Item(tr("打开项目目录", "Open project directory")).Disabled(blocked || m.OnProjectDirectoryFor == nil).Chosen() && m.OnProjectDirectoryFor != nil {
		m.OnProjectDirectoryFor(p.ID)
	}
	if p.Lifecycle == "archived" {
		if menu.Item(tr("恢复项目", "Restore Project")).Disabled(blocked || p.Archiving).Chosen() && m.OnRestoreProject != nil {
			m.OnRestoreProject(p.ID)
		}
	} else if menu.Item(tr("归档项目", "Archive Project")).Disabled(blocked || p.Archiving || p.Lifecycle != "ready").Chosen() && m.OnArchiveProject != nil {
		markOrigin()
		m.OnArchiveProject(p.ID)
	}
}

func projectSidebarStatus(p projectflow.Project) string {
	if p.Lifecycle == "archived" {
		return tr("已归档", "Archived")
	}
	if p.Activity.State == "" || p.Activity.State == "idle" || p.Activity.State == "done" {
		return ""
	}
	return stateLabel(p.Activity.State)
}

func projectDirectoryLabel(p projectflow.Project, projects []projectflow.Project) string {
	var peers []projectflow.Project
	for _, other := range projects {
		if other.ID != p.ID && other.Title == p.Title {
			peers = append(peers, other)
		}
	}
	if len(peers) == 0 {
		return ""
	}
	parts := func(path string) []string {
		return strings.FieldsFunc(strings.ReplaceAll(path, "\\", "/"), func(r rune) bool { return r == '/' })
	}
	path := parts(p.CanonicalWorkingDirectory)
	for count := 1; count < len(path); count++ {
		label := strings.Join(path[len(path)-count:], "/")
		unique := true
		for _, other := range peers {
			peer := parts(other.CanonicalWorkingDirectory)
			start := max(0, len(peer)-count)
			if strings.Join(peer[start:], "/") == label {
				unique = false
				break
			}
		}
		if unique {
			return "…/" + label
		}
	}
	return p.CanonicalWorkingDirectory
}

func projectIconButton(c *ui.Context, key, label, icon string, ink ui.Color) ui.Element {
	return pIconButton(c, key, label, false, func() { projectIcon(c, icon, 16, ink, false) })
}

func projectIcon(c *ui.Context, kind string, size float32, ink ui.Color, expanded bool) {
	ui.Box(c).Width(size).Height(size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		path := &ui.Path{}
		x, y, s := r.X, r.Y, r.W/16
		switch kind {
		case "user":
			path.Circle(x+8*s, y+5*s, 2.5*s)
			path.MoveTo(x+3*s, y+14*s)
			path.CubeTo(x+3*s, y+8*s, x+13*s, y+8*s, x+13*s, y+14*s)
		case "checklist":
			for _, at := range []float32{4, 8, 12} {
				path.MoveTo(x+2*s, y+at*s)
				path.LineTo(x+3*s, y+(at+1)*s)
				path.LineTo(x+5*s, y+(at-1)*s)
				path.MoveTo(x+8*s, y+at*s)
				path.LineTo(x+14*s, y+at*s)
			}
		case "add":
			path.MoveTo(x+8*s, y+3*s)
			path.LineTo(x+8*s, y+13*s)
			path.MoveTo(x+3*s, y+8*s)
			path.LineTo(x+13*s, y+8*s)
		case "more":
			for _, at := range []float32{3, 8, 13} {
				path.Circle(x+at*s, y+8*s, .8*s)
			}
		case "close":
			path.MoveTo(x+4*s, y+4*s)
			path.LineTo(x+12*s, y+12*s)
			path.MoveTo(x+12*s, y+4*s)
			path.LineTo(x+4*s, y+12*s)
		case "up":
			path.MoveTo(x+4*s, y+10*s)
			path.LineTo(x+8*s, y+6*s)
			path.LineTo(x+12*s, y+10*s)
		case "down":
			path.MoveTo(x+4*s, y+6*s)
			path.LineTo(x+8*s, y+10*s)
			path.LineTo(x+12*s, y+6*s)
		case "chevron":
			if expanded {
				path.MoveTo(x+4*s, y+6*s)
				path.LineTo(x+8*s, y+10*s)
				path.LineTo(x+12*s, y+6*s)
			} else {
				path.MoveTo(x+6*s, y+4*s)
				path.LineTo(x+10*s, y+8*s)
				path.LineTo(x+6*s, y+12*s)
			}
		default:
			path.MoveTo(x+2*s, y+4*s)
			path.LineTo(x+6*s, y+4*s)
			path.LineTo(x+8*s, y+6*s)
			path.LineTo(x+14*s, y+6*s)
			path.LineTo(x+14*s, y+13*s)
			path.LineTo(x+2*s, y+13*s)
			path.Close()
		}
		p.StrokePath(path, 1.2, ink)
	})
}
