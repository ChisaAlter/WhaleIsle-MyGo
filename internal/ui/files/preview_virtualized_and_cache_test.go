package files

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/theme"
)

func TestSourceRangesCacheKeyedByPathDraftVersionDarkAndFontSize(t *testing.T) {
	resetSourceRangeCacheForTest()
	t.Cleanup(resetSourceRangeCacheForTest)

	code := "package main\nfunc main() { println(\"hello\") }\n"
	root, path := "/fixture/workspace", "main.go"
	tab := &FileTab{Path: path, Preview: code, Draft: code}
	tabs := &Tabs{
		Preferences: &PreviewPreferences{},
		Workspaces:  map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}},
	}
	m := Model{
		Tabs:          tabs,
		WorkspaceRoot: root,
		SelectedFile:  &path,
		Preview:       &tab.Preview,
		EditDraft:     &tab.Draft,
		SystemDark:    false,
	}

	style := sourceStyle(m, ui.RGB(0, 0, 0), ui.RGB(100, 100, 100))
	first := sourceRangesFor(m, path, tab.Draft, style)
	if len(first) == 0 || sourceRangeMisses.Load() != 1 {
		t.Fatalf("expected 1 miss on initial highlight, got misses=%d ranges=%d", sourceRangeMisses.Load(), len(first))
	}

	// Repeated render frames hit cache cleanly without re-running chroma.
	for range 5 {
		_ = sourceRangesFor(m, path, tab.Draft, style)
	}
	if sourceRangeMisses.Load() != 1 || sourceRangeHits.Load() != 5 {
		t.Fatalf("unexpected cache counts on stable key: misses=%d hits=%d", sourceRangeMisses.Load(), sourceRangeHits.Load())
	}

	// Editing draft advances draftVersion and triggers a single re-tokenize.
	tab.Draft += "// edited\n"
	_ = sourceRangesFor(m, path, tab.Draft, style)
	if sourceRangeMisses.Load() != 2 {
		t.Fatalf("draft change did not invalidate cache: misses=%d", sourceRangeMisses.Load())
	}

	// Dark theme toggle invalidates cache.
	m.SystemDark = true
	darkStyle := sourceStyle(m, ui.RGB(240, 240, 240), ui.RGB(140, 140, 140))
	_ = sourceRangesFor(m, path, tab.Draft, darkStyle)
	if sourceRangeMisses.Load() != 3 {
		t.Fatalf("dark mode toggle did not invalidate cache: misses=%d", sourceRangeMisses.Load())
	}

	// Font size change invalidates cache.
	prevPrefs := theme.RenderPreferences()
	nextPrefs := prevPrefs
	nextPrefs.Code.Size = prevPrefs.Code.Size + 2
	theme.SetPreferences(nextPrefs)
	t.Cleanup(func() {
		theme.SetPreferences(prevPrefs)
	})
	_ = sourceRangesFor(m, path, tab.Draft, darkStyle)
	if sourceRangeMisses.Load() != 4 {
		t.Fatalf("font size change did not invalidate cache: misses=%d", sourceRangeMisses.Load())
	}

	// Path change invalidates cache.
	_ = sourceRangesFor(m, "other.go", tab.Draft, darkStyle)
	if sourceRangeMisses.Load() != 5 {
		t.Fatalf("path change did not invalidate cache: misses=%d", sourceRangeMisses.Load())
	}
}

