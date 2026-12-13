package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/i18n"
)

func TestFindMatchOptionsCaseSensitiveWholeWordAndRegex(t *testing.T) {
	text := "userId := 1\nmyUserId := 2\n你好userId世界\nUSERID := 3\nuserId_extra := 4\n"
	lines := sourceLines([]rune(text))

	// 1. Default: case-insensitive literal match hits all 5 occurrences.
	mDefault, inv := findSourceMatchesWithOptions(text, "userId", lines, findMatchOptions{})
	if inv || len(mDefault) != 5 {
		t.Fatalf("default matches = %d (invalid=%v), want 5", len(mDefault), inv)
	}

	// 2. Case-sensitive literal match skips myUserId and USERID, hits 3.
	mCase, inv := findSourceMatchesWithOptions(text, "userId", lines, findMatchOptions{caseSensitive: true})
	if inv || len(mCase) != 3 {
		t.Fatalf("case-sensitive matches = %d (invalid=%v), want 3", len(mCase), inv)
	}

	// 3. Case-sensitive + whole-word hits line 0 ("userId := 1") and line 2 ("你好userId世界"),
	// skipping "myUserId", "USERID", and "userId_extra".
	mWord, inv := findSourceMatchesWithOptions(text, "userId", lines, findMatchOptions{caseSensitive: true, wholeWord: true})
	if inv || len(mWord) != 2 {
		t.Fatalf("whole-word matches = %d (invalid=%v), want 2: %+v", len(mWord), inv, mWord)
	}
	if mWord[0].line != 0 || mWord[0].lineStart != 0 || mWord[0].lineEnd != 6 {
		t.Fatalf("unexpected first whole-word match: %+v", mWord[0])
	}
	// Line 2 is "你好userId世界": '你'(0) '好'(1) 'u'(2)..'d'(7)
	if mWord[1].line != 2 || mWord[1].lineStart != 2 || mWord[1].lineEnd != 8 {
		t.Fatalf("CJK rune offset mismatch on line 2: %+v", mWord[1])
	}
	runes := []rune(text)
	if got := string(runes[mWord[1].start:mWord[1].end]); got != "userId" {
		t.Fatalf("rune slice = %q, want %q", got, "userId")
	}

	// 4. Regex with multi-byte UTF-8 runes.
	mRegex, inv := findSourceMatchesWithOptions(text, `user[A-Za-z]+\s*:=\s*\d+`, lines, findMatchOptions{regex: true, caseSensitive: false})
	if inv || len(mRegex) != 3 {
		t.Fatalf("regex matches = %d (invalid=%v), want 3: %+v", len(mRegex), inv, mRegex)
	}

	// 5. Invalid regex returns invalid=true without panicking.
	mBad, inv := findSourceMatchesWithOptions(text, `[unclosed`, lines, findMatchOptions{regex: true})
	if !inv || len(mBad) != 0 {
		t.Fatalf("invalid regex got matches=%d invalid=%v, want 0/true", len(mBad), inv)
	}

	// 6. Empty-match regex (^ and a*) terminates cleanly with non-overlapping matches.
	mAnchor, inv := findSourceMatchesWithOptions("ab\ncd", `(?m)^`, sourceLines([]rune("ab\ncd")), findMatchOptions{regex: true})
	if inv || len(mAnchor) != 2 {
		t.Fatalf("empty-match ^ got %d (invalid=%v), want 2", len(mAnchor), inv)
	}
	mStar, inv := findSourceMatchesWithOptions("aba", `a*`, sourceLines([]rune("aba")), findMatchOptions{regex: true})
	if inv || len(mStar) == 0 {
		t.Fatalf("empty-match a* got %d (invalid=%v)", len(mStar), inv)
	}
}

