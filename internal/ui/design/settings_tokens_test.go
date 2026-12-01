package design

import "testing"

func TestSettingsTokensAreImmutableAndExact(t *testing.T) {
	if p := SettingsTypingPalette("ocean"); p != [3]string{"#7dd3fc", "#38bdf8", "#0284c7"} {
		t.Fatalf("SettingsTypingPalette(ocean) = %v", p)
	}
	if p := SettingsTypingPalette("unknown"); p != ([3]string{}) {
		t.Fatalf("SettingsTypingPalette(unknown) = %v", p)
	}

	beam, ok := SettingsBeamPalette("legacy")
	if !ok || len(beam) != 7 || beam[0] != "#ff3264" {
		t.Fatalf("SettingsBeamPalette(legacy) = %v, %v", beam, ok)
	}
	beam[0] = "#000000"
	beamAgain, _ := SettingsBeamPalette("legacy")
	if beamAgain[0] != "#ff3264" {
		t.Fatalf("SettingsBeamPalette leaked slice mutation: %v", beamAgain)
	}

	trail := SettingsPointerPreviewPalette("trail")
	if len(trail) != 3 || trail[0] != "#22d3ee" {
		t.Fatalf("SettingsPointerPreviewPalette(trail) = %v", trail)
	}
	splash := SettingsPointerPreviewPalette("splash")
	if len(splash) != 3 || splash[0] != "#60a5fa" {
		t.Fatalf("SettingsPointerPreviewPalette(splash) = %v", splash)
	}

	if SettingsRadiusSwatchBar != 3 || SettingsRadiusChip != 4 || SettingsRadiusCard != 12 || SettingsRadiusPanel != 20 {
		t.Fatalf("unexpected settings radius tokens: %v %v %v %v", SettingsRadiusSwatchBar, SettingsRadiusChip, SettingsRadiusCard, SettingsRadiusPanel)
	}
}
