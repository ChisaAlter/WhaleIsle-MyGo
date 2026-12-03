//go:build darwin

package text

import (
	"math"
	"slices"
	"unicode"
)

// rune returns the rune glyph k starts, or 0.
func (r *decoRange) rune(k int) rune {
	if c := r.line.Glyphs[k].Cluster; c >= 0 && c < len(r.l.Runes) {
		return r.l.Runes[c]
	}
	return 0
}

// cut returns [x0, x1] less the intervals of cuts, leaving out pieces no
// longer than min.
func cut(x0, x1 float32, cuts [][2]float32, minLen float32) [][2]float32 {
	slices.SortFunc(cuts, func(a, b [2]float32) int {
		switch {
		case a[0] < b[0]:
			return -1
		case a[0] > b[0]:
			return 1
		}
		return 0
	})
	var out [][2]float32
	at := x0
	for _, c := range cuts {
		if c[0] > at {
			if end := min(c[0], x1); end-at > minLen {
				out = append(out, [2]float32{at, end})
			}
		}
		at = max(at, c[1])
		if at >= x1 {
			break
		}
	}
	if x1-at > minLen {
		out = append(out, [2]float32{at, x1})
	}
	return out
}

// skipsInk reports whether a rune's glyph cuts the underlines skipping
// ink: Han, Kana and Hangul do not, as in AppKit.
func skipsInk(r rune) bool {
	return !unicode.IsSpace(r) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// bandX returns the left and right of the parts of segments (x0, y0, x1,
// y1 each) within lo ≤ y ≤ hi.
func bandX(segments [][4]float64, lo, hi float64) (a, b float64, ok bool) {
	a, b = math.Inf(1), math.Inf(-1)
	for _, s := range segments {
		px, py, qx, qy := s[0], s[1], s[2], s[3]
		t0, t1 := 0.0, 1.0
		if dy := qy - py; dy == 0 {
			if py < lo || py > hi {
				continue
			}
		} else {
			ta, tb := (lo-py)/dy, (hi-py)/dy
			if ta > tb {
				ta, tb = tb, ta
			}
			t0, t1 = max(t0, ta), min(t1, tb)
			if t0 > t1 {
				continue
			}
		}
		xa, xb := px+(qx-px)*t0, px+(qx-px)*t1
		a, b = min(a, xa, xb), max(b, xa, xb)
	}
	return a, b, a <= b
}
