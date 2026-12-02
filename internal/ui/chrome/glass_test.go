package chrome

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/media"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/ui/theme"
)

// TestMaterialAlphaKeepsTokenSolidity pins the solidity each layer gets in dark
// mode (harness wallpaper tokens) and the low-fog light-mode glass curves, and
// checks that all curves grow monotonically with the glass slider.
func TestMaterialAlphaKeepsTokenSolidity(t *testing.T) {
	for _, tc := range []struct {
		glass   float64
		canvas  float32
		sidebar float32
		panel   float32
	}{
		{glass: 0, canvas: 0, sidebar: 0, panel: 0},
		{glass: 20, canvas: .075, sidebar: .1375, panel: .20},
		{glass: 40, canvas: .15, sidebar: .275, panel: .40},
		{glass: 60, canvas: .30, sidebar: .45, panel: .60},
		{glass: 80, canvas: .45, sidebar: .625, panel: .80},
		{glass: 100, canvas: .45, sidebar: 1, panel: 1},
	} {
		p := wallpapers.Defaults()
		p.Glass, p.HideSidebarMask = tc.glass, false
		for _, want := range []struct {
			m     Material
			alpha float32
		}{{MaterialCanvas, tc.canvas}, {MaterialSidebar, tc.sidebar}, {MaterialPanel, tc.panel}} {
			if got := MaterialAlpha(want.m, p, true); math.Abs(float64(got-want.alpha)) > 1e-4 {
				t.Fatalf("dark glass %.0f material %d: alpha = %v, want %v", tc.glass, want.m, got, want.alpha)
			}
		}
	}

	for _, tc := range []struct {
		glass   float64
		canvas  float32
		sidebar float32
		panel   float32
	}{
		{glass: 0, canvas: 0, sidebar: 0, panel: 0},
		{glass: 20, canvas: .04, sidebar: .10, panel: .145},
		{glass: 40, canvas: .08, sidebar: .20, panel: .29},
		{glass: 60, canvas: .16, sidebar: .30, panel: .435},
		{glass: 80, canvas: .24, sidebar: .40, panel: .58},
		{glass: 100, canvas: .26, sidebar: 1, panel: 1},
	} {
		p := wallpapers.Defaults()
		p.Glass, p.HideSidebarMask = tc.glass, false
		for _, want := range []struct {
			m     Material
			alpha float32
		}{{MaterialCanvas, tc.canvas}, {MaterialSidebar, tc.sidebar}, {MaterialPanel, tc.panel}} {
			if got := MaterialAlpha(want.m, p, false); math.Abs(float64(got-want.alpha)) > 1e-4 {
				t.Fatalf("light glass %.0f material %d: alpha = %v, want %v", tc.glass, want.m, got, want.alpha)
			}
		}
	}

	for _, dark := range []bool{false, true} {
		lastCanvas, lastSidebar, lastPanel := float32(-1), float32(-1), float32(-1)
		capCanvas := float32(maxCanvasSolidity) / 100
		if !dark {
			capCanvas = float32(maxCanvasSolidityLight) / 100
		}
		for glass := 0.0; glass <= 100; glass++ {
			p := wallpapers.Defaults()
			p.Glass, p.HideSidebarMask = glass, false
			canvas := MaterialAlpha(MaterialCanvas, p, dark)
			sidebar := MaterialAlpha(MaterialSidebar, p, dark)
			panel := MaterialAlpha(MaterialPanel, p, dark)
			if canvas < lastCanvas || sidebar < lastSidebar || panel < lastPanel {
				t.Fatalf("dark=%v solidity fell at glass %.0f: canvas %v→%v sidebar %v→%v panel %v→%v", dark, glass, lastCanvas, canvas, lastSidebar, sidebar, lastPanel, panel)
			}
			if canvas > capCanvas+1e-5 {
				t.Fatalf("dark=%v canvas above its cap at glass %.0f: %v > %v", dark, glass, canvas, capCanvas)
			}
			lastCanvas, lastSidebar, lastPanel = canvas, sidebar, panel
		}
	}
}

