package theme

import "testing"

func TestDerivePaletteAccentDeterministicAcross100Runs(t *testing.T) {
	seed := Seed{
		Background: "#ffffff",
		Foreground: "#0d0d0d",
		Accent:     "#112233",
		Overrides: map[string]string{
			"--dsw-alias-brand-primary":          "#123456",
			"--dsw-alias-state-business-primary": "#abcdef",
		},
	}
	for i := range 100 {
		got := derivePalette(deepseekLight, seed)
		if got.Accent != "#abcdef" {
			t.Fatalf("run %d: derivePalette Accent = %q, want %q", i, got.Accent, "#abcdef")
		}
	}

	brandOnly := Seed{
		Background: "#ffffff",
		Foreground: "#0d0d0d",
		Accent:     "#112233",
		Overrides: map[string]string{
			"--dsw-alias-brand-primary": "#123456",
		},
	}
	if got := derivePalette(deepseekLight, brandOnly); got.Accent != "#123456" {
		t.Fatalf("brand-only Accent = %q, want %q", got.Accent, "#123456")
	}
}

func TestDerivePaletteDangerHoverAndActiveInkHelpers(t *testing.T) {
	original := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(original) })

	for _, familyID := range []string{"claude", "codex"} {
		fam := Defaults().Family(familyID)
		light := palette(fam.Light, false)
		dark := palette(fam.Dark, true)
		if light.DangerHover == deepseekLight.DangerHover {
			t.Fatalf("%s light DangerHover stayed at DeepSeek default %q", familyID, light.DangerHover)
		}
		if dark.DangerHover == deepseekDark.DangerHover {
			t.Fatalf("%s dark DangerHover stayed at DeepSeek default %q", familyID, dark.DangerHover)
		}
		if light.DangerHover == light.Danger {
			t.Fatalf("%s light DangerHover %q did not shift from Danger %q", familyID, light.DangerHover, light.Danger)
		}
		if dark.DangerHover == dark.Danger {
			t.Fatalf("%s dark DangerHover %q did not shift from Danger %q", familyID, dark.DangerHover, dark.Danger)
		}
	}

	explicit := Seed{
		Background: "#ffffff",
		Foreground: "#0d0d0d",
		Accent:     "#2563eb",
		Overrides: map[string]string{
			"--dsw-alias-state-error-primary": "#cf222e",
			"--dsw-alias-state-error-hover":   "#991111",
		},
	}
	if got := derivePalette(deepseekLight, explicit); got.DangerHover != "#991111" {
		t.Fatalf("explicit error hover override = %q, want %q", got.DangerHover, "#991111")
	}

	p := Defaults()
	p.Light = "claude"
	p.Dark = "codex"
	SetPreferences(p)

	wantLight := palette(CurrentPreferences().Family("claude").Light, false)
	wantDark := palette(CurrentPreferences().Family("codex").Dark, true)
	if got := PrimaryInk(false); got != wantLight.FG {
		t.Fatalf("PrimaryInk(false) = %q, want %q", got, wantLight.FG)
	}
	if got := SecondaryInk(false); got != wantLight.Secondary {
		t.Fatalf("SecondaryInk(false) = %q, want %q", got, wantLight.Secondary)
	}
	if got := PrimaryInk(true); got != wantDark.FG {
		t.Fatalf("PrimaryInk(true) = %q, want %q", got, wantDark.FG)
	}
	if got := SecondaryInk(true); got != wantDark.Secondary {
		t.Fatalf("SecondaryInk(true) = %q, want %q", got, wantDark.Secondary)
	}
}
