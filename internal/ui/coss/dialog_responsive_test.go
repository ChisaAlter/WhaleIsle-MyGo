package coss

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
)

func TestDialogFooterWrapsAndCloseHasLocalizedSpace(t *testing.T) {
	title := "A long settings heading that needs more than one line"
	for _, locale := range []string{i18n.LocaleZH, "en"} {
		i18n.SetLocale(locale)
		defer i18n.SetLocale(i18n.DefaultLocale)
		open := true
		tt := ui.NewTester(func(c *ui.Context) {
			Dialog(c, &open, DialogOptions{
				Title: title,
				Footer: func() {
					Button(c, "Go back", ButtonOptions{Variant: ButtonOutline}).Width(125)
					Button(c, "Keep editing", ButtonOptions{Variant: ButtonGhost}).Width(125)
					Button(c, "Save changes", ButtonOptions{}).Width(125)
				},
			}, func() { ui.Text(c, "Body") })
		}, 340, 470)
		now := time.Now()
		tt.SetTime(now)
		tt.SetTime(now.Add(time.Second))
		bounds := func(label string) ui.Rect {
			t.Helper()
			r, ok := tt.Find(label)
			if !ok || r.X < 0 || r.X+r.W > 341 {
				t.Fatalf("missing or clipped control %q: %v", label, r)
			}
			return r
		}
		first, last := bounds("Go back"), bounds("Save changes")
		if last.Y <= first.Y {
			t.Fatalf("narrow footer did not wrap: first=%v last=%v", first, last)
		}
		closeLabel := i18n.Pick("关闭", "Close")
		heading, close := bounds(title), bounds(closeLabel)
		if heading.X+heading.W > close.X+1 {
			t.Fatalf("heading %v overlaps the close button %v", heading, close)
		}
		tt.SetSize(768, 470)
		tt.SetTime(now.Add(2 * time.Second))
		tt.Frame()
		wideFirst, _ := tt.Find("Go back")
		wideLast, _ := tt.Find("Save changes")
		if wideLast.Y != wideFirst.Y || wideLast.X <= wideFirst.X {
			t.Fatalf("regular width lost a single ordered action row: %v %v", wideFirst, wideLast)
		}
		if err := tt.Click(closeLabel); err != nil || open {
			t.Fatalf("localized close failed: %v; open=%v", err, open)
		}
	}
}
