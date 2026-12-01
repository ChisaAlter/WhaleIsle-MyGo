package design

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestChromeTailTokensExactValues(t *testing.T) {
	if got, want := GlassLightScrim, ui.RGBA(18, 22, 30, 0.12); got != want {
		t.Fatalf("GlassLightScrim = %+v, want %+v", got, want)
	}
	if got, want := DarkGlassDialogBase, ui.RGB(30, 32, 38); got != want {
		t.Fatalf("DarkGlassDialogBase = %+v, want %+v", got, want)
	}
	if got, want := DarkGlassPopoverBase, ui.RGB(32, 34, 40); got != want {
		t.Fatalf("DarkGlassPopoverBase = %+v, want %+v", got, want)
	}
	if got, want := ContrastDarkInk, ui.RGB(15, 17, 21); got != want {
		t.Fatalf("ContrastDarkInk = %+v, want %+v", got, want)
	}
	if got, want := WithAlpha(ui.RGBA(10, 20, 30, 0.2), 0.5), ui.RGBA(10, 20, 30, 0.5); got != want {
		t.Fatalf("WithAlpha = %+v, want %+v", got, want)
	}
	if got, want := OpaqueRGB(12, 34, 56), ui.RGB(12, 34, 56); got != want {
		t.Fatalf("OpaqueRGB = %+v, want %+v", got, want)
	}
	if got, want := ParseHexColor("#4176e6"), ui.Hex("#4176e6"); got != want {
		t.Fatalf("ParseHexColor = %+v, want %+v", got, want)
	}
	if len(ANSIBasicPalette) != 16 || ANSIBasicPalette[15] != ui.RGB(255, 255, 255) {
		t.Fatalf("unexpected ANSIBasicPalette: %+v", ANSIBasicPalette)
	}
	day := BootSceneColors(false)
	night := BootSceneColors(true)
	if day.Ink != ui.RGB(24, 42, 54) || night.Ink != ui.RGB(234, 240, 244) {
		t.Fatalf("boot scene palettes drifted: day=%+v night=%+v", day.Ink, night.Ink)
	}
	if len(day.Stops) != 6 || len(night.Stops) != 6 {
		t.Fatalf("boot scene stops count changed: day=%d night=%d", len(day.Stops), len(night.Stops))
	}
	if light, dark := AmbientGradientDefaultHex(false), AmbientGradientDefaultHex(true); light[0] != "#edf3fe" || dark[0] != "#283142" {
		t.Fatalf("ambient gradient defaults drifted: light=%v dark=%v", light, dark)
	}
}
