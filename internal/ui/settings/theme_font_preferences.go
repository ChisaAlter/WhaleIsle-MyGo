package settings

import (
	"fmt"
	"strconv"
	"strings"

	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

type themeLibraryDeletion struct {
	editor *theme.Editor
	id     string
	record string
	owner  uint64
}

// A dialog from an older editor, or for a theme replaced while it was open,
// cannot delete the new record that happens to occupy the same card.
func themeDeletionBlocked(e *theme.Editor) bool {
	return e == nil || e.OnSave == nil || e.Pending != nil && e.Pending()
}

func (d themeLibraryDeletion) current(e *theme.Editor) (theme.Family, bool) {
	if themeDeletionBlocked(e) || d.editor != e || d.id == "" || d.owner != e.OwnerRevision() {
		return theme.Family{}, false
	}
	for _, family := range e.Saved.Custom {
		if family.ID == d.id && theme.SerializeFamily(family) == d.record {
			return family, true
		}
	}
	return theme.Family{}, false
}

func themeLibraryPane(c *ui.Context, e *theme.Editor, colors theme.Colors, fg, muted ui.Color) {
	if e == nil {
		return
	}
	// Installed ThemeLibrary / AppearanceSection.module.css: the library is
	// one 12px-spaced group. A pane's row spacing must not also enter the grid.
	library := ui.Column(c.Key("theme-library")).FillWidth().MinWidth(0).Gap(design.Sp(3))
	deletion := ui.Local(library, "pending-deletion", func() themeLibraryDeletion { return themeLibraryDeletion{} })
	settingsSearchTarget(c, "theme-library", providerCopy("主题", "Theme"), library)
	library.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(3)).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, providerCopy("主题", "Themes")).Shrink(0).SingleLine().FontSize(theme.InterfaceSize(16)).FixedLineHeight(theme.InterfaceSize(24)).FontWeight(500).TextColor(fg)
			ui.Row(c).Shrink(0).Wrap().Gap(design.Sp(2)).Children(func() {
				if widgets.Button(c, colors, providerCopy("创建主题", "Create theme"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonMedium, Disabled: e.OnSave == nil}).Clicked() {
					e.StartFamily(e.Saved.DuplicateFamily(e.Saved.Family(e.Saved.Dark)))
				}
				importDisabled := e.OnSave == nil || e.OnImport == nil
				importButton := widgets.Button(c, colors, providerCopy("导入主题", "Import theme"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonMedium, Disabled: importDisabled})
				if importDisabled {
					importButton.Tooltip(providerCopy("此构建未接入主题文件导入", "Theme file import is not wired in this build"))
				}
				if !importDisabled && importButton.Clicked() {
					e.OnImport(func(raw string, err error) {
						if err != nil {
							e.Status = errcopy.Sentence(err)
						} else if raw != "" {
							e.ImportLibraryFamily(raw)
						}
					})
				}
			})
		})
		gridWrap := ui.Column(c.Key("theme-grid-wrap")).FillWidth().MinWidth(0)
		width := settingsContentWidth(c, gridWrap, 0)
		columns := themeGridColumns(width)
		gridWrap.Draw(func(_ *ui.Painter, bounds ui.Rect) {
			if themeGridColumns(bounds.W) != columns {
				c.Invalidate()
			}
		})
		families := e.Saved.Families()
		if e.Selected == "" {
			gridWrap.Memo(themeGridMemoKey(c, e, colors, columns, families))
		}
		gridWrap.Children(func() {
			dark := c.Theme().Dark
			radius := themeLibraryRadius(e.Draft, dark)
			border := chrome.Color(colors.BorderL1)
			hoverBorder := chrome.Color(colors.Border)
			surface := themeLibrarySurface(colors, dark)
			brand := themeLibraryBrand(colors, dark)
			grid := ui.Grid(c.Key("theme-grid")).FillWidth().MinWidth(0).Gap(design.Sp(3.5))
			grid.Columns(columns).Children(func() {
				for _, f := range families {
					family := f
					currentLight := e.Draft.Light == family.ID
					currentDark := e.Draft.Dark == family.ID
					card := ui.Column(c.Key("theme-card-"+family.ID)).Label(providerCopy("主题卡片 ", "Theme card ")+family.LocalizedName()).MinWidth(0).Gap(0).Radius(radius).Clip().Border(.5, border).Background(surface)
					hovered := card.Hovered()
					if hovered {
						card.BorderColor(hoverBorder).Shadow(0, 6, 20, 0, design.SettingsThemeCardHoverShadow)
					}
					actionsVisible := hovered || card.FocusWithin()
					card.Children(func() {
						ui.Row(c).FillWidth().Height(88).Children(func() {
							themePreviewHalf(c, family, family.Light, "light", currentLight, e.OnSave == nil, brand, radius, func() {
								e.SelectThemeHalf(false, family.ID)
							})
							themePreviewHalf(c, family, family.Dark, "dark", currentDark, e.OnSave == nil, brand, radius, func() {
								e.SelectThemeHalf(true, family.ID)
							})
						})
						ui.Row(c.Key("theme-foot-"+family.ID)).Label(providerCopy("主题页脚 ", "Theme footer ")+family.LocalizedName()).FillWidth().MinWidth(0).MinHeight(54.5).Wrap().Gap(design.Sp(2)).Padding(design.Sp(4.75), design.Sp(3), design.Sp(2), design.Sp(3)).AlignItems(ui.Center).
							BorderWidth(.5, 0, 0, 0).BorderColor(border).Children(func() {
							ui.Text(c, family.LocalizedName()).Grow(1).MinWidth(0).SingleLine().Tooltip(family.LocalizedName()).FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(18)).TextColor(fg)
							actions := ui.Row(c).Gap(design.Sp(0.5))
							if !actionsVisible {
								actions.Opacity(0)
							}
							actions.Children(func() {
								if themeFamilyAction(c, family, "duplicate", providerCopy("复制主题", "Duplicate theme"), "+", e.OnSave == nil) {
									e.StartFamily(e.Draft.DuplicateFamily(family))
								}
								for _, custom := range e.Draft.Custom {
									if custom.ID != family.ID {
										continue
									}
									if themeFamilyAction(c, family, "edit", providerCopy("编辑主题", "Edit theme"), "✎", e.OnSave == nil) {
										e.StartFamily(family)
									}
									if themeFamilyAction(c, family, "export", providerCopy("导出主题", "Export theme"), "↗", false) {
										c.WriteClipboard(theme.SerializeFamily(family))
									}
									if themeFamilyAction(c, family, "delete", providerCopy("删除主题", "Delete theme"), "×", themeDeletionBlocked(e)) {
										*deletion = themeLibraryDeletion{editor: e, id: family.ID, record: theme.SerializeFamily(family), owner: e.OwnerRevision()}
									}
									break
								}
							})
						})
					})
				}
			})
		})
	})

	themeCustomEditor(c, e, fg, muted)
	themeEditorFeedbackKey(c, e, "theme-library-error")
	target := *deletion
	if target.id == "" {
		return
	}
	family, current := target.current(e)
	if !current {
		*deletion = themeLibraryDeletion{}
		return
	}
	ConfirmDialog(c, ConfirmOptions{
		Title:        providerCopy("删除此主题？", "Delete this theme?"),
		Body:         fmt.Sprintf(providerCopy("将移除「%s」。若浅色或深色模式正在使用它，该模式将恢复默认主题。", "“%s” will be removed. If light or dark mode uses it, that mode will return to its default theme."), family.LocalizedName()),
		ConfirmLabel: providerCopy("删除", "Delete"),
		Danger:       true,
		OnCancel:     func() { *deletion = themeLibraryDeletion{} },
		OnConfirm: func() {
			*deletion = themeLibraryDeletion{}
			if _, valid := target.current(e); valid {
				e.DeleteFamily(target.id)
			}
		},
	})
}

