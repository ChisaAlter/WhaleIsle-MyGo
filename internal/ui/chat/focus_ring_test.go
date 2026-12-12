package chat

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/design"
)

func TestHistoryTurnPickerKeyboardFocusRing(t *testing.T) {
	view := session.HistoryNavigationView{
		Turns: []session.HistoryTurn{
			{Turn: 1, Seq: 1, Prompt: "First turn", Loaded: true},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.LightTheme())
		ui.Box(c).Fill().Background(design.For(c).Background).Padding(20).Children(func() {
			historyTurnPicker(c, view, true)
		})
	}, 320, 80)

	tt.Frame()
	label := historyNavigationText("回合目录", "Turn directory")
	bounds, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q trigger not found", label)
	}
	before := image.NewRGBA(tt.Image().Bounds())
	copy(before.Pix, tt.Image().Pix)

	tt.Key(0, ui.KeyTab)
	tt.SetTime(time.Now().Add(time.Second))
	tt.Frame()

	afterBounds, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q trigger not found after Tab", label)
	}
	if afterBounds != bounds {
		t.Fatalf("focus shifted historyTurnPicker layout: before=%+v after=%+v", bounds, afterBounds)
	}
	// Sample 1 DIP outside the left edge where the outer shadow ring renders.
	sampleX := int(bounds.X) - 1
	sampleY := int(bounds.Y + bounds.H/2)
	if before.RGBAAt(sampleX, sampleY) == tt.Image().RGBAAt(sampleX, sampleY) {
		t.Fatalf("Tab focus drew no outer ring on historyTurnPicker at (%d,%d)", sampleX, sampleY)
	}
}
