package captain

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

// View paints the Captain pane for one frame. The shell owns the State and
// rebuilds the Snapshot every frame; mutations go through the Model callbacks
// and land here again as a new snapshot.
func View(c *ui.Context, m Model) {
	t := design.For(c)
	st := m.State
	if st == nil {
		st = &State{}
	}
	root := ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).FillWidth()
	if (st.OpenUID != "" || st.OpenDispatch != "") && !st.CancelOpen && !st.DiscardOpen {
		if c.Shortcut(0, ui.KeyEscape) {
			st.OpenUID = ""
			st.OpenDispatch = ""
		}
	}
	root.Children(func() {
		headerView(c, m, st, t)
		design.Hairline(c, false, t.Border)
		switch {
		case !m.Snapshot.Loaded:
			ui.Column(c).Grow(1).Padding(design.Sp(4)).Children(func() {
				pagekit.Note(c, coss.AlertWarning, tr("items.notLoaded"), firstNonEmpty(m.Snapshot.LoadError, tr("empty.service")), nil)
			})
		case m.Snapshot.Bot == nil:
			ui.Column(c).Grow(1).Padding(design.Sp(4)).Children(func() {
				pagekit.Muted(c, tr("empty.noBot"))
			})
		case st.OpenDispatch != "" && m.Snapshot.ExecDetail != nil:
			executionDetailView(c, m, st, t)
		case st.OpenUID != "" && m.Snapshot.Detail != nil:
			detailView(c, m, st, t)
		default:
			if st.Tab == "items" {
				itemsTabView(c, m, st, t)
			} else {
				overviewView(c, m, st, t)
			}
		}
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// headerView paints the bot identity row and the overview/items tabs, the
// Wisle BotPanelHeader structure reduced to the in-scope tabs.
func headerView(c *ui.Context, m Model, st *State, t *design.Tokens) {
	ui.Column(c).FillWidth().Padding(design.Sp(3), design.Sp(4), 0, design.Sp(4)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(design.Sp(2.5)).Children(func() {
			bot := m.Snapshot.Bot
			name := tr("pane.title")
			status := ""
			if bot != nil {
				name = bot.Name
				status = bot.Detail
			}
			avatarView(c, name, 36, t)
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				pagekit.Strong(c, name)
				if status != "" {
					pagekit.Caption(c, status)
				}
			})
			if m.OnClose != nil {
				if coss.Button(c, "", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonIconSM, Icon: coss.IconX, Label: tr("detail.back")}).Clicked() {
					m.OnClose()
				}
			}
		})
		if st.OpenUID == "" {
			ui.Row(c).FillWidth().Padding(design.Sp(2), 0, 0, 0).Children(func() {
				tabsView(c, m, st, t)
			})
		}
	})
}

func tabsView(c *ui.Context, m Model, st *State, t *design.Tokens) {
	selected := 0
	if st.Tab == "items" {
		selected = 1
	}
	labels := []string{tr("tab.overview"), tr("tab.items")}
	needs := 0
	for _, it := range m.Snapshot.Items {
		if it.Status == StatusNeedsYou {
			needs++
		}
	}
	if needs > 0 {
		labels[0] = tr("tab.overview") + " " + itoa(needs)
	}
	chosen := selected
	if captainTabs(c, &chosen, labels, t).Changed() {
		if chosen == 1 {
			st.Tab = "items"
		} else {
			st.Tab = ""
		}
		st.CounterFilter = ""
	}
}

// captainTabs renders the two underline tabs sized to their labels. It does
// not use coss.Tabs because that kit component grows every tab equally,
// whose grow distribution squeezes CJK labels below their measured width
// inside fill-width parents and ellipsizes them (工作条目 painted as 工作...).
func captainTabs(c *ui.Context, selected *int, labels []string, t *design.Tokens) ui.Element {
	parts := ui.TabsBase(c, selected, len(labels))
	list := parts.List.Gap(design.Sp(0.5)).AlignItems(ui.Center).PaddingY(design.Sp(1))
	list.Label(tr("pane.title"))
	list.Children(func() {
		for i, l := range labels {
			tab := parts.Tab(i).Height(30).PaddingX(design.Sp(2.5)-1).Gap(design.Sp(1.5)).Radius(design.RadiusMD).
				Border(design.BorderWidth, ui.Transparent).Cursor(ui.CursorPointer).Justify(ui.Center)
			on := i == *selected
			fg := t.MutedForeground
			if tab.Hovered() {
				fg = t.MutedForeground
				tab.Background(t.Accent)
			}
			if on {
				fg = t.Foreground
			}
			tab.Children(func() {
				ui.Text(c, l).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).
					FontWeight(design.WeightMedium).TextColor(fg).SingleLine()
				if on {
					ui.Box(c).Absolute().Left(-1).Right(-1).Bottom(-design.Sp(1) - 2).Height(2).Background(t.Primary)
				}
			})
		}
	})
	return list
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// avatarView is the bot monogram avatar with the roster status dot, standing
// in for Wisle's mascot images until the avatar-image pipeline is wired.
func avatarView(c *ui.Context, name string, size float32, t *design.Tokens) {
	ui.Box(c).Size(size, size).Radius(size / 2).Background(t.Primary).Shrink(0).Center().Children(func() {
		if initial := monogram(name); initial != "" {
			ui.Text(c, initial).FontSize(size * 0.44).FontWeight(design.WeightSemibold).TextColor(t.PrimaryForeground)
		}
	})
}

// writeErrorView paints the inline classified write failure beneath the
// header; item_changed carries the refresh-and-retry explanation.
func writeErrorView(c *ui.Context, m Model) {
	if m.WriteError == "" {
		return
	}
	text := m.WriteError
	if m.RevisionConflict {
		text = text + " " + tr("error.revisionConflict")
	}
	coss.Alert(c, "", text, coss.AlertOptions{Variant: coss.AlertError, Key: "write-error"})
}
