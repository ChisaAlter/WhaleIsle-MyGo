package schedule

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
)

func TestSchedulePickerTriggerKeyboardFocusRing(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.LightTheme())
		ui.Box(c).Fill().Background(design.For(c).Background).Children(func() {
			ui.Column(c).FillWidth().Clip().Children(func() {
				schedulePickerTrigger(c, "schedule-date-trigger", "Date", "2026-12-10", false)
			})
		})
	}, 320, 80)

	tt.Frame()
	bounds, ok := tt.Find("Date")
	if !ok {
		t.Fatal("Date picker trigger not found")
	}
	before := image.NewRGBA(tt.Image().Bounds())
	copy(before.Pix, tt.Image().Pix)

	tt.Key(0, ui.KeyTab)
	tt.SetTime(time.Now().Add(time.Second))
	tt.Frame()

	afterBounds, ok := tt.Find("Date")
	if !ok {
		t.Fatal("Date picker trigger not found after Tab")
	}
	if afterBounds != bounds {
		t.Fatalf("focus shifted schedulePickerTrigger layout: before=%+v after=%+v", bounds, afterBounds)
	}
	after := tt.Image()
	changed := 0
	for y := int(bounds.Y); y < int(bounds.Y+bounds.H); y++ {
		if before.RGBAAt(int(bounds.X)+1, y) != after.RGBAAt(int(bounds.X)+1, y) {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("Tab focus drew no visible inset ring on schedulePickerTrigger")
	}
}
