package browserpreview

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	desktop "whaleisle/internal/desktop/webview"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func previewChromeMatrix(t *testing.T, run func(*testing.T, int, *ui.Theme)) {
	t.Helper()
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		for _, dark := range []bool{false, true} {
			for _, width := range []int{232, 360, 400, 768} {
				t.Run(fmt.Sprintf("%s/dark=%v/%d", locale, dark, width), func(t *testing.T) {
					old := i18n.Locale()
					i18n.SetLocale(locale)
					defer i18n.SetLocale(old)
					paint := ui.LightTheme()
					if dark {
						paint = ui.DarkTheme()
					}
					run(t, width, paint)
				})
			}
		}
	}
}

func previewChromeBounds(t *testing.T, tt *ui.Tester, label string, width int) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > float32(width)+1 {
		t.Fatalf("%q missing or horizontally clipped: %v: %v", label, r, tt.Texts())
	}
	return r
}

func TestResponsiveBrowserAddressAndOverflow(t *testing.T) {
	previewChromeMatrix(t, func(t *testing.T, width int, paint *ui.Theme) {
		tab := &Tab{ID: 1, Draft: "https://app.fixture.invalid/path"}
		b := &Controller{Tabs: []*Tab{tab}, onMiniRestore: func() {}}
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(paint)
			w, _ := c.Size()
			layout := b.chromeLayout(c, w)
			ui.Row(c).FillWidth().Height(32).Gap(4).Padding(0, layout.rightPad, 0, layout.leftPad).AlignItems(ui.Center).Children(func() {
				b.browserNavigation(c, tab, desktop.State{}, layout.nav, nil)
			})
		}, width, 160)
		address := browserChromeLabel("网页地址", "Web address")
		goLabel := browserChromeLabel("前往", "Go")
		more := browserChromeLabel("浏览器选项", "Browser options")
		back := browserChromeLabel("后退", "Back")
		forward := browserChromeLabel("前进", "Forward")
		reload := browserChromeLabel("刷新", "Reload")
		external := browserChromeLabel("在外部打开", "Open externally")
		mini := browserPreviewText("miniOpen")
		if r := previewChromeBounds(t, tt, address, width); r.W < 136 {
			t.Fatalf("address reduced to %v DIP", r.W)
		}
		previewChromeBounds(t, tt, goLabel, width)
		previewChromeBounds(t, tt, more, width)
		if err := tt.Click(address); err != nil {
			t.Fatal(err)
		}
		// The two primary keyboard stops still lead from typed address to Go
		// and overflow in the tight layout, without hunting for a hidden row.
		if width == 232 {
			tt.Key(0, ui.KeyTab)
			if !tt.Focused(goLabel) {
				t.Fatalf("Tab did not move from address to Go: %v", tt.Interactives())
			}
			tt.Key(0, ui.KeyTab)
			if !tt.Focused(more) {
				t.Fatal("overflow is not reachable by keyboard")
			}
			tt.Key(0, ui.KeyEnter)
			if len(tt.Menu()) == 0 {
				t.Fatalf("Enter did not open the focused overflow menu: texts=%v", tt.Texts())
			}
		} else {
			if err := tt.Click(more); err != nil {
				t.Fatal(err)
			}
		}
		menu := tt.Menu()
		for _, want := range []struct {
			label      string
			inOverflow bool
		}{
			{back, width == 232}, {forward, width < 400}, {reload, width == 232},
			{external, width < 400}, {mini, width < 400},
		} {
			if slices.Contains(menu, want.label) != want.inOverflow {
				t.Errorf("width=%d menu mismatch for %q: %v; texts=%v", width, want.label, menu, tt.Texts())
			}
			if _, ok := tt.Find(want.label); ok == want.inOverflow {
				t.Errorf("width=%d direct control mismatch for %q", width, want.label)
			}
		}
		tt.CloseMenu()
	})
}

