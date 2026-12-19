package captain

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

// overviewView is the 概览 tab: status card, the three counters, decision
// cards for needs_you items, then the grouped item lists of the prototype.
func overviewView(c *ui.Context, m Model, st *State, t *design.Tokens) {
	items := m.Snapshot.Items
	needs := filterStatus(items, StatusNeedsYou)
	working := filterStatus(items, StatusWorking)
	waiting := filterStatus(items, StatusWaiting)
	planned := filterStatus(items, StatusPlanned)
	done := filterStatus(items, StatusDone)
	canceled := filterStatus(items, StatusCanceled)

	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(design.Sp(2), design.Sp(3), design.Sp(6), design.Sp(3)).Gap(design.Sp(3)).Children(func() {
			writeErrorView(c, m)
			statusCard(c, m, needs, t)
			countersRow(c, m, st, items, t)
			workersSection(c, m, st, t)
			decisionsSection(c, m, t)
			if st.CounterFilter == "" || st.CounterFilter == "needs" {
				for i := range needs {
					decisionCard(c, m, st, &needs[i], t)
				}
			}
			pagekit.Caption(c, tr("items.title")+" "+itoa(len(items)))
			if len(items) == 0 {
				pagekit.Muted(c, tr("items.empty"))
			}
			// The counter filter narrows the visible groups to the counter's
			// meaning; 推进中 covers everything still open.
			show := func(group string) bool {
				switch st.CounterFilter {
				case "":
					return true
				case "active":
					return group == "active" || group == "planned"
				case "auto":
					return group == "done"
				case "needs":
					return group == "needs"
				}
				return true
			}
			if show("active") {
				groupView(c, m, st, "active", tr("group.active"), append(append([]Item{}, working...), waiting...), false, t)
			}
			if show("planned") {
				groupView(c, m, st, "planned", tr("group.planned"), planned, false, t)
			}
			if show("done") {
				groupView(c, m, st, "done", tr("group.done"), done, true, t)
			}
			if st.CounterFilter == "" {
				groupView(c, m, st, "canceled", tr("group.canceled"), canceled, true, t)
			}
		})
	})
}

func filterStatus(items []Item, status string) []Item {
	var out []Item
	for _, it := range items {
		if it.Status == status {
			out = append(out, it)
		}
	}
	return out
}

// statusCard is the overview's top card: 当前一切顺利 vs 有 N 项需要你拍板.
func statusCard(c *ui.Context, m Model, needs []Item, t *design.Tokens) {
	warn := len(needs) > 0
	border, bg, fg := t.Border, t.Card, t.Foreground
	title, note := tr("overview.allFine"), tr("overview.allFineNote")
	if warn {
		border, bg, fg = t.Warning.Alpha(0.4), t.Warning.Alpha(0.06), t.WarningForeground
		title = tr("overview.needsYou", "{count}", itoa(len(needs)))
		note = tr("overview.needsYouNote")
	}
	ui.Row(c).FillWidth().Radius(design.RadiusXL).Border(design.BorderWidth, border).Background(bg).
		Padding(design.Sp(3), design.Sp(3.5)).Gap(design.Sp(2.5)).AlignItems(ui.Center).Children(func() {
		if m.Snapshot.Bot != nil {
			avatarView(c, m.Snapshot.Bot.Name, 28, t)
		}
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, title).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).FontWeight(design.WeightSemibold).TextColor(fg)
			pagekit.Caption(c, note)
		})
	})
}

// countersRow paints 推进中 / 自动搞定 / 唯独这些需拍板; clicking a counter
// filters the groups below, clicking again clears. 自动搞定 counts items
// closed as done in the last 24 hours (the decided stand-in for Wisle's
// closed-without-owner-edits signal).
func countersRow(c *ui.Context, m Model, st *State, items []Item, t *design.Tokens) {
	active, auto, needs := 0, 0, 0
	// 推进中 counts the working items PLUS the active executions: both are
	// work currently in motion for this bot (the phase-3b counter rule).
	for _, x := range m.Snapshot.Executions {
		if x.Active() {
			active++
		}
	}
	for _, it := range items {
		if openItem(it) {
			active++
		}
		if it.Status == StatusDone && it.ClosedAt > 0 && m.Now-it.ClosedAt < 24*60*60*1000 {
			auto++
		}
		if it.Status == StatusNeedsYou {
			needs++
		}
	}
	ui.Row(c).FillWidth().Gap(design.Sp(2)).Children(func() {
		counterCell(c, st, "active", tr("counter.active"), active, t)
		counterCell(c, st, "auto", tr("counter.auto"), auto, t)
		counterCell(c, st, "needs", tr("counter.needs"), needs, t)
	})
}

