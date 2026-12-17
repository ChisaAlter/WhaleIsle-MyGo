package terminal

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal/internal/vt"
	"github.com/egoist/mygo/ui"
)

func newSemanticTerminal(t *testing.T) *Terminal {
	t.Helper()
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	return term
}

func feedSemanticCommand(term *Terminal, n, code int, terminator string) {
	seq := "\x1b]133;A" + terminator + fmt.Sprintf("$ cmd%d", n) +
		"\x1b]133;B" + terminator + "\r\n\x1b]133;C" + terminator + fmt.Sprintf("output %d\r\n", n) +
		"\x1b]133;D;" + fmt.Sprint(code) + terminator
	term.Feed([]byte(seq))
}

func TestSemanticPromptCommands(t *testing.T) {
	term := newSemanticTerminal(t)
	// The sequences exercise both OSC terminators and sequences split
	// across writes.
	first := "\x1b]133;A\x07$ one\x1b]133;B\x07\r\n\x1b]133;C\x07out one\r\n\x1b]133;D;3\x07"
	for _, b := range []byte(first) {
		term.Feed([]byte{b})
	}
	feedSemanticCommand(term, 2, 0, "\x1b\\")
	marks := term.CommandMarks()
	if len(marks) != 2 {
		t.Fatalf("%d marks: %#v", len(marks), marks)
	}
	if marks[0].Row != 0 || marks[1].Row != 2 {
		t.Fatalf("rows = %d, %d", marks[0].Row, marks[1].Row)
	}
	if !marks[0].HasExit || marks[0].ExitCode != 3 {
		t.Fatalf("first exit = %+v", marks[0])
	}
	if !marks[1].HasExit || marks[1].ExitCode != 0 {
		t.Fatalf("second exit = %+v", marks[1])
	}
}

func TestSemanticPromptMalformedIgnored(t *testing.T) {
	term := newSemanticTerminal(t)
	term.Feed([]byte("\x1b]133;A\x07$ good\r\n\x1b]133;B\x07out\r\n"))
	term.Feed([]byte("\x1b]133;D;nope\x07"))
	term.Feed([]byte("\x1b]133;" + strings.Repeat("x", 4096) + "\x07"))
	term.Feed([]byte("\x1b]133;D;2\x1b\\"))
	marks := term.CommandMarks()
	if len(marks) != 1 {
		t.Fatalf("%d marks: %#v", len(marks), marks)
	}
	if !marks[0].HasExit || marks[0].ExitCode != 2 {
		t.Fatalf("exit = %+v", marks[0])
	}
}

func TestSemanticPromptSurvivesScrollbackAndNavigates(t *testing.T) {
	term := newSemanticTerminal(t)
	for i := range 8 {
		feedSemanticCommand(term, i+1, i, "\x07")
	}
	before := term.CommandMarks()
	for i := range 80 {
		term.Feed([]byte(fmt.Sprintf("fill %02d\r\n", i)))
	}
	after := term.CommandMarks()
	if len(after) != len(before) {
		t.Fatalf("%d marks after scrollback, before %d", len(after), len(before))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("mark %d changed: before %+v after %+v", i, before[i], after[i])
		}
	}
	if !term.ScrollToPrompt(true) {
		t.Fatal("no previous prompt")
	}
	sb := term.term.Scrollbar()
	last := before[len(before)-1].Row
	if int(sb.Offset) != last {
		t.Fatalf("previous offset = %d, want prompt row %d", sb.Offset, last)
	}
	if !term.ScrollToPrompt(true) {
		t.Fatal("no second previous prompt")
	}
	if got, want := int(term.term.Scrollbar().Offset), before[len(before)-2].Row; got != want {
		t.Fatalf("second previous offset = %d, want %d", got, want)
	}
	if !term.ScrollToPrompt(false) {
		t.Fatal("no next prompt")
	}
	if got := int(term.term.Scrollbar().Offset); got != last {
		t.Fatalf("next offset = %d, want %d", got, last)
	}
}