func TestResponsiveBrowserAddressRetainsFocusAcrossResize(t *testing.T) {
	tab := &Tab{ID: 1, Draft: "file:///synthetic"}
	b := &Controller{Tabs: []*Tab{tab}}
	tt := ui.NewTester(func(c *ui.Context) {
		w, _ := c.Size()
		ui.Row(c).FillWidth().Gap(4).Children(func() {
			b.browserNavigation(c, tab, desktop.State{}, browserLayout(w, 0, 0).nav, nil)
		})
	}, 768, 160)
	address := browserChromeLabel("网页地址", "Web address")
	if err := tt.Click(address); err != nil {
		t.Fatal(err)
	}
	tt.SetSize(232, 160)
	if !tt.Focused(address) || tab.Draft != "file:///synthetic" {
		t.Fatal("resize remounted or cleared the focused address editor")
	}
	// A denied navigation exercises Enter without reading a file or creating
	// a WebView. No workspace owner is registered in this fixture.
	tt.Key(0, ui.KeyEnter)
	if tab.Error == "" || tab.Host != nil {
		t.Fatal("address Enter did not reach the guarded navigation path")
	}
}

func TestResponsiveBrowserDeviceControlsAndGuestBounds(t *testing.T) {
	previewChromeMatrix(t, func(t *testing.T, width int, paint *ui.Theme) {
		tab := &Tab{ID: 1}
		s := &tab.tools.settings
		s.Device = true
		s.setSize(375, 667, "iPhone SE")
		b := &Controller{Tabs: []*Tab{tab}}
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(paint)
			w, _ := c.Size()
			layout := b.chromeLayout(c, w)
			ui.Column(c).FillWidth().Padding(0, 8, 0, 8).Children(func() {
				if s.Device {
					b.renderDeviceControls(c, tab, false, layout.twoDeviceRows)
				}
			})
		}, width, 180)
		preset := browserPreviewText("viewportPreset")
		close := browserPreviewText("deviceToolbarHide")
		rotate := browserPreviewText("viewportRotate")
		size := browserChromeLabel("应用尺寸", "Apply dimensions")
		presetRect := previewChromeBounds(t, tt, preset, width)
		closeRect := previewChromeBounds(t, tt, close, width)
		widthRect := previewChromeBounds(t, tt, browserPreviewText("viewportWidth"), width)
		previewChromeBounds(t, tt, browserPreviewText("viewportHeight"), width)
		previewChromeBounds(t, tt, rotate, width)
		previewChromeBounds(t, tt, size, width)
		if width < 400 && (widthRect.Y <= presetRect.Y || closeRect.Y != presetRect.Y) {
			t.Fatalf("device dimensions did not gain a separate row: preset=%v width=%v close=%v", presetRect, widthRect, closeRect)
		}
		if width >= 400 && widthRect.Y+widthRect.H/2 != presetRect.Y+presetRect.H/2 {
			t.Fatalf("device controls wasted a second row: preset=%v width=%v", presetRect, widthRect)
		}
		if err := tt.Click(preset); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem("iPhone 14 Pro Max · 430 × 932"); err != nil || s.Width != 430 || s.Height != 932 {
			t.Fatalf("preset failed: %dx%d err=%v", s.Width, s.Height, err)
		}
		if err := tt.Click(rotate); err != nil || s.Width != 932 || s.Height != 430 {
			t.Fatalf("rotate failed: %dx%d err=%v", s.Width, s.Height, err)
		}
		s.WidthDraft, s.HeightDraft = "640", "480"
		tt.Frame()
		if err := tt.Click(size); err != nil || s.Width != 640 || s.Height != 480 {
			t.Fatalf("apply failed: %dx%d err=%v", s.Width, s.Height, err)
		}
		// Mount the actual docked resource without a Host. The native guest's
		// reserved bounds must follow the same geometry as the toolbar.
		guest := ui.NewTester(func(c *ui.Context) { b.ViewDocked(c, theme.IDDeepseekLight, paint.Dark, nil) }, width, 360)
		guest.Frame()
		guest.Frame()
		want := BrowserResourceChromeHeight + browserDeviceRowHeight + 4
		if width < 400 {
			want += browserDeviceRowHeight
		}
		if b.viewport == nil || b.viewport.Y != want || b.viewport.Height != 360-want {
			t.Fatalf("native guest bounds did not reserve both rows: got=%+v want=%d", b.viewport, want)
		}
		// Hide is useful when no browser Host is available (e.g., local
		// runtime reconnect). It must not attempt to operate on a nil Host.
		if err := guest.Click(close); err != nil || s.Device {
			t.Fatalf("device toolbar cannot hide without Host: %v", err)
		}
		guest.Frame()
		if b.viewport.Y != BrowserResourceChromeHeight {
			t.Fatalf("disabled toolbar still takes up guest space: %v", b.viewport)
		}
	})
}
