package coss

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
)

func TestApplyFocusRingOuterShadowKeyboardOnly(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		setTheme(c, false)
		ui.Box(c).Fill().Background(design.For(c).Background).Padding(20).AlignItems(ui.Start).Children(func() {
			btn := ui.ButtonBase(c).Label("Trigger").Width(80).Height(32).Radius(design.RadiusMD).FocusRing(false)
			ApplyFocusRing(c, btn, FocusRingOptions{Radius: design.RadiusMD})
			btn.Children(func() {
				ui.Text(c, "Trigger").FontSize(design.TextSM.Size).TextColor(design.For(c).Foreground)
			})
		})
	}, 200, 80)

	unfocusedBounds, ok := tt.Find("Trigger")
	if !ok {
		t.Fatal("Trigger not found")
	}
	before := pixel(tt, 18, 36) // 2 DIPs left of the button

	// Pointer click should not leave a persistent focus-visible ring.
	if err := tt.Click("Trigger"); err != nil {
		t.Fatal(err)
	}
	tt.SetTime(time.Now().Add(time.Second))
	tt.Frame()
	if afterClick := pixel(tt, 18, 36); afterClick != before {
		t.Fatalf("pointer click drew unexpected outer ring: before=%v after=%v", before, afterClick)
	}

	// Keyboard Tab focus should draw the monochrome outer ring without shifting layout.
	tt2 := ui.NewTester(func(c *ui.Context) {
		setTheme(c, false)
		ui.Box(c).Fill().Background(design.For(c).Background).Padding(20).AlignItems(ui.Start).Children(func() {
			btn := ui.ButtonBase(c).Label("Trigger").Width(80).Height(32).Radius(design.RadiusMD).FocusRing(false)
			ApplyFocusRing(c, btn, FocusRingOptions{Radius: design.RadiusMD})
			btn.Children(func() {
				ui.Text(c, "Trigger").FontSize(design.TextSM.Size).TextColor(design.For(c).Foreground)
			})
		})
	}, 200, 80)
	beforeTab := pixel(tt2, 18, 36)
	tt2.Key(0, ui.KeyTab)
	tt2.SetTime(time.Now().Add(time.Second))
	tt2.Frame()
	afterTab := pixel(tt2, 18, 36)
	if beforeTab == afterTab {
		t.Fatalf("Tab focus drew no outer ring: %v", afterTab)
	}
	focusedBounds, ok := tt2.Find("Trigger")
	if !ok {
		t.Fatal("Trigger not found after focus")
	}
	if focusedBounds != unfocusedBounds {
		t.Fatalf("focus shifted layout: before=%+v after=%+v", unfocusedBounds, focusedBounds)
	}
}

func TestApplyFocusRingInsetUnclippedInScrollContainer(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		setTheme(c, false)
		ui.Box(c).Fill().Background(design.For(c).Background).Children(func() {
			ui.Column(c).FillWidth().Clip().Children(func() {
				row := ui.ButtonBase(c).Label("Row").FillWidth().Height(36).Radius(design.RadiusMD).FocusRing(false)
				ApplyFocusRing(c, row, FocusRingOptions{Radius: design.RadiusMD, Inset: true})
				row.Children(func() {
					ui.Text(c, "Row").FontSize(design.TextSM.Size).TextColor(design.For(c).Foreground)
				})
			})
		})
	}, 200, 80)

	// Sample inside the left edge (x=1, y=18), where the 2 DIP inset stroke lands.
	before := pixel(tt, 1, 18)
	tt.Key(0, ui.KeyTab)
	tt.SetTime(time.Now().Add(time.Second))
	tt.Frame()
	after := pixel(tt, 1, 18)
	if before == after {
		t.Fatalf("Tab focus drew no inset ring inside clipped container: %v", after)
	}
}

func TestFocusRingContrastMeetsWCAG1411(t *testing.T) {
	t.Cleanup(func() { design.SetGlass(false, nil) })
	blendOver := func(fg, bg ui.Color) ui.Color {
		a := float64(fg.A) / 255.0
		return ui.Color{
			R: uint8(float64(fg.R)*a + float64(bg.R)*(1-a) + 0.5),
			G: uint8(float64(fg.G)*a + float64(bg.G)*(1-a) + 0.5),
			B: uint8(float64(fg.B)*a + float64(bg.B)*(1-a) + 0.5),
			A: 255,
		}
	}
	for _, scheme := range []design.Scheme{design.Light, design.Dark} {
		for _, glassMode := range []bool{false, true} {
			name := fmt.Sprintf("scheme=%d/glass=%v", scheme, glassMode)
			t.Run(name, func(t *testing.T) {
				if glassMode {
					design.SetGlass(true, func(_ design.Scheme, p *design.Palette) {
						p.Card = p.Card.Alpha(0.80)
						p.Popover = p.Popover.Alpha(0.70)
					})
				} else {
					design.SetGlass(false, nil)
				}
				tok := design.Resolve(scheme, ui.RGB(65, 118, 230), ui.Color{})
				ring := design.FocusRing(scheme)
				if tok.Ring != ring {
					t.Fatalf("tok.Ring=%v want design.FocusRing=%v", tok.Ring, ring)
				}
				backdrop := design.Base(scheme).Background
				surfaces := map[string]ui.Color{
					"background": blendOver(tok.Background, backdrop),
					"card":       blendOver(tok.Card, backdrop),
					"popover":    blendOver(tok.Popover, backdrop),
					"accent":     blendOver(tok.Accent, backdrop),
				}
				for surfaceName, surfaceColor := range surfaces {
					ratio := design.Contrast(ring, surfaceColor)
					if ratio < 3.0 {
						t.Errorf("%s surface contrast ratio %.2f < 3.0 (ring=%v surface=%v)", surfaceName, ratio, ring, surfaceColor)
					}
				}
			})
		}
	}
}
