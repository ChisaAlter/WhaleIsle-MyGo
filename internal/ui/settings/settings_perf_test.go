package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/ui/theme"
)

func perfFixtureModels() (general Model, appearance Model) {
	host := bodyFixtureHost()
	editor := theme.NewEditor(theme.Defaults(), func(theme.Preferences) error { return nil })
	minOn, minSuggest := false, true
	glassOn := true
	themeChoice := "system"
	wpPrefs := wallpapers.Preferences{Glass: 80, Blur: 24, Terminal: 90}
	wpEditor := &WallpaperEditor{
		Prefs: wpPrefs,
		Saved: wpPrefs,
		Save:  func(p wallpapers.Preferences) error { wpPrefs = p; return nil },
	}
	closeToTray := false
	autoStart := false
	locale := "zh"
	selectedPreset := ""

	base := fullRailModel()
	base.OnClose = func() {}
	base.Desktop = &DesktopAccess{
		Host:             host,
		Preferences:      editor,
		AutoStartDesktop: &autoStart,
		Fields: DesktopFields{
			Locale:      &locale,
			CloseToTray: &closeToTray,
		},
		OnSetLocale:           func(v string) (string, error) { return v, nil },
		OnSetCloseToTray:      func(v bool) (bool, error) { return v, nil },
		OnSetAutoStartDesktop: func(v bool) (bool, error) { return v, nil },
	}
	base.Appearance = &AppearanceAccess{
		Host: host,
		Minimal: &MinimalModeAccess{
			Enabled:             &minOn,
			Suggestions:         &minSuggest,
			OnToggle:            func(bool) error { return nil },
			OnToggleSuggestions: func(bool) error { return nil },
		},
		Glass: &GlassThemeAccess{
			Enabled:  &glassOn,
			OnToggle: func(bool) error { return nil },
		},
		Background:  wpEditor,
		Preferences: editor,
		Theme:       &themeChoice,
		OnSetTheme:  func(string) error { return nil },
	}
	base.AgentPresets = &AgentPresetsAccess{
		Selected: &selectedPreset,
		Reader:   &AgentPresetReaderAccess{OnSelect: func(uint64, string) {}},
	}
	base.About = &AboutAccess{
		AppName:            "Whale Isle",
		Version:            "dev",
		OnOpenUpdateCenter: func() {},
		OnCheckUpdates:     func() {},
	}
	general = base
	general.DesktopActive = true
	appearance = base
	appearance.DesktopActive = false
	appearance.AppearanceActive = true
	return general, appearance
}

func TestSettingsModalOpenBuildCount(t *testing.T) {
	general, appearance := perfFixtureModels()
	for _, tc := range []struct {
		name string
		m    Model
	}{
		{"general", general},
		{"appearance", appearance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builds := 0
			open := false
			cur := tc.m
			tt := ui.NewTester(func(c *ui.Context) {
				builds++
				if open {
					ModalView(c, cur)
				}
			}, 1440, 900)
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			builds = 0
			open = true
			tt.Frame()
			openBuilds := builds
			builds = 0
			tt.Frame()
			steadyBuilds := builds
			builds = 0
			if tc.name == "general" {
				cur = appearance
			} else {
				cur = general
			}
			tt.Frame()
			switchBuilds := builds
			if openBuilds != 1 || steadyBuilds != 1 || switchBuilds != 1 {
				t.Fatalf("%s build counts = (open=%d, steady=%d, switch=%d), want (1, 1, 1)", tc.name, openBuilds, steadyBuilds, switchBuilds)
			}
		})
	}
}

func BenchmarkSettingsGeneralModalSteady(b *testing.B) {
	general, _ := perfFixtureModels()
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, general)
	}, 1440, 900)
	for range 3 {
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkSettingsAppearanceModalSteady(b *testing.B) {
	_, appearance := perfFixtureModels()
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, appearance)
	}, 1440, 900)
	for range 3 {
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkSettingsSwitchGeneralToAppearance(b *testing.B) {
	general, appearance := perfFixtureModels()
	cur := general
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, cur)
	}, 1440, 900)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			cur = appearance
		} else {
			cur = general
		}
		tt.Frame()
	}
}
