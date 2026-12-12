package ui

import "strings"

// CodeIndent enables source editing for a TextAreaBuffer. Tab indents, Shift+Tab
// outdents, and Enter inherits leading space. Escape followed by Tab still
// navigates to the next control. Ordinary text inputs are unchanged.
func (e Element) CodeIndent(width int) Element {
	if n := e.node(); n != nil {
		if ed := n.st.editor; ed != nil && ed.document != nil && ed.multiline {
			ed.codeIndent = min(8, max(0, width))
		}
	}
	return e
}

func (ed *editor) leadingCodeIndent(caret int) string {
	s := TextSnapshot{root: ed.buf.root}
	start, _ := s.LineRange(s.LineAt(caret))
	// Read leading whitespace in bounded pieces; an ordinary long line need
	// not be copied just to see that its first rune is code.
	var indent strings.Builder
	for start < caret {
		next := min(start+64, caret)
		part := s.Slice(start, next)
		leading := strings.TrimLeft(part, " \t")
		indent.WriteString(part[:len(part)-len(leading)])
		if leading != "" {
			break
		}
		start = next
	}
	return indent.String()
}

func (ed *editor) indentSelection(a, z int, outdent bool) {
	if ed.readOnly {
		return
	}
	unit := strings.Repeat(" ", ed.codeIndent)
	if a == z && !outdent {
		ed.record(false)
		ed.replace(a, z, unit)
		return
	}
	s := TextSnapshot{root: ed.buf.root}
	last := z
	if a != z {
		last--
	}
	firstLine, lastLine := s.LineAt(a), s.LineAt(last)
	anchor, caret := ed.anchor, ed.caret
	nextAnchor, nextCaret := anchor, caret
	started := false
	for line := lastLine; line >= firstLine; line-- {
		start, end := s.LineRange(line)
		remove := 0
		insert := unit
		if outdent {
			insert = ""
			prefix := s.Slice(start, min(end, start+ed.codeIndent))
			if strings.HasPrefix(prefix, "\t") {
				remove = 1
			} else {
				remove = len(prefix) - len(strings.TrimLeft(prefix, " "))
			}
			if remove == 0 {
				continue
			}
		}
		if !started {
			ed.record(false)
			started = true
		}
		ed.replace(start, start+remove, insert)
		adjust := func(original, after int) int {
			if original < start || original == start && a != z && original == a {
				return after
			}
			return after + len(insert) - min(remove, original-start)
		}
		nextAnchor, nextCaret = adjust(anchor, nextAnchor), adjust(caret, nextCaret)
	}
	if started {
		// Keep direction even for a backward selection, and update the
		// same undo transaction with its resulting selection.
		ed.editorSelection = editorSelection{anchor: nextAnchor, caret: nextCaret}
		step := &ed.undo[len(ed.undo)-1]
		step.anchorAfter, step.caretAfter = nextAnchor, nextCaret
		step.selectionAfter = ed.editorSelection.clone()
	}
}
