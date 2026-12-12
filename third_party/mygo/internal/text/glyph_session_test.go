package text

import (
	"math"
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

type fakeGlyphEngine struct {
	shapeScratch
	posN         int
	posRound     bool
	joinGlyphs   bool
	subpixelText bool
	glyphCalls   int
	fontTotal    int
	forgetCalls  int
	renderCalls  int
	bitmapW      int
	bitmapH      int
	colored      bool
}

func (e *fakeGlyphEngine) font(style Style) *Font {
	return &Font{Size: style.FontSize(), Ascent: style.FontSize() * 0.8, Descent: style.FontSize() * 0.2, shaded: true, thickens: true}
}

func (e *fakeGlyphEngine) shape(text []rune, style Style, spans []Span, width float32, rtl, wholeWords, breakAll bool) []shapedLine {
	return nil
}

func (e *fakeGlyphEngine) glyph(f *Font, id uint32, scale, dx float32, shade Shade, subpixel bool) bitmap {
	e.glyphCalls++
	if id == 0 {
		// Blank glyph (e.g. space).
		return bitmap{}
	}
	w, h := e.bitmapW, e.bitmapH
	if w <= 0 {
		w = 4
	}
	if h <= 0 {
		h = 4
	}
	bpp := 1
	if e.colored || subpixel {
		bpp = 4
	}
	pix := make([]byte, w*h*bpp)
	val := byte(100 + (id % 100))
	for i := range pix {
		pix[i] = val
	}
	return bitmap{
		left:     int(math.Round(float64(dx * 10))),
		top:      -h,
		w:        w,
		h:        h,
		pix:      pix,
		color:    e.colored,
		subpixel: subpixel && !e.colored,
	}
}

func (e *fakeGlyphEngine) positions(f *Font, scale float32, subpixel bool) (int, bool) {
	return e.posN, e.posRound
}

func (e *fakeGlyphEngine) baseline(y float32) float32 {
	return float32(math.Round(float64(y)))
}

func (e *fakeGlyphEngine) decorate(decoRange) []Stroke { return nil }

func (e *fakeGlyphEngine) join() bool { return e.joinGlyphs }

func (e *fakeGlyphEngine) textParams() (scene.TextParams, bool) {
	return scene.TextParams{}, e.subpixelText
}

func (e *fakeGlyphEngine) register([]byte, string) error { return nil }

func (e *fakeGlyphEngine) setFontRendering(antialias, hinting, subpixels string) {
	e.renderCalls++
}

func (e *fakeGlyphEngine) fontCount() int { return e.fontTotal }

func (e *fakeGlyphEngine) forgetFonts() {
	e.forgetCalls++
	e.fontTotal = 0
}

func newFakeGlyphSystem(eng *fakeGlyphEngine) *System {
	s := newSystem()
	s.eng = eng
	s.subpixel = eng.subpixelText
	return s
}

func TestGlyphLookupMatchesSystemGlyphLowAndHighIDs(t *testing.T) {
	cases := []struct {
		name     string
		n        int
		round    bool
		subpixel bool
	}{
		{name: "linux_n1_floor", n: 1, round: false, subpixel: false},
		{name: "macos_n2_floor", n: 2, round: false, subpixel: false},
		{name: "windows_n6_round_subpixel", n: 6, round: true, subpixel: true},
		{name: "windows_n8_round", n: 8, round: true, subpixel: false},
		{name: "overflow_subx_n12_round", n: 12, round: true, subpixel: false},
	}
	ids := []uint32{0, 1, 65, 255, 256, 512, 65535}
	xs := []float32{0, 0.12, 0.49, 0.5, 0.74, 0.99, 10.95, -0.05}
	shades := []Shade{0, 1, 3, Thick, Flat}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng1 := &fakeGlyphEngine{posN: tc.n, posRound: tc.round, subpixelText: tc.subpixel}
			eng2 := &fakeGlyphEngine{posN: tc.n, posRound: tc.round, subpixelText: tc.subpixel}
			s1 := newFakeGlyphSystem(eng1)
			s2 := newFakeGlyphSystem(eng2)
			f1 := &Font{Size: 14, shaded: true, thickens: true}
			f2 := &Font{Size: 14, shaded: true, thickens: true}

			gl := s2.OpenGlyphs(1.5, true)
			defer gl.Close()

			if got, want := gl.Baseline(12.6), s1.Baseline(12.6); got != want {
				t.Fatalf("Baseline = %v, want %v", got, want)
			}
			for _, shade := range shades {
				for _, id := range ids {
					for _, x := range xs {
						want := s1.Glyph(f1, id, 1.5, x, shade, true)
						got := gl.Glyph(f2, id, x, shade)
						if got != want {
							t.Fatalf("shade=%d id=%d x=%v: got %+v, want %+v", shade, id, x, got, want)
						}
					}
				}
			}
			// Verify carry behavior explicitly when round=true near integer boundary.
			if tc.round {
				atZero := gl.Glyph(f2, 65, 10.0, 0)
				atNearNext := gl.Glyph(f2, 65, 10.99, 0)
				if atNearNext.Left != atZero.Left+1 {
					t.Fatalf("round carry: at 10.99 Left=%v, want %v (at 10.0 + 1)", atNearNext.Left, atZero.Left+1)
				}
				if atNearNext.X != atZero.X || atNearNext.Y != atZero.Y {
					t.Fatalf("round carry should reuse q=0 atlas entry: (%d,%d) vs (%d,%d)", atNearNext.X, atNearNext.Y, atZero.X, atZero.Y)
				}
			}
		})
	}
}

