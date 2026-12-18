package projects

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectlegacy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// LegacyModel carries the read-only legacy-project section rendered in the
// sidebar when a dsh-project 0.1.0 catalog exists. Everything is a snapshot:
// the section never mutates legacy data, and every action is a callback into
// the app layer.
type LegacyModel struct {
	Loaded   bool
	Expanded bool
	LockHeld bool // a live Host owns the writer lock; snapshot may lag memory
	Projects []LegacyProject
	Bots     []LegacyBot
	Busy     bool
	Error    string
	Notice   string // last import outcome, e.g. "已转为工作条目 #12"

	OnToggle        func()
	OnImportRequest func(projectID, requestID, botID string)
	OnImportAll     func(projectID, botID string)
	OnOpenItem      func(number int)
	OnReadMaterial  func(projectID, name string) string
	OnImportMemory  func(projectID, botID string)
	MemoryImported  map[string]bool // projectID → memory already imported
	SearchQuery     string          // non-empty in sidebar search mode: filters to matches
	State           *LegacyState
	ThemeID         string
	SystemDark      bool
}

// LegacyBot is one import target choice.
type LegacyBot struct {
	ID   string
	Name string
}

// LegacyProject is one legacy project with its requests and materials.
type LegacyProject struct {
	Project   projectlegacy.Project
	Requests  []projectlegacy.Request
	Materials []projectlegacy.MaterialFile
	// Imported maps "<requestId>@<revision>" to the captain item number.
	Imported map[string]int
}

// LegacyState is the section's pure UI state, stable across frames.
type LegacyState struct {
	Expanded       bool
	OpenProject    string
	DetailRequest  string
	OpenMaterial   string // "<projectID>/<name>" currently expanded
	MaterialBodies map[string]string
}

func (s *LegacyState) materialBody(key string) (string, bool) {
	if s == nil || s.MaterialBodies == nil {
		return "", false
	}
	body, ok := s.MaterialBodies[key]
	return body, ok
}

func legacyState(m *LegacyModel) *LegacyState {
	if m.State == nil {
		m.State = &LegacyState{}
	}
	return m.State
}

func legacyQueueState(req projectlegacy.Request) string {
	if req.ArchivedAt != 0 {
		return tr("已归档", "archived")
	}
	state := "discussing"
	if req.Queue != nil && req.Queue.State != "" {
		state = req.Queue.State
	}
	switch state {
	case "active":
		return tr("进行中", "active")
	case "queued":
		return tr("排队中", "queued")
	case "cancelled":
		return tr("已取消", "cancelled")
	default:
		return tr("讨论中", "discussing")
	}
}

func legacyRequestVersion(req projectlegacy.Request) *projectlegacy.RequestVersion {
	for i := range req.Versions {
		if req.Versions[i].Revision == req.Revision {
			return &req.Versions[i]
		}
	}
	if len(req.Versions) == 0 {
		return nil
	}
	return &req.Versions[len(req.Versions)-1]
}

func legacyImportedKey(req projectlegacy.Request) string {
	return fmt.Sprintf("%s@%d", req.ID, req.Revision)
}

