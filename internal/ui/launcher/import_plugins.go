package launcher

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func importPluginGroups(c *ui.Context, pal launcherPalette, items []importer.CatalogItem) {
	var reinstallable []*importer.CatalogItem
	var manual []*importer.CatalogItem
	for i := range items {
		item := &items[i]
		if item.Blocker.Importable() {
			reinstallable = append(reinstallable, item)
		} else {
			manual = append(manual, item)
		}
	}

	if len(reinstallable) > 0 {
		selected := 0
		for _, row := range reinstallable {
			if row.Selected {
				selected++
			}
		}
		group := ui.Column(c.Key("import-plugin-group-reinstallable")).FillWidth().MinWidth(0).Gap(design.Sp(1.5))
		expanded := ui.Local(group, "expanded", func() bool { return true })
		group.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				all := selected == len(reinstallable)
				header := fmt.Sprintf("%s  %d/%d",
					releaseText("可重装插件", "Reinstallable plugins"),
					selected, len(reinstallable))
				check := importGroupCheckbox(c, pal, &all, selected > 0 && selected < len(reinstallable), header).Grow(1).MinWidth(0)
				if check.Changed() {
					for _, row := range reinstallable {
						row.Selected = all
					}
					c.Invalidate()
				}
				arrow := "⌄"
				if *expanded {
					arrow = "⌃"
				}
				if coss.Button(c, "", coss.ButtonOptions{
					Variant: coss.ButtonGhost,
					Size:    coss.ButtonIconSM,
					Label:   releaseText("展开或收起", "Expand or collapse"),
					Content: func() {
						ui.Text(c, arrow).TextColor(pal.secondary)
					},
				}).Expanded(*expanded).Clicked() {
					*expanded = !*expanded
				}
			})
			if !*expanded {
				return
			}
			for _, row := range reinstallable {
				label := row.Label
				if row.Conflict {
					label += i18n.T(i18n.KeyLauncherImportConflict)
				}
				if coss.Checkbox(c.Key("plugin-"+row.ID), &row.Selected, label, coss.CheckOptions{}).FillWidth().MinWidth(0).Padding(design.Sp(1.5), design.Sp(3)).Changed() {
					c.Invalidate()
				}
			}
		})
	}

	if len(manual) > 0 {
		group := ui.Column(c.Key("import-plugin-group-manual")).FillWidth().MinWidth(0).Gap(design.Sp(1.5))
		expanded := ui.Local(group, "expanded", func() bool { return true })
		group.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				header := fmt.Sprintf("%s  %d",
					releaseText("需手动处理或已跳过", "Manual handling or skipped"),
					len(manual))
				ui.Text(c, header).MinWidth(0).Grow(1).FontSize(theme.InterfaceSize(12)).FontWeight(600).TextColor(pal.secondary)
				arrow := "⌄"
				if *expanded {
					arrow = "⌃"
				}
				if coss.Button(c, "", coss.ButtonOptions{
					Variant: coss.ButtonGhost,
					Size:    coss.ButtonIconSM,
					Label:   releaseText("展开或收起", "Expand or collapse"),
					Content: func() {
						ui.Text(c, arrow).TextColor(pal.secondary)
					},
				}).Expanded(*expanded).Clicked() {
					*expanded = !*expanded
				}
			})
			if !*expanded {
				return
			}
			for _, row := range manual {
				label := row.Label + i18n.T(i18n.KeyLauncherImportUnsupported)
				if why := pluginBlockedText(row.PluginSkipReason); why != "" {
					label += " · " + why
				}
				coss.Checkbox(c.Key("plugin-manual-"+row.ID), &row.Selected, label, coss.CheckOptions{Disabled: true}).FillWidth().MinWidth(0).Padding(design.Sp(1.5), design.Sp(3))
			}
		})
	}
}

// pluginBlockedText translates a strongly-typed PluginSkipReason into a
// localized explanation and recovery next step, ensuring internal tokens
// (template, dropped, local-spec, unsupported) never reach the UI.
func pluginBlockedText(reason importer.PluginSkipReason) string {
	switch reason {
	case importer.PluginSkipTemplate:
		return releaseText(
			"这是内置基础模块，随应用自动提供，无需重新安装。",
			"This is a built-in base package provided automatically by the app; no reinstallation is needed.")
	case importer.PluginSkipDropped:
		return releaseText(
			"该旧版插件已由内置功能替代，不会自动安装；请直接改用对应的内置功能。",
			"This legacy plugin has been replaced by built-in features and is not reinstalled automatically; use the built-in alternative instead.")
	case importer.PluginSkipLocalSpec:
		return releaseText(
			"这是本地路径或目录插件，无法自动重装；请前往「插件」管理器选择本地目录手动安装。",
			"This is a local path or directory plugin that cannot be reinstalled automatically; open the Plugins manager and install it from its local folder.")
	case importer.PluginSkipUnsupported:
		return releaseText(
			"该插件的来源格式不受自动重装支持；请前往「插件」管理器使用受支持的 GitHub 或 npm 版本重新安装。",
			"This plugin's source format is not supported for automatic reinstallation; reinstall it from the Plugins manager using a supported GitHub or npm version.")
	default:
		return ""
	}
}
