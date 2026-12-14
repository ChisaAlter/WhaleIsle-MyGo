package theme_test

import (
	"testing"

	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

func builtinPalettes(t *testing.T) []struct {
	name   string
	colors theme.Colors
} {
	t.Helper()
	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })

	var out []struct {
		name   string
		colors theme.Colors
	}
	for _, familyID := range []string{"deepseek", "codex", "claude"} {
		prefs := theme.Defaults()
		prefs.Light = familyID
		prefs.Dark = familyID
		theme.SetPreferences(prefs)
		for _, mode := range []struct {
			suffix string
			dark   bool
		}{
			{"Light", false},
			{"Dark", true},
		} {
			resolved := theme.ResolveWithSystem(theme.IDSystem, mode.dark)
			out = append(out, struct {
				name   string
				colors theme.Colors
			}{
				name:   familyID + mode.suffix,
				colors: resolved.Active(mode.dark),
			})
		}
	}
	return out
}

func TestBuiltinPalettesMeetWCAGContrast(t *testing.T) {
	for _, palette := range builtinPalettes(t) {
		t.Run(palette.name, func(t *testing.T) {
			c := palette.colors
			surfaces := []struct {
				name string
				raw  string
			}{
				{"BG", c.BG},
				{"Field", c.Field},
				{"Sidebar", c.Sidebar},
			}
			foregrounds := []struct {
				name string
				raw  string
			}{
				{"FG", c.FG},
				{"Secondary", c.Secondary},
				{"Muted", c.Muted},
				{"Caption", c.Caption},
				{"Accent", c.Accent},
				{"Danger", c.Danger},
			}
			for _, fg := range foregrounds {
				fgColor := theme.Color(fg.raw)
				for _, bg := range surfaces {
					bgColor := theme.Color(bg.raw)
					ratio := widgets.ContrastRatio(fgColor.Over(bgColor), bgColor)
					if ratio < widgets.TextContrast {
						t.Errorf("%s/%s (%s on %s): contrast %.2f, want >= %.1f", fg.name, bg.name, fg.raw, bg.raw, ratio, widgets.TextContrast)
					}
				}
			}

			buttonFG := theme.Color(c.ButtonFG)
			for _, fill := range []struct {
				name string
				raw  string
			}{
				{"Accent", c.Accent},
				{"BrandPrimary", c.BrandPrimary},
				{"BrandPrimaryHover", c.BrandPrimaryHover},
				{"Danger", c.Danger},
				{"DangerHover", c.DangerHover},
				{"ButtonInfoFill", c.ButtonInfoFill},
				{"ButtonInfoHover", c.ButtonInfoHover},
			} {
				fillColor := theme.Color(fill.raw)
				ratio := widgets.ContrastRatio(buttonFG.Over(fillColor), fillColor)
				if ratio < widgets.TextContrast {
					t.Errorf("ButtonFG/%s (%s on %s): contrast %.2f, want >= %.1f", fill.name, c.ButtonFG, fill.raw, ratio, widgets.TextContrast)
				}
			}

			for _, control := range []struct {
				name string
				raw  string
			}{
				{"Accent", c.Accent},
				{"Danger", c.Danger},
			} {
				ctrlColor := theme.Color(control.raw)
				for _, bg := range surfaces {
					bgColor := theme.Color(bg.raw)
					ratio := widgets.ContrastRatio(ctrlColor.Over(bgColor), bgColor)
					if ratio < widgets.ControlContrast {
						t.Errorf("control %s/%s (%s on %s): contrast %.2f, want >= %.1f", control.name, bg.name, control.raw, bg.raw, ratio, widgets.ControlContrast)
					}
				}
			}
		})
	}
}

