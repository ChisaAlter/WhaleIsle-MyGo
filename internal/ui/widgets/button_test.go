package widgets

import (
	"image"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/theme"
)

func testButtonTester(t *testing.T, colors theme.Colors, spec ButtonSpec) *ui.Tester {
	t.Helper()
	label := "Save"
	return ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Padding(8).AlignItems(ui.Start).Children(func() {
			Button(c, colors, label, spec)
		})
	}, 240, 80)
}

// The harness button is 36 DIP tall with 14px text at md and 28 DIP with 12px
// at sm (ui-primitives Button.module.css), not MyGo's compact theme face.
func TestButtonUsesHarnessMetrics(t *testing.T) {
	colors := theme.Resolve(theme.IDDeepseekLight).Light
	md := testButtonTester(t, colors, ButtonSpec{Variant: ButtonPrimary})
	rect, ok := md.Find("Save")
	if !ok {
		t.Fatal("md button missing")
	}
	if rect.H != 36 {
		t.Fatalf("md height = %v, want 36", rect.H)
	}
	sm := testButtonTester(t, colors, ButtonSpec{Variant: ButtonOutline, Size: ButtonSmall})
	rect, ok = sm.Find("Save")
	if !ok {
		t.Fatal("sm button missing")
	}
	if rect.H != 28 {
		t.Fatalf("sm height = %v, want 28", rect.H)
	}
}

// The primary face is the monochrome brand fill, not the blue info fill; the
// rounded corner leaves the page background visible.
func TestPrimaryButtonIsTheBrandMonochromeFill(t *testing.T) {
	colors := theme.Resolve(theme.IDDeepseekLight).Light
	tt := testButtonTester(t, colors, ButtonSpec{Variant: ButtonPrimary})
	rect, ok := tt.Find("Save")
	if !ok {
		t.Fatal("button missing")
	}
	img := tt.Image()
	fill := at(img, int(rect.X+rect.W/2), int(rect.Y+6))
	if want := rgb(theme.Color(colors.BrandPrimary)); !near(fill, want, 3) {
		t.Fatalf("primary fill = %v, want %v", fill, want)
	}
	if info := rgb(theme.Color(colors.ButtonInfoFill)); near(fill, info, 6) {
		t.Fatalf("primary button still uses the info blue: %v", fill)
	}
	corner := at(img, int(rect.X), int(rect.Y))
	if near(corner, fill, 6) {
		t.Fatalf("corner = %v, want the page behind the 12 DIP radius", corner)
	}
}

func TestDisabledButtonDimsToFortyPercent(t *testing.T) {
	colors := theme.Resolve(theme.IDDeepseekLight).Light
	tt := testButtonTester(t, colors, ButtonSpec{Variant: ButtonPrimary, Disabled: true})
	rect, ok := tt.Find("Save")
	if !ok {
		t.Fatal("button missing")
	}
	got := at(tt.Image(), int(rect.X+rect.W/2), int(rect.Y+6))
	full := rgb(theme.Color(colors.BrandPrimary))
	if near(got, full, 2) {
		t.Fatalf("disabled face is not dimmed: %v", got)
	}
	// 0.4 of near-black over white lands well above the full fill.
	if got.R < 100 {
		t.Fatalf("disabled face too dark: %v", got)
	}
}

// A ghost button paints nothing of its own: its face is the page.
func TestGhostButtonHasNoFace(t *testing.T) {
	colors := theme.Resolve(theme.IDDeepseekLight).Light
	tt := testButtonTester(t, colors, ButtonSpec{Variant: ButtonGhost})
	rect, ok := tt.Find("Save")
	if !ok {
		t.Fatal("button missing")
	}
	got := at(tt.Image(), int(rect.X+2), int(rect.Y+rect.H/2))
	want := rgb(theme.Color(colors.BG))
	if !near(got, want, 2) {
		t.Fatalf("ghost face = %v, want the page %v", got, want)
	}
}

