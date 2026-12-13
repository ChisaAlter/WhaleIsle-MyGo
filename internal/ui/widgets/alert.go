package widgets

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// AlertOptions describes an Alert.
type AlertOptions struct {
	// ID keys the alert's own state, so a collapsed detail stays collapsed
	// while the same failure is shown again.
	ID string
	// Message is what failed, in the product's words, and what to do next. An
	// empty Message draws nothing.
	Message string
	// Detail is the failure's own text, behind 详情 and never in the sentence.
	Detail string
	// Action labels a button that tries the failed step again; no button shows
	// without one. The caller owns the retry, and the alert clears when the
	// failure does.
	Action   string
	OnAction func()
	// Dismiss labels a button that clears the failure the caller already
	// reported; no button shows without one.
	Dismiss   string
	OnDismiss func()
}

// Alert shows a failure where it happened: a row in the page that carries the
// reason and the next step, not a toast over the content. The caller renders it
// in the row, panel or dialog whose action failed, and clears it by passing an
// empty Message once the failure is gone.
//
// The raw failure text never stands in as the sentence: Detail holds it behind
// a 详情 disclosure, and the log keeps it as well.
func Alert(c *ui.Context, o AlertOptions) {
	if o.Message == "" {
		return
	}
	t := c.Theme()
	box := ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Padding(design.Sp(2.5), design.Sp(3)).Radius(design.RadiusMD).
		Border(0.5, t.Danger.Alpha(0.4)).Background(t.Danger.Alpha(0.07))
	if o.ID != "" {
		box.Key("alert/" + o.ID)
	}
	box.Label(o.Message)
	open := ui.Local(box, "detail", func() bool { return false })
	box.Children(func() {
		iconBox := theme.InterfaceSize(24)
		iconGlyph := theme.InterfaceSize(15)
		msgSize := theme.InterfaceSize(13)
		msgLine := theme.InterfaceSize(20)
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2.5)).AlignItems(ui.Start).Children(func() {
			ui.Box(c).Size(iconBox, iconBox).Shrink(0).Radius(iconBox / 2).Center().Background(t.Danger.Alpha(0.12)).Children(func() {
				ui.Icon(c, alertErrorIcon).Size(iconGlyph, iconGlyph).TextColor(t.Danger).Label(i18n.Pick("错误", "Error"))
			})
			ui.Text(c, o.Message).Grow(1).MinWidth(0).FontSize(msgSize).LineHeight(msgLine / msgSize).TextColor(t.Text)
			if o.Detail != "" {
				label := i18n.Pick("详情", "Details")
				if *open {
					label = i18n.Pick("收起", "Hide")
				}
				alertButton(c, label, t.TextMuted, func() { *open = !*open })
			}
			if o.Action != "" && o.OnAction != nil {
				alertButton(c, o.Action, t.Text, o.OnAction)
			}
			if o.Dismiss != "" && o.OnDismiss != nil {
				alertButton(c, o.Dismiss, t.TextMuted, o.OnDismiss)
			}
		})
		if *open && o.Detail != "" {
			detailSize := theme.InterfaceSize(12)
			detailLine := theme.InterfaceSize(18)
			ui.Text(c, o.Detail).FillWidth().MinWidth(0).FontSize(detailSize).LineHeight(detailLine / detailSize).
				TextColor(t.TextMuted).Selectable()
		}
	})
}

// alertButton is the flat control inside an alert: the disclosure and the retry.
func alertButton(c *ui.Context, label string, ink ui.Color, run func()) {
	button := coss.Button(c, "", coss.ButtonOptions{
		Variant:        coss.ButtonGhost,
		Size:           coss.ButtonXS,
		Label:          label,
		FlexibleHeight: true,
		Content: func() {
			ui.Text(c, label).FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(18)).TextColor(ink)
		},
	}).Shrink(0)
	if button.Clicked() {
		run()
	}
}

// alertErrorIcon is the alert's leading semantic marker: a thin triangular
// warning sign in the same currentColor icon language as the rest of the
// native chrome. It is part of the in-place row, not a floating notification.
var alertErrorIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="M8 2.3c.48 0 .91.26 1.14.72l5.02 8.8c.54.94-.1 2.18-1.14 2.18H2.98c-1.05 0-1.69-1.24-1.14-2.18l5.02-8.8c.23-.46.65-.72 1.14-.72Z" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round"/><path d="M8 5.7v3.6" stroke="currentColor" stroke-width="1.2" stroke-linecap="round"/><path d="M8 11.35h.01" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>`))
