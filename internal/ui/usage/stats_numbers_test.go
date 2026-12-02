package usage

import (
	"github.com/egoist/mygo/ui"
	"testing"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/i18n"
)

// TestFormatCompactTokens pins the dashboard's number format: counts stay
// readable at a glance instead of printing every digit.
func TestFormatCompactTokens(t *testing.T) {
	cases := []struct {
		value float64
		want  string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1.0K"},
		{1500, "1.5K"},
		{12400, "12.4K"},
		{999999, "1000K"},
		{12400000, "12.4M"},
		{77700000, "77.7M"},
		{1200000000, "1.2B"},
	}
	for _, tc := range cases {
		if got := formatCompactTokens(tc.value); got != tc.want {
			t.Fatalf("formatCompactTokens(%v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestFormatGroupedIntAndAccountStatusText(t *testing.T) {
	if got := formatGroupedInt(998603205); got != "998,603,205" {
		t.Fatalf("formatGroupedInt = %q, want 998,603,205", got)
	}
	if got := formatGroupedInt(999); got != "999" {
		t.Fatalf("formatGroupedInt(999) = %q", got)
	}
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	i18n.SetLocale(i18n.LocaleZH)
	if got := accountStatusText("signed-out"); got != "未登录" {
		t.Fatalf("zh signed-out = %q", got)
	}
	i18n.SetLocale(i18n.LocaleEN)
	if got := accountStatusText("signed-out"); got != "Signed out" {
		t.Fatalf("en signed-out = %q", got)
	}
}

func TestUsageEmptyCardFillsParentWidth(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			coss.Empty(c, coss.EmptyOptions{Key: "empty-test", Title: "Empty title", Description: "Empty body"}, nil)
		})
	}, 800, 400)
	r, ok := tt.Find("Empty title")
	if !ok {
		t.Fatal("empty title missing")
	}
	if r.X < 250 {
		t.Fatalf("coss.Empty did not expand and center inside 800px parent: title rect=%+v", r)
	}
}
