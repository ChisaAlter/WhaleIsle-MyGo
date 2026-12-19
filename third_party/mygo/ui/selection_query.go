package ui

// HasTextSelection reports whether the current noncollapsed text selection
// intersects this element or a descendant paragraph. Hidden, inert, disabled or
// removed selection owners are excluded. A standalone Selectable text uses its
// focused editor's selection. The query changes no input, focus or selection.
func (e *node) HasTextSelection() bool {
	if !e.hasState() || e.flags&(flagInvisible|flagInert|flagDisabled) != 0 {
		return false
	}
	rt := e.c.rt
	if !rt.selectionStateActive(e.id) {
		return false
	}
	a, b, selected := rt.textSelectionBounds()
	if selected {
		if !rt.selectionStateActive(a.id) || !rt.selectionStateActive(b.id) {
			return false
		}
		first, last := rt.textPointIndex(a), rt.textPointIndex(b)
		for i := first; i <= last; i++ {
			p := rt.texts[i]
			if p.textScope == rt.selection.scope && rt.selectionStateActive(p.id) && rt.within(p.id, e.id) {
				return true
			}
		}
		return false
	}
	p := rt.states[rt.focused]
	if p == nil || p.textScope != 0 || p.flags&flagSelectable == 0 || p.editor == nil || !rt.selectionStateActive(p.id) || !rt.within(p.id, e.id) {
		return false
	}
	for _, current := range rt.texts {
		if current != p {
			continue
		}
		for _, r := range p.editor.selectedRanges() {
			if r.Start != r.End {
				return true
			}
		}
	}
	return false
}

// ListTextSelection returns the normalized text selection range owned by a
// Selectable List as zero-based row indices and rune offsets within the start
// and end rows. A collapsed caret inside the list returns startRow == endRow
// and startRune == endRune with ok == true. Hidden, inert, disabled or
// unrelated lists return ok == false. The query changes no input, focus or
// selection.
func (e *node) ListTextSelection() (startRow, startRune, endRow, endRune int, ok bool) {
	if !e.hasState() || e.flags&(flagInvisible|flagInert|flagDisabled) != 0 {
		return 0, 0, 0, 0, false
	}
	rt := e.c.rt
	if !rt.selectionStateActive(e.id) {
		return 0, 0, 0, 0, false
	}
	return rt.listTextSelection(e.id)
}

// ListTextSelection returns the normalized text selection range owned by a
// Selectable List as zero-based row indices and rune offsets within the start
// and end rows. A collapsed caret inside the list returns startRow == endRow
// and startRune == endRune with ok == true. Hidden, inert, disabled or
// unrelated lists return ok == false. The query changes no input, focus or
// selection.
func (e Element) ListTextSelection() (startRow, startRune, endRow, endRune int, ok bool) {
	if n := e.node(); n != nil {
		return n.ListTextSelection()
	}
	return 0, 0, 0, 0, false
}

func (rt *engine) selectionStateActive(id uint64) bool {
	for s, n := rt.states[id], 0; s != nil && n < 1024; s, n = rt.states[s.parent], n+1 {
		if s.flags&(flagInvisible|flagInert|flagDisabled) != 0 {
			return false
		}
		if s.parent == 0 {
			return true
		}
	}
	return false
}