func themeGridColumns(width float32) int {
	return max(1, int((width+14)/214)) // repeat(auto-fill, minmax(200px, 1fr))
}

func themeGridMemoKey(c *ui.Context, e *theme.Editor, colors theme.Colors, columns int, families []theme.Family) uint64 {
	t := tk(c)
	k := newMemoKey(design.Revision()).u(theme.Revision()).s(i18n.Locale()).
		b(t.Glass, t.IsDark(), chrome.BackdropActive(), c.Theme().Dark, e.OnSave != nil, themeDeletionBlocked(e)).
		u(e.OwnerRevision()).
		u(uint64(columns)).u(uint64(len(families))).u(uint64(len(e.Draft.Custom))).
		f(float64(themeLibraryRadius(e.Draft, c.Theme().Dark))).
		s(e.Draft.Light, e.Draft.Dark, colors.BorderL1, colors.Border, colors.Field, colors.BrandPrimary)
	for _, f := range families {
		k.s(f.ID, f.LocalizedName(), f.Light.Background, f.Light.Foreground, f.Light.Accent, f.Dark.Background, f.Dark.Foreground, f.Dark.Accent)
	}
	for _, custom := range e.Draft.Custom {
		k.s(custom.ID)
	}
	return k.sum()
}

func themeFamilyAction(c *ui.Context, family theme.Family, action, label, glyph string, disabled bool) bool {
	button := coss.Button(c, glyph, coss.ButtonOptions{
		Variant:  coss.ButtonGhost,
		Size:     coss.ButtonIconXS,
		Label:    label + " " + family.LocalizedName(),
		Disabled: disabled,
		Key:      "theme-" + action + "-" + family.ID,
		Content: func() {
			kText(c, glyph, design.TextXS, design.WeightMedium, tk(c).MutedForeground).PassThrough()
		},
	}).Tooltip(label)
	return button.Clicked() && !disabled
}