// Nothing outside the label paints for a ghost button: no frame, no fill.
func TestGhostButtonDrawsOnlyItsLabel(t *testing.T) {
	colors := theme.Resolve(theme.IDDeepseekLight).Light
	tt := testButtonTester(t, colors, ButtonSpec{Variant: ButtonGhost})
	rect, ok := tt.Find("Save")
	if !ok {
		t.Fatal("button missing")
	}
	img := tt.Image()
	page := rgb(theme.Color(colors.BG))
	for x := int(rect.X); x <= int(rect.X+rect.W); x++ {
		for _, y := range []int{int(rect.Y), int(rect.Y + rect.H - 1), int(rect.Y + rect.H/2)} {
			if got := at(img, x, y); !near(got, page, 2) {
				// The label glyphs sit inside the rect; edges must stay page.
				if x == int(rect.X) || x == int(rect.X+rect.W) || y == int(rect.Y) || y == int(rect.Y+rect.H-1) {
					t.Fatalf("ghost edge %d,%d = %v, want page %v", x, y, got, page)
				}
			}
		}
	}
}

// The corner follows the family's radius tokens: --dsw-radius-md is 12 under
// the default family and 8 under the official one (builtin_official.go).
func TestButtonRadiusFollowsFamily(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	radiusAt := func(p theme.Preferences) float32 {
		theme.SetPreferences(p)
		var radius float32
		ui.NewTester(func(c *ui.Context) {
			radius = buttonRadius(c, ButtonMedium)
			ui.Box(c)
		}, 10, 10)
		return radius
	}
	if got := radiusAt(theme.Defaults()); got != theme.DefaultRadii.MD {
		t.Fatalf("default button radius %v, want %v", got, theme.DefaultRadii.MD)
	}
	p := theme.Defaults()
	p.Light, p.Dark = "codex", "codex"
	if got := radiusAt(p); got != 8 {
		t.Fatalf("official-family button radius %v, want 8", got)
	}
}

func TestButtonPressDisplacementAndBusyFeedbackMarquee(t *testing.T) {
	colors := theme.Resolve(theme.IDDeepseekLight).Light
	busy := false
	feedback := ""
	start := time.Unix(1000, 0)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Padding(8).AlignItems(ui.Start).Children(func() {
			Button(c, colors, "Save", ButtonSpec{
				Variant:  ButtonPrimary,
				Busy:     busy,
				Feedback: feedback,
			})
		})
	}, 240, 80)
	tt.SetTime(start)
	rest, ok := tt.Find("Save")
	if !ok {
		t.Fatal("resting button missing")
	}

	// Press applies 100ms displacement feedback.
	tt.Press(rest.X+rest.W/2, rest.Y+rest.H/2)
	tt.SetTime(start.Add(100 * time.Millisecond))
	pressedRect, _ := tt.Find("Save")
	if pressedRect.Y <= rest.Y {
		t.Fatalf("pressed button did not displace downward: rest=%+v pressed=%+v", rest, pressedRect)
	}
	tt.Release(rest.X+rest.W/2, rest.Y+rest.H/2)
	tt.SetTime(start.Add(220 * time.Millisecond))
	releasedRect, _ := tt.Find("Save")
	if math.Abs(float64(releasedRect.Y-rest.Y)) > 0.1 {
		t.Fatalf("released button did not return to rest Y: rest=%+v released=%+v", rest, releasedRect)
	}

	// Long busy feedback keeps the button width constant and scrolls horizontally (>=3.6s period).
	busy = true
	feedback = "Syncing now..."
	tt.SetTime(start.Add(300 * time.Millisecond))
	busyRect, _ := tt.Find("Save")
	if math.Abs(float64(busyRect.W-rest.W)) > 0.5 {
		t.Fatalf("busy overflow resized button width: rest=%v busy=%v", rest.W, busyRect.W)
	}
	if _, ok := tt.Find(feedback); !ok {
		t.Fatal("feedback marquee text missing")
	}
	imgStart := tt.Image()
	snapPixels := func() []uint8 {
		img := imgStart
		out := make([]uint8, 0, int(busyRect.W)*int(busyRect.H)*4)
		for y := int(busyRect.Y); y < int(busyRect.Y+busyRect.H); y++ {
			for x := int(busyRect.X); x < int(busyRect.X+busyRect.W); x++ {
				px := at(img, x, y)
				out = append(out, px.R, px.G, px.B, px.A)
			}
		}
		return out
	}
	beforePx := snapPixels()
	// Advance to ~45% of period (~2.5s) where overflow has translated left inside clip box.
	tt.SetTime(start.Add(300*time.Millisecond + 2500*time.Millisecond))
	imgStart = tt.Image()
	afterPx := snapPixels()
	diffs := 0
	for i := range beforePx {
		if beforePx[i] != afterPx[i] {
			diffs++
		}
	}
	if diffs == 0 {
		t.Fatalf("overflow marquee pixels did not translate inside button rect %+v", busyRect)
	}
}