func semanticImage(t *testing.T, withOSC bool) imageGrayDiff {
	term := newSemanticTerminal(t)
	payload := "$ one\r\nout one\r\n$ two\r\nout two\r\n"
	if withOSC {
		payload = "\x1b]133;A\x07$ one\x1b]133;B\x07\r\n\x1b]133;C\x07out one\r\n\x1b]133;D;3\x07" +
			"\x1b]133;A\x07$ two\x1b]133;B\x07\r\n\x1b]133;C\x07out two\r\n\x1b]133;D;0\x07"
	}
	term.Feed([]byte(payload))
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 400, 160)
	tt.Frame()
	return imageGrayDiff{img: tt.Image()}
}

type imageGrayDiff struct{ img image.Image }

func TestSemanticPromptMarksRenderOnlyWithOSC133(t *testing.T) {
	with := semanticImage(t, true)
	without := semanticImage(t, false)
	if with.img.Bounds() != without.img.Bounds() {
		t.Fatal("image bounds differ")
	}
	different := 0
	for y := 0; y < with.img.Bounds().Dy(); y++ {
		for x := 0; x < with.img.Bounds().Dx(); x++ {
			if with.img.At(x, y) != without.img.At(x, y) {
				different++
			}
		}
	}
	if different == 0 {
		t.Fatal("OSC 133 command marks made no visual difference")
	}
}

func TestRenderRowsExposeSemanticPrompt(t *testing.T) {
	term := newSemanticTerminal(t)
	feedSemanticCommand(term, 1, 0, "\x07")
	feedSemanticCommand(term, 2, 0, "\x07")
	term.mu.Lock()
	defer term.mu.Unlock()
	if err := term.rs.Update(term.term); err != nil {
		t.Fatal(err)
	}
	var got []vt.SemanticPromptState
	term.rs.Rows()
	for term.rs.NextRow() {
		got = append(got, term.rs.RowSemanticPrompt())
	}
	if len(got) < 5 || got[0] != vt.RowSemanticPrompt || got[2] != vt.RowSemanticPrompt {
		t.Fatalf("semantic rows = %#v", got)
	}
	for row, state := range got {
		if row != 0 && row != 2 && state != vt.RowSemanticNone {
			t.Fatalf("row %d semantic state = %v in %#v", row, state, got)
		}
	}
}

func TestSemanticPromptScrollbackEvictionDropsDriftedMarks(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), Scrollback: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 400, 160)
	tt.Frame()
	feedSemanticCommand(term, 1, 1, "\x07")
	marks := term.CommandMarks()
	if len(marks) != 1 || !marks[0].HasExit || marks[0].ExitCode != 1 {
		t.Fatalf("initial marks = %#v", marks)
	}
	tt.Frame()
	if len(term.CommandMarks()) != 1 {
		t.Fatalf("valid first frame dropped marks: %#v", term.CommandMarks())
	}
	for i := range 80 {
		term.Feed([]byte(fmt.Sprintf("fill %02d\r\n", i)))
	}
	tt.Frame()
	if got := term.CommandMarks(); len(got) != 0 {
		t.Fatalf("drifted marks survived eviction: %#v", got)
	}
	if len(term.v.lines) == 0 {
		t.Fatal("no rendered rows")
	}
	if term.v.lines[0].failed {
		t.Fatal("exit mark drawn on a non-prompt row after scrollback eviction")
	}
	if term.v.lines[0].semantic == vt.RowSemanticPrompt {
		t.Fatal("row zero is still a prompt row; eviction did not exercise drift")
	}
}

func TestSemanticPromptRowIdentitySurvivesScrollingPaint(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 400, 160)
	tt.Frame()
	feedSemanticCommand(term, 1, 1, "\x07")
	tt.Frame()
	if len(term.CommandMarks()) != 1 {
		t.Fatalf("initial rendered marks = %#v", term.CommandMarks())
	}
	for i := range 30 {
		term.Feed([]byte(fmt.Sprintf("fill %02d\r\n", i)))
	}
	tt.Frame()
	if got := term.CommandMarks(); len(got) != 1 || !got[0].HasExit || got[0].ExitCode != 1 {
		t.Fatalf("marks after ordinary scrolling paint = %#v", got)
	}
}
