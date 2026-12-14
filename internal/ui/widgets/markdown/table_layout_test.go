package markdown

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// A CJK cell measured by rune count used to be half its real width, so a six
// character column wrapped. The table now measures the text and keeps the cell
// on one line while the column stays inside its 40% share.
func TestTableCJKColumnKeepsCellOnOneLine(t *testing.T) {
	source := "| 现象 | 根因 |\n|---|---|\n| EACCES | 父目录不存在或无法读取 |"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Padding(10).Children(func() {
			View(c, source, Style{FontSize: 14, FG: ui.RGB(0, 0, 0), Muted: ui.RGB(90, 90, 90), AvailableWidth: 748})
		})
	}, 760, 300)
	cell, ok := tt.Find("父目录不存在或无法读取")
	if !ok {
		t.Fatalf("CJK cell missing: %q", tt.Texts())
	}
	if got, want := cell.H, BodyLineHeight(Style{FontSize: 14}); got > want+.5 {
		t.Fatalf("CJK cell wrapped: height %v, want one %v line", got, want)
	}
	// 11 CJK glyphs at 14 DIP plus 2×10 padding, not the old rune count.
	if cell.W < 11*13 {
		t.Fatalf("column width %v does not follow the measured text", cell.W)
	}
}

// The same cell inside a narrow axis must wrap at the 40% ceiling instead of
// pushing the table past its container without a scroll rule.
func TestTableNarrowAxisWrapsAtColumnShare(t *testing.T) {
	source := "| 现象 | 根因 |\n|---|---|\n| EACCES | 父目录不存在或无法读取 |"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Padding(10).Children(func() {
			View(c, source, Style{FontSize: 14, FG: ui.RGB(0, 0, 0), Muted: ui.RGB(90, 90, 90), AvailableWidth: 240})
		})
	}, 300, 400)
	cell, ok := tt.Find("父目录不存在或无法读取")
	if !ok {
		t.Fatalf("CJK cell missing: %q", tt.Texts())
	}
	// 40% of 240 is 96; with 2×10 padding the text may use ~76, so it wraps.
	if cell.W > 96 {
		t.Fatalf("narrow column %v exceeded the 40%% share of 240", cell.W)
	}
	if cell.H <= BodyLineHeight(Style{FontSize: 14}) {
		t.Fatalf("cell at the column ceiling did not wrap: %v", cell.H)
	}
}

// A table that fits must not reserve a scrollbar; one that does not fit keeps
// every cell reachable through the scroll wrapper.
func TestTableScrollsOnlyWhenItExceedsTheAxis(t *testing.T) {
	narrow := "| 一 | 二 |\n|---|---|\n| a | b |"
	wide := "| 列一 | 列二 | 列三 | 列四 |\n|---|---|---|---|\n| " + strings.Repeat("很长的内容", 12) + " | x | y | z |"
	fits := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Padding(10).Children(func() {
			View(c, narrow, Style{FontSize: 14, FG: ui.RGB(0, 0, 0), Muted: ui.RGB(90, 90, 90), AvailableWidth: 600})
		})
	}, 700, 200)
	scrolled := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Padding(10).Children(func() {
			View(c, wide, Style{FontSize: 14, FG: ui.RGB(0, 0, 0), Muted: ui.RGB(90, 90, 90), AvailableWidth: 300})
		})
	}, 700, 400)
	for _, label := range []string{"一", "二", "a", "b"} {
		if _, ok := fits.Find(label); !ok {
			t.Fatalf("fitting table lost cell %q", label)
		}
	}
	for _, label := range []string{"列一", "列二", "列三", "列四", "x", "y", "z"} {
		if _, ok := scrolled.Find(label); !ok {
			t.Fatalf("wide table lost cell %q", label)
		}
	}
	// The oversized first column is clipped to 40% of 300 and wraps, but the
	// remaining columns still fit inside the scrolled band.
	if cell, ok := scrolled.Find("列四"); !ok || cell.X > 300 {
		t.Fatalf("trailing column not laid out inside the scroll band: %+v", cell)
	}
}

