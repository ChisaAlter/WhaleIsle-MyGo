package main

import (
	"slices"

	"github.com/egoist/mygo/ui"
	panel "whaleisle/internal/store/custompanel"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

type toolDockArrangement struct {
	active   bool
	selected string
	failed   bool
}

func (p *desktopCompanion) toolDockArrangementView(c *ui.Context, panels []panel.Instance) {
	if len(panels) == 0 {
		ui.Text(c, i18n.Pick("已没有可排列的面板。", "There are no panels left to arrange.")).FillWidth()
		return
	}
	selected := slices.IndexFunc(panels, func(i panel.Instance) bool { return i.Definition.ID == p.arrange.selected })
	if selected < 0 {
		selected = 0
		p.arrange.selected = panels[0].Definition.ID
	}
	id := p.arrange.selected
	ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		ui.Text(c, i18n.Pick("选中一个面板，再上移或下移。", "Select a panel to move it up or down.")).FillWidth().TextColor(c.Theme().TextMuted)
		ui.Row(c.Key("moves")).FillWidth().Wrap().Gap(design.Sp(2)).Children(func() {
			move := func(label string, step int, disabled bool) {
				if coss.Button(c, label, coss.ButtonOptions{
					Key: step, Variant: coss.ButtonOutline, Disabled: disabled,
				}).Clicked() {
					p.surface.Update(func() { p.moveToolDockPanel(id, step) })
				}
			}
			move(i18n.Pick("上移", "Move up"), -1, selected == 0)
			move(i18n.Pick("下移", "Move down"), 1, selected == len(panels)-1)
		})
		for _, item := range panels {
			d := item.Definition
			if coss.Button(c.Key("rows"), d.Title, coss.ButtonOptions{
				Key: d.ID, Variant: coss.ButtonOutline, Pressed: d.ID == p.arrange.selected,
			}).FillWidth().MinWidth(0).Clicked() {
				p.arrange.selected, p.arrange.failed = d.ID, false
				c.Invalidate()
			}
		}
		if p.arrange.failed {
			ui.Text(c, i18n.Pick("未能保存新的顺序。请重试。", "Couldn't save the new order. Try again.")).FillWidth().TextColor(design.For(c).Destructive)
		}
	})
}

func (p *desktopCompanion) moveToolDockPanel(id string, step int) {
	if p.closed || !p.toolDock || !p.arrange.active || p.arrange.selected != id ||
		p.surface == nil || !p.surface.IsFocused() {
		return
	}
	view, owned := p.current()
	if !owned {
		p.dispose(true)
		return
	}
	if !view.dock.allows(toolDockBotPanels) || view.dock.movePanel == nil {
		return
	}
	p.arrange.failed = view.dock.movePanel(id, step) != nil
}
