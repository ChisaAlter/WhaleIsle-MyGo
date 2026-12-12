package terminal

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func newTestSearchTerminal(lines []string, rows int) *Terminal {
	t := &Terminal{
		size: gridSize{cols: 80, rows: rows, cellW: 8, cellH: 16},
	}
	t.search.hasTestSource = true
	t.search.testLines = append([]string(nil), lines...)
	t.contentVersion = 1
	return t
}

func TestSearchCaseInsensitiveAndSensitiveSubstring(t *testing.T) {
	lines := []string{
		"build started",
		"FAIL: TestAlpha failed",
		"ok: TestBeta",
		"fail: TestGamma FAIL",
	}
	term := newTestSearchTerminal(lines, 10)

	st := term.SetSearch("fail", SearchOptions{})
	if st.Total != 4 || st.Active != 0 || st.InvalidRegex || st.Capped {
		t.Fatalf("unexpected case-insensitive state: %+v", st)
	}
	wantCols := [][3]int{
		{1, 0, 4},   // FAIL
		{1, 16, 20}, // fail(ed)
		{3, 0, 4},   // fail
		{3, 16, 20}, // FAIL
	}
	term.mu.Lock()
	for i, want := range wantCols {
		m := term.search.matches[i]
		if m.Row != want[0] || m.StartCol != want[1] || m.EndCol != want[2] {
			t.Fatalf("match[%d] = %+v, want %v", i, m, want)
		}
	}
	term.mu.Unlock()

	st = term.SetSearch("FAIL", SearchOptions{CaseSensitive: true})
	if st.Total != 2 || st.Active != 0 {
		t.Fatalf("unexpected case-sensitive state: %+v", st)
	}
}

func TestSearchRegexAndInvalidRegexHandling(t *testing.T) {
	lines := []string{
		"info: ok",
		"ERR-104 connection reset",
		"err-205 timeout",
		"ERR-999 panic",
	}
	term := newTestSearchTerminal(lines, 10)

	st := term.SetSearch(`ERR-[0-9]{3}`, SearchOptions{Regex: true})
	if st.InvalidRegex || st.Total != 3 || st.Active != 0 {
		t.Fatalf("case-insensitive regex state: %+v", st)
	}

	st = term.SetSearch(`ERR-[0-9]{3}`, SearchOptions{Regex: true, CaseSensitive: true})
	if st.InvalidRegex || st.Total != 2 || st.Active != 0 {
		t.Fatalf("case-sensitive regex state: %+v", st)
	}

	// Alternation must apply case-insensitivity to both branches.
	st = term.SetSearch(`info|panic`, SearchOptions{Regex: true})
	if st.InvalidRegex || st.Total != 2 {
		t.Fatalf("alternation regex state: %+v", st)
	}

	// Invalid regex must not panic and must mark InvalidRegex without matches.
	st = term.SetSearch(`[unclosed`, SearchOptions{Regex: true})
	if !st.InvalidRegex || st.Total != 0 || st.Active != -1 {
		t.Fatalf("invalid regex state: %+v", st)
	}

	// Unbalanced closing paren must remain invalid even with (?i) prefix.
	st = term.SetSearch(`a)(b`, SearchOptions{Regex: true})
	if !st.InvalidRegex || st.Total != 0 || st.Active != -1 {
		t.Fatalf("unbalanced paren regex state: %+v", st)
	}

	// Fixing regex automatically recovers.
	st = term.SetSearch(`ERR-999`, SearchOptions{Regex: true})
	if st.InvalidRegex || st.Total != 1 || st.Active != 0 {
		t.Fatalf("recovered regex state: %+v", st)
	}
}

func TestSearchWideCharacterColumnMapping(t *testing.T) {
	lines := []string{
		"日志: 错误ERR-01完成",
	}
	term := newTestSearchTerminal(lines, 10)

	// "日"(2) "志"(2) ":"(1) " "(1) "错"(2) "误"(2) => col 10 for "ERR-01" (width 6 => 10..16)
	st := term.SetSearch("err-01", SearchOptions{})
	if st.Total != 1 {
		t.Fatalf("expected 1 match, got %+v", st)
	}
	term.mu.Lock()
	m := term.search.matches[0]
	term.mu.Unlock()
	if m.Row != 0 || m.StartCol != 10 || m.EndCol != 16 {
		t.Fatalf("wide char match = %+v, want {Row:0 StartCol:10 EndCol:16}", m)
	}

	// Match CJK substring directly: "错误" starts at col 6 and spans 4 cells (6..10).
	st = term.SetSearch("错误", SearchOptions{})
	if st.Total != 1 {
		t.Fatalf("expected 1 CJK match, got %+v", st)
	}
	term.mu.Lock()
	m = term.search.matches[0]
	term.mu.Unlock()
	if m.Row != 0 || m.StartCol != 6 || m.EndCol != 10 {
		t.Fatalf("CJK match = %+v, want {Row:0 StartCol:6 EndCol:10}", m)
	}
}

