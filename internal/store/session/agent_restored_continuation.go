package session

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"whaleisle/internal/dsh"
)

// RestoredAgentContinuation is a view of the currently attached reader. It is
// not persisted, and never stands in for a fresh Host grant at send time.
type RestoredAgentContinuation struct {
	HistoryReady bool
	CanVerify    bool
	Checking     bool
	Allowed      bool
	Failed       bool
}

type restoredAgentPromptCheck struct {
	ctx      context.Context
	cancel   context.CancelFunc
	endpoint dsh.Endpoint
	token    uint64
	checking bool
	allowed  bool
	failed   bool
}

func (s *Store) RestoredAgentContinuationView() RestoredAgentContinuation {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.agentRetainedRead
	if l == nil || !l.restoredReadOnly {
		return RestoredAgentContinuation{}
	}
	v := s.agentNavigation.view
	history := l.restoreVerified && s.retainedAgentReadValidLocked() && v.Process.Live && !v.Busy
	canVerify := history && l.address.Mode == "continuable" && s.restoredPromptOwnerCurrentLocked(l)
	out := RestoredAgentContinuation{HistoryReady: history, CanVerify: canVerify}
	if a := l.promptCheck; a != nil {
		out.Checking = canVerify && a.checking && a.ctx.Err() == nil
		out.Allowed = s.restoredAgentPromptAllowedLocked(v.Token, v.Address)
		out.Failed = a.failed
	}
	return out
}

// VerifyRestoredAgentContinuation is an explicit, read-only operation. It
// rechecks the full lineage and follows the real Host's current access grants;
// it never activates a Session, submits anything, or adopts an older draft.
func (s *Store) VerifyRestoredAgentContinuation(token uint64, address AgentSessionAddress) bool {
	s.mu.Lock()
	l, a := s.beginRestoredAgentPromptCheckLocked(token, address)
	s.mu.Unlock()
	if a == nil {
		return false
	}
	s.fire()
	go s.watchRestoredAgentPromptGrant(l, a)
	return true
}

func (s *Store) beginRestoredAgentPromptCheckLocked(token uint64, address AgentSessionAddress) (*agentRetainedRead, *restoredAgentPromptCheck) {
	l := s.agentRetainedRead
	n := &s.agentNavigation
	if l == nil || !l.restoredReadOnly || !l.restoreVerified || n.view.Token != token ||
		n.view.Address != address || l.address != address || address.Mode != "continuable" ||
		!n.view.Process.Live || n.view.Busy || n.view.ActionBusy || !s.restoredPromptOwnerCurrentLocked(l) {
		return nil, nil
	}
	if a := l.promptCheck; a != nil && a.ctx.Err() == nil && (a.checking || a.allowed) {
		return nil, nil
	}
	l.cancelPromptCheck()
	ctx, cancel := context.WithCancel(l.ctx)
	a := &restoredAgentPromptCheck{ctx: ctx, cancel: cancel, endpoint: l.client.Endpoint, token: token, checking: true}
	l.promptCheck = a
	return l, a
}

