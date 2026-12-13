package terminal

import (
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// maxSearchMatches caps total stored matches to protect memory and UI
	// responsiveness on broad queries across 10-20 MB scrollback buffers.
	maxSearchMatches = 10000

	// searchRefreshInterval throttles passive re-indexing when streaming output
	// arrives while a search query is active.
	searchRefreshInterval = 150 * time.Millisecond
)

// SearchOptions configures terminal output search.
type SearchOptions struct {
	CaseSensitive bool
	Regex         bool
}

// SearchMatch locates one match on a single visual row in scrollback+screen
// coordinates. StartCol is inclusive and EndCol is exclusive, in cell columns.
type SearchMatch struct {
	Row      int
	StartCol int
	EndCol   int
}

// SearchState is a read-only snapshot of the terminal's current search state.
type SearchState struct {
	Query        string
	Options      SearchOptions
	Active       int  // 0-based index of the current match, or -1 when none
	Total        int  // total number of matches (up to maxSearchMatches)
	Capped       bool // true when matches reached maxSearchMatches
	InvalidRegex bool // true when Options.Regex is set and Query failed regexp.Compile
	AltScreen    bool // true when the terminal is in alternate screen mode
}

type searchSpan struct {
	x0, x1 int
	active bool
}

// searchScratch holds reusable buffers private to a single scan execution so
// Unicode case-insensitive scanning avoids per-line heap allocations.
type searchScratch struct {
	lowerRunes []rune
	colPrefix  []int
}

func (s *searchScratch) reset() {
	s.lowerRunes = nil
	s.colPrefix = nil
}

type searchController struct {
	query            string
	opts             SearchOptions
	re               *regexp.Regexp
	invalidRegex     bool
	altScreen        bool
	snapshotVersion  uint64
	snapshotRaw      string
	hasSnapshot      bool
	snapshotLines    []string // kept nil; retained for white-box test compatibility
	matches          []SearchMatch
	uniqueMarkerRows []int
	matchesVersion   uint64
	active           int
	capped           bool
	lastRefresh      time.Time

	gen                   uint64
	genAtomic             atomic.Uint64
	pending               bool
	pendingScrollToActive bool
	workerRunning         bool
	workerDone            chan struct{}

	// testLines overrides vt.Terminal text extraction in unit tests that do not
	// load the native libghostty-vt shared library.
	testLines     []string
	testAltScreen bool
	testScrollRow int
	hasTestSource bool
	forceAsync    bool
}

func (sc *searchController) bumpGenLocked() uint64 {
	sc.gen++
	sc.genAtomic.Store(sc.gen)
	return sc.gen
}

// SetSearch updates the active search query and options, refreshes matches,
// scrolls to the active match, and schedules a redraw. An empty query clears
// the search and releases cached line snapshots.
func (t *Terminal) SetSearch(query string, opts SearchOptions) SearchState {
	t.mu.Lock()
	if query == "" {
		t.clearSearchLocked()
		st := t.searchStateLocked()
		t.mu.Unlock()
		t.redraw()
		return st
	}
	if t.closed {
		st := t.searchStateLocked()
		t.mu.Unlock()
		return st
	}
	t.search.query = query
	t.search.opts = opts
	t.search.re = nil
	t.search.invalidRegex = false
	if opts.Regex {
		if _, err := regexp.Compile(query); err != nil {
			t.search.bumpGenLocked()
			t.search.pending = false
			t.search.pendingScrollToActive = false
			t.search.invalidRegex = true
			t.search.matches = nil
			t.search.uniqueMarkerRows = nil
			t.search.active = -1
			t.search.capped = false
			t.search.matchesVersion = t.contentVersion
			st := t.searchStateLocked()
			t.mu.Unlock()
			t.redraw()
			return st
		}
		pattern := query
		if !opts.CaseSensitive {
			pattern = "(?i)" + query
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			t.search.bumpGenLocked()
			t.search.pending = false
			t.search.pendingScrollToActive = false
			t.search.invalidRegex = true
			t.search.matches = nil
			t.search.uniqueMarkerRows = nil
			t.search.active = -1
			t.search.capped = false
			t.search.matchesVersion = t.contentVersion
			st := t.searchStateLocked()
			t.mu.Unlock()
			t.redraw()
			return st
		}
		t.search.re = re
	}

	t.search.bumpGenLocked()
	if t.search.hasTestSource && !t.search.forceAsync {
		t.rebuildSearchLocked(true)
		st := t.searchStateLocked()
		t.mu.Unlock()
		t.redraw()
		return st
	}
	if !t.search.hasTestSource && t.term == nil {
		t.search.matches = nil
		t.search.uniqueMarkerRows = nil
		t.search.active = -1
		t.search.capped = false
		t.search.altScreen = false
		t.search.matchesVersion = t.contentVersion
		st := t.searchStateLocked()
		t.mu.Unlock()
		t.redraw()
		return st
	}

	t.search.lastRefresh = time.Now()
	t.search.pending = true
	t.search.pendingScrollToActive = true
	t.ensureSearchWorkerLocked()
	st := t.searchStateLocked()
	t.mu.Unlock()
	t.redraw()
	return st
}

