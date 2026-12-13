package settings

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"whaleisle/internal/desktop/mcpconfig"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// MCPServerRow is one host MCP server for the dedicated settings page.
type MCPServerRow struct {
	ServerName string
	ID         string
	Origin     string
	Enabled    bool
	Writable   bool
	Status     string
	Summary    string
}

// MCPAccess is the dedicated MCP settings page (mcpServers/list when present).
type MCPAccess struct {
	HealthRefreshFailed                           bool
	Import                                        *MCPImportAccess
	Form                                          *MCPFormAccess
	Catalog                                       *MCPCatalogAccess
	Servers                                       []MCPServerRow
	Busy                                          bool
	EditingID, DeletingID                         string
	OnEdit                                        func(string)
	OnAdd                                         func()
	OnDraftChanged                                func(string)
	OnCancelEdit, OnConfirmDelete, OnCancelDelete func()
	HasListRPC                                    bool
	Err                                           string
	LastAction                                    string
	OnRefresh                                     func()
	OnSetEnabled                                  func(id string, enabled bool)
	OnRetry                                       func(id string)
	OnAuthorize                                   func(id string)
	OnTest                                        func(id string)
	OnDelete                                      func(id string)
	// DraftSpec is optional JSON for mcpServers/upsert (Electron add-server form).
	DraftSpec *string
	OnUpsert  func(specJSON string)
}

