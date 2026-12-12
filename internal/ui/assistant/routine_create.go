package assistant

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/pluginrpc"
	assiststore "whaleisle/internal/store/assistant"
	dshbotstore "whaleisle/internal/store/dshbot"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

type RoutineCreateModel struct {
	State                                                                   dshbotstore.RoutineCreateSnapshot
	HostLabel, BotName                                                      string
	Routines                                                                []pluginrpc.DshbotRoutine
	OnAcknowledgeWatch                                                      func(bool)
	OnStart, OnReview, OnConfirm, OnDismiss, OnDiscard, OnRebase, OnRefresh func()
	OnChange                                                                func(field, value string)
	OnAdopt                                                                 func(id string)
}

func routineCreateImpact(enabled bool) string {
	if enabled {
		return i18n.T(i18n.KeyW4AssistantCreatesAndEnablesTheRoutineTheHostCom)
	}
	return i18n.T(i18n.KeyW4AssistantCreatesTheRoutineInAPausedStateAutoma)
}
func routineCreateBlock(c *ui.Context, m Model, fg, muted, field, border, accent ui.Color) {
	w := m.RoutineCreate
	s := w.State
	if assiststore.NormalizeMode(m.Mode) != assiststore.ModeDshbot || w.OnStart == nil {
		return
	}
	blocked := m.Busy || m.PluginRPCBusy || s.Busy || !m.HarnessReady || !m.DshbotEnabled
	card := ui.Column(c.Key("routine-create")).Border(.5, border).Radius(design.Sp(3)).Padding(design.Sp(3), design.Sp(4)).Gap(design.Sp(2))
	chrome.GlassSurface(card, field, chrome.MaterialPanel, 12)
	card.Children(func() {
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantCreateBotRoutine)).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600).TextColor(fg)
		if s.Error != nil {
			ui.Text(c, s.Error.SentenceText()).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent).Selectable()
		}
		widgets.AckLine(c, "routine_create:45", s.Notice)
		if s.Draft == nil {
			if aPrimary(c, i18n.T(i18n.KeyMiscAssistantNewRoutine), blocked || !s.Loaded || s.Scope.BotID == "").Clicked() {
				w.OnStart()
			}
			if !s.Loaded {
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantRefreshTheRoutineCatalogFirstEmpty)).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			}
			return
		}
		d := *s.Draft
		disabled := blocked || s.Uncertain || s.Review != nil
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantSaveScheduleContextSilentRepliesAnd)).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
		frequency := d.Frequency
		if frequency == "" {
			frequency = "daily"
		}
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantFrequency)+routineCreateFrequencyLabel(frequency)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg)
		for _, choices := range [][]string{{"once", "hourly", "daily"}, {"weekdays", "weekly", "monthly"}, {"interval", "advanced"}} {
			choices := choices
			ui.Row(c).Gap(design.Sp(2)).Children(func() {
				for _, choice := range choices {
					choice := choice
					if aChoice(c, routineCreateFrequencyLabel(choice), frequency == choice, disabled || frequency == choice).Clicked() && w.OnChange != nil {
						w.OnChange("frequency", choice)
					}
				}
			})
		}
		ui.Text(c, routineCreateTimingHint(frequency)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		ui.Text(c, fmt.Sprintf(whaleSectionCopy("Host：%s\nBot：%s (%s) · revision %d", "Host: %s\nBot: %s (%s) · revision %d"), w.HostLabel, w.BotName, s.Scope.BotID, d.Revision)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
		fields := []struct{ id, label, value string }{{"name", i18n.T(i18n.KeyMiscAssistantNewRoutineName), d.Name}}
		switch frequency {
		case "hourly":
			// Original hourly is exactly every 1h and has no clock-time fields.
		case "advanced":
			fields = append(fields, struct{ id, label, value string }{"cron", i18n.T(i18n.KeyMiscAssistantMinuteHourDayMonthWeekday), d.Cron})
		case "once":
			fields = append(fields, struct{ id, label, value string }{"onceDelay", i18n.T(i18n.KeyMiscAssistantDelayLabel), d.OnceDelay})
		case "interval":
			fields = append(fields, struct{ id, label, value string }{"intervalAmount", i18n.T(i18n.KeyMiscAssistantIntervalAmountPositiveInteger), d.IntervalAmount})
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantIntervalUnit)+d.IntervalUnit).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			ui.Row(c).Gap(design.Sp(2)).Children(func() {
				for _, choice := range []struct{ id, label string }{{"m", i18n.T(i18n.KeyMiscAssistantMinutes)}, {"h", i18n.T(i18n.KeyMiscAssistantHours)}, {"d", i18n.T(i18n.KeyMiscAssistantDays)}} {
					choice := choice
					if aChoice(c, choice.label, d.IntervalUnit == choice.id, disabled || d.IntervalUnit == choice.id).Clicked() && w.OnChange != nil {
						w.OnChange("intervalUnit", choice.id)
					}
				}
			})
		default:
			fields = append(fields, struct{ id, label, value string }{"hour", i18n.T(i18n.KeyMiscAssistantHour0023), d.Hour}, struct{ id, label, value string }{"minute", i18n.T(i18n.KeyMiscAssistantMinute0059), d.Minute})
		}
		if frequency == "weekly" {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantWeekday)+d.Weekday+i18n.T(i18n.KeyMiscAssistantSunday)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			for _, choices := range [][]struct{ id, label string }{{{"0", i18n.T(i18n.KeyMiscAssistantSun)}, {"1", i18n.T(i18n.KeyMiscAssistantMon)}, {"2", i18n.T(i18n.KeyMiscAssistantTue)}, {"3", i18n.T(i18n.KeyMiscAssistantWed)}}, {{"4", i18n.T(i18n.KeyMiscAssistantThu)}, {"5", i18n.T(i18n.KeyMiscAssistantFri)}, {"6", i18n.T(i18n.KeyMiscAssistantSat)}}} {
				choices := choices
				ui.Row(c).Gap(design.Sp(2)).Children(func() {
					for _, choice := range choices {
						choice := choice
						if aChoice(c, choice.label, d.Weekday == choice.id, disabled || d.Weekday == choice.id).Clicked() && w.OnChange != nil {
							w.OnChange("weekday", choice.id)
						}
					}
				})
			}
		}
		if frequency == "monthly" {
			fields = append(fields, struct{ id, label, value string }{"monthDay", i18n.T(i18n.KeyMiscAssistantDayOfMonth131), d.MonthDay})
		}
		fields = append(fields, struct{ id, label, value string }{"timezone", i18n.T(i18n.KeyMiscAssistantTimezoneLabel), d.Timezone}, struct{ id, label, value string }{"maxRuns", i18n.T(i18n.KeyMiscAssistantMaxRuns0Unlimited), d.MaxRuns})
		for _, f := range fields {
			f := f
			value := f.value
			aInput(c.Key("create-"+f.id), &value, coss.InputOptions{Label: f.label, Disabled: disabled}).OnChange(func() {
				if w.OnChange != nil {
					w.OnChange(f.id, value)
				}
			})
		}
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantSpecifyTheIntendedIanaTimezone)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		prompt := d.Prompt
		aTextarea(c.Key("create-prompt"), &prompt, coss.TextareaOptions{Label: i18n.T(i18n.KeyMiscAssistantNewRoutinePrompt), MaxLines: 10, Disabled: disabled}).OnChange(func() {
			if w.OnChange != nil {
				w.OnChange("prompt", prompt)
			}
		})
		label := i18n.T(i18n.KeyMiscAssistantNewRoutinePaused)
		if d.Enabled {
			label = i18n.T(i18n.KeyMiscAssistantNewRoutineEnabled)
		}
		if w.OnChange != nil && aChoice(c, label, d.Enabled, disabled).Clicked() {
			w.OnChange("enabled", fmt.Sprint(!d.Enabled))
		}
		routineAdvancedFields(c.Key("create-advanced"), d.Advanced, s.Scope.BotID, "", w.Routines, w.OnChange, disabled, fg, muted, accent)
		if s.Uncertain {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantThisCreationIsLockedUntilItsOutcom)).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent)
			if w.OnRefresh != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantCheckCreationOutcome), blocked).Clicked() {
				w.OnRefresh()
			}
			for _, row := range s.Candidates {
				row := row
				chrome.FrostSurface(ui.Column(c.Key("create-candidate-"+row.ID)).Border(.5, border).Padding(design.Sp(2.5), design.Sp(3)).Gap(design.Sp(1.5)), fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark), m.SystemDark, field, 12).Children(func() {
					ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantNewRecord), row.Name, row.ID, row.Prompt, row.Schedule, row.Timezone, row.Enabled)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
					if w.OnAdopt != nil && aPrimary(c, i18n.T(i18n.KeyMiscAssistantUseRecord)+row.ID, blocked).Clicked() {
						w.OnAdopt(row.ID)
					}
				})
			}
			if s.RetryVerified && w.OnRebase != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantNoNewRecordReviewAgain), blocked).Clicked() {
				w.OnRebase()
			}
		} else {
			ui.Row(c).Gap(design.Sp(2)).Children(func() {
				if w.OnDiscard != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantDiscardNewDraft), blocked).Clicked() {
					w.OnDiscard()
				}
				if w.OnRebase != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantRecheckCatalog), blocked || !s.Loaded).Clicked() {
					w.OnRebase()
				}
				if w.OnReview != nil && aPrimary(c, i18n.T(i18n.KeyMiscAssistantReviewCreation), disabled || !s.Loaded).Clicked() {
					w.OnReview()
				}
			})
		}
		if s.Review != nil {
			cmd := s.Review.Command
			ui.Column(c.Key("create-review")).Border(.5, accent).Radius(design.Sp(3)).Padding(design.Sp(3), design.Sp(4)).Gap(design.Sp(1.75)).Children(func() {
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantReviewCreation2)).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600).TextColor(fg)
				ui.Text(c, fmt.Sprintf(whaleSectionCopy("Host：%s\nBot：%s (%s) · 会话：%s\n名称：%s · revision %d\n提示词：%s\n计划：%s · %s\n已启用：%t · 次数上限：%s", "Host: %s\nBot: %s (%s) · Session: %s\nName: %s · revision %d\nPrompt: %s\nSchedule: %s · %s\nEnabled: %t · Max runs: %s"), w.HostLabel, w.BotName, cmd.BotID, cmd.SessionID, cmd.Edit.Name, cmd.Revision, cmd.Edit.Prompt, cmd.Edit.Schedule, cmd.Edit.Timezone, cmd.Edit.Enabled, routineLimit(cmd.Edit.MaxRuns))).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantFrequency)+routineCreateFrequencyLabel(frequency)+"\n"+routineCreateTimingHint(frequency)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg)
				ui.Text(c, routineCreateImpact(cmd.Edit.Enabled)).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent)
				routineAdvancedReview(c, RoutineModel{State: dshbotstore.RoutineSnapshot{Routines: w.Routines, Busy: s.Busy}, OnAcknowledgeWatch: w.OnAcknowledgeWatch}, dshbotstore.RoutineReview{Command: pluginrpc.DshbotRoutineCommand{Action: "save", Edit: cmd.Edit, Advanced: cmd.Advanced}, Advanced: s.Review.Advanced, WorkspaceID: s.Review.WorkspaceID, WatchAcknowledged: s.Review.WatchAcknowledged}, fg, muted, accent)
				ui.Row(c).Gap(design.Sp(2)).Children(func() {
					if w.OnDismiss != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantBackToDraft2), s.Busy).Clicked() {
						w.OnDismiss()
					}
					if w.OnConfirm != nil && aPrimary(c, i18n.T(i18n.KeyMiscAssistantConfirmNewRoutine), blocked || !s.Loaded || dshbotstore.RoutineCreateNeedsWatchAcknowledgement(*s.Review) && !s.Review.WatchAcknowledged).Clicked() {
						w.OnConfirm()
					}
				})
			})
		}
	})
}