func TestMaterialAlphaTransparentAndMasks(t *testing.T) {
	p := wallpapers.Defaults()
	p.Glass, p.Terminal = 80, 75
	for _, m := range []Material{MaterialCanvas, MaterialPanel} {
		p.Transparent = false
		if alpha := MaterialAlpha(m, p, false); alpha <= 0 {
			t.Fatalf("material %d is not translucent with a wallpaper: %v", m, alpha)
		}
		p.Transparent = true
		if alpha := MaterialAlpha(m, p, true); alpha != 0 {
			t.Fatalf("transparent theme kept material %d at %v", m, alpha)
		}
	}
	p.Transparent = true
	if alpha := MaterialAlpha(MaterialTerminal, p, false); math.Abs(float64(alpha-.75)) > 1e-4 {
		t.Fatalf("terminal should keep its own slider under a transparent theme: %v", alpha)
	}
	p = wallpapers.Defaults()
	if alpha := MaterialAlpha(MaterialSidebar, p, false); alpha != 0 {
		t.Fatalf("hidden sidebar mask should paint no extra surface: %v", alpha)
	}
	for _, dark := range []bool{false, true} {
		p.Glass = 95
		want := MenuSolidity(p, dark)
		if alpha := MaterialAlpha(MaterialMenu, p, dark); alpha != want {
			t.Fatalf("menu alpha dark=%v = %v, want %v", dark, alpha, want)
		}
	}
}

// TestLegacyBackdropAlphasKeepTheirValues pins the fixed-alpha helpers the
// shell already calls for both light (low-fog) and dark wallpaper halves.
func TestLegacyBackdropAlphasKeepTheirValues(t *testing.T) {
	t.Cleanup(func() {
		backgroundState.dark = false
		ConfigureBackdrop("", wallpapers.Defaults())
	})
	base := ui.RGB(20, 20, 20)
	backgroundState.dark = false
	ConfigureBackdrop("wall.png", wallpapers.Defaults())
	if got := BackdropCanvas(base); got.A != base.Alpha(.24).A {
		t.Fatalf("light canvas alpha = %d, want 24%% (%d)", got.A, base.Alpha(.24).A)
	}
	if got := BackdropSurface(base); got.A != base.Alpha(.58).A {
		t.Fatalf("light surface alpha = %d, want 58%% (%d)", got.A, base.Alpha(.58).A)
	}
	if got := BackdropSidebar(base); got.A != 0 {
		t.Fatalf("sidebar with its mask hidden = %d, want transparent", got.A)
	}
	hidden := wallpapers.Defaults()
	hidden.HideSidebarMask = false
	ConfigureBackdrop("wall.png", hidden)
	if got := BackdropSidebar(base); got.A != base.Alpha(.40).A {
		t.Fatalf("light sidebar alpha = %d, want 40%% (%d)", got.A, base.Alpha(.40).A)
	}
	backgroundState.dark = true
	if got := BackdropCanvas(base); got.A != base.Alpha(.45).A {
		t.Fatalf("dark canvas alpha = %d, want 45%%", got.A)
	}
	if got := BackdropSurface(base); got.A != base.Alpha(.8).A {
		t.Fatalf("dark surface alpha = %d, want 80%%", got.A)
	}
	if got := BackdropSidebar(base); got.A != base.Alpha(.625).A {
		t.Fatalf("dark sidebar alpha = %d, want 62.5%%", got.A)
	}
	backgroundState.dark = false
	terminal := wallpapers.Defaults()
	terminal.Terminal = 40
	ConfigureBackdrop("wall.png", terminal)
	if got := BackdropTerminal(base); got.A != base.Alpha(.4).A {
		t.Fatalf("terminal alpha = %d, want 40%%", got.A)
	}
	ConfigureBackdrop("", wallpapers.Defaults())
	if got := BackdropCanvas(base); got != base && got != base.Alpha(.8) { /* dark show-through keeps the glass share */
		t.Fatal("no backdrop must keep the theme color or its glass share")
	}
}