func counterCell(c *ui.Context, st *State, id, label string, count int, t *design.Tokens) {
	selected := st.CounterFilter == id
	border := t.Border
	if selected {
		border = t.Primary
	}
	cell := ui.ButtonBase(c).Grow(1).Radius(design.RadiusLG).Border(design.BorderWidth, border).Background(t.Card).
		Padding(design.Sp(2), design.Sp(2.5)).Cursor(ui.CursorPointer).Label(label)
	if cell.Clicked() {
		if selected {
			st.CounterFilter = ""
		} else {
			st.CounterFilter = id
		}
	}
	cell.Children(func() {
		ui.Column(c).AlignItems(ui.Start).Children(func() {
			pagekit.Caption(c, label)
			ui.Text(c, itoa(count)).FontSize(design.TextLG.Size).FixedLineHeight(design.TextLG.LineHeight).FontWeight(design.WeightSemibold).TextColor(t.Foreground)
		})
	})
}

// groupView is one collapsible status group of item rows.
func groupView(c *ui.Context, m Model, st *State, id, label string, items []Item, collapsedDefault bool, t *design.Tokens) {
	if len(items) == 0 {
		return
	}
	if st.Collapsed == nil {
		st.Collapsed = map[string]bool{}
	}
	collapsed, seen := st.Collapsed[id]
	if !seen {
		collapsed = collapsedDefault
	}
	ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		header := ui.ButtonBase(c).FillWidth().AlignItems(ui.Center).Gap(design.Sp(1.5)).Cursor(ui.CursorPointer).
			Padding(design.Sp(1), design.Sp(1)).Radius(design.RadiusMD).Label(label)
		if header.Clicked() {
			st.Collapsed[id] = !collapsed
		}
		header.Children(func() {
			ic := coss.IconChevronDown
			if collapsed {
				ic = coss.IconChevronRight
			}
			iconPaint(c, ic, design.IconXS, t.MutedForeground)
			pagekit.Caption(c, label+" "+itoa(len(items)))
		})
		if collapsed {
			return
		}
		for i := range items {
			itemRow(c, st, &items[i], m.Now, t)
		}
	})
}

// itemRow is the digest row of one item in a group or the items tab.
func itemRow(c *ui.Context, st *State, it *Item, now int64, t *design.Tokens) {
	row := ui.ButtonBase(c).FillWidth().AlignItems(ui.Start).Gap(design.Sp(2)).Cursor(ui.CursorPointer).
		Padding(design.Sp(2), design.Sp(2.5)).Radius(design.RadiusLG).Label(it.Title)
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(design.Sp(0.25)).Children(func() {
			ui.Row(c).FillWidth().Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				pagekit.Caption(c, "#"+itoa(it.Number))
				ui.Text(c, it.Title).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).FontWeight(design.WeightMedium).TextColor(t.Foreground).Grow(1).NoWrap().Ellipsis("…")
				statusBadge(c, it.Status, t)
			})
			ui.Row(c).FillWidth().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				if len(it.OpenPrerequisites) > 0 {
					pagekit.Caption(c, tr("prereq.open", "{count}", itoa(len(it.OpenPrerequisites))))
				}
				if it.Status == StatusWaiting && it.WaitUntil > 0 {
					pagekit.Caption(c, tr("wait.followUp", "{time}", clockTime(it.WaitUntil)))
				}
				ui.Box(c).Grow(1)
				pagekit.Caption(c, relTime(now, it.UpdatedAt))
			})
		})
	})
	if row.Clicked() {
		st.OpenUID = it.UID
	}
}

func statusBadge(c *ui.Context, status string, t *design.Tokens) {
	fg := statusColor(t, status)
	ui.Box(c).Radius(design.RadiusSM).Background(fg.Alpha(0.1)).Padding(design.Sp(0.25), design.Sp(1.5)).Shrink(0).Children(func() {
		ui.Text(c, statusLabel(status)).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(fg)
	})
}

