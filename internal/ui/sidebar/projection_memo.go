package sidebar

import (
	"slices"

	"whaleisle/internal/store/session"
)

type sidebarItemSig struct {
	sessionID        string
	title            string
	origin           string
	parentID         string
	cwd              string
	blank            bool
	running          bool
	completionUnread bool
	pinned           bool
	agentAvailable   bool
	updatedAt        float64
	contactError     string
	formatStatus     string
	hasPresentation  bool
	presentation     session.SessionPresentation
}

func captureSidebarItemSig(it *session.Item) sidebarItemSig {
	sig := sidebarItemSig{
		sessionID:        it.SessionID,
		title:            it.Title,
		origin:           it.Origin,
		parentID:         it.ParentID,
		cwd:              it.Cwd,
		blank:            it.Blank,
		running:          it.Running,
		completionUnread: it.CompletionUnread,
		pinned:           it.Pinned,
		agentAvailable:   it.AgentAvailable,
		updatedAt:        it.UpdatedAt,
		contactError:     it.ContactError,
		formatStatus:     it.FormatStatus,
	}
	if it.Presentation != nil {
		sig.hasPresentation = true
		sig.presentation = *it.Presentation
	}
	return sig
}

func (s sidebarItemSig) matches(it *session.Item) bool {
	if s.sessionID != it.SessionID ||
		s.title != it.Title ||
		s.origin != it.Origin ||
		s.parentID != it.ParentID ||
		s.cwd != it.Cwd ||
		s.blank != it.Blank ||
		s.running != it.Running ||
		s.completionUnread != it.CompletionUnread ||
		s.pinned != it.Pinned ||
		s.agentAvailable != it.AgentAvailable ||
		s.updatedAt != it.UpdatedAt ||
		s.contactError != it.ContactError ||
		s.formatStatus != it.FormatStatus {
		return false
	}
	if s.hasPresentation != (it.Presentation != nil) {
		return false
	}
	return !s.hasPresentation || s.presentation == *it.Presentation
}

// sidebarItemsSig detects slice replacement and in-place item edits on
// hand-assembled ViewStates without valid store projection keys.
type sidebarItemsSig struct {
	length int
	items  []sidebarItemSig
}

func captureSidebarItemsSig(items []session.Item) sidebarItemsSig {
	n := len(items)
	sig := sidebarItemsSig{length: n}
	if n == 0 {
		return sig
	}
	sig.items = make([]sidebarItemSig, n)
	for i := range items {
		sig.items[i] = captureSidebarItemSig(&items[i])
	}
	return sig
}

func (s *sidebarItemsSig) matches(items []session.Item) bool {
	if s.length != len(items) {
		return false
	}
	for i := range items {
		if !s.items[i].matches(&items[i]) {
			return false
		}
	}
	return true
}

type sidebarWorkspaceSig struct {
	id         string
	title      string
	path       string
	createdAt  string
	updatedAt  string
	sessionIDs []string
}

func captureSidebarWorkspaceSig(ws *session.WorkspaceRow) sidebarWorkspaceSig {
	return sidebarWorkspaceSig{
		id:         ws.WorkspaceID,
		title:      ws.Title,
		path:       ws.Path,
		createdAt:  ws.CreatedAt,
		updatedAt:  ws.UpdatedAt,
		sessionIDs: slices.Clone(ws.SessionIDs),
	}
}

func (s sidebarWorkspaceSig) matches(ws *session.WorkspaceRow) bool {
	return s.id == ws.WorkspaceID &&
		s.title == ws.Title &&
		s.path == ws.Path &&
		s.createdAt == ws.CreatedAt &&
		s.updatedAt == ws.UpdatedAt &&
		slices.Equal(s.sessionIDs, ws.SessionIDs)
}

type sidebarWorkspacesSig struct {
	length int
	rows   []sidebarWorkspaceSig
}

func captureSidebarWorkspacesSig(workspaces []session.WorkspaceRow) sidebarWorkspacesSig {
	n := len(workspaces)
	sig := sidebarWorkspacesSig{length: n}
	if n == 0 {
		return sig
	}
	sig.rows = make([]sidebarWorkspaceSig, n)
	for i := range workspaces {
		sig.rows[i] = captureSidebarWorkspaceSig(&workspaces[i])
	}
	return sig
}

func (s *sidebarWorkspacesSig) matches(workspaces []session.WorkspaceRow) bool {
	if s.length != len(workspaces) {
		return false
	}
	for i := range workspaces {
		if !s.rows[i].matches(&workspaces[i]) {
			return false
		}
	}
	return true
}

type sidebarStringListSig struct {
	values []string
}

func captureSidebarStringListSig(values []string) sidebarStringListSig {
	return sidebarStringListSig{values: slices.Clone(values)}
}

func (s sidebarStringListSig) matches(values []string) bool {
	return slices.Equal(s.values, values)
}

