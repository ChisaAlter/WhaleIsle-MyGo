package widgets

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// The metrics of a setting row: a title at 14/22 over a description at 12/18,
// 16 DIPs of room above and below, a control column and a hairline between
// rows, as the design system's settings pages do.
const (
	settingRowTitleSize = 14
	settingRowTitleLine = 22
	settingRowDescSize  = 12
	settingRowDescLine  = 18
	settingRowPadding   = 16
	settingRowControl   = 180
	settingRowGap       = 24
	// settingRowStackWidth is the width under which the control moves below
	// the text, as a settings page gets narrow.
	settingRowStackWidth = 420
)

// SettingRowOptions describes a SettingRow.
type SettingRowOptions struct {
	// Title is the setting's name, 14 DIPs over a 22 DIP line.
	Title string
	// Description is the line under the title that says what the setting
	// does, 12 DIPs over 18.
	Description string
	// Control builds the control on the right, in a column of its own: a
	// Switch, a Select, a text field or a button. It moves below the text
	// when the row is narrower than 420 DIPs.
	Control func()
	// Last drops the row's separator, at the end of a group.
	Last bool
}

// SettingRow lays out one setting as a row: the title and its description on
// the left, the control on the right, 16 DIPs of room above and below and a
// hairline under it that Last drops at the end of a group. It is the one row
// layout settings pages use, so that every setting reads alike:
//
//	widgets.SettingRow(c, widgets.SettingRowOptions{
//		Title:       labels.Theme,
//		Description: labels.ThemeHint,
//		Control: func() {
//			ui.Select(c, &app.theme, themes).Label(labels.Theme)
//		},
//		Last: true,
//	})
func SettingRow(c *ui.Context, o SettingRowOptions) ui.Element {
	t := c.Theme()
	titleSize := theme.InterfaceSize(settingRowTitleSize)
	titleLine := theme.InterfaceSize(settingRowTitleLine)
	descSize := theme.InterfaceSize(settingRowDescSize)
	descLine := theme.InterfaceSize(settingRowDescLine)
	stackWidth := max(float32(settingRowStackWidth), theme.InterfaceSize(settingRowStackWidth))
	root := ui.Column(c).FillWidth().MinWidth(0).Gap(0)
	width := root.Bounds().W
	if width <= 0 {
		width, _ = c.Size()
	}
	stacked := width < stackWidth
	root.Draw(func(_ *ui.Painter, r ui.Rect) {
		// Only invalidate when measured width crosses the stacking breakpoint.
		if o.Control != nil && r.W > 0 && (r.W < stackWidth) != stacked {
			c.Invalidate()
		}
	})
	root.Children(func() {
		text := func() {
			column := ui.Column(c).MinWidth(0).Gap(design.Sp(1))
			if o.Control != nil && !stacked {
				column.Grow(1)
			} else {
				column.FillWidth()
			}
			column.Children(func() {
				ui.Text(c, o.Title).FillWidth().FontSize(titleSize).
					LineHeight(titleLine / titleSize).TextColor(t.Text)
				if o.Description != "" {
					ui.Text(c, o.Description).FillWidth().FontSize(descSize).
						LineHeight(descLine / descSize).TextColor(t.TextMuted)
				}
			})
		}
		control := func() {
			if o.Control == nil {
				return
			}
			column := ui.Box(c).MinWidth(0).Gap(design.Sp(1.5))
			if !stacked {
				column.MinWidth(settingRowControl).Shrink(0)
			} else {
				column.FillWidth()
			}
			column.Children(o.Control)
		}
		build := func() {
			text()
			control()
		}
		if o.Control != nil && !stacked {
			ui.Row(c).FillWidth().MinWidth(0).Gap(settingRowGap).Padding(settingRowPadding, 0).
				AlignItems(ui.Center).Children(build)
		} else {
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2.5)).Padding(design.Sp(3.5), 0).Children(build)
		}
		if !o.Last {
			design.Hairline(c, false, t.Border)
		}
	})
	return root
}