func TestFindMatchCacheHitAndInvalidation(t *testing.T) {
	text := "alpha beta alpha\n"
	tab := &FileTab{Path: "a.go", Preview: text, Draft: text, findOpen: true, findQuery: "alpha"}
	_, lineSpans := tab.cachedSourceLines(text)

	matches1, idx1 := activeFindMatchForTab(tab, text, lineSpans)
	if len(matches1) != 2 || idx1 != 0 || !tab.findCacheValid {
		t.Fatalf("initial match = %d idx=%d valid=%v", len(matches1), idx1, tab.findCacheValid)
	}
	// Replace cached slice sentinel to verify cache hit returns cached slice without rescanning.
	sentinel := []previewMatch{{start: 99, end: 100, line: 0, lineStart: 0, lineEnd: 1}}
	tab.findCacheMatches = sentinel
	matches2, _ := activeFindMatchForTab(tab, text, lineSpans)
	if len(matches2) != 1 || matches2[0].start != 99 {
		t.Fatalf("expected cache hit, got %+v", matches2)
	}

	// Flag change invalidates cache.
	tab.findCaseSensitive = true
	matches3, _ := activeFindMatchForTab(tab, text, lineSpans)
	if len(matches3) != 2 || matches3[0].start != 0 {
		t.Fatalf("flag change did not invalidate cache: %+v", matches3)
	}

	// Text change invalidates cache.
	text2 := "alpha beta alpha alpha\n"
	_, lineSpans2 := tab.cachedSourceLines(text2)
	matches4, _ := activeFindMatchForTab(tab, text2, lineSpans2)
	if len(matches4) != 3 {
		t.Fatalf("text change did not invalidate cache: got %d, want 3", len(matches4))
	}
}

func editableFindReplaceFixture(t *testing.T, initial string) (Model, *FileTab, *ui.Tester) {
	t.Helper()
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	root := t.TempDir()
	path := "refactor.go"
	if err := os.WriteFile(filepath.Join(root, path), []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	tab := &FileTab{Path: path, Preview: initial, Draft: initial, Editing: true}
	tabs := &Tabs{
		Preferences: &PreviewPreferences{WordWrap: true},
		Workspaces:  map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}},
	}
	t.Cleanup(func() { tabs.Dispose() })
	preview, draft := initial, initial
	editing := true
	errMsg, status := "", ""
	m := Model{
		ResourceOnly:  true,
		Tabs:          tabs,
		WorkspaceRoot: root,
		SelectedFile:  &path,
		Preview:       &preview,
		EditDraft:     &draft,
		PreviewErr:    &errMsg,
		EditStatus:    &status,
		Editing:       &editing,
		OnSaveEdit: func(rel, content string) error {
			return os.WriteFile(filepath.Join(root, rel), []byte(content), 0600)
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 900, 420)
	return m, tab, tt
}

func TestFindReplaceSingleAndBatchUndoPreservesPriorTyping(t *testing.T) {
	initial := "userId := 1\nmyUserId := 2\n你好userId世界\nuserId = 3\n"
	m, tab, tt := editableFindReplaceFixture(t, initial)

	// Focus editor and type a manual edit first so the undo stack has prior history.
	if err := tt.Click("文件内容"); err != nil {
		t.Fatalf("focus editor: %v", err)
	}
	tt.Key(0, ui.KeyEnd)
	tt.Type("//done")
	tt.Frame()
	afterManual := *m.EditDraft
	if !strings.Contains(afterManual, "//done") {
		t.Fatalf("manual typing not applied: %q", afterManual)
	}

	// Press Cmd/Ctrl+H to open Find & Replace bar.
	tt.Key(ui.Cmd, ui.KeyH)
	tt.Frame()
	if !tab.findOpen || !tab.findReplaceOpen {
		t.Fatalf("Cmd/Ctrl+H did not open find & replace bar: findOpen=%v replaceOpen=%v", tab.findOpen, tab.findReplaceOpen)
	}

	// Enable Match case (Aa) and Whole word (\b), search for "userId".
	if err := tt.Click("区分大小写"); err != nil {
		t.Fatalf("click Match case: %v", err)
	}
	if err := tt.Click("全词匹配"); err != nil {
		t.Fatalf("click Whole word: %v", err)
	}
	if err := tt.Click("文件内查找"); err != nil {
		t.Fatalf("focus find input: %v", err)
	}
	tt.Type("userId")
	tt.Frame()
	if !tt.HasText("1/3") {
		t.Fatalf("expected 1/3 matches for case-sensitive whole-word userId, texts=%v", tt.Texts())
	}

	// Enter replacement text "accountID".
	if err := tt.Click("替换为"); err != nil {
		t.Fatalf("focus replace input: %v", err)
	}
	tt.Type("accountID")
	tt.Frame()

	// Single Replace: replaces first match and advances.
	if err := tt.Click("替换"); err != nil {
		t.Fatalf("click Replace: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !strings.HasPrefix(*m.EditDraft, "accountID := 1\n") {
		t.Fatalf("single replace did not update first match: %q", *m.EditDraft)
	}
	if !tab.Dirty() {
		t.Fatal("tab should be dirty after single replace")
	}
	if !tt.HasText("1/2") {
		t.Fatalf("expected 1/2 remaining matches after single replace, texts=%v", tt.Texts())
	}

	// Replace All: replaces the remaining 2 matches in one atomic undoable transaction.
	if err := tt.Click("全部替换"); err != nil {
		t.Fatalf("click Replace all: %v", err)
	}
	tt.Frame()
	tt.Frame()
	wantAllReplaced := strings.Replace(afterManual, "userId := 1", "accountID := 1", 1)
	wantAllReplaced = strings.Replace(wantAllReplaced, "你好userId世界", "你好accountID世界", 1)
	wantAllReplaced = strings.Replace(wantAllReplaced, "userId = 3", "accountID = 3", 1)
	if *m.EditDraft != wantAllReplaced {
		t.Fatalf("after replace all = %q, want %q", *m.EditDraft, wantAllReplaced)
	}
	if !strings.Contains(*m.EditDraft, "myUserId := 2") {
		t.Fatal("whole-word replace all unexpectedly modified myUserId")
	}

	// Press Escape to close find bar and return focus to editor.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tab.findOpen {
		t.Fatal("Escape did not close find bar")
	}

	// 1st Cmd/Ctrl+Z undoes the entire Replace All batch in one step.
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if !strings.Contains(*m.EditDraft, "你好userId世界") || !strings.Contains(*m.EditDraft, "userId = 3") || !strings.HasPrefix(*m.EditDraft, "accountID := 1\n") {
		t.Fatalf("1st undo did not atomically revert Replace All: %q", *m.EditDraft)
	}

	// 2nd Cmd/Ctrl+Z undoes the single Replace.
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if *m.EditDraft != afterManual {
		t.Fatalf("2nd undo did not revert single Replace: got %q, want %q", *m.EditDraft, afterManual)
	}

	// 3rd Cmd/Ctrl+Z still undoes the earlier manual typing!
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if *m.EditDraft != initial {
		t.Fatalf("3rd undo lost prior manual typing history: got %q, want %q", *m.EditDraft, initial)
	}
}

