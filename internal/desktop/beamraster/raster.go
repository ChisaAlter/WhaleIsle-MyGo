// Package beamraster implements the off-UI software pixel rasterizer and
// double-buffered frame worker for the composer's animated border beam.
package beamraster

import (
	"image"
	"image/color"
	"math"
)

// Style carries the geometry and blur parameters needed to rasterize a beam.
type Style struct {
	TrackWidth float32
	GlowBlur   float32
	Legacy     bool
}

// Opacities are the per-layer alpha factors for one animated frame.
type Opacities struct {
	Stroke float64
	Inner  float64
	Bloom  float64
}

// LegacyColors supplies the legacy preset's radial wash and bloom stops.
type LegacyColors struct {
	Wash  [4]color.RGBA
	Bloom [2]color.RGBA
}

// Request describes one frame to rasterize off the UI thread.
type Request struct {
	W, H, Scale float32
	Style       Style
	Colors      []color.RGBA
	Intervals   int
	Phase       float64
	Hue         float64
	HueEnabled  bool
	Opacity     Opacities
	Legacy      LegacyColors
}

type premulRGBA [4]float32 // premultiplied, sRGB

type pixelGeom struct {
	angle, outer, inner, ring, bloom float32
	wash                             premulRGBA
}

// Buffer owns the cached geometry, scratch buffers, Gaussian kernel, and output
// pixel image for one beam size/DPI/palette.
type Buffer struct {
	width, height      int
	w, h, scale, track float32
	palette            []color.RGBA
	legacy             bool
	legacyColors       LegacyColors
	geometry           []pixelGeom
	pixels             *image.RGBA
	bloom, scratch     []premulRGBA
	blurSteps          []premulRGBA
	gaussian           gaussianKernel
}

// Worker schedules at most one finite off-UI raster job at a time and exchanges
// two RGBA buffers so the worker never mutates the image currently painted.
type Worker struct {
	data         Buffer
	frames       chan *Buffer
	pending      bool
	front, spare *image.RGBA
}

// Step adopts any finished off-UI frame, starts the next finite render job when
// idle, and returns the latest front buffer owned by the caller for painting.
func (w *Worker) Step(req Request) *image.RGBA {
	if req.W <= 0 || req.H <= 0 || len(req.Colors) == 0 {
		return w.front
	}
	if w.pending {
		select {
		case frame := <-w.frames:
			w.pending = false
			w.data = *frame
			if frame.Matches(req.W, req.H, req.Scale, req.Style.TrackWidth, req.Colors, req.Style.Legacy, req.Legacy) {
				w.spare, w.front = w.front, frame.pixels
			} else {
				// An obsolete size/palette may be reused as worker storage, but
				// cannot replace the native seat's last complete image.
				w.spare = frame.pixels
			}
		default:
		}
	}
	if !w.pending {
		if w.frames == nil {
			w.frames = make(chan *Buffer, 1)
		}
		result := w.frames
		jobReq := req
		jobReq.Colors = append([]color.RGBA(nil), req.Colors...)
		state := w.data
		// The worker never writes the RGBA currently consumed by native paint.
		// Two buffers are exchanged after completion, without a per-frame copy.
		state.pixels = w.spare
		w.spare = nil
		w.pending = true
		go func() {
			state.Render(jobReq)
			result <- &state
		}()
	}
	return w.front
}

// Pixels returns the most recently rendered RGBA image in the buffer.
func (b *Buffer) Pixels() *image.RGBA { return b.pixels }

// Dimensions returns the pixel width and height of the expanded bloom frame.
func (b *Buffer) Dimensions() (int, int) { return b.width, b.height }

// Matches reports whether b's cached geometry matches the requested geometry
// and palette.
func (b *Buffer) Matches(w, h, scale, track float32, colors []color.RGBA, legacy bool, legacyColors LegacyColors) bool {
	if b.w != w || b.h != h || b.scale != scale || b.track != track || b.legacy != legacy || len(b.palette) != len(colors) {
		return false
	}
	if legacy && b.legacyColors != legacyColors {
		return false
	}
	for i, c := range colors {
		if b.palette[i] != c {
			return false
		}
	}
	return true
}

