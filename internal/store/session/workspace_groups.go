package session

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"
	"whaleisle/internal/dsh/api"
)

type WorkspaceLayoutState struct {
	SessionOrders   map[string][]string
	HostGeneration  uint64
	PreferenceError string
	GroupBy         string
	OrderBy         string
	ArchivedFilter  string
	Collapsed       map[string]bool
	Reordering      bool
	Error           string
}
type workspaceLayoutState struct {
	view    WorkspaceLayoutState
	request uint64
}

func (s *Store) workspaceLayoutLocked() WorkspaceLayoutState {
	out := s.workspaceLayout.view
	out.SessionOrders = cloneSessionOrders(out.SessionOrders)
	out.HostGeneration = s.eventsGeneration
	if out.GroupBy == "" {
		out.GroupBy = "workspace"
	}
	if out.OrderBy == "" {
		out.OrderBy = "updated"
	}
	if out.ArchivedFilter != "show" && out.ArchivedFilter != "only" {
		out.ArchivedFilter = "default"
	}
	out.Collapsed = make(map[string]bool, len(s.workspaceLayout.view.Collapsed))
	for id, v := range s.workspaceLayout.view.Collapsed {
		out.Collapsed[id] = v
	}
	return out
}
func (s *Store) SetWorkspaceGrouping(mode string) {
	if mode != "workspace" && mode != "workspace-tree" && mode != "flat" {
		return
	}
	s.mu.Lock()
	s.workspaceLayout.view.GroupBy = mode
	s.workspacePreferencesChangedLocked("group", "")
	s.mu.Unlock()
	s.fire()
}
func (s *Store) SetWorkspaceOrdering(mode string) {
	if mode != "manual" && mode != "updated" {
		return
	}
	s.mu.Lock()
	changed := s.setWorkspaceOrderingLocked(mode)
	s.mu.Unlock()
	if changed {
		s.fire()
	}
}
func (s *Store) ToggleWorkspaceGroup(id string) {
	s.mu.Lock()
	if s.workspaceLayout.view.Collapsed == nil {
		s.workspaceLayout.view.Collapsed = map[string]bool{}
	}
	snap := ViewState{Items: s.items, SelectedID: s.selectedID, ScratchCwd: s.scratchCwd,
		Workspaces: s.workspaceRowsLocked(), WorkspaceMembers: s.workspaceMembersLocked(), WorkspaceLayout: s.workspaceLayoutLocked()}
	s.workspaceLayout.view.Collapsed[id] = !WorkspaceGroupCollapsed(snap, id)
	s.workspacePreferencesChangedLocked("collapsed", id)
	s.mu.Unlock()
	s.fire()
}
func (s *Store) resetWorkspaceLayoutHostLocked() {
	s.invalidateViewLocked()
	s.resetWorkspacePreferencesHostLocked()
	s.workspaceLayout.request++
	s.workspaceLayout.view.Collapsed = nil
	s.workspaceLayout.view.Reordering = false
	s.workspaceLayout.view.Error = ""
}
func (s *Store) reorderWorkspace(ctx context.Context, id, beforeID string) {
	s.reorderWorkspaceForHost(ctx, 0, id, beforeID)
}
func (s *Store) reorderWorkspaceForHost(ctx context.Context, expectedGeneration uint64, id, beforeID string) {
	id = strings.TrimSpace(id)
	beforeID = strings.TrimSpace(beforeID)
	s.mu.Lock()
	client, generation := s.client, s.eventsGeneration
	if (expectedGeneration != 0 && expectedGeneration != generation) || client == nil || !s.workspaceReady || s.workspaceLayout.view.Reordering || id == "" || id == beforeID || ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if _, ok := s.workspaceMemberships[id]; !ok {
		s.mu.Unlock()
		return
	}
	if beforeID != "" {
		if _, ok := s.workspaceMemberships[beforeID]; !ok {
			s.mu.Unlock()
			return
		}
	}
	s.workspaceLayout.request++
	token := s.workspaceLayout.request
	s.workspaceLayout.view.Reordering = true
	s.workspaceLayout.view.Error = ""
	s.mu.Unlock()
	s.fire()
	go func() {
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		req := api.WorkspaceInsertBeforeRequest{WorkspaceId: id}
		if beforeID != "" {
			req.BeforeWorkspaceId = &beforeID
		}
		var out api.WorkspaceOrderValue
		err := client.Call(callCtx, "workspace/insertBefore", map[string]any{"request": req}, &out)
		s.mu.Lock()
		if s.client != client || s.eventsGeneration != generation || s.workspaceLayout.request != token {
			s.mu.Unlock()
			return
		}
		s.workspaceLayout.view.Reordering = false
		if err == nil && out.WorkspaceIds == nil {
			err = errors.New("Host returned no workspace order")
		}
		if err != nil {
			s.workspaceLayout.view.Error = faultText("workspaceOrder", err)
		} else {
			s.workspaceOrder = append([]string(nil), out.WorkspaceIds...)
			s.signalWorkspaceLocked()
		}
		s.invalidateViewLocked()
		s.mu.Unlock()
		s.fire()
	}()
}

