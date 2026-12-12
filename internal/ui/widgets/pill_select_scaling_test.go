package widgets

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/theme"
)

func TestPillSelectExpandsVerticallyAtLargeInterfaceFont(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	colors := theme.Default().Active(false)
	options := []string{"Option A", "Option B", "Option C"}

	measure := func(ifaceSize float32) (triggerH, itemH float32) {
		p := theme.Defaults()
		p.Interface.Size = ifaceSize
		theme.SetPreferences(p)
		val := options[0]
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				PillSelect(c, colors, &val, options, 18).Label("pill-trigger")
			})
		}, 400, 300)
		trig, ok := tt.Find("pill-trigger")
		if !ok {
			t.Fatalf("size=%g: trigger not found", ifaceSize)
		}
		if err := tt.Click("pill-trigger"); err != nil {
			t.Fatalf("size=%g: open popup failed: %v", ifaceSize, err)
		}
		itemB, okB := tt.Find("Option B")
		itemC, okC := tt.Find("Option C")
		if !okB || !okC {
			t.Fatalf("size=%g: popup items not found (B=%v C=%v)", ifaceSize, okB, okC)
		}
		return trig.H, itemC.Y - itemB.Y
	}

	defTrig, defItem := measure(16)
	if defTrig != 36 || defItem != 36 {
		t.Fatalf("default 16 DIP heights=(trigger=%g, item=%g) want (36, 36)", defTrig, defItem)
	}

	largeTrig, largeItem := measure(24)
	if largeTrig <= defTrig {
		t.Fatalf("24 DIP trigger did not expand: got %g, default %g", largeTrig, defTrig)
	}
	if largeItem <= defItem {
		t.Fatalf("24 DIP popup item did not expand: got %g, default %g", largeItem, defItem)
	}
}
