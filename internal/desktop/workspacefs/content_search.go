package workspacefs

import (
	"bufio"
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
	IncludeGlobs     []string
	ExcludeGlobs     []string
}

// ContentSearchRequest is the optional remote content search payload.
type ContentSearchRequest struct {
	Query   string
	Options ContentSearchOptions
}

// ContentMatch is one matched occurrence within a workspace file.
type ContentMatch struct {
	Path       string
	Line       int // 1-based line number
	Column     int // 1-based rune column of match on line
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
	includeGlobs, excludeGlobs       string
	caseSensitive, wholeWord, regex  bool
	includeHidden, respectGitignore  bool
	hostOnly, hasRemote              bool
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
	includeGlobs := slices.Clone(opts.IncludeGlobs)
	excludeGlobs := slices.Clone(opts.ExcludeGlobs)
	in := contentSearchInput{
		binding:          binding,
		root:             root,
		query:            query,
		exclusions:       strings.Join(excluded, "\x00"),
		includeGlobs:     strings.Join(includeGlobs, "\x00"),
		excludeGlobs:     strings.Join(excludeGlobs, "\x00"),
		caseSensitive:    opts.CaseSensitive,
		wholeWord:        opts.WholeWord,
		regex:            opts.Regex,
		includeHidden:    opts.IncludeHidden,
		respectGitignore: opts.RespectGitignore,
		hostOnly:         hostOnly,
		hasRemote:        remote != nil,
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

	globFilter, err := CompileGlobFilter(includeGlobs, excludeGlobs)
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
	optsCopy.IncludeGlobs = includeGlobs
	optsCopy.ExcludeGlobs = excludeGlobs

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
		var runErr error
		if hostOnly {
			result, runErr = runRemoteContentSearch(ctx, remote, ContentSearchRequest{Query: query, Options: optsCopy})
		} else {
			result, runErr = searchLocalContent(ctx, root, matcher, globFilter, optsCopy)
		}
		s.mu.Lock()
		if s.generation != generation || ctx.Err() != nil {
			s.mu.Unlock()
			return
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
	literal       string
	re            *regexp.Regexp
	caseSensitive bool
	wholeWord     bool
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
			caseSensitive: true,
			wholeWord:     wholeWord,
		}, nil
	}
	// Case-insensitive literal search uses RE2 QuoteMeta for accurate Unicode
	// case folding and exact byte offsets in the original line.
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return nil, ErrInvalidRegex
	}
	return &contentMatcher{
		re:            re,
		caseSensitive: false,
		wholeWord:     wholeWord,
	}, nil
}

// findAll returns byte [start, end) spans for all non-overlapping matches on line.
func (m *contentMatcher) findAll(line string) [][2]int {
	if m.re == nil {
		if m.literal == "" {
			return nil
		}
		var out [][2]int
		offset := 0
		for offset <= len(line) {
			idx := strings.Index(line[offset:], m.literal)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(m.literal)
			if !m.wholeWord || isWordBoundary(line, start, end) {
				out = append(out, [2]int{start, end})
				offset = end
				continue
			}
			_, size := utf8.DecodeRuneInString(line[start:])
			if size <= 0 {
				size = 1
			}
			offset = start + size
		}
		return out
	}
	locs := m.re.FindAllStringIndex(line, -1)
	if len(locs) == 0 {
		return nil
	}
	var out [][2]int
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if end <= start {
			continue
		}
		if !m.wholeWord || isWordBoundary(line, start, end) {
			out = append(out, [2]int{start, end})
		}
	}
	return out
}

// findAllSubmatches returns submatch byte index slices (like regexp.FindAllStringSubmatchIndex)
// for all non-overlapping non-empty matches on line, honoring wholeWord.
func (m *contentMatcher) findAllSubmatches(line string) [][]int {
	if m.re == nil {
		spans := m.findAll(line)
		if len(spans) == 0 {
			return nil
		}
		out := make([][]int, len(spans))
		for i, sp := range spans {
			out[i] = []int{sp[0], sp[1]}
		}
		return out
	}
	subs := m.re.FindAllStringSubmatchIndex(line, -1)
	if len(subs) == 0 {
		return nil
	}
	var out [][]int
	for _, sub := range subs {
		if len(sub) < 2 {
			continue
		}
		start, end := sub[0], sub[1]
		if end <= start {
			continue
		}
		if !m.wholeWord || isWordBoundary(line, start, end) {
			out = append(out, sub)
		}
	}
	return out
}

// findFirst returns byte [start, end) of the first match on line.
func (m *contentMatcher) findFirst(line string) (int, int, bool) {
	spans := m.findAll(line)
	if len(spans) == 0 {
		return 0, 0, false
	}
	return spans[0][0], spans[0][1], true
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isWordBoundary(s string, start, end int) bool {
	if start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(s[:start])
		if isWordRune(prev) {
			return false
		}
	}
	if end < len(s) {
		next, _ := utf8.DecodeRuneInString(s[end:])
		if isWordRune(next) {
			return false
		}
	}
	return true
}

