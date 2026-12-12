package settings

import (
	"fmt"
	"strings"
	fonttheme "whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/mcpconfig"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

type MCPCatalogAccess struct {
	Snapshot                     mcpconfig.Snapshot
	OnQuery, OnFilter, OnInspect func(string)
}

func mcpCatalogText(zh, en string) string {
	return i18n.Pick(zh, en)
}

func mcpCatalogControls(c *ui.Context, a *MCPCatalogAccess, fg, muted ui.Color) {
	if a == nil {
		// Without a catalog there is nothing the filter could match. Hide the
		// row instead of drawing disabled controls the user cannot use; the
		// empty state below already explains how to add a server.
		return
	}
	query := a.Snapshot.Query
	ui.Column(c).FillWidth().MinWidth(0).Padding(0, design.Sp(4), 0, 0).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			if kInputRow(c, &query, coss.InputOptions{
				Size:        coss.InputLG,
				Label:       mcpCatalogText("搜索 MCP 服务器", "MCP search"),
				Placeholder: mcpCatalogText("搜索名称、ID、命令或 URL", "Search name, ID, command or URL"),
			}).Changed() && a.OnQuery != nil {
				a.OnQuery(query)
			}
			// One dropdown replaces the three chips the installed build does not have.
			labels := []string{mcpCatalogText("全部", "All"), mcpCatalogText("已启用", "Enabled"), mcpCatalogText("已禁用", "Disabled")}
			ids := []string{"all", "enabled", "disabled"}
			current := labels[0]
			for index, id := range ids {
				if a.Snapshot.EnabledFilter == id {
					current = labels[index]
				}
			}
			filtered := false
			// Keep the current localized status legible beside the chevrons.
			ui.Box(c).Width(104).Shrink(0).Clip().Children(func() {
				filtered = coss.Select(c, &current, kOptions(labels), coss.SelectOptions{
					Size:  coss.InputLG,
					Label: mcpCatalogText("筛选 MCP 服务器", "MCP filter"),
				}).FillWidth().Changed()
			})
			if filtered && a.OnFilter != nil {
				for index, label := range labels {
					if current == label {
						a.OnFilter(ids[index])
						break
					}
				}
			}
		})
	})
	if len(a.Snapshot.Rows) > 0 {
		ui.Text(c, fmt.Sprintf(mcpCatalogText("显示 %d 个服务器，共 %d 个", "Showing %d of %d servers"), len(a.Snapshot.CatalogRows()), len(a.Snapshot.Rows))).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
	if a.Snapshot.Err != "" && a.Snapshot.Ready {
		ui.Text(c, mcpCatalogText("操作失败时保留上次成功读取的列表，请查看错误后刷新。", "On failure, the last successful list is retained. Check the error before refreshing.")).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	}
}

// mcpCatalogResetAction only offers operations this mounted catalog owns.
func mcpCatalogResetAction(a *MCPCatalogAccess) (string, func()) {
	clearSearch := strings.TrimSpace(a.Snapshot.Query) != "" && a.OnQuery != nil
	clearStatus := (a.Snapshot.EnabledFilter == "enabled" || a.Snapshot.EnabledFilter == "disabled") && a.OnFilter != nil
	switch {
	case clearSearch && clearStatus:
		return mcpCatalogText("清除筛选", "Clear filters"), func() {
			a.OnQuery("")
			a.OnFilter("all")
		}
	case clearSearch:
		return mcpCatalogText("清除搜索", "Clear search"), func() { a.OnQuery("") }
	case clearStatus:
		return mcpCatalogText("重置状态筛选", "Reset status filter"), func() { a.OnFilter("all") }
	}
	return "", nil
}

func mcpCatalogDetails(c *ui.Context, a *MCPCatalogAccess, id string, fg, muted ui.Color) {
	if a == nil {
		return
	}
	s := a.Snapshot
	diagnostic, tested := s.Tests[id]
	if tested {
		if diagnostic.Err != "" {
			ui.Text(c, mcpCatalogText("上次测试失败：", "Last test failed: ")+diagnostic.Err).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
		} else {
			ui.Text(c, fmt.Sprintf(mcpCatalogText("上次测试成功：%d 个工具 · %.0f 毫秒", "Last test succeeded: %d tools · %.0f ms"), int(diagnostic.Result.ToolCount), diagnostic.Result.ElapsedMs)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
	}
	open := s.ExpandedID == id
	label := mcpCatalogText("查看工具明细", "Inspect tools")
	if open {
		label = mcpCatalogText("收起工具明细", "Hide tools")
	}
	if kButton(c, label).AlignSelf(ui.Start).Clicked() && a.OnInspect != nil {
		a.OnInspect(id)
	}
	if !open {
		return
	}
	ui.Text(c, mcpCatalogText("已注册工具（上次刷新）", "Registered tools (last refresh)")).FontSize(fonttheme.InterfaceSize(12)).FontWeight(design.WeightMedium).TextColor(fg)
	var tools []string
	for _, row := range s.Rows {
		if row.Id == id && row.Connection != nil {
			tools = row.Connection.Tools
			break
		}
	}
	if len(tools) == 0 {
		ui.Text(c, mcpCatalogText("当前快照没有已注册工具；查看明细不会尝试连接。", "No registered tools in this snapshot; inspection does not attempt a connection.")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
	for _, name := range tools {
		ui.Text(c, name).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	}
	if tested && diagnostic.Err == "" {
		ui.Text(c, mcpCatalogText("上次显式测试返回的工具", "Tools returned by the last explicit test")).FontSize(fonttheme.InterfaceSize(12)).FontWeight(design.WeightMedium).TextColor(fg)
		if len(diagnostic.Result.ToolNames) == 0 {
			ui.Text(c, mcpCatalogText("测试返回空工具列表", "Test returned an empty tool list")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
		for _, name := range diagnostic.Result.ToolNames {
			ui.Text(c, name).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
		}
	}
}
