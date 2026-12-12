package main

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	panelui "whaleisle/internal/ui/custompanel"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func (p *desktopCompanion) toolDockView(c *ui.Context) {
	view, current := p.current()
	focused := p.surface != nil && p.surface.IsFocused()
	ui.Column(c).Fill().Padding(design.Sp(5)).Gap(design.Sp(3)).Background(c.Theme().Background).Children(func() {
		ui.Text(c, desktopToolDockLabel()).FontSize(theme.InterfaceSize(18)).FontWeight(600)
		switch {
		case !current:
			ui.Text(c, i18n.Pick("原会话已变更。请从托盘重新打开。", "The source conversation changed. Reopen the dock from the tray.")).FillWidth()
		case !focused:
			ui.Text(c, i18n.Pick("聚焦面板坞以查看内容。", "Focus the dock to see its contents.")).FillWidth()
		default:
			p.toolDockResources(c, view.dock)
		}
		if coss.Button(c, i18n.Pick("关闭面板坞", "Close dock"), coss.ButtonOptions{
			Key: "close-tool-dock", Variant: coss.ButtonGhost, Disabled: p.surface == nil,
		}).Clicked() {
			p.surface.Update(func() { p.dispose(true) })
		}
	})
}

func (p *desktopCompanion) toolDockResources(c *ui.Context, dock *desktopToolDockSnapshot) {
	button := func(route desktopToolDockRoute, title string) {
		if coss.Button(c, title, coss.ButtonOptions{Key: string(route), Variant: coss.ButtonOutline}).Clicked() {
			p.surface.Update(func() { p.activateToolDock(route) })
		}
	}
	ui.Scroll(c).FillWidth().MinHeight(0).Grow(1).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).Children(func() {
			if dock.allows(toolDockFiles) {
				ui.Column(c.Key("workspace-tools")).FillWidth().Gap(design.Sp(2)).Children(func() {
					ui.Text(c, i18n.Pick("当前工作区", "Current workspace")).Bold()
					ui.Row(c).FillWidth().Wrap().Gap(design.Sp(2)).Children(func() {
						button(toolDockFiles, i18n.Pick("在工作台打开文件", "Open files in workbench"))
						button(toolDockChanges, i18n.Pick("在工作台查看变更", "Open changes in workbench"))
					})
				})
			}
			if dock.allows(toolDockBotPanels) {
				ui.Column(c.Key("bot-panels")).FillWidth().Gap(design.Sp(2)).Children(func() {
					ui.Text(c, i18n.Pick("已保存的 Bot 面板", "Saved Bot panels")).Bold()
					if dock.botLabel != "" {
						ui.Text(c, dock.botLabel).SingleLine().Ellipsis("…").TextColor(c.Theme().TextMuted)
					}
					ui.Text(c, i18n.Pick("面板内容只读。调整顺序只影响这里。",
						"Panel contents are read-only. Reordering changes only this dock.")).FillWidth().TextColor(c.Theme().TextMuted)
					button(toolDockBotPanels, i18n.Pick("在工作台打开 Bot 面板", "Open Bot panels in workbench"))
					panels := dock.savedPanels()
					if dock.movePanel != nil && (len(panels) > 1 || p.arrange.active) {
						label := i18n.Pick("排列面板", "Arrange panels")
						if p.arrange.active {
							label = i18n.Pick("完成排列", "Done arranging")
						}
						if coss.Button(c, label, coss.ButtonOptions{Key: "arrange-panels", Variant: coss.ButtonGhost}).Clicked() {
							p.arrange = toolDockArrangement{active: !p.arrange.active}
							c.Invalidate()
						}
					}
					if p.arrange.active {
						p.toolDockArrangementView(c.Key("panel-order"), panels)
					} else if len(panels) > 0 {
						panelui.SavedReadOnly(c.Key("saved"), panels)
					} else {
						ui.Text(c, i18n.Pick("这个 Bot 还没有已保存的面板。", "This Bot has no saved panels yet.")).FillWidth().TextColor(c.Theme().TextMuted)
					}
				})
			}
		})
	})
}
