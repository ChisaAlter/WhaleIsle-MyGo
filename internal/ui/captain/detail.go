package captain

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

// detailView is the item detail replacing the list inside the pane, the
// prototype's BotItemDetailView: identity row, owner actions, the ask card,
// content sections, timeline and the comment box.
func detailView(c *ui.Context, m Model, st *State, t *design.Tokens) {
	d := m.Snapshot.Detail
	it := d.Item
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Row(c).FillWidth().Padding(design.Sp(2), design.Sp(3), design.Sp(1), design.Sp(3)).AlignItems(ui.Center).Children(func() {
			if coss.Button(c, tr("detail.back"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM, Icon: coss.IconArrowLeft}).Clicked() {
				st.OpenUID = ""
			}
		})
		design.Hairline(c, false, t.Border)
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(design.Sp(2), design.Sp(3), design.Sp(8), design.Sp(3)).Gap(design.Sp(3)).Children(func() {
				writeErrorView(c, m)
				ui.Row(c).FillWidth().Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
					pagekit.Caption(c, "#"+itoa(it.Number))
					statusBadge(c, it.Status, t)
					assignee := tr("detail.assignee.bot")
					if it.AssigneeKind == "owner" {
						assignee = tr("detail.assignee.owner")
					}
					pagekit.Caption(c, assignee)
				})
				ui.Text(c, it.Title).FontSize(design.TextBase.Size).FixedLineHeight(design.TextBase.LineHeight).FontWeight(design.WeightSemibold).TextColor(t.Foreground)
				if openItem(it) {
					if isPlanApprovalItem(&it) {
						planActionRow(c, m, st, &it, t)
					} else {
						actionRow(c, m, st, &it, t)
					}
				}
				if it.Status == StatusWaiting && (it.WaitNote != "" || it.WaitUntil > 0) {
					waitBanner(c, &it, t)
				}
				if it.Ask != nil && it.Ask.Prompt != "" && it.Status == StatusNeedsYou {
					askCard(c, m, &it, t)
				}
				if it.Description != "" {
					sectionView(c, tr("section.description"), t, func() {
						pagekit.Body(c, it.Description)
					})
				}
				if it.DoneMeans != "" {
					sectionView(c, tr("section.doneMeans"), t, func() {
						pagekit.Body(c, it.DoneMeans)
					})
				}
				if len(it.Prerequisites) > 0 {
					sectionView(c, tr("section.prerequisites")+" "+itoa(len(it.Prerequisites)), t, func() {
						for _, ref := range it.OpenPrerequisites {
							ui.Row(c).FillWidth().Radius(design.RadiusMD).Border(design.BorderWidth, t.Border).
								Padding(design.Sp(1.5), design.Sp(2)).Children(func() {
								pagekit.Body(c, ref)
							})
						}
						if len(it.OpenPrerequisites) == 0 {
							pagekit.Caption(c, itoa(len(it.Prerequisites)))
						}
					})
				}
				if len(it.Links) > 0 {
					sectionView(c, tr("section.links")+" "+itoa(len(it.Links)), t, func() {
						for _, link := range it.Links {
							if link.Kind == "dispatch" {
								// Dispatch links navigate to the execution detail.
								row := ui.ButtonBase(c).FillWidth().Radius(design.RadiusMD).Border(design.BorderWidth, t.Border).
									Padding(design.Sp(1.5), design.Sp(2)).Gap(design.Sp(2)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(link.Ref)
								ref := link.Ref
								if row.Clicked() {
									st.OpenDispatch = ref
									st.OpenUID = ""
								}
								row.Children(func() {
									ui.Text(c, link.Ref).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).TextColor(t.Primary).Grow(1).NoWrap().Ellipsis("…")
									pagekit.Caption(c, link.Kind)
								})
								continue
							}
							ui.Row(c).FillWidth().Radius(design.RadiusMD).Border(design.BorderWidth, t.Border).
								Padding(design.Sp(1.5), design.Sp(2)).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
								ui.Text(c, link.Ref).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).TextColor(t.Foreground).Grow(1).NoWrap().Ellipsis("…")
								pagekit.Caption(c, link.Kind)
							})
						}
					})
				}
				timelineView(c, m, d, t)
				commentBox(c, m, &it, st, t)
			})
		})
	})
	cancelDialog(c, m, st, &it, t)
	rejectDialog(c, m, st, &it, t)
}

