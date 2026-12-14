package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

func TestTextAreaLineNumbersActiveLineAndWrapAlignment(t *testing.T) {
	buf := NewTextBuffer(strings.Join([]string{
		"package main",
		"中文长行测试内容用于验证自动换行时行号槽与逻辑行首精确对齐且折行续行保持空白 without drifting",
		"func main() {}",
	}, "\n"))
	wrap := true
	scrollX := float32(0)
	var areaNode *node
	tt := NewTester(func(c *Context) {
		el := TextAreaBuffer(c, buf).
			CodeIndent(2).
			LineNumbers(true).
			ActiveLineColor(RGBA(80, 140, 255, 0.12)).
			GutterOffsetX(scrollX).
			Fill().
			FontSize(13).
			LineHeight(1.5).
			Label("Code editor")
		if !wrap {
			el.NoWrap()
		}
		areaNode = el.node()
	}, 260, 220)

	if areaNode == nil || areaNode.st.editor == nil || areaNode.st.editor.area == nil {
		t.Fatal("expected multiline TextAreaBuffer editor with area")
	}
	ed := areaNode.st.editor
	numW, totalGutter := ed.gutterMetrics()
	if numW < 36 || totalGutter <= numW {
		t.Fatalf("unexpected gutter metrics: numW=%v totalGutter=%v", numW, totalGutter)
	}
	if ed.originX < totalGutter {
		t.Fatalf("originX=%v did not shift past gutter=%v", ed.originX, totalGutter)
	}
	// Paragraph 1 should wrap to multiple visual lines at 260px width.
	p1 := ed.area.paraLayout(ed, 1)
	if len(p1.Lines) < 2 {
		t.Fatalf("expected wrapped Chinese line to span >=2 visual lines, got %d", len(p1.Lines))
	}

	// Verify active line highlight fill op is emitted for the active paragraph.
	activeColor := RGBA(80, 140, 255, 0.12).scene()
	foundActiveFill := false
	for _, op := range tt.h.last.Ops {
		if op.Kind == scene.OpFill && op.Color == activeColor && op.Rect.H >= p1.Lines[0].Height-1 {
			foundActiveFill = true
			break
		}
	}
	if !foundActiveFill {
		t.Fatal("expected active line highlight fill op in scene")
	}

	// Focus and verify CodeIndent(2) Tab/Shift-Tab + Undo still work cleanly.
	if err := tt.Click("Code editor"); err != nil {
		t.Fatal(err)
	}
	areaNode.SetTextSelection(0, 0)
	tt.Frame()
	tt.Key(0, KeyTab)
	if !strings.HasPrefix(buf.String(), "  package main") {
		t.Fatalf("CodeIndent Tab did not indent line 1: %q", buf.String())
	}
	tt.Key(Shift, KeyTab)
	if !strings.HasPrefix(buf.String(), "package main") {
		t.Fatalf("CodeIndent Shift-Tab did not unindent line 1: %q", buf.String())
	}

	// Verify IME composition still works with gutter enabled.
	client := tt.NativeTextInputClient()
	if client == nil {
		t.Fatal("expected native text input client when focused")
	}
	end := TextInputRange{Start: 0, End: 0}
	client.SetMarkedText(&end, "测试", TextInputRange{Start: 2, End: 2})
	if !areaNode.Composing() {
		t.Fatal("expected Composing() to be true during IME preedit")
	}
	client.ReplaceText(nil, "注释 ")
	tt.Frame()
	if areaNode.Composing() {
		t.Fatal("expected Composing() to clear after commit")
	}
	if !strings.HasPrefix(buf.String(), "注释 package main") {
		t.Fatalf("unexpected text after IME commit: %q", buf.String())
	}

	// Verify horizontal scroll pinning emits gutter backdrop at shifted x.
	wrap = false
	scrollX = 48
	tt.Frame()
	foundPinned := false
	for _, op := range tt.h.last.Ops {
		if op.Kind == scene.OpFill && op.Rect.X >= areaNode.x+areaNode.contentX()+scrollX-1 && op.Rect.W <= totalGutter+1 && op.Rect.H > 100 {
			foundPinned = true
			break
		}
	}
	if !foundPinned {
		t.Fatal("expected pinned gutter backdrop fill when GutterOffsetX > 0")
	}
}

func TestListTextSelectionReadOnlyQuery(t *testing.T) {
	lines := make([]string, 80)
	for i := range lines {
		lines[i] = fmt.Sprintf("line_%03d := value_%d", i, i)
	}
	var state ListState
	var gotStartRow, gotStartRune, gotEndRow, gotEndRune int
	var gotOK bool
	tt := NewTester(func(c *Context) {
		list := List(c.Key("sel-list"), &state, len(lines)).
			ItemKey(func(i int) any { return i }).
			SelectionText(1, func(i int) []string { return lines[i : i+1] }).
			Fill().
			Selectable()
		gotStartRow, gotStartRune, gotEndRow, gotEndRune, gotOK = list.ListTextSelection()
		list.Rows(func(row ListRow) {
			Row(row.Context).FillWidth().Children(func() {
				Text(row.Context, fmt.Sprintf("%d", row.Index+1)).Width(32).Unselectable()
				Text(row.Context, lines[row.Index])
			})
		})
	}, 400, 180)

	if gotOK {
		t.Fatalf("expected no selection initially, got (%d,%d)-(%d,%d)", gotStartRow, gotStartRune, gotEndRow, gotEndRune)
	}

	// Click first line -> collapsed caret inside row 0.
	r0, ok := tt.Find(lines[0])
	if !ok {
		t.Fatal("row 0 not found")
	}
	tt.ClickAt(r0.X+4, r0.Y+r0.H/2)
	if !gotOK || gotStartRow != 0 || gotEndRow != 0 || gotStartRune != gotEndRune {
		t.Fatalf("expected collapsed caret on row 0, got (%d,%d)-(%d,%d) ok=%v", gotStartRow, gotStartRune, gotEndRow, gotEndRune, gotOK)
	}

	// Drag from row 1 to row 3 -> multi-row normalized selection.
	r1, ok1 := tt.Find(lines[1])
	r3, ok3 := tt.Find(lines[3])
	if !ok1 || !ok3 {
		t.Fatalf("rows 1 and 3 must be visible: ok1=%v ok3=%v", ok1, ok3)
	}
	tt.Press(r1.X+2, r1.Y+r1.H/2)
	tt.Move(r3.X+r3.W-2, r3.Y+r3.H/2)
	tt.Release(r3.X+r3.W-2, r3.Y+r3.H/2)
	if !gotOK || gotStartRow != 1 || gotEndRow != 3 || gotEndRune <= 0 {
		t.Fatalf("expected drag selection rows 1..3, got (%d,%d)-(%d,%d) ok=%v", gotStartRow, gotStartRune, gotEndRow, gotEndRune, gotOK)
	}

	// Select All spans offscreen tail rows via ListTextSource without mounting them.
	tt.Key(Cmd, KeyA)
	if !gotOK || gotStartRow != 0 || gotStartRune != 0 || gotEndRow != len(lines)-1 || gotEndRune != len([]rune(lines[len(lines)-1])) {
		t.Fatalf("expected Select All 0:0..%d:%d, got (%d,%d)-(%d,%d) ok=%v",
			len(lines)-1, len([]rune(lines[len(lines)-1])), gotStartRow, gotStartRune, gotEndRow, gotEndRune, gotOK)
	}
}