// LegacyView renders the read-only legacy projects section. It appears only
// when legacy catalog data exists or the read failed with a user-facing
// error — the zero/unwired model renders nothing at all, so unrelated
// surfaces never carry the section's rows. Works with the live Project
// plugin disabled — the reader is plugin-free.
func LegacyView(c *ui.Context, m LegacyModel) {
	if len(m.Projects) == 0 && m.Error == "" {
		return
	}
	// In search mode the section renders only when legacy content matches
	// the query — never as an always-present header — so the search result
	// list's geometry is unchanged when nothing matches.
	searching := strings.TrimSpace(m.SearchQuery) != ""
	if searching {
		query := strings.ToLower(strings.TrimSpace(m.SearchQuery))
		filtered := filterLegacyProjects(m.Projects, query)
		if len(filtered) == 0 {
			return
		}
		m.Projects = filtered
		m.Expanded = true
	}
	colors := theme.Resolve(m.ThemeIDOrDefault()).ActiveFor(c, m.SystemDark)
	fg, muted := chrome.Color(colors.FG), chrome.Color(colors.Muted)
	st := legacyState(&m)

	ui.Column(c).FillWidth().MinWidth(0).Padding(design.Sp(2), 0).Gap(design.Sp(1)).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
			category := coss.Button(c, "", coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonLG,
				Label:   tr("旧版项目", "Legacy projects"),
				Content: func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
						projectIcon(c, "chevron", 14, muted, m.Expanded)
						ui.Text(c, tr("旧版项目（只读）", "Legacy projects (read-only)")).FontSize(theme.InterfaceSize(14)).TextColor(muted).MinWidth(0).SingleLine()
						ui.Text(c, fmt.Sprint(len(m.Projects))).FontSize(theme.InterfaceSize(11)).TextColor(muted).Padding(0, design.Sp(1.5)).Radius(design.Sp(2.25)).Background(chrome.Color(colors.Hover))
					})
				},
			}).Grow(1).MinWidth(0).PaddingX(design.Sp(1)).Justify(ui.Start)
			if category.Clicked() && m.OnToggle != nil {
				m.OnToggle()
			}
		})
		if m.LockHeld {
			ui.Text(c, tr("项目正在运行，以下为最近已保存的状态。", "Project is running; this is the last saved state.")).FontSize(theme.InterfaceSize(11)).TextColor(muted).Padding(design.Sp(1), design.Sp(2), 0, design.Sp(2))
		}
		// Fixed-height status seat: the import outcome or error occupies one
		// permanent row so arriving/clearing status never shifts the list.
		status, statusInk := m.Notice, fg
		if m.Error != "" {
			status, statusInk = m.Error, chrome.Color(colors.Danger)
		}
		ui.Row(c.Key("legacy-status-seat")).FillWidth().Height(design.Sp(5)).Padding(0, design.Sp(2)).AlignItems(ui.Center).Children(func() {
			ui.Text(c, status).FontSize(theme.InterfaceSize(11)).TextColor(statusInk).SingleLine().MinWidth(0)
		})
		if !m.Expanded {
			return
		}
		for _, project := range m.Projects {
			legacyProjectView(c, &m, project, st, fg, muted, colors)
		}
	})
}

func legacyProjectView(c *ui.Context, m *LegacyModel, project LegacyProject, st *LegacyState, fg, muted ui.Color, colors theme.Colors) {
	open := st.OpenProject == project.Project.ID || strings.TrimSpace(m.SearchQuery) != ""
	ui.Column(c.Key("legacy-project-" + project.Project.ID)).FillWidth().MinWidth(0).Children(func() {
		row := ui.ButtonBase(c).Label(project.Project.Title).FillWidth().MinWidth(0).Padding(design.Sp(1.5), design.Sp(2)).Cursor(ui.CursorPointer)
		row.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				projectIcon(c, "chevron", 12, muted, open)
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
						ui.Text(c, project.Project.Title).FontSize(theme.InterfaceSize(13)).FontWeight(500).TextColor(fg).MinWidth(0).SingleLine()
						if project.Project.Lifecycle == "archived" {
							ui.Text(c, tr("已归档", "archived")).FontSize(theme.InterfaceSize(10)).TextColor(muted)
						}
						if project.Project.Paused {
							ui.Text(c, tr("已暂停", "paused")).FontSize(theme.InterfaceSize(10)).TextColor(muted)
						}
					})
					ui.Text(c, trf("%d 条需求", "%d requests", len(project.Requests))).FontSize(theme.InterfaceSize(11)).TextColor(muted).SingleLine()
				})
			})
		})
		if row.Clicked() {
			if open {
				st.OpenProject = ""
			} else {
				st.OpenProject = project.Project.ID
			}
		}
		if !open {
			return
		}
		ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 0, design.Sp(4)).Gap(design.Sp(1)).Children(func() {
			// Import-all action with bot picker.
			if len(m.Bots) > 0 && len(project.Requests) > 0 {
				projectIconButton(c, "legacy-import-all-"+project.Project.ID, tr("导入全部未完成需求…", "Import all open requests…"), "add", muted).Menu(func(menu *ui.Menu) {
					for _, bot := range m.Bots {
						bot := bot
						if menu.Item(tr("导入全部到：", "Import all to: ")+bot.Name).Chosen() && m.OnImportAll != nil {
							m.OnImportAll(project.Project.ID, bot.ID)
						}
					}
					if m.OnImportMemory != nil && (m.MemoryImported == nil || !m.MemoryImported[project.Project.ID]) {
						for _, bot := range m.Bots {
							bot := bot
							if menu.Item(tr("迁移记忆到：", "Migrate memory to: ") + bot.Name).Chosen() {
								m.OnImportMemory(project.Project.ID, bot.ID)
							}
						}
					}
				})
			}
			for _, req := range project.Requests {
				legacyRequestView(c, m, project, req, st, fg, muted, colors)
			}
			if len(project.Materials) > 0 {
				ui.Text(c, tr("项目材料", "Materials")).FontSize(theme.InterfaceSize(11)).FontWeight(500).TextColor(muted).Padding(design.Sp(1), 0, 0, 0)
				for _, material := range project.Materials {
					legacyMaterialView(c, m, project, material, st, fg, muted)
				}
			}
		})
	})
}

