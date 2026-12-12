package workspacefs

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

const SearchPageSize = 200

type SearchSnapshot struct {
	Paths      []string
	Folders    map[string]bool
	Total      int
	Busy       bool
	Truncated  bool
	Incomplete bool
	Error      string
	Problem    error
}

type RemoteWorkspaceFileSearch func(context.Context, api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error)

var ErrSearchUnavailable = errors.New("Host workspace search unavailable")

type searchInput struct {
	binding, root, query, exclusions           string
	generation                                 uint64
	hostOnly, scoped, hidden, respectGitignore bool
}

type searchHits struct {
	paths                 []string
	folders               map[string]bool
	truncated, incomplete bool
}

// Search owns cancellable enumeration and presentation paging. Background work
// never mutates UI pointers; only the current generation can publish a result.
type Search struct {
	mu         sync.Mutex
	published  atomic.Pointer[SearchSnapshot]
	input      searchInput
	generation uint64
	cancel     context.CancelFunc
	hits       searchHits
	visible    int
	busy       bool
	problem    error
}

func (s *Search) snapshotLocked() SearchSnapshot {
	n := min(len(s.hits.paths), s.visible)
	snap := SearchSnapshot{
		Paths:     append([]string(nil), s.hits.paths[:n]...),
		Folders:   s.hits.folders,
		Total:     len(s.hits.paths),
		Busy:      s.busy,
		Truncated: s.hits.truncated, Incomplete: s.hits.incomplete, Problem: s.problem,
	}
	if s.problem != nil {
		snap.Error = s.problem.Error()
	}
	return snap
}

func (s *Search) publishLocked() {
	snap := s.snapshotLocked()
	s.published.Store(&snap)
}

func (s *Search) Ensure(binding, root, query string, remote RemoteDirectoryLister, notify func()) {
	s.EnsureHostOnly(binding, root, query, remote, notify, false)
}

// EnsureHostOnly keeps a remote workspace search on its captured Host even if
// a matching path happens to exist on the desktop. Ensure remains local-first.
func (s *Search) EnsureHostOnly(binding, root, query string, remote RemoteDirectoryLister, notify func(), hostOnly bool) {
	in := searchInput{binding: binding, root: root, query: query, hostOnly: hostOnly}
	s.ensure(in, notify, func(ctx context.Context) (searchHits, error) {
		paths, err := walkRelPathsWithSource(ctx, root, normalizeFileSearch(query), remote, false, hostOnly)
		return searchHits{paths: paths}, err
	})
}

func (s *Search) EnsureScoped(binding, root string, generation uint64, req api.WorkspaceFileSearchRequest, search RemoteWorkspaceFileSearch, notify func()) {
	in := searchInput{binding: binding, root: root, query: req.Query, scoped: true, generation: generation,
		exclusions: strings.Join(req.ExcludedPaths, "\x00"), hidden: req.IncludeHidden, respectGitignore: req.RespectGitignore}
	s.ensure(in, notify, func(ctx context.Context) (searchHits, error) {
		if search == nil {
			return searchHits{}, ErrSearchUnavailable
		}
		answer, err := search(ctx, req)
		if err != nil {
			var httpErr *dsh.HTTPError
			if errors.As(err, &httpErr) && (httpErr.Status == http.StatusNotFound || httpErr.Status == http.StatusNotImplemented) {
				return searchHits{}, ErrSearchUnavailable
			}
			return searchHits{}, err
		}
		return allowedSearchHits(answer), nil
	})
}

func allowedSearchHits(answer api.WorkspaceFileSearchResult) searchHits {
	out := searchHits{truncated: answer.Truncated, incomplete: answer.Incomplete, folders: map[string]bool{}}
	seen := make(map[string]bool)
	for _, entry := range answer.Matches {
		rel := entry.Path
		if rel == "" || strings.Contains(rel, "\\") || path.Clean(rel) != rel || ValidateRelativePath(rel) != nil ||
			entry.Type != "file" && entry.Type != "directory" || seen[rel] {
			continue
		}
		seen[rel] = true
		out.paths = append(out.paths, rel)
		if entry.Type == "directory" {
			out.folders[rel] = true
		}
	}
	return out
}

func (s *Search) ensure(input searchInput, notify func(), run func(context.Context) (searchHits, error)) {
	s.mu.Lock()
	if s.input == input {
		s.mu.Unlock()
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.generation++
	s.input = input
	s.hits = searchHits{}
	s.visible = SearchPageSize
	s.problem = nil
	s.busy = input.query != "" && input.root != ""
	if !s.busy {
		s.publishLocked()
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	generation := s.generation
	s.publishLocked()
	s.mu.Unlock()
	go func() {
		defer cancel()
		hits, err := run(ctx)
		s.mu.Lock()
		if s.generation != generation || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.hits = hits
		s.busy = false
		s.cancel = nil
		s.problem = err
		s.publishLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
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
	s.input = searchInput{}
	s.hits = searchHits{}
	s.busy = false
	s.problem = nil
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
	return s.snapshotLocked()
}
func (s *Search) More() {
	s.mu.Lock()
	defer func() {
		s.publishLocked()
		s.mu.Unlock()
	}()
	s.visible += SearchPageSize
}