func TestFindInvalidRegexLocalizedErrorAndRecovery(t *testing.T) {
	_, tab, tt := editableFindReplaceFixture(t, "alpha 123\nbeta 456\n")
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if err := tt.Click("正则表达式"); err != nil {
		t.Fatalf("click regex toggle: %v", err)
	}
	if err := tt.Click("文件内查找"); err != nil {
		t.Fatalf("focus find input: %v", err)
	}
	tt.Type("[bad")
	tt.Frame()
	if !tab.findRegexInvalid {
		t.Fatal("expected findRegexInvalid=true for [bad")
	}
	if !tt.HasText("正则表达式语法无效，请检查括号或转义字符。") {
		t.Fatalf("missing localized regex error hint, texts=%v", tt.Texts())
	}
	// Raw Go regexp error ("error parsing regexp") must never leak into UI.
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "error parsing regexp") {
			t.Fatalf("raw regexp error leaked to UI: %q", txt)
		}
	}

	// Fix regex -> error clears and matches appear.
	tab.findQuery = `\d+`
	tt.Frame()
	if tab.findRegexInvalid || !tt.HasText("1/2") {
		t.Fatalf("regex recovery failed: invalid=%v texts=%v", tab.findRegexInvalid, tt.Texts())
	}
}

func TestSelectionPrefillAndJumpShortcutInEditorAndReadOnly(t *testing.T) {
	initial := "line one\nselectedToken here\nline three\nline four\n"
	_, tab, tt := editableFindReplaceFixture(t, initial)

	// Simulate single-line selection in editor before pressing Cmd/Ctrl+F.
	tab.selectionText = initial
	tab.selectionStart = 9 // "selectedToken"
	tab.selectionEnd = 22
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !tab.findOpen || tab.findQuery != "selectedToken" {
		t.Fatalf("Cmd/Ctrl+F did not prefill single-line selection: open=%v query=%q", tab.findOpen, tab.findQuery)
	}

	// Cmd/Ctrl+G opens inline jump bar and jumps to line 4.
	tt.Key(ui.Cmd, ui.KeyG)
	tt.Frame()
	if !tab.jumpOpen {
		t.Fatal("Cmd/Ctrl+G did not open inline jump bar")
	}
	tt.Type("4")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tab.jumpOpen || tab.lineDraft != "4" {
		t.Fatalf("jump submit failed: jumpOpen=%v lineDraft=%q", tab.jumpOpen, tab.lineDraft)
	}
}

