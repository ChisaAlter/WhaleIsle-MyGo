package frame

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/agents"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/projects"
)

// An addressed route replaces only the conversation surface. Live authority is
// never serialized; navigation recovery rebuilds a separate read-only reader.
type mainChildConversation struct {
	Pane           *WorkspacePane
	Owner          *session.Store
	Binding        string
	Restored       bool
	RestoredFollow uint64
	// The restored route never borrows an older globally retained child draft.
	draft *composer.DraftState
}

func (w *WorkspacePanes) closeMainChild() {
	if w != nil {
		w.MainChildCheckpoint = nil
		w.suspendMainChild()
	}
}
func (w *WorkspacePanes) suspendMainChild() {
	if w == nil || w.conversation == nil {
		return
	}
	w.conversation.Owner.EndMainConversationChildView()
	w.conversation.Pane.releaseAgentPane()
	w.conversation = nil
	w.childRestoreBinding = ""
}
func (w *WorkspacePanes) currentMainChild(m Model) *WorkspacePane {
	return w.currentMainChildPtr(&m)
}

func (r *mainChildConversation) current(owner *session.Store) bool {
	return r != nil && owner != nil && r.Owner == owner && r.Pane != nil && r.Pane.SubagentChat != nil &&
		owner.SelectedSessionID() == r.Pane.SubagentChat.Root && owner.PlanHistoryBinding() == r.Binding &&
		(!r.Restored || owner.ComposerSessionGeneration() == r.RestoredFollow)
}

func (w *WorkspacePanes) currentMainChildPtr(m *Model) *WorkspacePane {
	if w == nil || m == nil || m.Store == nil {
		return nil
	}
	if route := w.conversation; route != nil {
		if route.current(m.Store) {
			return route.Pane
		}
		w.suspendMainChild()
	}
	return w.restoreMainChild(m.Store)
}

// MainConversationChildActive follows the same visual route as the main header.
// Stale child routes are retired by currentMainChild before a parent feature may
// attach to the newly visible conversation.
func MainConversationChildActive(m Model) bool {
	return m.Sizes != nil && m.Sizes.Workspace != nil && m.Sizes.Workspace.currentMainChild(m) != nil
}

func subagentConversationOpener(m Model) func(uint64, session.AgentSessionAddress) {
	return func(token uint64, address session.AgentSessionAddress) {
		if m.Store == nil || m.Sizes == nil || m.Sizes.Workspace == nil {
			return
		}
		source := m.AgentNavigationStore
		if source == nil {
			source = m.Store
		}
		root, title, ok := source.AgentChatTarget(token, address)
		if !ok {
			return
		}
		w := m.Sizes.Workspace
		n := w.leaf("subagentchat")
		n.SubagentChat = &SubagentChatPaneState{Root: root, Address: address, Title: title, Lineage: source.AgentChatRestoreLineage(token, address)}
		local := w.agentPaneModel(m, n)
		// Revalidate the exact source occurrence/token after creating the destination.
		if _, _, valid := source.AgentChatTarget(token, address); !valid || !local.AgentNavigationStore.OpenAgentChatFromCatalog(source, token, root, address, title) {
			n.releaseAgentPane()
			return
		}
		w.closeMainChild()
		w.conversation = &mainChildConversation{Pane: n, Owner: m.Store, Binding: m.Store.PlanHistoryBinding()}
		w.recordMainChildCheckpoint(m.Store, n.SubagentChat)
		m.Store.MarkMainConversationViewed(address.ChildSessionID)
	}
}

func mainSubagentConversation(c *ui.Context, m Model) bool {
	if m.Sizes == nil || m.Sizes.Workspace == nil || m.Sizes.Workspace.currentMainChild(m) == nil {
		return false
	}
	ui.Column(c).Key("main-child-conversation-whole").Fill().MinHeight(0).Children(func() {
		mainSubagentConversationHeader(c, m)
		mainSubagentConversationBody(c, m)
	})
	return true
}

// mainSubagentConversationHeader owns only the addressed child's row-1 chrome.
// Its presence suppresses the hidden parent's title and view tabs.
func mainSubagentConversationHeader(c *ui.Context, m Model, rightInset ...float32) bool {
	return mainSubagentConversationHeaderPtr(c, &m, rightInset...)
}

