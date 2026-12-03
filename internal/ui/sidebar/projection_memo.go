package sidebar

import (
	"slices"
	"unsafe"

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

const sidebarExactItemsLimit = 64
const sidebarExactWorkspacesLimit = 32

// sidebarItemsSig detects slice replacement and in-place item edits on
// hand-assembled ViewStates without valid store projection keys.
type sidebarItemsSig struct {
	ptr    uintptr
	length int
	exact  bool
	items  []sidebarItemSig
	cursor int
}

func captureSidebarItemsSig(items []session.Item) sidebarItemsSig {
	n := len(items)
	sig := sidebarItemsSig{length: n}
	if n == 0 {
		sig.exact = true
		return sig
	}
	sig.ptr = uintptr(unsafe.Pointer(unsafe.SliceData(items)))
	sig.items = make([]sidebarItemSig, n)
	for i := range items {
		sig.items[i] = captureSidebarItemSig(&items[i])
	}
	sig.exact = n <= sidebarExactItemsLimit
	return sig
}

func (s *sidebarItemsSig) matches(items []session.Item) bool {
	n := len(items)
	if s.length != n {
		return false
	}
	if n == 0 {
		return true
	}
	if s.exact {
		for i := range items {
			if !s.items[i].matches(&items[i]) {
				return false
			}
		}
		return true
	}
	for i := 0; i < 2; i++ {
		if !s.items[i].matches(&items[i]) {
			return false
		}
	}
	for i := n - 2; i < n; i++ {
		if !s.items[i].matches(&items[i]) {
			return false
		}
	}
	span := n - 4
	for step := 1; step <= 2; step++ {
		idx := 2 + span*step/3
		if !s.items[idx].matches(&items[idx]) {
			return false
		}
	}
	start := s.cursor
	if start < 0 || start >= span {
		start = 0
	}
	count := min(2, span)
	for j := 0; j < count; j++ {
		idx := 2 + (start+j)%span
		if !s.items[idx].matches(&items[idx]) {
			return false
		}
	}
	s.cursor = (start + count) % span
	return true
}

type sidebarWorkspaceSig struct {
	id         string
	title      string
	path       string
	createdAt  string
	updatedAt  string
	sessionsN  int
	sessionsP  uintptr
	firstID    string
	lastID     string
	sessionIDs []string
}

func captureSidebarWorkspaceSig(ws *session.WorkspaceRow) sidebarWorkspaceSig {
	sig := sidebarWorkspaceSig{
		id:        ws.WorkspaceID,
		title:     ws.Title,
		path:      ws.Path,
		createdAt: ws.CreatedAt,
		updatedAt: ws.UpdatedAt,
		sessionsN: len(ws.SessionIDs),
	}
	if len(ws.SessionIDs) > 0 {
		sig.sessionsP = uintptr(unsafe.Pointer(unsafe.SliceData(ws.SessionIDs)))
		sig.firstID = ws.SessionIDs[0]
		sig.lastID = ws.SessionIDs[len(ws.SessionIDs)-1]
		if len(ws.SessionIDs) <= 64 {
			sig.sessionIDs = slices.Clone(ws.SessionIDs)
		}
	}
	return sig
}

func (s sidebarWorkspaceSig) matches(ws *session.WorkspaceRow) bool {
	if s.id != ws.WorkspaceID ||
		s.title != ws.Title ||
		s.path != ws.Path ||
		s.createdAt != ws.CreatedAt ||
		s.updatedAt != ws.UpdatedAt ||
		s.sessionsN != len(ws.SessionIDs) {
		return false
	}
	if s.sessionsN == 0 {
		return true
	}
	if s.sessionIDs != nil {
		return slices.Equal(s.sessionIDs, ws.SessionIDs)
	}
	return s.firstID == ws.SessionIDs[0] &&
		s.lastID == ws.SessionIDs[len(ws.SessionIDs)-1] &&
		s.sessionsP == uintptr(unsafe.Pointer(unsafe.SliceData(ws.SessionIDs)))
}

type sidebarWorkspacesSig struct {
	length int
	exact  bool
	rows   []sidebarWorkspaceSig
	cursor int
}

func captureSidebarWorkspacesSig(workspaces []session.WorkspaceRow) sidebarWorkspacesSig {
	n := len(workspaces)
	sig := sidebarWorkspacesSig{length: n}
	if n == 0 {
		sig.exact = true
		return sig
	}
	sig.rows = make([]sidebarWorkspaceSig, n)
	for i := range workspaces {
		sig.rows[i] = captureSidebarWorkspaceSig(&workspaces[i])
	}
	sig.exact = n <= sidebarExactWorkspacesLimit
	return sig
}

func (s *sidebarWorkspacesSig) matches(workspaces []session.WorkspaceRow) bool {
	n := len(workspaces)
	if s.length != n {
		return false
	}
	if n == 0 {
		return true
	}
	if s.exact {
		for i := range workspaces {
			if !s.rows[i].matches(&workspaces[i]) {
				return false
			}
		}
		return true
	}
	for i := 0; i < 2; i++ {
		if !s.rows[i].matches(&workspaces[i]) {
			return false
		}
	}
	for i := n - 2; i < n; i++ {
		if !s.rows[i].matches(&workspaces[i]) {
			return false
		}
	}
	span := n - 4
	for step := 1; step <= 2; step++ {
		idx := 2 + span*step/3
		if !s.rows[idx].matches(&workspaces[idx]) {
			return false
		}
	}
	start := s.cursor
	if start < 0 || start >= span {
		start = 0
	}
	count := min(2, span)
	for j := 0; j < count; j++ {
		idx := 2 + (start+j)%span
		if !s.rows[idx].matches(&workspaces[idx]) {
			return false
		}
	}
	s.cursor = (start + count) % span
	return true
}

type sidebarStringListSig struct {
	length  int
	ptr     uintptr
	exact   []string
	firstID string
	lastID  string
}

func captureSidebarStringListSig(values []string) sidebarStringListSig {
	n := len(values)
	sig := sidebarStringListSig{length: n}
	if n == 0 {
		return sig
	}
	sig.ptr = uintptr(unsafe.Pointer(unsafe.SliceData(values)))
	sig.firstID = values[0]
	sig.lastID = values[n-1]
	if n <= sidebarExactItemsLimit {
		sig.exact = slices.Clone(values)
	}
	return sig
}

func (s sidebarStringListSig) matches(values []string) bool {
	n := len(values)
	if s.length != n {
		return false
	}
	if n == 0 {
		return true
	}
	if s.exact != nil {
		return slices.Equal(s.exact, values)
	}
	return s.firstID == values[0] &&
		s.lastID == values[n-1] &&
		s.ptr == uintptr(unsafe.Pointer(unsafe.SliceData(values)))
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
