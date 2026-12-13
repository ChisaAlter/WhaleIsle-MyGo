package widgets

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// settingRows builds two rows in a window of the given width, the second
// ending the group.
func settingRows(t *testing.T, width, height int, on *bool) (*ui.Tester, *ui.Theme) {
	t.Helper()
	return newTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			SettingRow(c, SettingRowOptions{
				Title:       "Theme",
				Description: "Follows the system",
				Control:     func() { Switch(c, on).Label("Theme switch") },
			})
			SettingRow(c, SettingRowOptions{
				Title:       "Language",
				Description: "The interface language",
				Control:     func() { Switch(c, on).Label("Language switch") },
				Last:        true,
			})
		})
	}, width, height)
}

func TestSettingRowLaysOutTitleAndDescription(t *testing.T) {
	on := false
	tt, _ := settingRows(t, 800, 300, &on)
	title, ok := tt.Find("Theme")
	if !ok {
		t.Fatal("the title is missing")
	}
	if title.Y != 16 || title.H != 22 {
		t.Fatalf("the title is at y=%v, %v high; want y=16, 22 high", title.Y, title.H)
	}
	desc, ok := tt.Find("Follows the system")
	if !ok {
		t.Fatal("the description is missing")
	}
	if desc.Y != 42 || desc.H != 18 {
		t.Fatalf("the description is at y=%v, %v high; want y=42, 18 high", desc.Y, desc.H)
	}
	if desc.X != 0 {
		t.Fatalf("the description starts at x=%v", desc.X)
	}
}

func TestSettingRowPutsTheControlOnTheRight(t *testing.T) {
	on := false
	tt, _ := settingRows(t, 800, 300, &on)
	control, ok := tt.Find("Theme switch")
	if !ok {
		t.Fatal("the control is missing")
	}
	if control.X+control.W > 800 || control.X < 500 {
		t.Fatalf("the control sits at x=%v, want the right column", control.X)
	}
	title, _ := tt.Find("Theme")
	if control.Y+control.H/2 < title.Y-4 || control.Y > title.Y+44 {
		t.Fatalf("the control sits at y=%v, beside the row's text at %v", control.Y, title.Y)
	}
}

func TestSettingRowHairlineEndsAtTheLastRow(t *testing.T) {
	on := false
	tt, theme := settingRows(t, 800, 300, &on)
	line := 16 + 22 + 4 + 18 + 16
	if got := at(tt.Image(), 400, line); near(got, rgb(theme.Background), 2) {
		t.Fatalf("no hairline under the row: %v", got)
	}
	// The second row is the last of the group, so nothing follows it.
	title, _ := tt.Find("Language")
	bottom := int(title.Y) + 16 + 22 + 4 + 18 + 16
	if got := at(tt.Image(), 400, bottom); !near(got, rgb(theme.Background), 2) {
		t.Fatalf("the last row still draws a hairline: %v", got)
	}
}

func TestSettingRowStacksWhenNarrow(t *testing.T) {
	on := false
	tt, _ := settingRows(t, 360, 300, &on)
	desc, ok := tt.Find("Follows the system")
	if !ok {
		t.Fatal("the description is missing")
	}
	control, ok := tt.Find("Theme switch")
	if !ok {
		t.Fatal("the control is missing")
	}
	if control.Y <= desc.Y+desc.H {
		t.Fatalf("the control at y=%v did not move under the text ending at %v", control.Y, desc.Y+desc.H)
	}
	if control.X != 0 {
		t.Fatalf("the stacked control starts at x=%v", control.X)
	}
}

func TestSettingRowControlIsOneHundredEightyWide(t *testing.T) {
	on := false
	var controlWidth float32
	tt, _ := newTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			SettingRow(c, SettingRowOptions{
				Title:       "Theme",
				Description: "Follows the system",
				Control: func() {
					control := ui.Box(c).FillWidth()
					control.Children(func() { Switch(c, &on).Label("Theme switch") })
					controlWidth = control.Bounds().W
				},
			})
		})
	}, 800, 200)
	tt.Frame()
	if controlWidth != settingRowControl {
		t.Fatalf("the control column is %v wide, want %v", controlWidth, settingRowControl)
	}
}

