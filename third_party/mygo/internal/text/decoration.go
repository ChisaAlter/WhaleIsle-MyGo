package text

import (
	"math"
)

// Decoration is a line drawn along text.
type Decoration uint8

const (
	Underline Decoration = iota
	Strikethrough
)

// A Stroke is a stretch of a decoration's line, in device pixels: from X0
// to X1 and from Top to Bottom, which renderers antialias where they fall
// within pixels.
type Stroke struct{ X0, X1, Top, Bottom float32 }

// decoRange is what an engine decorates: glyphs [i, j) of a line of a
// layout whose origin is at (x, y) DIPs, runes of one style whose font is
// font, at scale pixels per DIP, with decoration d.
type decoRange struct {
	l     *Layout
	line  *Line
	i, j  int
	font  *Font
	x, y  float32
	scale float32
	d     Decoration
}

// Decorate returns the strokes the system's text stack draws for
// decoration d of glyphs [i, j) of line li of l, runes of one style, with
// the layout's origin at (x, y) DIPs, at scale pixels per DIP: placed as
// AppKit, Direct2D or GTK place underlines and strikethroughs, with their
// thickness, or, if thick is positive, thick DIPs around their middle,
// rounded to whole pixels (at least one) and on whole pixels, so that
// they are as sharp as browsers draw text-decoration-thickness.
func (s *System) Decorate(l *Layout, li, i, j int, x, y, scale float32, d Decoration, thick float32) []Stroke {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l == nil || li < 0 || li >= len(l.Lines) {
		return nil
	}
	line := &l.Lines[li]
	i, j = max(i, 0), min(j, len(line.Glyphs))
	if i >= j {
		return nil
	}
	style := l.Params.Style
	if l.Params.Spans != "" {
		r := line.Glyphs[i].Cluster
		for _, sp := range decodeSpans(l.Params.Spans) {
			if r < sp.End {
				style = sp.style(style)
				break
			}
		}
	}
	f := s.font(style)
	if f == nil {
		return nil
	}
	strokes := s.engine().decorate(decoRange{l: l, line: line, i: i, j: j, font: f, x: x, y: y, scale: scale, d: d})
	if thick > 0 {
		h := max(float32(math.Round(float64(thick*scale))), 1)
		for k := range strokes {
			st := &strokes[k]
			st.Top = float32(math.Round(float64(st.Top+st.Bottom-h) / 2))
			st.Bottom = st.Top + h
		}
	}
	return strokes
}

// runs calls fn for each run of glyphs of one font among [i, j).
func (r *decoRange) runs(fn func(f *Font, i, j int)) {
	gs := r.line.Glyphs
	for i := r.i; i < r.j; {
		j := i + 1
		for j < r.j && gs[j].Font == gs[i].Font {
			j++
		}
		if gs[i].Font != nil {
			fn(gs[i].Font, i, j)
		}
		i = j
	}
}

// span returns the left and right of the advances of glyphs [i, j), in
// DIPs from the layout's origin.
func (r *decoRange) span(i, j int) (x0, x1 float32) {
	x0, x1 = float32(math.MaxFloat32), float32(-math.MaxFloat32)
	for _, g := range r.line.Glyphs[i:j] {
		x0, x1 = min(x0, g.X), max(x1, g.X+g.Advance)
	}
	return x0, x1
}

// baseline returns the baseline of the line, in DIPs from the top, as
// laid out.
func (r *decoRange) baseline() float32 { return r.y + r.line.Baseline }
