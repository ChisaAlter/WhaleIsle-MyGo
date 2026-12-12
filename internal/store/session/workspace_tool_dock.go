package session

import (
	"slices"

	"whaleisle/internal/dsh"
)

// WorkspaceToolDockOwner is a comparable, read-only snapshot of the current
// selected scope. It cannot select a session, fetch files, or run a tool.
type WorkspaceToolDockOwner struct {
	SessionID, HostScope string
	WorkspaceTools       bool
	host, follow         uint64
	workspace, cwd       string
}

// DockLayoutKey is only a display preference namespace; it grants no
// authority and intentionally excludes connection and follow generations.
// A Bot without a registered workspace gets a separate session layout.
func (o WorkspaceToolDockOwner) DockLayoutKey() string {
	if o.HostScope == "" || o.SessionID == "" {
		return ""
	}
	if o.workspace != "" {
		return preferenceHash("desktop-tool-dock-workspace", o.workspace, o.cwd)
	}
	return preferenceHash("desktop-tool-dock-session", o.SessionID, o.cwd)
}

// CaptureWorkspaceToolDock binds a floating view to the exact selected row
// and attached client, not merely to an endpoint or a same-named directory.
// An ungrouped Bot may display its own saved panels but is not granted the
// workspace tool routes on that basis.
func (s *Store) CaptureWorkspaceToolDock(client *dsh.Client) (WorkspaceToolDockOwner, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client == nil || s.client != client || !s.workspaceReady || s.workspaceErr != nil ||
		s.selectedID == "" || s.workspacePreferences.scope == "" || slices.Contains(s.archivedSessionIDs, s.selectedID) {
		return WorkspaceToolDockOwner{}, false
	}
	for _, row := range s.items {
		if row.SessionID != s.selectedID {
			continue
		}
		if row.ParentID != "" || row.Origin == "subagent" || row.SubagentIdentity != nil {
			return WorkspaceToolDockOwner{}, false
		}
		owner := WorkspaceToolDockOwner{SessionID: s.selectedID, HostScope: s.workspacePreferences.scope,
			host: s.eventsGeneration, follow: s.followGeneration, cwd: hostPathKey(row.Cwd)}
		registered := false
		for id, workspace := range s.workspaceMemberships {
			if !slices.Contains(workspace.SessionIDs, row.SessionID) {
				continue
			}
			if registered || id == "" || owner.cwd == "" || owner.cwd != hostPathKey(workspace.Path) {
				return WorkspaceToolDockOwner{}, false
			}
			registered = true
			owner.workspace = preferenceHash("desktop-tool-dock", id, workspace.Path, workspace.CreatedAt)
		}
		scratch := !registered && owner.cwd != "" && owner.cwd == hostPathKey(s.scratchCwd)
		if scratch {
			owner.workspace = "scratch"
		}
		owner.WorkspaceTools = (registered || scratch) && !row.Blank && isWorkspaceTabConversation(row)
		return owner, true
	}
	return WorkspaceToolDockOwner{}, false
}