// gradientWallpaper is a 200×100 image whose red grows left to right, so a
// sample's brightness says where the panel sits.
func gradientWallpaper() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			v := uint8(x * 255 / 199)
			img.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	return img
}

func TestBackdropSamplingFollowsWallpaperBrightness(t *testing.T) {
	sampler := colorMap(gradientWallpaper())
	box := ui.Rect{X: 0, Y: 0, W: 200, H: 100}
	panel := func(x float32) ui.Rect { return ui.Rect{X: x, Y: 0, W: 40, H: 100} }
	left, ok := sampler.average(box, panel(0), 1)
	if !ok {
		t.Fatal("a panel over the wallpaper sampled nothing")
	}
	middle, ok := sampler.average(box, panel(80), 1)
	if !ok {
		t.Fatal("middle panel sampled nothing")
	}
	right, ok := sampler.average(box, panel(160), 1)
	if !ok {
		t.Fatal("right panel sampled nothing")
	}
	if !(left.R < middle.R && middle.R < right.R) {
		t.Fatalf("sample brightness does not follow the wallpaper: %d %d %d", left.R, middle.R, right.R)
	}
	if right.R-left.R < 100 {
		t.Fatalf("sampling flattened the wallpaper: %d..%d", left.R, right.R)
	}
	if left.A != 255 {
		t.Fatalf("sampled backdrop must stay opaque: %d", left.A)
	}
}

// TestSurfaceFillTransparencyIsMonotone checks the glass fill approaches its
// panel color as the material gets more opaque, and never leaves the range
// between the backdrop and the tint.
func TestSurfaceFillTransparencyIsMonotone(t *testing.T) {
	sampler := colorMap(gradientWallpaper())
	box := ui.Rect{X: 0, Y: 0, W: 200, H: 100}
	panel := ui.Rect{X: 20, Y: 20, W: 40, H: 40}
	backdrop, ok := sampler.average(box, panel, 1)
	if !ok {
		t.Fatal("no backdrop under the panel")
	}
	tint := ui.RGB(240, 240, 240)
	last := float32(-1)
	for _, alpha := range []float32{0, .2, .4, .6, .8, 1} {
		fill := tint.Alpha(alpha).Over(backdrop)
		if alpha > 0 && float32(fill.R) < last {
			t.Fatalf("glass fill fell as it got more opaque at %v: %d after %v", alpha, fill.R, last)
		}
		if fill.R < backdrop.R || fill.R > tint.R {
			t.Fatalf("glass fill left the backdrop..tint range at %v: %d", alpha, fill.R)
		}
		last = float32(fill.R)
	}
}

func TestCoverRegionMapsPanelThroughTheCoverCrop(t *testing.T) {
	// A 200×100 image covers a square window at 2×, so the cover crop drops
	// 100 pixels from each side and the panel sees the middle of the image.
	bounds := image.Rect(0, 0, 200, 100)
	box := ui.Rect{X: 0, Y: 0, W: 200, H: 200}
	region, ok := coverRegion(box, ui.Rect{X: 0, Y: 0, W: 100, H: 100}, bounds)
	if !ok {
		t.Fatal("a panel over the image sampled nothing")
	}
	if want := image.Rect(50, 0, 100, 50); region != want {
		t.Fatalf("cover mapping = %v, want %v", region, want)
	}
	whole, ok := coverRegion(box, box, bounds)
	if !ok || whole != image.Rect(50, 0, 150, 100) {
		t.Fatalf("the whole window sees the crop %v, want (50,0)-(150,100)", whole)
	}
	if _, ok := coverRegion(box, ui.Rect{}, bounds); ok {
		t.Fatal("an empty panel sampled the image")
	}
}

func TestSurfaceFillWithoutBackdropKeepsFixedAlpha(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	ConfigureBackdrop("", wallpapers.Defaults())
	base := ui.RGB(10, 200, 30)
	got := SurfaceFill(ui.Rect{X: 0, Y: 0, W: 10, H: 10}, base, .5)
	if got != base.Alpha(.5) {
		t.Fatalf("fill without a wallpaper = %+v, want the tint at its alpha", got)
	}
	if active := BackdropActive(); active {
		t.Fatal("no wallpaper or gradient reported a backdrop")
	}
}