func TestReadOnlyAndTruncatedFileDisablesReplaceSafely(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	var b strings.Builder
	for i := 0; i < 450; i++ {
		fmt.Fprintf(&b, "line %03d needle_item needle_item\n", i+1)
	}
	text := b.String()
	root, path := t.TempDir(), "readonly_truncated.log"
	if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	tab := &FileTab{Path: path, Preview: text, Draft: text, Truncated: true, AutoRefreshDisabled: true}
	tabs := &Tabs{
		Root:        filepath.Clean(root),
		boundRoot:   filepath.Clean(root),
		Preferences: &PreviewPreferences{WordWrap: true},
		Workspaces:  map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}},
	}
	var previewList ui.ListState
	editing := false
	errMsg, status := "", ""
	m := Model{
		ResourceOnly:  true,
		Tabs:          tabs,
		WorkspaceRoot: root,
		SelectedFile:  &path,
		Preview:       &tab.Preview,
		EditDraft:     &tab.Draft,
		PreviewErr:    &errMsg,
		EditStatus:    &status,
		Editing:       &editing,
		PreviewList:   &previewList,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 860, 380)

	// Press Cmd/Ctrl+H in truncated read-only virtualized preview.
	tt.Key(ui.Cmd, ui.KeyH)
	tt.Frame()
	if !tab.findOpen || !tab.findReplaceOpen {
		t.Fatal("Cmd/Ctrl+H should open find bar in read-only mode")
	}
	if !tt.HasText("当前文件不可编辑，无法替换") {
		t.Fatalf("missing read-only replace notice, texts=%v", tt.Texts())
	}
	if canReplaceInTab(m, path) {
		t.Fatal("canReplaceInTab must be false for truncated file")
	}
	// Attempting to queue replace does not mutate document.
	tab.findQuery = "needle_item"
	tab.findReplaceQuery = "CHANGED"
	tt.Frame()
	_, lineSpans := tab.cachedSourceLines(text)
	matches, idx := activeFindMatchForTab(tab, text, lineSpans)
	queueReplaceCurrent(m, tab, path, matches, idx)
	queueReplaceAll(m, tab, path, matches)
	tt.Frame()
	if tab.Draft != text || tab.Preview != text {
		t.Fatal("truncated read-only document was mutated")
	}
}

