//go:build linux && (amd64 || arm64)

package text

import (
	"fmt"
	"math"
	"testing"
)

func closeDIP(t *testing.T, got, want float32, label string) {
	t.Helper()
	if math.Abs(float64(got-want)) > 0.05 {
		t.Errorf("%s = %.3f, want %.3f", label, got, want)
	}
}

// A flex item may give text exactly the width of its unconstrained
// layout. Kerning in strings such as "11" must not make Pango wrap it.
func TestPangoLayoutAtMeasuredWidth(t *testing.T) {
	s := newSystem()
	for _, family := range []string{"sans-serif", "serif", "monospace"} {
		for _, size := range []float32{10, 12, 14, 16} {
			for _, value := range []string{"11", "10", "12", "1911", "2011", "2111", "2211", "2001", "2002", "2012", "2021", "2011-04-17", "2011-06-17", "11:30", "2.11.1", "AV", "office"} {
				t.Run(fmt.Sprintf("%s/%g/%s", family, size, value), func(t *testing.T) {
					p := Params{Text: value, Style: Style{Family: family, Size: size}}
					p.Width = s.Layout(p).Width
					for _, maxLines := range []int{0, 1} {
						p.MaxLines = maxLines
						l := s.Layout(p)
						if len(l.Lines) != 1 || l.Truncated || l.Lines[0].End != len(l.Runes) {
							t.Errorf("at measured width %g, MaxLines %d: %d lines, truncated %v, end %d of %d", p.Width, maxLines, len(l.Lines), l.Truncated, l.Lines[0].End, len(l.Runes))
						}
					}
				})
			}
		}
	}
}

func TestPangoLetterSpacingNoCenteringOffset(t *testing.T) {
	s := newSystem()
	for _, spacing := range []float32{1, 2, 3, 1.5, 2.5, 10, -1, -2, -3} {
		t.Run(fmt.Sprintf("style/%g", spacing), func(t *testing.T) {
			l := s.Layout(Params{
				Text:  "ABCD",
				Style: Style{Family: "sans-serif", Size: 14, LetterSpacing: spacing},
			})
			if len(l.Lines) != 1 || len(l.Lines[0].Glyphs) != 4 {
				t.Fatalf("unexpected layout: lines=%d glyphs=%d", len(l.Lines), len(l.Lines[0].Glyphs))
			}
			var pen float32
			for i, g := range l.Lines[0].Glyphs {
				closeDIP(t, g.X, pen, fmt.Sprintf("glyph[%d].X", i))
				cx, _, _ := l.Caret(i)
				closeDIP(t, cx, pen, fmt.Sprintf("Caret(%d)", i))
				sel := l.SelectionVisual(i, i+1, false)
				if len(sel) != 1 {
					t.Fatalf("SelectionVisual(%d,%d) len=%d, want 1", i, i+1, len(sel))
				}
				closeDIP(t, sel[0].X, pen, fmt.Sprintf("SelectionVisual(%d,%d).X", i, i+1))
				closeDIP(t, sel[0].W, g.Advance, fmt.Sprintf("SelectionVisual(%d,%d).W", i, i+1))
				pen += g.Advance
			}
			endX, _, _ := l.Caret(4)
			closeDIP(t, endX, pen, "Caret(4)")
		})
	}
}

func TestPangoSpanLetterSpacingObjectReplacement(t *testing.T) {
	s := newSystem()
	base := Style{Family: "sans-serif", Size: 14}
	prefix := s.Layout(Params{Text: "Read ", Style: base, KeepSpaces: true}).Width
	objWidth := s.Layout(Params{Text: "\ufffc", Style: base}).Width
	const chipWidth float32 = 94
	text := "Read \ufffc with"
	spans := EncodeSpans([]Span{
		{End: 5},
		{End: 6, LetterSpacing: chipWidth - objWidth},
		{End: len([]rune(text))},
	})
	l := s.Layout(Params{Text: text, Style: base, Spans: spans})
	if len(l.Lines) != 1 {
		t.Fatalf("lines=%d, want 1", len(l.Lines))
	}
	var objGlyph *Glyph
	for i := range l.Lines[0].Glyphs {
		if l.Lines[0].Glyphs[i].Cluster == 5 {
			objGlyph = &l.Lines[0].Glyphs[i]
			break
		}
	}
	if objGlyph == nil {
		t.Fatal("missing U+FFFC glyph")
	}
	closeDIP(t, objGlyph.X, prefix, "chip Glyph.X")
	closeDIP(t, objGlyph.Advance, chipWidth, "chip Glyph.Advance")
	beforeX, _, _ := l.Caret(5)
	afterX, _, _ := l.Caret(6)
	closeDIP(t, beforeX, prefix, "Caret(5)")
	closeDIP(t, afterX-beforeX, chipWidth, "Caret(6)-Caret(5)")
	sel := l.SelectionVisual(5, 6, false)
	if len(sel) != 1 {
		t.Fatalf("SelectionVisual(5,6) len=%d, want 1", len(sel))
	}
	closeDIP(t, sel[0].X, prefix, "SelectionVisual(5,6).X")
	closeDIP(t, sel[0].W, chipWidth, "SelectionVisual(5,6).W")
}

