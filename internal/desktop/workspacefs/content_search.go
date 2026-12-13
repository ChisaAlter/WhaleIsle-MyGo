package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"whaleisle/internal/dsh"
)

const (
	// ContentSearchPageSize is the default number of match rows shown per page.
	ContentSearchPageSize = 200
	// ContentSearchMaxFileBytes caps per-file content scanning at TextPreviewLimit (1 MiB).
	ContentSearchMaxFileBytes = TextPreviewLimit
	// ContentSearchMaxFileMatches caps matches reported for any single file.
	ContentSearchMaxFileMatches = 50
	// ContentSearchMaxTotalMatches caps total matches collected per search.
	ContentSearchMaxTotalMatches = 1000
	// ContentSearchMaxWorkers bounds concurrent file scanners.
	ContentSearchMaxWorkers = 4

	defaultContentSearchDebounce = 60 * time.Millisecond
	defaultContentFileCacheTTL   = 5 * time.Second
	contentSnippetMaxRunes       = 160
	contentSnippetLeadContext    = 36
)

var (
	// ErrContentSearchUnavailable is returned when HostOnly is active without a
	// remote content search provider or when the remote Host does not support it.
	ErrContentSearchUnavailable = errors.New("workspacefs: content search unavailable")
	// ErrInvalidRegex is returned when Regex mode is enabled with an invalid pattern.
	ErrInvalidRegex = errors.New("workspacefs: invalid regular expression")
)

// ContentSearchOptions configures cross-file content matching and traversal filtering.
type ContentSearchOptions struct {
	CaseSensitive    bool
	WholeWord        bool
	Regex            bool
	IncludeHidden    bool
	RespectGitignore bool
	ExcludedPaths    []string
}

// ContentSearchRequest is the optional remote content search payload.
type ContentSearchRequest struct {
	Query   string
	Options ContentSearchOptions
}

// ContentMatch is one matched line within a workspace file.
type ContentMatch struct {
	Path       string
	Line       int // 1-based line number
	Column     int // 1-based rune column of first match on line
	Text       string
	MatchStart int // rune start offset within Text
	MatchEnd   int // rune end offset within Text (exclusive)
}

// ContentFileGroup groups content matches belonging to a single workspace file.
type ContentFileGroup struct {
	Path    string
	Matches []ContentMatch
	Total   int
}

// ContentSearchResult is the output of a local or remote content search.
type ContentSearchResult struct {
	Groups     []ContentFileGroup
	Truncated  bool
	Incomplete bool
}

// RemoteContentSearch is an optional hook for remote Host content search.
type RemoteContentSearch func(context.Context, ContentSearchRequest) (ContentSearchResult, error)

// ContentSearchSnapshot is an immutable, lock-free view published to the UI.
type ContentSearchSnapshot struct {
	Query        string
	Groups       []ContentFileGroup
	ShownMatches int
	TotalMatches int
	TotalFiles   int
	Busy         bool
	Truncated    bool
	Incomplete   bool
	Problem      error
}

type contentSearchInput struct {
	binding, root, query, exclusions string
	caseSensitive, wholeWord, regex  bool
	includeHidden, respectGitignore  bool
	hostOnly, hasRemote              bool
}

type contentFileCacheScope struct {
	binding          string
	root             string
	exclusions       string
	includeHidden    bool
	respectGitignore bool
}

// ContentSearch owns cancellable, debounced cross-file content scanning and
// presentation paging. Background work never mutates UI pointers; only the
// current generation can publish a result.
type ContentSearch struct {
	mu           sync.Mutex
	published    atomic.Pointer[ContentSearchSnapshot]
	input        contentSearchInput
	generation   uint64
	cancel       context.CancelFunc
	groups       []ContentFileGroup
	totalMatches int
	truncated    bool
	incomplete   bool
	visible      int
	busy         bool
	problem      error
	debounce     time.Duration
	debounceSet  bool

	fileCacheScope   contentFileCacheScope
	fileCachePaths   []string
	fileCacheReady   bool
	fileCacheBuiltAt time.Time
	fileCacheTTL     time.Duration
	fileCacheTTLSet  bool
	nowFunc          func() time.Time
}