func cloneBoolMap(src map[string]bool) map[string]bool {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]bool, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func sameBoolMap(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || bv != v {
			return false
		}
	}
	return true
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func sameStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || bv != v {
			return false
		}
	}
	return true
}

func cloneSubagentMap(src map[string]session.SidebarSubagentActivity) map[string]session.SidebarSubagentActivity {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]session.SidebarSubagentActivity, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func sameSubagentMap(a, b map[string]session.SidebarSubagentActivity) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || bv != v {
			return false
		}
	}
	return true
}

func cloneStringSliceMap(src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string][]string, len(src))
	for k, v := range src {
		dst[k] = slices.Clone(v)
	}
	return dst
}

func sameStringSliceMap(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || !slices.Equal(v, bv) {
			return false
		}
	}
	return true
}

type sidebarSnapshotSig struct {
	rosterKey       session.ProjectionKey
	selectedID      string
	scratchCwd      string
	selectedCwd     string
	groupBy         string
	orderBy         string
	archivedFilter  string
	hostGeneration  uint64
	reordering      bool
	prefError       string
	layoutError     string
	collapsed       map[string]bool
	sessionOrders   map[string][]string
	items           sidebarItemsSig
	workspaces      sidebarWorkspacesSig
	pinned          sidebarStringListSig
	archived        sidebarStringListSig
	includeSubagent bool
	subagent        map[string]session.SidebarSubagentActivity
}

func captureSidebarSnapshotSig(snap session.ViewState, includeSubagent bool) sidebarSnapshotSig {
	sig := sidebarSnapshotSig{
		rosterKey:       snap.RosterProjectionKey(),
		selectedID:      snap.SelectedID,
		scratchCwd:      snap.ScratchCwd,
		selectedCwd:     snap.SelectedCwd,
		groupBy:         snap.WorkspaceLayout.GroupBy,
		orderBy:         snap.WorkspaceLayout.OrderBy,
		archivedFilter:  snap.WorkspaceLayout.ArchivedFilter,
		hostGeneration:  snap.WorkspaceLayout.HostGeneration,
		reordering:      snap.WorkspaceLayout.Reordering,
		prefError:       snap.WorkspaceLayout.PreferenceError,
		layoutError:     snap.WorkspaceLayout.Error,
		includeSubagent: includeSubagent,
	}
	if includeSubagent {
		sig.subagent = cloneSubagentMap(snap.SidebarSubagentActivity)
	}
	if sig.rosterKey.Valid() {
		sig.items.length = len(snap.Items)
		sig.workspaces.length = len(snap.Workspaces)
		return sig
	}
	sig.collapsed = cloneBoolMap(snap.WorkspaceLayout.Collapsed)
	sig.sessionOrders = cloneStringSliceMap(snap.WorkspaceLayout.SessionOrders)
	sig.items = captureSidebarItemsSig(snap.Items)
	sig.workspaces = captureSidebarWorkspacesSig(snap.Workspaces)
	sig.pinned = captureSidebarStringListSig(snap.PinnedSessionIDs)
	sig.archived = captureSidebarStringListSig(snap.ArchivedSessionIDs)
	return sig
}

func (s *sidebarSnapshotSig) matches(snap session.ViewState) bool {
	key := snap.RosterProjectionKey()
	if s.rosterKey != key {
		return false
	}
	if s.selectedID != snap.SelectedID ||
		s.scratchCwd != snap.ScratchCwd ||
		s.selectedCwd != snap.SelectedCwd ||
		s.groupBy != snap.WorkspaceLayout.GroupBy ||
		s.orderBy != snap.WorkspaceLayout.OrderBy ||
		s.archivedFilter != snap.WorkspaceLayout.ArchivedFilter ||
		s.hostGeneration != snap.WorkspaceLayout.HostGeneration ||
		s.reordering != snap.WorkspaceLayout.Reordering ||
		s.prefError != snap.WorkspaceLayout.PreferenceError ||
		s.layoutError != snap.WorkspaceLayout.Error {
		return false
	}
	if s.includeSubagent && !sameSubagentMap(s.subagent, snap.SidebarSubagentActivity) {
		return false
	}
	if key.Valid() {
		return s.items.length == len(snap.Items) && s.workspaces.length == len(snap.Workspaces)
	}
	if !sameBoolMap(s.collapsed, snap.WorkspaceLayout.Collapsed) ||
		!sameStringSliceMap(s.sessionOrders, snap.WorkspaceLayout.SessionOrders) ||
		!s.pinned.matches(snap.PinnedSessionIDs) ||
		!s.archived.matches(snap.ArchivedSessionIDs) ||
		!s.items.matches(snap.Items) ||
		!s.workspaces.matches(snap.Workspaces) {
		return false
	}
	return true
}