// SearchNext moves to the next match (wrapping around), scrolls it into view,
// and returns the updated search state.
func (t *Terminal) SearchNext() SearchState {
	return t.stepSearch(1)
}

// SearchPrev moves to the previous match (wrapping around), scrolls it into
// view, and returns the updated search state.
func (t *Terminal) SearchPrev() SearchState {
	return t.stepSearch(-1)
}

func (t *Terminal) stepSearch(delta int) SearchState {
	t.mu.Lock()
	if t.search.query == "" || t.search.invalidRegex {
		st := t.searchStateLocked()
		t.mu.Unlock()
		return st
	}
	if t.search.matchesVersion != t.contentVersion && !t.closed {
		if t.search.hasTestSource && !t.search.forceAsync {
			t.rebuildSearchLocked(false)
		} else if t.term != nil || t.search.forceAsync {
			t.search.lastRefresh = time.Now()
			t.search.pending = true
			t.ensureSearchWorkerLocked()
		}
	}
	n := len(t.search.matches)
	if n > 0 && !t.search.altScreen {
		if t.search.active < 0 || t.search.active >= n {
			t.search.active = 0
		} else {
			t.search.active = (t.search.active + delta + n) % n
		}
		t.scrollToMatchLocked(t.search.matches[t.search.active])
	}
	st := t.searchStateLocked()
	t.mu.Unlock()
	t.redraw()
	return st
}

// ClearSearch clears the current search query, highlights, and cached text
// snapshot to avoid retaining extra memory while idle.
func (t *Terminal) ClearSearch() {
	t.mu.Lock()
	had := t.search.query != "" || len(t.search.matches) > 0 || t.search.hasSnapshot || len(t.search.snapshotLines) > 0
	t.clearSearchLocked()
	t.mu.Unlock()
	if had {
		t.redraw()
	}
}

// SearchState returns a read-only snapshot of the current search state. When a
// search is active and new terminal output has arrived, it schedules a
// throttled background refresh without blocking the UI thread.
func (t *Terminal) SearchState() SearchState {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.maybeScheduleSearchRefreshLocked(time.Now())
	return t.searchStateLocked()
}

func (t *Terminal) clearSearchLocked() {
	t.search.bumpGenLocked()
	t.search.query = ""
	t.search.opts = SearchOptions{}
	t.search.re = nil
	t.search.invalidRegex = false
	t.search.altScreen = false
	t.search.snapshotVersion = 0
	t.search.snapshotRaw = ""
	t.search.hasSnapshot = false
	t.search.snapshotLines = nil
	t.search.matches = nil
	t.search.uniqueMarkerRows = nil
	t.search.matchesVersion = 0
	t.search.active = -1
	t.search.capped = false
	t.search.lastRefresh = time.Time{}
	t.search.pending = false
	t.search.pendingScrollToActive = false
}

func (t *Terminal) searchStateLocked() SearchState {
	active := t.search.active
	if len(t.search.matches) == 0 {
		active = -1
	}
	return SearchState{
		Query:        t.search.query,
		Options:      t.search.opts,
		Active:       active,
		Total:        len(t.search.matches),
		Capped:       t.search.capped,
		InvalidRegex: t.search.invalidRegex,
		AltScreen:    t.search.altScreen,
	}
}

