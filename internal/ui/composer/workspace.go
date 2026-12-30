package composer

import (
	"strings"
	"whaleisle/internal/store/session"
)

// presentationOwnerIsManaged mirrors the owner prefixes keyed on by sidebar
// and panel surfaces. The catalog-managed set ("dshbot:", "dshbot-group:")
// is byte-identical with internal/desktop/bots/hostsession.go — those owners
// are wire constants of the session presentation contract. A managed home
// session binds its cwd at creation (workspace or scratch), so it never
// passes through workspace admission.
func presentationOwnerIsManaged(owner string) bool {
	return owner == "dsh-whale:assistant" ||
		strings.HasPrefix(owner, "dshbot:") ||
		strings.HasPrefix(owner, "dshbot-group:")
}

// RequiresWorkspace follows ConversationContent's inert posture. A ready list
// is authoritative: a deleted workspace must not be resurrected from its cwd.
// While that list opens, the selected Session's cwd bridges its chip label.
func RequiresWorkspace(snap session.ViewState, hero bool) bool {
	if snap.SelectedID == "" {
		return true
	}
	if !hero || strings.HasPrefix(snap.SelectedID, "session-whale-") {
		return false
	}
	for _, item := range snap.Items {
		if item.SessionID == snap.SelectedID && item.Presentation != nil && presentationOwnerIsManaged(item.Presentation.Owner) {
			return false
		}
	}
	for _, workspace := range snap.Workspaces {
		for _, id := range workspace.SessionIDs {
			if id == snap.SelectedID {
				return false
			}
		}
	}
	if snap.WorkspaceReady && snap.ScratchCwd != "" && snap.SelectedCwd == snap.ScratchCwd {
		return false
	}
	// The workspace SessionIDs roster can lag a just-created Session by a
	// frame; a resolved cwd under a still-registered workspace root is
	// ownership evidence, not a deleted workspace resurrected from its cwd.
	if snap.WorkspaceReady && snap.SelectedCwd != "" {
		cwd := session.HostPathKey(snap.SelectedCwd)
		for _, workspace := range snap.Workspaces {
			if workspace.Path != "" && session.HostPathKey(workspace.Path) == cwd {
				return false
			}
		}
	}
	return snap.WorkspaceReady || snap.SelectedCwd == ""
}
