package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func bufferTester(value *TextBuffer, multiline bool) *Tester {
	return coreNewTester(func(c *context) { bufferInputBase(c, value, multiline).Fill().AutoFocus() }, 400, 140)
}

func TestBufferInputsEditComposeAndUndo(t *testing.T) {
	for _, multiline := range []bool{false, true} {
		b := NewTextBuffer("A😀cafe")
		tt := bufferTester(b, multiline)
		c := tt.h.ime.Client
		c.ReplaceText(&TextInputRange{Start: 6, End: 7}, "é")
		tt.Frame()
		if b.String() != "A😀café" {
			t.Fatal("indexed replacement", b.String())
		}
		c.SetMarkedText(&TextInputRange{Start: 6, End: 7}, "😀", TextInputRange{Start: 2, End: 2})
		tt.Frame()
		if b.String() != "A😀caf" {
			t.Fatal("preedit in committed buffer", b.String())
		}
		var order platform.InputComposition
		order.End(c)
		order.Replace(c, nil, "e")
		tt.Frame()
		if b.String() != "A😀cafe" {
			t.Fatal("commit", b.String())
		}
		tt.Key(Cmd, KeyZ)
		if b.String() != "A😀café" {
			t.Fatal("composition undo", b.String())
		}
		tt.Key(Cmd, KeyZ)
		if b.String() != "A😀cafe" {
			t.Fatal("replacement undo", b.String())
		}
		tt.Key(Cmd|Shift, KeyZ)
		if b.String() != "A😀café" {
			t.Fatal("redo", b.String())
		}
		tt.rt.close()
	}
}

func TestBufferAreaNativeQueriesAndLineEditing(t *testing.T) {
	b := NewTextBuffer(strings.Repeat("line😀\n", 30000) + "tail")
	tt := bufferTester(b, true)
	defer tt.rt.close()
	ed := tt.rt.states[tt.rt.focused].editor
	if ed.buf.s != "" || !ed.buf.indexed {
		t.Fatal("buffer control materialized the document")
	}
	c := tt.h.ime.Client
	end := b.UTF16Len()
	c.ReplaceText(&TextInputRange{Start: end - 4, End: end}, "last\nnext")
	tt.Frame()
	if b.Snapshot().Line(30000) != "last" || b.Snapshot().Line(30001) != "next" {
		t.Fatal("newline indexes")
	}
	c.ReplaceText(&TextInputRange{Start: 0, End: 4}, "first")
	tt.Frame()
	if b.Snapshot().Line(0) != "first😀" || b.Snapshot().Line(20000) != "line😀" {
		t.Fatal("later paragraph positions")
	}
	query, r := c.TextForRange(TextInputRange{Start: b.UTF16Len() - 4, End: b.UTF16Len()})
	if query != "next" || r.End != b.UTF16Len() {
		t.Fatal("late document query", query, r)
	}
	tt.Key(Cmd, KeyA)
	tt.Key(0, KeyBackspace)
	if b.Len() != 0 || b.LineCount() != 1 {
		t.Fatal("delete all")
	}
	tt.Key(Cmd, KeyZ)
	if b.Snapshot().Line(0) != "first😀" {
		t.Fatal("large delete undo")
	}
}

func TestBufferInputBidiReplacementAndExternalChange(t *testing.T) {
	b := NewTextBuffer("abc אבג def")
	tt := bufferTester(b, true)
	defer tt.rt.close()
	ed := tt.rt.states[tt.rt.focused].editor
	ed.move(6, false)
	tt.Frame()
	for range 3 {
		tt.Key(Shift, KeyRight)
	}
	tt.Key(Cmd, KeyC)
	if tt.Clipboard() != "אב " {
		t.Fatal(tt.Clipboard())
	}
	tt.Type("X")
	if b.String() != "abc Xגdef" {
		t.Fatal("bidi replacement", b.String())
	}
	b.Replace(0, b.Len(), "external😀")
	tt.Frame()
	if ed.buf.n != b.Len() || len(ed.undo) != 0 {
		t.Fatal("external edit did not reset stale widget state")
	}
	tt.Key(0, KeyEnd)
	tt.Type("!")
	if b.String() != "external😀!" {
		t.Fatal("edit after external change", b.String())
	}
}