// Prepare builds or reuses the geometry and static wash layers for one size,
// scale, track width, and palette.
func (b *Buffer) Prepare(w, h, scale, track float32, colors []color.RGBA, legacy bool, legacyColors LegacyColors) {
	if b.Matches(w, h, scale, track, colors, legacy, legacyColors) {
		return
	}
	b.w, b.h, b.scale, b.track, b.legacy, b.legacyColors = w, h, scale, track, legacy, legacyColors
	b.palette = append(b.palette[:0], colors...)
	b.width, b.height = max(1, int(math.Ceil(float64((w+8)*scale)))), max(1, int(math.Ceil(float64((h+8)*scale))))
	n := b.width * b.height
	b.geometry = make([]pixelGeom, n)
	b.bloom = make([]premulRGBA, n)
	b.scratch = make([]premulRGBA, n)
	b.blurSteps = make([]premulRGBA, max(b.width, b.height))
	b.pixels = image.NewRGBA(image.Rect(0, 0, b.width, b.height))
	radials := [4][5]float32{
		{.74, 1, 180, 32, 107.0 / 255},
		{.94, 0, 74, 32, 97.0 / 255},
		{.06, 0, 80, 40, 102.0 / 255},
		{.20, 0, 90, 45, 92.0 / 255},
	}
	inks := [4]color.RGBA{colors[0], colors[1%len(colors)], colors[2%len(colors)], colors[3%len(colors)]}
	shadow := [2]color.RGBA{colors[0], colors[len(colors)-1]}
	shadowAlpha := [2]float32{102.0 / 255, 51.0 / 255}
	if legacy {
		inks = legacyColors.Wash
		for i, a := range []float32{.42, .38, .4, .36} {
			radials[i][4] = a
		}
		shadow = [2]color.RGBA{inks[0], inks[3]}
		shadowAlpha = [2]float32{.28, .1}
	}
	for y := 0; y < b.height; y++ {
		for x := 0; x < b.width; x++ {
			px, py := (float32(x)+.5)/scale-4, (float32(y)+.5)/scale-4
			g := &b.geometry[y*b.width+x]
			g.angle = float32(math.Atan2(float64(px-w/2), -float64(py-h/2)) / (2 * math.Pi))
			g.inner = RoundedCoverage(px, py, w, h, 22, scale)
			g.outer = RoundedCoverage(px+4, py+4, w+8, h+8, 26, scale)
			g.ring = max(0, g.inner-RoundedCoverage(px-track, py-track, w-2*track, h-2*track, max(0, 22-track), scale))
			g.bloom = max(0, g.inner-RoundedCoverage(px-1.5, py-1.5, w-3, h-3, 20.5, scale))
			var wash premulRGBA
			for i := 3; i >= 0; i-- {
				rad := radials[i]
				distance := float32(math.Hypot(float64((px-rad[0]*w)/rad[2]), float64((py-rad[1]*h)/rad[3])))
				wash = blendOver(inkPremul(inks[i], rad[4]*max(0, 1-distance)), wash)
			}
			g.wash = wash
		}
	}
	// CSS paints the first inset shadow above the second, both above the
	// radial backgrounds. Blur the actual rounded hole in two dimensions;
	// a one-dimensional distance integral loses the other edges and corners.
	b.insetShadow(shadow[1], shadowAlpha[1], 10, 21)
	b.insetShadow(shadow[0], shadowAlpha[0], 3, 9)
}

func (b *Buffer) insetShadow(ink color.RGBA, opacity, spread, sigma float32) {
	for y := 0; y < b.height; y++ {
		for x := 0; x < b.width; x++ {
			px, py := (float32(x)+.5)/b.scale-4-spread, (float32(y)+.5)/b.scale-4-spread
			coverage := RoundedCoverage(px, py, b.w-2*spread, b.h-2*spread, max(0, 22-spread), b.scale)
			b.bloom[y*b.width+x] = premulRGBA{0, 0, 0, coverage}
		}
	}
	b.blur(float64(sigma * b.scale))
	for i := range b.geometry {
		alpha := (1 - min(1, b.bloom[i][3])) * opacity
		b.geometry[i].wash = blendOver(inkPremul(ink, alpha), b.geometry[i].wash)
	}
}