func TestReadOnlyPreviewListVirtualizationAndCtrlFFindNavigation(t *testing.T) {
	resetSourceRangeCacheForTest()
	t.Cleanup(resetSourceRangeCacheForTest)

	var b strings.Builder
	for i := 0; i < 1200; i++ {
		switch i {
		case 5:
			b.WriteString("func alphaMatch() { // needle_token }\n")
		case 850:
			b.WriteString("func midMatch() { // needle_token }\n")
		case 1180:
			b.WriteString("func tailMatch() { // needle_token }\n")
		default:
			fmt.Fprintf(&b, "var line_%04d = %d\n", i, i)
		}
	}
	text := b.String()
	root, path := t.TempDir(), "big.go"
	if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	tab := &FileTab{Path: path, Preview: text, Draft: text}
	tabs := &Tabs{
		Preferences: &PreviewPreferences{WordWrap: true},
		Workspaces:  map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}},
	}
	var previewList ui.ListState
	editing := false
	errMsg := ""
	m := Model{
		ResourceOnly:  true,
		Tabs:          tabs,
		WorkspaceRoot: root,
		SelectedFile:  &path,
		Preview:       &tab.Preview,
		EditDraft:     &tab.Draft,
		PreviewErr:    &errMsg,
		Editing:       &editing,
		PreviewList:   &previewList,
	}

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 720, 360)

	first, last := previewList.Visible()
	if first != 0 || last <= first || last >= 100 {
		t.Fatalf("expected virtualized top window in [0..100), got visible=[%d..%d]", first, last)
	}
	if !tt.HasText("var line_0000 = 0") {
		t.Fatalf("top line missing from virtualized PreviewList, got texts: %v", tt.Texts())
	}
	if tt.HasText("func tailMatch() { // needle_token }") {
		t.Fatal("offscreen bottom line 1180 should not be built when scrolled at top")
	}
	lineRect, ok := tt.Find("var line_0000 = 0")
	if !ok {
		t.Fatal("first source line is not selectable")
	}
	tt.ClickAt(lineRect.X+4, lineRect.Y+lineRect.H/2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(ui.Cmd, ui.KeyC)
	if got := tt.Clipboard(); got != text {
		t.Fatalf("virtualized source Select All copied %d bytes, want complete %d bytes", len(got), len(text))
	}
	if tt.HasText("func tailMatch() { // needle_token }") {
		t.Fatal("copying a large source built its offscreen tail")
	}

	// Open Ctrl+F find bar and search across virtualized file.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !tab.findOpen {
		t.Fatal("Ctrl+F did not open file find bar")
	}

	tt.Type("needle_token")
	tt.Frame()
	if !tt.HasText("1/3") {
		t.Fatalf("expected 1/3 match counter, texts=%v", tt.Texts())
	}

	// Step to match 2/3 at line 850 and verify PreviewList scrolls cleanly to it.
	if err := tt.Click("下一个匹配"); err != nil {
		if err2 := tt.Click("Next match"); err2 != nil {
			t.Fatalf("failed clicking next match: %v / %v", err, err2)
		}
	}
	tt.Frame()
	if !tt.HasText("2/3") || !tt.HasText("func midMatch() { // needle_token }") {
		t.Fatalf("next match did not jump PreviewList to line 850: visible=%v texts=%v", func() [2]int { a, b := previewList.Visible(); return [2]int{a, b} }(), tt.Texts())
	}

	// Step to match 3/3 at line 1180.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText("3/3") || !tt.HasText("func tailMatch() { // needle_token }") {
		t.Fatalf("Enter did not advance to final match at line 1180")
	}

	// Escape closes find bar cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tab.findOpen {
		t.Fatal("Escape did not close file find bar")
	}
}

