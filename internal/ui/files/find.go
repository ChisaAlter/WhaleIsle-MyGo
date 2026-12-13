package files

import (
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

type previewMatch struct {
	start     int // rune offset in document
	end       int // rune offset in document (exclusive)
	line      int // zero-based line index
	lineStart int // rune offset within line
	lineEnd   int // rune offset within line (exclusive)
}

type findMatchOptions struct {
	caseSensitive bool
	wholeWord     bool
	regex         bool
}

const (
	findFlagCaseSensitive uint8 = 1 << iota
	findFlagWholeWord
	findFlagRegex
)

type pendingReplaceOp struct {
	edits          []ui.BufferEdit
	advanceMatch   bool
	targetMatchPos int
}

func (t *FileTab) findOptions() findMatchOptions {
	if t == nil {
		return findMatchOptions{}
	}
	return findMatchOptions{
		caseSensitive: t.findCaseSensitive,
		wholeWord:     t.findWholeWord,
		regex:         t.findRegex,
	}
}

func (t *FileTab) findFlags() uint8 {
	if t == nil {
		return 0
	}
	var flags uint8
	if t.findCaseSensitive {
		flags |= findFlagCaseSensitive
	}
	if t.findWholeWord {
		flags |= findFlagWholeWord
	}
	if t.findRegex {
		flags |= findFlagRegex
	}
	return flags
}

func prefillFindQueryFromSelection(m Model, t *FileTab) {
	if t == nil || t.selectionEnd <= t.selectionStart {
		return
	}
	text := previewText(m)
	if t.selectionText != text {
		return
	}
	runes := []rune(text)
	start := max(0, min(t.selectionStart, len(runes)))
	end := max(start, min(t.selectionEnd, len(runes)))
	if end <= start {
		return
	}
	selected := string(runes[start:end])
	if strings.ContainsAny(selected, "\r\n") {
		return
	}
	t.findQuery = selected
	t.findLastQuery = selected
	t.findMatchIndex = 0
	t.findCacheValid = false
}

func triggerPreviewFind(m Model) {
	t := selectedTab(m)
	if t == nil || m.SelectedFile == nil || *m.SelectedFile == "" {
		return
	}
	path := *m.SelectedFile
	if imageMode(m, path) || mediaMode(m, path) || isTablePreviewPath(path) {
		return
	}
	if t.RenderedMarkdown && isMarkdown(path) {
		t.RenderedMarkdown = false
	}
	prefillFindQueryFromSelection(m, t)
	t.findOpen = true
	t.findFocusPending = true
	t.findReplaceFocusPending = false
	t.findScrollPending = true
}

var findSourceMatchesCalls atomic.Int64

func resetFindScanCountForTest() {
	findSourceMatchesCalls.Store(0)
}

func (t *FileTab) clearFindCache() {
	if t == nil {
		return
	}
	t.findCacheValid = false
	t.findCacheVersion = 0
	t.findCacheQuery = ""
	t.findCacheFlags = 0
	t.findCacheMatches = nil
	t.findCacheRegexInvalid = false
}

func canReplaceInTab(m Model, path string) bool {
	return previewEditable(m, path) && m.EditDraft != nil && m.Editing != nil && *m.Editing
}

func triggerPreviewReplace(m Model) {
	t := selectedTab(m)
	if t == nil || m.SelectedFile == nil || *m.SelectedFile == "" {
		return
	}
	path := *m.SelectedFile
	if imageMode(m, path) || mediaMode(m, path) || isTablePreviewPath(path) {
		return
	}
	if t.RenderedMarkdown && isMarkdown(path) {
		t.RenderedMarkdown = false
	}
	prefillFindQueryFromSelection(m, t)
	t.findOpen = true
	t.findReplaceOpen = true
	t.findScrollPending = true
	if previewEditable(m, path) {
		if m.Editing != nil && !*m.Editing {
			*m.Editing = true
		}
		if t.findQuery != "" {
			t.findFocusPending = false
			t.findReplaceFocusPending = true
		} else {
			t.findFocusPending = true
			t.findReplaceFocusPending = false
		}
	} else {
		t.findFocusPending = true
		t.findReplaceFocusPending = false
		setFileStatus(m, label("当前文件为只读，仅支持查找。", "Current file is read-only; find only."))
	}
}

func triggerPreviewJump(m Model) {
	t := selectedTab(m)
	if t == nil || m.SelectedFile == nil || *m.SelectedFile == "" {
		return
	}
	path := *m.SelectedFile
	if !previewSupportsLineNavigation(m, path) {
		return
	}
	if t.RenderedMarkdown && isMarkdown(path) {
		t.RenderedMarkdown = false
	}
	t.jumpOpen = true
	t.jumpFocusPending = true
}

func closePreviewFind(t *FileTab) {
	if t == nil {
		return
	}
	t.findOpen = false
	t.findReplaceOpen = false
	t.findFocusPending = false
	t.findReplaceFocusPending = false
	t.findScrollPending = false
	t.revealMatchPending = false
	t.findReturnFocusPending = true
	t.clearFindCache()
}

func closePreviewJump(t *FileTab) {
	if t == nil {
		return
	}
	t.jumpOpen = false
	t.jumpFocusPending = false
	t.findReturnFocusPending = true
}

func isIdentifierWordRune(r rune) bool {
	return r == '_' || unicode.IsDigit(r) || (unicode.IsLetter(r) && !unicode.Is(unicode.Han, r))
}

func isWholeWordMatchBytes(text string, bStart, bEnd int) bool {
	if bStart >= bEnd || bStart < 0 || bEnd > len(text) {
		return false
	}
	firstRune, _ := utf8.DecodeRuneInString(text[bStart:bEnd])
	if isIdentifierWordRune(firstRune) && bStart > 0 {
		prevRune, _ := utf8.DecodeLastRuneInString(text[:bStart])
		if isIdentifierWordRune(prevRune) {
			return false
		}
	}
	lastRune, _ := utf8.DecodeLastRuneInString(text[bStart:bEnd])
	if isIdentifierWordRune(lastRune) && bEnd < len(text) {
		nextRune, _ := utf8.DecodeRuneInString(text[bEnd:])
		if isIdentifierWordRune(nextRune) {
			return false
		}
	}
	return true
}

func toLowerASCIIByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func countRunesInString(s string) int {
	n := 0
	i := 0
	for i < len(s) {
		if i+8 <= len(s) {
			v := uint64(s[i]) | uint64(s[i+1])<<8 | uint64(s[i+2])<<16 | uint64(s[i+3])<<24 |
				uint64(s[i+4])<<32 | uint64(s[i+5])<<40 | uint64(s[i+6])<<48 | uint64(s[i+7])<<56
			if v&0x8080808080808080 == 0 {
				n += 8
				i += 8
				continue
			}
		}
		if s[i] < utf8.RuneSelf {
			n++
			i++
			continue
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		n++
		i += sz
	}
	return n
}

func findSourceMatchesLiteralCaseSensitive(text, query string, lines []sourceLine, wholeWord bool) []previewMatch {
	qByteLen := len(query)
	if qByteLen == 0 || qByteLen > len(text) {
		return nil
	}
	qRuneLen := countRunesInString(query)
	var out []previewMatch
	lineIdx := 0
	searchPos := 0
	countedByte := 0
	runePos := 0
	limit := len(text) - qByteLen
	for searchPos <= limit {
		rel := strings.Index(text[searchPos:], query)
		if rel < 0 {
			break
		}
		bStart := searchPos + rel
		bEnd := bStart + qByteLen
		if wholeWord && !isWholeWordMatchBytes(text, bStart, bEnd) {
			_, sz := utf8.DecodeRuneInString(text[bStart:])
			searchPos = bStart + sz
			continue
		}
		if bStart > countedByte {
			runePos += countRunesInString(text[countedByte:bStart])
		}
		rStart := runePos
		rEnd := rStart + qRuneLen
		countedByte = bEnd
		runePos = rEnd
		out = append(out, makePreviewMatch(rStart, rEnd, lines, &lineIdx))
		searchPos = bEnd
	}
	return out
}

func findSourceMatchesLiteralASCIIFold(text, query string, lines []sourceLine, wholeWord bool) []previewMatch {
	qLen := len(query)
	if qLen == 0 || qLen > len(text) {
		return nil
	}
	var stackBuf [64]byte
	var lowerQuery []byte
	if qLen <= len(stackBuf) {
		lowerQuery = stackBuf[:qLen]
	} else {
		lowerQuery = make([]byte, qLen)
	}
	for i := 0; i < qLen; i++ {
		lowerQuery[i] = toLowerASCIIByte(query[i])
	}

	firstLower := lowerQuery[0]
	firstUpper := firstLower
	if firstLower >= 'a' && firstLower <= 'z' {
		firstUpper = firstLower - ('a' - 'A')
	}

	var out []previewMatch
	lineIdx := 0
	searchPos := 0
	countedByte := 0
	runePos := 0
	limit := len(text) - qLen
	nextLo := -1
	nextHi := -1

	for searchPos <= limit {
		var bStart int
		if firstLower == firstUpper {
			rel := strings.IndexByte(text[searchPos:], firstLower)
			if rel < 0 {
				break
			}
			bStart = searchPos + rel
		} else {
			if nextLo < searchPos {
				if rel := strings.IndexByte(text[searchPos:], firstLower); rel >= 0 {
					nextLo = searchPos + rel
				} else {
					nextLo = len(text)
				}
			}
			if nextHi < searchPos {
				if rel := strings.IndexByte(text[searchPos:], firstUpper); rel >= 0 {
					nextHi = searchPos + rel
				} else {
					nextHi = len(text)
				}
			}
			bStart = nextLo
			if nextHi < bStart {
				bStart = nextHi
			}
		}
		if bStart > limit {
			break
		}

		matched := true
		for j := 1; j < qLen; j++ {
			if toLowerASCIIByte(text[bStart+j]) != lowerQuery[j] {
				matched = false
				break
			}
		}
		if !matched {
			searchPos = bStart + 1
			continue
		}
		bEnd := bStart + qLen
		if wholeWord && !isWholeWordMatchBytes(text, bStart, bEnd) {
			searchPos = bStart + 1
			continue
		}
		if bStart > countedByte {
			runePos += countRunesInString(text[countedByte:bStart])
		}
		rStart := runePos
		rEnd := rStart + qLen
		countedByte = bEnd
		runePos = rEnd
		out = append(out, makePreviewMatch(rStart, rEnd, lines, &lineIdx))
		searchPos = bEnd
	}
	return out
}

func findSourceMatchesStreamingRunes(text, query string, lines []sourceLine, opts findMatchOptions) []previewMatch {
	queryRunes := []rune(query)
	qLen := len(queryRunes)
	if qLen == 0 {
		return nil
	}
	if !opts.caseSensitive {
		for i, r := range queryRunes {
			queryRunes[i] = unicode.ToLower(r)
		}
	}
	firstQueryRune := queryRunes[0]

	var out []previewMatch
	lineIdx := 0
	bPos := 0
	rPos := 0

	for bPos < len(text) {
		r, sz := utf8.DecodeRuneInString(text[bPos:])
		cmp := r
		if !opts.caseSensitive {
			cmp = unicode.ToLower(r)
		}
		if cmp != firstQueryRune {
			bPos += sz
			rPos++
			continue
		}

		curByte := bPos + sz
		matched := true
		for j := 1; j < qLen; j++ {
			if curByte >= len(text) {
				return out
			}
			nr, nsz := utf8.DecodeRuneInString(text[curByte:])
			ncmp := nr
			if !opts.caseSensitive {
				ncmp = unicode.ToLower(nr)
			}
			if ncmp != queryRunes[j] {
				matched = false
				break
			}
			curByte += nsz
		}
		if !matched {
			bPos += sz
			rPos++
			continue
		}
		if opts.wholeWord && !isWholeWordMatchBytes(text, bPos, curByte) {
			bPos += sz
			rPos++
			continue
		}
		out = append(out, makePreviewMatch(rPos, rPos+qLen, lines, &lineIdx))
		bPos = curByte
		rPos += qLen
	}
	return out
}

func makePreviewMatch(start, end int, lines []sourceLine, lineIdx *int) previewMatch {
	for *lineIdx+1 < len(lines) && start >= lines[*lineIdx+1].start {
		*lineIdx++
	}
	lineStart := 0
	lineEnd := 0
	if *lineIdx < len(lines) {
		lineLen := lines[*lineIdx].end - lines[*lineIdx].start
		lineStart = max(0, min(lineLen, start-lines[*lineIdx].start))
		lineEnd = max(lineStart, min(lineLen, end-lines[*lineIdx].start))
	}
	return previewMatch{
		start:     start,
		end:       end,
		line:      *lineIdx,
		lineStart: lineStart,
		lineEnd:   lineEnd,
	}
}

func findSourceMatches(text, query string, lines []sourceLine) []previewMatch {
	matches, _ := findSourceMatchesWithOptions(text, query, lines, findMatchOptions{})
	return matches
}

func findSourceMatchesWithOptions(text, query string, lines []sourceLine, opts findMatchOptions) ([]previewMatch, bool) {
	findSourceMatchesCalls.Add(1)
	if query == "" {
		return nil, false
	}
	if opts.regex {
		pattern := query
		if !opts.caseSensitive {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, true
		}
		if text == "" {
			return nil, false
		}
		byteSpans := re.FindAllStringIndex(text, -1)
		if len(byteSpans) == 0 {
			return nil, false
		}
		out := make([]previewMatch, 0, len(byteSpans))
		bytePos := 0
		runePos := 0
		lineIdx := 0
		prevStart, prevEnd := -1, -1
		for _, span := range byteSpans {
			bStart, bEnd := span[0], span[1]
			for bytePos < bStart {
				_, sz := utf8.DecodeRuneInString(text[bytePos:])
				bytePos += sz
				runePos++
			}
			rStart := runePos
			for bytePos < bEnd {
				_, sz := utf8.DecodeRuneInString(text[bytePos:])
				bytePos += sz
				runePos++
			}
			rEnd := runePos
			// Guard against duplicate or overlapping zero-length matches.
			if rStart < prevEnd || (rStart == prevStart && rEnd == prevEnd) {
				continue
			}
			if opts.wholeWord && !isWholeWordMatchBytes(text, bStart, bEnd) {
				continue
			}
			out = append(out, makePreviewMatch(rStart, rEnd, lines, &lineIdx))
			prevStart, prevEnd = rStart, rEnd
		}
		return out, false
	}

	if text == "" {
		return nil, false
	}
	if !utf8.ValidString(query) || strings.ContainsRune(query, utf8.RuneError) {
		return findSourceMatchesStreamingRunes(text, query, lines, opts), false
	}
	if opts.caseSensitive {
		return findSourceMatchesLiteralCaseSensitive(text, query, lines, opts.wholeWord), false
	}
	asciiOnly := true
	hasI := false
	hasK := false
	for i := 0; i < len(query); i++ {
		b := query[i]
		if b >= utf8.RuneSelf {
			asciiOnly = false
			break
		}
		switch b {
		case 'i', 'I':
			hasI = true
		case 'k', 'K':
			hasK = true
		}
	}
	if asciiOnly && !(hasI && strings.Contains(text, "\u0130")) && !(hasK && strings.Contains(text, "\u212a")) {
		return findSourceMatchesLiteralASCIIFold(text, query, lines, opts.wholeWord), false
	}
	return findSourceMatchesStreamingRunes(text, query, lines, opts), false
}

func activeFindMatchForTab(t *FileTab, text string, lines []sourceLine) ([]previewMatch, int) {
	if t == nil || !t.findOpen {
		if t != nil {
			t.findRegexInvalid = false
		}
		return nil, -1
	}
	if t.findQuery == "" {
		t.findRegexInvalid = false
		t.clearFindCache()
		return nil, -1
	}
	ver := t.sourceVersionFor(text)
	flags := t.findFlags()
	var matches []previewMatch
	var invalid bool
	if t.findCacheValid && t.findCacheVersion == ver && t.findCacheQuery == t.findQuery && t.findCacheFlags == flags {
		matches = t.findCacheMatches
		invalid = t.findCacheRegexInvalid
	} else {
		matches, invalid = findSourceMatchesWithOptions(text, t.findQuery, lines, t.findOptions())
		t.findCacheValid = true
		t.findCacheVersion = ver
		t.findCacheQuery = t.findQuery
		t.findCacheFlags = flags
		t.findCacheMatches = matches
		t.findCacheRegexInvalid = invalid
	}
	t.findRegexInvalid = invalid
	if invalid || len(matches) == 0 {
		t.findMatchIndex = 0
		return nil, -1
	}
	if t.findMatchIndex < 0 {
		t.findMatchIndex = 0
	}
	if t.findMatchIndex >= len(matches) {
		t.findMatchIndex = len(matches) - 1
	}
	return matches, t.findMatchIndex
}

func applyFindJump(t *FileTab, matches []previewMatch, idx int) {
	if t == nil || idx < 0 || idx >= len(matches) {
		return
	}
	m := matches[idx]
	t.findMatchIndex = idx
	t.findScrollPending = true
	t.revealMatchStart = m.start
	t.revealMatchEnd = m.end
	t.revealMatchPending = true
}

func queueReplaceCurrent(m Model, t *FileTab, path string, matches []previewMatch, activeIdx int) {
	if t == nil || !canReplaceInTab(m, path) || t.findRegexInvalid || activeIdx < 0 || activeIdx >= len(matches) {
		return
	}
	if editViewModeOf(m) == EditViewHighlight {
		setEditViewMode(m, EditViewEdit)
	}
	match := matches[activeIdx]
	repLen := utf8.RuneCountInString(t.findReplaceQuery)
	targetPos := match.start + repLen
	// For zero-length matches with empty replacement, advance by 1 rune to avoid stalling.
	if match.start == match.end && repLen == 0 {
		targetPos++
	}
	t.pendingReplace = &pendingReplaceOp{
		edits: []ui.BufferEdit{{
			Start: match.start,
			End:   match.end,
			Text:  t.findReplaceQuery,
		}},
		advanceMatch:   true,
		targetMatchPos: targetPos,
	}
}

func queueReplaceAll(m Model, t *FileTab, path string, matches []previewMatch) {
	if t == nil || !canReplaceInTab(m, path) || t.findRegexInvalid || len(matches) == 0 {
		return
	}
	if editViewModeOf(m) == EditViewHighlight {
		setEditViewMode(m, EditViewEdit)
	}
	edits := make([]ui.BufferEdit, 0, len(matches))
	prevEnd := -1
	for _, match := range matches {
		if match.start < prevEnd {
			continue
		}
		edits = append(edits, ui.BufferEdit{
			Start: match.start,
			End:   match.end,
			Text:  t.findReplaceQuery,
		})
		prevEnd = match.end
	}
	if len(edits) == 0 {
		return
	}
	t.pendingReplace = &pendingReplaceOp{
		edits:        edits,
		advanceMatch: false,
	}
}

func applyPendingReplace(c *ui.Context, m Model, t *FileTab, editor ui.Element, text *string) {
	if t == nil || t.pendingReplace == nil {
		return
	}
	op := t.pendingReplace
	t.pendingReplace = nil
	if !editor.ApplyBufferEdits(op.edits) {
		return
	}
	t.syncDraftModel(text)
	t.findCacheValid = false
	_, lineSpans := t.cachedSourceLines(*text)
	matches, _ := activeFindMatchForTab(t, *text, lineSpans)
	if op.advanceMatch {
		if len(matches) > 0 {
			nextIdx := 0
			for i, match := range matches {
				if match.start >= op.targetMatchPos {
					nextIdx = i
					break
				}
			}
			applyFindJump(t, matches, nextIdx)
		} else {
			t.revealMatchStart = op.targetMatchPos
			t.revealMatchEnd = op.targetMatchPos
			t.revealMatchPending = true
		}
	} else if len(matches) > 0 {
		applyFindJump(t, matches, 0)
	}
	c.Invalidate()
}

func paintFindOptionChip(c *ui.Context, colors theme.Colors, caption, tooltip string, active bool) ui.Element {
	accent := chrome.Color(colors.Accent)
	border := chrome.Color(colors.Border)
	muted := chrome.Color(colors.Muted)
	btn := widgets.Button(c, colors, caption, widgets.ButtonSpec{
		Variant:  widgets.ButtonOutline,
		Size:     widgets.ButtonSmall,
		PadX:     design.Sp(2),
		FontSize: theme.InterfaceSize(11),
	}).Shrink(0).Label(tooltip).Tooltip(tooltip)
	if active {
		btn.Background(accent.Alpha(0.16)).BorderColor(accent).TextColor(accent)
	} else {
		btn.BorderColor(border).TextColor(muted)
	}
	return btn
}

func paintPreviewFindBar(c *ui.Context, m Model, path string, border, muted ui.Color) {
	t := selectedTab(m)
	if t == nil || !t.findOpen || m.SelectedFile == nil || *m.SelectedFile != path {
		return
	}
	if imageMode(m, path) || mediaMode(m, path) || isTablePreviewPath(path) {
		return
	}
	text := previewText(m)
	_, lineSpans := t.cachedSourceLines(text)
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	danger := chrome.Color(colors.Danger)
	canReplace := canReplaceInTab(m, path)
	var matches []previewMatch
	activeIdx := -1

	ui.Column(c.Key("preview-find-bar")).FillWidth().Shrink(0).Gap(design.Sp(1)).Padding(design.Sp(1), design.Sp(3), design.Sp(1), design.Sp(3)).
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 0.5, W: r.W, H: 0.5}, border, 0)
		}).
		Children(func() {
			var findInput ui.Element
			// Row 1: Toggle replace, Find input, match options, counter, navigation, jump, close.
			ui.Row(c.Key("preview-find-row")).FillWidth().MinHeight(28).Gap(design.Sp(1.5)).AlignItems(ui.Center).Wrap().Children(func() {
				chevron := "▸"
				if t.findReplaceOpen {
					chevron = "▾"
				}
				if widgets.Button(c, colors, chevron, widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall, PadX: design.Sp(1)}).
					Width(24).Shrink(0).Label(label("展开或收起替换", "Toggle replace")).Tooltip(label("展开或收起替换", "Toggle replace")).Clicked() {
					t.findReplaceOpen = !t.findReplaceOpen
					if t.findReplaceOpen {
						t.findReplaceFocusPending = true
					}
				}
				ui.Box(c).Grow(1).Shrink(1).MinWidth(80).MaxWidth(240).Children(func() {
					findInput = coss.Input(c, &t.findQuery, coss.InputOptions{
						Key:         "preview-find-input",
						Size:        coss.InputSM,
						Label:       label("文件内查找", "Find in file"),
						Placeholder: label("查找文本…", "Find text…"),
					})
				})
				if t.findFocusPending {
					findInput.Focus()
					t.findFocusPending = false
				}
				optionsChanged := false
				if paintFindOptionChip(c, colors, "Aa", label("区分大小写", "Match case"), t.findCaseSensitive).Clicked() {
					t.findCaseSensitive = !t.findCaseSensitive
					optionsChanged = true
				}
				if paintFindOptionChip(c, colors, `\b`, label("全词匹配", "Whole word"), t.findWholeWord).Clicked() {
					t.findWholeWord = !t.findWholeWord
					optionsChanged = true
				}
				if paintFindOptionChip(c, colors, ".*", label("正则表达式", "Regular expression"), t.findRegex).Clicked() {
					t.findRegex = !t.findRegex
					optionsChanged = true
				}
				queryChanged := findInput.Changed() || t.findQuery != t.findLastQuery || optionsChanged
				if queryChanged {
					t.findLastQuery = t.findQuery
					t.findMatchIndex = 0
				}
				matches, activeIdx = activeFindMatchForTab(t, text, lineSpans)
				if queryChanged && activeIdx >= 0 {
					applyFindJump(t, matches, activeIdx)
				}

				counter := "0/0"
				if len(matches) > 0 && activeIdx >= 0 {
					counter = fmt.Sprintf("%d/%d", activeIdx+1, len(matches))
				}
				ui.Text(c, counter).FontSize(theme.InterfaceSize(11)).TextColor(muted).Shrink(0)

				stepMatch := func(delta int) {
					if len(matches) == 0 {
						return
					}
					next := (activeIdx + delta + len(matches)) % len(matches)
					applyFindJump(t, matches, next)
				}
				if !findInput.Composing() {
					if findInput.Shortcut(ui.Shift, ui.KeyEnter) {
						stepMatch(-1)
					} else if findInput.Submitted() {
						stepMatch(1)
					}
					if findInput.Shortcut(ui.Cmd, ui.KeyH) {
						triggerPreviewReplace(m)
					}
					if findInput.Shortcut(ui.Cmd, ui.KeyG) {
						triggerPreviewJump(m)
					}
				}
				if widgets.Button(c, colors, "↑", widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall, Disabled: len(matches) == 0}).
					Shrink(0).Label(label("上一个匹配", "Previous match")).Tooltip(label("上一个匹配", "Previous match")).Clicked() {
					stepMatch(-1)
				}
				if widgets.Button(c, colors, "↓", widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall, Disabled: len(matches) == 0}).
					Shrink(0).Label(label("下一个匹配", "Next match")).Tooltip(label("下一个匹配", "Next match")).Clicked() {
					stepMatch(1)
				}
				if previewSupportsLineNavigation(m, path) {
					if widgets.Button(c, colors, label("跳行", "Go to line"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).
						Shrink(0).Tooltip(label("跳转到指定行 (Ctrl+G)", "Go to line (Ctrl+G)")).Clicked() {
						triggerPreviewJump(m)
					}
				}
				ui.Box(c).Grow(1).MinWidth(0)
				if (!findInput.Composing() && (findInput.Shortcut(0, ui.KeyEscape) || c.PageShortcut(0, ui.KeyEscape))) || widgets.Button(c, colors, "×", widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).
					Shrink(0).Label(label("关闭查找", "Close find")).Tooltip(label("关闭查找", "Close find")).Clicked() {
					closePreviewFind(t)
				}
			})

			if t.findRegexInvalid {
				ui.Text(c, label("正则表达式语法无效，请检查括号或转义字符。", "Invalid regular expression syntax. Check brackets or escapes.")).
					FontSize(theme.InterfaceSize(11)).TextColor(danger).Padding(0, 0, 0, design.Sp(7.5))
			}
			// Row 2: Collapsible Replace row.
			if t.findReplaceOpen {
				ui.Row(c.Key("preview-replace-row")).FillWidth().MinHeight(28).Gap(design.Sp(1.5)).Padding(0, 0, 0, design.Sp(7.5)).AlignItems(ui.Center).Wrap().Children(func() {
					var replaceInput ui.Element
					ui.Box(c).Grow(1).Shrink(1).MinWidth(80).MaxWidth(240).Children(func() {
						replaceInput = coss.Input(c, &t.findReplaceQuery, coss.InputOptions{
							Key:         "preview-replace-input",
							Size:        coss.InputSM,
							Label:       label("替换为", "Replace with"),
							Placeholder: label("替换为…", "Replace with…"),
							Disabled:    !canReplace,
						})
					})
					if t.findReplaceFocusPending && canReplace {
						replaceInput.Focus()
						t.findReplaceFocusPending = false
					}
					replaceDisabled := !canReplace || len(matches) == 0 || t.findRegexInvalid
					if !replaceInput.Composing() {
						if replaceInput.Shortcut(ui.Cmd, ui.KeyEnter) {
							if !replaceDisabled {
								queueReplaceAll(m, t, path, matches)
							}
						} else if replaceInput.Submitted() {
							if !replaceDisabled {
								queueReplaceCurrent(m, t, path, matches, activeIdx)
							}
						}
						if replaceInput.Shortcut(0, ui.KeyEscape) {
							closePreviewFind(t)
						}
						if replaceInput.Shortcut(ui.Cmd, ui.KeyF) {
							t.findFocusPending = true
						}
						if replaceInput.Shortcut(ui.Cmd, ui.KeyG) {
							triggerPreviewJump(m)
						}
					}
					if widgets.Button(c, colors, label("替换", "Replace"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall, Disabled: replaceDisabled}).
						Shrink(0).Clicked() {
						queueReplaceCurrent(m, t, path, matches, activeIdx)
					}
					if widgets.Button(c, colors, label("全部替换", "Replace all"), widgets.ButtonSpec{Variant: widgets.ButtonInfo, Size: widgets.ButtonSmall, Disabled: replaceDisabled}).
						Shrink(0).Clicked() {
						queueReplaceAll(m, t, path, matches)
					}
					ui.Box(c).Grow(1).MinWidth(0)
					hint := label("支持 Ctrl+Z 一次性撤销", "Undo all with Ctrl+Z")
					if !canReplace {
						hint = label("当前文件不可编辑，无法替换", "File is read-only; replace unavailable")
					}
					ui.Text(c, hint).FontSize(theme.InterfaceSize(11)).TextColor(muted).Shrink(0)
				})
			}
		})
}

func runeCountClip(s string) int {
	return utf8.RuneCountInString(s)
}
