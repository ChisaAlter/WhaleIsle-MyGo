package im

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
)

func channelRailLogo(c *ui.Context, id string) {
	background, ink, size := c.Theme().Surface, design.TW.White, float32(21)
	border := false
	switch id {
	case "weixin":
		background, size = design.TW.Emerald500, 19
	case "feishu":
		border, size = true, 28
	case "dingtalk":
		background, size = design.TW.Blue500, 24
	case "qq":
		background = design.TW.Blue500
	case "wecom":
		border, size = true, 22
	case "telegram":
		background = design.TW.Sky500
	case "discord":
		background = design.TW.Indigo500
	case "slack":
		background = design.TW.Fuchsia950
	case "whatsapp":
		background = design.TW.Green500
	case "office":
		background, size = c.Theme().Accent, 23
	}
	box := ui.Box(c).Size(30, 30).Shrink(0).Radius(design.RadiusMD).Background(background).Center()
	if border {
		box.Border(1, c.Theme().Border)
	}
	box.Children(func() { ui.Icon(c, channelLogos[id]).Size(size, size).TextColor(ink) })
}