// The selected half determines library chrome, while each miniature paints its
// own seed. Radius overrides remain attached to custom copies of a skin.
func themeLibraryRadius(p theme.Preferences, dark bool) float32 {
	id := p.Light
	if dark {
		id = p.Dark
	}
	seed := p.Family(id).Light
	if dark {
		seed = p.Family(id).Dark
	}
	if raw := seed.Overrides["--dsw-radius-button-sm"]; raw != "" {
		if v, err := strconv.ParseFloat(strings.TrimSuffix(raw, "px"), 32); err == nil && v >= 0 && v <= 64 {
			return float32(v)
		}
	}
	return 14
}

func themeLibraryBrand(colors theme.Colors, dark bool) ui.Color {
	p := theme.RenderPreferences()
	id := p.Light
	if dark {
		id = p.Dark
	}
	family := p.Family(id)
	seed := family.Light
	if dark {
		seed = family.Dark
	}
	if value := seed.Overrides["--dsw-alias-brand-primary"]; value != "" {
		return chrome.Color(value)
	}
	if family.ID != "deepseek" {
		return chrome.Color(seed.Accent)
	}
	return chrome.Color(colors.BrandPrimary)
}

func themeLibrarySurface(colors theme.Colors, dark bool) ui.Color {
	// The default native Field has historically represented module-platform;
	// ThemeLibrary explicitly asks for bg-layer-1, which is white in light mode.
	if !dark && colors.Field == design.SettingsDefaultLightFieldHex {
		return design.SettingsLightSurface
	}
	return chrome.Color(colors.Field)
}

func themeColorLuma(col ui.Color) float32 {
	return 0.299*float32(col.R) + 0.587*float32(col.G) + 0.114*float32(col.B)
}

func themeColorDistance(a, b ui.Color) int {
	dr := int(a.R) - int(b.R)
	if dr < 0 {
		dr = -dr
	}
	dg := int(a.G) - int(b.G)
	if dg < 0 {
		dg = -dg
	}
	db := int(a.B) - int(b.B)
	if db < 0 {
		db = -db
	}
	return dr + dg + db
}

// themePreviewSelectionColors keeps the selected badge, ring, and checkmark
// legible on both light and dark preview halves even when dark-mode BrandPrimary
// is near-white.
func themePreviewSelectionColors(brand, bg, ink, seedAccent ui.Color) (badgeBg, checkInk ui.Color) {
	badgeBg = brand
	if themeColorDistance(badgeBg, bg) < 120 {
		if themeColorDistance(seedAccent, bg) >= 120 {
			badgeBg = seedAccent
		} else {
			badgeBg = ink
		}
	}
	checkInk = design.SettingsCheckmarkLight
	if themeColorLuma(badgeBg) > 155 {
		if themeColorLuma(bg) < themeColorLuma(ink) {
			checkInk = bg
		} else {
			checkInk = ink
		}
	}
	return badgeBg, checkInk
}

