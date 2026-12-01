package beamraster

import (
	"image/color"
	"math"
	"testing"
)

func TestGaussianMatchesIndependentTwoDimensionalConvolution(t *testing.T) {
	const width, height = 11, 9
	for _, sigma := range []float64{.7, 3, 8} {
		for _, solid := range []bool{false, true} {
			b := Buffer{
				width:     width,
				height:    height,
				bloom:     make([]premulRGBA, width*height),
				scratch:   make([]premulRGBA, width*height),
				blurSteps: make([]premulRGBA, width),
			}
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					if solid {
						b.bloom[y*width+x] = premulRGBA{.1, .2, .3, .5}
					} else if x == 0 && y == 0 || x == 5 && y == 4 {
						b.bloom[y*width+x] = premulRGBA{.2, .1, .3, .5}
					}
				}
			}
			original := append([]premulRGBA(nil), b.bloom...)
			b.blur(sigma)
			radius := int(math.Ceil(3 * sigma))
			normalization := 0.0
			for k := -radius; k <= radius; k++ {
				normalization += math.Exp(-float64(k*k) / (2 * sigma * sigma))
			}
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					var want [4]float64
					for sy := 0; sy < height; sy++ {
						for sx := 0; sx < width; sx++ {
							dx, dy := x-sx, y-sy
							if dx < -radius || dx > radius || dy < -radius || dy > radius {
								continue
							}
							weight := math.Exp(-float64(dx*dx+dy*dy)/(2*sigma*sigma)) / (normalization * normalization)
							for c, v := range original[sy*width+sx] {
								want[c] += float64(v) * weight
							}
						}
					}
					for c, v := range b.bloom[y*width+x] {
						if math.Abs(float64(v)-want[c]) > 2e-6 {
							t.Fatalf("sigma%v solid%v pixel%d,%d channel%d: got%v want%v", sigma, solid, x, y, c, v, want[c])
						}
					}
				}
			}
			kernel := &b.gaussian.weights[0]
			b.gaussian.prepare(sigma)
			if &b.gaussian.weights[0] != kernel {
				t.Fatal("unchanged sigma rebuilt Gaussian kernel")
			}
		}
	}
}

func TestInsetShadowIncludesBothEdgesOfNarrowCard(t *testing.T) {
	b := Buffer{w: 80, h: 20, scale: 1, width: 88, height: 28}
	b.geometry = make([]pixelGeom, b.width*b.height)
	b.bloom = make([]premulRGBA, len(b.geometry))
	b.scratch = make([]premulRGBA, len(b.geometry))
	b.blurSteps = make([]premulRGBA, b.width)
	b.insetShadow(color.RGBA{R: 255, G: 255, B: 255, A: 255}, 1, 3, 21)
	if alpha := b.geometry[14*b.width+44].wash[3]; alpha < .72 || alpha > 1 {
		t.Fatalf("inset shadow lost its other edges: %v", alpha)
	}
}

func TestBloomBlursBeforeOuterFrameClip(t *testing.T) {
	colors := []color.RGBA{{R: 255, G: 50, B: 100, A: 255}, {R: 40, G: 140, B: 255, A: 255}}
	var b Buffer
	req := Request{
		W: 80, H: 40, Scale: 1,
		Style:     Style{TrackWidth: 2, GlowBlur: 0},
		Colors:    colors,
		Intervals: 2,
		Opacity:   Opacities{Bloom: 1},
	}
	b.Render(req)
	if a := b.pixels.RGBAAt(1, 24).A; a != 0 {
		t.Fatal("zero-blur source escaped the card ring", a)
	}
	req.Style.GlowBlur = 8
	b.Render(req)
	if a := b.pixels.RGBAAt(1, 24).A; a == 0 {
		t.Fatal("bloom halo was clipped to the card before blur")
	}
	if a := b.pixels.RGBAAt(0, 0).A; a != 0 {
		t.Fatal("blur escaped the radius26 outer frame clip", a)
	}
}

func TestRoundedCoverageUsesPixelAreaAndEmptyInnerBoxes(t *testing.T) {
	if got := RoundedCoverage(6.5, 6.5, 80, 60, 22, 1); got != .625 {
		t.Fatalf("rounded-corner subpixel area changed: %v", got)
	}
	if RoundedCoverage(0, 0, -1, 20, 0, 1) != 0 {
		t.Fatal("collapsed inset hole retained coverage")
	}
	if a, b := RoundedCoverage(5.2, 7.4, 60, 60, 22, 1.5), RoundedCoverage(7.4, 5.2, 60, 60, 22, 1.5); a != b {
		t.Fatal("DPI coverage lost diagonal symmetry", a, b)
	}
}
