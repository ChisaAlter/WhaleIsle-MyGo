package theme

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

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

func TestNonOverrideBuiltinAndCustomPaletteDerivation(t *testing.T) {
	contrast := 50.0
	custom := Family{
		ID:   "custom-terracotta",
		Name: "Terracotta",
		Light: Seed{
			Background: "#fbf4ef",
			Foreground: "#241612",
			Accent:     "#b84a27",
			Contrast:   &contrast,
		},
		Dark: Seed{
			Background: "#19110e",
			Foreground: "#f8ede6",
			Accent:     "#eb8c6b",
			Contrast:   &contrast,
		},
	}

	families := []Family{custom}
	for _, id := range []string{"midnight", "celadon", "violet", "amber", "paper", "contrast"} {
		families = append(families, Defaults().Family(id))
	}

	for _, fam := range families {
		for _, mode := range []struct {
			name string
			dark bool
			seed Seed
			base Colors
		}{
			{"Light", false, fam.Light, deepseekLight},
			{"Dark", true, fam.Dark, deepseekDark},
		} {
			t.Run(fam.ID+mode.name, func(t *testing.T) {
				got := palette(mode.seed, mode.dark)

				if got.Muted == mode.base.Muted {
					t.Errorf("Muted stayed at deepseek default %q", got.Muted)
				}
				if got.Caption == mode.base.Caption {
					t.Errorf("Caption stayed at deepseek default %q", got.Caption)
				}
				if got.CodeBlock == mode.base.CodeBlock {
					t.Errorf("CodeBlock stayed at deepseek default %q", got.CodeBlock)
				}
				if got.BorderL3 == mode.base.BorderL3 {
					t.Errorf("BorderL3 stayed at deepseek default %q", got.BorderL3)
				}
				if hover := Color(got.Hover); hover.A == 0 || hover.A >= 255 {
					t.Errorf("Hover %q must be translucent, got A=%d", got.Hover, hover.A)
				}
				if pressed := Color(got.Pressed); pressed.A == 0 || pressed.A >= 255 {
					t.Errorf("Pressed %q must be translucent, got A=%d", got.Pressed, pressed.A)
				}
				if borderL3 := Color(got.BorderL3); borderL3.A == 0 || borderL3.A >= 255 {
					t.Errorf("BorderL3 %q must be translucent, got A=%d", got.BorderL3, borderL3.A)
				}
				if !mode.dark {
					if got.TriggerBG != got.CodeBlock || got.TriggerHover != got.Hover {
						t.Errorf("light trigger mismatch: bg=%q hover=%q want %q/%q", got.TriggerBG, got.TriggerHover, got.CodeBlock, got.Hover)
					}
				} else {
					if got.TriggerBG != got.Hover || got.TriggerHover != got.Pressed {
						t.Errorf("dark trigger mismatch: bg=%q hover=%q want %q/%q", got.TriggerBG, got.TriggerHover, got.Hover, got.Pressed)
					}
				}
				for _, surface := range []string{got.BG, got.Field, got.Sidebar} {
					if r := familyContrast(got.Muted, surface); r < 4.5 {
						t.Errorf("Muted %q on %q contrast = %.2f, want >= 4.5", got.Muted, surface, r)
					}
					if r := familyContrast(got.Caption, surface); r < 4.5 {
						t.Errorf("Caption %q on %q contrast = %.2f, want >= 4.5", got.Caption, surface, r)
					}
				}
			})
		}
	}
}

func TestContextColorsPrefersShownColorsAndFallsBackToSelectedMode(t *testing.T) {
	original := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(original) })

	p := Defaults()
	p.Light = "celadon"
	p.Dark = "amber"
	SetPreferences(p)

	wantLight := palette(CurrentPreferences().Family("celadon").Light, false)
	wantDark := palette(CurrentPreferences().Family("amber").Dark, true)

	if got := ContextColors(nil); got != wantLight {
		t.Fatalf("ContextColors(nil) = %+v, want light %+v", got, wantLight)
	}

	var gotLight, gotDark, gotPrimed Colors
	ui.NewTester(func(c *ui.Context) {
		th := *c.Theme()
		th.Dark = false
		c.SetTheme(&th)
		gotLight = ContextColors(c)

		th.Dark = true
		c.SetTheme(&th)
		gotDark = ContextColors(c)

		BeginRevealFrame(c, wantLight)
		gotPrimed = ContextColors(c)
	}, 100, 100)

	if gotLight != wantLight {
		t.Fatalf("unprimed light ContextColors = %q, want %q", gotLight.BG, wantLight.BG)
	}
	if gotDark != wantDark {
		t.Fatalf("unprimed dark ContextColors = %q, want %q", gotDark.BG, wantDark.BG)
	}
	if gotPrimed != wantLight {
		t.Fatalf("primed ContextColors = %q, want shown %q", gotPrimed.BG, wantLight.BG)
	}
}
