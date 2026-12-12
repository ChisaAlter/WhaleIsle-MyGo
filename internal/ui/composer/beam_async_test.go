package composer

import (
	"bytes"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBeamRasterPaintPaintsOffUIFrameWithoutBlocking(t *testing.T) {
	var b beamRaster
	style := readBeamStyle(nil)
	colors := []ui.Color{ui.RGB(255, 50, 100), ui.RGB(40, 140, 255)}
	phase := 0.0
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Width(80).Height(32).Draw(func(p *ui.Painter, r ui.Rect) {
			b.paint(p, r, style, colors, 2, phase, 0, false, beamOpacities{.6, .42, .36})
		})
	}, 120, 60)

	deadline := time.Now().Add(5 * time.Second)
	for {
		phase += 0.1
		tt.Frame()
		img := tt.Image()
		nonZero := false
		for i := 3; i < len(img.Pix); i += 4 {
			if img.Pix[i] > 0 {
				nonZero = true
				break
			}
		}
		if nonZero {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("composer beam did not adopt an off-UI rasterized frame")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestBeamRasterPaintMultipleBufferSwapsRaceFree(t *testing.T) {
	var b beamRaster
	style := readBeamStyle(nil)
	colors := []ui.Color{ui.RGB(255, 50, 100), ui.RGB(40, 140, 255)}
	phase := 0.0
	boxW, boxH := float32(80), float32(32)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Width(boxW).Height(boxH).Draw(func(p *ui.Painter, r ui.Rect) {
			b.paint(p, r, style, colors, 2, phase, 0, false, beamOpacities{.6, .42, .36})
		})
	}, 140, 80)

	waitSwaps := func(wantDistinct int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		var lastPix []byte
		distinct := 0
		for distinct < wantDistinct {
			phase = math.Mod(phase+0.17, 1)
			tt.Frame()
			img := tt.Image()
			nonZero := false
			for i := 3; i < len(img.Pix); i += 4 {
				if img.Pix[i] > 0 {
					nonZero = true
					break
				}
			}
			if nonZero && !bytes.Equal(img.Pix, lastPix) {
				lastPix = append(lastPix[:0], img.Pix...)
				distinct++
			}
			if time.Now().After(deadline) {
				t.Fatalf("composer beam only produced %d/%d distinct frames across worker swaps", distinct, wantDistinct)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	// Exercise multiple front/spare buffer swaps at initial size.
	waitSwaps(4)

	// Trigger a resize and exercise additional front/spare swaps at the new size.
	boxW, boxH = 104, 44
	waitSwaps(3)
}
