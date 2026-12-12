package chat

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

// TrajectoryLineWrap keeps presentation in the desktop profile. Each newly
// expanded string samples Default; changing it does not rewrite older cards.
type TrajectoryLineWrap struct {
	Default bool
	Changed func(bool)
}

func trajectoryWrappedText(c *ui.Context, body string, fg ui.Color, prefs *TrajectoryLineWrap) {
	trajectoryWrapBody(c, prefs, body != "", func(wrap bool) {
		text := ui.Text(c, body).FontSize(12).TextColor(fg).Selectable()
		if !wrap {
			text.NoWrap()
		}
	})
}

func trajectoryWrapBody(c *ui.Context, prefs *TrajectoryLineWrap, hasText bool, paint func(bool)) {
	if prefs == nil || !hasText {
		paint(true)
		return
	}
	root := ui.Column(c.Key("trajectory-text")).FillWidth().MinWidth(0).Gap(design.Sp(1))
	wrap := ui.Local(root, "wrap", func() bool { return prefs.Default })
	root.Children(func() {
		caption := trajectoryText("折行", "Wrap lines")
		if coss.Button(c, caption, coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Pressed: *wrap}).Clicked() {
			*wrap = !*wrap
			if prefs.Changed != nil {
				prefs.Changed(*wrap)
			}
			c.Invalidate()
		}
		if *wrap {
			paint(true)
		} else {
			ui.ScrollHorizontal(c.Key("unwrapped")).FillWidth().MinWidth(0).Children(func() { paint(false) })
		}
	})
}