// isPlanApprovalItem reports whether the open item is a room-plan approval
// item (Captain Phase 5): a plan link without a step suffix, owner assignee,
// still awaiting the decision. The 批准计划/驳回 buttons replace the generic
// accept flow for these — accepting the item directly would close the
// question without starting execution.
func isPlanApprovalItem(it *Item) bool {
	if it.AssigneeKind != "owner" || it.Status != StatusNeedsYou {
		return false
	}
	for _, link := range it.Links {
		if link.Kind == "plan" && !strings.Contains(strings.TrimPrefix(link.Ref, "plan:"), "/") {
			return true
		}
	}
	return false
}

// planActionRow paints the plan-gate owner actions: 批准计划 (primary) and
// 驳回 (reason dialog), replacing the generic actions on approval items.
func planActionRow(c *ui.Context, m Model, st *State, it *Item, t *design.Tokens) {
	ui.Row(c).FillWidth().Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
		if coss.Button(c, tr("plan.approve"), coss.ButtonOptions{
			Variant: coss.ButtonDefault, Size: coss.ButtonSM, Icon: coss.IconCheck,
			Disabled: m.WriteBusy, Loading: m.WriteBusy,
		}).Clicked() && m.OnPlanApprove != nil {
			m.OnPlanApprove(it.UID)
		}
		if coss.Button(c, tr("plan.reject"), coss.ButtonOptions{
			Variant: coss.ButtonDestructiveOutline, Size: coss.ButtonSM, Icon: coss.IconX, Disabled: m.WriteBusy,
		}).Clicked() {
			st.RejectOpen = true
			st.RejectReason = ""
		}
	})
}

// rejectDialog mirrors cancelDialog: a reason is required so the room agent
// can revise against it on the next submission.
func rejectDialog(c *ui.Context, m Model, st *State, it *Item, t *design.Tokens) {
	if !st.RejectOpen {
		return
	}
	open := true
	coss.AlertDialog(c, &open, coss.DialogOptions{
		Title:       tr("plan.rejectTitle"),
		Description: tr("plan.rejectDescription"),
		MaxWidth:    440,
		Footer: func() {
			if coss.Button(c, tr("cancel.back"), coss.ButtonOptions{Variant: coss.ButtonOutline}).Clicked() {
				open = false
			}
			disabled := st.RejectReason == "" || m.WriteBusy
			if coss.Button(c, tr("plan.rejectConfirm"), coss.ButtonOptions{
				Variant: coss.ButtonDestructive, Disabled: disabled, Loading: m.WriteBusy,
			}).Clicked() && m.OnPlanReject != nil {
				m.OnPlanReject(it.UID, st.RejectReason)
				open = false
			}
		},
	}, func() {
		coss.Textarea(c, &st.RejectReason, coss.TextareaOptions{Placeholder: tr("plan.rejectPlaceholder")})
	})
	if !open {
		st.RejectOpen = false
		st.RejectReason = ""
	}
}

// actionRow paints the owner actions: 验收通过 (primary, disabled with the
// blocking reason), 延后 with presets, 改派 with the other bots, 取消工作项.
func actionRow(c *ui.Context, m Model, st *State, it *Item, t *design.Tokens) {
	blocked := acceptBlockText(*it, m.Now)
	ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		ui.Row(c).FillWidth().Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
			if coss.Button(c, tr("action.accept"), coss.ButtonOptions{
				Variant: coss.ButtonDefault, Size: coss.ButtonSM, Icon: coss.IconCheck,
				Disabled: blocked != "" || m.WriteBusy, Loading: m.WriteBusy,
			}).Clicked() && m.OnAccept != nil {
				m.OnAccept(it.UID, it.Revision)
			}
			snoozeMenu(c, m, st, it)
			reassignMenu(c, m, st, it)
			if coss.Button(c, tr("action.cancel"), coss.ButtonOptions{
				Variant: coss.ButtonDestructiveOutline, Size: coss.ButtonSM, Icon: coss.IconX, Disabled: m.WriteBusy,
			}).Clicked() {
				st.CancelOpen = true
				st.CancelReason = ""
			}
		})
		if blocked != "" {
			ui.Text(c, blocked).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(t.WarningForeground)
		}
	})
}

