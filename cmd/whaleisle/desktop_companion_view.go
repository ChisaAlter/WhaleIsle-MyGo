package main

import (
	"slices"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

func (p *desktopCompanion) view(c *ui.Context) {
	if p.toolDock {
		p.toolDockView(c)
		return
	}
	view, own := p.current()
	focused := p.surface != nil && p.surface.IsFocused()
	selected := p.choice
	if selected == "" || selected != view.current && !slices.ContainsFunc(view.tabs, func(tab session.WorkspaceSessionTab) bool { return tab.ID == selected }) {
		selected = view.current
	}
	ui.Column(c).Fill().Padding(design.Sp(5)).Gap(design.Sp(3)).Background(c.Theme().Background).Children(func() {
		ui.Text(c, lifecycleText("工作区面板", "Workspace panel")).FontSize(theme.InterfaceSize(18)).FontWeight(600)
		switch {
		case !own:
			ui.Text(c, lifecycleText("工作区已变更。请从托盘重新打开面板。", "The workspace changed. Reopen the panel from the tray.")).FillWidth()
		case !focused:
			ui.Text(c, lifecycleText("聚焦此面板以查看当前工作区的会话标签。", "Focus this panel to view conversation tabs in this workspace.")).FillWidth()
		default:
			ui.Text(c, lifecycleText("选择已打开的会话标签。只有你选择返回时，主窗口才会出现。",
				"Choose an open conversation tab. The main window stays where it is until you return.")).FillWidth().TextColor(c.Theme().TextMuted)
			ui.Scroll(c).FillWidth().MinHeight(0).Grow(1).Children(func() {
				ui.Column(c).FillWidth().Gap(design.Sp(2)).Children(func() {
					row := func(id, title string) {
						label := desktopCompanionTabTitle(title)
						if id == view.current {
							label += lifecycleText("（工作台当前会话）", " (current in workbench)")
						}
						if coss.Button(c, label, coss.ButtonOptions{
							Key: id, Variant: coss.ButtonOutline, Pressed: id == selected,
						}).FillWidth().MinWidth(0).Clicked() {
							p.choice = id
							c.Invalidate()
						}
					}
					if !slices.ContainsFunc(view.tabs, func(tab session.WorkspaceSessionTab) bool { return tab.ID == view.current }) {
						row(view.current, view.title)
					}
					for _, tab := range view.tabs {
						row(tab.ID, tab.Title)
					}
				})
			})
		}
		ui.Row(c).FillWidth().Wrap().Gap(design.Sp(2)).Children(func() {
			if coss.Button(c, lifecycleText("在工作台打开所选标签", "Open selected tab in workbench"), coss.ButtonOptions{
				Key: "open-tab", Disabled: !own || !focused || selected == "",
			}).Clicked() {
				p.surface.Update(func() { p.navigate(selected) })
			}
			if coss.Button(c, lifecycleText("返回工作台", "Return to workbench"), coss.ButtonOptions{
				Key: "return", Variant: coss.ButtonOutline, Disabled: !own || !focused,
			}).Clicked() {
				p.surface.Update(func() { p.navigate("") })
			}
			if coss.Button(c, lifecycleText("关闭面板", "Close panel"), coss.ButtonOptions{
				Key: "close", Variant: coss.ButtonGhost, Disabled: p.surface == nil,
			}).Clicked() {
				p.surface.Update(func() { p.dispose(true) })
			}
		})
	})
}