// themePreviewHalf keeps its pressed semantics without inheriting MyGo's button
// layout or face. The installed preview is 88px high with a per-half inset ring.
func themePreviewHalf(c *ui.Context, family theme.Family, seed theme.Seed, scheme string, current, disabled bool, brand ui.Color, radius float32, onPick func()) {
	bg := chrome.Color(seed.Background)
	ink := chrome.Color(seed.Foreground)
	seedAccent := chrome.Color(seed.Accent)
	badgeBg, checkInk := themePreviewSelectionColors(brand, bg, ink, seedAccent)
	root := ui.ButtonBase(c.Key("theme-half-"+family.ID+"-"+scheme)).Label(family.LocalizedName()+" "+scheme).
		Basis(0).Grow(1).MinWidth(0).Height(88).Padding(design.Sp(2.5), design.Sp(3)).BorderWidth(0).
		Selected(current).Background(bg).TextColor(ink).
		AlignItems(ui.Stretch).FocusRing(false).Disabled(disabled)
	if scheme == "light" {
		root.Radius(radius, 0, 0, 0)
	} else {
		root.Radius(0, radius, 0, 0)
	}
	if disabled {
		root.Opacity(.4)
	}
	root.Children(func() {
		ui.Column(c).FillWidth().Grow(1).MinWidth(0).MinHeight(0).Justify(ui.SpaceBetween).Gap(design.Sp(2)).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(2)).Children(func() {
				ui.Box(c).Label(providerCopy("主题强调色 ", "Theme accent ")+family.LocalizedName()+" "+scheme).Size(16, 16).Shrink(0).Radius(design.RadiusMD).
					Background(seedAccent).Shadow(0, 1, 3, 0, design.SettingsThemeSwatchShadow)
				ui.Column(c).Gap(design.Sp(1)).Children(func() {
					ui.Box(c).Size(44, 5).Shrink(0).Radius(design.SettingsRadiusSwatchBar).Background(ink.Alpha(.45))
					ui.Box(c).Size(28, 5).Shrink(0).Radius(design.SettingsRadiusSwatchBar).Background(ink.Alpha(.25))
				})
			})
			switchText := providerCopy("浅色", "Light")
			if scheme == "dark" {
				switchText = providerCopy("深色", "Dark")
			}
			ui.Row(c).MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Opacity(.75).Children(func() {
				ui.Text(c, switchText).SingleLine().FontSize(theme.InterfaceSize(11)).FixedLineHeight(theme.InterfaceSize(11)).TextColor(ink)
				if (scheme == "dark") == c.Theme().Dark {
					ui.Text(c, providerCopy("当前模式", "Current mode")).Label(providerCopy("主题当前模式 ", "Theme current mode ")+family.LocalizedName()+" "+scheme).
						SingleLine().Padding(design.Sp(0.25), design.Sp(1.25)).Border(0.5, ink.Alpha(0.42)).Radius(design.RadiusFull).FontSize(theme.InterfaceSize(10)).
						FixedLineHeight(theme.InterfaceSize(14)).TextColor(ink).Opacity(.85)
				}
			})
		})
		if current {
			ui.Box(c).Absolute().Top(6).Right(6).Size(16, 16).Radius(design.RadiusMD).Background(badgeBg).Center().PassThrough().Children(func() {
				ui.Text(c, "✓").FontSize(theme.InterfaceSize(10)).FixedLineHeight(theme.InterfaceSize(10)).TextColor(checkInk)
			})
			ring := ui.Box(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).Border(2, badgeBg).PassThrough()
			if scheme == "light" {
				ring.Radius(radius, 0, 0, 0)
			} else {
				ring.Radius(0, radius, 0, 0)
			}
		}
		if root.FocusVisible() {
			ring := ui.Box(c).Absolute().Top(3).Right(3).Bottom(3).Left(3).Border(2, badgeBg).PassThrough()
			if scheme == "light" {
				ring.Radius(max(0, radius-3), 0, 0, 0)
			} else {
				ring.Radius(0, max(0, radius-3), 0, 0)
			}
		}
	})
	if root.Clicked() && !disabled {
		onPick()
	}
}

