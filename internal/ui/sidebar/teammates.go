package sidebar

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

// Teammate is one dshbot roster bot row in the 大肥鱼队友 sidebar section.
// NeedsYou counts that bot's open needs_you captain items; the shell fills
// the rows and hides the section by passing none.
type Teammate struct {
	BotID     string
	SessionID string
	Name      string
	Title     string
	NeedsYou  int
}

func teammateInitial(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "?"
	}
	r, _ := utf8.DecodeRuneInString(name)
	return string(r)
}

// teammatesSectionPtr paints the bot roster rows between the global panels
// and the workspace tree. Rows open the bot's home conversation through the
// shell callback, which also focuses the captain pane on that bot.
func teammatesSectionPtr(c *ui.Context, m *Model, fg, muted ui.Color) {
	if len(m.Teammates) == 0 && m.OnCreateTeammate == nil {
		return
	}
	t := tok(c)
	header := ui.Row(c.Key("teammates-heading-row")).FillWidth().AlignItems(ui.Center).Padding(0, design.Sp(2), design.Sp(1), design.Sp(1))
	header.Children(func() {
		ui.Text(c, sidebarLocaleText("teammates.label")).Key("teammates-heading").
			FontSize(fs(11)).FontWeight(design.WeightSemibold).TextColor(muted).Grow(1).MinWidth(0)
		if m.OnCreateTeammate != nil {
			create := coss.Button(c, "", coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonIconXS,
				Icon:    coss.IconPlus,
				Label:   sidebarLocaleText("teammates.create"),
				Key:     "teammates-create",
			}).BorderWidth(0).TextColor(muted)
			if create.Clicked() {
				m.OnCreateTeammate()
			}
		}
	})
	for i := range m.Teammates {
		tm := m.Teammates[i]
		row := coss.Button(c, "", coss.ButtonOptions{
			Variant: coss.ButtonGhost,
			Size:    coss.ButtonMD,
			Key:     "teammate-" + tm.BotID,
			Content: func() {},
		}).FillWidth().Height(32).Radius(design.RadiusXL).
			BorderWidth(0).Padding(design.Sp(0.75), design.Sp(2), design.Sp(0.75), design.Sp(2)).AlignItems(ui.Center)
		if row.Hovered() || row.FocusVisible() {
			row.Background(sbHoverBg(t))
		} else {
			row.Background(ui.Transparent)
		}
		row.Children(func() {
			ui.Row(c).FillWidth().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				avatarBG := design.BotAvatarColor(tm.Name, fg, muted)
				ui.Box(c).Size(20, 20).Radius(design.RadiusFull).Background(avatarBG).Center().Shrink(0).Children(func() {
					ui.Text(c, teammateInitial(tm.Name)).FontSize(fs(10)).FontWeight(design.WeightSemibold).TextColor(t.PrimaryForeground)
				})
				ui.Text(c, tm.Name).FontSize(fs(13)).FontWeight(design.WeightMedium).
					FixedLineHeight(fs(20)).TextColor(fg).Grow(1).Clip()
				if tm.NeedsYou > 0 {
					coss.Badge(c, fmt.Sprintf("%d", tm.NeedsYou), coss.BadgeOptions{Variant: coss.BadgeDestructive, Size: coss.BadgeSM}).Radius(design.RadiusFull).Shrink(0)
				}
			})
		})
		if m.OnOpenTeammate != nil && row.Clicked() {
			tm := tm
			m.OnOpenTeammate(tm)
		}
	}
}
