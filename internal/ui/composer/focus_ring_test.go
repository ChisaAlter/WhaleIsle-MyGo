package composer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
)

func TestComposerFocusBorderSoftAndInvariant(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scheme design.Scheme
		accent ui.Color
	}{
		{"light-deepseek", design.Light, ui.RGB(65, 118, 230)},
		{"dark-deepseek", design.Dark, ui.RGB(122, 170, 255)},
		{"dark-neutral-gray", design.Dark, ui.Hex("#52525b")},
		{"light-neutral-gray", design.Light, ui.Hex("#52525b")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := design.Resolve(tc.scheme, tc.accent, ui.Color{})
			got := composerCardBorder(&tok, true)
			want := tok.InputFocusBorder()
			if got != want {
				t.Fatalf("focused border=%v want InputFocusBorder=%v", got, want)
			}
			if tc.scheme == design.Dark && got.B-got.R > 18 {
				t.Fatalf("dark focused border %v stays overly blue", got)
			}
			bg := design.Base(tc.scheme).Background
			if c := design.Contrast(got.Over(bg), bg); c < 3.0 {
				t.Fatalf("focused border %v contrast on %v = %.2f < 3.0", got, bg, c)
			}
			resting := composerCardBorder(&tok, false)
			if resting != tok.Input {
				t.Fatalf("resting border=%v want t.Input=%v", resting, tok.Input)
			}
		})
	}
}

func TestComposerFocusZeroShiftAndRefinedHalo(t *testing.T) {
	for _, dark := range []bool{false, true} {
		d := NewDraftState("")
		tt := ui.NewTester(func(c *ui.Context) {
			if dark {
				c.SetTheme(ui.DarkTheme())
			} else {
				c.SetTheme(ui.LightTheme())
			}
			ui.Column(c).Fill().Background(design.For(c).Background).Padding(24).Children(func() {
				View(c, Model{
					State:      d,
					Draft:      &d.Text,
					SystemDark: dark,
				})
			})
		}, 520, 220)
		if dark {
			tt.SetDark(true)
		}
		tt.Frame()
		tt.Frame()
		ui.AssertHoverFocusZeroShift(t, tt)
	}
}