// decisionCard is the needs_you card with the ask question and its options,
// the prototype's amber decision card.
func decisionCard(c *ui.Context, m Model, st *State, it *Item, t *design.Tokens) {
	border, bg := t.Warning.Alpha(0.4), t.Warning.Alpha(0.06)
	ui.Column(c).FillWidth().Radius(design.RadiusXL).Border(design.BorderWidth, border).Background(bg).
		Padding(design.Sp(2.5), design.Sp(3)).Gap(design.Sp(2)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(design.Sp(2)).Children(func() {
			ui.Text(c, it.Title).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).FontWeight(design.WeightSemibold).TextColor(t.Foreground).Grow(1)
			if coss.Button(c, tr("tab.items"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
				st.OpenUID = it.UID
			}
		})
		if it.Ask != nil && it.Ask.Prompt != "" {
			pagekit.Body(c, it.Ask.Prompt)
			for _, opt := range it.Ask.Options {
				askOptionRow(c, m, it, opt, t)
			}
		}
	})
}

// askOptionRow posts the owner's decision as a comment when clicked; the
// service's needs_you rule resolves the question with any owner comment.
func askOptionRow(c *ui.Context, m Model, it *Item, opt AskOption, t *design.Tokens) {
	row := ui.ButtonBase(c).FillWidth().AlignItems(ui.Start).Gap(design.Sp(2)).Cursor(ui.CursorPointer).
		Radius(design.RadiusLG).Border(design.BorderWidth, t.Border).Background(t.Card).
		Padding(design.Sp(2), design.Sp(2.5)).Label(opt.Label).Disabled(m.WriteBusy)
	if row.Clicked() && m.OnComment != nil {
		m.OnComment(it.UID, it.Revision, opt.Label)
	}
	row.Children(func() {
		iconPaint(c, coss.IconCircleDot, design.IconSM, t.MutedForeground)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, opt.Label).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).FontWeight(design.WeightMedium).TextColor(t.Foreground)
			if opt.Detail != "" {
				pagekit.Caption(c, opt.Detail)
			}
		})
	})
}

// iconPaint renders one coss glyph through mygo's vector icon element.
func iconPaint(c *ui.Context, ic coss.Icon, size float32, col ui.Color) ui.Element {
	return ui.Icon(c, ic.SVG()).Size(size, size).TextColor(col).Shrink(0)
}

// decisionLabel renders the ledger decision word through the catalog,
// falling back to the raw vocabulary for worker phases without a zh row
// (error/expired settlement variants).
func decisionLabel(word string) string {
	out := tr("decision." + word)
	// Missing catalog rows resolve to the full namespaced key.
	if strings.HasPrefix(out, "captain.") {
		return word
	}
	return out
}

// decisionsSection is the overview's 决策记录 block: the bot's latest ledger
// rows as compact read-only lines. Owner rows name 你 as the actor; worker
// rows keep the worker's phase vocabulary in the evidence.
func decisionsSection(c *ui.Context, m Model, t *design.Tokens) {
	rows := m.Snapshot.Decisions
	if len(rows) == 0 {
		return
	}
	ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		pagekit.Caption(c, tr("decisions.section")+" "+itoa(len(rows)))
		for i := range rows {
			row := rows[i]
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
				actor := row.Actor
				if actor == "owner" {
					actor = tr("decision.actor.owner")
				}
				headline := actor + " · " + decisionLabel(row.Decision)
				if row.ItemNumber > 0 {
					headline += " #" + itoa(row.ItemNumber)
				}
				ui.Text(c, headline).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).FontWeight(design.WeightMedium).TextColor(t.Foreground).Shrink(0)
				summary := row.Notes
				if summary == "" {
					summary = row.Evidence
				}
				if summary != "" {
					ui.Text(c, summary).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(t.MutedForeground).Grow(1).MinWidth(0).NoWrap().Ellipsis("…")
				} else {
					ui.Column(c).Grow(1).MinWidth(0)
				}
				if when := relTime(m.Now, row.At); when != "" {
					ui.Text(c, when).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(t.MutedForeground).Shrink(0)
				}
			})
		}
	})
}
