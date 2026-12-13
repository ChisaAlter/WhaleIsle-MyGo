package workspacefs

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

const (
	SearchPageSize = 200

	defaultSearchDebounce = 120 * time.Millisecond
	defaultIndexCacheTTL  = 5 * time.Second
	defaultScopedCacheTTL = 5 * time.Second
	maxScopedCacheEntries = 32
)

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

type scopedCacheScope struct {
	binding, root, exclusions string
	generation                uint64
	hidden, respectGitignore  bool
}

type scopedCacheEntry struct {
	key      searchInput
	hits     searchHits
	cachedAt time.Time
}

type hostIndexScope struct {
	binding, root string
	hostOnly      bool
}

type searchHits struct {
	paths                 []string
	folders               map[string]bool
	truncated, incomplete bool
}

// Search owns cancellable enumeration, debounce scheduling, client caching, and
// presentation paging. Background work never mutates UI pointers; only the
// current generation can publish a result.
type Search struct {
	mu          sync.Mutex
	published   atomic.Pointer[SearchSnapshot]
	input       searchInput
	generation  uint64
	cancel      context.CancelFunc
	timer       *time.Timer
	debounce    time.Duration
	debounceSet bool

	scopedScope  scopedCacheScope
	scopedCache  []scopedCacheEntry
	scopedTTL    time.Duration
	scopedTTLSet bool

	indexScope        hostIndexScope
	indexReady        bool
	indexPaths        []string
	indexBuiltAt      time.Time
	indexNeedsRefresh bool
	indexTTL          time.Duration
	indexTTLSet       bool
	indexLoading      bool
	indexGen          uint64
	indexCancel       context.CancelFunc
	indexNotify       func()

	nowFunc func() time.Time

	hits    searchHits
	visible int
	busy    bool
	problem error
}

func (s *Search) setDebounce(d time.Duration) {
	s.mu.Lock()
	s.debounce = d
	s.debounceSet = true
	s.mu.Unlock()
}

func (s *Search) setCacheTTL(indexTTL, scopedTTL time.Duration) {
	s.mu.Lock()
	s.indexTTL, s.indexTTLSet = indexTTL, true
	s.scopedTTL, s.scopedTTLSet = scopedTTL, true
	s.mu.Unlock()
}

func (s *Search) setClock(now func() time.Time) {
	s.mu.Lock()
	s.nowFunc = now
	s.mu.Unlock()
}

func (s *Search) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

func (s *Search) indexTTLLocked() time.Duration {
	if s.indexTTLSet {
		return s.indexTTL
	}
	return defaultIndexCacheTTL
}

func (s *Search) scopedTTLLocked() time.Duration {
	if s.scopedTTLSet {
		return s.scopedTTL
	}
	return defaultScopedCacheTTL
}

func (s *Search) indexFreshLocked(now time.Time) bool {
	if !s.indexReady {
		return false
	}
	ttl := s.indexTTLLocked()
	if ttl <= 0 {
		return true
	}
	return !s.indexBuiltAt.IsZero() && now.Sub(s.indexBuiltAt) < ttl
}

func (s *Search) debounceDelayLocked() time.Duration {
	if s.debounceSet {
		return s.debounce
	}
	return defaultSearchDebounce
}

func (s *Search) stopTimerLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (s *Search) cancelScopedLocked() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

func (s *Search) cancelIndexWalkLocked() {
	if s.indexCancel != nil {
		s.indexCancel()
		s.indexCancel = nil
	}
	s.indexLoading = false
	s.indexNotify = nil
	s.indexGen++
}

func scopedScopeOf(in searchInput) scopedCacheScope {
	return scopedCacheScope{
		binding:          in.binding,
		root:             in.root,
		exclusions:       in.exclusions,
		generation:       in.generation,
		hidden:           in.hidden,
		respectGitignore: in.respectGitignore,
	}
}

func (s *Search) lookupScopedCacheLocked(in searchInput, now time.Time) (searchHits, bool) {
	ttl := s.scopedTTLLocked()
	for i, entry := range s.scopedCache {
		if entry.key == in {
			if ttl > 0 && (entry.cachedAt.IsZero() || now.Sub(entry.cachedAt) >= ttl) {
				copy(s.scopedCache[i:], s.scopedCache[i+1:])
				s.scopedCache = s.scopedCache[:len(s.scopedCache)-1]
				return searchHits{}, false
			}
			if i != len(s.scopedCache)-1 {
				copy(s.scopedCache[i:], s.scopedCache[i+1:])
				s.scopedCache[len(s.scopedCache)-1] = entry
			}
			return entry.hits, true
		}
	}
	return searchHits{}, false
}