// maybeScheduleSearchRefreshLocked wakes the background search worker when new
// output has arrived and the refresh throttle interval has elapsed. It never
// scans text synchronously on the caller's thread.
func (t *Terminal) maybeScheduleSearchRefreshLocked(now time.Time) {
	if t.closed || t.search.query == "" || t.search.invalidRegex {
		return
	}
	if t.search.matchesVersion == t.contentVersion {
		return
	}
	if !t.search.lastRefresh.IsZero() && now.Sub(t.search.lastRefresh) < searchRefreshInterval {
		return
	}
	if t.search.hasTestSource && !t.search.forceAsync {
		return
	}
	if !t.search.hasTestSource && t.term == nil {
		return
	}
	t.search.lastRefresh = now
	t.search.pending = true
	t.ensureSearchWorkerLocked()
}

func (t *Terminal) ensureSearchWorkerLocked() {
	if t.search.workerRunning || t.closed {
		return
	}
	t.search.workerRunning = true
	t.search.workerDone = make(chan struct{})
	go t.searchWorker()
}

func (t *Terminal) searchWorker() {
	var scratch searchScratch
	defer func() {
		scratch.reset()
		t.mu.Lock()
		var done chan struct{}
		if t.search.workerRunning {
			t.search.workerRunning = false
			done = t.search.workerDone
			t.search.workerDone = nil
		}
		t.mu.Unlock()
		if done != nil {
			close(done)
		}
	}()

	for {
		t.mu.Lock()
		if t.closed || !t.search.pending || t.search.query == "" || t.search.invalidRegex {
			t.search.pending = false
			t.search.pendingScrollToActive = false
			t.search.workerRunning = false
			done := t.search.workerDone
			t.search.workerDone = nil
			t.mu.Unlock()
			if done != nil {
				close(done)
			}
			return
		}
		t.search.pending = false
		scrollToActive := t.search.pendingScrollToActive
		t.search.pendingScrollToActive = false

		gen := t.search.gen
		query := t.search.query
		opts := t.search.opts
		re := t.search.re
		contentVer := t.contentVersion

		altScreen, raw := t.snapshotSearchRawLocked(contentVer)
		t.mu.Unlock()

		var matches []SearchMatch
		var uniqueRows []int
		var capped bool
		var cancelled bool
		if !altScreen && raw != "" {
			matches, uniqueRows, capped, cancelled = searchRawText(
				raw, query, opts, re, maxSearchMatches,
				&scratch, &t.search.genAtomic, gen,
			)
			if cancelled {
				continue
			}
		}

		t.mu.Lock()
		if t.closed || t.search.gen != gen {
			t.mu.Unlock()
			continue
		}
		t.publishSearchResultsLocked(matches, uniqueRows, capped, altScreen, contentVer, scrollToActive)
		t.mu.Unlock()
		t.redraw()
	}
}

func (t *Terminal) snapshotSearchRawLocked(contentVer uint64) (altScreen bool, raw string) {
	if t.search.hasTestSource {
		altScreen = t.search.testAltScreen
		if altScreen {
			return true, ""
		}
		if !t.search.hasSnapshot || t.search.snapshotVersion != contentVer {
			t.search.snapshotRaw = strings.Join(t.search.testLines, "\n")
			t.search.snapshotVersion = contentVer
			t.search.hasSnapshot = true
		}
		return false, t.search.snapshotRaw
	}
	if t.term == nil {
		return false, ""
	}
	altScreen = t.term.AltScreen()
	if altScreen {
		return true, ""
	}
	if !t.search.hasSnapshot || t.search.snapshotVersion != contentVer {
		t.search.snapshotRaw = t.term.LinesText()
		t.search.snapshotVersion = contentVer
		t.search.hasSnapshot = true
	}
	return false, t.search.snapshotRaw
}

func (t *Terminal) rebuildSearchLocked(scrollToActive bool) {
	t.search.lastRefresh = time.Now()
	contentVer := t.contentVersion
	altScreen, raw := t.snapshotSearchRawLocked(contentVer)
	var matches []SearchMatch
	var uniqueRows []int
	var capped bool
	if !altScreen && raw != "" {
		var scratch searchScratch
		matches, uniqueRows, capped, _ = searchRawText(raw, t.search.query, t.search.opts, t.search.re, maxSearchMatches, &scratch, nil, 0)
	}
	t.publishSearchResultsLocked(matches, uniqueRows, capped, altScreen, contentVer, scrollToActive)
}

