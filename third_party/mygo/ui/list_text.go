package ui

import (
	"strings"
	"unicode/utf8"
)

// ListTextSource is the selectable text model behind a virtual list. It keeps
// text ownership with the caller: the engine does not render offscreen rows or
// retain a second document. See Element.SelectionText for the paragraph contract.
type ListTextSource struct {
	Revision   uint64
	Paragraphs func(row int) []string
}

// listTextPoint is used only while a Select All endpoint has never been mounted.
// The row key and paragraph ordinal rebind it to the actual Text when it appears.
type listTextPoint int

func (rt *engine) selectionTextSource(scope, listID uint64) (*ListState, bool) {
	if scope != listID {
		return nil, false
	}
	ls, ok := rt.listAlive(listID)
	return ls, ok && ls.TextSource.Paragraphs != nil
}

func listTextRowKey(ls *ListState, row int) any {
	if ls.Key != nil {
		return ls.Key(row)
	}
	return row
}

func (rt *engine) mountedListParagraph(scope, rowID uint64, ordinal int) *state {
	for _, p := range rt.texts {
		if p.textScope != scope || !rt.selectionStateActive(p.id) || !rt.within(p.id, rowID) {
			continue
		}
		if ordinal == 0 {
			return p
		}
		ordinal--
	}
	return nil
}

func (rt *engine) selectAllListText(scope uint64) bool {
	ls, ok := rt.selectionTextSource(scope, scope)
	if !ok {
		return false
	}
	var first, last textPoint
	var firstMeta, lastMeta textPointMeta
	var firstKey, lastKey any
	var firstText, lastText string
	endpoint := func(row, ordinal, offset int) (textPoint, textPointMeta, any) {
		key := listTextRowKey(ls, row)
		rowID := keyedID(scope, key)
		pt := textPoint{id: keyedID(rowID, listTextPoint(ordinal)), at: offset}
		if p := rt.mountedListParagraph(scope, rowID, ordinal); p != nil {
			pt.id = p.id
		}
		return pt, textPointMeta{listID: scope, rowID: rowID, rowIndex: row, inRow: ordinal}, key
	}
	for row := 0; row < ls.frame.n; row++ {
		paragraphs := ls.TextSource.Paragraphs(row)
		if len(paragraphs) == 0 {
			continue
		}
		first, firstMeta, firstKey = endpoint(row, 0, 0)
		firstText = paragraphs[0]
		break
	}
	for row := ls.frame.n - 1; row >= 0; row-- {
		paragraphs := ls.TextSource.Paragraphs(row)
		if len(paragraphs) == 0 {
			continue
		}
		ordinal := len(paragraphs) - 1
		last, lastMeta, lastKey = endpoint(row, ordinal, utf8.RuneCountInString(paragraphs[ordinal]))
		lastText = paragraphs[ordinal]
		break
	}
	if first.id == 0 {
		return true
	}
	rt.selection = textSelection{scope: scope, anchor: first, caret: last, anchorMeta: firstMeta, caretMeta: lastMeta}
	logic := rt.ensureSelectionLogic()
	logic.anchorKey, logic.caretKey = firstKey, lastKey
	logic.snapshots[first.id], logic.snapshots[last.id] = firstText, lastText
	logic.sourceRevision = ls.TextSource.Revision
	return true
}

// reconcileListTextPoint keeps a logical endpoint attached to its row even when
// that row is offscreen. Append-only streaming preserves the offset; replacement
// of endpoint text invalidates the selection rather than copying unrelated text.
func (rt *engine) reconcileListTextPoint(ls *ListState, pt *textPoint, meta *textPointMeta, key any) bool {
	row, ok := resolveListKey(ls, meta.rowIndex, key)
	if !ok {
		return false
	}
	paragraphs := ls.TextSource.Paragraphs(row)
	if meta.inRow < 0 || meta.inRow >= len(paragraphs) {
		return false
	}
	text := paragraphs[meta.inRow]
	logic := rt.ensureSelectionLogic()
	old, known := logic.snapshots[pt.id]
	if known && (ls.TextSource.Revision == 0 || logic.sourceRevision != ls.TextSource.Revision) && text != old && !strings.HasPrefix(text, old) {
		return false
	}
	meta.rowIndex = row
	meta.rowID = keyedID(meta.listID, listTextRowKey(ls, row))
	pt.at = min(max(0, pt.at), utf8.RuneCountInString(text))
	if mounted := rt.mountedListParagraph(rt.selection.scope, meta.rowID, meta.inRow); mounted != nil {
		// A source/UI disagreement must never put text different from the
		// highlighted paragraph on the clipboard.
		if mounted.editor == nil || mounted.editor.source != text {
			return false
		}
		oldID := pt.id
		pt.id = mounted.id
		if rt.focused == oldID {
			rt.focused = mounted.id
		}
	}
	logic.snapshots[pt.id] = text
	return true
}

