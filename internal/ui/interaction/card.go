// Package interaction renders pending Host waterfall prompts above the composer.
package interaction

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/interaction"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/planpreview"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

// Model wires the card to the interaction store snapshot.
type Model struct {
	// Scope each mounted parent/child surface and its page shortcuts independently.
	ScopeAgentID         string
	DisablePageShortcuts bool
	OnOpenPlanResource   func(planpreview.Document)
	Snapshot             interaction.ViewState
	ThemeID              string
	SystemDark           bool
	Store                CardStore
	// OnAutoAllowChanged is optional persistence when the user toggles auto-allow.
	OnAutoAllowChanged func(on bool)
}

// View paints auto-allow banner and pending approval / question cards.
func View(c *ui.Context, m Model, resident ...ui.Rect) {
	previous := residentComposerBounds
	if len(resident) > 0 {
		residentComposerBounds = resident[0]
	} else {
		residentComposerBounds = ui.Rect{}
	}
	defer func() { residentComposerBounds = previous }()
	interactionView(c, m)
}

func interactionView(c *ui.Context, m Model) {
	if m.Store == nil {
		return
	}
	focusedAgent, focusedEvent := "", ""
	defer func() {
		if m.ScopeAgentID != "" {
			m.Store.SyncQuestionFocusForAgent(m.ScopeAgentID, focusedEvent)
		} else {
			m.Store.SyncQuestionFocus(focusedAgent, focusedEvent)
		}
	}()
	snap := m.Snapshot
	// Idle in manual mode: omit strip. Auto-allow on → banner (toggle to manual).
	// Pending → approval / question cards.
	if snap.Banner == "" && len(snap.Pending) == 0 && len(snap.QuestionHistory) == 0 && snap.QuestionStatus == "" && snap.QuestionDraftError == nil && !snap.AutoAllow {
		return
	}
	th := theme.Resolve(m.ThemeID)
	colors := th.ActiveFor(c, m.SystemDark)
	fg := chrome.Color(colors.FG)
	muted := chrome.Color(colors.Muted)
	border := chrome.Color(colors.Border)
	field := chrome.Color(colors.Field)
	accent := chrome.Color(colors.Accent)

	// Parent frame already constrains width to composerCardW; keep vertical pad only.
	// ApprovalPanel.module.css:7 pads the card 8px top AND bottom, so the seat
	// keeps the composer dock's gap instead of landing flush on the window edge.
	strip := ui.Column(c).Padding(design.Sp(2), 0, design.Sp(2), 0).Gap(design.Sp(2))
	_, _ = border, field
	previous := ui.Local(strip, "page-approval-target", func() interaction.Pending { return interaction.Pending{} })
	if !m.DisablePageShortcuts {
		approvalPageShortcuts(c, previous, snap, func() interaction.ViewState {
			return m.Store.SnapshotForAgent(previous.AgentID)
		}, m.Store.ResolveAllow, m.Store.ResolveDeny)
	}
	strip.Children(func() {
		// no opaque border line above composer
		if snap.QuestionDraftError != nil {
			ui.Text(c, interaction.QuestionDraftSaveFailed+snap.QuestionDraftError.SentenceText()).FontSize(theme.InterfaceSize(12)).TextColor(muted)
		}
		if snap.AutoAllow {
			ui.Row(c).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				msg := i18n.T(i18n.KeyInteractionAutoAllowOn)
				if snap.Banner != "" {
					msg = i18n.T(i18n.KeyInteractionAutoAllowed) + ": " + snap.Banner
				}
				ui.Text(c, msg).FontSize(theme.InterfaceSize(12)).TextColor(muted).Grow(1)
				if widgets.Button(c, colors, i18n.T(i18n.KeyInteractionManual), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
					m.Store.SetAutoAllow(false)
					if m.OnAutoAllowChanged != nil {
						m.OnAutoAllowChanged(false)
					}
				}
			})
		}
		if snap.QuestionStatus != "" {
			text := questionStatusText(snap.QuestionStatus)
			ui.Text(c, text).FontSize(theme.InterfaceSize(12)).TextColor(muted)
		}
		questionHistory(c, snap.QuestionHistory, m.Store, colors, fg, muted, accent)
		for _, p := range snap.Pending {
			if pendingCard(c, p, snap, m.Store, m.OnAutoAllowChanged, colors, fg, muted, accent, m.OnOpenPlanResource) {
				focusedAgent, focusedEvent = p.AgentID, p.EventID
			}
		}
	})
}

