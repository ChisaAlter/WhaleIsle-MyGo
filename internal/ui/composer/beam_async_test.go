package composer

import (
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