func legacyRequestView(c *ui.Context, m *LegacyModel, project LegacyProject, req projectlegacy.Request, st *LegacyState, fg, muted ui.Color, colors theme.Colors) {
	key := project.Project.ID + "/" + req.ID
	open := st.DetailRequest == key
	imported, hasImport := project.Imported[legacyImportedKey(req)]
	ui.Column(c.Key("legacy-request-" + key)).FillWidth().MinWidth(0).Children(func() {
		row := ui.ButtonBase(c).Label(req.Title).FillWidth().MinWidth(0).Padding(design.Sp(1), 0).Cursor(ui.CursorPointer)
		row.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				projectIcon(c, "chevron", 11, muted, open)
				ui.Text(c, req.Title).FontSize(theme.InterfaceSize(12)).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
				ui.Text(c, legacyQueueState(req)).FontSize(theme.InterfaceSize(10)).TextColor(muted)
				if hasImport {
					chip := ui.ButtonBase(c).Label(fmt.Sprintf("#%d", imported)).Padding(0, design.Sp(1)).Radius(design.Sp(1)).Background(chrome.Color(colors.Hover)).Cursor(ui.CursorPointer)
					chip.Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", imported)).FontSize(theme.InterfaceSize(10)).TextColor(fg)
					})
					if chip.Clicked() && m.OnOpenItem != nil {
						m.OnOpenItem(imported)
					}
				}
			})
		})
		if row.Clicked() {
			if open {
				st.DetailRequest = ""
			} else {
				st.DetailRequest = key
			}
		}
		if !open {
			return
		}
		ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, design.Sp(1), design.Sp(4)).Gap(design.Sp(1)).Children(func() {
			version := legacyRequestVersion(req)
			if version != nil {
				if goal := strings.TrimSpace(version.Goal); goal != "" {
					ui.Text(c, goal).FontSize(theme.InterfaceSize(12)).TextColor(fg).FillWidth().MinWidth(0)
				}
				if len(version.Conditions) > 0 {
					ui.Text(c, tr("验收条件：", "Done when: ")+strings.Join(version.Conditions, "；")).FontSize(theme.InterfaceSize(11)).TextColor(muted).FillWidth().MinWidth(0)
				}
				if len(version.Constraints) > 0 {
					ui.Text(c, tr("约束：", "Constraints: ")+strings.Join(version.Constraints, "；")).FontSize(theme.InterfaceSize(11)).TextColor(muted).FillWidth().MinWidth(0)
				}
			}
			if req.Ask != nil && req.Ask.RequestRevision == req.Revision && strings.TrimSpace(req.Ask.Question) != "" {
				ui.Text(c, tr("待回答：", "Unanswered: ")+req.Ask.Question).FontSize(theme.InterfaceSize(11)).TextColor(chrome.Color(colors.Accent)).FillWidth().MinWidth(0)
			}
			ui.Text(c, trf("共 %d 个版本", "%d revisions", len(req.Versions))).FontSize(theme.InterfaceSize(10)).TextColor(muted)
			if !hasImport && len(m.Bots) > 0 {
				convert := coss.Button(c, tr("转为工作条目…", "Convert to work item…"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Label: tr("转为工作条目…", "Convert to work item…")})
				if m.Busy {
					convert.Disabled(true)
				}
				convert.Menu(func(menu *ui.Menu) {
					for _, bot := range m.Bots {
						bot := bot
						if menu.Item(bot.Name).Chosen() && m.OnImportRequest != nil {
							m.OnImportRequest(project.Project.ID, req.ID, bot.ID)
						}
					}
				})
			}
		})
	})
}