func (t *Terminal) publishSearchResultsLocked(
	matches []SearchMatch,
	uniqueRows []int,
	capped bool,
	altScreen bool,
	contentVer uint64,
	scrollToActive bool,
) {
	t.search.matchesVersion = contentVer
	t.search.altScreen = altScreen

	var prevMatch SearchMatch
	hadPrev := t.search.active >= 0 && t.search.active < len(t.search.matches)
	if hadPrev {
		prevMatch = t.search.matches[t.search.active]
	}

	if altScreen {
		t.search.matches = nil
		t.search.uniqueMarkerRows = nil
		t.search.active = -1
		t.search.capped = false
		return
	}

	t.search.matches = matches
	t.search.uniqueMarkerRows = uniqueRows
	t.search.capped = capped
	if len(matches) == 0 {
		t.search.active = -1
		return
	}

	if scrollToActive {
		viewportTop := 0
		if !t.search.hasTestSource && t.term != nil {
			viewportTop = int(t.term.Scrollbar().Offset)
		}
		idx := sort.Search(len(matches), func(i int) bool {
			return matches[i].Row >= viewportTop
		})
		if idx >= len(matches) {
			idx = 0
		}
		t.search.active = idx
		t.scrollToMatchLocked(matches[idx])
		return
	}

	if hadPrev {
		idx := sort.Search(len(matches), func(i int) bool {
			m := matches[i]
			return m.Row > prevMatch.Row || (m.Row == prevMatch.Row && m.StartCol >= prevMatch.StartCol)
		})
		if idx >= len(matches) {
			idx = 0
		}
		t.search.active = idx
	} else if t.search.active < 0 || t.search.active >= len(matches) {
		t.search.active = 0
	}
}

func (t *Terminal) scrollToMatchLocked(m SearchMatch) {
	if t.search.altScreen {
		return
	}
	if t.search.hasTestSource {
		rows := max(t.size.rows, 1)
		total := len(t.search.testLines)
		target := max(0, m.Row-rows/2)
		if total > rows {
			target = min(target, total-rows)
		}
		t.search.testScrollRow = target
		return
	}
	if t.term == nil {
		return
	}
	sb := t.term.Scrollbar()
	rows := int(sb.Len)
	if rows <= 0 {
		rows = max(t.size.rows, 1)
	}
	target := max(0, m.Row-rows/2)
	if sb.Total > sb.Len {
		target = min(target, int(sb.Total-sb.Len))
	}
	t.term.ScrollToRow(target)
}

// collectVisibleSearchSpansLocked populates per-row visible search spans for
// [viewportOffset, viewportOffset+rows) using O(log M) binary search and
// returns precomputed scrollbar marker row indices plus the active match row
// (or -1). t.mu must be held.
func (t *Terminal) collectVisibleSearchSpansLocked(viewportOffset, rows int, dst [][]searchSpan) (markerRows []int, activeRow int) {
	activeRow = -1
	for y := range dst {
		dst[y] = dst[y][:0]
	}
	matches := t.search.matches
	if len(matches) == 0 || t.search.altScreen {
		return nil, -1
	}
	if t.search.active >= 0 && t.search.active < len(matches) {
		activeRow = matches[t.search.active].Row
	}
	if rows > 0 && len(dst) > 0 {
		viewportEnd := viewportOffset + rows
		start := sort.Search(len(matches), func(i int) bool {
			return matches[i].Row >= viewportOffset
		})
		for i := start; i < len(matches); i++ {
			m := matches[i]
			if m.Row >= viewportEnd {
				break
			}
			y := m.Row - viewportOffset
			if y >= 0 && y < len(dst) {
				dst[y] = append(dst[y], searchSpan{x0: m.StartCol, x1: m.EndCol, active: i == t.search.active})
			}
		}
	}
	return t.search.uniqueMarkerRows, activeRow
}