// themeCustomEditor is the advanced editor for custom theme families, kept out of
// the visual theme grid.
func themeCustomEditor(c *ui.Context, e *theme.Editor, fg, muted ui.Color) {
	if e.Selected == "" {
		return
	}
	ui.Column(c.Key("custom-theme-editor")).FillWidth().Gap(design.Sp(2)).Children(func() {
		for i := range e.Draft.Custom {
			f := &e.Draft.Custom[i]
			if f.ID != e.Selected {
				continue
			}
			kInput(c, &f.Name, coss.InputOptions{Label: providerCopy("主题名称", "Theme name"), Disabled: e.FamilySavePending()})
			if kButton(c, providerCopy("导出主题 JSON", "Export theme JSON")).AlignSelf(ui.Start).Clicked() {
				c.WriteClipboard(theme.SerializeFamily(*f))
			}
			for _, variant := range []struct {
				label string
				seed  *theme.Seed
			}{{providerCopy("浅色", "Light"), &f.Light}, {providerCopy("深色", "Dark"), &f.Dark}} {
				hint := providerCopy("当前显示此模式的预览。", "This half is currently visible in the preview.")
				if (variant.seed == &f.Dark) != c.Theme().Dark {
					hint = providerCopy("切换颜色模式可查看此模式的预览。", "Switch color mode to preview this half.")
				}
				bodyHeading(c, variant.label, hint, fg, muted)
				for _, color := range []struct {
					label string
					value *string
				}{{providerCopy("背景", "Background"), &variant.seed.Background}, {providerCopy("前景", "Foreground"), &variant.seed.Foreground}, {providerCopy("强调色", "Accent"), &variant.seed.Accent}} {
					bodyPreferenceRow(c, "color-"+variant.label+color.label, color.label, "#RRGGBB", fg, muted, func() {
						appearanceColorWell(c, color.value, variant.label+" "+color.label, e.OnSave == nil || e.FamilySavePending(), false)
					})
				}
				contrast := variant.seed.ContrastValue()
				bodyPreferenceRow(c, "contrast-"+variant.label, providerCopy("对比度", "Contrast"), "", fg, muted, func() {
					if coss.Slider(c, &contrast, 0, 100, coss.SliderOptions{
						Step:     1,
						Label:    providerCopy("对比度", "Contrast"),
						Disabled: e.FamilySavePending(),
					}).Changed() {
						variant.seed.Contrast = &contrast
					}
				})
				bodyDisclosure(c, "overrides-"+variant.label, providerCopy("高级颜色覆盖", "Advanced token overrides"), func() {
					for _, key := range []string{"--dsw-alias-bg-base", "--dsw-alias-bg-layer-1", "--dsw-alias-bg-layer-2", "--dsw-alias-bg-overlay", "--dsw-alias-label-primary", "--dsw-alias-label-secondary", "--dsw-alias-brand-primary", "--dsw-alias-state-business-primary", "--dsw-alias-button-info-fill", "--dsw-alias-border-l1", "--dsw-alias-border-l2", "--dsw-specific-sidebar-fill", "--dsw-specific-bubble"} {
						value := variant.seed.Overrides[key]
						if kInput(c, &value, coss.InputOptions{Label: key, Placeholder: "Auto", Disabled: e.FamilySavePending()}).Changed() {
							if variant.seed.Overrides == nil {
								variant.seed.Overrides = map[string]string{}
							}
							if value == "" {
								delete(variant.seed.Overrides, key)
							} else {
								variant.seed.Overrides[key] = value
							}
						}
					}
				})
			}
		}
		if e.Selected != "" {
			e.PreviewSelectedFamily()
			ui.Row(c).Gap(design.Sp(2)).Children(func() {
				if kButtonDisabled(c, providerCopy("取消", "Cancel"), e.FamilySavePending()).Clicked() {
					e.Cancel()
					e.Selected = ""
				}
				saveLabel := providerCopy("保存主题", "Save theme")
				if e.FamilySavePending() {
					saveLabel = providerCopy("正在保存…", "Saving…")
				}
				if kPrimary(c, saveLabel, e.OnSave == nil || e.FamilySavePending()).Clicked() {
					e.SaveSelectedFamily()
				}
			})
		}
	})
}
func bodyFontSizePreference(c *ui.Context, e *theme.Editor, fg, muted ui.Color) {
	if e == nil {
		return
	}
	group := ui.Column(c.Key("general-font-settings")).FillWidth().MinWidth(0).Gap(0)
	open := ui.Local(group, "expanded", func() bool { return false })
	if settingsSearchReveal(c, "general-font-settings") {
		*open = true
	}
	group.Children(func() {
		generalFontSizeRow(c, e, "text", providerCopy("字号大小", "Font size"), providerCopy("仅影响会话内容的字号", "Only affects conversation content"), e.Draft.Chat.Size, 10, 22, open, fg, muted)
		generalFontSizeRow(c, e, "code", providerCopy("代码字号", "Code size"), providerCopy("用于代码块、行内代码与工具输出", "Used for code blocks, inline code, and tool output"), e.Draft.Code.Size, 10, 20, nil, fg, muted)
		generalFontSizeRow(c, e, "terminal", providerCopy("终端字号", "Terminal font size"), providerCopy("用于侧栏终端", "Used for the sidebar terminal"), e.Draft.Terminal.Size, 10, 20, nil, fg, muted)
		if *open {
			generalFontFamilyRow(c, e, "text", providerCopy("文本字体", "Text font"), providerCopy("用于界面与会话正文。多个字体用逗号分隔，留空使用默认", "Used for the interface and conversation text. Separate fonts with commas; leave empty for the default"), e.Saved.Interface.Family, fg, muted)
			generalFontFamilyRow(c, e, "code", providerCopy("代码字体", "Code font"), providerCopy("用于代码块、行内代码与工具输出。多个字体用逗号分隔，留空使用默认", "Used for code blocks, inline code, and tool output. Separate fonts with commas; leave empty for the default"), e.Saved.Code.Family, fg, muted)
			generalFontFamilyRow(c, e, "terminal", providerCopy("终端字体", "Terminal font"), providerCopy("用于侧栏终端。多个字体用逗号分隔，留空使用默认", "Used for the sidebar terminal. Separate fonts with commas; leave empty for the default"), e.Saved.Terminal.Family, fg, muted)
		}

	})
	themeEditorFeedbackKey(c, e, "theme-font-error")
}