// trf formats a picked zh/en pair with fmt.Sprintf.
func trf(zh, en string, args ...any) string {
	return fmt.Sprintf(i18n.Pick(zh, en), args...)
}

func legacyMaterialView(c *ui.Context, m *LegacyModel, project LegacyProject, material projectlegacy.MaterialFile, st *LegacyState, fg, muted ui.Color) {
	key := project.Project.ID + "/" + material.Name
	open := st.OpenMaterial == key
	ui.Column(c.Key("legacy-material-" + key)).FillWidth().MinWidth(0).Children(func() {
		row := ui.ButtonBase(c).Label(material.Name).FillWidth().MinWidth(0).Padding(design.Sp(0.5), 0).Cursor(ui.CursorPointer)
		row.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				projectIcon(c, "chevron", 10, muted, open)
				ui.Text(c, material.Name).FontSize(theme.InterfaceSize(11)).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
				ui.Text(c, trf("%d 字节", "%d bytes", material.Bytes)).FontSize(theme.InterfaceSize(10)).TextColor(muted)
			})
		})
		if row.Clicked() {
			if open {
				st.OpenMaterial = ""
			} else {
				st.OpenMaterial = key
				if _, ok := st.materialBody(key); !ok && m.OnReadMaterial != nil {
					if st.MaterialBodies == nil {
						st.MaterialBodies = map[string]string{}
					}
					st.MaterialBodies[key] = m.OnReadMaterial(project.Project.ID, material.Name)
				}
			}
		}
		if open {
			body, ok := st.materialBody(key)
			if !ok {
				body = tr("读取中…", "Loading…")
			}
			ui.Column(c).FillWidth().MinWidth(0).MaxHeight(220).Padding(design.Sp(1)).Children(func() {
				ui.Text(c, body).Font("monospace").FontSize(theme.InterfaceSize(11)).TextColor(fg).FillWidth().MinWidth(0)
			})
		}
	})
}

// ThemeIDOrDefault keeps LegacyModel self-contained when the host frame did
// not set a theme.
func (m LegacyModel) ThemeIDOrDefault() string {
	if m.ThemeID != "" {
		return m.ThemeID
	}
	return "default"
}

// filterLegacyProjects keeps projects whose title matches the query or that
// have at least one matching request; request lists are narrowed to matches
// unless the project title itself matched.
func filterLegacyProjects(projectsList []LegacyProject, query string) []LegacyProject {
	var out []LegacyProject
	for _, project := range projectsList {
		projectHit := strings.Contains(strings.ToLower(project.Project.Title), query)
		lp := LegacyProject{Project: project.Project, Materials: project.Materials, Imported: project.Imported}
		for _, req := range project.Requests {
			haystack := strings.ToLower(req.Title)
			if version := legacyRequestVersion(req); version != nil {
				haystack += " " + strings.ToLower(version.Goal)
			}
			if projectHit || strings.Contains(haystack, query) {
				lp.Requests = append(lp.Requests, req)
			}
		}
		if projectHit || len(lp.Requests) > 0 {
			if projectHit {
				lp.Requests = project.Requests
			}
			out = append(out, lp)
		}
	}
	return out
}