func (rt *engine) copyListText(ls *ListState, start textPoint, startMeta textPointMeta, end textPoint, endMeta textPointMeta) (string, bool) {
	revision := ls.TextSource.Revision
	if startMeta.rowIndex < 0 || endMeta.rowIndex >= ls.frame.n {
		return "", false
	}
	var out strings.Builder
	wrote := false
	for row := startMeta.rowIndex; row <= endMeta.rowIndex; row++ {
		paragraphs := ls.TextSource.Paragraphs(row)
		lo, hi := 0, len(paragraphs)
		if row == startMeta.rowIndex {
			lo = startMeta.inRow
		}
		if row == endMeta.rowIndex {
			hi = endMeta.inRow + 1
		}
		if lo < 0 || hi > len(paragraphs) || lo > hi {
			return "", false
		}
		for ordinal := lo; ordinal < hi; ordinal++ {
			text := paragraphs[ordinal]
			from, to := 0, utf8.RuneCountInString(text)
			if row == startMeta.rowIndex && ordinal == startMeta.inRow {
				from = min(max(0, start.at), to)
			}
			if row == endMeta.rowIndex && ordinal == endMeta.inRow {
				to = min(max(0, end.at), to)
			}
			if wrote {
				out.WriteByte('\n')
			}
			out.WriteString(sliceTextRunes(text, from, to))
			wrote = true
		}
	}
	return out.String(), ls.TextSource.Revision == revision
}

func (rt *engine) listStateForQuery(listID uint64) (*ListState, int, bool) {
	if ls, ok := rt.listAlive(listID); ok {
		return ls, ls.frame.n, true
	}
	st := rt.states[listID]
	if st == nil || !rt.selectionStateActive(listID) || st.seen != rt.frame || st.pass != rt.pass {
		return nil, 0, false
	}
	if spec, ok := st.valueBinding.(*listSpec); ok && spec != nil && spec.state != nil && spec.count > 0 {
		return spec.state, spec.count, true
	}
	if st.list != nil && st.list.frame.n > 0 {
		return st.list, st.list.frame.n, true
	}
	return nil, 0, false
}

// listTextSelection resolves the active selection owned by listID into
// normalized row indices and in-row rune offsets without mutating selection,
// focus or input state.
func (rt *engine) listTextSelection(listID uint64) (startRow, startRune, endRow, endRune int, ok bool) {
	if listID == 0 || rt.selection.scope != listID {
		return 0, 0, 0, 0, false
	}
	start, startMeta, end, endMeta, ordered := rt.orderedLogicalSelection()
	if !ordered {
		t := &rt.selection
		if !rt.selectionVirtualized() || t.anchorMeta.listID != listID || t.caretMeta.listID != listID {
			return 0, 0, 0, 0, false
		}
		if _, _, alive := rt.listStateForQuery(listID); !alive {
			return 0, 0, 0, 0, false
		}
		rev := t.logic != nil && t.logic.orderedRev
		if compareMetaPoints(t.anchor, t.anchorMeta, t.caret, t.caretMeta, rev) > 0 {
			start, startMeta, end, endMeta = t.caret, t.caretMeta, t.anchor, t.anchorMeta
		} else {
			start, startMeta, end, endMeta = t.anchor, t.anchorMeta, t.caret, t.caretMeta
		}
	}
	if startMeta.listID != listID {
		if s := rt.states[start.id]; s != nil {
			if m, _, found := rt.paragraphRowMeta(s); found {
				startMeta = m
			}
		}
	}
	if endMeta.listID != listID {
		if s := rt.states[end.id]; s != nil {
			if m, _, found := rt.paragraphRowMeta(s); found {
				endMeta = m
			}
		}
	}
	if startMeta.listID != listID || endMeta.listID != listID {
		return 0, 0, 0, 0, false
	}
	if startMeta.rowIndex < 0 || endMeta.rowIndex < 0 {
		return 0, 0, 0, 0, false
	}
	ls, rowCount, hasList := rt.listStateForQuery(listID)
	if hasList && ls.TextSource.Paragraphs != nil {
		if rowCount <= 0 || startMeta.rowIndex >= rowCount || endMeta.rowIndex >= rowCount {
			return 0, 0, 0, 0, false
		}
		startRune, ok = listRowRuneOffset(ls.TextSource.Paragraphs(startMeta.rowIndex), startMeta.inRow, start.at)
		if !ok {
			return 0, 0, 0, 0, false
		}
		endRune, ok = listRowRuneOffset(ls.TextSource.Paragraphs(endMeta.rowIndex), endMeta.inRow, end.at)
		if !ok {
			return 0, 0, 0, 0, false
		}
	} else {
		startRune = max(0, start.at)
		if s := rt.states[start.id]; s != nil && s.editor != nil {
			startRune = min(startRune, s.editor.buf.n)
		}
		endRune = max(0, end.at)
		if s := rt.states[end.id]; s != nil && s.editor != nil {
			endRune = min(endRune, s.editor.buf.n)
		}
	}
	startRow, endRow = startMeta.rowIndex, endMeta.rowIndex
	if startRow > endRow || (startRow == endRow && startRune > endRune) {
		startRow, endRow = endRow, startRow
		startRune, endRune = endRune, startRune
	}
	return startRow, startRune, endRow, endRune, true
}

func listRowRuneOffset(paragraphs []string, ordinal, at int) (int, bool) {
	if ordinal < 0 || ordinal >= len(paragraphs) {
		return 0, false
	}
	offset := 0
	for i := 0; i < ordinal; i++ {
		offset += utf8.RuneCountInString(paragraphs[i]) + 1
	}
	paraLen := utf8.RuneCountInString(paragraphs[ordinal])
	return offset + min(max(0, at), paraLen), true
}

// sliceTextRunes avoids allocating []rune for every copied source line.
func sliceTextRunes(text string, from, to int) string {
	if to <= from {
		return ""
	}
	start, end, at := 0, len(text), 0
	for byteIndex := range text {
		if at == from {
			start = byteIndex
		}
		if at == to {
			end = byteIndex
			break
		}
		at++
	}
	return text[start:end]
}