func themeEditorFeedback(c *ui.Context, e *theme.Editor) {
	themeEditorFeedbackKey(c, e, "theme-preference-error")
}

func themeEditorFeedbackKey(c *ui.Context, e *theme.Editor, alertKey string) {
	switch e.Status {
	case "", i18n.T(i18n.KeyThemeEditorSaved), i18n.T(i18n.KeyThemeEditorSaving), i18n.T(i18n.KeyThemeEditorPreview), i18n.T(i18n.KeyThemeEditorRestored):
		return
	}
	settingsAlert(c, alertKey, true, e.Status, e.StatusDetail)
}

func generalFontRow(c *ui.Context, key, title, hint string, fg, muted ui.Color, control func()) {
	row := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(0)
	settingsSearchTarget(c, key, title, row)
	row.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Padding(design.Sp(4), 0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Padding(0, design.Sp(12), 0, 0).Gap(design.Sp(1)).Children(func() {
				ui.Text(c, title).FillWidth().FontSize(theme.InterfaceSize(14)).FixedLineHeight(theme.InterfaceSize(22)).TextColor(fg)
				ui.Text(c, hint).FillWidth().FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(18)).TextColor(muted)
			})
			control()
		})
		design.Hairline(c, false, tk(c).Border)
	})
}

func generalFontSizeRow(c *ui.Context, e *theme.Editor, role, title, hint string, value, lo, hi float32, open *bool, fg, muted ui.Color) {
	generalFontRow(c, "general-size-"+role, title, hint, fg, muted, func() {
		ui.Row(c).Shrink(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			pill := chrome.FrostSurface(ui.Row(c).Width(88).Height(36), theme.Default().ActiveFor(c, c.Theme().Dark), c.Theme().Dark, c.Theme().Surface, 12).Center()
			pill.Children(func() {
				ui.Text(c, fmt.Sprintf("%.0f", value)).FontSize(theme.InterfaceSize(14)).FixedLineHeight(theme.InterfaceSize(22)).FontFeatures("tnum").TextColor(fg)
				ui.Text(c, " px").FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(22)).TextColor(muted)
				arrows := ui.Column(c).Absolute().Right(6).Top(5).Gap(design.Sp(0.5))
				if !pill.Hovered() && !pill.FocusWithin() {
					arrows.Opacity(0)
				}
				arrows.Children(func() {
					for _, direction := range []int{1, -1} {
						label := providerCopy("增大", "Increase") + " " + title
						disabled := value >= hi
						if direction < 0 {
							label = providerCopy("减小", "Decrease") + " " + title
							disabled = value <= lo
						}
						btnDisabled := e.OnSave == nil || disabled
						button := ui.ButtonBase(c.Key(label)).Label(label).Tooltip(label).Size(17, 12).Padding(0).Radius(design.RadiusSM).BorderWidth(0).Background(ui.Transparent).Center().Cursor(ui.CursorPointer).Disabled(btnDisabled)
						if !btnDisabled && (button.Hovered() || button.Pressed()) {
							button.Background(tk(c).Accent)
						}
						button.Children(func() {
							icon := ui.Icon(c, bodyIcon("down")).Size(9, 9).TextColor(fg).PassThrough()
							if direction > 0 {
								icon.Rotate(180)
							}
						})
						if button.Clicked() {
							e.SaveFontSize(role, min(hi, max(lo, value+float32(direction))))
							c.Invalidate()
						}
					}
				})
			})
			if open != nil {
				moreLabel := providerCopy("更多字体设置", "More font settings")
				button := coss.Button(c, "", coss.ButtonOptions{
					Variant: coss.ButtonGhost,
					Size:    coss.ButtonIconXS,
					Label:   moreLabel,
					Content: func() {
						icon := ui.Icon(c, bodyIcon("down")).Size(12, 12).TextColor(muted).PassThrough()
						if *open {
							icon.Rotate(180)
						}
					},
				}).Tooltip(moreLabel)
				if button.Clicked() {
					if *open {
						e.FlushGeneralFontEdits(true)
					}
					*open = !*open
				}
			}
		})
	})
}