// TestFE04LargePagedFileCJKLongLinesWrapAndMultiMatchHighlight verifies FE-04:
// paged large file + CJK long lines + word wrap + virtualized multi-match highlighting + Ctrl+G jump.
func TestFE04LargePagedFileCJKLongLinesWrapAndMultiMatchHighlight(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	longCJK := "这是一段非常长的中文代码注释与标识符混排文本，用于验证自动换行与符文偏移：needleToken 与第二个 needleToken 位于同一行。"
	var page1Buf, page2Buf strings.Builder
	for i := 1; i <= 500; i++ {
		if i == 2 {
			page1Buf.WriteString(longCJK + "\n")
		} else {
			fmt.Fprintf(&page1Buf, "第 %04d 行 普通内容\n", i)
		}
	}
	for i := 501; i <= 700; i++ {
		if i == 650 {
			page2Buf.WriteString("目标分页行：第650行包含 needleToken 标记\n")
		} else {
			fmt.Fprintf(&page2Buf, "第 %04d 行 后续分页内容\n", i)
		}
	}
	page1 := strings.TrimSuffix(page1Buf.String(), "\n")
	page2 := strings.TrimSuffix(page2Buf.String(), "\n")

	pageLoaded := make(chan struct{}, 4)
	root, path := filepath.Clean(t.TempDir()), "fe04_cjk_paged.go"
	tab := &FileTab{
		Path:      path,
		Preview:   page1,
		Draft:     page1,
		Remote:    true,
		Truncated: true,
		readID:    1,
		textPaged: true,
		textPage:  workspacefs.TextPage{Text: page1, Version: "v1", Next: 501},
	}
	tabs := &Tabs{
		Root:        root,
		binding:     "fe04-host",
		boundRoot:   root,
		Preferences: &PreviewPreferences{WordWrap: true},
		Workspaces:  map[string]*WorkspaceTabs{root: {Open: []*FileTab{tab}, Active: path}},
	}
	t.Cleanup(func() { tabs.Dispose() })

	var previewList ui.ListState
	editing := false
	errMsg, status := "", ""
	m := Model{
		ResourceOnly:  true,
		Tabs:          tabs,
		WorkspaceRoot: root,
		BindingID:     "fe04-host",
		SessionID:     "fe04-session",
		SelectedFile:  &path,
		Preview:       &tab.Preview,
		EditDraft:     &tab.Draft,
		PreviewErr:    &errMsg,
		EditStatus:    &status,
		Editing:       &editing,
		PreviewList:   &previewList,
		ReadTextPageContext: func(_ context.Context, _ string, offset int64) (workspacefs.TextPage, error) {
			defer func() {
				select {
				case pageLoaded <- struct{}{}:
				default:
				}
			}()
			if offset == 501 {
				return workspacefs.TextPage{Text: page2, Separator: "\n", Version: "v1", Next: 701, EOF: true}, nil
			}
			return workspacefs.TextPage{EOF: true, Version: "v1"}, nil
		},
	}

	// Verify multi-match highlighting on the CJK long line distinguishes active vs non-active spans.
	_, lineSpans := tab.cachedSourceLines(page1)
	matches, inv := findSourceMatchesWithOptions(page1, "needleToken", lineSpans, findMatchOptions{caseSensitive: true, wholeWord: true})
	if inv || len(matches) != 2 {
		t.Fatalf("expected 2 matches on CJK long line, got %d (invalid=%v)", len(matches), inv)
	}
	lineMatches := matchesForLine(matches, 1, 0)
	if len(lineMatches) != 2 || !lineMatches[0].active || lineMatches[1].active {
		t.Fatalf("unexpected lineMatches for line 1: %+v", lineMatches)
	}
	matchBG := ui.RGB(50, 100, 200).Alpha(0.14)
	activeBG := ui.RGB(50, 100, 200).Alpha(0.32)
	spans := splitLineSpansWithMatches(longCJK, nil, lineMatches, ui.RGB(220, 220, 220), matchBG, activeBG)
	activeSpans, subtleSpans := 0, 0
	for _, s := range spans {
		if s.Text == "needleToken" && s.Background == activeBG {
			activeSpans++
		}
		if s.Text == "needleToken" && s.Background == matchBG {
			subtleSpans++
		}
	}
	if activeSpans != 1 || subtleSpans != 1 {
		t.Fatalf("expected 1 active + 1 subtle match span on CJK line, got active=%d subtle=%d", activeSpans, subtleSpans)
	}

	// Toggle word wrap off and back on, then use Ctrl+G to jump to line 650 across pages.
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 760, 360)

	tabs.Preferences.WordWrap = false
	tt.Frame()
	tabs.Preferences.WordWrap = true
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyG)
	tt.Frame()
	if !tab.jumpOpen {
		t.Fatal("Ctrl+G did not open jump bar in virtualized paged preview")
	}
	tt.Type("650")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	awaitTextRead(t, pageLoaded)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("目标分页行：第650行包含 needleToken 标记") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !tt.HasText("目标分页行：第650行包含 needleToken 标记") {
		t.Fatalf("Ctrl+G did not load page 2 and scroll to line 650; eof=%v reveal=%d texts=%v", tab.textPage.EOF, tab.revealLine, tt.Texts())
	}
}

func isWholeWordMatchNaiveRef(runes []rune, start, end int) bool {
	if start >= end || start < 0 || end > len(runes) {
		return false
	}
	if isIdentifierWordRune(runes[start]) && start > 0 && isIdentifierWordRune(runes[start-1]) {
		return false
	}
	if isIdentifierWordRune(runes[end-1]) && end < len(runes) && isIdentifierWordRune(runes[end]) {
		return false
	}
	return true
}