// SetDebounce overrides the debounce delay (primarily for deterministic tests).
func (s *ContentSearch) SetDebounce(d time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.debounce = max(0, d)
	s.debounceSet = true
	s.mu.Unlock()
}

func (s *ContentSearch) setFileCacheTTL(d time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.fileCacheTTL = d
	s.fileCacheTTLSet = true
	s.mu.Unlock()
}

func (s *ContentSearch) setClock(now func() time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.nowFunc = now
	s.mu.Unlock()
}

func (s *ContentSearch) nowLocked() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

func (s *ContentSearch) fileCacheTTLLocked() time.Duration {
	if s.fileCacheTTLSet {
		return s.fileCacheTTL
	}
	return defaultContentFileCacheTTL
}

func (s *ContentSearch) fileCacheFreshLocked(scope contentFileCacheScope, now time.Time) bool {
	if !s.fileCacheReady || s.fileCacheScope != scope {
		return false
	}
	ttl := s.fileCacheTTLLocked()
	if ttl <= 0 {
		return false
	}
	return !s.fileCacheBuiltAt.IsZero() && now.Sub(s.fileCacheBuiltAt) < ttl
}

func (s *ContentSearch) clearFileCacheLocked() {
	s.fileCacheScope = contentFileCacheScope{}
	s.fileCachePaths = nil
	s.fileCacheReady = false
	s.fileCacheBuiltAt = time.Time{}
}

func (s *ContentSearch) debounceDurationLocked() time.Duration {
	if s.debounceSet {
		return s.debounce
	}
	return defaultContentSearchDebounce
}

func (s *ContentSearch) snapshotLocked() ContentSearchSnapshot {
	snap := ContentSearchSnapshot{
		Query:        s.input.query,
		TotalMatches: s.totalMatches,
		TotalFiles:   len(s.groups),
		Busy:         s.busy,
		Truncated:    s.truncated,
		Incomplete:   s.incomplete,
		Problem:      s.problem,
	}
	if len(s.groups) == 0 || s.visible <= 0 {
		return snap
	}
	remaining := s.visible
	groups := make([]ContentFileGroup, 0, len(s.groups))
	shown := 0
	for _, g := range s.groups {
		if remaining <= 0 {
			break
		}
		if len(g.Matches) == 0 {
			continue
		}
		take := min(len(g.Matches), remaining)
		groups = append(groups, ContentFileGroup{
			Path:    g.Path,
			Matches: slices.Clone(g.Matches[:take]),
			Total:   g.Total,
		})
		shown += take
		remaining -= take
	}
	snap.Groups = groups
	snap.ShownMatches = shown
	return snap
}

func (s *ContentSearch) publishLocked() {
	snap := s.snapshotLocked()
	s.published.Store(&snap)
}