func pendingCard(c *ui.Context, p interaction.Pending, snap interaction.ViewState, store CardStore, onAuto func(bool), colors theme.Colors, fg, muted, accent ui.Color, onOpenPlan func(planpreview.Document)) bool {
	if card, ok := snap.QuestionCards[p.EventID]; p.Event == interaction.EventUserQuestions && ok && card.PlanReview != nil {
		planReviewCard(c, p, card, store, colors, fg, muted, accent, onOpenPlan)
		return false
	}
	if card, ok := snap.QuestionCards[p.EventID]; p.Event == interaction.EventUserQuestions && ok && card.Hidden {
		ui.Row(c).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			ui.Text(c, p.Title).FontSize(theme.InterfaceSize(12)).TextColor(muted).Grow(1)
			if summary := questionAnsweredCountText(card.Rows); summary != "" {
				ui.Text(c, summary).FontSize(theme.InterfaceSize(11)).TextColor(muted)
			}
			reopen := widgets.Button(c, colors, i18n.T(i18n.KeyChatQuestionReopen), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall})
			if reopen.Clicked() {
				store.ReopenQuestion(p.EventID)
			}
		})
		return false
	}
	focused := false
	t := c.Theme()
	approval := p.Event == interaction.EventApproval
	tint := accent.Alpha(0.06)
	if approval {
		tint = t.Warning.Alpha(0.07)
	}
	card := interactionCardSeat(c, "approval-card:"+p.AgentID+":"+p.EventID, approval, tint)
	if approval {
		card.Background(ui.Transparent).Draw(chrome.Glass(chrome.Color(colors.InputMajor), chrome.MaterialPanel, interactionCardRadius))
	} else {
		scheme := design.Light
		if c.Theme().Dark {
			scheme = design.Dark
		}
		layer := design.Base(scheme).Popover.Alpha(.8)
		card.Background(ui.Transparent).Draw(chrome.Glass(layer, chrome.MaterialPanel, interactionCardRadius))
	}
	var keys *approvalKeys
	if approval {
		keys = ui.Local(card, "approval-keys", func() approvalKeys { return approvalKeys{} })
		card.Focusable().Label(approvalCardFocusLabel(p)).HandleInput(approvalHandler(keys, p, store, false))
	} else if p.Event == interaction.EventUserQuestions {
		card.Label(i18n.Pick("问题卡片", "Question card"))
	}
	card.Children(func() {
		if approval {
			state, label := widgets.StateWarning, i18n.T(i18n.KeyChatApprovalWaiting)
			switch {
			case p.Sending:
				state, label = widgets.StateRunning, interactionLocaleText("decision.sending")
			case p.Error != nil:
				state, label = widgets.StateError, interactionLocaleText("decision.unconfirmed")
			}
			tone := widgets.StateColor(t, state)
			ui.Row(c).FillWidth().Shrink(0).Padding(design.Sp(1), design.Sp(4)).Gap(design.Sp(2)).Background(tone.Alpha(.12)).Children(func() {
				widgets.StateDot(c, state)
				ui.Text(c, label).Role(ui.RoleStatus).Grow(1).MinWidth(0).FontSize(13).FixedLineHeight(18).TextColor(tone)
			})
			body := ui.Scroll(c.Key("approval-body:"+p.EventID)).Label(approvalDetailAriaLabel()).FillWidth().Grow(1).MinHeight(0).Padding(0, design.Sp(4)).Gap(design.Sp(1.5))
			if residentComposerBounds.H <= 0 {
				body.MaxHeight(336)
			}
			body.Children(func() {
				// The Original's .heading renders the display reason itself
				// as the 15px/24 headline; the tool name is not a separate
				// line in the card.
				approvalReason(c, p, fg)
				if p.ApprovalContext != "" {
					ui.Text(c, p.ApprovalContext).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(11)).TextColor(muted)
				}
				if command := approvalCommand(p.Args); command != "" {
					// The command seat already carries the exact string, so the raw
					// payload is not repeated as a second open block; the copy action
					// under the command still yields it.
					var copyInput func(ui.InputEvent) bool
					if keys != nil {
						copyInput = approvalHandler(keys, p, store, true)
					}
					commandBlock(c, t, command, func(text string) { c.WriteClipboard(text) }, copyInput)
				}
				if p.CallID != "" {
					ui.Text(c, i18n.T(i18n.KeyInteractionCallID)+": "+p.CallID).FontSize(theme.InterfaceSize(11)).TextColor(muted)
				}
				if approvalCommand(p.Args) == "" {
					approvalArguments(c, p, store, keys, fg, muted, accent)
				}
			})
		} else {
			title := p.Title
			q, hasCard := snap.QuestionCards[p.EventID]
			var flow *questionEditorFlow
			if hasCard && len(q.Rows) > 0 {
				index := min(max(q.Index, 0), len(q.Rows)-1)
				row := q.Rows[index]
				if row.Question != "" {
					title = row.Question
				} else if row.Header != "" {
					title = row.Header
				}
				flow = ui.Local(card, "question-editor-flow:"+p.EventID, func() questionEditorFlow { return questionEditorFlow{} })
				// The Original's .header (QuestionComposer.module.css:80-90):
				// padding 20px 16px 0 24px, heading block left and the icon
				// actions pinned right. Collapsed it gains padding-bottom 14
				// and keeps the title in the block (.cardMinimized .header).
				bottom := float32(0)
				if flow.minimized {
					bottom = design.Sp(3.5)
				}
				ui.Row(c).FillWidth().Shrink(0).Padding(design.Sp(5), design.Sp(6), bottom, design.Sp(4)).Gap(design.Sp(4)).Children(func() {
					if row.Header != "" || flow.minimized {
						ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
							titleTop := float32(0)
							if row.Header != "" {
								// .eyebrow { margin-bottom: 5px }
								ui.Text(c, row.Header).FontSize(11).FixedLineHeight(16).TextColor(muted)
								titleTop = design.Sp(1.25)
							}
							if flow.minimized {
								ui.Text(c, title).Padding(titleTop, 0, 0, 0).FontSize(16).FixedLineHeight(22).FontWeight(500).TextColor(fg)
							}
						})
					} else {
						ui.Box(c).Grow(1).MinWidth(0)
					}
					questionHeaderActions(c, p, store, flow, colors)
				})
			}
			if flow == nil || !flow.minimized {
				// .questionTitle { margin: 5px 24px 0 } in the Original.
				ui.Row(c).FillWidth().Padding(design.Sp(1.25), design.Sp(6), 0, design.Sp(6)).Shrink(0).Children(func() {
					ui.Text(c, title).FontSize(16).FixedLineHeight(22).FontWeight(500).TextColor(fg)
				})
			}
			if hasCard {
				questionWaitStatus(c, p, q, store, colors, muted)
				if flow != nil {
					focused = questionsBody(c, p, q, store, colors, fg, muted, flow)
				}
			}
		}
		if p.Error != nil {
			message := questionErrorText(p.Error)
			if approval && p.Error.Text == interaction.QuestionDeliveryStopped {
				message = interactionLocaleText("decision.interrupted")
			}
			ui.Text(c, message).Padding(0, design.Sp(4)).FontSize(theme.InterfaceSize(12)).TextColor(t.Danger)
		}
		// Question affordances moved into the header icon seats of the
		// Original's .headerActions; question cards keep no footer row at all.
		// Sending an approval needs no second action: the status strip already
		// acknowledges the decision. A failed delivery only resends that decision.
		if approval && p.Sending {
			return
		}
		if p.Event != interaction.EventUserQuestions || p.Sending || p.Error != nil {
			ui.Row(c).FillWidth().Shrink(0).Padding(design.Sp(1), design.Sp(4)).Gap(design.Sp(2)).Justify(ui.End).Wrap().Children(func() {
				if p.Sending {
					widgets.Button(c, colors, i18n.T(i18n.KeyInteractionContinue), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonMedium, Disabled: true})
					return
				}
				if p.Error != nil {
					label := i18n.T(i18n.KeyBootRetry)
					if approval {
						label = interactionLocaleText("decision.resend")
					}
					retry := widgets.Button(c, colors, label, widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonMedium})
					if keys != nil {
						retry.HandleInput(approvalHandler(keys, p, store, true))
					}
					if retry.Clicked() {
						store.Retry(p.EventID)
					}
					return
				}
				deny := interactionOutlineButton(c, colors, i18n.T(i18n.KeyInteractionDeny), false)
				deny.Children(func() {
					ui.Box(c).Absolute().Fill().PassThrough().Label(i18n.T(i18n.KeyParityApprovalReject))
				})
				allow := interactionPrimaryButton(c, colors, i18n.T(i18n.KeyInteractionAllow), false)
				if keys != nil {
					allow.HandleInput(approvalHandler(keys, p, store, true))
					deny.HandleInput(approvalHandler(keys, p, store, true))
				}
				yes, no := allow.Clicked(), deny.Clicked()
				if (yes || no) && (!approval || approvalAwaitsDecision(p, store.SnapshotForAgent(p.AgentID))) {
					if no {
						store.ResolveDeny(p.EventID)
					} else {
						store.ResolveAllow(p.EventID)
					}
				}
			})
		}
	})

	return focused
}