func TestGlyphLookupJoinedRunAndShares(t *testing.T) {
	eng := &fakeGlyphEngine{posN: 1, posRound: false, joinGlyphs: true, bitmapW: 6, bitmapH: 6}
	s := newFakeGlyphSystem(eng)
	f := &Font{Size: 14}

	gl := s.OpenGlyphs(1, false)
	if !gl.JoinsGlyphs() {
		gl.Close()
		t.Fatal("JoinsGlyphs() = false, want true")
	}
	g1 := gl.Glyph(f, 10, 0, 0)
	g2 := gl.Glyph(f, 11, 3, 0)
	if !gl.Shares(g1, 0, 0, g2, 3, 0) {
		gl.Close()
		t.Fatal("expected overlapping glyphs to share pixels")
	}
	if gl.Shares(g1, 0, 0, g2, 20, 0) {
		gl.Close()
		t.Fatal("expected disjoint glyphs not to share pixels")
	}
	run1 := gl.GlyphRun(f, []uint32{10, 11}, []float32{0, 3}, 0)
	if !run1.OK || run1.W != 9 || run1.H != 6 {
		gl.Close()
		t.Fatalf("GlyphRun = %+v, want OK 9x6", run1)
	}
	// Second call hits run cache.
	run2 := gl.GlyphRun(f, []uint32{10, 11}, []float32{0, 3}, 0)
	gl.Close()
	if run2 != run1 {
		t.Fatalf("cached GlyphRun = %+v, want %+v", run2, run1)
	}
	// System.GlyphRun matches locked GlyphLookup.GlyphRun.
	run3 := s.GlyphRun(f, []uint32{10, 11}, []float32{0, 3}, 1, 0, false)
	if run3 != run1 {
		t.Fatalf("System.GlyphRun = %+v, want %+v", run3, run1)
	}
}

