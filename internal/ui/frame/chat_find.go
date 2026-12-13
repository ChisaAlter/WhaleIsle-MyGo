package frame

import (
	"strings"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chat"
	"whaleisle/internal/ui/sidebar"
)

// pendingChatSearchHandoff binds a one-shot sidebar search locate request to
// the exact HostGeneration and SessionID that produced it, preventing stale
// cross-Host or cross-session jumps if the user switches before history loads.
type pendingChatSearchHandoff struct {
	HostGeneration uint64
	SessionID      string
	Query          string
	Snippet        string
}

func (sizes *LayoutSizes) ensureChatFind() *chat.FindState {
	if sizes == nil {
		return nil
	}
	if sizes.chatFind == nil {
		sizes.chatFind = &chat.FindState{}
	}
	return sizes.chatFind
}

func (sizes *LayoutSizes) queueChatSearchHandoff(hostGen uint64, sel sidebar.SearchResultSelection) {
	if sizes == nil {
		return
	}
	sessionID := strings.TrimSpace(sel.SessionID)
	query := strings.TrimSpace(sel.Query)
	snippet := strings.TrimSpace(sel.Snippet)
	if sessionID == "" || (query == "" && snippet == "") {
		sizes.pendingSearchHandoff = nil
		return
	}
	sizes.pendingSearchHandoff = &pendingChatSearchHandoff{
		HostGeneration: hostGen,
		SessionID:      sessionID,
		Query:          query,
		Snippet:        snippet,
	}
}

func (sizes *LayoutSizes) clearChatSearchHandoffIfOtherSession(sessionID string) {
	if sizes == nil || sizes.pendingSearchHandoff == nil {
		return
	}
	if sizes.pendingSearchHandoff.SessionID != sessionID {
		sizes.pendingSearchHandoff = nil
	}
}

func (sizes *LayoutSizes) discardStaleChatSearchHandoff(snap *session.ViewState) {
	if sizes == nil || snap == nil || sizes.pendingSearchHandoff == nil {
		return
	}
	req := sizes.pendingSearchHandoff
	if req.HostGeneration != snap.WorkspaceLayout.HostGeneration {
		sizes.pendingSearchHandoff = nil
		return
	}
	if snap.SelectedID != "" && snap.SelectedID != req.SessionID {
		sizes.pendingSearchHandoff = nil
	}
}

// consumeChatSearchHandoff evaluates any pending search handoff against the
// current snapshot. It discards stale requests immediately if the Host or
// selected session changed, waits while history is still loading, and consumes
// the request once the target session's history is ready.
func (sizes *LayoutSizes) consumeChatSearchHandoff(snap *session.ViewState) *chat.SearchHandoff {
	if sizes == nil || snap == nil || sizes.pendingSearchHandoff == nil {
		return nil
	}
	req := sizes.pendingSearchHandoff
	if req.HostGeneration != snap.WorkspaceLayout.HostGeneration {
		sizes.pendingSearchHandoff = nil
		return nil
	}
	if snap.SelectedID != "" && snap.SelectedID != req.SessionID {
		sizes.pendingSearchHandoff = nil
		return nil
	}
	if snap.SelectedID != req.SessionID {
		return nil
	}
	if snap.HistoryLoading {
		return nil
	}
	if !snap.HistoryReady && snap.MessageCount() == 0 {
		return nil
	}
	sizes.pendingSearchHandoff = nil
	return &chat.SearchHandoff{
		Query:   req.Query,
		Snippet: req.Snippet,
	}
}

func rightPaneOwnsFileFindShortcut(m *Model) bool {
	if m == nil || !m.RightPaneOpen {
		return false
	}
	if m.Sizes != nil && m.Sizes.Workspace != nil && m.Sizes.Workspace.Root != nil {
		if n := m.Sizes.Workspace.Root.find(m.Sizes.Workspace.Active); n != nil {
			if n.paneBoxFocused {
				return true
			}
			if n.Kind == "files" && ((n.Files != nil && n.Files.Selected != "") || (m.SelectedFile != nil && *m.SelectedFile != "")) {
				return true
			}
		}
	}
	return m.SelectedFile != nil && *m.SelectedFile != ""
}

func allowChatFindShortcut(m *Model, paneTab string, conversationFocused bool) bool {
	if m == nil || m.ShortcutInputCaptured || m.ActivePanel != "" || m.GroupRoom || paneTab == "trajectory" {
		return false
	}
	if conversationFocused {
		return true
	}
	return !rightPaneOwnsFileFindShortcut(m)
}
