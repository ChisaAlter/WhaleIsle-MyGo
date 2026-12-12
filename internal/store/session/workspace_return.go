package session

import (
	"slices"

	"whaleisle/internal/dsh"
)

// WorkspaceReturn is a navigation receipt for an existing ordinary session,
// not permission to adopt a folder, create a session, or use the Project cwd.
type WorkspaceReturn struct {
	store                   *Store
	client                  *dsh.Client
	host, follow            uint64
	source, path, workspace string
	destination             string
	exclude                 []string
	title                   string
	allowUnlistedOrigin     bool
}

func (t *WorkspaceReturn) Title() string { return t.title }

// CaptureWorkspaceReturn only uses the live Host registry and session list.
// Prefer the remembered entry session if its Host cwd is still the exact
// registered folder. A fresh blank entry may not be listed in that group yet.
func (s *Store) CaptureWorkspaceReturn(source, path, preferred string, exclude []string) *WorkspaceReturn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selectedID != source || source == "" {
		return nil
	}
	workspace, title, id := s.workspaceReturnLocked(path, preferred, exclude, true)
	if id == "" {
		return nil
	}
	return &WorkspaceReturn{
		store: s, client: s.client, host: s.eventsGeneration, follow: s.followGeneration,
		source: source, path: path, workspace: workspace, destination: id,
		exclude: slices.Clone(exclude), title: title,
		allowUnlistedOrigin: id == preferred && !slices.Contains(s.workspaceMemberships[workspace].SessionIDs, id),
	}
}

func (s *Store) workspaceReturnLocked(folder, preferred string, exclude []string, allowUnlistedOrigin bool) (workspace, title, destination string) {
	key := hostPathKey(folder)
	if s.client == nil || !s.workspaceReady || s.workspaceErr != nil || key == "" || key == "." || key == hostPathKey(s.scratchCwd) {
		return "", "", ""
	}
	var row workspaceMembership
	for id, candidate := range s.workspaceMemberships {
		if id == "" || id == "::scratch" || hostPathKey(candidate.Path) != key {
			continue
		}
		if workspace != "" {
			return "", "", "" // Ambiguous authority is not a return destination.
		}
		workspace, row = id, candidate
	}
	if workspace == "" {
		return "", "", ""
	}
	title = row.Title
	members := make(map[string]bool, len(row.SessionIDs))
	for _, id := range row.SessionIDs {
		members[id] = true
	}
	var latest float64
	for _, item := range s.items {
		id := item.SessionID
		if id == "" || id == s.selectedID || !members[id] && !(allowUnlistedOrigin && id == preferred) || item.ParentID != "" || item.Presentation != nil ||
			item.SubagentIdentity != nil || hostPathKey(item.Cwd) != key || slices.Contains(exclude, id) || slices.Contains(s.archivedSessionIDs, id) {
			continue
		}
		if id == preferred {
			return workspace, title, id
		}
		if destination == "" || item.UpdatedAt > latest || item.UpdatedAt == latest && id < destination {
			destination, latest = id, item.UpdatedAt
		}
	}
	return workspace, title, destination
}

// Select verifies that the same Host, selected conversation, exact folder
// registration and destination session still own this action.
func (t *WorkspaceReturn) Select() bool {
	s := t.store
	s.mu.Lock()
	if s.client != t.client || s.eventsGeneration != t.host || s.followGeneration != t.follow || s.selectedID != t.source {
		s.mu.Unlock()
		return false
	}
	workspace, _, id := s.workspaceReturnLocked(t.path, t.destination, t.exclude, t.allowUnlistedOrigin)
	if workspace != t.workspace || id != t.destination {
		s.mu.Unlock()
		return false
	}
	s.expandWorkspaceGroupLocked(workspace)
	s.lastAction = ""
	s.selectSessionLocked(id)
	s.mu.Unlock()
	s.fire()
	s.refreshSelectedViews()
	return true
}
