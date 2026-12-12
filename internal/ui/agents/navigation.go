package agents

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chat"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func agentText(zh, en string) string {
	return i18n.Pick(zh, en)
}

// navigationView is deliberately a read-only history seat beside the main chat.
// Only user buttons open addressed follow; drawing/restoring it loads catalog.
func navigationView(c *ui.Context, m Model, tail ...func(*ui.Context)) {
	snap := m.Snapshot
	v := m.Store.SyncAgentNavigation(snap.PlanHistoryBinding)
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	fg, muted, border := chrome.Color(colors.FG), chrome.Color(colors.Muted), chrome.Color(colors.Border)
	paneBg := chrome.Color(colors.Field)
	if design.For(c).Glass || chrome.BackdropActive() {
		paneBg = ui.Transparent
	}
	root := ui.Column(c.Key(fmt.Sprintf("agents-navigation-root:%p:%d:%s:%s:%s", m.Store, v.Token, v.Address.ParentSessionID, v.Address.ChildSessionID, v.Address.Mode))).Fill().MinHeight(0).Background(paneBg)
	if !m.RestoredPromptOnly && m.ChildDraft != nil && v.Address.Mode == "continuable" {
		if draft := m.ChildDraft(snap.PlanHistoryBinding, v.Address); draft != nil && draft.Client != nil {
			composer.BindStopRegion(root, draft.Client, childStopModel(m, v, draft), true)
		}
	}
	if !m.RestoredPromptOnly {
		childFileDropTarget(c, root, m.Store, v)
	}
	resident := ui.Local(root, "resident-composer", func() ui.Rect { return ui.Rect{} })
	read := m.Store.CaptureAgentAttachmentRead(v.Token, v.Address)
	chat.WithAttachmentRead(read, func() {
		root.Children(func() {
			// The catalog seat paints like the original agents surface: no
			// header chrome — the pane's tab and ⋯ menu carry close and the
			// MyGo-only actions. A single-child pane keeps its title,
			// interrupt and close.
			if m.ChatOnly {
				ui.Row(c).FillWidth().MinHeight(36).Padding(design.Sp(2), design.Sp(3), design.Sp(2), design.Sp(3)).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
					ui.Text(c, v.Title).FontSize(theme.InterfaceSize(13)).FontWeight(600).TextColor(fg).Grow(1)
					var running []session.AgentSessionAddress
					for _, item := range snap.Items {
						if item.SessionID == v.Address.ChildSessionID && item.Running {
							running = append(running, v.Address)
						}
					}
					if !m.RestoredPromptOnly && len(running) > 0 && coss.Button(c, i18n.T(i18n.KeyAgentsInterrupt), coss.ButtonOptions{
						Variant:  coss.ButtonDestructiveOutline,
						Size:     coss.ButtonXS,
						Disabled: v.ActionBusy || (v.RetainedReadOnly && !v.RetainedPromptAllowed),
					}).Clicked() {
						if v.RetainedReadOnly {
							m.Store.InterruptRetainedAgentExplicit(v.Token, v.Address)
						} else {
							m.Store.InterruptAgentNavigation(v.Token, running)
						}
					}
					if m.OnClose != nil && coss.Button(c, i18n.T(i18n.KeyAgentsClose), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Clicked() {
						m.Store.CloseAgentNavigation()
						m.OnClose()
					}
				})
				ui.Box(c).FillWidth().Height(0.5).Background(border)
			}
			// Agent preset management stays a pane ⋯ action instead of a fixed
			// block over the directory.
			if m.Manager != nil && m.PresetManagerOpen != nil && *m.PresetManagerOpen {
				presetManagerView(c, m.Manager, fg, muted)
				ui.Box(c).FillWidth().Height(0.5).Background(border)
			}
			if v.SessionID == "" {
				ui.Text(c, agentText("等待当前会话连接…", "Waiting for the current session…")).FontSize(theme.InterfaceSize(12)).TextColor(muted).Padding(design.Sp(2.5), design.Sp(3))
				return
			}
			if !m.ChatOnly {
				paintAgentAncestors(c, m.Store.AgentNavigationAncestors(v.Token), func(depth int) { m.Store.JumpAgentNavigation(v.Token, depth) })
			}
			if !m.ChatOnly && v.Depth > 0 {
				ui.Column(c).FillWidth().Padding(design.Sp(2), design.Sp(3), design.Sp(1), design.Sp(3)).Children(func() {
					ui.Column(c).FillWidth().Radius(design.RadiusLG).Border(0.5, border).Padding(design.Sp(2.5), design.Sp(3)).Gap(design.Sp(1)).Children(func() {
						ui.Row(c).FillWidth().Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
							if !m.ChatOnly && v.Depth > 0 && coss.Button(c, agentText("返回上一级", "Back to parent"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
								m.Store.BackAgentNavigation(v.Token)
							}
							ui.Text(c, v.Title).FontSize(theme.InterfaceSize(13)).Bold().TextColor(fg).Grow(1)
							caption := agentText("刷新目录", "Refresh directory")
							if v.Depth > 0 {
								caption = agentText("回到最新 / 重连", "Latest / reconnect")
							}
							if coss.Button(c, caption, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: v.Busy}).Clicked() {
								m.Store.RefreshAgentNavigation(v.Token)
							}
						})
						ui.Text(c, v.SessionID).FontSize(theme.InterfaceSize(10)).TextColor(muted).Selectable()
						if v.Depth > 0 {
							ui.Text(c, v.Address.ParentSessionID+" → "+v.Address.ChildSessionID+" · "+v.Address.Mode).FontSize(theme.InterfaceSize(10)).TextColor(muted).Selectable()
							if !m.MainConversation {
								ui.Text(c, agentText("子会话历史；主聊天仍保留原会话。", "Child history; the main chat retains its original session.")).FontSize(theme.InterfaceSize(11)).TextColor(muted)
							}
						}
						if v.Error != "" {
							ui.Text(c, v.Error).FontSize(theme.InterfaceSize(12)).TextColor(fg).Selectable()
						}
						if v.ActionStatus != "" {
							ui.Text(c, v.ActionStatus).FontSize(theme.InterfaceSize(11)).TextColor(muted).Selectable()
						}
						if v.Depth > 0 {
							status := agentText("实时输出已暂停；回到最新恢复。", "Live output paused; choose Latest to resume.")
							if v.Process.Live {
								status = agentText("实时过程（只读观察）", "Live process (read-only observation)")
							}
							ui.Row(c).Radius(design.RadiusFull).Padding(design.Sp(0.5), design.Sp(2)).Background(muted.Alpha(0.12)).AlignItems(ui.Center).Children(func() {
								ui.Text(c, status).FontSize(theme.InterfaceSize(11)).TextColor(muted)
							})
						}
						if v.Busy {
							ui.Text(c, agentText("正在读取…", "Loading…")+" · "+SubagentLocale("loading.label")).FontSize(theme.InterfaceSize(11)).TextColor(muted)
						}
					})
				})
			}
			ui.Scroll(c.Key(fmt.Sprintf("agents-navigation:%s:%d", v.SessionID, v.Token))).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(design.Sp(2.5), design.Sp(3)).Gap(design.Sp(2)).Children(func() {
					if !m.ChatOnly {
						catalogRowsView(c, m, v, muted)
						if len(tail) > 0 && tail[0] != nil {
							tail[0](c)
						}
					}
					if v.Depth > 0 {
						ui.Row(c).FillWidth().Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Grow(1)
							if coss.Button(c, agentText("较早记录", "Earlier records"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: v.Busy || !v.Process.HasMore}).Clicked() {
								m.Store.EarlierAgentNavigation(v.Token)
							}
						})
						if v.Process.Truncated {
							ui.Text(c, agentText("当前窗口最多400条；可继续读取较早记录。", "Up to 400 records per window; earlier history remains pageable.")).FontSize(theme.InterfaceSize(10)).TextColor(muted)
						}
						body := v.Body
						if body == "" && !v.Busy {
							body = agentText("尚无可显示记录。", "No visible records yet.")
						}
						resources := childResourceOptions(m, v)
						resources.TurnUsage = session.AgentTurnUsage(v.Process.Records, v.Messages)
						historyStyle := chat.DefaultToolCardStyle(fg, muted, border, chrome.Color(colors.Field), chrome.Color(colors.Accent))
						historyStyle.Colors = colors
						chat.ReadOnlyHistoryWithPreferences(c, chat.ReadOnlyHistoryScope(snap.PlanHistoryBinding, v.Address, v.Token), v.Messages, body, historyStyle, v.Process.HasMore, m.ChatPreferences, resources)
						childDeliveriesView(c, m, v, chat.DefaultToolCardStyle(fg, muted, border, chrome.Color(colors.Field), chrome.Color(colors.Accent)))
					}
				})
			})
			if v.Depth > 0 {
				ui.Column(c.Key("child-composer-dock")).FillWidth().Shrink(0).Padding(0, design.Sp(3), design.Sp(2.5), design.Sp(3)).Children(func() {
					takeover := !m.RestoredPromptOnly && childInteractionsView(c, m, v, *resident)
					ordinary := ui.Column(c.Key("child-resident-composer")).FillWidth()
					if takeover {
						ordinary.Absolute().Top(0).Left(0).Right(0).Invisible().Disabled(true)
					}
					ordinary.Children(func() {
						if m.RestoredPromptOnly {
							if v.RestoredPromptAllowed && m.ChildDraft != nil {
								childEditor(c, m, v, resident)
							}
							return
						}
						// Preserve the existing dedicated continuation route. Never send through
						// the main composer or pretend one-shot history is an ordinary Session.
						if reason := childReadOnlyReason(v); reason != "" {
							if title := childReadOnlyTitle(v); title != "" {
								ui.Text(c, title).FontSize(theme.InterfaceSize(11)).FontWeight(600).TextColor(fg)
							}
							ui.Text(c, reason).FontSize(theme.InterfaceSize(11)).TextColor(muted)
						}
						if v.Address.Mode == "continuable" && m.PromptDraft != nil {
							if m.ComposerOverride != nil && m.ComposerOverride(c, v.Address) {
								return
							}
							chat.QueueDockView(c, chat.PlanBoardModel{Board: v.Board, QueueEditor: v.QueueEditor, LoadQueueImage: read.Fetch, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
								OnQueueEdit:       func(id, _ string) { m.Store.BeginAgentQueueEdit(v.Token, v.Address, id) },
								OnQueueRemove:     func(id string) { m.Store.UpdateAgentQueue(v.Token, v.Address, id, session.QueueActionRemove) },
								OnQueueSteer:      func(id string) { m.Store.UpdateAgentQueue(v.Token, v.Address, id, session.QueueActionSteer) },
								OnChangeQueueEdit: func(edit uint64, text string) { m.Store.ChangeAgentQueueEdit(v.Token, edit, text) },
								OnCancelQueueEdit: func(edit uint64) { m.Store.CancelAgentQueueEdit(v.Token, edit) },
								OnSaveQueueEdit:   func(edit uint64) { m.Store.SaveAgentQueueEdit(v.Token, v.Address, edit) },
							})
							childEditor(c, m, v, resident)
						}
					})
				})
			}

		})

	})
}