func findSourceMatchesNaiveRef(text, query string, lines []sourceLine, opts findMatchOptions) []previewMatch {
	if query == "" || text == "" {
		return nil
	}
	textRunes := []rune(text)
	queryRunes := []rune(query)
	if len(queryRunes) == 0 || len(queryRunes) > len(textRunes) {
		return nil
	}
	cmpText := textRunes
	cmpQuery := queryRunes
	if !opts.caseSensitive {
		cmpText = make([]rune, len(textRunes))
		for i, r := range textRunes {
			cmpText[i] = unicode.ToLower(r)
		}
		cmpQuery = make([]rune, len(queryRunes))
		for i, r := range queryRunes {
			cmpQuery[i] = unicode.ToLower(r)
		}
	}
	var out []previewMatch
	lineIdx := 0
	qLen := len(cmpQuery)
	for i := 0; i <= len(cmpText)-qLen; {
		matched := true
		for j := 0; j < qLen; j++ {
			if cmpText[i+j] != cmpQuery[j] {
				matched = false
				break
			}
		}
		if !matched {
			i++
			continue
		}
		if opts.wholeWord && !isWholeWordMatchNaiveRef(textRunes, i, i+qLen) {
			i++
			continue
		}
		out = append(out, makePreviewMatch(i, i+qLen, lines, &lineIdx))
		i += qLen
	}
	return out
}

func TestFindSourceMatchesLiteralEquivalenceWithNaiveReference(t *testing.T) {
	longQuery := strings.Repeat("AbCdEfGh", 10) // 80 bytes (> 64-byte stack buffer)
	cases := []struct {
		name  string
		text  string
		query string
	}{
		{
			name:  "empty_text",
			text:  "",
			query: "abc",
		},
		{
			name:  "empty_query",
			text:  "abc",
			query: "",
		},
		{
			name:  "query_longer_than_text",
			text:  "hi",
			query: "hello",
		},
		{
			name:  "multibyte_cjk_emoji_mixed",
			text:  "第一行 🚀 userId 你好userId世界\n🚀userId🚀 myUserId USERID userId_extra\n",
			query: "userId",
		},
		{
			name:  "cjk_query",
			text:  "第一行 🚀 你好世界\nSecond line 你好🌍世界 and 你好世界\n",
			query: "你好",
		},
		{
			name:  "emoji_query",
			text:  "🚀alpha🚀beta🚀\n🚀gamma\n",
			query: "🚀",
		},
		{
			name:  "accented_latin_case_fold",
			text:  "Café CAFÉ café über ÜBER Straße\n",
			query: "café",
		},
		{
			name:  "greek_case_fold",
			text:  "Σίγμα σίγμα ΣΊΓΜΑ αβγ\n",
			query: "σίγμα",
		},
		{
			name:  "cyrillic_case_fold",
			text:  "Привет ПРИВЕТ привет мир\n",
			query: "привет",
		},
		{
			name:  "kelvin_sign_with_ascii_k",
			text:  "100K 200k 300K Kelvin kelvin KELVIN myKelvin\n",
			query: "k",
		},
		{
			name:  "kelvin_sign_with_ascii_word",
			text:  "100K Kelvin kelvin KELVIN myKelvin Kelvin_extra\n",
			query: "kelvin",
		},
		{
			name:  "kelvin_sign_query",
			text:  "100K 200k 300K Kelvin kelvin\n",
			query: "Kelvin",
		},
		{
			name:  "turkish_dotted_I_with_ascii_i",
			text:  "İstanbul istanbul ISTANBUL myİ\n",
			query: "istanbul",
		},
		{
			name:  "whole_word_reject_then_overlap_aaab",
			text:  "aaab aaa aa aaaa baaa\n",
			query: "aa",
		},
		{
			name:  "whole_word_reject_then_overlap_ababa",
			text:  "ababa aba _aba aba_ 你好aba世界\n",
			query: "aba",
		},
		{
			name:  "whole_word_reject_single_rune_advance",
			text:  "xfoo foo_foo foo foo_\n",
			query: "foo",
		},
		{
			name:  "non_letter_ascii_prefix",
			text:  "_id := 1\nmy_id := 2\n_ID := 3\n",
			query: "_id",
		},
		{
			name:  "punctuation_query",
			text:  "a := 1\nb := 2\nc :=:= 3\n",
			query: ":=",
		},
		{
			name:  "long_ascii_query_over_64_bytes",
			text:  "prefix " + strings.ToLower(longQuery) + " middle " + strings.ToUpper(longQuery) + " suffix\n",
			query: longQuery,
		},
		{
			name:  "invalid_utf8_in_text_valid_query",
			text:  "prefix \xff\xfe userId \x80\x81 你好userId世界 \xc3userId\xe2\x82\n",
			query: "userId",
		},
		{
			name:  "invalid_utf8_in_query",
			text:  "a\xffb a\xfeb a\ufffdb a\xff\xffb\n",
			query: "a\xffb",
		},
		{
			name:  "rune_error_in_query",
			text:  "a\xffb a\xfeb a\ufffdb\n",
			query: "\ufffd",
		},
	}

	optCombos := []findMatchOptions{
		{caseSensitive: false, wholeWord: false},
		{caseSensitive: true, wholeWord: false},
		{caseSensitive: false, wholeWord: true},
		{caseSensitive: true, wholeWord: true},
	}

	for _, tc := range cases {
		lines := sourceLines([]rune(tc.text))
		for _, opts := range optCombos {
			got, inv := findSourceMatchesWithOptions(tc.text, tc.query, lines, opts)
			if inv {
				t.Fatalf("%s opts=%+v: unexpected invalid regex flag", tc.name, opts)
			}
			want := findSourceMatchesNaiveRef(tc.text, tc.query, lines, opts)
			if len(got) != len(want) {
				t.Fatalf("%s opts=%+v: len(got)=%d want=%d\ngot:  %+v\nwant: %+v", tc.name, opts, len(got), len(want), got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("%s opts=%+v: match[%d]=%+v want=%+v", tc.name, opts, i, got[i], want[i])
				}
			}
		}
	}
}

