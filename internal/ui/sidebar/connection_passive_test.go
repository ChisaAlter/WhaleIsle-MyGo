package sidebar

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
)

func TestConnectionInProgressHasNoRetryGesture(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	for _, tc := range []struct{ lang, label string }{{i18n.LocaleZH, "正在连接…"}, {i18n.LocaleEN, "Connecting…"}} {
		t.Run(tc.lang, func(t *testing.T) {
			i18n.SetLocale(tc.lang)
			tt := ui.NewTester(func(c *ui.Context) { connectionStatusSeat(c, Model{}, "connecting") }, 60, 60)
			if !tt.HasText(tc.label) {
				t.Fatalf("missing passive status: %v", tt.Texts())
			}
			for _, el := range tt.Interactives() {
				if slices.Contains(el.Kinds, "click") {
					t.Fatal("in-progress dial still offers a retry click")
				}
			}
		})
	}
}