// Ensure schedules or reuses a content search for the given binding, root,
// query and options. When hostOnly is true and remote is nil, it immediately
// publishes ErrContentSearchUnavailable without accessing the local filesystem.
func (s *ContentSearch) Ensure(binding, root, query string, opts ContentSearchOptions, hostOnly bool, remote RemoteContentSearch, notify func()) {
	if s == nil {
		return
	}
	excluded := slices.Clone(opts.ExcludedPaths)
	in := contentSearchInput{
		binding:          binding,
		root:             root,
		query:            query,
		exclusions:       strings.Join(excluded, "\x00"),
		caseSensitive:    opts.CaseSensitive,
		wholeWord:        opts.WholeWord,
		regex:            opts.Regex,
		includeHidden:    opts.IncludeHidden,
		respectGitignore: opts.RespectGitignore,
		hostOnly:         hostOnly,
		hasRemote:        remote != nil,
	}
	cacheScope := contentFileCacheScope{
		binding:          binding,
		root:             root,
		exclusions:       in.exclusions,
		includeHidden:    opts.IncludeHidden,
		respectGitignore: opts.RespectGitignore,
	}
	s.mu.Lock()
	if s.input == in {
		s.mu.Unlock()
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if hostOnly || root == "" || s.fileCacheScope != cacheScope {
		s.clearFileCacheLocked()
	}
	s.generation++
	s.input = in
	s.groups = nil
	s.totalMatches = 0
	s.truncated = false
	s.incomplete = false
	s.visible = ContentSearchPageSize
	s.problem = nil
	s.busy = false

	if query == "" || root == "" {
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	if hostOnly && remote == nil {
		s.problem = ErrContentSearchUnavailable
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	matcher, err := compileContentMatcher(query, opts.CaseSensitive, opts.WholeWord, opts.Regex)
	if err != nil {
		s.problem = err
		s.publishLocked()
		s.mu.Unlock()
		return
	}

	s.busy = true
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	generation := s.generation
	debounce := s.debounceDurationLocked()
	s.publishLocked()
	s.mu.Unlock()

	optsCopy := opts
	optsCopy.ExcludedPaths = excluded

	go func() {
		defer cancel()
		if debounce > 0 {
			timer := time.NewTimer(debounce)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		var result ContentSearchResult
		var walkedFiles []string
		var walkComplete bool
		var useCache bool
		var runErr error
		if hostOnly {
			result, runErr = runRemoteContentSearch(ctx, remote, ContentSearchRequest{Query: query, Options: optsCopy})
		} else {
			s.mu.Lock()
			if s.generation != generation || ctx.Err() != nil {
				s.mu.Unlock()
				return
			}
			var cachedFiles []string
			if s.fileCacheFreshLocked(cacheScope, s.nowLocked()) {
				cachedFiles = s.fileCachePaths
				useCache = true
			}
			s.mu.Unlock()

			result, walkedFiles, walkComplete, runErr = searchLocalContentWithFiles(ctx, root, matcher, optsCopy, cachedFiles, useCache)
		}
		s.mu.Lock()
		if s.generation != generation || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		if !hostOnly && !useCache && walkComplete && runErr == nil {
			s.fileCacheScope = cacheScope
			s.fileCachePaths = walkedFiles
			s.fileCacheReady = true
			s.fileCacheBuiltAt = s.nowLocked()
		}
		s.groups = result.Groups
		s.totalMatches = countGroupMatches(result.Groups)
		s.truncated = result.Truncated
		s.incomplete = result.Incomplete
		s.busy = false
		s.cancel = nil
		s.problem = runErr
		s.publishLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

// Cancel stops any active content search and clears published results.
func (s *ContentSearch) Cancel() {
	if s == nil {
		return
	}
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
	s.input = contentSearchInput{}
	s.clearFileCacheLocked()
	s.groups = nil
	s.totalMatches = 0
	s.truncated = false
	s.incomplete = false
	s.busy = false
	s.problem = nil
}

// View returns the latest published immutable content search page without taking s.mu.
func (s *ContentSearch) View() ContentSearchSnapshot {
	if s == nil {
		return ContentSearchSnapshot{}
	}
	if snap := s.published.Load(); snap != nil {
		return *snap
	}
	return ContentSearchSnapshot{}
}

// More reveals the next page of matches in the published snapshot.
func (s *ContentSearch) More() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer func() {
		s.publishLocked()
		s.mu.Unlock()
	}()
	s.visible += ContentSearchPageSize
}

func runRemoteContentSearch(ctx context.Context, remote RemoteContentSearch, req ContentSearchRequest) (ContentSearchResult, error) {
	if remote == nil {
		return ContentSearchResult{}, ErrContentSearchUnavailable
	}
	res, err := remote(ctx, req)
	if err != nil {
		var httpErr *dsh.HTTPError
		if errors.As(err, &httpErr) && (httpErr.Status == http.StatusNotFound || httpErr.Status == http.StatusNotImplemented) {
			return ContentSearchResult{}, ErrContentSearchUnavailable
		}
		return ContentSearchResult{}, err
	}
	return sanitizeRemoteContentResult(res), nil
}

func sanitizeRemoteContentResult(in ContentSearchResult) ContentSearchResult {
	out := ContentSearchResult{
		Truncated:  in.Truncated,
		Incomplete: in.Incomplete,
	}
	seen := make(map[string]bool, len(in.Groups))
	total := 0
	for _, g := range in.Groups {
		rel := g.Path
		if rel == "" || strings.Contains(rel, "\\") || path.Clean(rel) != rel || ValidateRelativePath(rel) != nil || seen[rel] {
			continue
		}
		seen[rel] = true
		var matches []ContentMatch
		for _, m := range g.Matches {
			if m.Line < 1 {
				continue
			}
			m.Path = rel
			matches = append(matches, m)
			total++
			if len(matches) >= ContentSearchMaxFileMatches || total >= ContentSearchMaxTotalMatches {
				out.Truncated = true
				break
			}
		}
		if len(matches) == 0 {
			continue
		}
		groupTotal := max(g.Total, len(matches))
		out.Groups = append(out.Groups, ContentFileGroup{
			Path:    rel,
			Matches: matches,
			Total:   groupTotal,
		})
		if total >= ContentSearchMaxTotalMatches {
			out.Truncated = true
			break
		}
	}
	return out
}

func countGroupMatches(groups []ContentFileGroup) int {
	total := 0
	for _, g := range groups {
		total += len(g.Matches)
	}
	return total
}

type contentMatcher struct {
	literal         string
	literalBytes    []byte
	lowerASCIIBytes []byte
	hasUnicodeFold  bool
	re              *regexp.Regexp
	caseSensitive   bool
	wholeWord       bool
}

func isASCIIString(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func bytesIsASCII(b []byte) bool {
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func compileContentMatcher(query string, caseSensitive, wholeWord, useRegex bool) (*contentMatcher, error) {
	if useRegex {
		if _, err := regexp.Compile(query); err != nil {
			return nil, ErrInvalidRegex
		}
		pattern := query
		if !caseSensitive {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, ErrInvalidRegex
		}
		return &contentMatcher{
			re:            re,
			caseSensitive: caseSensitive,
			wholeWord:     wholeWord,
		}, nil
	}
	if caseSensitive {
		return &contentMatcher{
			literal:       query,
			literalBytes:  []byte(query),
			caseSensitive: true,
			wholeWord:     wholeWord,
		}, nil
	}
	// Case-insensitive literal search compiles RE2 QuoteMeta for accurate Unicode
	// case folding and exact byte offsets when non-ASCII characters are present.
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return nil, ErrInvalidRegex
	}
	m := &contentMatcher{
		literal:       query,
		re:            re,
		caseSensitive: false,
		wholeWord:     wholeWord,
	}
	if len(query) > 0 && isASCIIString(query) {
		lower := make([]byte, len(query))
		for i := range len(query) {
			c := query[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			lower[i] = c
			// In Unicode SimpleFold, only 'k' (U+212A Kelvin sign) and 's'
			// (U+017F long s) fold to non-ASCII code points.
			if c == 'k' || c == 's' {
				m.hasUnicodeFold = true
			}
		}
		m.lowerASCIIBytes = lower
	}
	return m, nil
}

// findFirst returns byte [start, end) of the first match on line.
func (m *contentMatcher) findFirst(line string) (int, int, bool) {
	return m.findFirstBytes([]byte(line))
}

// findFirstBytes returns byte [start, end) of the first match on line without heap allocations.
func (m *contentMatcher) findFirstBytes(line []byte) (int, int, bool) {
	if m.re == nil {
		if len(m.literalBytes) == 0 {
			return 0, 0, false
		}
		offset := 0
		for offset <= len(line) {
			idx := bytes.Index(line[offset:], m.literalBytes)
			if idx < 0 {
				return 0, 0, false
			}
			start := offset + idx
			end := start + len(m.literalBytes)
			if !m.wholeWord || isWordBoundaryBytes(line, start, end) {
				return start, end, true
			}
			_, size := utf8.DecodeRune(line[start:])
			if size <= 0 {
				size = 1
			}
			offset = start + size
		}
		return 0, 0, false
	}
	if len(m.lowerASCIIBytes) > 0 && (!m.hasUnicodeFold || bytesIsASCII(line)) {
		offset := 0
		n := len(m.lowerASCIIBytes)
		for offset+n <= len(line) {
			idx := indexASCIICaseInsensitive(line[offset:], m.lowerASCIIBytes)
			if idx < 0 {
				return 0, 0, false
			}
			start := offset + idx
			end := start + n
			if !m.wholeWord || isWordBoundaryBytes(line, start, end) {
				return start, end, true
			}
			_, size := utf8.DecodeRune(line[start:])
			if size <= 0 {
				size = 1
			}
			offset = start + size
		}
		return 0, 0, false
	}
	return m.findFirstRegexBytes(line)
}

func (m *contentMatcher) findFirstRegexBytes(line []byte) (int, int, bool) {
	offset := 0
	for offset <= len(line) {
		loc := m.re.FindIndex(line[offset:])
		if loc == nil {
			return 0, 0, false
		}
		start := offset + loc[0]
		end := offset + loc[1]
		if end > start {
			if !m.wholeWord || isWordBoundaryBytes(line, start, end) {
				return start, end, true
			}
			_, size := utf8.DecodeRune(line[start:])
			if size <= 0 {
				size = 1
			}
			offset = start + size
			continue
		}
		// Zero-length regex match: advance by one rune to prevent infinite loop.
		if start >= len(line) {
			return 0, 0, false
		}
		_, size := utf8.DecodeRune(line[start:])
		if size <= 0 {
			size = 1
		}
		offset = start + size
	}
	return 0, 0, false
}

// indexASCIICaseInsensitive finds the first occurrence of lowerNeedle (already ASCII-lowercased)
// in haystack using ASCII case folding without allocating.
func indexASCIICaseInsensitive(haystack, lowerNeedle []byte) int {
	n := len(lowerNeedle)
	if n == 0 {
		return 0
	}
	limit := len(haystack) - n
	if limit < 0 {
		return -1
	}
	first := lowerNeedle[0]
	firstIsLetter := first >= 'a' && first <= 'z'
	if !firstIsLetter {
		for i := 0; i <= limit; {
			off := bytes.IndexByte(haystack[i:limit+1], first)
			if off < 0 {
				return -1
			}
			i += off
			if matchASCIICaseInsensitiveRest(haystack[i+1:i+n], lowerNeedle[1:]) {
				return i
			}
			i++
		}
		return -1
	}
	for i := 0; i <= limit; i++ {
		if (haystack[i] | 0x20) != first {
			continue
		}
		if matchASCIICaseInsensitiveRest(haystack[i+1:i+n], lowerNeedle[1:]) {
			return i
		}
	}
	return -1
}

func matchASCIICaseInsensitiveRest(sub, lowerRest []byte) bool {
	for j, nc := range lowerRest {
		hc := sub[j]
		if hc == nc {
			continue
		}
		if nc >= 'a' && nc <= 'z' && (hc|0x20) == nc {
			continue
		}
		return false
	}
	return true
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isASCIIWordByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func isWordBoundaryBytes(b []byte, start, end int) bool {
	if start > 0 {
		prevByte := b[start-1]
		if prevByte < utf8.RuneSelf {
			if isASCIIWordByte(prevByte) {
				return false
			}
		} else {
			prev, _ := utf8.DecodeLastRune(b[:start])
			if isWordRune(prev) {
				return false
			}
		}
	}
	if end < len(b) {
		nextByte := b[end]
		if nextByte < utf8.RuneSelf {
			if isASCIIWordByte(nextByte) {
				return false
			}
		} else {
			next, _ := utf8.DecodeRune(b[end:])
			if isWordRune(next) {
				return false
			}
		}
	}
	return true
}

func searchLocalContent(ctx context.Context, root string, matcher *contentMatcher, opts ContentSearchOptions) (ContentSearchResult, error) {
	res, _, _, err := searchLocalContentWithFiles(ctx, root, matcher, opts, nil, false)
	return res, err
}

func searchLocalContentWithFiles(
	ctx context.Context,
	root string,
	matcher *contentMatcher,
	opts ContentSearchOptions,
	cachedFiles []string,
	useCache bool,
) (ContentSearchResult, []string, bool, error) {
	if useCache && len(cachedFiles) == 0 {
		return ContentSearchResult{}, nil, false, nil
	}

	type fileScanResult struct {
		path      string
		matches   []ContentMatch
		truncated bool
	}

	workers := ContentSearchMaxWorkers
	if useCache {
		workers = min(ContentSearchMaxWorkers, len(cachedFiles))
	}
	jobs := make(chan string, workers*2)
	var resultsMu sync.Mutex
	var collected []fileScanResult
	var approxTotal atomic.Int64
	var hitCap atomic.Bool

	scanCtx, cancelScan := context.WithCancel(ctx)
	defer cancelScan()

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf []byte
			for rel := range jobs {
				if scanCtx.Err() != nil {
					return
				}
				var matches []ContentMatch
				var fileTrunc bool
				matches, fileTrunc, buf = scanFileContentWithBuf(scanCtx, root, rel, matcher, buf)
				if len(matches) == 0 {
					continue
				}
				resultsMu.Lock()
				collected = append(collected, fileScanResult{path: rel, matches: matches, truncated: fileTrunc})
				resultsMu.Unlock()
				if approxTotal.Add(int64(len(matches))) >= ContentSearchMaxTotalMatches {
					hitCap.Store(true)
					cancelScan()
					return
				}
			}
		}()
	}

	var walked []string
	walkComplete := false
	var walkErr error

	if useCache {
	feedLoop:
		for _, rel := range cachedFiles {
			select {
			case <-scanCtx.Done():
				break feedLoop
			case jobs <- rel:
			}
		}
	} else {
		level := []string{""}
	walkLoop:
		for len(level) > 0 {
			if scanCtx.Err() != nil {
				break
			}
			listed, err := listWorkspaceDirsWithOptions(scanCtx, root, level, opts.IncludeHidden, opts.RespectGitignore, opts.ExcludedPaths)
			if err != nil {
				if scanCtx.Err() != nil {
					break
				}
				walkErr = err
				cancelScan()
				break
			}
			var next []string
			for i, rel := range level {
				if scanCtx.Err() != nil {
					break walkLoop
				}
				entries, err := validatedEntries(listed[i])
				if err != nil {
					walkErr = err
					cancelScan()
					break walkLoop
				}
				for _, entry := range entries {
					if entry.Other {
						continue
					}
					p := entry.Name
					if rel != "" {
						p = rel + "/" + entry.Name
					}
					if entry.IsDir {
						next = append(next, p)
					} else {
						walked = append(walked, p)
						select {
						case <-scanCtx.Done():
							break walkLoop
						case jobs <- p:
						}
					}
				}
			}
			level = next
		}
		if len(level) == 0 && walkErr == nil && scanCtx.Err() == nil {
			walkComplete = true
		}
	}
	close(jobs)
	wg.Wait()

	if ctx.Err() != nil {
		return ContentSearchResult{}, nil, false, ctx.Err()
	}
	if walkErr != nil {
		return ContentSearchResult{}, nil, false, walkErr
	}

	if walkComplete && !hitCap.Load() {
		sort.Slice(walked, func(i, j int) bool { return strings.ToLower(walked[i]) < strings.ToLower(walked[j]) })
		if walked == nil {
			walked = []string{}
		}
	} else {
		walkComplete = false
		walked = nil
	}

	sort.Slice(collected, func(i, j int) bool {
		return strings.ToLower(collected[i].path) < strings.ToLower(collected[j].path)
	})

	out := ContentSearchResult{
		Truncated: hitCap.Load(),
	}
	total := 0
	for _, item := range collected {
		if total >= ContentSearchMaxTotalMatches {
			out.Truncated = true
			break
		}
		if item.truncated {
			out.Truncated = true
		}
		remaining := ContentSearchMaxTotalMatches - total
		matches := item.matches
		if len(matches) > remaining {
			matches = matches[:remaining]
			out.Truncated = true
		}
		out.Groups = append(out.Groups, ContentFileGroup{
			Path:    item.path,
			Matches: matches,
			Total:   len(matches),
		})
		total += len(matches)
	}
	return out, walked, walkComplete, nil
}

var scanBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 32*1024)
		return &b
	},
}

func scanFileContent(ctx context.Context, root, rel string, matcher *contentMatcher) ([]ContentMatch, bool) {
	bufPtr := scanBufPool.Get().(*[]byte)
	matches, truncated, buf := scanFileContentWithBuf(ctx, root, rel, matcher, *bufPtr)
	*bufPtr = buf[:0]
	scanBufPool.Put(bufPtr)
	return matches, truncated
}

func scanFileContentWithBuf(ctx context.Context, root, rel string, matcher *contentMatcher, buf []byte) ([]ContentMatch, bool, []byte) {
	full, err := JoinRoot(root, rel)
	if err != nil {
		return nil, false, buf
	}
	st, err := os.Stat(full)
	if err != nil || !st.Mode().IsRegular() || st.Size() > ContentSearchMaxFileBytes || st.Size() == 0 {
		return nil, false, buf
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, false, buf
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil || !fst.Mode().IsRegular() || fst.Size() > ContentSearchMaxFileBytes {
		return nil, false, buf
	}

	targetCap := min(int(fst.Size())+1, ContentSearchMaxFileBytes)
	if targetCap < 4096 {
		targetCap = 4096
	}
	if cap(buf) < targetCap {
		buf = make([]byte, 0, targetCap)
	} else {
		buf = buf[:0]
	}

	r := io.LimitReader(f, ContentSearchMaxFileBytes)
	for {
		if ctx.Err() != nil {
			return nil, false, buf
		}
		if len(buf) == cap(buf) {
			if len(buf) >= ContentSearchMaxFileBytes {
				break
			}
			nextCap := min(max(cap(buf)*2, 4096), ContentSearchMaxFileBytes)
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		n, readErr := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, false, buf
		}
	}
	if len(buf) == 0 || bytesContainsNUL(buf) {
		return nil, false, buf
	}

	var matches []ContentMatch
	lineNo := 0
	rem := buf
	for len(rem) > 0 {
		if lineNo&0xff == 0 && ctx.Err() != nil {
			return nil, false, buf
		}
		var line []byte
		if nl := bytes.IndexByte(rem, '\n'); nl >= 0 {
			line = rem[:nl]
			rem = rem[nl+1:]
		} else {
			line = rem
			rem = nil
		}
		lineNo++
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if len(line) == 0 {
			continue
		}
		start, end, ok := matcher.findFirstBytes(line)
		if !ok || !utf8.Valid(line) {
			continue
		}
		if len(matches) >= ContentSearchMaxFileMatches {
			return matches, true, buf
		}
		lineStr := string(line)
		snippet, ms, me := buildMatchSnippet(lineStr, start, end)
		col := utf8.RuneCount(line[:start]) + 1
		matches = append(matches, ContentMatch{
			Path:       rel,
			Line:       lineNo,
			Column:     col,
			Text:       snippet,
			MatchStart: ms,
			MatchEnd:   me,
		})
	}
	return matches, false, buf
}

// buildMatchSnippet trims leading indentation and bounds long lines around the
// matched span, returning the display text and rune offsets [matchStart, matchEnd).
func buildMatchSnippet(line string, byteStart, byteEnd int) (string, int, int) {
	leadTrimmed := 0
	for leadTrimmed < byteStart && leadTrimmed < len(line) {
		r, size := utf8.DecodeRuneInString(line[leadTrimmed:])
		if r != ' ' && r != '\t' {
			break
		}
		leadTrimmed += size
	}
	trimmed := line[leadTrimmed:]
	adjStart := byteStart - leadTrimmed
	adjEnd := byteEnd - leadTrimmed

	runes := []rune(trimmed)
	rStart := utf8.RuneCountInString(trimmed[:adjStart])
	rEnd := utf8.RuneCountInString(trimmed[:adjEnd])

	if len(runes) <= contentSnippetMaxRunes {
		return trimmed, rStart, rEnd
	}

	winStart := 0
	prefix := ""
	if rStart > contentSnippetLeadContext {
		winStart = rStart - contentSnippetLeadContext
		prefix = "…"
	}
	winEnd := min(len(runes), winStart+contentSnippetMaxRunes)
	suffix := ""
	if winEnd < len(runes) {
		suffix = "…"
	}
	snippet := prefix + string(runes[winStart:winEnd]) + suffix
	prefixRunes := utf8.RuneCountInString(prefix)
	ms := prefixRunes + (rStart - winStart)
	me := min(prefixRunes+(winEnd-winStart), prefixRunes+(rEnd-winStart))
	return snippet, ms, me
}