func mcpPane(c *ui.Context, m Model, fg, muted ui.Color) {
	if m.MCP == nil {
		return
	}
	a := m.MCP
	ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(design.Sp(1)).Children(func() {
			ui.Text(c, providerCopy("管理本机 MCP 服务器。受管条目保存在应用数据目录的 mcp-servers.yaml；HTTP 服务器可在本页登录，之后就能在对话里使用它的工具。组成配置条目只读。", "Manage the MCP servers on this machine. Managed entries are saved in mcp-servers.yaml in the app data directory. Sign in on an HTTP server here to use its tools in conversations. Composition entries are read-only.")).FillWidth().FontSize(fonttheme.InterfaceSize(14)).FixedLineHeight(fonttheme.InterfaceSize(22)).TextColor(muted)
		})
		ui.Row(c).Gap(design.Sp(2)).Shrink(0).AlignItems(ui.Center).Children(func() {
			addLabel := mcpCatalogText("添加服务器", "Add MCP server")
			if mcpHeaderIconButton(c, addLabel, "plus", a.Busy || a.OnAdd == nil && a.OnEdit == nil) {
				if a.OnAdd != nil {
					a.OnAdd()
				} else if a.OnEdit != nil {
					a.OnEdit("")
				}
			}
			if mcpHeaderIconButton(c, i18n.T(i18n.KeySettingsRefresh), "refresh", a.Busy || a.OnRefresh == nil) && a.OnRefresh != nil {
				a.OnRefresh()
			}
		})
	})
	if !a.HasListRPC {
		ui.Text(c, i18n.T(i18n.KeySettingsMCPStubHint)).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
		ui.Text(c, i18n.T(i18n.KeySettingsMCPSchemaHint)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
	settingsAlert(c, "mcp:82", a.Err != "", providerCopy("没能读取 MCP 服务器，请重试。", "MCP servers could not be read. Try again."), a.Err)
	settingsNotice(c, "mcp:85", a.LastAction != "", func() string { return settingsActionText(a.LastAction) })
	settingsNotice(c, "mcp:import-notice", a.Import != nil && a.Import.State.Notice != "", func() string { return mcpconfig.ImportMessage(a.Import.State.Notice) })
	if a.HealthRefreshFailed {
		ui.Text(c, mcpCatalogText("自动刷新失败，保留上次状态；可点击刷新重试读取。", "Automatic refresh failed; showing the previous state. Refresh reconnects failed managed servers and reloads the list.")).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	}
	mcpCatalogControls(c, a.Catalog, fg, muted)
	if len(a.Servers) == 0 && a.Busy {
		kHint(c, i18n.T(i18n.KeySettingsLoading)).Role(ui.RoleStatus)
	} else if len(a.Servers) == 0 && a.Err == "" && a.HasListRPC {
		if a.Catalog != nil && len(a.Catalog.Snapshot.Rows) > 0 {
			action, reset := mcpCatalogResetAction(a.Catalog)
			mcpEmptyCard(c, mcpCatalogText("没有匹配的服务器", "No matching servers"),
				mcpCatalogText("试试其他关键词，或调整启用状态筛选。", "Try a different search or change the status filter."), action, reset, muted)
		} else {
			mcpEmptyCard(c, i18n.T(KeyPass4AMCPEmptyPrimary), i18n.T(KeyPass4AMCPEmptySecondary), "", nil, muted)
		}
	} else {
		for _, managed := range []bool{true, false} {
			var rows []MCPServerRow
			for _, row := range a.Servers {
				if (row.Origin == "managed") == managed {
					rows = append(rows, row)
				}
			}
			if len(rows) == 0 {
				continue
			}
			title := mcpCatalogText("组合配置", "Composition")
			if managed {
				title = mcpCatalogText("已配置", "Configured")
			}
			kHeading(c, fmt.Sprintf("%s (%d)", title, len(rows)))
			if !managed {
				ui.Text(c, mcpCatalogText("来自组合配置，只读；请在源配置中修改。", "Read-only entries from composition configuration. Edit their source configuration to change them.")).FillWidth().FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			}
			for _, row := range rows {
				mcpCompactRow(c, a, row, fg, muted)
			}
		}
	}
	if a.DeletingID != "" {
		open := true
		bodyDialogFooterWidth(c, &open, mcpCatalogText("移除服务器", "Remove server"), 380, func() {
			ui.Text(c, a.DeletingID).FontSize(fonttheme.InterfaceSize(14)).FontWeight(design.WeightMedium).TextColor(fg)
			ui.Text(c, mcpCatalogText("此操作会移除服务器配置。", "This removes the server configuration.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			if a.Err != "" {
				settingsFailureLine(c, "mcp:remove", providerCopy("没能删除这个 MCP 服务，请重试。", "The MCP server could not be removed. Try again."), a.Err)
			}
		}, func() {
			if a.OnCancelDelete != nil && kButtonDisabled(c, i18n.T(i18n.KeyQuitConfirmCancel), a.Busy).Clicked() {
				a.OnCancelDelete()
			}
			if a.OnConfirmDelete != nil && kDanger(c, i18n.T(i18n.KeySettingsMCPDelete), a.Busy).Clicked() {
				a.OnConfirmDelete()
			}
		}, ui.DialogOptions{DismissDisabled: a.Busy})
		if !open && !a.Busy && a.OnCancelDelete != nil {
			a.OnCancelDelete()
		}
	}
	bodyDisclosure(c, "mcp-advanced", providerCopy("导入", "Import"), func() {
		mcpImportPane(c, a.Import, a.Busy, fg, muted)
	})
	mcpEditorForms(c, a, fg, muted)
}

func mcpEditorForms(c *ui.Context, a *MCPAccess, fg, muted ui.Color) {
	if a.Form != nil {
		form := a.Form
		if form.Notice == "" && a.Import != nil && a.Import.State.StagedID != "" && a.Import.State.Notice != "" {
			copy := *form
			copy.Notice = a.Import.State.Notice
			form = &copy
		}
		mcpFormEditor(c, form, a.Busy, a.EditingID, fg, muted)
		return
	}
	formOpen := mcpFormEditor(c, a.Form, a.Busy, a.EditingID, fg, muted)
	if a.DraftSpec != nil && !formOpen {
		ui.Text(c, i18n.T(i18n.KeySettingsMCPUpsert)).FontSize(fonttheme.InterfaceSize(14)).FontWeight(design.WeightMedium).TextColor(fg)
		ui.Text(c, i18n.T(i18n.KeySettingsMCPUpsertHint)).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
		if a.EditingID != "" {
			ui.Text(c, i18n.T(i18n.KeyFilesEdit)+": "+a.EditingID).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg)
		}
		area := kTextarea(c, a.DraftSpec, coss.TextareaOptions{Label: i18n.T(i18n.KeySettingsMCPUpsert)}).MinHeight(72)
		if area.Changed() && a.OnDraftChanged != nil {
			a.OnDraftChanged(*a.DraftSpec)
		}
		ui.Row(c).FillWidth().Gap(design.Sp(2)).Justify(ui.End).Children(func() {
			if a.OnCancelEdit != nil && (*a.DraftSpec != "" || a.EditingID != "") && kButtonDisabled(c, i18n.T(i18n.KeyQuitConfirmCancel), a.Busy).Clicked() {
				a.OnCancelEdit()
			}
			if a.OnUpsert != nil && kPrimary(c, i18n.T(i18n.KeySettingsMCPUpsertSave), a.Busy || *a.DraftSpec == "").Clicked() {
				a.OnUpsert(*a.DraftSpec)
			}
		})
	}
}

func mcpRowDetail(row MCPServerRow) string {
	enabled := i18n.T(i18n.KeySettingsMCPDisabled)
	if row.Enabled {
		enabled = i18n.T(i18n.KeySettingsMCPEnabled)
	}
	parts := []string{enabled}
	if row.Origin != "" {
		parts = append(parts, row.Origin)
	}
	if row.Status != "" {
		parts = append(parts, row.Status)
	}
	return strings.Join(parts, " · ")
}

// FormatMCPStatus builds a short status line from fiber phase and connection health.
func FormatMCPStatus(fiberPhase, health string, lastError *string) string {
	parts := make([]string, 0, 3)
	if fiberPhase != "" {
		parts = append(parts, fiberPhase)
	}
	if health != "" {
		parts = append(parts, health)
	}
	if lastError != nil && *lastError != "" {
		parts = append(parts, *lastError)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " / ")
}

// FormatMCPServerCount is a small helper kept for tests / status lines.
func FormatMCPServerCount(n int) string {
	return fmt.Sprintf("%d", n)
}

// FormatMCPSummary mirrors the original server row's transport and endpoint.
func FormatMCPSummary(raw json.RawMessage) string {
	var spec struct {
		Transport string   `json:"transport"`
		Command   string   `json:"command"`
		Args      []string `json:"args"`
		Cwd       string   `json:"cwd"`
		URL       string   `json:"url"`
	}
	if json.Unmarshal(raw, &spec) != nil {
		return ""
	}
	if spec.Transport == "streamable-http" {
		return "HTTP · " + spec.URL
	}
	command := spec.Command
	if len(spec.Args) > 0 {
		command += " " + strings.Join(spec.Args, " ")
	}
	line := "stdio · " + command
	if spec.Cwd != "" {
		line += " · " + spec.Cwd
	}
	return line
}

func mcpTestToolSummary(names []string) string {
	if len(names) == 0 {
		return providerCopy("没有工具", "no tools")
	}
	if len(names) <= 3 {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf(providerCopy("%s，另外 %d 个", "%s, %d more"), strings.Join(names[:3], ", "), len(names)-3)
}

var mcpAuthFailure = regexp.MustCompile(`(?i)\b(?:HTTP\s+)?(?:401|403)\b|\b(?:unauthorized|forbidden|invalid_token|invalid_grant|insufficient_scope)\b|missing bearer token`)

func mcpNeedsSignIn(a *MCPAccess, r MCPServerRow) bool {
	if !r.Writable || !r.Enabled || a.Catalog == nil {
		return false
	}
	for _, entry := range a.Catalog.Snapshot.Rows {
		if entry.Id == r.ID {
			var spec struct {
				Transport string `json:"transport"`
			}
			_ = json.Unmarshal(entry.Spec, &spec)
			return spec.Transport == "streamable-http" && entry.Connection != nil && entry.Connection.LastError != nil && mcpAuthFailure.MatchString(*entry.Connection.LastError)
		}
	}
	return false
}
func mcpCompactRow(c *ui.Context, a *MCPAccess, r MCPServerRow, fg, muted ui.Color) {
	title := r.ServerName
	if title == "" {
		title = r.ID
	}
	row := ui.Column(c.Key("mcp-server/"+r.ID)).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Padding(design.Sp(2.5), 0)
	settingsSearchTarget(c, "mcp-server/"+r.ID, title, row)
	details := ui.Local(row, "details", func() bool { return false })
	toolsDialogOpen := ui.Local(row, "tools-dialog", func() bool { return false })
	row.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).Wrap().AlignItems(ui.Center).Children(func() {
			// The row's own line is the disclosure target when a catalog can
			// describe the server: a click, Enter or Space opens what it reports.
			heading := func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(fonttheme.InterfaceSize(14)).FontWeight(design.WeightMedium).TextColor(fg)
					})
					detail := mcpRowDetail(r)
					ui.Text(c, detail).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).SingleLine().Tooltip(detail)
					if r.Summary != "" {
						ui.Text(c, r.Summary).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).SingleLine().Tooltip(r.Summary)
					}
				})
			}
			if a.Catalog != nil {
				head := ui.ButtonBase(c).Grow(1).MinWidth(180).Shrink(1).AlignItems(ui.Start).Cursor(ui.CursorPointer).
					Role(ui.RoleDisclosure).Expanded(*details).Label(title + " · " + mcpRowDetail(r))
				head.Children(heading)
				if head.Clicked() {
					*details = !*details
				}
			} else {
				ui.Column(c).Grow(1).MinWidth(180).Children(heading)
			}
			ui.Row(c).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				if a.OnTest != nil && kButtonDisabled(c, i18n.T(i18n.KeySettingsMCPTest), a.Busy).Clicked() {
					a.OnTest(r.ID)
				}
				if r.Writable {
					enabled := r.Enabled
					if kSwitch(c, &enabled, mcpCatalogText("启用 MCP 服务器 · ", "Enable MCP server · ")+r.ID, a.Busy || a.OnSetEnabled == nil).Changed() && a.OnSetEnabled != nil {
						a.OnSetEnabled(r.ID, enabled)
					}
					if mcpNeedsSignIn(a, r) && a.OnAuthorize != nil && kPrimary(c, providerCopy("登录", "Sign in"), a.Busy).Clicked() {
						a.OnAuthorize(r.ID)
					}
					if a.OnEdit != nil && bodyIconAction(c, "Edit MCP server · "+r.ID, "edit", a.Busy) {
						a.OnEdit(r.ID)
					}
					if a.OnDelete != nil && bodyIconAction(c, "Delete MCP server · "+r.ID, "trash", a.Busy) {
						a.OnDelete(r.ID)
					}
				} else {
					ui.Text(c, i18n.T(i18n.KeySettingsReadOnly)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				}
			})
		})
		if a.Catalog != nil {
			snap := a.Catalog.Snapshot
			var rowTools []string
			hasConnection := false
			for _, entry := range snap.Rows {
				if entry.Id == r.ID && entry.Connection != nil {
					hasConnection = true
					rowTools = entry.Connection.Tools
					break
				}
			}
			if len(rowTools) == 0 {
				*toolsDialogOpen = false
			}
			if !*details && hasConnection {
				// A connected server with no tools says so, instead of showing the
				// same empty row a not-yet-read server shows.
				if len(rowTools) == 0 {
					ui.Text(c, providerCopy("没有工具", "no tools")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				} else if kButton(c, fmt.Sprintf(providerCopy("%d 个工具", "%d tools"), len(rowTools))).AlignSelf(ui.Start).Clicked() {
					*toolsDialogOpen = true
				}
			}
			if *toolsDialogOpen && len(rowTools) > 0 {
				bodyDialogFooterWidth(c, toolsDialogOpen, title+providerCopy(" 可用工具", " tools"), 480, func() {
					for _, name := range rowTools {
						ui.Text(c, name).FontSize(fonttheme.InterfaceSize(13)).TextColor(fg)
					}
				}, nil)
			}
			if diagnostic, ok := snap.Tests[r.ID]; ok {
				message := diagnostic.Err
				if message == "" {
					message = fmt.Sprintf(providerCopy("测试成功：%d 个工具（%s）", "Test succeeded: %d tools (%s)"), int(diagnostic.Result.ToolCount), mcpTestToolSummary(diagnostic.Result.ToolNames))
				}
				mcpEmptyCard(c, message, "", "", nil, muted)
			}
			if *details {
				// The dead helpers' home: what the last test said, the inspect
				// toggle and the registered tools, opened from the row itself.
				ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).Padding(0, 0, design.Sp(1), 0).Children(func() {
					mcpCatalogDetails(c, a.Catalog, r.ID, fg, muted)
				})
			}
		}
		if strings.Contains(strings.ToLower(r.Status), "failed") && a.OnRetry != nil && r.Writable {
			if bodyIconAction(c, "Retry MCP server · "+r.ID, "refresh", a.Busy) {
				a.OnRetry(r.ID)
			}
		}
	})
}