func peakContrastInRect(img *image.RGBA, rect ui.Rect, fill ui.Color) (ui.Color, float64) {
	bestColor := fill
	bestRatio := 1.0
	x0 := int(rect.X) + 6
	x1 := int(rect.X+rect.W) - 6
	y0 := int(rect.Y) + 4
	y1 := int(rect.Y+rect.H) - 4
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := at(img, x, y)
			c := ui.Color{R: px.R, G: px.G, B: px.B, A: px.A}
			if r := ContrastRatio(c, fill); r > bestRatio {
				bestRatio = r
				bestColor = c
			}
		}
	}
	return bestColor, bestRatio
}

func TestFilledButtonAdaptiveContrastAcrossClaudeAndExtremeCustomThemes(t *testing.T) {
	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })

	contrast := 48.0
	extremeGoldIndigo := theme.Family{
		ID:   "custom-extreme-gold-indigo",
		Name: "Extreme Gold Indigo",
		Light: theme.Seed{
			Background: "#f2f7fa",
			Foreground: "#10202b",
			Accent:     "#f5c518",
			Contrast:   &contrast,
		},
		Dark: theme.Seed{
			Background: "#0d161d",
			Foreground: "#e6f2fa",
			Accent:     "#312e81",
			Contrast:   &contrast,
		},
	}
	extremeSkyCrimson := theme.Family{
		ID:   "custom-extreme-sky-crimson",
		Name: "Extreme Sky Crimson",
		Light: theme.Seed{
			Background: "#f2f7fa",
			Foreground: "#10202b",
			Accent:     "#38bdf8",
			Contrast:   &contrast,
		},
		Dark: theme.Seed{
			Background: "#0d161d",
			Foreground: "#e6f2fa",
			Accent:     "#991b1b",
			Contrast:   &contrast,
		},
	}

	palettes := []struct {
		name               string
		familyID           string
		dark               bool
		preserveBrandFGAll bool
	}{
		{"claudeLight", "claude", false, true},
		{"extremeGoldLight", extremeGoldIndigo.ID, false, false},
		{"extremeIndigoDark", extremeGoldIndigo.ID, true, false},
		{"extremeSkyLight", extremeSkyCrimson.ID, false, false},
		{"extremeCrimsonDark", extremeSkyCrimson.ID, true, false},
	}
	variants := []struct {
		name    string
		variant ButtonVariant
		fills   func(theme.Colors) (ui.Color, ui.Color)
	}{
		{"Primary", ButtonPrimary, func(c theme.Colors) (ui.Color, ui.Color) {
			return theme.Color(c.BrandPrimary), theme.Color(c.BrandPrimaryHover)
		}},
		{"Danger", ButtonDanger, func(c theme.Colors) (ui.Color, ui.Color) {
			return theme.Color(c.Danger), theme.Color(c.DangerHover)
		}},
		{"Info", ButtonInfo, func(c theme.Colors) (ui.Color, ui.Color) {
			return theme.Color(c.ButtonInfoFill), theme.Color(c.ButtonInfoHover)
		}},
	}

	for _, p := range palettes {
		prefs := theme.Defaults()
		prefs.Custom = []theme.Family{extremeGoldIndigo, extremeSkyCrimson}
		prefs.Light = p.familyID
		prefs.Dark = p.familyID
		theme.SetPreferences(prefs)
		colors := theme.ResolveWithSystem(theme.IDSystem, p.dark).Active(p.dark)

		for _, v := range variants {
			t.Run(p.name+"/"+v.name, func(t *testing.T) {
				baseFill, hoverFill := v.fills(colors)
				if p.preserveBrandFGAll {
					wantFG := theme.Color(colors.ButtonFG)
					if got := FilledButtonInk(wantFG, baseFill, hoverFill, baseFill); got != wantFG {
						t.Fatalf("resting FilledButtonInk = %v, want preserved brand ButtonFG %v", got, wantFG)
					}
					if got := FilledButtonInk(wantFG, baseFill, hoverFill, hoverFill); got != wantFG {
						t.Fatalf("hover FilledButtonInk = %v, want preserved brand ButtonFG %v", got, wantFG)
					}
				}

				start := time.Unix(2000, 0)
				tt := ui.NewTester(func(c *ui.Context) {
					ui.Row(c).Fill().Padding(8).AlignItems(ui.Start).Children(func() {
						Button(c, colors, "MMMMMM", ButtonSpec{Variant: v.variant})
					})
				}, 240, 80)
				if p.dark {
					tt.SetDark(true)
				}
				tt.SetTime(start)
				rect, ok := tt.Find("MMMMMM")
				if !ok {
					t.Fatal("button missing")
				}

				restImg := tt.Image()
				restFillPx := at(restImg, int(rect.X+rect.W/2), int(rect.Y+4))
				restFill := ui.Color{R: restFillPx.R, G: restFillPx.G, B: restFillPx.B, A: restFillPx.A}
				if !near(restFillPx, rgb(baseFill), 3) {
					t.Fatalf("resting fill = %v, want %v", restFillPx, rgb(baseFill))
				}
				if ink, ratio := peakContrastInRect(restImg, rect, restFill); ratio < TextContrast {
					t.Fatalf("resting rendered text contrast = %.2f (ink %v on fill %v), want >= %.1f", ratio, ink, restFill, TextContrast)
				}

				tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
				tt.SetTime(start.Add(500 * time.Millisecond))
				hoverImg := tt.Image()
				hoverFillPx := at(hoverImg, int(rect.X+rect.W/2), int(rect.Y+4))
				hoverFillActual := ui.Color{R: hoverFillPx.R, G: hoverFillPx.G, B: hoverFillPx.B, A: hoverFillPx.A}
				if !near(hoverFillPx, rgb(hoverFill), 3) {
					t.Fatalf("hover fill = %v, want %v", hoverFillPx, rgb(hoverFill))
				}
				if ink, ratio := peakContrastInRect(hoverImg, rect, hoverFillActual); ratio < TextContrast {
					t.Fatalf("hover rendered text contrast = %.2f (ink %v on fill %v), want >= %.1f", ratio, ink, hoverFillActual, TextContrast)
				}
			})
		}
	}
}

func TestButtonExplicitInkOverrideIsRespected(t *testing.T) {
	colors := theme.Resolve(theme.IDDeepseekLight).Light
	// Deliberately choose a low-contrast custom ink (~2.1:1 on #0f1115) so any
	// accidental fallback to white/dark ink would be immediately detected.
	customInk := ui.Hex("#474d59")
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Padding(8).AlignItems(ui.Start).Children(func() {
			Button(c, colors, "MMMMMM", ButtonSpec{
				Variant: ButtonPrimary,
				Ink:     &customInk,
			})
		})
	}, 240, 80)
	rect, ok := tt.Find("MMMMMM")
	if !ok {
		t.Fatal("button missing")
	}
	img := tt.Image()
	fillPx := at(img, int(rect.X+rect.W/2), int(rect.Y+4))
	fill := ui.Color{R: fillPx.R, G: fillPx.G, B: fillPx.B, A: fillPx.A}
	ink, _ := peakContrastInRect(img, rect, fill)
	if !near(rgb(ink), rgb(customInk), 6) {
		t.Fatalf("explicit Ink was overridden: peak rendered ink = %v, want near %v", ink, customInk)
	}
}