func TestSettingRowFirstFrameLayoutStability(t *testing.T) {
	t.Run("wide-800-first-frame-horizontal-zero-shift", func(t *testing.T) {
		on := false
		builds := 0
		tt, _ := newTester(t, func(c *ui.Context) {
			builds++
			ui.Column(c).Fill().Children(func() {
				SettingRow(c, SettingRowOptions{
					Title:       "Theme",
					Description: "Follows the system",
					Control:     func() { Switch(c, &on).Label("Theme switch") },
					Last:        true,
				})
			})
		}, 800, 300)
		if builds != 1 {
			t.Fatalf("wide first frame triggered %d builds, want 1 (no frame-1 -> frame-2 jump)", builds)
		}
		title1, ok := tt.Find("Theme")
		if !ok {
			t.Fatal("title missing on frame 1")
		}
		control1, ok := tt.Find("Theme switch")
		if !ok {
			t.Fatal("control missing on frame 1")
		}
		if control1.X+control1.W > 800 || control1.X < 500 {
			t.Fatalf("frame 1 control sits at x=%v, want right column", control1.X)
		}
		if control1.Y+control1.H/2 < title1.Y-4 || control1.Y > title1.Y+44 {
			t.Fatalf("frame 1 control sits at y=%v, want beside title at y=%v", control1.Y, title1.Y)
		}
		tt.Frame()
		title2, _ := tt.Find("Theme")
		control2, _ := tt.Find("Theme switch")
		if title2 != title1 || control2 != control1 {
			t.Fatalf("frame 2 geometry jumped: title %+v -> %+v, control %+v -> %+v", title1, title2, control1, control2)
		}
	})

	t.Run("narrow-360-first-frame-stacked-zero-shift", func(t *testing.T) {
		on := false
		builds := 0
		tt, _ := newTester(t, func(c *ui.Context) {
			builds++
			ui.Column(c).Fill().Children(func() {
				SettingRow(c, SettingRowOptions{
					Title:       "Theme",
					Description: "Follows the system",
					Control:     func() { Switch(c, &on).Label("Theme switch") },
					Last:        true,
				})
			})
		}, 360, 300)
		if builds != 1 {
			t.Fatalf("narrow first frame triggered %d builds, want 1", builds)
		}
		desc1, ok := tt.Find("Follows the system")
		if !ok {
			t.Fatal("description missing on frame 1")
		}
		control1, ok := tt.Find("Theme switch")
		if !ok {
			t.Fatal("control missing on frame 1")
		}
		if control1.Y <= desc1.Y+desc1.H {
			t.Fatalf("frame 1 control at y=%v did not stack below description ending at %v", control1.Y, desc1.Y+desc1.H)
		}
		if control1.X != 0 {
			t.Fatalf("frame 1 stacked control starts at x=%v, want 0", control1.X)
		}
		tt.Frame()
		desc2, _ := tt.Find("Follows the system")
		control2, _ := tt.Find("Theme switch")
		if desc2 != desc1 || control2 != control1 {
			t.Fatalf("frame 2 geometry jumped: desc %+v -> %+v, control %+v -> %+v", desc1, desc2, control1, control2)
		}
	})

	t.Run("wide-subpanel-no-extra-redraw-and-resize-crosses-breakpoint", func(t *testing.T) {
		on := false
		builds := 0
		tt, _ := newTester(t, func(c *ui.Context) {
			builds++
			ui.Column(c).Width(600).Children(func() {
				SettingRow(c, SettingRowOptions{
					Title:       "Theme",
					Description: "Follows the system",
					Control:     func() { Switch(c, &on).Label("Theme switch") },
					Last:        true,
				})
			})
		}, 800, 300)
		if builds != 1 {
			t.Fatalf("600 DIP subpanel in 800 DIP window triggered %d builds, want 1", builds)
		}
		if control, ok := tt.Find("Theme switch"); !ok || control.X < 350 {
			t.Fatalf("600 DIP subpanel control not on right: ok=%v rect=%+v", ok, control)
		}
		// Resize a full-width row across the 420 DIP breakpoint.
		tt2, _ := settingRows(t, 800, 300, &on)
		tt2.SetSize(360, 300)
		desc, _ := tt2.Find("Follows the system")
		control, _ := tt2.Find("Theme switch")
		if control.Y <= desc.Y+desc.H || control.X != 0 {
			t.Fatalf("resizing to 360 DIP did not stack control: control=%+v desc=%+v", control, desc)
		}
	})
}
