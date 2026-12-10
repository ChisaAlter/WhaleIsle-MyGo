package workspacefs

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	SearchPageSize = 200
	searchIndexTTL = 30 * time.Second
)

type SearchSnapshot struct {
	Paths []string
	Total int
	Busy  bool
	Error string
}

// Search owns cancellable enumeration and presentation paging. Background work
// never mutates UI pointers; only the current generation can publish a result.
//
// Workspace index state is keyed by (key, root, hostOnly) separately from query
// state so subsequent filter edits reuse the warm index without re-walking.
type Search struct {
	mu               sync.Mutex
	published        atomic.Pointer[SearchSnapshot]
	key, root, query string
	generation       uint64
	cancel           context.CancelFunc
	paths            []string
	visible          int
	busy             bool
	hostOnly         bool
	problem          string

	indexPaths []string
	indexReady bool
	indexAt    time.Time
	indexBusy  bool
	notify     func()

	// Optional test hooks; zero values use time.Now and searchIndexTTL.
	now      func() time.Time
	indexTTL time.Duration
}

func (s *Search) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Search) ttl() time.Duration {
	if s.indexTTL > 0 {
		return s.indexTTL
	}
	return searchIndexTTL
}

func (s *Search) isIndexExpiredLocked(now time.Time) bool {
	if !s.indexReady {
		return false
	}
	return now.Sub(s.indexAt) >= s.ttl()
}

func (s *Search) clearIndexLocked() {
	s.indexPaths = nil
	s.indexReady = false
	s.indexAt = time.Time{}
	s.indexBusy = false
	s.notify = nil
}

func filterIndexedPaths(indexed []string, query string) []string {
	needle := normalizeFileSearch(query)
	if needle == "" {
		return indexed
	}
	var out []string
	for _, path := range indexed {
		if matchesFileSearch(path, needle) {
			out = append(out, path)
		}
	}
	return out
}

func (s *Search) publishLocked() {
	n := min(len(s.paths), s.visible)
	snap := SearchSnapshot{
		Paths: append([]string(nil), s.paths[:n]...),
		Total: len(s.paths),
		Busy:  s.busy,
		Error: s.problem,
	}
	s.published.Store(&snap)
}

func (s *Search) Ensure(binding, root, query string, remote RemoteDirectoryLister, notify func()) {
	s.EnsureHostOnly(binding, root, query, remote, notify, false)
}

// EnsureHostOnly keeps a remote workspace search on its captured Host even if
// a matching path happens to exist on the desktop. Ensure remains local-first.
func (s *Search) EnsureHostOnly(binding, root, query string, remote RemoteDirectoryLister, notify func(), hostOnly bool) {
	s.mu.Lock()
	sameWorkspace := s.key == binding && s.root == root && s.hostOnly == hostOnly
	if sameWorkspace && s.indexReady && s.isIndexExpiredLocked(s.nowTime()) {
		s.indexPaths = nil
		s.indexReady = false
		s.indexAt = time.Time{}
	}
	if sameWorkspace && s.query == query {
		if query == "" || root == "" || s.indexReady || s.indexBusy || s.problem != "" {
			s.mu.Unlock()
			return
		}
	}
	if !sameWorkspace {
		if s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
		s.generation++
		s.clearIndexLocked()
		s.key, s.root, s.hostOnly = binding, root, hostOnly
	}
	s.query = query
	s.visible = SearchPageSize
	s.problem = ""
	if query == "" || root == "" {
		s.paths = nil
		s.busy = false
		s.publishLocked()
		s.mu.Unlock()
		return
	}
	if s.indexReady {
		s.paths = filterIndexedPaths(s.indexPaths, query)
		s.busy = false
		s.publishLocked()
		s.mu.Unlock()
		return
	}
	if s.indexBusy {
		if notify != nil {
			s.notify = notify
		}
		s.paths = nil
		s.busy = true
		s.publishLocked()
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.indexBusy = true
	s.notify = notify
	s.paths = nil
	s.busy = true
	generation := s.generation
	s.publishLocked()
	s.mu.Unlock()
	go func() {
		defer cancel()
		indexed, err := walkRelPathsWithSource(ctx, root, "", remote, false, hostOnly)
		s.mu.Lock()
		if s.generation != generation || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.indexBusy = false
		s.cancel = nil
		cb := s.notify
		s.notify = nil
		if err != nil {
			s.indexReady = false
			s.indexPaths = nil
			s.indexAt = time.Time{}
			if s.query != "" {
				s.paths = nil
				s.busy = false
				s.problem = err.Error()
				s.publishLocked()
				s.mu.Unlock()
				if cb != nil {
					cb()
				}
				return
			}
			s.mu.Unlock()
			return
		}
		s.indexPaths = indexed
		s.indexReady = true
		s.indexAt = s.nowTime()
		if s.query == "" {
			s.paths = nil
			s.busy = false
			s.problem = ""
			s.publishLocked()
			s.mu.Unlock()
			return
		}
		s.paths = filterIndexedPaths(s.indexPaths, s.query)
		s.busy = false
		s.problem = ""
		s.publishLocked()
		s.mu.Unlock()
		if cb != nil {
			cb()
		}
	}()
}

// Cancel is used on binding/navigation changes, including when Files is hidden.
func (s *Search) Cancel() {
	s.mu.Lock()
	defer func() {
		s.publishLocked()
		s.mu.Unlock()
	}()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.generation++
	s.key = ""
	s.root = ""
	s.query = ""
	s.hostOnly = false
	s.paths = nil
	s.visible = SearchPageSize
	s.busy = false
	s.problem = ""
	s.clearIndexLocked()
}

// View returns the latest published immutable search page without taking s.mu.
func (s *Search) View() SearchSnapshot {
	if s == nil {
		return SearchSnapshot{}
	}
	if snap := s.published.Load(); snap != nil {
		return *snap
	}
	return SearchSnapshot{}
}

func (s *Search) Snapshot() SearchSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := min(len(s.paths), s.visible)
	return SearchSnapshot{Paths: append([]string(nil), s.paths[:n]...), Total: len(s.paths), Busy: s.busy, Error: s.problem}
}
func (s *Search) More() {
	s.mu.Lock()
	defer func() {
		s.publishLocked()
		s.mu.Unlock()
	}()
	s.visible += SearchPageSize
}
