package session

import (
	"slices"
	"strings"

	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
)

const WorkspaceSessionTabLimit = 8

type WorkspaceSessionTab struct {
	ID, Title string
}

type workspaceSessionTabKey struct {
	host             uint64
	scope, workspace string
}

type workspaceSessionTabsOwner struct {
	key         workspaceSessionTabKey
	client      *dsh.Client
	source      string
	workspaceID string
	follow      uint64
}

// WorkspaceSessionTabs is a view and a conditional action receipt for one
// ordinary workspace. Reading it never restores selection or opens a reader.
type WorkspaceSessionTabs struct {
	Items          []WorkspaceSessionTab
	Selected       string
	Draft          bool
	RecentlyClosed WorkspaceSessionTab
	store          *Store
	owner          workspaceSessionTabsOwner
	members        map[string]WorkspaceSessionTab
	prefs          config.WorkspaceSessionTabPreferences
}

func (v *WorkspaceSessionTabs) ViewKey() any { return v.owner.key }

// WorkspaceSessionTabsRevision invalidates the Frame strip on preference-only
// moves even when the Host roster and selected conversation did not change.
func (s *Store) WorkspaceSessionTabsRevision() uint64 {
	return s.workspacePreferences.tabsRevision.Load()
}

func (v *WorkspaceSessionTabs) CanOpenInTab(id string) bool {
	if v == nil || slices.Contains(v.prefs.Open, id) {
		return false
	}
	_, eligible := v.members[id]
	return eligible && len(v.prefs.Open) < WorkspaceSessionTabLimit
}

func (v *WorkspaceSessionTabs) CanReopen() bool {
	return v.RecentlyClosed.ID != "" && len(v.Items) < WorkspaceSessionTabLimit
}

func (s *Store) CaptureWorkspaceSessionTabs(selected string, generation uint64) *WorkspaceSessionTabs {
	s.mu.Lock()
	defer s.mu.Unlock()
	if selected != s.selectedID || generation != s.eventsGeneration {
		return nil
	}
	return s.workspaceSessionTabsLocked()
}

func isWorkspaceTabConversation(it Item) bool {
	return it.SessionID != "" && it.ParentID == "" && it.Origin != "subagent" &&
		it.SubagentIdentity == nil && !isPluginOwnedSession(it)
}

// WorkspaceTabCreation is the identity of the rendered owner's explicit "+"
// action. The app's existing new-session controller still owns draft reuse,
// asynchronous creation, destination selection and failure handling.
type WorkspaceTabCreation struct {
	WorkspaceID, SourceSessionID string
	HostGeneration, SourceFollow uint64
	owner                        *WorkspaceSessionTabs
}

func (c WorkspaceTabCreation) Current() bool {
	if c.owner == nil {
		return false
	}
	live, ok := c.owner.CreationTarget()
	return ok && live == c
}

func (v *WorkspaceSessionTabs) CreationTarget() (WorkspaceTabCreation, bool) {
	s := v.store
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.workspaceSessionTabsLocked()
	if current == nil || current.owner != v.owner || current.Draft {
		return WorkspaceTabCreation{}, false
	}
	return WorkspaceTabCreation{WorkspaceID: current.owner.workspaceID, SourceSessionID: current.owner.source,
		HostGeneration: current.owner.key.host, SourceFollow: current.owner.follow, owner: v}, true
}

func (s *Store) workspaceSessionTabsLocked() *WorkspaceSessionTabs {
	b := &s.workspacePreferences
	if s.client == nil || !s.workspaceReady || s.workspaceErr != nil || b.scope == "" || b.store == nil || s.selectedID == "" {
		return nil
	}
	// A session must have one current registration, or be truly unregistered
	// in this Host's scratch root. Never infer a registry owner from a path.
	registry := make(map[string]string)
	for id, ws := range s.workspaceMemberships {
		if id == "" {
			continue
		}
		for _, sid := range ws.SessionIDs {
			if previous, found := registry[sid]; found && previous != id {
				registry[sid] = ""
			} else {
				registry[sid] = id
			}
		}
	}
	ownerID, registered := registry[s.selectedID]
	ownerPath, workspace := "", ""
	if registered {
		ws := s.workspaceMemberships[ownerID]
		if ownerID == "" || strings.TrimSpace(ws.Path) == "" {
			return nil
		}
		ownerPath = ws.Path
		workspace = preferenceHash("conversation-tabs", ownerID, ws.Path, ws.CreatedAt)
	} else {
		if strings.TrimSpace(s.scratchCwd) == "" {
			return nil
		}
		ownerPath = s.scratchCwd
		workspace = "scratch"
	}
	archived := make(map[string]bool, len(s.archivedSessionIDs))
	for _, id := range s.archivedSessionIDs {
		archived[id] = true
	}
	members := make(map[string]WorkspaceSessionTab)
	path := hostPathKey(ownerPath)
	sourceKnown, draft := false, false
	for _, it := range s.items {
		if !isWorkspaceTabConversation(it) || archived[it.SessionID] || hostPathKey(it.Cwd) != path {
			continue
		}
		id, ok := registry[it.SessionID]
		if ok != registered || id != ownerID {
			continue
		}
		if it.SessionID == s.selectedID {
			sourceKnown, draft = true, it.Blank
		}
		if !it.Blank {
			members[it.SessionID] = WorkspaceSessionTab{ID: it.SessionID, Title: it.Title}
		}
	}
	if !sourceKnown {
		return nil
	}
	if !registered {
		ownerID = "::scratch"
	}
	owner := workspaceSessionTabsOwner{
		key:    workspaceSessionTabKey{host: s.eventsGeneration, scope: b.scope, workspace: workspace},
		client: s.client, source: s.selectedID, workspaceID: ownerID, follow: s.followGeneration,
	}
	view := &WorkspaceSessionTabs{Selected: s.selectedID, Draft: draft, store: s, owner: owner, members: members}
	saved := b.cache[b.scope].SessionTabs[workspace]
	seen := make(map[string]bool)
	add := func(ids []string, out *[]string) {
		for _, id := range ids {
			if len(*out) == WorkspaceSessionTabLimit {
				return
			}
			if _, ok := members[id]; !ok || seen[id] {
				continue
			}
			seen[id] = true
			*out = append(*out, id)
		}
	}
	add(saved.Open, &view.prefs.Open)
	add(saved.Closed, &view.prefs.Closed)
	for _, id := range view.prefs.Open {
		view.Items = append(view.Items, members[id])
	}
	if len(view.prefs.Closed) > 0 {
		view.RecentlyClosed = members[view.prefs.Closed[0]]
	}
	return view
}