func TestGlyphTableMakeRoomRepackAndEviction(t *testing.T) {
	eng := &fakeGlyphEngine{posN: 1, posRound: false, bitmapW: 16, bitmapH: 16}
	s := newFakeGlyphSystem(eng)
	s.MaskAtlas = scene.NewAtlas(1, 64, 64)
	f := &Font{Size: 14}

	// Frame 0: rasterize stale low + high IDs and a blank glyph.
	s.BeginFrame()
	gl := s.OpenGlyphs(1, false)
	blank := gl.Glyph(f, 0, 0, 0)
	if blank.OK {
		gl.Close()
		t.Fatalf("blank glyph OK = true, want false")
	}
	staleLow := gl.Glyph(f, 10, 0, 0)
	staleHigh := gl.Glyph(f, 300, 0, 0)
	gl.Close()
	if !staleLow.OK || !staleHigh.OK {
		t.Fatalf("stale glyphs failed: low=%+v high=%+v", staleLow, staleHigh)
	}
	s.EndFrame()

	// Frame 1: touch active low + high IDs, then fill the atlas to trigger MakeRoom.
	s.BeginFrame()
	gl = s.OpenGlyphs(1, false)
	activeLow := gl.Glyph(f, 20, 0, 0)
	activeHigh := gl.Glyph(f, 400, 0, 0)
	if !activeLow.OK || !activeHigh.OK {
		gl.Close()
		t.Fatalf("active glyphs failed: low=%+v high=%+v", activeLow, activeHigh)
	}
	for id := uint32(50); id < 80; id++ {
		gl.Glyph(f, id, 0, 0)
	}
	gl.Close()
	if !s.Full() {
		t.Fatal("expected MaskAtlas to fill up")
	}
	callsBefore := eng.glyphCalls
	s.MakeRoom()

	// Active glyphs and blank glyph should still be cached without re-rasterizing.
	gl = s.OpenGlyphs(1, false)
	gotLow := gl.Glyph(f, 20, 0, 0)
	gotHigh := gl.Glyph(f, 400, 0, 0)
	gotBlank := gl.Glyph(f, 0, 0, 0)
	if !gotLow.OK || !gotHigh.OK || gotBlank.OK {
		gl.Close()
		t.Fatalf("post-MakeRoom glyphs invalid: low=%+v high=%+v blank=%+v", gotLow, gotHigh, gotBlank)
	}
	if eng.glyphCalls != callsBefore {
		gl.Close()
		t.Fatalf("active/blank glyphs were re-rasterized after MakeRoom: calls %d -> %d", callsBefore, eng.glyphCalls)
	}
	// Stale glyphs from frame 0 must have been evicted and re-rasterized on lookup.
	gl.Glyph(f, 10, 0, 0)
	gl.Glyph(f, 300, 0, 0)
	gl.Close()
	if eng.glyphCalls != callsBefore+2 {
		t.Fatalf("stale glyphs were not evicted: calls %d, want %d", eng.glyphCalls, callsBefore+2)
	}
}

func TestGlyphTableResetOnSetFontRenderingAndEndFrame(t *testing.T) {
	eng := &fakeGlyphEngine{posN: 1, posRound: false}
	s := newFakeGlyphSystem(eng)
	f := &Font{Size: 14}

	gl := s.OpenGlyphs(1, false)
	gl.Glyph(f, 65, 0, 0)
	gl.Glyph(f, 300, 0, 0)
	gl.Close()
	if len(s.glyphTables) == 0 {
		t.Fatal("expected glyphTables to be populated")
	}

	s.SetFontRendering("gray", "slight", "rgb")
	if len(s.glyphTables) != 0 {
		t.Fatalf("SetFontRendering left %d glyphTables, want 0", len(s.glyphTables))
	}

	gl = s.OpenGlyphs(1, false)
	gl.Glyph(f, 65, 0, 0)
	gl.Close()
	eng.fontTotal = maxFonts + 1
	s.EndFrame()
	if len(s.glyphTables) != 0 {
		t.Fatalf("EndFrame font purge left %d glyphTables, want 0", len(s.glyphTables))
	}
	if eng.forgetCalls != 1 {
		t.Fatalf("forgetCalls = %d, want 1", eng.forgetCalls)
	}
}

func TestGlyphLookupZeroAllocsOnDirectHit(t *testing.T) {
	eng := &fakeGlyphEngine{posN: 1, posRound: false}
	s := newFakeGlyphSystem(eng)
	f := &Font{Size: 14}

	// Warm up table and glyphs.
	gl := s.OpenGlyphs(1, false)
	for id := uint32(32); id < 127; id++ {
		gl.Glyph(f, id, float32(id), 0)
	}
	gl.Close()

	allocs := testing.AllocsPerRun(100, func() {
		gl := s.OpenGlyphs(1, false)
		for id := uint32(32); id < 127; id++ {
			g := gl.Glyph(f, id, float32(id), 0)
			if !g.OK {
				t.Fatalf("glyph %d not OK", id)
			}
		}
		gl.Close()
	})
	if allocs != 0 {
		t.Fatalf("direct cache-hit GlyphLookup allocated %.1f times, want 0", allocs)
	}
}