func TestFileTabFindCacheSteadyFramesAndNavigationZeroScans(t *testing.T) {
	resetFindScanCountForTest()
	t.Cleanup(resetFindScanCountForTest)

	var b strings.Builder
	for i := 0; i < 600; i++ {
		switch i {
		case 10, 250, 580:
			fmt.Fprintf(&b, "func match_%04d() { // target_word }\n", i)
		default:
			fmt.Fprintf(&b, "var filler_%04d = %d\n", i, i)
		}
	}
	text := b.String()
	root, path := t.TempDir(), "cached_find.go"
	if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	tab := &FileTab{Path: path, Preview: text, Draft: text}
	tabs := &Tabs{
		Preferences: &PreviewPreferences{WordWrap: true},
		Workspaces:  map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}},
	}
	var previewList ui.ListState
	editing, errMsg := false, ""
	m := Model{
		ResourceOnly:  true,
		Tabs:          tabs,
		WorkspaceRoot: root,
		SelectedFile:  &path,
		Preview:       &tab.Preview,
		EditDraft:     &tab.Draft,
		PreviewErr:    &errMsg,
		Editing:       &editing,
		PreviewList:   &previewList,
	}

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 720, 360)

	// Open find bar and set initial query in one input-change frame.
	tab.findOpen = true
	tab.findQuery = "target_word"
	resetFindScanCountForTest()
	tt.Frame()
	if got := findSourceMatchesCalls.Load(); got != 1 {
		t.Fatalf("input-change frame scanned %d times, want 1", got)
	}
	if !tt.HasText("1/3") {
		t.Fatalf("expected 1/3 match counter, texts=%v", tt.Texts())
	}

	// Steady frames must perform 0 scans.
	for range 5 {
		tt.Frame()
	}
	if got := findSourceMatchesCalls.Load(); got != 1 {
		t.Fatalf("steady frames re-scanned: total scans=%d, want 1", got)
	}

	// Navigating next and previous matches must perform 0 additional scans.
	if err := tt.Click("下一个匹配"); err != nil {
		if err2 := tt.Click("Next match"); err2 != nil {
			t.Fatalf("failed clicking next match: %v / %v", err, err2)
		}
	}
	tt.Frame()
	if !tt.HasText("2/3") {
		t.Fatalf("expected 2/3 after next match, texts=%v", tt.Texts())
	}
	if err := tt.Click("上一个匹配"); err != nil {
		if err2 := tt.Click("Previous match"); err2 != nil {
			t.Fatalf("failed clicking previous match: %v / %v", err, err2)
		}
	}
	tt.Frame()
	if !tt.HasText("1/3") {
		t.Fatalf("expected 1/3 after previous match, texts=%v", tt.Texts())
	}
	if got := findSourceMatchesCalls.Load(); got != 1 {
		t.Fatalf("match navigation re-scanned: total scans=%d, want 1", got)
	}

	// Query change in a single frame (find bar + virtualized preview) must scan at most once.
	tab.findQuery = "filler_0012"
	resetFindScanCountForTest()
	tt.Frame()
	if got := findSourceMatchesCalls.Load(); got != 1 {
		t.Fatalf("query change frame scanned %d times, want 1", got)
	}
	if !tt.HasText("1/1") {
		t.Fatalf("expected 1/1 for updated query, texts=%v", tt.Texts())
	}

	// Zero-match query scans once and caches the empty result for steady frames.
	tab.findQuery = "nonexistent_token_xyz"
	resetFindScanCountForTest()
	tt.Frame()
	if got := findSourceMatchesCalls.Load(); got != 1 {
		t.Fatalf("initial zero-match frame scanned %d times, want 1", got)
	}
	if !tt.HasText("0/0") {
		t.Fatalf("expected 0/0 for zero-match query, texts=%v", tt.Texts())
	}
	for range 4 {
		tt.Frame()
	}
	if got := findSourceMatchesCalls.Load(); got != 1 {
		t.Fatalf("zero-match steady frames re-scanned: total scans=%d, want 1", got)
	}

	// Modifying Draft/Preview invalidates the cache and recomputes once.
	tab.findQuery = "target_word"
	tt.Frame()
	resetFindScanCountForTest()
	tab.Draft += "func extra() { // target_word }\n"
	tab.Preview = tab.Draft
	tt.Frame()
	if got := findSourceMatchesCalls.Load(); got != 1 {
		t.Fatalf("document mutation scanned %d times, want 1", got)
	}
	if !tt.HasText("1/4") {
		t.Fatalf("expected 1/4 after appending match, texts=%v", tt.Texts())
	}
	if !tab.findCacheValid || len(tab.findCacheMatches) != 4 {
		t.Fatalf("expected valid cache with 4 matches, valid=%v len=%d", tab.findCacheValid, len(tab.findCacheMatches))
	}

	// Closing find bar releases cached slice and resets valid flag.
	if err := tt.Click("关闭查找"); err != nil {
		if err2 := tt.Click("Close find"); err2 != nil {
			t.Fatalf("failed clicking close find: %v / %v", err, err2)
		}
	}
	tt.Frame()
	if tab.findOpen {
		t.Fatal("close button did not close find bar")
	}
	if tab.findCacheValid || tab.findCacheMatches != nil {
		t.Fatalf("closing find bar did not release cache: valid=%v matches=%v", tab.findCacheValid, tab.findCacheMatches)
	}
}

