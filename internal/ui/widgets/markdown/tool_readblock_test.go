package markdown

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/theme"
)

func readTestLabels() ReadLabels {
	return ReadLabels{Window: func(n, total int) string { return fmt.Sprintf("Showing %d of %d lines", n, total) }, Expand: func(n int) string { return fmt.Sprintf("… %d more lines", n) }, ExpandAria: func(n int) string { return fmt.Sprintf("Expand %d more lines", n) }, Collapse: "Collapse", CollapseAria: "Collapse content"}
}
func readTestView(t *testing.T, lines []ReadLine, total, width int, lang string) *ui.Tester {
	t.Helper()
	before := theme.CurrentPreferences()
	theme.SetPreferences(theme.Defaults())
	t.Cleanup(func() { theme.SetPreferences(before) })
	st := Style{FontSize: 14, FG: ui.RGB(20, 20, 20), Muted: ui.RGB(100, 100, 100), CodeBG: ui.RGB(249, 250, 251)}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			ToolReadBlock(c, "src/read.go", lang, lines, total, 8, st, readTestLabels()).Label("read-card")
		})
	}, width, 850)
	tt.SetTime(time.Unix(11800, 0))
	tt.Frame()
	return tt
}
func TestToolReadFoldKeepsSourceNumbersAndCopiesWholeWindow(t *testing.T) {
	lines := make([]ReadLine, 14)
	parts := make([]string, 14)
	for i := range lines {
		parts[i] = fmt.Sprintf("returned-%02d", i)
		lines[i] = ReadLine{Number: 101 + i*2, Text: parts[i]}
	}
	lines[0].Text = "\tfirst\r"
	parts[0] = lines[0].Text
	lines[13].Text = ""
	parts[13] = ""
	tt := readTestView(t, lines, 180, 700, "not-a-language")
	for _, visible := range []string{"101", "107", "121", "127", "returned-03", "returned-10", "Showing 14 of 180 lines"} {
		if _, ok := tt.Find(visible); !ok {
			t.Fatalf("missing%s %v", visible, tt.Texts())
		}
	}
	if _, ok := tt.Find("returned-04"); ok {
		t.Fatal("folded middle visible")
	}
	if err := tt.Click("Copy code"); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != strings.Join(parts, "\n") {
		t.Fatalf("copy%q", tt.Clipboard())
	}
	if _, ok := tt.Find("Copied"); !ok {
		t.Fatal("no copied state")
	}
	tt.SetTime(time.Unix(11801, 1000000))
	if err := tt.Click("Expand 6 more lines"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("returned-04"); !ok {
		t.Fatal("middle absent after expand")
	}
	if _, ok := tt.Find("Collapse content"); !ok {
		t.Fatal("collapse action absent")
	}
	tt.Key(0, ui.KeySpace)
	if _, ok := tt.Find("returned-04"); ok {
		t.Fatal("Space did not fold")
	}
	tt.Key(0, ui.KeyEnter)
	if _, ok := tt.Find("returned-04"); !ok {
		t.Fatal("Enter did not unfold")
	}
	if err := tt.Click("Copy code"); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != strings.Join(parts, "\n") {
		t.Fatal("expanded copy changed")
	}
}
func TestToolReadEmptyAndBlankFilesKeepDistinctCopyBehavior(t *testing.T) {
	empty := readTestView(t, []ReadLine{}, 0, 500, "")
	if _, ok := empty.Find("Copy code"); ok {
		t.Fatal("empty file exposed copy")
	}
	if _, ok := empty.Find("Wrap lines"); !ok {
		t.Fatal("empty file lost wrapping")
	}
	r, _ := empty.Find("read-card")
	if r.H != 68 {
		t.Fatalf("empty height%v", r)
	}
	blank := readTestView(t, []ReadLine{{Number: 1, Text: ""}}, 1, 500, "")
	if err := blank.Click("Copy code"); err != nil {
		t.Fatal(err)
	}
	r, _ = blank.Find("read-card")
	if r.H != 87 {
		t.Fatalf("blank line minheight%v", r)
	}
}
func TestToolReadWrapGutterAndColumnScrolling(t *testing.T) {
	lines := []ReadLine{{Number: 1000, Text: strings.Repeat("column", 80)}, {Number: 1014, Text: "tail"}}
	tt := readTestView(t, lines, 1100, 400, "go")
	before, _ := tt.Find("read-card")
	n, _ := tt.Find("1014")
	tail, _ := tt.Find("tail")
	if tail.X-(n.X+n.W) < 11.9 || tail.X-(n.X+n.W) > 12.1 {
		t.Fatalf("gutter gap%v %v", n, tail)
	}
	if err := tt.Click("Wrap lines"); err != nil {
		t.Fatal(err)
	}
	after, _ := tt.Find("read-card")
	if after.H <= before.H {
		t.Fatalf("wrap%v ->%v", before, after)
	}
	n, _ = tt.Find("1014")
	tail, _ = tt.Find("tail")
	if n.Y != tail.Y {
		t.Fatalf("wrapped gutter baseline%v %v", n, tail)
	}
	tt.Key(0, ui.KeyEnter)
	restored, _ := tt.Find("read-card")
	if restored.H != before.H {
		t.Fatalf("unwrapped changed%v vs%v", restored, before)
	}
	beforeTail, _ := tt.Find("tail")
	beforeBanner, _ := tt.Find("Wrap lines")
	tt.Scroll(80, 70, 240, 0)
	tt.Frame()
	afterTail, tailVisible := tt.Find("tail")
	afterBanner, _ := tt.Find("Wrap lines")
	if tailVisible && afterTail.X >= beforeTail.X {
		t.Fatalf("horizontal scroll did not move source %v -> %v", beforeTail, afterTail)
	}
	if afterBanner != beforeBanner {
		t.Fatalf("horizontal scroll moved toolbar %v -> %v", beforeBanner, afterBanner)
	}
}
func TestToolReadHighlightsWholeWindowAndPreservesLineContent(t *testing.T) {
	raw := "/* head\ncomment */ const x = 42;\n\treturn '尾';\r\n"
	rows := toolReadHighlightedLines(toolGrammarForHint("JS"), raw, 4, Style{FG: ui.RGB(20, 20, 20)}, 11)
	parts := strings.Split(raw, "\n")
	for i, row := range rows {
		var text strings.Builder
		for _, span := range row {
			text.WriteString(span.Text)
		}
		if text.String() != parts[i] {
			t.Fatalf("line%d%q vs%q", i, text.String(), parts[i])
		}
	}
	if len(rows[1]) < 2 {
		t.Fatal("whole-window grammar lost comment end")
	}
	if toolGrammarForHint("constructor") != "" || toolGrammarForHint(" go") != "" || toolGrammarForHint("JS") != "typescript" {
		t.Fatal("installed language allowlist")
	}
}

func TestToolReadBlockLazyFoldAndCacheReuse(t *testing.T) {
	beforePrefs := theme.CurrentPreferences()
	theme.SetPreferences(theme.Defaults())
	t.Cleanup(func() { theme.SetPreferences(beforePrefs) })

	prevTokenize := toolCodeTokenize
	var calls int
	var tokenizedInputs []string
	toolCodeTokenize = func(language, code string, st Style) []ui.Span {
		calls++
		tokenizedInputs = append(tokenizedInputs, code)
		return defaultToolCodeSpans(language, code, st)
	}
	t.Cleanup(func() { toolCodeTokenize = prevTokenize })

	const totalLines = 40
	baseLines := sampleReadLines(totalLines)
	st := Style{
		FontSize: 14,
		FG:       ui.RGB(20, 20, 20),
		Muted:    ui.RGB(100, 100, 100),
		CodeBG:   ui.RGB(249, 250, 251),
	}
	maxLines := 8
	tt := ui.NewTester(func(c *ui.Context) {
		// Mirror internal/ui/chat/tool_read.go: allocate a fresh []ReadLine slice each frame.
		frameLines := make([]ReadLine, len(baseLines))
		copy(frameLines, baseLines)
		ui.Column(c).Fill().Children(func() {
			ToolReadBlock(c, "src/sample.go", "go", frameLines, totalLines, maxLines, st, readTestLabels()).Label("read-card")
		})
	}, 720, 3000)
	tt.SetTime(time.Unix(12000, 0))
	tt.Frame()

	// Collapsed mount must tokenize at most maxLines (4 head + 4 tail) and never hidden lines.
	if calls != 2 {
		t.Fatalf("collapsed mount calls=%d want 2 (head + tail)", calls)
	}
	totalTokenizedLines := 0
	for _, in := range tokenizedInputs {
		totalTokenizedLines += strings.Count(in, "\n") + 1
		if strings.Contains(in, "compute_0020") {
			t.Fatalf("collapsed mount tokenized hidden middle line: %q", in)
		}
	}
	if totalTokenizedLines > maxLines {
		t.Fatalf("collapsed mount tokenized %d lines, want <= %d", totalTokenizedLines, maxLines)
	}

	// Steady-state frames, wrap toggle, and copy action must perform 0 re-tokenizations.
	for range 5 {
		tt.Frame()
	}
	if err := tt.Click("Wrap lines"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Copy code"); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("steady frames/wrap/copy re-tokenized: calls=%d want 2", calls)
	}
	wantClipboard := joinReadLines(baseLines)
	if tt.Clipboard() != wantClipboard {
		t.Fatalf("collapsed copy mismatch: got len %d want len %d", len(tt.Clipboard()), len(wantClipboard))
	}

	// Expanding tokenizes the full window once.
	if err := tt.Click(fmt.Sprintf("Expand %d more lines", totalLines-maxLines)); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("expand calls=%d want 3", calls)
	}
	if gotLines := strings.Count(tokenizedInputs[2], "\n") + 1; gotLines != totalLines {
		t.Fatalf("expand tokenized %d lines want %d", gotLines, totalLines)
	}

	// Repeated frames while expanded, collapsing, and re-expanding reuse cached full-window spans.
	tt.Frame()
	if err := tt.Click("Collapse content"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(fmt.Sprintf("Expand %d more lines", totalLines-maxLines)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if calls != 3 {
		t.Fatalf("collapse/re-expand re-tokenized: calls=%d want 3", calls)
	}

	// Invalidations: Dark, CodeSurface, LineNumbers, Code.Family, Code.Size, line text.
	st.Dark = true
	tt.Frame()
	if calls != 4 {
		t.Fatalf("Dark change did not invalidate: calls=%d want 4", calls)
	}
	tt.Frame()
	if calls != 4 {
		t.Fatalf("steady frame after Dark change re-tokenized: calls=%d", calls)
	}

	st.CodeSurface = func(el ui.Element, _ float32) ui.Element { return el }
	tt.Frame()
	if calls != 5 {
		t.Fatalf("CodeSurface change did not invalidate: calls=%d want 5", calls)
	}

	st.LineNumbers = true
	tt.Frame()
	if calls != 6 {
		t.Fatalf("LineNumbers change did not invalidate: calls=%d want 6", calls)
	}

	prefs := theme.CurrentPreferences()
	prefs.Code.Family = "JetBrains Mono"
	theme.SetPreferences(prefs)
	tt.Frame()
	if calls != 7 {
		t.Fatalf("Code.Family change did not invalidate: calls=%d want 7", calls)
	}

	prefs.Code.Size += 2
	theme.SetPreferences(prefs)
	tt.Frame()
	if calls != 8 {
		t.Fatalf("Code.Size change did not invalidate: calls=%d want 8", calls)
	}

	// Collapse, then mutate a hidden middle line: must invalidate cached full-window highlight.
	if err := tt.Click("Collapse content"); err != nil {
		t.Fatal(err)
	}
	if calls != 8 {
		t.Fatalf("collapse after full cache re-tokenized: calls=%d want 8", calls)
	}
	baseLines[20].Text = "func mutated() {}"
	tt.Frame()
	if calls != 10 {
		t.Fatalf("hidden line mutation while collapsed did not invalidate full cache to lazy fold: calls=%d want 10", calls)
	}
}
