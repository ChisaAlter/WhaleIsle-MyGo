package composer

import (
	"image/color"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/beamraster"
	"whaleisle/internal/ui/design"
)

type beamRaster struct {
	worker  beamraster.Worker
	texture ui.DecorativeRaster
}

func uiColorRGBA(c ui.Color) color.RGBA {
	return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A}
}

func beamLegacyColors() beamraster.LegacyColors {
	return beamraster.LegacyColors{
		Wash: [4]color.RGBA{
			uiColorRGBA(design.TW.Violet500),
			uiColorRGBA(design.TW.Orange500),
			uiColorRGBA(design.TW.Blue500),
			uiColorRGBA(design.TW.Rose500),
		},
		Bloom: [2]color.RGBA{
			uiColorRGBA(design.TW.Pink400),
			uiColorRGBA(design.TW.Sky400),
		},
	}
}

func beamRequest(w, h, scale float32, style beamStyle, colors []ui.Color, intervals int, phase, hue float64, hueEnabled bool, opacity beamOpacities, buf *[7]color.RGBA) beamraster.Request {
	var palette []color.RGBA
	if len(colors) <= len(buf) {
		palette = buf[:len(colors)]
	} else {
		palette = make([]color.RGBA, len(colors))
	}
	for i, c := range colors {
		palette[i] = uiColorRGBA(c)
	}
	return beamraster.Request{
		W:     w,
		H:     h,
		Scale: scale,
		Style: beamraster.Style{
			TrackWidth: style.TrackWidth,
			GlowBlur:   style.GlowBlur,
			Legacy:     style.Palette.Kind != "custom" && style.Palette.ID == "legacy",
		},
		Colors:     palette,
		Intervals:  intervals,
		Phase:      phase,
		Hue:        hue,
		HueEnabled: hueEnabled,
		Opacity: beamraster.Opacities{
			Stroke: opacity.stroke,
			Inner:  opacity.inner,
			Bloom:  opacity.bloom,
		},
		Legacy: beamLegacyColors(),
	}
}

func (b *beamRaster) paint(p *ui.Painter, r ui.Rect, style beamStyle, colors []ui.Color, intervals int, phase, hue float64, hueEnabled bool, opacity beamOpacities) {
	if r.W <= 0 || r.H <= 0 || len(colors) == 0 {
		return
	}
	var stack [7]color.RGBA
	req := beamRequest(r.W, r.H, p.Scale(), style, colors, intervals, phase, hue, hueEnabled, opacity, &stack)
	if front := b.worker.Step(req); front != nil {
		b.texture.Paint(p, front, ui.Rect{X: r.X - 4, Y: r.Y - 4, W: r.W + 8, H: r.H + 8})
	}
	// One finite off-UI image job, one buffered result, no persistent worker or
	// queued historical frames. A detached beam leaves no waiting goroutine.
	p.AnimationFrame()
}
