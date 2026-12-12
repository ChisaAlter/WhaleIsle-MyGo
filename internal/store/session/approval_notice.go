package session

import (
	"slices"

	"whaleisle/internal/dsh"
)

// CanReviewApprovalInSession validates the current authoritative roster, not
// cached or injected presentation data. This route is for ordinary top-level
// sessions only; a child or managed conversation needs its own live address.
func (s *Store) CanReviewApprovalInSession(client *dsh.Client, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.approvalReviewSessionLocked(client, id)
}

func (s *Store) approvalReviewSessionLocked(client *dsh.Client, id string) bool {
	if client == nil || id == "" || s.client != client || s.mux == nil || s.eventsGeneration == 0 ||
		s.listAuthoritativeHost != s.eventsGeneration || s.listLoading || s.listErr != nil ||
		!s.workspaceReady || s.workspaceReadyHost != s.eventsGeneration || s.workspaceErr != nil ||
		slices.Contains(s.archivedSessionIDs, id) {
		return false
	}
	for _, item := range s.items {
		if item.SessionID == id {
			return item.ParentID == "" && item.Origin != "subagent" && item.SubagentIdentity == nil &&
				!isPluginOwnedSession(item) && (item.Presentation == nil || item.Presentation.Composer != "managed")
		}
	}
	return false
}

// SelectApprovalReviewSession admits the explicit user navigation under the
// same roster/Host lock as selection. It never answers or changes approval policy.
func (s *Store) SelectApprovalReviewSession(client *dsh.Client, id string) bool {
	s.mu.Lock()
	if !s.approvalReviewSessionLocked(client, id) {
		s.mu.Unlock()
		return false
	}
	if s.selectedID == id {
		s.selectedAuto = false
		s.mu.Unlock()
		return true
	}
	s.lastAction = ""
	s.selectSessionLocked(id)
	s.mu.Unlock()
	s.fire()
	s.refreshSelectedViews()
	return true
}
