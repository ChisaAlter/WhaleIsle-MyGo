package sidebar

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestSidebarHoverAndSelectedInteractiveTokens(t *testing.T) {
	t.Cleanup(func() {
		chrome.ConfigureBackdrop("", wallpapers.Defaults())
		design.SetGlass(false, nil)
	})
	design.SetGlass(true, nil)
	chrome.ConfigureBackdrop("wall.png", wallpapers.Defaults())
	for _, tc := range []struct {
		dark       bool
		wantHover  ui.Color
		wantActive ui.Color
	}{
		{false, design.SidebarGlassHoverLight, design.SidebarGlassSelectedLight},
		{true, design.SidebarGlassHoverDark, design.SidebarGlassSelectedDark},
	} {
		tt := ui.NewTester(func(c *ui.Context) {
			if tc.dark {
				c.SetTheme(ui.DarkTheme())
			} else {
				c.SetTheme(ui.LightTheme())
			}
			toks := design.For(c)
			if got := sbHoverBg(toks); got != tc.wantHover {
				t.Fatalf("dark=%v sbHoverBg = %+v, want %+v", tc.dark, got, tc.wantHover)
			}
			if got := sbSelectedBg(toks); got != tc.wantActive {
				t.Fatalf("dark=%v sbSelectedBg = %+v, want %+v", tc.dark, got, tc.wantActive)
			}
		}, 100, 60)
		tt.Frame()
	}
}

func TestSidebarDarkGlassNewSessionButtonHasFrostedFill(t *testing.T) {
	t.Cleanup(func() {
		chrome.ConfigureBackdrop("", wallpapers.Defaults())
		design.SetGlass(false, nil)
	})
	design.SetGlass(true, nil)
	chrome.ConfigureBackdrop("wall.png", wallpapers.Defaults())
	m := Model{
		ThemeID:    theme.IDDeepseekDark,
		SystemDark: true,
		OnCreate:   func() {},
		Snapshot:   session.ViewState{WorkspaceReady: true},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		ui.Box(c).Fill().Background(ui.RGB(18, 32, 46)).Children(func() {
			newSessionButton(c, m)
		})
	}, 260, 100)
	tt.Frame()
	btn, ok := tt.Find(i18n.T(i18n.KeySidebarNewSessionFallback))
	if !ok {
		t.Fatal("sidebar-new-session button missing")
	}
	img := tt.Image()
	inside := img.RGBAAt(int(btn.X+10), int(btn.Y+btn.H/2))
	outside := img.RGBAAt(int(btn.X+btn.W/2), int(btn.Y+btn.H+8))
	if inside.R <= outside.R+8 {
		t.Fatalf("dark glass newSessionButton fill %v did not lift visibly above backdrop %v", inside, outside)
	}
}
