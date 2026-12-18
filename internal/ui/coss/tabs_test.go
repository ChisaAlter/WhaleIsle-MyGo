package coss

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
)

// CJK labels must size to their measured width in every parent shape: the
// grow distribution previously collapsed tabs in content-sized parents
// (rows) and ellipsized 工作条目 to 工作... even at generous widths.
func TestTabsCJKLabelsNeverEllipsize(t *testing.T) {
	wraps := map[string]func(c *ui.Context, inner func()){
		"column": func(c *ui.Context, inner func()) {
			ui.Column(c).FillWidth().Children(func() { inner() })
		},
		"row-fill": func(c *ui.Context, inner func()) {
			ui.Row(c).FillWidth().Padding(design.Sp(2), 0, 0, 0).Children(func() { inner() })
		},
		"row-grow": func(c *ui.Context, inner func()) {
			ui.Row(c).Grow(1).MinWidth(0).Children(func() { inner() })
		},
	}
	for name, wrap := range wraps {
		for _, width := range []int{340, 768} {
			for _, variant := range []TabsVariant{TabsDefault, TabsUnderline} {
				sel := 0
				tt := ui.NewTester(func(c *ui.Context) {
					ui.Box(c).Fill().Children(func() {
						wrap(c, func() {
							Tabs(c, &sel, []string{"概览 1", "工作条目"}, TabsOptions{Variant: variant})
						})
					})
				}, width, 300)
				tt.Frame()
				r, ok := tt.Find("工作条目")
				if !ok {
					t.Errorf("%s width %d variant %d: full label missing (ellipsized)", name, width, variant)
					continue
				}
				// 工作条目 measures 56 DIP at the sm size with the default
				// font stack; anything below 50 means the box was squeezed.
				if r.W < 50 {
					t.Errorf("%s width %d variant %d: label box %.1f squeezed below the measured width", name, width, variant, r.W)
				}
			}
		}
	}
}

// Fill keeps the equal-width segmented strip: tabs spread across the full
// width of the list even in a row parent.
func TestTabsFillSpreadsAcrossWidth(t *testing.T) {
	sel := 0
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			ui.Row(c).FillWidth().Children(func() {
				Tabs(c, &sel, []string{"One", "Two"}, TabsOptions{Fill: true})
			})
		})
	}, 400, 300)
	tt.Frame()
	r, ok := tt.Find("Two")
	if !ok {
		t.Fatal("label missing")
	}
	if r.X < 150 {
		t.Fatalf("fill tabs must spread across the width, second tab at x=%.1f", r.X)
	}
}