func TestTableSteadyRedrawZeroRemeasureAndInvalidatesOnScaleAndTheme(t *testing.T) {
	original := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(original) })

	var calls atomic.Int64
	prevHook := testMeasureTextHook
	testMeasureTextHook = func(c *ui.Context, maxWidth float32, spans ...ui.Span) (float32, float32) {
		calls.Add(1)
		return c.MeasureText(maxWidth, spans...)
	}
	t.Cleanup(func() { testMeasureTextHook = prevHook })

	var b strings.Builder
	b.WriteString("| Name | Status | Value |\n| :--- | :---: | ---: |\n")
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&b, "| item %d | ok | %d |\n", i, i*100)
	}
	source := b.String()

	st := Style{
		DocumentLayout: true,
		FontSize:       14,
		FG:             ui.RGB(20, 20, 20),
		Muted:          ui.RGB(100, 100, 100),
		AvailableWidth: 640,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, st)
		})
	}, 660, 400)
	if calls.Load() == 0 {
		t.Fatal("initial table render did not measure cells")
	}

	calls.Store(0)
	for range 4 {
		tt.Frame()
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("steady-state table redraw called MeasureText %d times, want 0", got)
	}

	// TextScale change must invalidate table layout cache and re-measure.
	calls.Store(0)
	tt.SetPreferences(ui.Preferences{TextScale: 1.5})
	if calls.Load() == 0 {
		t.Fatal("TextScale change did not invalidate table layout cache")
	}
	calls.Store(0)
	tt.Frame()
	if got := calls.Load(); got != 0 {
		t.Fatalf("steady-state table redraw after TextScale change called MeasureText %d times, want 0", got)
	}

	// Theme revision change must invalidate table layout cache and re-measure.
	p := theme.CurrentPreferences()
	if p.Light == "claude" {
		p.Light = "codex"
	} else {
		p.Light = "claude"
	}
	theme.SetPreferences(p)
	calls.Store(0)
	tt.Frame()
	if calls.Load() == 0 {
		t.Fatal("theme.SetPreferences did not invalidate table layout cache")
	}
	calls.Store(0)
	tt.Frame()
	if got := calls.Load(); got != 0 {
		t.Fatalf("steady-state table redraw after theme change called MeasureText %d times, want 0", got)
	}
}

func TestStreamingTableColumnWidthUpdatesIncrementally(t *testing.T) {
	var calls atomic.Int64
	prevHook := testMeasureTextHook
	testMeasureTextHook = func(c *ui.Context, maxWidth float32, spans ...ui.Span) (float32, float32) {
		calls.Add(1)
		return c.MeasureText(maxWidth, spans...)
	}
	t.Cleanup(func() { testMeasureTextHook = prevHook })

	source := "| Key | Desc |\n|---|---|\n| a | short |\n| b | tiny |\n"
	st := Style{
		DocumentLayout: true,
		Streaming:      true,
		FontSize:       14,
		FG:             ui.RGB(20, 20, 20),
		Muted:          ui.RGB(100, 100, 100),
		AvailableWidth: 640,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, st)
		})
	}, 660, 400)

	initialDesc, ok := tt.Find("short")
	if !ok {
		t.Fatalf("initial cell missing: %q", tt.Texts())
	}

	// Append a wider row; only the newly appended row's 2 cells should be measured.
	calls.Store(0)
	wideText := "a much wider streaming table cell description"
	source += "| c | " + wideText + " |\n"
	tt.Frame()
	if got := calls.Load(); got > 2 {
		t.Fatalf("incremental table row append measured %d cells, want <= 2", got)
	}

	wideRect, ok := tt.Find(wideText)
	if !ok {
		t.Fatalf("appended wide cell missing: %q", tt.Texts())
	}
	if wideRect.W <= initialDesc.W {
		t.Fatalf("column width did not expand for appended wide cell: initial=%v wide=%v", initialDesc.W, wideRect.W)
	}
}

func TestTablePendingMathRemeasuresUntilResolved(t *testing.T) {
	formula := mathFormula{TeX: "x^2+y^2", Raw: "$x^2+y^2$", Display: false}
	resolvedMathWidths.mu.Lock()
	delete(resolvedMathWidths.widths, formula)
	resolvedMathWidths.mu.Unlock()
	t.Cleanup(func() {
		resolvedMathWidths.mu.Lock()
		delete(resolvedMathWidths.widths, formula)
		resolvedMathWidths.mu.Unlock()
	})

	var calls atomic.Int64
	prevHook := testMeasureTextHook
	testMeasureTextHook = func(c *ui.Context, maxWidth float32, spans ...ui.Span) (float32, float32) {
		calls.Add(1)
		return c.MeasureText(maxWidth, spans...)
	}
	t.Cleanup(func() { testMeasureTextHook = prevHook })

	source := "| Label | Formula |\n|---|---|\n| norm | $x^2+y^2$ |"
	st := Style{
		DocumentLayout: true,
		FontSize:       14,
		FG:             ui.RGB(20, 20, 20),
		Muted:          ui.RGB(100, 100, 100),
		AvailableWidth: 640,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, st)
		})
	}, 660, 240)

	// While math width is unresolved, subsequent frames must keep refreshing.
	calls.Store(0)
	tt.Frame()
	if calls.Load() == 0 {
		t.Fatal("table with unresolved math skipped re-measurement")
	}

	// Once math width resolves, the next frame refreshes and subsequent frames hit cache.
	recordResolvedMathWidth(formula, 7.5)
	calls.Store(0)
	tt.Frame()
	if calls.Load() == 0 {
		t.Fatal("table did not refresh after async math width resolved")
	}
	calls.Store(0)
	tt.Frame()
	if got := calls.Load(); got != 0 {
		t.Fatalf("resolved math table redraw called MeasureText %d times, want 0", got)
	}
}
