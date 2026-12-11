package terminal

import (
	"regexp"
	"strings"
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

type searchController struct {
	query           string
	opts            SearchOptions
	re              *regexp.Regexp
	invalidRegex    bool
	altScreen       bool
	snapshotVersion uint64
	snapshotLines   []string
	matches         []SearchMatch
	matchesVersion  uint64
	active          int
	capped          bool
	lastRefresh     time.Time
	// testLines overrides vt.Terminal text extraction in unit tests that do not
	// load the native libghostty-vt shared library.
	testLines     []string
	testAltScreen bool
	testScrollRow int
	hasTestSource bool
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
	t.search.query = query
	t.search.opts = opts
	t.search.re = nil
	t.search.invalidRegex = false
	if opts.Regex {
		if _, err := regexp.Compile(query); err != nil {
			t.search.invalidRegex = true
			t.search.matches = nil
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
			t.search.invalidRegex = true
			t.search.matches = nil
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
	t.rebuildSearchLocked(true)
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
	if t.search.matchesVersion != t.contentVersion {
		t.rebuildSearchLocked(false)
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

// ClearSearch clears the current search query, highlights, and cached line
// snapshot to avoid retaining extra memory while idle.
func (t *Terminal) ClearSearch() {
	t.mu.Lock()
	had := t.search.query != "" || len(t.search.matches) > 0 || len(t.search.snapshotLines) > 0
	t.clearSearchLocked()
	t.mu.Unlock()
	if had {
		t.redraw()
	}
}

// SearchState returns a read-only snapshot of the current search state. When a
// search is active and new terminal output has arrived, it lazily refreshes the
// match index on a throttled cadence.
func (t *Terminal) SearchState() SearchState {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.maybeRefreshSearchLocked(time.Now())
	return t.searchStateLocked()
}

func (t *Terminal) clearSearchLocked() {
	t.search.query = ""
	t.search.opts = SearchOptions{}
	t.search.re = nil
	t.search.invalidRegex = false
	t.search.altScreen = false
	t.search.snapshotVersion = 0
	t.search.snapshotLines = nil
	t.search.matches = nil
	t.search.matchesVersion = 0
	t.search.active = -1
	t.search.capped = false
	t.search.lastRefresh = time.Time{}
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

func (t *Terminal) maybeRefreshSearchLocked(now time.Time) {
	if t.search.query == "" || t.search.invalidRegex {
		return
	}
	if t.search.matchesVersion == t.contentVersion {
		return
	}
	if !t.search.lastRefresh.IsZero() && now.Sub(t.search.lastRefresh) < searchRefreshInterval {
		return
	}
	t.rebuildSearchLocked(false)
}

func (t *Terminal) rebuildSearchLocked(scrollToActive bool) {
	t.search.lastRefresh = time.Now()
	t.search.matchesVersion = t.contentVersion

	var prevMatch SearchMatch
	hadPrev := t.search.active >= 0 && t.search.active < len(t.search.matches)
	if hadPrev {
		prevMatch = t.search.matches[t.search.active]
	}

	altScreen := false
	if t.search.hasTestSource {
		altScreen = t.search.testAltScreen
	} else if t.term != nil {
		altScreen = t.term.AltScreen()
	}
	t.search.altScreen = altScreen
	if altScreen {
		t.search.matches = nil
		t.search.active = -1
		t.search.capped = false
		return
	}

	if t.search.snapshotLines == nil || t.search.snapshotVersion != t.contentVersion {
		if t.search.hasTestSource {
			t.search.snapshotLines = append(t.search.snapshotLines[:0], t.search.testLines...)
		} else if t.term != nil {
			raw := t.term.LinesText()
			if raw == "" {
				t.search.snapshotLines = t.search.snapshotLines[:0]
			} else {
				t.search.snapshotLines = strings.Split(raw, "\n")
			}
		} else {
			t.search.snapshotLines = nil
		}
		t.search.snapshotVersion = t.contentVersion
	}

	matches, capped := searchLines(t.search.snapshotLines, t.search.query, t.search.opts, t.search.re, maxSearchMatches)
	t.search.matches = matches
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
		idx := 0
		for i, m := range matches {
			if m.Row >= viewportTop {
				idx = i
				break
			}
		}
		t.search.active = idx
		t.scrollToMatchLocked(matches[idx])
		return
	}

	if hadPrev {
		idx := 0
		for i, m := range matches {
			if m.Row > prevMatch.Row || (m.Row == prevMatch.Row && m.StartCol >= prevMatch.StartCol) {
				idx = i
				break
			}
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
		total := len(t.search.snapshotLines)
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
// [viewportOffset, viewportOffset+rows) and returns scrollbar marker row indices
// plus the active match row (or -1). t.mu must be held.
func (t *Terminal) collectVisibleSearchSpansLocked(viewportOffset, rows int, dst [][]searchSpan) (markerRows []int, activeRow int) {
	activeRow = -1
	for y := range dst {
		dst[y] = dst[y][:0]
	}
	if len(t.search.matches) == 0 || t.search.altScreen {
		return nil, -1
	}
	viewportEnd := viewportOffset + rows
	lastMarkerRow := -1
	for i, m := range t.search.matches {
		isActive := i == t.search.active
		if isActive {
			activeRow = m.Row
		}
		if m.Row != lastMarkerRow {
			markerRows = append(markerRows, m.Row)
			lastMarkerRow = m.Row
		}
		if m.Row >= viewportOffset && m.Row < viewportEnd {
			y := m.Row - viewportOffset
			dst[y] = append(dst[y], searchSpan{x0: m.StartCol, x1: m.EndCol, active: isActive})
		}
	}
	return markerRows, activeRow
}

// searchLines finds all non-overlapping matches across visual rows up to limit.
func searchLines(lines []string, query string, opts SearchOptions, re *regexp.Regexp, limit int) ([]SearchMatch, bool) {
	if query == "" || len(lines) == 0 || limit <= 0 {
		return nil, false
	}
	var out []SearchMatch
	capped := false

	if opts.Regex {
		if re == nil {
			return nil, false
		}
		for row, line := range lines {
			if line == "" {
				continue
			}
			remaining := limit - len(out)
			locs := re.FindAllStringIndex(line, remaining+1)
			for _, loc := range locs {
				if loc[0] == loc[1] {
					continue
				}
				if len(out) >= limit {
					capped = true
					return out, capped
				}
				c0, c1 := byteRangeToCellCols(line, loc[0], loc[1])
				out = append(out, SearchMatch{Row: row, StartCol: c0, EndCol: c1})
			}
		}
		return out, capped
	}

	if opts.CaseSensitive {
		qLen := len(query)
		for row, line := range lines {
			if len(line) < qLen {
				continue
			}
			off := 0
			for off <= len(line)-qLen {
				idx := strings.Index(line[off:], query)
				if idx < 0 {
					break
				}
				if len(out) >= limit {
					capped = true
					return out, capped
				}
				start := off + idx
				end := start + qLen
				c0, c1 := byteRangeToCellCols(line, start, end)
				out = append(out, SearchMatch{Row: row, StartCol: c0, EndCol: c1})
				off = end
			}
		}
		return out, capped
	}

	// Case-insensitive substring search.
	asciiQuery := isASCII(query)
	lowerQuery := strings.ToLower(query)
	queryRunes := []rune(lowerQuery)
	if len(queryRunes) == 0 {
		return nil, false
	}

	for row, line := range lines {
		if line == "" {
			continue
		}
		if asciiQuery && isASCII(line) {
			qLen := len(lowerQuery)
			if len(line) < qLen {
				continue
			}
			lowerLine := strings.ToLower(line)
			off := 0
			for off <= len(lowerLine)-qLen {
				idx := strings.Index(lowerLine[off:], lowerQuery)
				if idx < 0 {
					break
				}
				if len(out) >= limit {
					capped = true
					return out, capped
				}
				start := off + idx
				end := start + qLen
				out = append(out, SearchMatch{Row: row, StartCol: start, EndCol: end})
				off = end
			}
			continue
		}

		// Unicode-safe case-insensitive rune matching with exact cell column mapping.
		origRunes := []rune(line)
		if len(origRunes) < len(queryRunes) {
			continue
		}
		lowerRunes := make([]rune, len(origRunes))
		for i, r := range origRunes {
			lowerRunes[i] = unicode.ToLower(r)
		}
		var colPrefix []int
		for i := 0; i <= len(lowerRunes)-len(queryRunes); {
			matched := true
			for j := range queryRunes {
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
				capped = true
				return out, capped
			}
			if colPrefix == nil {
				colPrefix = buildRuneCellCols(origRunes)
			}
			c0 := colPrefix[i]
			c1 := max(colPrefix[i+len(queryRunes)], c0+1)
			out = append(out, SearchMatch{Row: row, StartCol: c0, EndCol: c1})
			i += len(queryRunes)
		}
	}
	return out, capped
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

func buildRuneCellCols(runes []rune) []int {
	cols := make([]int, len(runes)+1)
	col := 0
	for i, r := range runes {
		cols[i] = col
		col += runeCellWidth(r)
	}
	cols[len(runes)] = col
	return cols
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