func questionStatusText(status string) string {
	zh := i18n.Locale() == i18n.LocaleZH
	switch status {
	case "continued":
		if zh {
			return "等待已结束，任务已继续；你仍可补充回答。"
		}
		return "The wait ended and work continued. You can still send a late answer."
	case "submit":
		if zh {
			return "发送补充回答"
		}
		return "Send late answer"
	case "submitted":
		if zh {
			return "补充回答已提交。"
		}
		return "Late answer submitted."
	case "queued":
		if zh {
			return "回答已排队，等主机接收后才会生效；不需要再次提交。"
		}
		return "Your answer is queued; it takes effect once the host takes it up. No need to send it again."
	case "waiting", "ask.waiting":
		if zh {
			return "等待回答"
		}
		return "waiting"
	case "pending", "ask.pending":
		if zh {
			return "已继续工作，仍可回答"
		}
		return "continued; answer still available"
	case "pendingDetail", "ask.pendingDetail":
		if zh {
			return "等待中的问题仍可在输入框中回答"
		}
		return "These pending questions remain answerable from the composer."
	case "closed", "ask.closed":
		if zh {
			return "已结束"
		}
		return "closed"
	case "closedDetail", "ask.closedDetail":
		if zh {
			return "该问题已结束，结果见下方对话"
		}
		return "This question is closed; its outcome is in the conversation below."
	case "cancelled", "ask.cancelled":
		if zh {
			return "已取消"
		}
		return "cancelled"
	case "cancelledDetail", "ask.cancelledDetail":
		if zh {
			return "本轮已取消，未提交回答"
		}
		return "This question set was cancelled before answers were submitted."
	case "interrupted", "ask.interrupted":
		if zh {
			return "已中断"
		}
		return "interrupted"
	case "interruptedDetail", "ask.interruptedDetail":
		if zh {
			return "本轮已中断，未提交回答"
		}
		return "This question set was interrupted before answers were submitted."
	case "skipped", "ask.skipped":
		if zh {
			return "未回答"
		}
		return "Not answered"
	case "resubmit", "error.resubmit":
		if zh {
			return "回答未送达，工作已继续，请再提交一次。"
		}
		return "The answer did not arrive before work continued; submit it again."
	case "unavailable", "error.unavailable":
		if zh {
			return "当前无法提交，请稍候再试。"
		}
		return "Cannot submit right now; try again in a moment."
	case "sent", "status.sent":
		if zh {
			return "回答已发送；面板未能关闭。"
		}
		return "Reply sent; the panel could not close."
	case "review.skipped":
		if zh {
			return "这道问题当时被跳过。"
		}
		return "This question was skipped."
	case "reply.label":
		if zh {
			return "回答先前等待中的问题"
		}
		return "Reply to earlier pending questions"
	case "reply.open":
		if zh {
			return "展开问题详情"
		}
		return "Open question details"
	case "reply.close":
		if zh {
			return "收起问题详情"
		}
		return "Close question details"
	case "nav.minimize":
		if zh {
			return "收起问题卡片"
		}
		return "Collapse the question card"
	case "nav.maximize":
		if zh {
			return "展开问题卡片"
		}
		return "Expand the question card"
	case "nav.cancel":
		if zh {
			return "放弃整组问题"
		}
		return "Dismiss all questions"
	case "nav.close":
		if zh {
			return "收起问题面板，可从工具调用重新打开"
		}
		return "Close the panel — reopen it from the tool call"
	case "custom.placeholder":
		if zh {
			return "输入你的答案"
		}
		return "Type your answer"
	default:
		if zh {
			return "此问题已不再接受补充回答。"
		}
		return "This question no longer accepts a late answer."
	}
}
