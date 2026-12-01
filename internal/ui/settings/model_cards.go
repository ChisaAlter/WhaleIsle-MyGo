package settings

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// The 0.3.13 Models page is made of three surfaces: a bordered row card per
// provider (the raised layer at 80% with a 0.667 border-l4 stroke, 12 DIP
// corners), a setup card under the row being edited (the selector fill), and
// 36 DIP pill buttons. These helpers carry those recipes for the page.

func modelColors(c *ui.Context) theme.Colors {
	dark := c.Theme().Dark
	return theme.ResolveWithSystem(theme.IDSystem, dark).Active(dark)
}

// modelWell is the raised layer: white in the light half, rgb(35, 35, 36) in the dark one.
// In glass mode it returns the translucent inner card surface so nested cards
// never stack opaque fills over the blurred backdrop.
func modelWell(c *ui.Context) ui.Color {
	t := tk(c)
	if settingsGlassActive(t) {
		fill, _ := settingsGlassInnerCard(t.IsDark())
		return fill
	}
	base := design.SettingsLightSurface
	if c.Theme().Dark {
		base = theme.Color(modelColors(c).Field)
	}
	return chrome.FrostInset(modelColors(c), c.Theme().Dark, base)
}

func modelInputBorder(c *ui.Context) ui.Color { return theme.Color(modelColors(c).BorderL4) }

func modelRowCard(c *ui.Context, key string, content func()) {
	t := tk(c)
	borderW, borderC, fill := float32(.667), modelInputBorder(c), modelWell(c).Alpha(.8)
	if settingsGlassActive(t) {
		borderW = design.BorderWidth / 2
		fill, borderC = settingsGlassInnerCard(t.IsDark())
	}
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Padding(design.Sp(3), design.Sp(4)).Gap(design.Sp(2)).Radius(design.SettingsRadiusCard).
		Border(borderW, borderC).Background(fill).Children(content)
}

func modelSetupCard(c *ui.Context, key string, content func()) {
	t := tk(c)
	card := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Padding(design.Sp(4)).Gap(design.Sp(4)).Radius(design.SettingsRadiusCard)
	if settingsGlassActive(t) {
		fill, borderC := settingsGlassInnerCard(t.IsDark())
		card.Border(design.BorderWidth/2, borderC).Background(fill)
	} else {
		card.Background(theme.Color(modelColors(c).SelectorFill))
	}
	card.Children(content)
}

// modelFieldLabel is the 12/18 medium label above a field, in the secondary ink.
func modelFieldLabel(c *ui.Context, text string) {
	ui.Text(c, text).FillWidth().FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(18)).FontWeight(500).TextColor(theme.Color(modelColors(c).Secondary))
}

// modelPill is the page's button: 36 DIP / 18 radius, or the 28 DIP / 14 radius
// small one, primary (monochrome fill) or outlined.
func modelPill(c *ui.Context, label string, primary, small, disabled bool) ui.Element {
	size := coss.ButtonLG
	if small {
		size = coss.ButtonSM
	}
	variant := coss.ButtonOutline
	if primary {
		variant = coss.ButtonDefault
	}
	return coss.Button(c, label, coss.ButtonOptions{
		Variant:  variant,
		Size:     size,
		Disabled: disabled,
	}).Shrink(0)
}

// modelAddPill is the page's full-width "add" row: the outlined 36 DIP pill with a
// 16 DIP plus before its label.
func modelAddPill(c *ui.Context, label string, disabled bool) ui.Element {
	return coss.Button(c, label, coss.ButtonOptions{
		Variant:  coss.ButtonOutline,
		Size:     coss.ButtonLG,
		Icon:     coss.IconPlus,
		Disabled: disabled,
	}).Label(label).FillWidth().Shrink(0)
}

// modelDisclosure is the editor's "custom settings" fold: a hairline, 12 DIP of
// air, a 28 DIP summary (12/500 secondary ink, 16 DIP chevron) and the body 12
// DIP below it.
func modelDisclosure(c *ui.Context, key, title string, body func()) {
	colors := modelColors(c)
	anchor := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(0)
	open := ui.Local(anchor, "open", func() bool { return false })
	if settingsSearchReveal(c, key) {
		*open = true
	}
	settingsSearchTarget(c, key, title, anchor)
	anchor.Children(func() {
		ui.Box(c).FillWidth().Height(.667).Background(theme.Color(colors.Border))
		ui.Box(c).FillWidth().Height(12)
		icon := coss.IconChevronRight
		if *open {
			icon = coss.IconChevronDown
		}
		toggle := coss.Button(c, title, coss.ButtonOptions{
			Variant: coss.ButtonGhost,
			Size:    coss.ButtonSM,
			Icon:    icon,
		}).Label(title).AlignSelf(ui.Start)
		if toggle.Clicked() {
			*open = !*open
		}
		if *open {
			ui.Box(c).FillWidth().Height(12)
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).Children(body)
		}
	})
}