// pngDataURL builds a wallpaper the shell can decode in memory.
func pngDataURL(t *testing.T, c color.RGBA, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// TestWallpaperLayerDimsAndSamplingUsesTheDim checks the sheet's layer order:
// the image paints first, then the dim mask (bg-mask-1), and surfaces sample
// what that leaves.
func TestWallpaperLayerDimsAndSamplingUsesTheDim(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	url := pngDataURL(t, color.RGBA{R: 255, G: 255, B: 255, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"

	render := func(mutate func(*wallpapers.Preferences), dark bool) (*ui.Tester, ui.Rect) {
		t.Helper()
		p := prefs
		mutate(&p)
		tt := ui.NewTester(func(c *ui.Context) {
			paint := WallpaperBackgroundPainter(url, p, c.Preferences().ReduceMotion)
			ui.Box(c).Fill().Draw(func(painter *ui.Painter, r ui.Rect) { paint(painter, r) })
		}, 40, 20)
		tt.SetDark(dark)
		tt.Frame()
		return tt, ui.Rect{X: 0, Y: 0, W: 40, H: 20}
	}

	light, box := render(func(*wallpapers.Preferences) {}, false)
	wantLight := 255 * (1 - maskLight)
	if got := float64(light.Image().RGBAAt(20, 10).R); math.Abs(got-wantLight) > 2 {
		t.Fatalf("light wallpaper pixel = %.0f, want %.0f after the dim mask", got, wantLight)
	}
	sample, ok := SampleBackdrop(ui.Rect{X: 8, Y: 4, W: 12, H: 8})
	if !ok {
		t.Fatal("the painted wallpaper did not reach the sampler")
	}
	if math.Abs(float64(sample.R)-wantLight) > 3 {
		t.Fatalf("sampled backdrop = %d, want the dimmed wallpaper %.0f", sample.R, wantLight)
	}

	dark, _ := render(func(*wallpapers.Preferences) {}, true)
	wantDark := 255 * (1 - maskDark)
	if got := float64(dark.Image().RGBAAt(20, 10).R); math.Abs(got-wantDark) > 2 {
		t.Fatalf("dark wallpaper pixel = %.0f, want %.0f after the dim mask", got, wantDark)
	}
	if sample, ok := SampleBackdrop(box); !ok || math.Abs(float64(sample.R)-wantDark) > 3 {
		t.Fatalf("dark sampled backdrop = %v, want %.0f", sample, wantDark)
	}

	transparent, _ := render(func(p *wallpapers.Preferences) { p.Transparent = true }, true)
	if got := float64(transparent.Image().RGBAAt(20, 10).R); got < 253 {
		t.Fatalf("transparent theme dimmed the wallpaper to %.0f", got)
	}
}

// TestGlassPaintsFrostedWallpaper checks that a frosted material keeps the
// wallpaper's local brightness instead of flattening it to one color.
func TestGlassPaintsFrostedWallpaper(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	url := pngDataURL(t, color.RGBA{R: 40, G: 40, B: 40, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	tt := ui.NewTester(func(c *ui.Context) {
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
		ui.Box(c).Absolute().Left(4).Top(4).Width(16).Height(12).Draw(Glass(ui.RGB(255, 255, 255), MaterialMenu))
	}, 40, 20)
	tt.Frame()
	inside := tt.Image().RGBAAt(10, 8)
	outside := tt.Image().RGBAAt(30, 8)
	if outside.R > 80 {
		t.Fatalf("wallpaper outside the glass = %d, want it dimmed", outside.R)
	}
	if inside.R <= outside.R {
		t.Fatalf("menu glass did not tint its panel: inside %d outside %d", inside.R, outside.R)
	}
}

func TestGlassDrawsNothingUnderTransparentTheme(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	url := pngDataURL(t, color.RGBA{R: 200, G: 200, B: 200, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Transparent = true
	prefs.Effect = "none"
	tt := ui.NewTester(func(c *ui.Context) {
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
		ui.Box(c).Absolute().Left(0).Top(0).Width(20).Height(20).Draw(Glass(ui.RGB(0, 0, 0), MaterialPanel))
	}, 40, 20)
	tt.Frame()
	if got := tt.Image().RGBAAt(10, 10).R; got < 195 {
		t.Fatalf("transparent chrome painted over the wallpaper: %d", got)
	}
}

// TestTransparentThemeNeedsAWallpaper keeps the harness gate: the transparent
// theme only clears the chrome while a wallpaper is live, so a profile with
// just the ambient gradient keeps legible surfaces.
func TestTransparentThemeNeedsAWallpaper(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	p := wallpapers.Defaults()
	p.Transparent, p.Effect, p.EffectExplicit = true, "gradient", true
	base := ui.RGB(20, 20, 20)
	ConfigureBackdrop("", p)
	wantAlpha := base.Alpha(MaterialAlpha(MaterialCanvas, wallpapers.Defaults(), false)).A
	if got := BackdropCanvas(base); got.A != wantAlpha {
		t.Fatalf("transparent theme cleared the chrome over a gradient: alpha %d want %d", got.A, wantAlpha)
	}
	ConfigureBackdrop("wall.png", p)
	if got := BackdropCanvas(base); got.A != 0 {
		t.Fatalf("transparent theme kept the canvas at alpha %d over a wallpaper", got.A)
	}
}

// TestGlassKeepsRoundedCorners paints a rounded glass card over a wallpaper and
// checks the corners: outside the arc the wallpaper shows, inside it the glass
// tints, and the same fill without a radius would square the corner.
func TestGlassKeepsRoundedCorners(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	url := pngDataURL(t, color.RGBA{R: 40, G: 40, B: 40, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	const radius = 20
	render := func(round float32) *ui.Tester {
		t.Helper()
		tt := ui.NewTester(func(c *ui.Context) {
			paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
			ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
			ui.Box(c).Absolute().Left(10).Top(10).Width(60).Height(40).Radius(round).
				Draw(Glass(ui.RGB(255, 255, 255), MaterialMenu, round))
		}, 80, 60)
		tt.Frame()
		return tt
	}
	rounded := render(radius)
	corner := rounded.Image().RGBAAt(10, 10)
	if corner.R > 80 {
		t.Fatalf("rounded glass squared its corner: %d", corner.R)
	}
	// (16,16) is inside the 20 DIP arc whose centre is (30,30).
	inside := rounded.Image().RGBAAt(16, 16)
	if inside.R < 120 {
		t.Fatalf("glass left the rounded corner unpainted: %d", inside.R)
	}
	center := rounded.Image().RGBAAt(40, 30)
	if center.R < 120 {
		t.Fatalf("glass did not fill the panel: %d", center.R)
	}
	square := render(0).Image().RGBAAt(10, 10)
	if square.R < 120 {
		t.Fatalf("the square control did not paint its corner: %d", square.R)
	}
}

// TestMenuSurfaceRoundsTheMenuGlass checks the menu helper threads its radius
// into the material, border and shadow it paints.
func TestMenuSurfaceRoundsTheMenuGlass(t *testing.T) {
	url := pngDataURL(t, color.RGBA{R: 40, G: 40, B: 40, A: 255}, 8, 8)
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	tt := ui.NewTester(func(c *ui.Context) {
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
		MenuSurface(ui.Box(c).Absolute().Left(20).Top(10).Width(40).Height(30).Radius(10),
			ui.RGB(255, 255, 255), ui.RGB(200, 200, 200), 10)
	}, 80, 60)
	tt.Frame()
	if got := tt.Image().RGBAAt(20, 10); got.R > 90 {
		t.Fatalf("menu corner is not rounded: %v", got)
	}
	if got := tt.Image().RGBAAt(40, 25); got.R < 120 {
		t.Fatalf("menu glass did not paint its face: %v", got)
	}
}

// TestGlassSurfaceReplacesTheSolidBackground checks the wiring helper: it must
// clear an element's own background, or the opaque fill would hide the glass.
func TestGlassSurfaceReplacesTheSolidBackground(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	url := pngDataURL(t, color.RGBA{R: 40, G: 40, B: 40, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	tt := ui.NewTester(func(c *ui.Context) {
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
		GlassSurface(ui.Box(c).Absolute().Left(0).Top(0).Width(40).Height(20), ui.RGB(255, 255, 255), MaterialCanvas)
	}, 40, 20)
	tt.Frame()
	got := float64(tt.Image().RGBAAt(20, 10).R)
	// Light canvas uses the low-fog curve over the un-dimmed light wallpaper.
	alpha := float64(MaterialAlpha(MaterialCanvas, prefs, false))
	want := float64(255)*alpha + float64(40)*(1-maskLight)*(1-alpha)
	if math.Abs(got-want) > 4 {
		t.Fatalf("glass canvas pixel = %.0f, want about %.0f", got, want)
	}
}

func TestMenuSurfacePaintsMaterialAndShadow(t *testing.T) {
	base := ui.RGB(30, 30, 30)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(250, 250, 250))
		panel := MenuSurface(ui.Box(c).Absolute().Left(10).Top(4).Width(20).Height(12).Radius(4), base, ui.RGB(200, 200, 200), 4)
		panel.Label("menu")
	}, 40, 24)
	tt.Frame()
	// Without a wallpaper the menu keeps the theme's own fill.
	if got := tt.Image().RGBAAt(20, 10).R; got != base.R {
		t.Fatalf("menu surface pixel = %d, want the theme fill %d", got, base.R)
	}
	if got := tt.Image().RGBAAt(20, 22).R; got > 250 {
		t.Fatalf("menu surface cast no shadow: %d", got)
	}
}

// TestMenuSurfaceSharesTheWallpaper checks the menu keeps its own share
// (--dsw-menu-surface-fill) once a wallpaper is behind it.
func TestMenuSurfaceSharesTheWallpaper(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	const wall = 200
	url := pngDataURL(t, color.RGBA{R: wall, G: wall, B: wall, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	base := ui.RGB(30, 30, 30)
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
		MenuSurface(ui.Box(c).Absolute().Left(10).Top(4).Width(30).Height(16).Radius(4), base, ui.RGB(200, 200, 200), 4)
	}, 50, 24)
	tt.Frame()
	under := float64(wall) * (1 - maskDark)
	solidity := float64(MenuSolidity(prefs, true))
	want := float64(base.R)*solidity + under*(1-solidity)
	if got := float64(tt.Image().RGBAAt(25, 12).R); math.Abs(got-want) > 4 {
		t.Fatalf("menu over the wallpaper = %.0f, want about %.0f", got, want)
	}
}

// TestFrostSurfaceWithoutBackdropKeepsBase: a frosted surface with no backdrop
// behind it is exactly the plain Background it replaces — same fill, same
// radius — so no-wallpaper pixels do not change.
func TestFrostSurfaceWithoutBackdropKeepsBase(t *testing.T) {
	colors := theme.Default().Light
	base := ui.RGB(12, 34, 56)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(250, 250, 250))
		FrostSurface(ui.Box(c).Absolute().Left(10).Top(4).Width(20).Height(12), colors, false, base, 4)
	}, 40, 24)
	tt.Frame()
	if got := tt.Image().RGBAAt(20, 10); got.R != base.R || got.G != base.G || got.B != base.B {
		t.Fatalf("frost surface pixel = %v, want the caller's fill %v", got, base)
	}
	if got := tt.Image().RGBAAt(10, 4).R; got != 250 {
		t.Fatalf("frost surface corner painted inside the radius: %d", got)
	}
}

// TestFrostSurfaceSharesTheWallpaper: over a live backdrop the frosted surface
// takes the menu's own fill at the menu's share, like MenuSurface minus the
// elevation shadow.
func TestFrostSurfaceSharesTheWallpaper(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	const wall = 200
	url := pngDataURL(t, color.RGBA{R: wall, G: wall, B: wall, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	colors := theme.Default().Dark
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
		FrostSurface(ui.Box(c).Absolute().Left(10).Top(4).Width(30).Height(16), colors, true, ui.RGB(30, 30, 30), 4)
	}, 50, 24)
	tt.Frame()
	under := float64(wall) * (1 - maskDark)
	solidity := float64(MenuSolidity(prefs, true))
	want := float64(MenuBaseFill(colors, true).R)*solidity + under*(1-solidity)
	if got := float64(tt.Image().RGBAAt(25, 12).R); math.Abs(got-want) > 4 {
		t.Fatalf("frost surface over the wallpaper = %.0f, want about %.0f", got, want)
	}
}

// TestFrostSurfaceEmitsZeroOpEffectsOverBackdrop locks the "no live scene blur"
// contract: FrostSurface used inside scrollable cards and settings panes must
// never emit live GPU OpEffect blur ops (neither over PNG wallpapers nor over
// ambient gradients).
func TestFrostSurfaceEmitsZeroOpEffectsOverBackdrop(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	url := pngDataURL(t, color.RGBA{R: 180, G: 190, B: 210, A: 255}, 8, 8)
	for _, tc := range []struct {
		name  string
		url   string
		prefs wallpapers.Preferences
	}{
		{
			name: "wallpaper",
			url:  url,
			prefs: func() wallpapers.Preferences {
				p := wallpapers.Defaults()
				p.Effect = "none"
				p.Glass = 80
				return p
			}(),
		},
		{
			name: "gradient-aurora",
			url:  "",
			prefs: func() wallpapers.Preferences {
				p := wallpapers.Defaults()
				p.Effect = "gradient"
				p.EffectExplicit = true
				p.Preset = "aurora"
				p.Glass = 80
				return p
			}(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			colors := theme.Default().Light
			tt := ui.NewTester(func(c *ui.Context) {
				paint := WallpaperBackgroundPainter(tc.url, tc.prefs, true)
				ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
				FrostSurface(ui.Box(c).Absolute().Left(10).Top(10).Width(100).Height(40), colors, false, ui.RGB(255, 255, 255), 12)
			}, 160, 80)
			tt.Frame()
			for _, op := range tt.SceneEffects() {
				if op.Blur > 0 {
					t.Fatalf("%s FrostSurface emitted backdrop blur OpEffect (want 0 blur effects): %+v", tc.name, tt.SceneEffects())
				}
			}
		})
	}
}

// TestFrostInsetWashesOnlyOverABackdrop: nested surfaces keep their own fill
// without a backdrop and switch to the hover wash over one.
func TestFrostInsetWashesOnlyOverABackdrop(t *testing.T) {
	colors := theme.Default().Light
	base := ui.RGB(200, 210, 220)
	if got := FrostInset(colors, false, base); got != base {
		t.Fatalf("FrostInset without a backdrop = %v, want %v", got, base)
	}
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	url := pngDataURL(t, color.RGBA{R: 200, G: 200, B: 200, A: 255}, 8, 8)
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	tt := ui.NewTester(func(c *ui.Context) {
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
	}, 40, 20)
	tt.Frame()
	if got := FrostInset(colors, false, base); got != Color(colors.Hover) {
		t.Fatalf("FrostInset over a backdrop = %v, want the hover wash %v", got, Color(colors.Hover))
	}
}

func TestMenuShadowAndElevationPaint(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(255, 255, 255)).Draw(func(p *ui.Painter, r ui.Rect) {
			MenuShadow(p, ui.Rect{X: 8, Y: 6, W: 20, H: 12}, 4)
		})
		panel := ui.Box(c).Absolute().Left(4).Top(2).Width(10).Height(6).Background(ui.RGB(255, 255, 255))
		MenuElevation(panel)
	}, 40, 24)
	tt.Frame()
	if got := tt.Image().RGBAAt(18, 22).R; got > 250 {
		t.Fatalf("menu shadow left the area below the panel untouched: %d", got)
	}
}

// TestMetallicSheenPaintsOnlyWhileHovered covers the metallic paint helper the
// custom-painted buttons use.
func TestMetallicSheenPaintsOnlyWhileHovered(t *testing.T) {
	render := func(hovered bool) []byte {
		t.Helper()
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, ui.RGB(40, 40, 200), 0)
				MetallicSheen(p, r, 6, hovered, false)
			})
		}, 80, 24)
		tt.Frame()
		return bytes.Clone(tt.Image().Pix)
	}
	plain, hovered := render(false), render(true)
	if bytes.Equal(plain, hovered) {
		t.Fatal("hovered button painted no metallic sheen")
	}
	var changed int
	for i := 0; i+3 < len(plain); i += 4 {
		if plain[i] != hovered[i] || plain[i+1] != hovered[i+1] || plain[i+2] != hovered[i+2] {
			changed++
		}
	}
	if changed < 100 {
		t.Fatalf("metallic sheen covered only %d pixels", changed)
	}
}

