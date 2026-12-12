package session

// ProjectionKey names the store revision a view was projected from. Views with
// the same valid key carry identical Messages and WorkflowRuns: the store
// projects its cache once per revision and never edits it afterwards. A
// read-only projection derived only from those fields may therefore be reused
// across frames under the key. Views assembled by hand have the zero key.
//
// Keys compare by identity (==), while reflect.DeepEqual still treats two views
// with equal fields as equal: each revision owns a distinct token whose
// content is always zero.
type ProjectionKey struct {
	token *projectionToken
}

// WithoutProjectionKeys returns the view with its store revision keys cleared.
// A Snapshot copy may be edited freely, but it keeps the keys of the revision it
// was cut from; once its Messages, WorkflowRuns, Items or Workspaces differ from
// that revision the keys no longer describe it, and a memo that trusts them would
// serve the projection of the unedited view. Call it on a copy after editing it.
func (v ViewState) WithoutProjectionKeys() ViewState {
	v.projection, v.historyProjection, v.rosterProjection, v.durableHistoryProjection = ProjectionKey{}, ProjectionKey{}, ProjectionKey{}, ProjectionKey{}
	v.QuestionProjection.key = ProjectionKey{}
	v.durableHistorySessionID, v.durableHistoryBinding, v.durableHistoryMsgLen = "", "", 0
	return v
}

// projectionToken has a non-zero size so every allocation has its own address.
type projectionToken struct{ _ byte }

func (k ProjectionKey) Valid() bool { return k.token != nil }

// ProjectionKey reports the store revision this view was projected from.
func (v ViewState) ProjectionKey() ProjectionKey { return v.projection }

// HistoryProjectionKey reports the message/workflow history revision this view
// was projected from. Unlike ProjectionKey, it remains stable across store
// mutations that do not alter Messages or WorkflowRuns.
func (v ViewState) HistoryProjectionKey() ProjectionKey {
	if v.historyProjection.Valid() {
		return v.historyProjection
	}
	return v.projection
}

// DurableHistoryProjectionKey reports the durable (non-streaming) history
// revision this view was projected from. Unlike HistoryProjectionKey, it stays
// stable across streaming chunks that only mutate the volatile tail row and do
// not alter any settled durable message or its recorded timing.
func (v ViewState) DurableHistoryProjectionKey() ProjectionKey {
	if v.durableHistoryProjection.Valid() &&
		v.SelectedID == v.durableHistorySessionID &&
		v.PlanHistoryBinding == v.durableHistoryBinding &&
		v.MessageCount() == v.durableHistoryMsgLen {
		return v.durableHistoryProjection
	}
	return ProjectionKey{}
}

// RosterProjectionKey reports the workspace/session roster revision this view
// was projected from. Unlike ProjectionKey, it remains stable across streaming
// message deltas that do not alter Items, Workspaces, WorkspaceLayout, or selection.
func (v ViewState) RosterProjectionKey() ProjectionKey {
	if v.rosterProjection.Valid() {
		return v.rosterProjection
	}
	return v.projection
}

// projRevEntry binds a minted ProjectionKey token to its monotonic store
// viewRev without placing a non-zero integer inside ProjectionKey (which keeps
// reflect.DeepEqual treating equal-field ViewStates as equal).
type projRevEntry struct {
	token *projectionToken
	rev   uint64
}

// projectionKeyLocked names the revision being projected.
func (s *Store) projectionKeyLocked() ProjectionKey {
	if s.projectionToken == nil || s.projectionTokenRev != s.viewRev {
		s.projectionToken, s.projectionTokenRev = new(projectionToken), s.viewRev
		s.projRevRing[s.projRevHead%uint64(len(s.projRevRing))] = projRevEntry{
			token: s.projectionToken,
			rev:   s.viewRev,
		}
		s.projRevHead++
	}
	return ProjectionKey{token: s.projectionToken}
}

// ProjectionRevision returns the monotonic store revision for a ViewState's
// ProjectionKey. ok is false for hand-assembled zero keys; a valid token that
// has already been evicted from the bounded ring returns (0, true) so callers
// treat it as strictly older than any recently synced revision.
func (s *Store) ProjectionRevision(k ProjectionKey) (uint64, bool) {
	if k.token == nil {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := min(s.projRevHead, uint64(len(s.projRevRing)))
	for i := uint64(0); i < n; i++ {
		idx := (s.projRevHead - 1 - i) % uint64(len(s.projRevRing))
		if s.projRevRing[idx].token == k.token {
			return s.projRevRing[idx].rev, true
		}
	}
	return 0, true
}

func (s *Store) historyProjectionKeyLocked(changed bool) ProjectionKey {
	if s.historyProjectionToken == nil || changed {
		s.historyProjectionToken = new(projectionToken)
	}
	return ProjectionKey{token: s.historyProjectionToken}
}

func (s *Store) durableHistoryProjectionKeyLocked(changed bool) ProjectionKey {
	if s.durableHistoryProjectionToken == nil || changed {
		s.durableHistoryProjectionToken = new(projectionToken)
	}
	return ProjectionKey{token: s.durableHistoryProjectionToken}
}

func (s *Store) rosterProjectionKeyLocked(changed bool) ProjectionKey {
	if s.rosterProjectionToken == nil || changed {
		s.rosterProjectionToken = new(projectionToken)
	}
	return ProjectionKey{token: s.rosterProjectionToken}
}