// searchRawText streams over newline-delimited rows in raw without allocating
// a []string split, finding all non-overlapping matches up to limit and
// precomputing deduplicated marker row indices. If genAtomic is non-nil and its
// value differs from expectedGen, scanning aborts early with cancelled=true.
func searchRawText(
	raw string,
	query string,
	opts SearchOptions,
	re *regexp.Regexp,
	limit int,
	scratch *searchScratch,
	genAtomic *atomic.Uint64,
	expectedGen uint64,
) (out []SearchMatch, uniqueRows []int, capped bool, cancelled bool) {
	if query == "" || raw == "" || limit <= 0 {
		return nil, nil, false, false
	}
	if scratch == nil {
		scratch = &searchScratch{}
	}

	appendMatch := func(row, c0, c1 int) bool {
		if len(out) >= limit {
			capped = true
			return false
		}
		out = append(out, SearchMatch{Row: row, StartCol: c0, EndCol: c1})
		if len(uniqueRows) == 0 || uniqueRows[len(uniqueRows)-1] != row {
			uniqueRows = append(uniqueRows, row)
		}
		return true
	}

	if opts.Regex {
		if re == nil {
			return nil, nil, false, false
		}
		row := 0
		for pos := 0; ; row++ {
			if genAtomic != nil && (row&63) == 0 && genAtomic.Load() != expectedGen {
				return nil, nil, false, true
			}
			nl := strings.IndexByte(raw[pos:], '\n')
			var line string
			if nl < 0 {
				line = raw[pos:]
			} else {
				line = raw[pos : pos+nl]
			}
			if line != "" {
				remaining := limit - len(out)
				locs := re.FindAllStringIndex(line, remaining+1)
				for _, loc := range locs {
					if loc[0] == loc[1] {
						continue
					}
					if len(out) >= limit {
						return out, uniqueRows, true, false
					}
					c0, c1 := byteRangeToCellCols(line, loc[0], loc[1])
					appendMatch(row, c0, c1)
				}
			}
			if nl < 0 {
				break
			}
			pos += nl + 1
		}
		return out, uniqueRows, capped, false
	}

	if opts.CaseSensitive {
		qLen := len(query)
		row := 0
		for pos := 0; ; row++ {
			if genAtomic != nil && (row&63) == 0 && genAtomic.Load() != expectedGen {
				return nil, nil, false, true
			}
			nl := strings.IndexByte(raw[pos:], '\n')
			var line string
			if nl < 0 {
				line = raw[pos:]
			} else {
				line = raw[pos : pos+nl]
			}
			if len(line) >= qLen {
				off := 0
				for off <= len(line)-qLen {
					idx := strings.Index(line[off:], query)
					if idx < 0 {
						break
					}
					if len(out) >= limit {
						return out, uniqueRows, true, false
					}
					start := off + idx
					end := start + qLen
					c0, c1 := byteRangeToCellCols(line, start, end)
					appendMatch(row, c0, c1)
					off = end
				}
			}
			if nl < 0 {
				break
			}
			pos += nl + 1
		}
		return out, uniqueRows, capped, false
	}

	// Case-insensitive substring search.
	asciiQuery := isASCII(query)
	lowerQuery := strings.ToLower(query)
	queryRunes := []rune(lowerQuery)
	if len(queryRunes) == 0 {
		return nil, nil, false, false
	}
	q0 := queryRunes[0]
	qRuneLen := len(queryRunes)
	qByteLen := len(lowerQuery)

	row := 0
	for pos := 0; ; row++ {
		if genAtomic != nil && (row&63) == 0 && genAtomic.Load() != expectedGen {
			return nil, nil, false, true
		}
		nl := strings.IndexByte(raw[pos:], '\n')
		var line string
		if nl < 0 {
			line = raw[pos:]
		} else {
			line = raw[pos : pos+nl]
		}
		if line != "" {
			if asciiQuery && isASCII(line) {
				if len(line) >= qByteLen {
					off := 0
					for off <= len(line)-qByteLen {
						idx := indexASCIIFold(line[off:], lowerQuery)
						if idx < 0 {
							break
						}
						if len(out) >= limit {
							return out, uniqueRows, true, false
						}
						start := off + idx
						end := start + qByteLen
						appendMatch(row, start, end)
						off = end
					}
				}
			} else {
				// Unicode-safe case-insensitive rune matching reusing scratch buffers.
				lowerRunes := scratch.lowerRunes[:0]
				for _, r := range line {
					if r < utf8.RuneSelf {
						if r >= 'A' && r <= 'Z' {
							r += 'a' - 'A'
						}
					} else {
						r = unicode.ToLower(r)
					}
					lowerRunes = append(lowerRunes, r)
				}
				scratch.lowerRunes = lowerRunes
				if len(lowerRunes) >= qRuneLen {
					var colPrefix []int
					limitIdx := len(lowerRunes) - qRuneLen
					for i := 0; i <= limitIdx; {
						if lowerRunes[i] != q0 {
							i++
							continue
						}
						matched := true
						for j := 1; j < qRuneLen; j++ {
							if lowerRunes[i+j] != queryRunes[j] {
								matched = false
								break
							}
						}
						if !matched {
							i++
							continue
						}
						if len(out) >= limit {
							return out, uniqueRows, true, false
						}
						if colPrefix == nil {
							colPrefix = buildLineCellCols(line, scratch.colPrefix)
							scratch.colPrefix = colPrefix
						}
						c0 := colPrefix[i]
						c1 := max(colPrefix[i+qRuneLen], c0+1)
						appendMatch(row, c0, c1)
						i += qRuneLen
					}
				}
			}
		}
		if nl < 0 {
			break
		}
		pos += nl + 1
	}
	return out, uniqueRows, capped, false
}