// WorkspaceGroup always uses Host membership, never guesses membership from cwd.
// ParentID is a registered ancestor, derived lexically from canonical Host paths.
type WorkspaceGroup struct {
	Key       string
	Kind      string
	Workspace WorkspaceRow
	ParentID  string
	Depth     int
	Items     []Item
}
type WorkspaceSessionRow struct {
	Item  Item
	Depth int
}

const PinnedWorkspaceGroup = "::pinned"

func hostPathKey(p string) string {
	p = strings.TrimSpace(p)
	windows := strings.Contains(p, `\`) || (len(p) >= 2 && p[1] == ':')
	if windows {
		p = strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	}
	if p == "" {
		return ""
	}
	return path.Clean(p)
}
func registeredWorkspaceParents(rows []WorkspaceRow) map[string]string {
	if len(rows) <= 1 {
		return nil
	}
	keys := make([]string, len(rows))
	prefixes := make([]string, len(rows))
	for i, row := range rows {
		k := hostPathKey(row.Path)
		keys[i] = k
		if k != "" {
			prefixes[i] = strings.TrimRight(k, "/") + "/"
		}
	}
	var parents map[string]string
	for i, row := range rows {
		child := keys[i]
		longest := 0
		for j, candidate := range rows {
			if candidate.WorkspaceID == row.WorkspaceID {
				continue
			}
			parent := keys[j]
			prefix := prefixes[j]
			if parent != "" && child != parent && strings.HasPrefix(child, prefix) && len(parent) > longest {
				if parents == nil {
					parents = make(map[string]string, len(rows))
				}
				parents[row.WorkspaceID] = candidate.WorkspaceID
				longest = len(parent)
			}
		}
	}
	return parents
}
func WorkspaceSessionOwners(workspaces []WorkspaceRow, items []Item) map[string]string {
	total := len(items)
	for _, ws := range workspaces {
		total += len(ws.SessionIDs)
	}
	owners := make(map[string]string, total)
	for _, ws := range workspaces {
		for _, id := range ws.SessionIDs {
			if owners[id] == "" {
				owners[id] = ws.WorkspaceID
			}
		}
	}
	var parentByID map[string]string
	var seen map[string]bool
	for _, item := range items {
		if item.ParentID == "" || owners[item.SessionID] != "" {
			continue
		}
		if parentByID == nil {
			parentByID = make(map[string]string, len(items))
			for _, it := range items {
				parentByID[it.SessionID] = it.ParentID
			}
		}
		var trail [8]string
		depth := 0
		for id := item.ParentID; id != ""; id = parentByID[id] {
			if depth < len(trail) {
				dup := false
				for i := 0; i < depth; i++ {
					if trail[i] == id {
						dup = true
						break
					}
				}
				if dup {
					break
				}
				trail[depth] = id
				depth++
			} else {
				if seen == nil {
					seen = make(map[string]bool, 16)
				} else if depth == len(trail) {
					clear(seen)
				}
				if depth == len(trail) {
					for i := 0; i < len(trail); i++ {
						seen[trail[i]] = true
					}
				}
				if seen[id] {
					break
				}
				seen[id] = true
				depth++
			}
			if owner := owners[id]; owner != "" {
				owners[item.SessionID] = owner
				break
			}
		}
	}
	return owners
}
func buildWorkspaceGroups(snap ViewState, items []Item) []WorkspaceGroup {
	return buildWorkspaceGroupsForSidebar(snap, items, false)
}

func buildWorkspaceGroupsForSidebar(snap ViewState, items []Item, hoistPinned bool) []WorkspaceGroup {
	if snap.Items == nil {
		snap.Items = items
	}
	// Accounts come from complete Host membership, never parent lineage or cwd.
	// Hidden and missing rows retain their browser-local manual-order slots.
	ownerCap := 0
	for _, ws := range snap.Workspaces {
		ownerCap += len(ws.SessionIDs)
	}
	owners := make(map[string]string, ownerCap)
	for _, ws := range snap.Workspaces {
		for _, id := range ws.SessionIDs {
			if _, accounted := owners[id]; !accounted {
				owners[id] = ws.WorkspaceID
			}
		}
	}
	listed := func(item Item) bool {
		if item.SessionID == "" || item.Origin == "subagent" || item.Blank && item.SessionID != snap.SelectedID {
			return false
		}
		if item.Presentation != nil && item.Presentation.Owner != "" && item.Presentation.Owner != "whaleisle" {
			return false
		}
		_, member := owners[item.SessionID]
		return member || snap.IsNoDirectory(item)
	}
	visible := make([]Item, 0, len(items))
	for _, item := range items {
		if listed(item) {
			visible = append(visible, item)
		}
	}
	orderIndex := newWorkspaceOrderIndex(snap)
	if snap.WorkspaceLayout.GroupBy == "flat" {
		flatMembers := make([]string, 0, len(snap.Items))
		for _, item := range snap.Items {
			if listed(item) {
				flatMembers = append(flatMembers, item.SessionID)
			}
		}
		return []WorkspaceGroup{{Key: "::flat", Kind: "flat", Workspace: WorkspaceRow{SessionIDs: orderIndex.order(snap, flatMembers, "::flat")}, Items: visible}}
	}
	byGroup := make(map[string][]Item, len(snap.Workspaces))
	var scratch []Item
	usePinned := hoistPinned && snap.WorkspaceLayout.ArchivedFilter != "only" && len(snap.PinnedSessionIDs) > 0
	var pinned map[string]Item
	var pinnedSet map[string]struct{}
	if usePinned {
		pinned = make(map[string]Item, len(snap.PinnedSessionIDs))
		if len(snap.PinnedSessionIDs) > 8 {
			pinnedSet = make(map[string]struct{}, len(snap.PinnedSessionIDs))
			for _, id := range snap.PinnedSessionIDs {
				pinnedSet[id] = struct{}{}
			}
		}
	}
	for _, item := range visible {
		if usePinned && !item.Blank && !orderIndex.archived[item.SessionID] {
			isPinned := false
			if pinnedSet != nil {
				_, isPinned = pinnedSet[item.SessionID]
			} else {
				isPinned = PinRank(item.SessionID, snap.PinnedSessionIDs) >= 0
			}
			if isPinned {
				pinned[item.SessionID] = item
				continue
			}
		}
		if id, member := owners[item.SessionID]; member {
			byGroup[id] = append(byGroup[id], item)
		} else {
			scratch = append(scratch, item)
		}
	}
	var parents map[string]string
	if snap.WorkspaceLayout.GroupBy == "workspace-tree" {
		parents = registeredWorkspaceParents(snap.Workspaces)
	}
	out := make([]WorkspaceGroup, 0, len(snap.Workspaces)+2)
	if len(pinned) > 0 {
		group := WorkspaceGroup{Key: PinnedWorkspaceGroup, Kind: "pinned", Items: make([]Item, 0, len(pinned))}
		group.Workspace.SessionIDs = make([]string, 0, len(pinned))
		for _, id := range snap.PinnedSessionIDs {
			if item, ok := pinned[id]; ok {
				group.Items = append(group.Items, item)
				group.Workspace.SessionIDs = append(group.Workspace.SessionIDs, id)
				delete(pinned, id)
			}
		}
		out = append(out, group)
	}
	visited := make(map[string]bool, len(snap.Workspaces))
	var emit func(string, int)
	emit = func(parent string, depth int) {
		for _, ws := range snap.Workspaces {
			if visited[ws.WorkspaceID] || parents[ws.WorkspaceID] != parent {
				continue
			}
			visited[ws.WorkspaceID] = true
			ws.SessionIDs = orderIndex.order(snap, ws.SessionIDs, ws.WorkspaceID)
			out = append(out, WorkspaceGroup{Key: ws.WorkspaceID, Kind: "workspace", Workspace: ws, ParentID: parent, Depth: depth, Items: byGroup[ws.WorkspaceID]})
			emit(ws.WorkspaceID, depth+1)
		}
	}
	emit("", 0)
	if len(scratch) > 0 {
		scratchMembers := make([]string, 0, len(scratch))
		for _, item := range snap.Items {
			if _, member := owners[item.SessionID]; !member {
				scratchMembers = append(scratchMembers, item.SessionID)
			}
		}
		out = append(out, WorkspaceGroup{Key: "::scratch", Kind: "scratch", Workspace: WorkspaceRow{SessionIDs: orderIndex.order(snap, scratchMembers, "::scratch")}, Items: scratch})
	}
	return out
}
func OrderedWorkspaceSessionRows(items []Item, manual, pinned []string, order string, flat bool) []WorkspaceSessionRow {
	if len(items) == 0 {
		return []WorkspaceSessionRow{}
	}
	var ranks map[string]int
	if order == "manual" && len(manual) > 0 {
		ranks = make(map[string]int, len(manual))
		for i, id := range manual {
			if _, present := ranks[id]; !present {
				ranks[id] = i
			}
		}
	}
	var pinnedSet map[string]struct{}
	if len(pinned) > 8 {
		pinnedSet = make(map[string]struct{}, len(pinned))
		for _, id := range pinned {
			pinnedSet[id] = struct{}{}
		}
	}
	type orderRow struct {
		orig       int
		manualRank int
		part       uint8
		hasRank    bool
	}
	keys := make([]orderRow, len(items))
	for i := range items {
		it := &items[i]
		part := uint8(2)
		if it.Blank {
			part = 0
		} else if pinnedSet != nil {
			if _, ok := pinnedSet[it.SessionID]; ok {
				part = 1
			}
		} else if PinRank(it.SessionID, pinned) >= 0 {
			part = 1
		}
		var rank int
		var hasRank bool
		if ranks != nil {
			rank, hasRank = ranks[it.SessionID]
		}
		keys[i] = orderRow{orig: i, manualRank: rank, part: part, hasRank: hasRank}
	}
	slices.SortStableFunc(keys, func(a, b orderRow) int {
		if a.part != b.part {
			return cmp.Compare(a.part, b.part)
		}
		if a.hasRank != b.hasRank {
			if a.hasRank {
				return -1
			}
			return 1
		}
		if a.hasRank && a.manualRank != b.manualRank {
			return cmp.Compare(a.manualRank, b.manualRank)
		}
		ia, ib := &items[a.orig], &items[b.orig]
		if ia.UpdatedAt != ib.UpdatedAt {
			if ia.UpdatedAt > ib.UpdatedAt {
				return -1
			}
			return 1
		}
		return cmp.Compare(ia.SessionID, ib.SessionID)
	})
	// sectionMembers keeps each partition's account order. ParentID is fork
	// metadata, not indentation or a reason to move saved rows.
	out := make([]WorkspaceSessionRow, len(items))
	for i, k := range keys {
		out[i].Item = items[k.orig]
	}
	return out
}

// WorkspaceMoveAnchor is the same insert-before operation for arrow and drag
// affordances. Tree mode limits movement to the target's registered siblings.
func WorkspaceMoveAnchor(groups []WorkspaceGroup, id string, delta int) (string, bool) {
	parent := ""
	found := false
	for _, g := range groups {
		if g.Key == id && g.Kind == "workspace" {
			parent = g.ParentID
			found = true
			break
		}
	}
	if !found {
		return "", false
	}
	var siblings []string
	index := -1
	for _, g := range groups {
		if g.Kind == "workspace" && g.ParentID == parent {
			if g.Key == id {
				index = len(siblings)
			}
			siblings = append(siblings, g.Key)
		}
	}
	if delta < 0 && index > 0 {
		return siblings[index-1], true
	}
	if delta > 0 && index >= 0 && index+1 < len(siblings) {
		if index+2 < len(siblings) {
			return siblings[index+2], true
		}
		return "", true
	}
	return "", false
}

// BeginWorkspaceManagement addresses the clicked registry row, independently
// of the currently selected workspace or session.
func (s *Store) BeginWorkspaceManagement(id string) { s.beginWorkspaceManagement("manage", id) }

func (s *Store) reorderWorkspaceSession(ctx context.Context, workspaceID, sessionID, beforeID string) {
	s.mu.Lock()
	changed := false
	if ctx.Err() == nil {
		changed = s.insertWorkspaceSessionLocalLocked(s.eventsGeneration, workspaceID, sessionID, beforeID)
	}
	s.mu.Unlock()
	if changed {
		s.fire()
	}
}