func TestDerivedBuiltinAndCustomPalettesMeetWCAGContrast(t *testing.T) {
	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })

	contrast := 48.0
	custom := theme.Family{
		ID:   "custom-ocean",
		Name: "Ocean",
		Light: theme.Seed{
			Background: "#f2f7fa",
			Foreground: "#10202b",
			Accent:     "#1d5fa7",
			Contrast:   &contrast,
		},
		Dark: theme.Seed{
			Background: "#0d161d",
			Foreground: "#e6f2fa",
			Accent:     "#6db3f2",
			Contrast:   &contrast,
		},
	}

	familyIDs := []string{"midnight", "celadon", "violet", "amber", "paper", "contrast", custom.ID}
	for _, familyID := range familyIDs {
		prefs := theme.Defaults()
		prefs.Custom = []theme.Family{custom}
		prefs.Light = familyID
		prefs.Dark = familyID
		theme.SetPreferences(prefs)

		for _, mode := range []struct {
			suffix string
			dark   bool
		}{
			{"Light", false},
			{"Dark", true},
		} {
			t.Run(familyID+mode.suffix, func(t *testing.T) {
				c := theme.ResolveWithSystem(theme.IDSystem, mode.dark).Active(mode.dark)

				for _, fg := range []struct {
					name string
					raw  string
				}{
					{"FG", c.FG},
					{"Secondary", c.Secondary},
					{"Muted", c.Muted},
					{"Caption", c.Caption},
				} {
					fgColor := theme.Color(fg.raw)
					for _, bg := range []struct {
						name string
						raw  string
					}{
						{"BG", c.BG},
						{"Field", c.Field},
					} {
						bgColor := theme.Color(bg.raw)
						if ratio := widgets.ContrastRatio(fgColor.Over(bgColor), bgColor); ratio < widgets.TextContrast {
							t.Errorf("%s/%s (%s on %s): contrast %.2f, want >= %.1f", fg.name, bg.name, fg.raw, bg.raw, ratio, widgets.TextContrast)
						}
					}
				}

				sidebarColor := theme.Color(c.Sidebar)
				for _, fg := range []struct {
					name string
					raw  string
				}{
					{"FG", c.FG},
					{"Muted", c.Muted},
					{"Caption", c.Caption},
				} {
					fgColor := theme.Color(fg.raw)
					if ratio := widgets.ContrastRatio(fgColor.Over(sidebarColor), sidebarColor); ratio < widgets.TextContrast {
						t.Errorf("%s/Sidebar (%s on %s): contrast %.2f, want >= %.1f", fg.name, fg.raw, c.Sidebar, ratio, widgets.TextContrast)
					}
				}

				buttonFG := theme.Color(c.ButtonFG)
				for _, fill := range []struct {
					name string
					raw  string
				}{
					{"Accent", c.Accent},
					{"BrandPrimary", c.BrandPrimary},
					{"BrandPrimaryHover", c.BrandPrimaryHover},
					{"Danger", c.Danger},
					{"DangerHover", c.DangerHover},
					{"ButtonInfoFill", c.ButtonInfoFill},
					{"ButtonInfoHover", c.ButtonInfoHover},
				} {
					fillColor := theme.Color(fill.raw)
					if ratio := widgets.ContrastRatio(buttonFG.Over(fillColor), fillColor); ratio < widgets.TextContrast {
						t.Errorf("ButtonFG/%s (%s on %s): contrast %.2f, want >= %.1f", fill.name, c.ButtonFG, fill.raw, ratio, widgets.TextContrast)
					}
				}

				for _, control := range []struct {
					name string
					raw  string
				}{
					{"Accent", c.Accent},
					{"Danger", c.Danger},
				} {
					ctrlColor := theme.Color(control.raw)
					for _, bg := range []struct {
						name string
						raw  string
					}{
						{"BG", c.BG},
						{"Field", c.Field},
					} {
						bgColor := theme.Color(bg.raw)
						if ratio := widgets.ContrastRatio(ctrlColor.Over(bgColor), bgColor); ratio < widgets.ControlContrast {
							t.Errorf("control %s/%s (%s on %s): contrast %.2f, want >= %.1f", control.name, bg.name, control.raw, bg.raw, ratio, widgets.ControlContrast)
						}
					}
				}

				badgeBG, badgeFG := theme.HeroBadgeColors(theme.IDSystem, mode.dark)
				bgColor := theme.Color(badgeBG).Over(theme.Color(c.BG))
				fgColor := theme.Color(badgeFG).Over(bgColor)
				if ratio := widgets.ContrastRatio(fgColor, bgColor); ratio < widgets.TextContrast {
					t.Errorf("HeroBadge (%s on %s): contrast %.2f, want >= %.1f", badgeFG, badgeBG, ratio, widgets.TextContrast)
				}
			})
		}
	}
}

func TestExtremeCustomThemeButtonContrast(t *testing.T) {
	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })

	contrast := 48.0
	cases := []struct {
		id          string
		lightAccent string
		darkAccent  string
	}{
		{"custom-gold-indigo", "#f5c518", "#312e81"},
		{"custom-sky-crimson", "#38bdf8", "#991b1b"},
	}

	for _, tc := range cases {
		custom := theme.Family{
			ID:   tc.id,
			Name: tc.id,
			Light: theme.Seed{
				Background: "#f2f7fa",
				Foreground: "#10202b",
				Accent:     tc.lightAccent,
				Contrast:   &contrast,
			},
			Dark: theme.Seed{
				Background: "#0d161d",
				Foreground: "#e6f2fa",
				Accent:     tc.darkAccent,
				Contrast:   &contrast,
			},
		}
		prefs := theme.Defaults()
		prefs.Custom = []theme.Family{custom}
		prefs.Light = custom.ID
		prefs.Dark = custom.ID
		theme.SetPreferences(prefs)

		for _, mode := range []struct {
			suffix string
			dark   bool
		}{
			{"Light", false},
			{"Dark", true},
		} {
			t.Run(tc.id+mode.suffix, func(t *testing.T) {
				c := theme.ResolveWithSystem(theme.IDSystem, mode.dark).Active(mode.dark)
				buttonFG := theme.Color(c.ButtonFG)

				variants := []struct {
					name  string
					base  string
					hover string
				}{
					{"BrandPrimary", c.BrandPrimary, c.BrandPrimaryHover},
					{"Danger", c.Danger, c.DangerHover},
					{"ButtonInfo", c.ButtonInfoFill, c.ButtonInfoHover},
				}
				for _, v := range variants {
					baseColor := theme.Color(v.base)
					hoverColor := theme.Color(v.hover)
					restInk := widgets.FilledButtonInk(buttonFG, baseColor, hoverColor, baseColor)
					hoverInk := widgets.FilledButtonInk(buttonFG, baseColor, hoverColor, hoverColor)
					if ratio := widgets.ContrastRatio(restInk.Over(baseColor), baseColor); ratio < widgets.TextContrast {
						t.Errorf("%s rest: contrast %.2f on %s, want >= %.1f", v.name, ratio, v.base, widgets.TextContrast)
					}
					if ratio := widgets.ContrastRatio(hoverInk.Over(hoverColor), hoverColor); ratio < widgets.TextContrast {
						t.Errorf("%s hover: contrast %.2f on %s, want >= %.1f", v.name, ratio, v.hover, widgets.TextContrast)
					}
				}
			})
		}
	}
}