// indexASCIIFold returns the index of the first case-insensitive occurrence of
// lowerNeedle (already ASCII lowercase, non-empty) in ASCII string s, or -1.
// Performs zero heap allocations.
func indexASCIIFold(s, lowerNeedle string) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return 0
	}
	if len(s) < nLen {
		return -1
	}
	c0 := lowerNeedle[0]
	c0Upper := c0
	if c0 >= 'a' && c0 <= 'z' {
		c0Upper = c0 - ('a' - 'A')
	}
	limit := len(s) - nLen
	if c0 == c0Upper {
		for i := 0; i <= limit; {
			off := strings.IndexByte(s[i:limit+1], c0)
			if off < 0 {
				return -1
			}
			i += off
			if matchASCIIFoldTail(s[i+1:i+nLen], lowerNeedle[1:]) {
				return i
			}
			i++
		}
		return -1
	}
	for i := 0; i <= limit; i++ {
		b := s[i]
		if b != c0 && b != c0Upper {
			continue
		}
		if matchASCIIFoldTail(s[i+1:i+nLen], lowerNeedle[1:]) {
			return i
		}
	}
	return -1
}

func matchASCIIFoldTail(s, lowerTail string) bool {
	for j := 0; j < len(lowerTail); j++ {
		b := s[j]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerTail[j] {
			return false
		}
	}
	return true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func byteRangeToCellCols(line string, byteStart, byteEnd int) (startCol, endCol int) {
	if isASCII(line) {
		return byteStart, max(byteEnd, byteStart+1)
	}
	col := 0
	startSet := false
	for off, r := range line {
		if !startSet && off >= byteStart {
			startCol = col
			startSet = true
		}
		if off >= byteEnd {
			endCol = col
			return startCol, max(endCol, startCol+1)
		}
		col += runeCellWidth(r)
	}
	if !startSet {
		startCol = col
	}
	endCol = col
	return startCol, max(endCol, startCol+1)
}

func buildLineCellCols(line string, dst []int) []int {
	dst = dst[:0]
	col := 0
	for _, r := range line {
		dst = append(dst, col)
		col += runeCellWidth(r)
	}
	dst = append(dst, col)
	return dst
}

// runeCellWidth returns the terminal cell width (0, 1, or 2) of rune r.
func runeCellWidth(r rune) int {
	if r < 0x20 || (r >= 0x7f && r < 0xa0) {
		return 0
	}
	if r < utf8.RuneSelf {
		return 1
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

// isWideRune reports whether r occupies two cells in a terminal grid
// (East Asian Wide/Fullwidth ranges and standard emoji blocks).
func isWideRune(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115f,
		r == 0x2329 || r == 0x232a,
		r >= 0x2e80 && r <= 0x303e,
		r >= 0x3040 && r <= 0xa4cf && r != 0x303f,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe10 && r <= 0xfe19,
		r >= 0xfe30 && r <= 0xfe6f,
		r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1f64f,
		r >= 0x1f680 && r <= 0x1f6ff,
		r >= 0x1f900 && r <= 0x1f9ff,
		r >= 0x1fa00 && r <= 0x1faff,
		r >= 0x20000 && r <= 0x3fffd:
		return true
	}
	return false
}
