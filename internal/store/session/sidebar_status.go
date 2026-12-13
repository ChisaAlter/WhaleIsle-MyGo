package session

import "encoding/json"

func (s *Store) syncCompletionUnreadLocked() {
	s.hasCompletionUnread.Store(len(s.completionUnread) > 0)
}

func (s *Store) setMainConversationReadLocked(id string) {
	if s.mainConversationReadID == id {
		if id == "" && s.mainConversationReadAtomic.Load() == nil {
			return
		}
		if p := s.mainConversationReadAtomic.Load(); p != nil && *p == id {
			return
		}
	}
	s.mainConversationReadID = id
	if id == "" {
		s.mainConversationReadAtomic.Store(nil)
		return
	}
	v := id
	s.mainConversationReadAtomic.Store(&v)
}

func (s *Store) mainConversationReadMatches(id string) bool {
	p := s.mainConversationReadAtomic.Load()
	if p == nil {
		return id == ""
	}
	return *p == id
}

// These are runtime attention hints, not persisted Session data. Only real Host
// running observations establish transitions; catalog fallbacks never call this.
func (s *Store) observeSidebarRunningLocked(id string, running, beforeBaseline bool) {
	if id == "" {
		return
	}
	if s.sidebarRunning == nil {
		s.sidebarRunning = map[string]bool{}
	}
	if s.completionUnread == nil {
		s.completionUnread = map[string]bool{}
	}
	previous, known := s.sidebarRunning[id]
	s.sidebarRunning[id] = running
	changed := !known || previous != running
	main := s.mainConversationReadID
	if main == "" {
		main = s.selectedID
	}
	if running || id == main {
		if _, had := s.completionUnread[id]; had {
			delete(s.completionUnread, id)
			changed = true
		}
	} else if previous || !known && beforeBaseline {
		if !s.completionUnread[id] {
			s.completionUnread[id] = true
			changed = true
		}
	}
	// The list refresh re-observes every row; an unchanged row must not make the
	// next frame rebuild its Snapshot.
	s.syncCompletionUnreadLocked()
	if changed {
		s.invalidateViewLocked()
	}
}
func (s *Store) reconcileSidebarStatusesLocked(items []Item) {
	present := map[string]bool{}
	for _, it := range items {
		present[it.SessionID] = true
		s.observeSidebarRunningLocked(it.SessionID, it.Running, false)
	}
	for id := range s.sidebarRunning {
		if !present[id] {
			delete(s.sidebarRunning, id)
			delete(s.completionUnread, id)
			s.invalidateViewLocked()
		}
	}
	s.syncCompletionUnreadLocked()
}

// MarkMainConversationViewed is presentation-only: it cannot select or promote
// a session, grant capabilities, or start a reader. Aside panes never call it.
func (s *Store) MarkMainConversationViewed(id string) {
	if !s.hasCompletionUnread.Load() && s.mainConversationReadMatches(id) {
		return
	}
	s.mu.Lock()
	changed := s.completionUnread[id]
	s.setMainConversationReadLocked(id)
	delete(s.completionUnread, id)
	s.syncCompletionUnreadLocked()
	if changed {
		s.invalidateViewLocked()
	}
	s.mu.Unlock()
	if changed {
		s.fire()
	}
}
func (s *Store) resetSidebarStatusesLocked() {
	s.resetSidebarCatalogLocked()
	s.invalidateViewLocked()
	s.sidebarRunning = nil
	s.completionUnread = nil
	s.syncCompletionUnreadLocked()
	s.setMainConversationReadLocked("")
}

// Copy known Host faces for passive status presentation. This does not create
// question cards, start observers, or turn a status badge into reply authority.
func (s *Store) SidebarQuestionProjections() map[string]QuestionProjectionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]QuestionProjectionState, len(s.questionProjections))
	for id, p := range s.questionProjections {
		p.QueueSeen = cloneQuestionQueueSeen(p.QueueSeen)
		p.Questions = append([]byte(nil), p.Questions...)
		p.Inbox = append([]byte(nil), p.Inbox...)
		out[id] = p
	}
	return out
}

func (s *Store) ForEachSidebarQuestionProjection(fn func(id string, questions, inbox json.RawMessage)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.questionProjections {
		fn(id, p.Questions, p.Inbox)
	}
}

// Releasing a child route is not itself proof the parent was viewed: callers
// may be switching to another session. The actual main surface marks its read.
func (s *Store) EndMainConversationChildView() {
	s.mu.Lock()
	s.setMainConversationReadLocked("")
	s.mu.Unlock()
}