func TestFrostOfBlursMenuAndTerminal(t *testing.T) {
	for _, m := range []Material{MaterialMenu, MaterialTerminal} {
		if got := frostOf(m); got.cell != 18 || got.saturate != 1.5 {
			t.Fatalf("frostOf(%d) = %+v, want {cell:18 saturate:1.5}", m, got)
		}
	}
	for _, m := range []Material{MaterialCanvas, MaterialSidebar, MaterialPanel} {
		if got := frostOf(m); got.cell != 0 || got.saturate != 1 {
			t.Fatalf("frostOf(%d) = %+v, want {cell:0 saturate:1}", m, got)
		}
	}
}

// The glass theme's wallpaper decodes once on a media worker; resizing
// repaints the same texture, and surfaces sample its precomputed color map
// (dark left half, bright right half) instead of the wallpaper's pixels.
func TestWallpaperDecodesOnceAndSurfacesSampleItsColorMap(t *testing.T) {
	t.Cleanup(func() { ConfigureBackdrop("", wallpapers.Defaults()) })
	s := media.New(media.Config{Workers: -1})
	previous := wallpaperMedia
	wallpaperMedia = func() *media.Service { return s }
	settle := wallpaperSettle
	wallpaperSettle = nil
	t.Cleanup(func() { wallpaperMedia, wallpaperSettle = previous, settle })
	img := image.NewRGBA(image.Rect(0, 0, 80, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 80; x++ {
			col := color.RGBA{R: 20, G: 40, B: 60, A: 255}
			if x >= 40 {
				col = color.RGBA{R: 220, G: 80, B: 40, A: 255}
			}
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	prefs := wallpapers.Defaults()
	prefs.Effect = "none"
	prefs.Blur = 50
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		paint := WallpaperBackgroundPainter(url, prefs, c.Preferences().ReduceMotion)
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { paint(p, r) })
		ui.Box(c).Absolute().Left(20).Top(5).Width(40).Height(30).
			Draw(Glass(ui.RGB(67, 69, 74), MaterialMenu, 8))
	}, 80, 40)
	if s.Decodes() != 0 {
		t.Fatal("the painter decoded on the UI thread")
	}
	s.RunPending()
	tt.Frame()
	tt.SetSize(120, 60)
	tt.Frame()
	tt.SetSize(80, 40)
	tt.Frame()
	if s.Decodes() != 1 || s.Queued() != 0 {
		t.Fatalf("wallpaper decoded %d times", s.Decodes())
	}
	left, okL := SampleBackdrop(ui.Rect{X: 0, Y: 0, W: 30, H: 40})
	right, okR := SampleBackdrop(ui.Rect{X: 50, Y: 0, W: 30, H: 40})
	if !okL || !okR || left.R >= right.R {
		t.Fatalf("color map sampling: left=%v right=%v", left, right)
	}
}
