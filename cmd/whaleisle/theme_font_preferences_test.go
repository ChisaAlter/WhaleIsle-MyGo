package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

func TestAppearanceFrameMapsNativeInteractiveTokens(t *testing.T) {
	previous := theme.CurrentPreferences()
	defer theme.SetPreferences(previous)
	custom := theme.Defaults()
	custom.Interface.Family = "Microsoft YaHei"
	theme.SetPreferences(custom)
	for _, id := range []string{theme.IDDeepseekLight, theme.IDDeepseekDark} {
		t.Run(id, func(t *testing.T) {
			dark := id == theme.IDDeepseekDark
			colors := theme.Resolve(id).Active(dark)
			var native ui.Theme
			ui.NewTester(func(c *ui.Context) {
				applyAppearanceTheme(c, custom, colors, dark)
				native = *c.Theme()
			}, 100, 100)
			if native.SurfacePressed != chrome.Color(colors.Pressed) || native.AccentHover != chrome.Color(colors.ButtonInfoHover) || native.AccentPressed != native.AccentHover {
				t.Fatalf("native interaction tokens did not follow %s: %+v", id, native)
			}
			if native.Font != theme.TextFamily(custom.Interface.Family) {
				t.Fatalf("custom font overwritten: %q", native.Font)
			}
			if native.ScrollbarWidth != 5 {
				t.Fatalf("native scrollbar width=%v, source requires5 DIP", native.ScrollbarWidth)
			}
			scheme := design.Light
			if dark {
				scheme = design.Dark
			}
			if wantFocus := design.FocusRing(scheme); native.Focus != wantFocus {
				t.Fatalf("native focus=%+v, want monochrome focus %+v", native.Focus, wantFocus)
			}
			if c := design.Contrast(native.Focus.Over(native.Background), native.Background); c < 3.0 {
				t.Fatalf("native focus %+v contrast on %+v = %.2f < 3.0", native.Focus, native.Background, c)
			}
		})
	}
}

func TestApplyAppearanceThemeKeepsGlassHoverAndPressedTranslucent(t *testing.T) {
	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })
	useGlassTheme(t)

	prevPath := chrome.BackdropHasWallpaper()
	prevPrefs := chrome.BackdropPreferences()
	prevDark := chrome.BackdropDark()
	t.Cleanup(func() {
		path := ""
		if prevPath {
			path = "wallpaper"
		}
		chrome.ConfigureBackdrop(path, prevPrefs)
		chrome.SetBackdropDark(prevDark)
	})

	prefs := wallpapers.Defaults()
	prefs.Glass = 80
	chrome.ConfigureBackdrop("wallpaper.png", prefs)
	if !chrome.BackdropActive() {
		t.Fatal("expected chrome.BackdropActive() to be true when glass theme is enabled")
	}

	contrast := 50.0
	opaqueCustom := theme.Family{
		ID:   "custom-opaque-hover",
		Name: "Opaque Hover",
		Light: theme.Seed{
			Background: "#f5f7fa",
			Foreground: "#121822",
			Accent:     "#2b5cc4",
			Contrast:   &contrast,
			Overrides: map[string]string{
				"--dsw-alias-interactive-bg-hover":  "#445566",
				"--dsw-alias-interactive-bg-active": "#223344",
			},
		},
		Dark: theme.Seed{
			Background: "#10141c",
			Foreground: "#eef3fa",
			Accent:     "#6da4ff",
			Contrast:   &contrast,
			Overrides: map[string]string{
				"--dsw-alias-interactive-bg-hover":  "#334455",
				"--dsw-alias-interactive-bg-active": "#556677",
			},
		},
	}

	for _, familyID := range []string{"celadon", "midnight", "amber", opaqueCustom.ID} {
		p := theme.Defaults()
		p.Custom = []theme.Family{opaqueCustom}
		p.Light = familyID
		p.Dark = familyID
		theme.SetPreferences(p)

		for _, dark := range []bool{false, true} {
			chrome.SetBackdropDark(dark)
			colors := theme.ResolveWithSystem(theme.IDSystem, dark).Active(dark)
			var native ui.Theme
			ui.NewTester(func(c *ui.Context) {
				applyAppearanceTheme(c, p, colors, dark)
				native = *c.Theme()
			}, 100, 100)
			if native.SurfaceHover.A == 0 || native.SurfaceHover.A >= 255 {
				t.Fatalf("%s dark=%v SurfaceHover must be translucent under glass, got %+v", familyID, dark, native.SurfaceHover)
			}
			if native.SurfacePressed.A == 0 || native.SurfacePressed.A >= 255 {
				t.Fatalf("%s dark=%v SurfacePressed must be translucent under glass, got %+v", familyID, dark, native.SurfacePressed)
			}
		}
	}
}