// Lock order is the same as other retained-pane receipts: pane, then root.
func (s *Store) restoredPromptOwnerCurrentLocked(l *agentRetainedRead) bool {
	owner := s.agentNavigationOwner
	if l == nil || owner == nil || s.agentRetainedRead != l || l.ctx.Err() != nil || l.restoredScope == "" || l.restoredScope == "legacy" ||
		l.client == nil || l.mux == nil || l.client.Endpoint.Origin == "" || l.client.Endpoint != l.mux.Endpoint ||
		s.client != l.client || s.mux != l.mux || s.agentNavigation.view.Address != l.address ||
		s.agentNavigation.binding != s.planHistoryBinding || s.agentNavigation.generation != s.followGeneration ||
		s.selectedID != l.root || s.followGeneration != l.restoredFollow || s.agentNavigation.root != l.root {
		return false
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.agentRetainedReads[s.agentNavigationPaneID] != l || owner.agentNavigationPanes[s.agentNavigationPaneID] != s ||
		owner.client != l.client || owner.mux != l.mux || owner.selectedID != l.root ||
		owner.followGeneration != l.restoredFollow || owner.eventsGeneration != l.restoredHost ||
		owner.workspacePreferences.scope != l.restoredScope || !owner.workspaceReady || owner.workspaceErr != nil ||
		slices.Contains(owner.archivedSessionIDs, l.root) || slices.Contains(owner.archivedSessionIDs, l.address.ChildSessionID) {
		return false
	}
	// The pinned Host resumes a child through its live tree root. The child's
	// direct creator may be cold; the freshly verified lineage still owns it.
	for _, item := range owner.items {
		if item.SessionID == l.root {
			return item.AgentAvailable && item.Origin != "subagent" && item.SubagentIdentity == nil
		}
	}
	return false
}

func (s *Store) restoredAgentPromptAllowedLocked(token uint64, address AgentSessionAddress) bool {
	l := s.agentRetainedRead
	if l == nil || !l.restoredReadOnly || !l.restoreVerified || l.address != address || address.Mode != "continuable" {
		return false
	}
	a := l.promptCheck
	v := s.agentNavigation.view
	return a != nil && a.allowed && a.ctx.Err() == nil && a.endpoint == l.client.Endpoint &&
		a.token == token && v.Token == token && v.Address == address && !v.Busy && v.Process.Live &&
		s.restoredPromptOwnerCurrentLocked(l)
}

func (l *agentRetainedRead) cancelPromptCheck() {
	if l != nil && l.promptCheck != nil {
		l.promptCheck.cancel()
		l.promptCheck = nil
	}
}

func (s *Store) publishRestoredAgentPromptCheck(l *agentRetainedRead, a *restoredAgentPromptCheck, allow bool) bool {
	s.mu.Lock()
	if s.agentRetainedRead != l || l.promptCheck != a || !allow && a.failed {
		s.mu.Unlock()
		return false
	}
	allow = allow && a.ctx.Err() == nil && a.endpoint == l.client.Endpoint && s.agentNavigation.view.Token == a.token &&
		s.agentNavigation.view.Process.Live && !s.agentNavigation.view.Busy && s.restoredPromptOwnerCurrentLocked(l)
	a.allowed, a.checking, a.failed = allow, false, !allow
	if !allow {
		a.cancel() // revokes every pending explicit action bound to this proof
	}
	s.mu.Unlock()
	s.fire()
	return allow
}

func (s *Store) watchRestoredAgentPromptGrant(l *agentRetainedRead, a *restoredAgentPromptCheck) {
	// Only the initial read has a deadline; access remains tied to the
	// logical stream after its baseline and is canceled with the pane.
	opening, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	var stream *dsh.Stream
	defer func() {
		s.publishRestoredAgentPromptCheck(l, a, false)
		if stream != nil {
			stream.Cancel()
		}
	}()
	if err := verifyRestoredAgentLineage(opening, l, true); err != nil {
		return
	}
	var err error
	stream, err = l.mux.Open(a.ctx, "remoteAccess/follow", map[string]any{"args": map[string]any{}})
	if err != nil {
		return
	}
	raw, err := stream.Recv(opening)
	cancel()
	if err != nil || !restoredPromptBaselineAllows(raw, l.address.ChildSessionID) ||
		!s.publishRestoredAgentPromptCheck(l, a, true) {
		return
	}
	for {
		raw, err := stream.Recv(a.ctx)
		if err != nil || !restoredPromptGrantStillAllowed(raw, l.address.ChildSessionID) {
			return
		}
	}
}

// The watcher makes revocation visible, but it is not a write capability:
// Recv can be one frame behind a reconnect/revocation. A Send gesture obtains
// a fresh baseline with the authenticated caller before invoking prompt.
func recheckRestoredAgentPromptGrant(ctx context.Context, l *agentRetainedRead) error {
	stream, err := l.mux.Open(ctx, "remoteAccess/follow", map[string]any{"args": map[string]any{}})
	if err != nil {
		return err
	}
	defer stream.Cancel()
	raw, err := stream.Recv(ctx)
	if err != nil {
		return err
	}
	if !restoredPromptBaselineAllows(raw, l.address.ChildSessionID) {
		return errors.New("child follow-up permission is no longer available")
	}
	return nil
}

type childPromptResource struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}
type childPromptGrant struct {
	Resource childPromptResource `json:"resource"`
	Actions  []string            `json:"actions"`
}

func restoredPromptBaselineAllows(raw json.RawMessage, childID string) bool {
	var v struct {
		Type   string             `json:"type"`
		Owner  *bool              `json:"owner"`
		Grants []childPromptGrant `json:"grants"`
	}
	if childID == "" || json.Unmarshal(raw, &v) != nil || v.Type != "baseline" || v.Owner == nil {
		return false
	}
	if *v.Owner {
		return len(v.Grants) == 0 // actual typed owner baseline, not an inferred owner
	}
	exact := childPromptResource{Kind: "session", ID: childID}
	for _, grant := range v.Grants {
		if grant.Resource == exact {
			return slices.Contains(grant.Actions, "subagents/prompt")
		}
	}
	return false
}

func restoredPromptGrantStillAllowed(raw json.RawMessage, childID string) bool {
	var v struct {
		Type     string               `json:"type"`
		Grant    *childPromptGrant    `json:"grant"`
		Resource *childPromptResource `json:"resource"`
	}
	exact := childPromptResource{Kind: "session", ID: childID}
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	switch v.Type {
	case "upsert":
		return v.Grant != nil && v.Grant.Resource.Kind != "" &&
			(v.Grant.Resource != exact || slices.Contains(v.Grant.Actions, "subagents/prompt"))
	case "remove":
		return v.Resource != nil && v.Resource.Kind != "" && *v.Resource != exact
	default:
		return false
	}
}