func generalFontFamilyRow(c *ui.Context, e *theme.Editor, role, title, hint, saved string, fg, muted ui.Color) {
	generalFontRow(c, "general-family-"+role, title, hint, fg, muted, func() {
		anchor := ui.Column(c).Width(240).Shrink(1).MinWidth(0)
		type familyDraft struct {
			Value, Base string
			Focused     bool
		}
		draft := ui.Local(anchor, "family-draft", func() familyDraft { return familyDraft{Value: e.GeneralFontFamily(role), Base: saved} })
		if draft.Base != saved {
			draft.Value, draft.Base = saved, saved
		}
		commit := func() {
			if e.OnSave != nil && e.CommitGeneralFontEdit(role) {
				c.Invalidate()
			}
		}
		anchor.Children(func() {
			input := kInput(c, &draft.Value, coss.InputOptions{
				Label:       title,
				Placeholder: providerCopy("默认", "Default"),
				Disabled:    e.OnSave == nil,
			}).OnSubmit(commit)
			input.OnChange(func() {
				units := 0
				for at, r := range draft.Value {
					units++
					if r > 0xffff {
						units++
					}
					if units > 200 {
						draft.Value = draft.Value[:at]
						break
					}
				}
				e.QueueGeneralFontEdit(role, draft.Value)
			})
			if draft.Focused && !input.Focused() && !input.Composing() {
				commit()
			}
			draft.Focused = input.Focused()
		})
	})
}

// typographyField is one AppearanceSection .field: a muted 14 DIP label, the
// control, then an optional hint, stacked across the block's width.
func typographyField(c *ui.Context, key, label, hint string, muted ui.Color, control func()) {
	field := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(design.Sp(1.5))
	settingsSearchTarget(c, key, label, field)
	field.Children(func() {
		ui.Text(c, label).FillWidth().FontSize(theme.InterfaceSize(14)).FixedLineHeight(theme.InterfaceSize(22)).TextColor(muted)
		control()
		if hint != "" {
			ui.Text(c, hint).FillWidth().FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(18)).TextColor(muted)
		}
	})
}

func typographyFontField(c *ui.Context, e *theme.Editor, key, label, hint, role string, f *theme.FontPreference, muted ui.Color) {
	typographyField(c, key, label, hint, muted, func() {
		anchor := ui.Column(c).FillWidth().MinWidth(0)
		type familyDraft struct {
			Value, Base string
			Focused     bool
			Dirty       bool
		}
		draft := ui.Local(anchor, "typography-family-draft", func() familyDraft {
			return familyDraft{Value: f.Family, Base: f.Family}
		})
		if draft.Base != f.Family {
			draft.Value, draft.Base, draft.Dirty = f.Family, f.Family, false
		}
		commit := func() {
			if !draft.Dirty || e.OnSave == nil {
				return
			}
			next := *f
			next.Family = draft.Value
			if e.SaveAppearanceFont(role, next) {
				draft.Value, draft.Base, draft.Dirty = f.Family, f.Family, false
				c.Invalidate()
			}
		}
		anchor.Children(func() {
			input := kInput(c, &draft.Value, coss.InputOptions{
				Label:       label,
				Placeholder: providerCopy("系统默认", "System default"),
				Disabled:    e.OnSave == nil,
			}).OnSubmit(commit)
			if input.Changed() {
				draft.Dirty = true
			}
			if draft.Focused && !input.Focused() && !input.Composing() {
				commit()
			}
			draft.Focused = input.Focused()
		})
	})
}

