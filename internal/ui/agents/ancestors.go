package agents

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

func paintAgentAncestors(c *ui.Context, ancestors []session.AgentNavigationAncestor, jump func(int)) {
	if len(ancestors) == 0 {
		return
	}
	ui.Row(c).FillWidth().Wrap().Padding(design.Sp(1), design.Sp(3)).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
		for _, ancestor := range ancestors {
			label := ancestor.Title
			if label == "" {
				label = ancestor.SessionID
			}
			if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Label(agentText("上级智能体 ", "Agent ancestor ")+ancestor.SessionID).Tooltip(ancestor.SessionID).Clicked() && jump != nil {
				jump(ancestor.Depth)
			}
			ui.Text(c, "›").FontSize(theme.InterfaceSize(11)).TextColor(c.Theme().TextMuted)
		}
	})
}
