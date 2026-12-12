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