func TestPangoLetterSpacingCombiningMarksAndRTL(t *testing.T) {
	s := newSystem()
	base := Style{Family: "sans-serif", Size: 14}

	// Precomposed/combining e + U+0301: unshifted glyph origin.
	t.Run("e_acute", func(t *testing.T) {
		l := s.Layout(Params{
			Text:  "Ae\u0301B",
			Style: Style{Family: "sans-serif", Size: 14, LetterSpacing: 10},
		})
		if len(l.Lines) != 1 {
			t.Fatalf("lines=%d, want 1", len(l.Lines))
		}
		glyphs := l.Lines[0].Glyphs
		if len(glyphs) < 3 {
			t.Fatalf("glyphs=%d, want >= 3", len(glyphs))
		}
		closeDIP(t, glyphs[0].X, 0, "A.X")
		closeDIP(t, glyphs[1].X, glyphs[0].Advance, "e_acute.X")
	})

	// Non-composing base + combining marks at both line start and mid-line:
	// mark offset relative to base glyph must match the zero-spacing offset.
	for _, sample := range []struct {
		name      string
		text      string
		baseIndex int
	}{
		{"start", "x\u0301\u0303B", 0},
		{"mid", "Ax\u0301\u0303B", 1},
	} {
		t.Run("marks_"+sample.name, func(t *testing.T) {
			l0 := s.Layout(Params{Text: sample.text, Style: base})
			l1 := s.Layout(Params{
				Text:  sample.text,
				Style: Style{Family: "sans-serif", Size: 14, LetterSpacing: 11},
			})
			g0, g1 := l0.Lines[0].Glyphs, l1.Lines[0].Glyphs
			if len(g0) != len(g1) || len(g0) <= sample.baseIndex+2 {
				t.Fatalf("unexpected glyphs: l0=%d l1=%d", len(g0), len(g1))
			}
			wantRel1 := g0[sample.baseIndex+1].X - g0[sample.baseIndex].X
			gotRel1 := g1[sample.baseIndex+1].X - g1[sample.baseIndex].X
			closeDIP(t, gotRel1, wantRel1, "mark1 relative X")
			wantRel2 := g0[sample.baseIndex+2].X - g0[sample.baseIndex].X
			gotRel2 := g1[sample.baseIndex+2].X - g1[sample.baseIndex].X
			closeDIP(t, gotRel2, wantRel2, "mark2 relative X")
		})
	}

	// RTL run with letter spacing: unshifted glyph origins and monotonic carets.
	t.Run("rtl", func(t *testing.T) {
		text := "שלום"
		l := s.Layout(Params{
			Text:  text,
			Style: Style{Family: "sans-serif", Size: 14, LetterSpacing: 10},
		})
		if len(l.Lines) != 1 {
			t.Fatalf("lines=%d, want 1", len(l.Lines))
		}
		var pen float32
		for i, g := range l.Lines[0].Glyphs {
			closeDIP(t, g.X, pen, fmt.Sprintf("rtl glyph[%d].X", i))
			pen += g.Advance
		}
		n := len([]rune(text))
		prev, _, _ := l.Caret(0)
		for i := 1; i <= n; i++ {
			cur, _, _ := l.Caret(i)
			if cur >= prev {
				t.Errorf("RTL caret[%d]=%.3f not strictly less than caret[%d]=%.3f", i, cur, i-1, prev)
			}
			prev = cur
		}
	})

	// Wrapped line with KeepSpaces: restored trailing space and wrap hyphens
	// must not be shifted off the pen position.
	for _, width := range []float32{80, 100} {
		t.Run(fmt.Sprintf("wrapped_space_%g", width), func(t *testing.T) {
			l := s.Layout(Params{
				Text:       "hello world",
				Style:      Style{Family: "sans-serif", Size: 14, LetterSpacing: 10},
				Width:      width,
				KeepSpaces: true,
			})
			if len(l.Lines) < 2 {
				t.Fatalf("lines=%d, want >= 2", len(l.Lines))
			}
			for li, line := range l.Lines {
				var pen float32
				for i, g := range line.Glyphs {
					closeDIP(t, g.X, pen, fmt.Sprintf("line%d glyph[%d].X", li, i))
					pen += g.Advance
				}
			}
		})
	}
}