// mcpEmptyCard is the dashed placeholder the installed build shows before the
// first server: a 1px dashed muted outline, radius 8, two centered lines.
func mcpEmptyCard(c *ui.Context, title, hint, action string, reset func(), muted ui.Color) {
	ui.Column(c.Key("mcp-empty")).FillWidth().MinWidth(0).MinHeight(72).Padding(design.Sp(6), design.Sp(4)).
		Radius(design.SettingsRadiusCard).Border(.667, muted.Alpha(.3)).BorderStyle(ui.BorderDashed).
		AlignItems(ui.Center).Justify(ui.Center).Gap(design.Sp(1.5)).Children(func() {
		settingsEmptyCopy(c, title, hint)
		if reset != nil && kButton(c, action).Clicked() {
			reset()
		}
	})
}

// mcpHeaderIconButton is the 28x28 outlined icon button of the page head.
func mcpHeaderIconButton(c *ui.Context, label, icon string, disabled bool) bool {
	b := coss.Button(c, "", coss.ButtonOptions{
		Variant:  coss.ButtonOutline,
		Size:     coss.ButtonIconSM,
		Label:    label,
		Disabled: disabled,
		Content: func() {
			ui.Icon(c, bodyIcon(icon)).Size(design.IconSM, design.IconSM).Shrink(0).TextColor(tk(c).Foreground).PassThrough()
		},
	}).Tooltip(label)
	return b.Clicked() && !disabled
}
