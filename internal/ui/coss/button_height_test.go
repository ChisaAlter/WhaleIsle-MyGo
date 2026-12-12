package coss

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestButtonHeightOverrideAndFlexibleHeight(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			Button(c, "", ButtonOptions{
				Variant: ButtonGhost,
				Size:    ButtonMD,
				Label:   "compact-override",
			}).Width(20).Height(20)
			Button(c, "", ButtonOptions{
				Variant:        ButtonGhost,
				Size:           ButtonXS,
				Label:          "flexible-tall",
				FlexibleHeight: true,
				Content: func() {
					ui.Box(c).Width(40).Height(38)
				},
			}).MinHeight(26)
		})
	}, 300, 200)

	compact, ok := tt.Find("compact-override")
	if !ok {
		t.Fatal("compact-override button not found")
	}
	if compact.H != 20 {
		t.Fatalf("compact-override height = %g, want 20", compact.H)
	}

	flexible, ok := tt.Find("flexible-tall")
	if !ok {
		t.Fatal("flexible-tall button not found")
	}
	if flexible.H < 38 {
		t.Fatalf("flexible-tall height = %g, want >= 38", flexible.H)
	}
}