// Render rasterizes one complete frame into b.pixels.
func (b *Buffer) Render(req Request) {
	b.Prepare(req.W, req.H, req.Scale, req.Style.TrackWidth, req.Colors, req.Style.Legacy, req.Legacy)
	if b.pixels == nil || b.pixels.Rect.Dx() != b.width || b.pixels.Rect.Dy() != b.height {
		b.pixels = image.NewRGBA(image.Rect(0, 0, b.width, b.height))
	}
	matrix := HueMatrix(req.Hue)
	// Each conic gradient has its own box: bloom's background is on the
	// inset child, so all three centers coincide at the actual card center.
	const samples = 2048
	var strokes, inners, blooms [samples]premulRGBA
	first, second := req.Colors[0], req.Colors[1%len(req.Colors)]
	if b.legacy {
		first, second = req.Legacy.Bloom[0], req.Legacy.Bloom[1]
	}
	stops := [8]struct {
		t float64
		c premulRGBA
	}{
		{0, premulRGBA{}},
		{.58, premulRGBA{}},
		{.64, premulRGBA{.08, .08, .08, .08}},
		{.69, inkPremul(first, 140.0/255)},
		{.705, inkPremul(second, 179.0/255)},
		{.73, inkPremul(first, 115.0/255)},
		{.82, premulRGBA{}},
		{1, premulRGBA{}},
	}
	if b.legacy {
		stops[3].c = inkPremul(first, .55)
		stops[4].c = inkPremul(second, .7)
		stops[5].c = inkPremul(first, .45)
	}
	for i := 0; i < samples; i++ {
		t := float64(i) / samples
		at := t * float64(req.Intervals)
		index := int(at)
		a, z := req.Colors[index], req.Colors[(index+1)%len(req.Colors)]
		mix := float32(at - float64(index))
		col := premulRGBA{
			(float32(a.R)*(1-mix) + float32(z.R)*mix) / 255,
			(float32(a.G)*(1-mix) + float32(z.G)*mix) / 255,
			(float32(a.B)*(1-mix) + float32(z.B)*mix) / 255,
			1,
		}
		hi := sampleStops(t, highlightStops)
		col = blendOver(premulRGBA{hi, hi, hi, hi}, col)
		strokes[i] = scalePremul(filterColor(col, matrix, req.HueEnabled, false), float32(Mask(t))*float32(req.Opacity.Stroke))
		aMask, bMask := sampleStops(t, innerMaskA), sampleStops(t, innerMaskB)
		inners[i][3] = (aMask + bMask - aMask*bMask) * float32(req.Opacity.Inner)
		for j := 1; j < len(stops); j++ {
			if t <= stops[j].t {
				a, z := stops[j-1], stops[j]
				f := float32((t - a.t) / (z.t - a.t))
				for k := range col {
					col[k] = a.c[k] + (z.c[k]-a.c[k])*f
				}
				break
			}
		}
		// CSS bloom filter order is blur, hue-rotate, brightness, saturation.
		blooms[i] = col
	}
	for i, g := range b.geometry {
		at := int(math.Mod(float64(g.angle)-req.Phase+2, 1) * samples)
		b.bloom[i] = scalePremul(blooms[at], g.bloom)
	}
	if req.Style.GlowBlur > 0 {
		b.blur(float64(req.Style.GlowBlur * b.scale))
	}
	for i, g := range b.geometry {
		at := int(math.Mod(float64(g.angle)-req.Phase+2, 1) * samples)
		inner := scalePremul(filterColor(g.wash, matrix, req.HueEnabled, false), g.inner*inners[at][3])
		bloom := scalePremul(filterColor(b.bloom[i], matrix, req.HueEnabled, true), float32(req.Opacity.Bloom))
		col := scalePremul(blendOver(scalePremul(strokes[at], g.ring), blendOver(bloom, inner)), g.outer)
		for channel := range col {
			b.pixels.Pix[i*4+channel] = uint8(min(1, max(0, col[channel]))*255 + .5)
		}
	}
}

var innerMaskA = [][2]float64{{0, 0}, {.1, 0}, {.18, .08}, {.3, .25}, {.44, .7}, {.56, 1}, {.72, 1}, {.8, .65}, {.84, .2}, {.88, 0}, {1, 0}}
var innerMaskB = [][2]float64{{0, 0}, {.4, 0}, {.5, .15}, {.62, .5}, {.72, 1}, {.82, 1}, {.88, .3}, {.94, 0}, {1, 0}}
var highlightStops = [][2]float64{{0, 0}, {.54, 0}, {.58, .06}, {.64, .5}, {.7, .15}, {.76, 0}, {1, 0}}

