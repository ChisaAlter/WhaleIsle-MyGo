package launcher

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/startuprec"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
)

func startupCauseText(d startuprec.Diagnostics) string {
	switch d.Kind {
	case "oom":
		return releaseText("内存耗尽：先检查可用内存；不能据此归咎或禁用插件。", "Out of memory: check available memory; this does not identify a faulty plugin.")
	case "port-excluded":
		return releaseText("监听端口被系统策略拒绝：检查端口及安全策略。", "The listen port is denied by system policy; check the port and security policy.")
	case "port-in-use":
		return releaseText("端口已占用：更换端口或确认占用进程。", "The port is already in use; choose another port or identify the owner.")
	case "missing-node":
		return releaseText("缺少 Node 运行环境：在更新中心选择含运行环境的发布。", "Node runtime is missing; choose a release with runtime on the Update center.")
	case "session-cache":
		return releaseText("会话缓存结构不兼容：保留原文件后修复；不会自动删除会话数据。", "Session cache schema mismatch: preserve the original data before repair. No session data is deleted automatically.")
	case "runtime":
		return releaseText("证据指向内置运行时损坏；跳过用户插件无法修复。请在更新中心选择匹配的运行环境。", "Evidence points to built-in runtime damage. Skipping user plugins cannot repair it; choose a matching runtime on the Update center.")
	case "plugins":
		return releaseText("本次启动证据指向以下插件；仅已验证、可禁用的库存条目允许针对性修复。", "This startup implicates the plugins below. Only verified, mutable inventory entries can be repaired selectively.")
	default:
		return releaseText("暂无足够证据定位插件。可重试或检查当前启动日志。", "There is not enough evidence to identify a faulty plugin. Retry or inspect the current startup log.")
	}
}
func startupDiagnosticsPanel(c *ui.Context, pal launcherPalette, m Model) {
	d := m.StartupDiagnostics
	ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Padding(design.Sp(2.5), 0, design.Sp(2.5), 0).Children(func() {
		if m.StartError != "" {
			ui.Text(c, m.StartError).FillWidth().Selectable().FontSize(fonttheme.InterfaceSize(13)).TextColor(pal.primary)
		}
		ui.Text(c, startupCauseText(d)).FontSize(fonttheme.InterfaceSize(12)).TextColor(pal.secondary)
		for _, e := range d.Evidence {
			label := e.Name
			if !e.Known {
				label += " · " + releaseText("未在当前库存确认", "not verified in inventory")
			}
			ui.Text(c, label).FontSize(fonttheme.InterfaceSize(12)).FontWeight(600).TextColor(pal.primary)
			ui.Text(c, e.Line).FontSize(fonttheme.InterfaceSize(11)).TextColor(pal.tertiary)
		}
		if !d.InventoryReady {
			ui.Text(c, releaseText("无法读取本地插件配置或库存，请修复配置后刷新。", "Local plugin configuration or inventory is unavailable. Repair the configuration and refresh.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(pal.secondary)
		}
		ui.Row(c).Wrap().Gap(design.Sp(2)).Children(func() {
			if m.OnExportStartupLog != nil && ghostSmall(c, pal, i18n.T(i18n.KeyBootExport)).Clicked() {
				m.OnExportStartupLog()
			}
			if ghostSmall(c, pal, releaseText("刷新诊断与库存", "Refresh diagnostics and inventory")).Disabled(m.StartupRepairBusy).Clicked() && m.OnRefreshStartupDiagnostics != nil {
				m.OnRefreshStartupDiagnostics()
			}
			if primaryBtn(c, pal, releaseText("禁用可疑插件并重试", "Disable suspects and retry")).Disabled(!d.CanRepair || m.StartupRepairBusy).Clicked() && m.OnRepairStartupSuspects != nil {
				m.OnRepairStartupSuspects()
			}
			if (d.Kind == "runtime" || d.Kind == "missing-node") && ghostSmall(c, pal, releaseText("选择修复版本", "Choose repair release")).Clicked() && m.OnChooseRepairRelease != nil {
				m.OnChooseRepairRelease()
			}
		})
		if len(d.RepairNames) > 0 {
			ui.Text(c, releaseText("仅处理：", "Targets only: ")+strings.Join(d.RepairNames, ", ")).FontSize(fonttheme.InterfaceSize(11)).TextColor(pal.tertiary)
		}
		for _, p := range d.Plugins {
			label := p.Name + " · " + releaseText("已禁用", "disabled")
			if p.Enabled {
				label = p.Name + " · " + releaseText("已启用", "enabled")
			}
			if p.Suspect {
				label += " · " + releaseText("可疑", "suspect")
			}
			if p.Restriction != "" {
				label += " · " + p.Restriction
			}
			ui.Text(c, label).FontSize(fonttheme.InterfaceSize(12)).TextColor(pal.secondary)
			ui.Row(c).Gap(design.Sp(2)).Children(func() {
				toggle := releaseText("启用", "Enable")
				if p.Enabled {
					toggle = releaseText("禁用", "Disable")
				}
				if ghostSmall(c, pal, toggle).Disabled(m.StartupRepairBusy || !p.Mutable || !d.InventoryReady).Clicked() && m.OnSetStartupPluginEnabled != nil {
					m.OnSetStartupPluginEnabled(p.Name, !p.Enabled)
				}
				if ghostSmall(c, pal, releaseText("卸载", "Remove")).Disabled(m.StartupRepairBusy || !p.Removable || !d.InventoryReady).Clicked() && m.OnRemoveStartupPlugin != nil {
					m.OnRemoveStartupPlugin(p.Name)
				}
			})
		}
	})
}