// snoozeMenu offers the prototype's three presets computed off the frame's
// injected Now.
func snoozeMenu(c *ui.Context, m Model, st *State, it *Item) {
	trigger := coss.Button(c, tr("action.snooze"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Icon: coss.IconClock, Disabled: m.WriteBusy})
	presets := snoozePresets(m.Now)
	items := make([]coss.MenuItem, 0, len(presets))
	for _, p := range presets {
		items = append(items, coss.MenuItem{ID: p.id, Label: p.label})
	}
	if chosen := coss.Menu(c, trigger, &st.SnoozeMenu, items, coss.MenuOptions{Label: tr("action.snooze")}); chosen != "" && m.OnSnooze != nil {
		for _, p := range presets {
			if p.id == chosen {
				m.OnSnooze(it.UID, it.Revision, p.until)
			}
		}
	}
}

type snoozePreset struct {
	id    string
	label string
	until int64
}

// snoozePresets are today 18:00 / tomorrow 09:00 / next Monday 09:00 local,
// rolling forward when today's preset already passed.
func snoozePresets(now int64) []snoozePreset {
	base := time.UnixMilli(now).Local()
	at := func(day time.Time, hour int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, day.Location())
	}
	today := at(base, 18)
	if !today.After(base) {
		today = today.Add(24 * time.Hour)
	}
	tomorrow := at(base.Add(24*time.Hour), 9)
	monday := at(base, 9)
	for monday.Weekday() != time.Monday || !monday.After(base) {
		monday = monday.Add(24 * time.Hour)
	}
	return []snoozePreset{
		{"today", tr("snooze.today"), today.UnixMilli()},
		{"tomorrow", tr("snooze.tomorrow"), tomorrow.UnixMilli()},
		{"monday", tr("snooze.monday"), monday.UnixMilli()},
	}
}

// reassignMenu lists the roster's other bots.
func reassignMenu(c *ui.Context, m Model, st *State, it *Item) {
	trigger := coss.Button(c, tr("action.reassign"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Disabled: m.WriteBusy})
	var items []coss.MenuItem
	for _, bot := range m.Snapshot.Bots {
		if m.Snapshot.Bot != nil && bot.ID == m.Snapshot.Bot.ID {
			continue
		}
		items = append(items, coss.MenuItem{ID: bot.ID, Label: bot.Name})
	}
	if len(items) == 0 {
		items = append(items, coss.MenuItem{ID: "", Label: tr("empty.noBot"), Disabled: true})
	}
	if chosen := coss.MenuLazy(c, trigger, &st.ReassignMenu, func() []coss.MenuItem { return items }, coss.MenuOptions{Label: tr("action.reassign")}); chosen != "" && m.OnReassign != nil {
		m.OnReassign(it.UID, it.Revision, chosen)
	}
}

// waitBanner is the prototype's 等待事项 card.
func waitBanner(c *ui.Context, it *Item, t *design.Tokens) {
	border, bg := t.Warning.Alpha(0.4), t.Warning.Alpha(0.06)
	ui.Column(c).FillWidth().Radius(design.RadiusLG).Border(design.BorderWidth, border).Background(bg).
		Padding(design.Sp(2), design.Sp(2.5)).Gap(design.Sp(0.5)).Children(func() {
		if it.WaitNote != "" {
			ui.Row(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
				pagekit.Caption(c, tr("wait.note")+": "+it.WaitNote)
			})
		}
		if it.WaitUntil > 0 {
			pagekit.Caption(c, tr("wait.followUp", "{time}", clockTime(it.WaitUntil)))
		}
	})
}

