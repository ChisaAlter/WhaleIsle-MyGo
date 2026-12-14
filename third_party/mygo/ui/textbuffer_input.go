package ui

import "sort"

// BufferEdit describes a single half-open rune-offset replacement within a
// TextBuffer-backed editor.
type BufferEdit struct {
	Start int
	End   int
	Text  string
}

// ApplyBufferEdits applies one or more non-overlapping rune-offset edits to a
// TextBuffer-backed input as a single undoable transaction without resetting
// the editor's existing undo history. Edits are applied in descending rune
// offset order and published to the underlying TextBuffer.
func (e *node) ApplyBufferEdits(edits []BufferEdit) bool {
	if e == nil || e.st == nil || len(edits) == 0 || e.disabled() {
		return false
	}
	ed := e.st.editor
	if ed == nil || ed.document == nil || ed.readOnly {
		return false
	}
	ed.syncBuffer()
	n := ed.buf.n
	normalized := make([]BufferEdit, 0, len(edits))
	for _, edit := range edits {
		a, z := min(edit.Start, edit.End), max(edit.Start, edit.End)
		a, z = max(0, min(a, n)), max(0, min(z, n))
		normalized = append(normalized, BufferEdit{Start: a, End: z, Text: edit.Text})
	}
	sort.SliceStable(normalized, func(i, j int) bool {
		if normalized[i].Start != normalized[j].Start {
			return normalized[i].Start > normalized[j].Start
		}
		return normalized[i].End > normalized[j].End
	})
	filtered := make([]BufferEdit, 0, len(normalized))
	prevStart := n + 1
	for _, edit := range normalized {
		if edit.End > prevStart {
			continue
		}
		if ed.buf.slice(edit.Start, edit.End) == edit.Text {
			prevStart = edit.Start
			continue
		}
		filtered = append(filtered, edit)
		prevStart = edit.Start
	}
	if len(filtered) == 0 {
		return false
	}
	if ed.compose != "" || ed.compositionActive {
		ed.document.endPreedit(ed)
		ed.compose, ed.compositionActive = "", false
		ed.composeCaret, ed.composeSelected = 0, TextInputRange{}
	}
	ed.record(false)
	for _, edit := range filtered {
		ed.replace(edit.Start, edit.End, edit.Text)
	}
	if ed.buf.root != ed.published.root {
		snapshot, ok := ed.document.compareRestoreInput(ed, ed.published, ed.buf.root)
		if !ok {
			ed.loadBuffer(snapshot)
			return false
		}
		ed.published = snapshot
	}
	e.st.markChanged()
	ed.bufferDirty = false
	if ed.area != nil {
		ed.area.reveal = true
	}
	if e.c != nil && e.c.rt != nil {
		e.c.rt.requestFrame()
	}
	return true
}

// TextInputBuffer creates a single-line control editing indexed storage.
// It shares TextInput's selection, composition, undo and styling behavior.
func coreTextInputBuffer(c *context, value *TextBuffer) *node {
	return styledBufferInput(c, value, false)
}

// TextAreaBuffer creates a multiline control editing indexed storage.
// Ordinary edits and native queries never materialize the whole document.
// Layout retains the paragraphs in view, as TextArea does.
func coreTextAreaBuffer(c *context, value *TextBuffer) *node {
	return styledBufferInput(c, value, true)
}

// TextInputBufferBase and TextAreaBufferBase are the unstyled buffer controls.
func coreTextInputBufferBase(c *context, value *TextBuffer) *node {
	return bufferInputBase(c, value, false)
}
func coreTextAreaBufferBase(c *context, value *TextBuffer) *node {
	return bufferInputBase(c, value, true)
}

func styledBufferInput(c *context, value *TextBuffer, multiline bool) *node {
	t := c.theme
	e := bufferInputBase(c, value, multiline)
	e.Padding(t.Space(1.5), t.Space(2.5)).Radius(t.Radius).Background(t.Surface).Border(1, t.Border)
	if multiline {
		e.MinHeight(t.Space(20))
	}
	e.styleFn = func(e *node) { inputBorder(t, e, e) }
	return e
}

func (ed *editor) loadBuffer(s TextSnapshot) {
	if ed.document != nil {
		ed.document.endPreedit(ed)
	}
	clear(ed.undo)
	clear(ed.redo)
	clear(ed.queue)
	ed.undo, ed.redo, ed.queue = nil, nil, nil
	ed.compose, ed.compositionActive = "", false
	ed.composeCaret, ed.composeSelected = 0, TextInputRange{}
	ed.buf.setSnapshot(s)
	ed.published = s
	ed.caret = min(ed.caret, ed.buf.n)
	ed.anchor = min(ed.anchor, ed.buf.n)
	ed.visualSelection, ed.selected = false, nil
	ed.coalesce = false
	if ed.area != nil {
		ed.area.reveal = true
	}
}

func (ed *editor) syncBuffer() {
	if ed.document == nil {
		return
	}
	snapshot := ed.document.Snapshot()
	if snapshot != ed.published {
		ed.loadBuffer(snapshot)
	}
}

func bufferInputBase(c *context, value *TextBuffer, multiline bool) *node {
	if value == nil {
		panic("ui: a buffer input requires a non-nil TextBuffer")
	}
	e := c.newElement(kindInput)
	e.flags |= flagEditable | flagFocusable | flagHover
	e.widget = "TextInputBuffer"
	if multiline {
		e.widget = "TextAreaBuffer"
		e.flags |= flagScrollY
	}
	st := e.st
	if st.editor == nil || st.editor.document != value {
		st.editor = newEditor()
		st.editor.document = value
		st.editor.loadBuffer(value.Snapshot())
		st.editor.caret, st.editor.anchor = st.editor.buf.n, st.editor.buf.n
	}
	ed := st.editor
	ed.syncBuffer()
	ed.multiline = multiline
	ed.codeIndent = 0
	if multiline && ed.area == nil {
		ed.area = &area{reveal: true}
	}
	if ed.client == nil {
		ed.client = &widgetTextInput{ed: ed, rt: c.rt, id: e.id}
	}
	e.textClient = ed.client
	ed.readOnly, ed.password, ed.lines = false, false, [2]int{}
	ed.lineNumbers, ed.activeLineColor, ed.gutterOffsetX, ed.gutterBackground = false, Color{}, 0, Color{}
	ed.ranges = ed.ranges[:0]
	e.onValueInput(bufferInput)

	return e
}
