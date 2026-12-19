package markdown

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

func TestSpansListContent(t *testing.T) {
	tests := []struct {
		name, source, want string
	}{
		{"tight", "- first\n- second", "• first\n• second"},
		{"loose", "- first\n\n- second", "• first\n• second"},
		{"ordered start", "3. third\n4. fourth", "3. third\n4. fourth"},
		{"nested mixed", "3. parent\n   - child\n\n     7. grandchild\n     8. next grandchild\n   - next child\n4. next parent", "3. parent\n  • child\n    7. grandchild\n    8. next grandchild\n  • next child\n4. next parent"},
		{"multiple paragraphs", "- first\n\n  continuation\n\n- second", "• first\ncontinuation\n• second"},
		{"inline styles", "- **bold** and `code`\n- *italic*", "• bold and code\n• italic"},
		{"surrounding paragraphs", "Before\n\n- first\n- second\n\nAfter", "Before\n• first\n• second\nAfter"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := concat(Spans(tt.source, Style{FontSize: 14})); got != tt.want {
				t.Fatalf("list text = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOrderedListMarkerWidthSteadyZeroRemeasureAndInvalidatesOnScaleAndTheme(t *testing.T) {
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
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&b, "%d. Item %d\n", i, i)
		if i == 2 {
			b.WriteString("   1. Nested A\n   2. Nested B\n")
		}
	}
	source := b.String()
	st := Style{
		DocumentLayout: true,
		FontSize:       14,
		FG:             ui.RGB(20, 20, 20),
		Muted:          ui.RGB(100, 100, 100),
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, st)
		})
	}, 420, 4200)

	// Initial frame should probe digits (10) + O(1) candidates per ordered list, far below 122 items.
	if got := calls.Load(); got == 0 || got > 20 {
		t.Fatalf("initial ordered list MeasureText calls = %d, want in [1, 20]", got)
	}

	// Steady-state frames must make 0 MeasureText calls.
	calls.Store(0)
	for range 4 {
		tt.Frame()
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("steady-state ordered list redraw called MeasureText %d times, want 0", got)
	}

	// TextScale change invalidates cache.
	calls.Store(0)
	tt.SetPreferences(ui.Preferences{TextScale: 1.4})
	if calls.Load() == 0 {
		t.Fatal("TextScale change did not invalidate listMarkerWidth cache")
	}
	calls.Store(0)
	tt.Frame()
	if got := calls.Load(); got != 0 {
		t.Fatalf("steady-state list redraw after TextScale change called MeasureText %d times, want 0", got)
	}

	// Theme revision change invalidates cache.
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
		t.Fatal("theme.SetPreferences did not invalidate listMarkerWidth cache")
	}
	calls.Store(0)
	tt.Frame()
	if got := calls.Load(); got != 0 {
		t.Fatalf("steady-state list redraw after theme change called MeasureText %d times, want 0", got)
	}
}

func TestListMarkerWidthProportionalDigitsMatchesBruteForce(t *testing.T) {
	// Synthetic proportional digit widths where '1' is narrow and '8' is wide.
	digitW := [10]float32{9, 4, 7, 8, 8, 8, 9, 7, 12, 9}
	measureFake := func(s string) float32 {
		var w float32
		for i := 0; i < len(s); i++ {
			ch := s[i]
			if ch >= '0' && ch <= '9' {
				w += digitW[ch-'0']
			} else if ch == '.' {
				w += 3
			}
		}
		return w
	}

	var calls atomic.Int64
	prevHook := testMeasureTextHook
	testMeasureTextHook = func(_ *ui.Context, _ float32, spans ...ui.Span) (float32, float32) {
		calls.Add(1)
		var total float32
		for _, sp := range spans {
			total += measureFake(sp.Text)
		}
		return total, 14
	}
	t.Cleanup(func() { testMeasureTextHook = prevHook })

	ranges := []struct {
		start, count int
	}{
		{1, 100}, // 100. = 4+9+9+3=25 vs 88. = 12+12+3=27 -> 88. is wider!
		{1, 19},
		{7, 6},
		{98, 8},
		{1, 250},
	}
	var cache listMarkerWidthCache
	st := Style{FontSize: 14, listMarkerWidths: &cache}
	ui.NewTester(func(c *ui.Context) {
		for _, r := range ranges {
			var b strings.Builder
			for i := 0; i < r.count; i++ {
				fmt.Fprintf(&b, "%d. x\n", r.start+i)
			}
			doc := markdownGrammar(false).Parser().Parse(text.NewReader([]byte(b.String())))
			list, ok := doc.FirstChild().(*ast.List)
			if !ok {
				t.Fatalf("range [%d,%d]: expected *ast.List", r.start, r.start+r.count-1)
			}
			calls.Store(0)
			got := listMarkerWidth(c, list, st)
			if calls.Load() > 14 {
				t.Fatalf("range [%d,%d]: MeasureText calls = %d, want O(1) <= 14", r.start, r.start+r.count-1, calls.Load())
			}
			want := float32(listMarkerMinWidth)
			for i := 0; i < r.count; i++ {
				cand := float32(math.Ceil(float64(measureFake(strconv.Itoa(r.start+i)+".")))) + listMarkerGap
				if cand > want {
					want = cand
				}
			}
			if got != want {
				t.Fatalf("range [%d,%d]: listMarkerWidth = %v, want brute-force %v", r.start, r.start+r.count-1, got, want)
			}
		}
	}, 200, 100)
}