func TestBufferInputBindingSwapAndStringCompatibility(t *testing.T) {
	b := NewTextBuffer("buffer")
	s := "string"
	indexed := true
	tt := coreNewTester(func(c *context) {
		if indexed {
			coreTextInputBuffer(c, b).AutoFocus()
		} else {
			coreTextInput(c, &s).AutoFocus()
		}
	}, 300, 100)
	defer tt.rt.close()
	indexed = false
	tt.Frame()
	tt.Key(0, KeyEnd)
	tt.Type("!")
	if s != "string!" || b.String() != "buffer" {
		t.Fatal("binding swap changed the other document")
	}
}

func TestApplyBufferEditsSingleTransactionUndoPreservesPriorHistory(t *testing.T) {
	b := NewTextBuffer("alpha userId 中文 userId tail")
	var pending []BufferEdit
	applied := false
	tt := coreNewTester(func(c *context) {
		el := coreTextAreaBuffer(c, b).Fill().AutoFocus()
		if len(pending) > 0 {
			applied = el.ApplyBufferEdits(pending)
			pending = nil
		}
	}, 400, 140)
	defer tt.rt.close()

	// Perform a manual typing edit first to populate the undo stack.
	tt.Key(0, KeyEnd)
	tt.Type("!")
	if b.String() != "alpha userId 中文 userId tail!" {
		t.Fatalf("unexpected text after typing: %q", b.String())
	}

	// Apply a batch replacement (intentionally unsorted ascending) across CJK runes.
	// Rune offsets: "alpha " (6), "userId" [6,12), " 中文 " (4), "userId" [16,22)
	pending = []BufferEdit{
		{Start: 6, End: 12, Text: "accountID"},
		{Start: 16, End: 22, Text: "accountID"},
	}
	tt.Frame()
	if !applied {
		t.Fatal("ApplyBufferEdits returned false")
	}
	wantReplaced := "alpha accountID 中文 accountID tail!"
	if b.String() != wantReplaced {
		t.Fatalf("after batch replace = %q, want %q", b.String(), wantReplaced)
	}

	// Single Cmd/Ctrl+Z must undo the entire batch replace in one step.
	tt.Key(Cmd, KeyZ)
	if b.String() != "alpha userId 中文 userId tail!" {
		t.Fatalf("after 1st undo = %q, want %q", b.String(), "alpha userId 中文 userId tail!")
	}

	// Second Cmd/Ctrl+Z must still undo the earlier manual typing edit.
	tt.Key(Cmd, KeyZ)
	if b.String() != "alpha userId 中文 userId tail" {
		t.Fatalf("after 2nd undo = %q, want original text", b.String())
	}

	// Redo twice restores typing and then the entire batch replace.
	tt.Key(Cmd|Shift, KeyZ)
	if b.String() != "alpha userId 中文 userId tail!" {
		t.Fatalf("after 1st redo = %q", b.String())
	}
	tt.Key(Cmd|Shift, KeyZ)
	if b.String() != wantReplaced {
		t.Fatalf("after 2nd redo = %q, want %q", b.String(), wantReplaced)
	}
}

func TestApplyBufferEditsRespectsReadOnlyAndDisabled(t *testing.T) {
	b := NewTextBuffer("hello world")
	readOnly := true
	disabled := false
	var pending []BufferEdit
	applied := false
	tt := coreNewTester(func(c *context) {
		el := coreTextAreaBuffer(c, b).Fill().ReadOnly(readOnly).Disabled(disabled)
		if len(pending) > 0 {
			applied = el.ApplyBufferEdits(pending)
			pending = nil
		}
	}, 300, 100)
	defer tt.rt.close()

	pending = []BufferEdit{{Start: 0, End: 5, Text: "hi"}}
	tt.Frame()
	if applied || b.String() != "hello world" {
		t.Fatalf("readOnly buffer was mutated: applied=%v text=%q", applied, b.String())
	}

	readOnly = false
	disabled = true
	pending = []BufferEdit{{Start: 0, End: 5, Text: "hi"}}
	tt.Frame()
	if applied || b.String() != "hello world" {
		t.Fatalf("disabled buffer was mutated: applied=%v text=%q", applied, b.String())
	}
}
