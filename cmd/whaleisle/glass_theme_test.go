package main

import (
	"testing"

	"whaleisle/internal/config"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// useGlassTheme turns the optional wallpaper-and-glass theme on for a test
// that checks what it paints.
func useGlassTheme(t *testing.T) {
	t.Helper()
	renderpolicy.SetGlass(true)
	t.Cleanup(func() { renderpolicy.SetGlass(false) })
}

func TestGlassThemeMigrationKeepsOnlyAnExplicitWallpaper(t *testing.T) {
	on, off := true, false
	for _, tc := range []struct {
		cfg  config.Config
		want bool
	}{
		{config.Config{}, false},
		{config.Config{WallpaperPath: "C:/wallpapers/sea.jpg"}, true},
		{config.Config{WallpaperPath: "C:/wallpapers/sea.jpg", GlassTheme: &off}, false},
		{config.Config{GlassTheme: &on}, true},
	} {
		if got := tc.cfg.GlassThemeOn(); got != tc.want {
			t.Errorf("%+v: glass theme %v, want %v", tc.cfg, got, tc.want)
		}
	}
}

func TestGlassThemeOffPaintsNoBackdrop(t *testing.T) {
	renderpolicy.SetGlass(false)
	s := &mainState{cfgStore: minimalModeStore(t)}
	_ = s.wallpaperPainter("C:/wallpapers/sea.jpg", true)
	if s.wallpaperCanvasFlatFor("C:/wallpapers/sea.jpg") != true {
		t.Fatal("glass theme off kept a wallpaper canvas")
	}
}

func TestSyncDesignGlassFromPolicyFollowsBackdropDarkMode(t *testing.T) {
	prevPrefs := theme.CurrentPreferences()
	prevHasWallpaper := chrome.BackdropHasWallpaper()
	prevBackdropPrefs := chrome.BackdropPreferences()
	prevBackdropDark := chrome.BackdropDark()
	t.Cleanup(func() {
		theme.SetPreferences(prevPrefs)
		path := ""
		if prevHasWallpaper {
			path = "wallpaper"
		}
		chrome.ConfigureBackdrop(path, prevBackdropPrefs)
		chrome.SetBackdropDark(prevBackdropDark)
		syncDesignGlassFromPolicy()
	})

	useGlassTheme(t)
	bp := wallpapers.Defaults()
	bp.Glass = 80
	chrome.ConfigureBackdrop("wallpaper.png", bp)

	// Mix skins across light and dark halves: light is Codex (flat), dark is DeepSeek (glass).
	p := theme.Defaults()
	p.Light = "codex"
	p.Dark = "deepseek"
	theme.SetPreferences(p)

	chrome.SetBackdropDark(false)
	syncDesignGlassFromPolicy()
	if design.GlassEnabled() {
		t.Fatal("expected design glass disabled when effective light mode uses SkinCodex")
	}

	chrome.SetBackdropDark(true)
	syncDesignGlassFromPolicy()
	if !design.GlassEnabled() {
		t.Fatal("expected design glass enabled when effective dark mode uses DeepSeek")
	}

	// Swap: light is DeepSeek (glass), dark is Codex (flat).
	p.Light = "deepseek"
	p.Dark = "codex"
	theme.SetPreferences(p)

	chrome.SetBackdropDark(false)
	syncDesignGlassFromPolicy()
	if !design.GlassEnabled() {
		t.Fatal("expected design glass enabled when effective light mode uses DeepSeek")
	}

	chrome.SetBackdropDark(true)
	syncDesignGlassFromPolicy()
	if design.GlassEnabled() {
		t.Fatal("expected design glass disabled when effective dark mode uses SkinCodex")
	}
}