func searchLocalContent(ctx context.Context, root string, matcher *contentMatcher, globFilter *GlobFilter, opts ContentSearchOptions) (ContentSearchResult, error) {
	files, err := walkLocalFilesForContent(ctx, root, opts, globFilter)
	if err != nil {
		return ContentSearchResult{}, err
	}
	if len(files) == 0 {
		return ContentSearchResult{}, nil
	}

	type fileScanResult struct {
		path      string
		matches   []ContentMatch
		truncated bool
	}

	workers := min(ContentSearchMaxWorkers, len(files))
	jobs := make(chan string, workers*2)
	results := make(chan fileScanResult, len(files))
	var approxTotal atomic.Int64
	var hitCap atomic.Bool

	scanCtx, cancelScan := context.WithCancel(ctx)
	defer cancelScan()

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for rel := range jobs {
				if scanCtx.Err() != nil {
					return
				}
				matches, fileTrunc := scanFileContent(scanCtx, root, rel, matcher)
				if len(matches) == 0 {
					continue
				}
				results <- fileScanResult{path: rel, matches: matches, truncated: fileTrunc}
				if approxTotal.Add(int64(len(matches))) >= ContentSearchMaxTotalMatches {
					hitCap.Store(true)
					cancelScan()
					return
				}
			}
		}()
	}

feedLoop:
	for _, rel := range files {
		select {
		case <-scanCtx.Done():
			break feedLoop
		case jobs <- rel:
		}
	}
	close(jobs)
	wg.Wait()
	close(results)

	if ctx.Err() != nil {
		return ContentSearchResult{}, ctx.Err()
	}

	var collected []fileScanResult
	for res := range results {
		collected = append(collected, res)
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
	return out, nil
}

func walkLocalFilesForContent(ctx context.Context, root string, opts ContentSearchOptions, globFilter *GlobFilter) ([]string, error) {
	if globFilter == nil && (len(opts.IncludeGlobs) > 0 || len(opts.ExcludeGlobs) > 0) {
		var err error
		globFilter, err = CompileGlobFilter(opts.IncludeGlobs, opts.ExcludeGlobs)
		if err != nil {
			return nil, err
		}
	}
	first, err := listWorkspaceDirsWithOptions(ctx, root, []string{""}, opts.IncludeHidden, opts.RespectGitignore, opts.ExcludedPaths)
	if err != nil {
		return nil, err
	}
	var out []string
	level := []string{""}
	listed := first
	for len(level) > 0 {
		var next []string
		for i, rel := range level {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			entries, err := validatedEntries(listed[i])
			if err != nil {
				return nil, err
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
					if globFilter != nil && globFilter.PruneDir(p) {
						continue
					}
					next = append(next, p)
				} else {
					if globFilter != nil && !globFilter.MatchFile(p) {
						continue
					}
					out = append(out, p)
				}
			}
		}
		level = next
		if len(level) == 0 {
			break
		}
		listed, err = listWorkspaceDirsWithOptions(ctx, root, level, opts.IncludeHidden, opts.RespectGitignore, opts.ExcludedPaths)
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

func scanFileContent(ctx context.Context, root, rel string, matcher *contentMatcher) ([]ContentMatch, bool) {
	full, err := JoinRoot(root, rel)
	if err != nil {
		return nil, false
	}
	st, err := os.Stat(full)
	if err != nil || !st.Mode().IsRegular() || st.Size() > ContentSearchMaxFileBytes || st.Size() == 0 {
		return nil, false
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil || !fst.Mode().IsRegular() || fst.Size() > ContentSearchMaxFileBytes {
		return nil, false
	}

	reader := bufio.NewReaderSize(io.LimitReader(f, ContentSearchMaxFileBytes), 32*1024)
	var matches []ContentMatch
	lineNo := 0
	for {
		if ctx.Err() != nil {
			return nil, false
		}
		raw, readErr := reader.ReadBytes('\n')
		if len(raw) == 0 && readErr != nil {
			break
		}
		if bytesContainsNUL(raw) {
			return nil, false
		}
		lineNo++
		if len(raw) > 0 && raw[len(raw)-1] == '\n' {
			raw = raw[:len(raw)-1]
		}
		if len(raw) > 0 && raw[len(raw)-1] == '\r' {
			raw = raw[:len(raw)-1]
		}
		if len(raw) > 0 && utf8.Valid(raw) {
			line := string(raw)
			spans := matcher.findAll(line)
			for _, sp := range spans {
				if len(matches) >= ContentSearchMaxFileMatches {
					if remainingHasNUL(ctx, reader) {
						return nil, false
					}
					return matches, true
				}
				start, end := sp[0], sp[1]
				snippet, ms, me := buildMatchSnippet(line, start, end)
				col := utf8.RuneCountInString(line[:start]) + 1
				matches = append(matches, ContentMatch{
					Path:       rel,
					Line:       lineNo,
					Column:     col,
					Text:       snippet,
					MatchStart: ms,
					MatchEnd:   me,
				})
			}
		}
		if readErr != nil {
			break
		}
	}
	return matches, false
}

func remainingHasNUL(ctx context.Context, r io.Reader) bool {
	var buf [32 * 1024]byte
	for {
		if ctx.Err() != nil {
			return false
		}
		n, err := r.Read(buf[:])
		if n > 0 && bytesContainsNUL(buf[:n]) {
			return true
		}
		if err != nil {
			return false
		}
	}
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
