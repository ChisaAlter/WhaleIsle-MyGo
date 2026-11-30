package remote

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

func TestRemoteWorkspaceDarkThemeEnableButton(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })
	accent := ui.RGB(122, 170, 255)
	onAccent := ui.RGB(15, 17, 21)

	// The workspace page's Enable button is compact (not full width) and uses
	// the dark-theme primary accent instead of pure white.
	wsModel := Model{
		Embedded:               true,
		SettingsPage:           "workspace",
		ThemeID:                "deepseek.dark",
		SystemDark:             true,
		HarnessReady:           true,
		RemoteWorkspaceEnabled: false,
		OnToggleWorkspace:      func(bool) {},
	}
	ttWS := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		design.Bind(c, design.Dark, accent, onAccent)
		ui.Column(c).Fill().Background(ui.RGB(21, 21, 23)).Padding(20).Children(func() {
			View(c, wsModel)
		})
	}, 960, 500)
	enableBtn, ok := ttWS.Find("启用远程工作区")
	if !ok {
		t.Fatalf("missing Enable remote workspace button: %v", ttWS.Texts())
	}
	if enableBtn.W > 260 {
		t.Fatalf("Enable remote workspace stretched to full width: %+v", enableBtn)
	}
	enablePx := ttWS.Image().RGBAAt(int(enableBtn.X+4), int(enableBtn.Y+4))
	if enablePx.R > 240 && enablePx.G > 240 && enablePx.B > 240 {
		t.Fatalf("Enable remote workspace rendered pure white in dark mode: %+v", enablePx)
	}
}