// askCard repeats the decision question inside the detail view.
func askCard(c *ui.Context, m Model, it *Item, t *design.Tokens) {
	border, bg := t.Warning.Alpha(0.4), t.Warning.Alpha(0.06)
	ui.Column(c).FillWidth().Radius(design.RadiusXL).Border(design.BorderWidth, border).Background(bg).
		Padding(design.Sp(2.5), design.Sp(3)).Gap(design.Sp(2)).Children(func() {
		ui.Text(c, tr("question.title")).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).FontWeight(design.WeightSemibold).TextColor(t.Foreground)
		pagekit.Body(c, it.Ask.Prompt)
		for _, opt := range it.Ask.Options {
			askOptionRow(c, m, it, opt, t)
		}
	})
}

func sectionView(c *ui.Context, title string, t *design.Tokens, body func()) {
	ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		pagekit.Caption(c, title)
		ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(body)
	})
}

// timelineView renders the item's events oldest-first.
func timelineView(c *ui.Context, m Model, d *Detail, t *design.Tokens) {
	sectionView(c, tr("section.timeline"), t, func() {
		for _, ev := range d.Events {
			actor := tr("timeline.bot")
			if ev.Actor == "owner" {
				actor = tr("timeline.owner")
			}
			ui.Column(c).FillWidth().BorderWidth(0, 0, 0, design.BorderWidth).BorderColor(t.Border).
				Padding(design.Sp(1.5), 0, design.Sp(1.5), design.Sp(2)).Gap(design.Sp(0.25)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, actor).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).FontWeight(design.WeightSemibold).TextColor(t.Foreground).Grow(1)
					pagekit.Caption(c, relTime(m.Now, ev.At))
				})
				if ev.Text != "" {
					pagekit.Caption(c, ev.Text)
				}
			})
		}
	})
}

// commentBox is the owner comment composer; posting resolves a needs_you
// question through the service's owner-comment rule.
func commentBox(c *ui.Context, m Model, it *Item, st *State, t *design.Tokens) {
	if !openItem(*it) {
		return
	}
	sectionView(c, tr("section.comment"), t, func() {
		ui.Column(c).FillWidth().Radius(design.RadiusLG).Border(design.BorderWidth, t.Input).Background(t.Card).
			Padding(design.Sp(2)).Gap(design.Sp(2)).Children(func() {
			coss.Textarea(c, &st.CommentDraft, coss.TextareaOptions{Placeholder: tr("comment.placeholder")})
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				disabled := st.CommentDraft == "" || m.WriteBusy
				if coss.Button(c, tr("action.send"), coss.ButtonOptions{
					Variant: coss.ButtonDefault, Size: coss.ButtonSM, Disabled: disabled, Loading: m.WriteBusy,
				}).Clicked() && m.OnComment != nil {
					m.OnComment(it.UID, it.Revision, st.CommentDraft)
					st.CommentDraft = ""
				}
			})
		})
	})
}

// cancelDialog is the reason-required destructive cancellation.
func cancelDialog(c *ui.Context, m Model, st *State, it *Item, t *design.Tokens) {
	if !st.CancelOpen {
		return
	}
	open := true
	coss.AlertDialog(c, &open, coss.DialogOptions{
		Title:       tr("cancel.title"),
		Description: tr("cancel.description"),
		MaxWidth:    440,
		Footer: func() {
			if coss.Button(c, tr("cancel.back"), coss.ButtonOptions{Variant: coss.ButtonOutline}).Clicked() {
				open = false
			}
			disabled := st.CancelReason == "" || m.WriteBusy
			if coss.Button(c, tr("cancel.confirm"), coss.ButtonOptions{
				Variant: coss.ButtonDestructive, Disabled: disabled, Loading: m.WriteBusy,
			}).Clicked() && m.OnCancel != nil {
				m.OnCancel(it.UID, it.Revision, st.CancelReason)
				open = false
			}
		},
	}, func() {
		coss.Textarea(c, &st.CancelReason, coss.TextareaOptions{Placeholder: tr("cancel.reasonPlaceholder")})
	})
	if !open {
		st.CancelOpen = false
		st.CancelReason = ""
	}
}