func sampleStops(t float64, stops [][2]float64) float32 {
	for i := 1; i < len(stops); i++ {
		if t <= stops[i][0] {
			a, z := stops[i-1], stops[i]
			return float32(a[1] + (z[1]-a[1])*(t-a[0])/(z[0]-a[0]))
		}
	}
	return 0
}

// Mask evaluates the beam stroke's angular visibility envelope in [0, 1].
func Mask(t float64) float64 {
	stops := [][2]float64{{0, 0}, {.3, 0}, {.36, .1}, {.44, .35}, {.52, 1}, {.8, 1}, {.86, .35}, {.92, .1}, {.96, 0}, {1, 0}}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i][0] {
			a, b := stops[i-1], stops[i]
			return a[1] + (b[1]-a[1])*(t-a[0])/(b[0]-a[0])
		}
	}
	return 0
}

// HueMatrix computes the CSS hue-rotate 3x3 sRGB matrix for degrees.
func HueMatrix(degrees float64) [9]float64 {
	cosine, sine := math.Cos(degrees*math.Pi/180), math.Sin(degrees*math.Pi/180)
	return [9]float64{
		.213 + .787*cosine - .213*sine, .715 - .715*cosine - .715*sine, .072 - .072*cosine + .928*sine,
		.213 - .213*cosine + .143*sine, .715 + .285*cosine + .140*sine, .072 - .072*cosine - .283*sine,
		.213 - .213*cosine - .787*sine, .715 - .715*cosine + .715*sine, .072 + .928*cosine + .072*sine,
	}
}

func blendOver(front, back premulRGBA) (out premulRGBA) {
	for i := range out {
		out[i] = front[i] + back[i]*(1-front[3])
	}
	return
}

func inkPremul(c color.RGBA, alpha float32) premulRGBA {
	return premulRGBA{float32(c.R) / 255 * alpha, float32(c.G) / 255 * alpha, float32(c.B) / 255 * alpha, alpha}
}

func scalePremul(c premulRGBA, alpha float32) premulRGBA {
	for i := range c {
		c[i] *= alpha
	}
	return c
}

func roundedDistance(x, y, w, h, r float32) float32 {
	r = min(r, w/2, h/2)
	a, b := float32(math.Abs(float64(x-w/2)))-w/2+r, float32(math.Abs(float64(y-h/2)))-h/2+r
	return float32(math.Hypot(float64(max(a, 0)), float64(max(b, 0)))) + min(max(a, b), 0) - r
}

// RoundedCoverage computes the 4x4 antialiased pixel coverage of a rounded box.
func RoundedCoverage(x, y, w, h, radius, scale float32) float32 {
	if w <= 0 || h <= 0 {
		return 0
	}
	d := roundedDistance(x, y, w, h, radius)
	// Only boundary pixels need area sampling. Every point in a pixel lies
	// within sqrt(.5) device pixels of its center.
	if d*scale < -.708 {
		return 1
	}
	if d*scale > .708 {
		return 0
	}
	inside := 0
	for sy := range 4 {
		for sx := range 4 {
			dx, dy := (float32(sx)+.5)/4-.5, (float32(sy)+.5)/4-.5
			if roundedDistance(x+dx/scale, y+dy/scale, w, h, radius) <= 0 {
				inside++
			}
		}
	}
	return float32(inside) / 16
}

func filterColor(c premulRGBA, matrix [9]float64, enabled bool, static bool) premulRGBA {
	if c[3] <= 0 {
		return c
	}
	if !enabled && !static {
		return c
	}
	a := c[3]
	r, g, blue := float64(c[0]/a), float64(c[1]/a), float64(c[2]/a)
	if enabled {
		r, g, blue = matrix[0]*r+matrix[1]*g+matrix[2]*blue, matrix[3]*r+matrix[4]*g+matrix[5]*blue, matrix[6]*r+matrix[7]*g+matrix[8]*blue
	}
	// The static filters still brighten/saturate when the hue animation is off.
	r, g, blue = min(1, max(0, r)*1.3), min(1, max(0, g)*1.3), min(1, max(0, blue)*1.3)
	luma := .213*r + .715*g + .072*blue
	return premulRGBA{
		float32(min(1, max(0, luma+(r-luma)*1.2))) * a,
		float32(min(1, max(0, luma+(g-luma)*1.2))) * a,
		float32(min(1, max(0, luma+(blue-luma)*1.2))) * a,
		a,
	}
}
