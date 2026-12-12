package frame

import "whaleisle/internal/store/session"

// In a session's persisted layout, keep only the stable namespace and the
// catalog-confirmed address, never the previous pane, token, draft or binding.
type mainChildCheckpoint struct {
	Scope string                `json:"scope"`
	Child SubagentChatPaneState `json:"child"`
}

func (w *WorkspacePanes) recordMainChildCheckpoint(owner *session.Store, child *SubagentChatPaneState) {
	scope := owner.WorkspaceLayoutScope()
	if scope == "" || scope == "legacy" || child == nil || len(child.Lineage) == 0 {
		return
	}
	target := *child
	target.Lineage = append([]session.AgentSessionAddress(nil), child.Lineage...)
	w.MainChildCheckpoint = &mainChildCheckpoint{Scope: scope, Child: target}
}

func (w *WorkspacePanes) restoreMainChild(owner *session.Store) *WorkspacePane {
	return w.openRestoredMainChild(owner, nil)
}

func (w *WorkspacePanes) retryRestoredMainChild(previous *mainChildConversation) *WorkspacePane {
	if previous == nil || !previous.Restored || w.conversation != previous || !previous.current(previous.Owner) {
		return nil
	}
	return w.openRestoredMainChild(previous.Owner, previous)
}

func (w *WorkspacePanes) openRestoredMainChild(owner *session.Store, previous *mainChildConversation) *WorkspacePane {
	saved := w.MainChildCheckpoint
	if saved == nil || saved.Scope == "" || saved.Scope == "legacy" || saved.Scope != owner.WorkspaceLayoutScope() {
		return nil
	}
	_, _, selected, ready, err := owner.BrowserWorkspaceScope()
	if err != nil || !ready || selected == "" || selected != saved.Child.Root {
		return nil
	}
	binding := owner.PlanHistoryBinding()
	generation := owner.ComposerSessionGeneration()
	if binding == "" || (previous == nil && binding == w.childRestoreBinding) ||
		(previous != nil && (previous.Pane.SubagentChat.Address != saved.Child.Address || previous.RestoredFollow != generation)) {
		return nil
	}
	// One admission attempt per active Host binding. The retained store
	// validates the whole chain against fresh Host projections before reading.
	w.childRestoreBinding = binding
	pane := owner.NewRetainedAgentNavigationPane("main-child-history")
	target := saved.Child
	if !pane.RestoreRetainedAgentLineage(saved.Scope, selected, target.Address, target.Title, target.Lineage) ||
		owner.SelectedSessionID() != selected || owner.PlanHistoryBinding() != binding || owner.ComposerSessionGeneration() != generation {
		owner.ReleaseAgentNavigationOccurrence(pane)
		return nil
	}
	n := w.leaf("subagentchat")
	n.SubagentChat = &target
	n.Agents = &WorkspaceAgentState{Owner: owner, Navigation: pane, Binding: binding}
	route := &mainChildConversation{Pane: n, Owner: owner, Binding: binding, Restored: true, RestoredFollow: generation}
	if previous != nil {
		previous.Pane.releaseAgentPane()
		route.draft = previous.draft // same currently mounted owner; no record or previous generation
	}
	w.conversation = route
	return n
}
