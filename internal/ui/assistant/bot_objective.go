package assistant

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"strings"
	"whaleisle/internal/desktop/pluginrpc"
	dshbotstore "whaleisle/internal/store/dshbot"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

type BotObjectiveModel struct {
	State                           dshbotstore.ObjectiveSnapshot
	HostLabel                       string
	OnRefresh, OnConfirm, OnDismiss func()
	OnReview                        func(string)
}

func botObjectiveActionLabel(action string) string {
	switch action {
	case "start":
		return i18n.T(i18n.KeyW4AssistantStartResumeObjective)
	case "pause":
		return i18n.T(i18n.KeyMiscAssistantPauseObjective)
	case "clear":
		return i18n.T(i18n.KeyMiscAssistantClearCatalogObjective)
	}
	return action
}
func botObjectiveImpact(action string) string {
	switch action {
	case "start":
		return i18n.T(i18n.KeyW4AssistantResolvesOrResumesThisBotSColdSession)
	case "pause":
		return i18n.T(i18n.KeyW4AssistantRequestsAPauseOnlyWhenTheHostAlready)
	case "clear":
		return i18n.T(i18n.KeyW4AssistantClearsThisBotSCatalogObjectiveTextAnd)
	}
	return ""
}
func botObjectiveStatus(c *ui.Context, s pluginrpc.DshbotObjectiveStatus, fg, muted ui.Color) {
	if !s.GoalKnown {
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantLiveGoalNotIncludedRefresh)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		return
	}
	if s.Goal == nil {
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantNoVisibleLiveGoalInThisSnapshot)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		return
	}
	g := s.Goal
	ui.Text(c, fmt.Sprintf(whaleSectionCopy("实时阶段：%s · 激活状态：%s\n已开始轮数：%d / %d", "Live phase: %s · activation: %s\nRounds started: %d / %d"), g.Phase, g.Activation, g.RoundsStarted, g.MaxGoalRounds)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
	if g.Blocker != nil {
		ui.Text(c, i18n.Pick("Host 阻塞：", "Host blocker: ")+g.Blocker.Code+" · "+g.Blocker.Message).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
	}
}
func botObjectiveBlock(c *ui.Context, m BotObjectiveModel, blocked bool, fg, muted, accent ui.Color) {
	if m.OnRefresh == nil {
		return
	}
	s := m.State
	blocked = blocked || s.Busy
	ui.Column(c.Key("bot-objective")).Gap(design.Sp(1.75)).Children(func() {
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantBotObjective)).FontSize(fonttheme.InterfaceSize(13)).Bold().TextColor(fg)
		ui.Text(c, i18n.T(i18n.KeyW4AssistantStartPauseAndClearTheCatalogObjective)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		if aButton(c, i18n.T(i18n.KeyMiscAssistantRefreshObjective), blocked || s.Scope.BotID == "").Clicked() {
			m.OnRefresh()
		}
		if s.Error != nil {
			ui.Text(c, s.Error.SentenceText()).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent).Selectable()
		}
		widgets.AckLine(c, "bot_objective:73", s.Notice)
		for _, warning := range s.Warnings {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantHostWarning2)+warning).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent).Selectable()
		}
		if !s.Loaded {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantRefreshBeforeAnotherAction)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
		if s.Status.Bot.ID == "" {
			return
		}
		b := s.Status.Bot
		ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantCatalogObjectiveDetail), m.HostLabel, b.Name, b.ID, b.SessionID, s.Status.Revision, b.Objective, b.ObjectiveMaxRounds)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
		botObjectiveStatus(c, s.Status, fg, muted)
		if s.Status.ActivityError != "" {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantActivityWarning)+s.Status.ActivityError).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
		}
		ui.Row(c).Gap(design.Sp(1.75)).Children(func() {
			for _, action := range []string{"start", "pause", "clear"} {
				disabled := blocked || !s.Loaded || s.Review != nil || action == "start" && strings.TrimSpace(b.Objective) == ""
				if m.OnReview != nil {
					var btn ui.Element
					switch action {
					case "start":
						btn = aPrimary(c, botObjectiveActionLabel(action), disabled)
					case "clear":
						btn = aDangerOutline(c, botObjectiveActionLabel(action), disabled)
					default:
						btn = aButton(c, botObjectiveActionLabel(action), disabled)
					}
					if btn.Clicked() {
						m.OnReview(action)
					}
				}
			}
		})
		if s.Review != nil {
			r := s.Review
			before := r.Command.Expected
			ui.Column(c.Key("bot-objective-review")).Border(1, accent).Radius(design.RadiusMD).Padding(design.Sp(2.5)).Gap(design.Sp(1.5)).Children(func() {
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantReview)+botObjectiveActionLabel(r.Command.Action)).FontSize(fonttheme.InterfaceSize(13)).Bold().TextColor(fg)
				ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantObjectiveReviewDetail), m.HostLabel, before.Bot.ID, before.Bot.SessionID, before.Revision, before.Bot.Objective, before.Bot.ObjectiveMaxRounds)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				botObjectiveStatus(c, before, fg, muted)
				ui.Text(c, botObjectiveImpact(r.Command.Action)).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent)
				if r.Command.Action == "clear" {
					ui.Text(c, i18n.T(i18n.KeyW4AssistantClearingOnlyAppliesTheHostCasToTheCa)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				} else {
					ui.Text(c, i18n.T(i18n.KeyW4AssistantTheOriginalStartPauseHasNoAtomicCasO)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				}
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantRefreshUncertainOutcomesNeverAutoRe)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				ui.Row(c).Gap(design.Sp(2)).Children(func() {
					if m.OnDismiss != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantCancelObjectiveAction), blocked).Clicked() {
						m.OnDismiss()
					}
					if m.OnConfirm != nil {
						var confirmBtn ui.Element
						if r.Command.Action == "clear" {
							confirmBtn = aDanger(c, i18n.T(i18n.KeyMiscAssistantConfirmObjectiveAction), blocked || !s.Loaded)
						} else {
							confirmBtn = aPrimary(c, i18n.T(i18n.KeyMiscAssistantConfirmObjectiveAction), blocked || !s.Loaded)
						}
						if confirmBtn.Clicked() {
							m.OnConfirm()
						}
					}
				})
			})
		}
	})
}