func (s *Search) storeScopedCacheLocked(in searchInput, hits searchHits, now time.Time) {
	if !in.scoped || in.query == "" || in.root == "" {
		return
	}
	scope := scopedScopeOf(in)
	if s.scopedScope != scope {
		s.scopedCache = nil
		s.scopedScope = scope
	}
	for i, entry := range s.scopedCache {
		if entry.key == in {
			entry.hits = hits
			entry.cachedAt = now
			copy(s.scopedCache[i:], s.scopedCache[i+1:])
			s.scopedCache[len(s.scopedCache)-1] = entry
			return
		}
	}
	if len(s.scopedCache) >= maxScopedCacheEntries {
		copy(s.scopedCache, s.scopedCache[1:])
		s.scopedCache = s.scopedCache[:maxScopedCacheEntries-1]
	}
	s.scopedCache = append(s.scopedCache, scopedCacheEntry{key: in, hits: hits, cachedAt: now})
}

func filterIndexedPaths(paths []string, query string) []string {
	needle := normalizeFileSearch(query)
	var out []string
	for _, p := range paths {
		if matchesFileSearch(p, needle) {
			out = append(out, p)
		}
	}
	return out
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
	s.ensureHostOnly(in, remote, notify)
}

func (s *Search) EnsureScoped(binding, root string, generation uint64, req api.WorkspaceFileSearchRequest, search RemoteWorkspaceFileSearch, notify func()) {
	in := searchInput{binding: binding, root: root, query: req.Query, scoped: true, generation: generation,
		exclusions: strings.Join(req.ExcludedPaths, "\x00"), hidden: req.IncludeHidden, respectGitignore: req.RespectGitignore}
	s.ensureScoped(in, notify, func(ctx context.Context) (searchHits, error) {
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

func (s *Search) ensureScoped(input searchInput, notify func(), run func(context.Context) (searchHits, error)) {
	s.mu.Lock()
	if s.input == input {
		s.mu.Unlock()
		return
	}
	s.stopTimerLocked()
	s.cancelScopedLocked()
	s.cancelIndexWalkLocked()

	scope := scopedScopeOf(input)
	if s.scopedScope != scope {
		s.scopedCache = nil
		s.scopedScope = scope
	}
	if s.indexScope.binding != input.binding || s.indexScope.root != input.root {
		s.indexScope = hostIndexScope{}
		s.indexReady = false
		s.indexPaths = nil
		s.indexBuiltAt = time.Time{}
		s.indexNeedsRefresh = false
	}

	s.generation++
	s.input = input
	s.visible = SearchPageSize
	s.problem = nil

	if input.query == "" || input.root == "" {
		s.hits = searchHits{}
		s.busy = false
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	if cached, ok := s.lookupScopedCacheLocked(input, s.now()); ok {
		s.hits = cached
		s.busy = false
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	s.hits = searchHits{}
	s.busy = true
	generation := s.generation
	delay := s.debounceDelayLocked()
	s.publishLocked()

	start := func() {
		s.mu.Lock()
		if s.generation != generation {
			s.mu.Unlock()
			return
		}
		s.timer = nil
		ctx, cancel := context.WithCancel(context.Background())
		s.cancel = cancel
		s.mu.Unlock()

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
		if err == nil {
			s.storeScopedCacheLocked(input, hits, s.now())
		}
		s.publishLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
	}

	if delay <= 0 {
		s.mu.Unlock()
		go start()
		return
	}
	s.timer = time.AfterFunc(delay, start)
	s.mu.Unlock()
}

func (s *Search) ensureHostOnly(input searchInput, remote RemoteDirectoryLister, notify func()) {
	s.mu.Lock()
	if s.input == input {
		s.mu.Unlock()
		return
	}
	s.cancelScopedLocked()

	if input.binding != s.scopedScope.binding || input.root != s.scopedScope.root {
		s.scopedCache = nil
		s.scopedScope = scopedCacheScope{}
	}

	scope := hostIndexScope{binding: input.binding, root: input.root, hostOnly: input.hostOnly}
	now := s.now()
	if input.query == "" || input.root == "" {
		hadQuery := s.input.query != ""
		s.stopTimerLocked()
		s.cancelIndexWalkLocked()
		if input.root == "" || s.indexScope != scope || !s.indexFreshLocked(now) {
			s.indexScope = hostIndexScope{}
			s.indexReady = false
			s.indexPaths = nil
			s.indexBuiltAt = time.Time{}
			s.indexNeedsRefresh = false
		} else if hadQuery {
			s.indexNeedsRefresh = true
		}
		s.generation++
		s.input = input
		s.hits = searchHits{}
		s.visible = SearchPageSize
		s.busy = false
		s.problem = nil
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	indexFresh := s.indexScope == scope && s.indexFreshLocked(now)
	if indexFresh && !s.indexNeedsRefresh && !s.indexLoading {
		s.stopTimerLocked()
		s.generation++
		s.input = input
		s.hits = searchHits{paths: filterIndexedPaths(s.indexPaths, input.query)}
		s.visible = SearchPageSize
		s.busy = false
		s.problem = nil
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	if s.indexScope == scope && s.indexLoading {
		s.stopTimerLocked()
		s.input = input
		s.indexNotify = notify
		if s.indexReady {
			s.hits = searchHits{paths: filterIndexedPaths(s.indexPaths, input.query)}
		} else {
			s.hits = searchHits{}
		}
		s.visible = SearchPageSize
		s.busy = true
		s.problem = nil
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	if s.indexScope != scope {
		s.cancelIndexWalkLocked()
		s.indexScope = scope
		s.indexReady = false
		s.indexPaths = nil
		s.indexBuiltAt = time.Time{}
		s.indexNeedsRefresh = false
	} else if !indexFresh {
		s.indexReady = false
		s.indexPaths = nil
		s.indexBuiltAt = time.Time{}
		s.indexNeedsRefresh = false
	}

	s.stopTimerLocked()
	s.generation++
	s.input = input
	if indexFresh && s.indexNeedsRefresh {
		s.hits = searchHits{paths: filterIndexedPaths(s.indexPaths, input.query)}
	} else {
		s.hits = searchHits{}
	}
	s.visible = SearchPageSize
	s.busy = true
	s.problem = nil
	generation := s.generation
	delay := s.debounceDelayLocked()
	s.publishLocked()

	start := func() {
		s.mu.Lock()
		if s.generation != generation {
			s.mu.Unlock()
			return
		}
		s.timer = nil
		ctx, cancel := context.WithCancel(context.Background())
		s.indexGen++
		idxGen := s.indexGen
		s.indexLoading = true
		s.indexCancel = cancel
		s.indexNotify = notify
		s.mu.Unlock()

		defer cancel()
		paths, err := walkRelPathsWithSource(ctx, input.root, "", remote, false, input.hostOnly)
		s.mu.Lock()
		if s.indexGen != idxGen || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.indexLoading = false
		s.indexCancel = nil
		cb := s.indexNotify
		s.indexNotify = nil
		if err == nil {
			if paths == nil {
				paths = []string{}
			}
			s.indexReady = true
			s.indexPaths = paths
			s.indexBuiltAt = s.now()
			s.indexNeedsRefresh = false
			if !s.input.scoped && s.input.query != "" && s.indexScope == scope {
				s.hits = searchHits{paths: filterIndexedPaths(s.indexPaths, s.input.query)}
				s.busy = false
				s.problem = nil
				s.publishLocked()
			}
		} else {
			if !s.input.scoped && s.input.query != "" && s.indexScope == scope {
				s.hits = searchHits{}
				s.busy = false
				s.problem = err
				s.publishLocked()
			}
		}
		s.mu.Unlock()
		if cb != nil {
			cb()
		}
	}

	if delay <= 0 {
		s.mu.Unlock()
		go start()
		return
	}
	s.timer = time.AfterFunc(delay, start)
	s.mu.Unlock()
}

// InvalidateIndex discards cached client path-index and scoped-search entries
// so the next search observes newly created, renamed, or deleted files. Any
// active query input is reset so the next Ensure call re-runs without flashing
// an empty snapshot in the meantime.
func (s *Search) InvalidateIndex() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopTimerLocked()
	s.cancelScopedLocked()
	s.cancelIndexWalkLocked()
	s.generation++
	s.input = searchInput{}
	s.scopedCache = nil
	s.scopedScope = scopedCacheScope{}
	s.indexScope = hostIndexScope{}
	s.indexReady = false
	s.indexPaths = nil
	s.indexBuiltAt = time.Time{}
	s.indexNeedsRefresh = false
}

// Cancel is used on binding/navigation changes, including when Files is hidden.
func (s *Search) Cancel() {
	s.mu.Lock()
	defer func() {
		s.publishLocked()
		s.mu.Unlock()
	}()
	s.stopTimerLocked()
	s.cancelScopedLocked()
	s.cancelIndexWalkLocked()
	s.generation++
	s.input = searchInput{}
	s.scopedCache = nil
	s.scopedScope = scopedCacheScope{}
	s.indexScope = hostIndexScope{}
	s.indexReady = false
	s.indexPaths = nil
	s.indexBuiltAt = time.Time{}
	s.indexNeedsRefresh = false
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