func mainSubagentConversationHeaderPtr(c *ui.Context, m *Model, rightInset ...float32) bool {
	if m.Sizes == nil || m.Sizes.Workspace == nil {
		return false
	}
	w := m.Sizes.Workspace
	n := w.currentMainChildPtr(m)
	if n == nil {
		return false
	}
	target := n.SubagentChat
	paddingRight := float32(20)
	if len(rightInset) > 0 {
		paddingRight = rightInset[0]
	}
	ui.Row(c).Key(n.ID+":header").FillWidth().MinHeight(workspaceCaptionContent).Padding(0, paddingRight, 0, m.Sizes.headerLeftInset()).Gap(design.Sp(2)).DragWindow().Children(func() {
		if coss.Button(c, paneLabel("返回父会话", "Back to parent conversation"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Clicked() {
			w.closeMainChild()
		}
		source := m.AgentNavigationStore
		if source == nil {
			source = m.Store
		}
		if source != nil {
			view := source.AgentNavigationSnapshot()
			ancestors, siblings := source.AgentConversationRoutes(view.Token, target.Address)
			if len(ancestors) > 0 {
				coss.Button(c, paneLabel("上级会话", "Ancestors"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Menu(func(menu *ui.Menu) {
					for _, ancestor := range ancestors {
						ancestor := ancestor
						label := ancestor.Label
						if label == "" {
							label = ancestor.Address.ChildSessionID
						}
						if menu.Item(label).Chosen() {
							subagentConversationOpener(*m)(view.Token, ancestor.Address)
						}
					}
				})
			}
			if len(siblings) > 1 {
				coss.Button(c, paneLabel("同级会话", "Siblings"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Menu(func(menu *ui.Menu) {
					for _, sibling := range siblings {
						sibling := sibling
						if menu.Item(sibling.Label).Disabled(sibling.Address == target.Address).Chosen() {
							subagentConversationOpener(*m)(view.Token, sibling.Address)
						}
					}
				})
			}
		}
		ui.Text(c, target.Root+" → "+target.Address.ChildSessionID).Grow(1).MinWidth(0).NoWrap().Ellipsis("…")
		conversationTeamAction(c, *m, renderSnapshot(*m), m.Sizes.Center-20-paddingRight <= 560, tk(c).MutedForeground)
	})
	return true
}

// mainSubagentConversationBody builds the addressed child exactly once in the
// shared content row, without rebuilding either the child or parent header.
func mainSubagentConversationBody(c *ui.Context, m Model) bool {
	return mainSubagentConversationBodyPtr(c, &m)
}

func mainSubagentConversationBodyPtr(c *ui.Context, m *Model) bool {
	if m.Sizes == nil || m.Sizes.Workspace == nil {
		return false
	}
	w := m.Sizes.Workspace
	n := w.currentMainChildPtr(m)
	if n == nil {
		return false
	}
	local := w.agentPaneModel(*m, n)
	// The main occurrence is outside the resource tree; opening its documents
	// must not make an unknown ID the active resource-dock tab.
	if open := m.OnOpenAgentPaneDocument; open != nil {
		local.OnOpenAgentDocument = func(token uint64, address session.AgentSessionAddress, path string) {
			open(n.ID, local.AgentNavigationStore, token, address, path)
		}
	}
	target := n.SubagentChat
	ui.Column(c.Key(n.ID)).Fill().MinHeight(0).Children(func() {
		if w.conversation == nil {
			return
		}
		navigation := local.AgentNavigationStore
		v := navigation.AgentNavigationSnapshot()
		if route := w.conversation; route.Restored {
			state := navigation.RestoredAgentContinuationView()
			if paintRestoredChildControls(c, target.Address.Mode, v.Busy, state,
				func() bool { return w.retryRestoredMainChild(route) != nil },
				func() bool { return navigation.VerifyRestoredAgentContinuation(v.Token, target.Address) },
			) {
				c.Invalidate()
				return
			}
			var draft func(string, session.AgentSessionAddress) *composer.DraftState
			if state.Allowed {
				if route.draft == nil {
					route.draft = composer.NewDraftState("")
				}
				draft = func(binding string, address session.AgentSessionAddress) *composer.DraftState {
					if w.conversation == route && route.current(m.Store) && binding == route.Binding && address == target.Address {
						return route.draft
					}
					return nil
				}
			}
			agents.View(c, agents.Model{
				ChatPreferences: m.ChatPreferences, Store: navigation, Snapshot: renderSnapshot(*m),
				ChatOnly: true, MainConversation: true, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
				RestoredPromptOnly: true, ChildDraft: draft,
				OnOpenURL: m.OnOpenCitationURL, OnOpenDocument: local.OnOpenAgentDocument,
				OnClose: func() { w.closeMainChild() },
			})
			return
		}
		if v.Address != target.Address {
			ui.Text(c, paneLabel("子会话已暂停，重新打开后继续。", "Child conversation paused. Reopen to continue."))
			directRoot := target.Address.ParentSessionID == target.Root
			if !directRoot {
				ui.Text(c, paneLabel("请从来源会话当前展开的子代理目录打开此聊天。", "Open this chat from the currently expanded child catalog in the source session."))
			}
			if directRoot && coss.Button(c, paneLabel("重新打开聊天", "Reopen chat"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
				navigation.OpenAgentChat(target.Root, target.Address, target.Title)
			}
			return
		}
		agents.View(c, agents.Model{
			ChatPreferences: m.ChatPreferences, CotTranslationStore: m.CotTranslationStore, Store: navigation, Snapshot: renderSnapshot(*m), ChatOnly: true, MainConversation: true,
			ChildDraft: m.ChildDraft,
			BusyEnter:  m.ChildBusyEnter,
			ComposerOverride: func(ctx *ui.Context, address session.AgentSessionAddress) bool {
				return projects.ConversationComposer(ctx, m.Projects, address.ChildSessionID, address.ParentSessionID)
			},
			Interactions: m.Interactions, OnOpenPlanResource: m.OnOpenPlanResource,
			ThemeID: m.ThemeID, SystemDark: m.SystemDark, PromptDraft: local.AgentsPromptDraft,
			OnOpenURL: m.OnOpenCitationURL, OnOpenDocument: local.OnOpenAgentDocument,
			OnClose: func() { w.closeMainChild() },
		})
	})
	return true
}

func paintRestoredChildControls(c *ui.Context, mode string, loading bool, state session.RestoredAgentContinuation, retryHistory, verify func() bool) bool {
	text := paneLabel("已恢复子会话历史（只读）", "Restored child history (read only)")
	switch {
	case mode == "one-shot":
		text = paneLabel("一次性子会话仅可查看记录，不支持续聊。", "One-shot child sessions do not accept follow-ups.")
	case !state.HistoryReady && loading:
		text = paneLabel("正在重新核对并读取子会话历史…", "Checking and reading the child history…")
	case !state.HistoryReady:
		text = paneLabel("子会话历史尚未连接。重新读取不会启动子会话。", "Child history is not connected. Reopening it does not start the child.")
	case state.Allowed:
		text = paneLabel("此子会话可发送后续文本；不会恢复审批或其他操作。", "Text follow-ups are available. Approvals and other actions are not restored.")
	case state.Checking:
		text = paneLabel("正在验证此子会话的续聊权限…", "Verifying follow-up access for this child…")
	case state.Failed:
		text = paneLabel("未能确认当前续聊权限，仍可只读查看。", "Could not confirm current follow-up access. History remains read only.")
	case mode == "continuable" && !state.CanVerify:
		text = paneLabel("来源主会话需要可用才能验证续聊权限。", "The source conversation must be available to verify follow-up access.")
	}
	refreshed := false
	ui.Column(c.Key("restored-child-status")).FillWidth().Shrink(0).Padding(design.Sp(1), design.Sp(3)).Gap(design.Sp(1)).Children(func() {
		ui.Text(c, text).FontSize(11).TextColor(design.For(c).MutedForeground).Wrap()
		if !state.HistoryReady && !loading && retryHistory != nil {
			if coss.Button(c, paneLabel("重新读取历史", "Reconnect history"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
				refreshed = retryHistory()
			}
		} else if mode == "continuable" && state.CanVerify && !state.Allowed && !state.Checking && verify != nil {
			if coss.Button(c, paneLabel("验证续聊权限", "Verify follow-up access"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
				verify()
			}
		}
	})
	return refreshed
}

// An addressed child has no top-level rename/fork/archive semantics. Do not let
// those page shortcuts unexpectedly act on the hidden parent conversation.
func guardMainChildCommands(m Model, actions map[string]func()) {
	if m.Sizes == nil || m.Sizes.Workspace == nil || m.Sizes.Workspace.currentMainChild(m) == nil {
		return
	}
	for _, id := range []string{"session.rename", "session.fork", "session.archive"} {
		delete(actions, id)
	}
}