func TestFindSourceMatchesRegexWholeWordBytes(t *testing.T) {
	text := "你好userId世界\nmyUserId\n🚀user_1🚀\n\xc3token\xe2\x82\n"
	lines := sourceLines([]rune(text))

	matches, inv := findSourceMatchesWithOptions(text, `user[A-Za-z0-9_]+`, lines, findMatchOptions{
		regex:     true,
		wholeWord: true,
	})
	if inv || len(matches) != 2 {
		t.Fatalf("regex wholeWord matches = %d (inv=%v), want 2: %+v", len(matches), inv, matches)
	}
	runes := []rune(text)
	if got := string(runes[matches[0].start:matches[0].end]); got != "userId" {
		t.Fatalf("match[0] = %q, want %q", got, "userId")
	}
	if got := string(runes[matches[1].start:matches[1].end]); got != "user_1" {
		t.Fatalf("match[1] = %q, want %q", got, "user_1")
	}

	// Zero-length regex matches must be rejected by wholeWord just like before.
	zeroMatches, inv := findSourceMatchesWithOptions("ab\ncd", `(?m)^`, sourceLines([]rune("ab\ncd")), findMatchOptions{
		regex:     true,
		wholeWord: true,
	})
	if inv || len(zeroMatches) != 0 {
		t.Fatalf("zero-length regex wholeWord matches = %d (inv=%v), want 0", len(zeroMatches), inv)
	}
}

func TestFindSourceMatches1MiBNoFullDocumentAllocation(t *testing.T) {
	text := buildOneMiBGoSourceSample()
	lines := sourceLines([]rune(text))

	const maxBytesPerOp = 64 * 1024 // Well below the 4-8 MiB full-document []rune allocation.

	checks := []struct {
		name      string
		query     string
		opts      findMatchOptions
		wantCount int
	}{
		{
			name:      "CaseInsensitiveLiteral_Rare",
			query:     "rareNeedleToken",
			opts:      findMatchOptions{},
			wantCount: 1,
		},
		{
			name:      "CaseSensitiveLiteral_Rare",
			query:     "rareNeedleToken",
			opts:      findMatchOptions{caseSensitive: true},
			wantCount: 1,
		},
		{
			name:      "WholeWord_Rare",
			query:     "rareNeedleToken",
			opts:      findMatchOptions{wholeWord: true},
			wantCount: 1,
		},
		{
			name:      "StreamingRunes_NonASCII_ZeroMatch",
			query:     "你好世界",
			opts:      findMatchOptions{},
			wantCount: 0,
		},
		{
			name:      "RegexWholeWord_Rare",
			query:     `rareNeedle[A-Za-z]+`,
			opts:      findMatchOptions{regex: true, wholeWord: true},
			wantCount: 1,
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			res := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					matches, inv := findSourceMatchesWithOptions(text, tc.query, lines, tc.opts)
					if inv || len(matches) != tc.wantCount {
						b.Fatalf("got %d matches (inv=%v), want %d", len(matches), inv, tc.wantCount)
					}
				}
			})
			if bytesPerOp := res.AllocedBytesPerOp(); bytesPerOp > maxBytesPerOp {
				t.Fatalf("%s allocated %d B/op (limit %d B/op), indicating unexpected full-document allocation", tc.name, bytesPerOp, maxBytesPerOp)
			}
		})
	}
}
