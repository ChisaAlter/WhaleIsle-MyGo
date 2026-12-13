package frame

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

// A wide desktop keeps expanded navigation without a workspace. Installed
// AppFrame begins auto-collapse below 1024, independently of workspace state.
func TestSidebarStaysExpandedWithoutAWorkspace(t *testing.T) {
	i18n.SetLocale("zh")
	defer i18n.SetLocale(i18n.DefaultLocale)
	sizes := DefaultLayout()
	sizes.Bottom, sizes.Right = 0, 0
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, Model{Store: session.New(), Sizes: &sizes, OnOpenSettings: func() {}, OnOpenAssistant: func() {}})
	}, 1024, 613)

	if sizes.Sidebar != SidebarDefault {
		t.Fatalf("sidebar preference = %v DIP, want the %v default at 1024 DIP", sizes.Sidebar, SidebarDefault)
	}
	divider, ok := tt.Find(archiveText("侧边栏分隔条", "Sidebar divider"))
	if !ok || divider.X != SidebarDefault {
		t.Fatalf("sidebar divider = %+v, want a %v-DIP track", divider, SidebarDefault)
	}
	// The brand block: wordmark and subtitle, plus the collapse control at its
	// top right (the rail's expand control must not be built).
	for _, text := range []string{"鲸屿 MyGo", "WHALE ISLE MYGO", "BASED ON DEEPSEEK HARNESS"} {
		if !tt.HasText(text) {
			t.Fatalf("expanded sidebar lost the brand %q; texts=%q", text, tt.Texts())
		}
	}
	if _, ok := tt.Find(i18n.T(i18n.KeySidebarCollapse)); !ok {
		t.Fatalf("expanded sidebar has no collapse control; texts=%q", tt.Texts())
	}
	if _, ok := tt.Find(i18n.T(i18n.KeySidebarExpand)); ok {
		t.Fatal("expanded sidebar still shows the rail's expand control")
	}
	// The three page rows. Find reports the text's box, so the row height is the
	// pitch between consecutive rows: the installed page's 38 DIP (36-high rows
	// with the source panelList's 2-DIP gap; it puts 插件 at y=120 and
	// 自动化任务 at y=158).
	rows := make([]ui.Rect, 0, 3)
	for _, row := range []string{
		i18n.T(i18n.KeySidebarMarket),
		i18n.T(i18n.KeySidebarSchedule),
		i18n.T(i18n.KeySidebarAssistant),
	} {
		r, ok := tt.Find(row)
		if !ok {
			t.Fatalf("expanded sidebar lost the %q row; texts=%q", row, tt.Texts())
		}
		if r.X < 13.5 || r.X+r.W > SidebarDefault-13.5+0.5 {
			t.Fatalf("%q row %+v is outside the 14-DIP sidebar insets", row, r)
		}
		rows = append(rows, r)
	}
	for i := 1; i < len(rows); i++ {
		if pitch := rows[i].Y - rows[i-1].Y; pitch < 37.5 || pitch > 38.5 {
			t.Fatalf("nav row pitch = %.1f DIP, want the installed page's 38 (rows %v)", pitch, rows)
		}
	}
	if !tt.HasText(i18n.T(i18n.KeySidebarWorkspaceSection)) {
		t.Fatalf("expanded sidebar lost the workspace section; texts=%q", tt.Texts())
	}
	// The foot is the single settings/account seat inside the window.
	seat, ok := tt.Find(i18n.T(i18n.KeySettingsAccountMenu))
	if !ok || seat.Y+seat.H > 613 {
		t.Fatalf("settings foot = %+v, want it inside the 613-DIP window", seat)
	}
}

// The default expanded track begins at 1024. Between 768 and 1023 desktop
// navigation is a compact rail; a narrower unknown-orientation solver can use
// the phone drawer without rewriting the saved sidebar width.
func TestSidebarKeepsTheTrackAtDesktopWidths(t *testing.T) {
	for _, tc := range []struct {
		width     int
		wantTrack bool
	}{
		{768, false},
		{900, false},
		{960, false},
		{1023, false},
		{1024, true},
		{1280, true},
		{767, false},
		{700, false},
	} {
		sizes := DefaultLayout()
		sizes.ResolveColumns(float32(tc.width), false)
		track := !sizes.drawerMode() && sizes.sidebarPreference() > 0
		if track != tc.wantTrack {
			t.Fatalf("width %d: track=%v drawer=%v, want track=%v", tc.width, track, sizes.drawerMode(), tc.wantTrack)
		}
	}
}

func TestSidebarBrandFitsDefaultAndMinWidths(t *testing.T) {
	i18n.SetLocale("zh")
	defer i18n.SetLocale(i18n.DefaultLocale)
	for _, tc := range []struct {
		name  string
		width float32
	}{
		{"280", SidebarDefault},
		{"264", SidebarMin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sizes := DefaultLayout()
			sizes.Sidebar = tc.width
			sizes.Bottom, sizes.Right = 0, 0
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, Model{Store: session.New(), Sizes: &sizes, OnOpenSettings: func() {}, OnOpenAssistant: func() {}})
			}, 1024, 613)
			if captureDir := os.Getenv("WHALE_ALIGNMENT_CAPTURE_DIR"); captureDir != "" {
				if err := os.MkdirAll(captureDir, 0755); err == nil {
					full := tt.Image()
					crop := full.SubImage(image.Rect(0, 0, 320, 140))
					if f, err := os.Create(filepath.Join(captureDir, "sidebar-brand-"+tc.name+".png")); err == nil {
						_ = png.Encode(f, crop)
						_ = f.Close()
					}
				}
			}
			collapse, ok := tt.Find(i18n.T(i18n.KeySidebarCollapse))
			if !ok {
				t.Fatalf("missing collapse control at width %v", tc.width)
			}
			if collapse.W < 27.5 {
				t.Fatalf("collapse control shrunk to %+v at width %v", collapse, tc.width)
			}
			for _, label := range []string{"WHALE ISLE MYGO", "BASED ON DEEPSEEK HARNESS"} {
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing %q at width %v", label, tc.width)
				}
				if r.X+r.W > collapse.X-2 {
					t.Fatalf("%q rect %+v collides with collapse button %+v at width %v", label, r, collapse, tc.width)
				}
			}
		})
	}
}