func TestSearchNavigationWrapsAndScrollsToCenter(t *testing.T) {
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %03d", i)
	}
	lines[10] = "needle first"
	lines[50] = "needle middle"
	lines[90] = "needle last"

	term := newTestSearchTerminal(lines, 20)
	st := term.SetSearch("needle", SearchOptions{})
	if st.Total != 3 || st.Active != 0 {
		t.Fatalf("initial state: %+v", st)
	}
	if term.search.testScrollRow != 0 {
		t.Fatalf("scrollRow for row 10 = %d, want 0", term.search.testScrollRow)
	}

	st = term.SearchNext()
	if st.Active != 1 {
		t.Fatalf("after SearchNext active = %d, want 1", st.Active)
	}
	if term.search.testScrollRow != 40 {
		t.Fatalf("scrollRow for row 50 (rows=20) = %d, want 40", term.search.testScrollRow)
	}

	st = term.SearchNext()
	if st.Active != 2 {
		t.Fatalf("after 2nd SearchNext active = %d, want 2", st.Active)
	}
	if term.search.testScrollRow != 80 {
		t.Fatalf("scrollRow for row 90 (clamped to total-rows=80) = %d, want 80", term.search.testScrollRow)
	}

	// Wrap forward to 0.
	st = term.SearchNext()
	if st.Active != 0 {
		t.Fatalf("wrap forward active = %d, want 0", st.Active)
	}

	// Wrap backward to 2.
	st = term.SearchPrev()
	if st.Active != 2 {
		t.Fatalf("wrap backward active = %d, want 2", st.Active)
	}
}

func TestSearchMatchCapAndClearReleasesSnapshot(t *testing.T) {
	lines := make([]string, 200)
	line := strings.Repeat("a", 100)
	for i := range lines {
		lines[i] = line
	}
	term := newTestSearchTerminal(lines, 24)

	st := term.SetSearch("a", SearchOptions{})
	if st.Total != maxSearchMatches || !st.Capped {
		t.Fatalf("expected capped at %d, got %+v", maxSearchMatches, st)
	}

	term.ClearSearch()
	st = term.SearchState()
	if st.Query != "" || st.Total != 0 || st.Active != -1 || st.Capped {
		t.Fatalf("expected cleared state, got %+v", st)
	}
	term.mu.Lock()
	if term.search.snapshotLines != nil || term.search.matches != nil {
		t.Fatal("ClearSearch did not release snapshot/matches slices")
	}
	term.mu.Unlock()
}

func TestSearchAltScreenDisablesScrollbackSearch(t *testing.T) {
	term := newTestSearchTerminal([]string{"vim screen line"}, 24)
	term.search.testAltScreen = true

	st := term.SetSearch("vim", SearchOptions{})
	if !st.AltScreen || st.Total != 0 || st.Active != -1 {
		t.Fatalf("expected alt-screen disabled search state, got %+v", st)
	}
}

func TestCollectVisibleSearchSpans(t *testing.T) {
	lines := []string{
		"row 0 foo",
		"row 1 bar",
		"row 2 foo and foo",
		"row 3 foo",
	}
	term := newTestSearchTerminal(lines, 2)
	term.SetSearch("foo", SearchOptions{})
	term.SearchNext() // active is match 1 (row 2, first foo)

	spans := make([][]searchSpan, 2)
	term.mu.Lock()
	markers, activeRow := term.collectVisibleSearchSpansLocked(2, 2, spans)
	term.mu.Unlock()

	if activeRow != 2 {
		t.Fatalf("activeRow = %d, want 2", activeRow)
	}
	if len(markers) != 3 || markers[0] != 0 || markers[1] != 2 || markers[2] != 3 {
		t.Fatalf("markers = %v, want [0 2 3]", markers)
	}
	if len(spans[0]) != 2 || !spans[0][0].active || spans[0][1].active {
		t.Fatalf("row 2 visible spans = %+v, want 2 spans with first active", spans[0])
	}
	if len(spans[1]) != 1 || spans[1][0].active {
		t.Fatalf("row 3 visible spans = %+v, want 1 inactive span", spans[1])
	}
}

func TestSearchConcurrentRaceSafety(t *testing.T) {
	term := newTestSearchTerminal([]string{"alpha beta", "beta gamma", "alpha delta"}, 10)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				term.SetSearch("alpha", SearchOptions{})
				term.SearchNext()
				term.SearchPrev()
				_ = term.SearchState()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 50 {
			term.mu.Lock()
			term.contentVersion++
			term.mu.Unlock()
		}
	}()
	wg.Wait()
	term.ClearSearch()
}
