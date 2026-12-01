package beamraster

import (
	"bytes"
	"image/color"
	"testing"
	"time"
)

func TestBufferRebuildsGeometryForDPITrackAndPalette(t *testing.T) {
	var b Buffer
	colors := []color.RGBA{{R: 255, G: 50, B: 100, A: 255}, {R: 40, G: 140, B: 255, A: 255}}
	legacy := LegacyColors{
		Wash:  [4]color.RGBA{colors[0], colors[1], colors[0], colors[1]},
		Bloom: [2]color.RGBA{colors[0], colors[1]},
	}
	b.Prepare(320, 100, 1, 2, colors, true, legacy)
	if b.width != 328 || b.height != 108 || len(b.geometry) != 328*108 {
		t.Fatal("expanded four-pixel frame geometry lost")
	}
	first := &b.geometry[0]
	b.Prepare(320, 100, 1, 2, colors, true, legacy)
	if &b.geometry[0] != first {
		t.Fatal("unchanged frame reallocated raster geometry")
	}
	b.Prepare(320, 100, 2, 3, colors, true, legacy)
	if b.width != 656 || b.height != 216 || b.track != 3 || &b.geometry[0] == first {
		t.Fatal("DPI/track update reused stale raster")
	}
	colors[0] = color.RGBA{R: 0, G: 255, B: 0, A: 255}
	b.Prepare(320, 100, 2, 3, colors, false, legacy)
	if b.palette[0] != colors[0] || b.legacy {
		t.Fatal("custom palette retained legacy wash")
	}
	for _, g := range b.geometry {
		if g.inner < 0 || g.inner > 1 || g.outer < 0 || g.outer > 1 || g.ring < 0 || g.ring > 1 {
			t.Fatal("invalid antialias mask coverage")
		}
	}
}

func TestWorkerExchangesBuffersAndRejectsOldGeometry(t *testing.T) {
	var w Worker
	colors := []color.RGBA{{R: 255, G: 50, B: 100, A: 255}, {R: 40, G: 140, B: 255, A: 255}}
	req := Request{
		W: 80, H: 32, Scale: 1,
		Style:     Style{TrackWidth: 2, GlowBlur: 8},
		Colors:    colors,
		Intervals: 2,
		Opacity:   Opacities{Stroke: .6, Inner: .42, Bloom: .36},
	}
	await := func() *Buffer {
		t.Helper()
		if !w.pending || cap(w.frames) != 1 {
			t.Fatal("Beam did not retain one bounded image job")
		}
		select {
		case frame := <-w.frames:
			return frame
		case <-time.After(5 * time.Second):
			t.Fatal("finite Beam job did not return")
			return nil
		}
	}
	w.Step(req)
	first := await()
	w.frames <- first
	w.Step(req)
	second := await()
	w.frames <- second
	req.Phase = .25
	front := w.Step(req)
	snapshot := bytes.Clone(front.Pix)
	third := await()
	if third.pixels == front || !bytes.Equal(front.Pix, snapshot) {
		t.Fatal("worker overwrote the RGBA owned by native paint")
	}
	if bytes.Equal(third.pixels.Pix, snapshot) {
		t.Fatal("quarter-turn frame did not update the actual raster")
	}
	w.frames <- third
	req.W = 100
	if got := w.Step(req); got != front {
		t.Fatal("obsolete width replaced the last complete front buffer")
	}
	fourth := await()
	w.frames <- fourth
	got := w.Step(req)
	if got == front || got.Rect.Dx() != 108 {
		t.Fatal("current resize result was not adopted")
	}
	await() // Finish the last finite job; no waiting goroutine remains.
}
