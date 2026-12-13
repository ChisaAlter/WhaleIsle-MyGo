// Package planpreview renders read-only plan Markdown without opening a webview
// or executing anything embedded in the reviewed document.
package planpreview

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/markdown"
)

// Style uses the current conversation colors.
type Style struct{ FG, Muted, Accent, Field, Border ui.Color }

// View presents the complete document in an independently scrollable reader.
// Only disclosure state is UI-local; document contents always come from the
// current session snapshot or exact pending request, never a global cache.
func View(c *ui.Context, key, title, source string, initiallyOpen bool, style Style) {
	box := ui.Column(c.Key(key)).FillWidth().Gap(design.Sp(1.5)).Padding(design.Sp(2.5)).Background(style.Field).Border(1, style.Border).Radius(design.RadiusMD).Label(Text("计划卡片", "Plan card"))
	open := ui.Local(box, "plan-document-open", func() bool { return initiallyOpen })
	box.Children(func() {
		ui.Row(c).FillWidth().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(fonttheme.InterfaceSize(13)).Bold().TextColor(style.FG).Grow(1)
			label := Text("阅读计划", "Read plan")
			if *open {
				label = Text("收起文档", "Collapse document")
			}
			if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
				*open = !*open
			}
			if coss.Button(c, Text("复制文档", "Copy document"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Clicked() {
				mygo.Clipboard.WriteText(source)
			}
		})
		ui.Text(c, Text("只读计划文档", "Read-only plan document")+" · "+LocaleText("preview.document")).FontSize(fonttheme.InterfaceSize(11)).TextColor(style.Muted)
		if *open {
			ui.Scroll(c.Key(key + "-reader")).FillWidth().Height(280).Children(func() {
				ui.Column(c).FillWidth().Padding(design.Sp(2)).Children(func() {
					markdown.View(c, source, markdown.Style{FontSize: 14, FG: style.FG, Muted: style.Muted, Accent: style.Accent, CodeBG: style.Field})
				})
			})
		}
	})
}

// PreviewStatusView renders a localized plan preview status/error notice.
func PreviewStatusView(c *ui.Context, status string, style Style) {
	ui.Column(c).FillWidth().Gap(design.Sp(1)).Padding(design.Sp(2.5)).Background(style.Field).Border(1, style.Border).Radius(design.RadiusMD).Children(func() {
		ui.Text(c, LocaleText("preview.title")+" · "+LocaleText("preview.document")).FontSize(fonttheme.InterfaceSize(11)).TextColor(style.Muted)
		ui.Text(c, StatusMessage(status)).FontSize(fonttheme.InterfaceSize(13)).TextColor(style.FG)
	})
}

// Text selects the active UI locale for the small standalone plan surface.
func Text(zh, en string) string {
	return i18n.Pick(zh, en)
}