func typographySizeField(c *ui.Context, e *theme.Editor, key, label, role string, f *theme.FontPreference, lo, hi float64, muted ui.Color) {
	typographyField(c, key, label, "", muted, func() {
		value := float64(f.Size)
		if coss.Slider(c, &value, lo, hi, coss.SliderOptions{
			Step:     1,
			Label:    label,
			Disabled: e.OnSave == nil,
		}).Changed() {
			f.Size = float32(value)
			e.SaveAppearanceFont(role, *f)
		}
		ui.Text(c, fmt.Sprintf("%.0fpx", f.Size)).FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(18)).FontFeatures("tnum").TextColor(muted)
	})
}

// themeTypographyPane is the AppearanceSection §type block: heading + ghost
// reset, interface/code family fields with hints, the two px size sliders,
// then a ghost 高级 toggle for the composer and terminal families.
func themeTypographyPane(c *ui.Context, e *theme.Editor, fg, muted ui.Color) {
	if e == nil {
		return
	}
	block := ui.Column(c.Key("appearance-typography")).FillWidth().MinWidth(0).Gap(design.Sp(3))
	settingsSearchTarget(c, "appearance-typography", providerCopy("字体", "Typography"), block)
	advanced := ui.Local(block, "advanced", func() bool { return false })
	if settingsSearchReveal(c, "typography-advanced") {
		*advanced = true
	}
	block.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).AlignItems(ui.Center).Children(func() {
			ui.Text(c, providerCopy("字体", "Typography")).Grow(1).MinWidth(0).FontSize(theme.InterfaceSize(16)).FixedLineHeight(theme.InterfaceSize(24)).FontWeight(500).TextColor(fg)
			if appearanceGhostButton(c, providerCopy("重置", "Reset"), e.OnSave == nil).Clicked() {
				e.ResetAppearanceFonts()
			}
		})
		typographyFontField(c, e, "font-interface", providerCopy("界面字体", "Interface font"), providerCopy("填写本机已安装的字体名（例如 Microsoft YaHei）。留空则用系统默认。用于代码块和终端以外的文字。", "Type a font name installed on this computer (for example Segoe UI). Leave empty for the system default. Used for text outside code blocks and the terminal."), "interface", &e.Draft.Interface, muted)
		typographySizeField(c, e, "font-size-interface", providerCopy("字号", "Size"), "interface", &e.Draft.Interface, 12, 22, muted)
		typographyFontField(c, e, "font-code", providerCopy("等宽字体", "Monospace font"), providerCopy("填写本机已安装的等宽字体名。留空则用系统默认。用于代码块、diff 和文件预览。", "Type a monospace font name installed on this computer. Leave empty for the system default. Used for code blocks, diffs, and file previews."), "code", &e.Draft.Code, muted)
		typographySizeField(c, e, "font-size-code", providerCopy("代码字号", "Code size"), "code", &e.Draft.Code, 10, 20, muted)
		if appearanceGhostButton(c, providerCopy("高级", "Advanced"), false).Clicked() {
			*advanced = !*advanced
		}
		if *advanced {
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).Padding(design.Sp(1), 0, 0, 0).Children(func() {
				typographyFontField(c, e, "font-composer", providerCopy("输入框字体", "Composer font"), providerCopy("填写本机已安装的字体名。留空则跟随界面字体。", "Type a font name installed on this computer. Leave empty to follow the interface font."), "composer", &e.Draft.Composer, muted)
				typographyFontField(c, e, "font-terminal", providerCopy("终端字体", "Terminal font"), providerCopy("填写本机已安装的等宽字体名。留空则跟随等宽字体。", "Type a monospace font name installed on this computer. Leave empty to follow the monospace font."), "terminal", &e.Draft.Terminal, muted)
			})
		}
	})
}