func TestFileTabFindCacheEdgeCasesUnicodeNilAndExport(t *testing.T) {
	resetFindScanCountForTest()
	t.Cleanup(resetFindScanCountForTest)

	// Nil tab safety.
	if matches, idx := activeFindMatchForTab(nil, "hello", nil); matches != nil || idx != -1 {
		t.Fatalf("nil tab returned matches=%v idx=%d, want nil, -1", matches, idx)
	}

	// Multibyte Chinese and emoji rune offsets match direct findSourceMatches.
	text := "第一行 🚀 你好世界\nSecond line 你好🌍世界 and 你好世界\n"
	tab := &FileTab{
		Path:      "unicode.txt",
		Preview:   text,
		Draft:     text,
		findOpen:  true,
		findQuery: "你好",
	}
	_, lineSpans := tab.cachedSourceLines(text)
	want := findSourceMatches(text, tab.findQuery, lineSpans)
	resetFindScanCountForTest()

	got, idx := activeFindMatchForTab(tab, text, lineSpans)
	if idx != 0 || len(got) != len(want) || len(got) != 3 {
		t.Fatalf("unicode matches mismatch: got len=%d idx=%d, want len=%d", len(got), idx, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("match[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if calls := findSourceMatchesCalls.Load(); calls != 1 {
		t.Fatalf("expected 1 initial scan, got %d", calls)
	}

	// Second call hits cache.
	got2, idx2 := activeFindMatchForTab(tab, text, lineSpans)
	if idx2 != 0 || len(got2) != len(want) || findSourceMatchesCalls.Load() != 1 {
		t.Fatalf("expected cache hit on unicode text: calls=%d len=%d idx=%d", findSourceMatchesCalls.Load(), len(got2), idx2)
	}

	// Empty text invalidates cache and returns no matches.
	_, emptySpans := tab.cachedSourceLines("")
	if mEmpty, idxEmpty := activeFindMatchForTab(tab, "", emptySpans); mEmpty != nil || idxEmpty != -1 {
		t.Fatalf("empty text returned matches=%v idx=%d, want nil, -1", mEmpty, idxEmpty)
	}
	if calls := findSourceMatchesCalls.Load(); calls != 2 {
		t.Fatalf("empty text transition should recompute once, calls=%d", calls)
	}

	// Clearing query releases cached slice and resets valid flag without scanning.
	_, lineSpans = tab.cachedSourceLines(text)
	_, _ = activeFindMatchForTab(tab, text, lineSpans)
	if !tab.findCacheValid || len(tab.findCacheMatches) != 3 {
		t.Fatalf("expected populated cache before clearing query")
	}
	callsBeforeClear := findSourceMatchesCalls.Load()
	tab.findQuery = ""
	if mCleared, idxCleared := activeFindMatchForTab(tab, text, lineSpans); mCleared != nil || idxCleared != -1 {
		t.Fatalf("cleared query returned matches=%v idx=%d, want nil, -1", mCleared, idxCleared)
	}
	if tab.findCacheValid || tab.findCacheMatches != nil {
		t.Fatalf("clearing query did not release cache: valid=%v matches=%v", tab.findCacheValid, tab.findCacheMatches)
	}
	if findSourceMatchesCalls.Load() != callsBeforeClear {
		t.Fatalf("clearing query should not scan: before=%d after=%d", callsBeforeClear, findSourceMatchesCalls.Load())
	}

	// Unexported cache fields must not be serialized by Tabs.Export.
	tab.findQuery = "你好"
	_, _ = activeFindMatchForTab(tab, text, lineSpans)
	tabs := &Tabs{
		Workspaces: map[string]*WorkspaceTabs{
			"/workspace": {Open: []*FileTab{tab}, Active: tab.Path},
		},
	}
	exported, err := tabs.Export()
	if err != nil {
		t.Fatalf("Tabs.Export failed: %v", err)
	}
	if strings.Contains(string(exported), "findCache") {
		t.Fatalf("Tabs.Export unexpectedly serialized findCache fields: %s", string(exported))
	}
}