func (v *WorkspaceSessionTabs) Select(id string) bool {
	_, ok := v.change("select", id)
	return ok
}
func (v *WorkspaceSessionTabs) OpenInTab(id string) bool {
	_, ok := v.change("open", id)
	return ok
}
func (v *WorkspaceSessionTabs) Close(id string) (focus string, ok bool) {
	return v.change("close", id)
}
func (v *WorkspaceSessionTabs) Reopen() bool {
	_, ok := v.change("reopen", v.RecentlyClosed.ID)
	return ok
}

// Reorder changes only the locally retained tab order. A gesture is tied to
// the roster and tab order the user actually saw when it started.
func (v *WorkspaceSessionTabs) Reorder(id, anchor string, after bool) bool {
	s := v.store
	s.mu.Lock()
	current := s.workspaceSessionTabsLocked()
	if current == nil || current.owner != v.owner || !slices.Equal(current.prefs.Open, v.prefs.Open) {
		s.mu.Unlock()
		return false
	}
	prefs := current.prefs
	from, to := slices.Index(prefs.Open, id), slices.Index(prefs.Open, anchor)
	if from < 0 || to < 0 || from == to {
		s.mu.Unlock()
		return false
	}
	if after {
		to++
	}
	if from < to {
		to--
	}
	if from == to {
		s.mu.Unlock()
		return false
	}
	prefs.Open = slices.Insert(slices.Delete(prefs.Open, from, from+1), to, id)
	s.updateWorkspaceSessionTabsLocked(v.owner.key.workspace, prefs)
	s.mu.Unlock()
	s.fire()
	return true
}

// Close keeps the last ordinary conversation visible, with no tab selected.
// Emptying the underlying selection would rearm the global startup fallback
// and might open a conversation in another workspace on the next roster read.
func (v *WorkspaceSessionTabs) change(action, id string) (focus string, ok bool) {
	s := v.store
	s.mu.Lock()
	current := s.workspaceSessionTabsLocked()
	if current == nil || current.owner != v.owner {
		s.mu.Unlock()
		return "", false
	}
	if _, eligible := current.members[id]; !eligible {
		s.mu.Unlock()
		return "", false
	}
	prefs := current.prefs
	index := slices.Index(prefs.Open, id)
	selectID := ""
	switch {
	case action == "select" && index >= 0:
		selectID = id
	case action == "open" && current.CanOpenInTab(id):
		// First opening another chat preserves the currently visible chat in
		// the first tab. A later sidebar selection can stay outside the strip.
		if len(prefs.Open) == 0 && id != s.selectedID {
			prefs.Open = append(prefs.Open, s.selectedID)
			prefs.Closed = slices.DeleteFunc(prefs.Closed, func(sid string) bool { return sid == s.selectedID })
		}
		prefs.Open = append(prefs.Open, id)
		prefs.Closed = slices.DeleteFunc(prefs.Closed, func(sid string) bool { return sid == id })
		selectID = id
	case action == "close" && index >= 0:
		prefs.Open = slices.Delete(prefs.Open, index, index+1)
		prefs.Closed = append([]string{id}, prefs.Closed...)
		prefs.Closed = prefs.Closed[:min(len(prefs.Closed), WorkspaceSessionTabLimit)]
		if len(prefs.Open) > 0 {
			focus = prefs.Open[min(index, len(prefs.Open)-1)]
			if id == s.selectedID {
				selectID = focus
			}
		}
	case action == "reopen" && index < 0 && current.CanReopen() && id == current.RecentlyClosed.ID:
		prefs.Open = append(prefs.Open, id)
		prefs.Closed = prefs.Closed[1:]
		selectID = id
	default:
		s.mu.Unlock()
		return "", false
	}
	activate := selectID != "" && selectID != s.selectedID
	if activate {
		s.lastAction = ""
		s.selectSessionLocked(selectID)
	}
	if action != "select" {
		s.updateWorkspaceSessionTabsLocked(v.owner.key.workspace, prefs)
	}
	s.mu.Unlock()
	if activate || action != "select" {
		s.fire()
	}
	if activate {
		s.refreshSelectedViews()
	}
	return focus, true
}

func (s *Store) updateWorkspaceSessionTabsLocked(key string, prefs config.WorkspaceSessionTabPreferences) {
	b := &s.workspacePreferences
	e := b.edits[b.scope]
	if e == nil {
		e = &workspacePreferenceEdits{}
		b.edits[b.scope] = e
	}
	if e.sessionTabs == nil {
		e.sessionTabs = make(map[string]config.WorkspaceSessionTabPreferences)
	}
	e.sessionTabs[key] = prefs
	b.cache[b.scope] = e.overlay(b.cache[b.scope])
	b.tabsRevision.Add(1)
	b.dirty[b.scope] = true
	if !b.readFailed[b.scope] {
		s.saveWorkspacePreferencesLocked()
	}
}
