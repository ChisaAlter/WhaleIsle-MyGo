package coss

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// CommandItem is one command of a CommandPalette.
type CommandItem struct {
	ID, Label string
	// Subtitle is a muted secondary label (e.g. relative directory path).
	Subtitle string
	// Group heads a labelled group starting at this item.
	Group    string
	Icon     Icon
	Shortcut string
	// Keywords also match the query.
	Keywords string
	Disabled bool
}

// CommandOptions configure a CommandPalette.
type CommandOptions struct {
	Placeholder string
	// Empty is shown when nothing matches.
	Empty string
	// Footer builds the muted 12 px strip under the list (key hints).
	Footer func()
	Key    any
	// ExternalFilter skips built-in substring filtering and renders items in caller order.
	ExternalFilter bool
	// ListHeight pins the inner scroll area height in DIPs when positive.
	ListHeight float32
}

type commandState struct {
	highlight int
	query     string
}

type commandDialogState struct {
	composing bool
}

const commandPageJump = 8

func commandDialogKey(key any) string {
	if key != nil {
		return fmt.Sprintf("coss.command.dialog:%v", key)
	}
	return "coss.command.dialog"
}

// CommandPalette is coss's Command dialog: a 576 DIP-wide, 16 DIP-radius
// popup 10% down the window with a borderless large search input, the
// matching commands in an inner card (groups, separators, shortcuts) and an
// optional footer. Up/Down and PageUp/PageDown move the highlight, Enter runs
// it, Escape closes (except while IME composition is active). It returns the
// chosen command's ID and closes.
func CommandPalette(c *ui.Context, open *bool, query *string, items []CommandItem, o CommandOptions) string {
	t := tok(c)
	chosen := ""
	dlgState := ui.Local(c.Root(), commandDialogKey(o.Key), func() commandDialogState { return commandDialogState{} })
	if open == nil || !*open {
		dlgState.composing = false
	}
	withKey(c, o.Key)
	ui.DialogBaseWithOptions(c, open, ui.DialogOptions{DismissDisabled: dlgState.composing}, func(back, panel ui.Element) {
		backdropLook(back, t, "command/command-dialog-backdrop")
		_, wh := c.Size()
		back.Column().Justify(ui.Start).AlignItems(ui.Center).Padding(max(design.Sp(4), wh*0.1), design.Sp(4))
		chosen = commandPanel(c, t, panel, query, items, o, true)
		if chosen != "" {
			dlgState.composing = false
			*open = false
		}
	})
	return chosen
}

// CommandPanel draws the palette's popup in place (the gallery's, and
// pages that embed it).
func CommandPanel(c *ui.Context, query *string, items []CommandItem, o CommandOptions) string {
	t := tok(c)
	p := ui.Column(c)
	return commandPanel(c, t, p, query, items, o, false)
}

func commandMatches(it CommandItem, q string) bool {
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(it.Label+" "+it.Subtitle+" "+it.Keywords+" "+it.Group), q)
}

func commandPanel(c *ui.Context, t *design.Tokens, panel ui.Element, query *string, items []CommandItem, o CommandOptions, focus bool) string {
	var dlgState *commandDialogState
	if focus {
		dlgState = ui.Local(c.Root(), commandDialogKey(o.Key), func() commandDialogState { return commandDialogState{} })
	}
	ww, _ := c.Size()
	dlgRadius := theme.ContextRadii(c).Dialog
	bw := glassBorderWidth(t)
	panel.Width(min(576, ww-2*design.Sp(4))).MaxHeight(420).Radius(dlgRadius).Background(t.Popover).Border(bw, glassOuterBorder(t)).TextColor(t.PopoverForeground)
	var sh shadowList
	sh.scale(design.ShadowLg, black, 0.05)
	d := deco{border: bw, radius: dlgRadius}
	d.highlight(t, 0.04, 0.06)
	applyGlassMaterial(panel, t, modalGlassTint(t), modalGlassBlur(t))
	applyGlassElevation(t, &sh, &d, glassTierModal)
	finish(panel, &sh, &d)
	applyGlassRim(panel, t, dlgRadius, glassTierModal)
	motion(panel, "command/command-dialog-popup", 0, 0)
	st := ui.Local(panel, "coss.command", func() commandState { return commandState{} })
	q := strings.ToLower(strings.TrimSpace(*query))
	if q != st.query {
		st.query, st.highlight = q, 0
	}
	var shown []int
	for i, it := range items {
		if it.Disabled {
			continue
		}
		if o.ExternalFilter || commandMatches(it, q) {
			shown = append(shown, i)
		}
	}
	if st.highlight >= len(shown) {
		st.highlight = max(0, len(shown)-1)
	}
	chosen := ""
	panel.Children(func() {
		// The search: a large (36) borderless autocomplete input with a
		// search icon, in 6×10 padding.
		ui.Row(c).FillWidth().Padding(design.Sp(1.5), design.Sp(2.5)).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Box(c).Absolute().Left(1).Top(0).Bottom(0).Padding(0, 0, 0, design.Sp(3)-1).Center().PassThrough().Children(func() {
					icon(c, IconSearch, design.IconSM, t.Foreground, false).MarginX(-2)
				})
				in := ui.TextInputBase(c, query).FillWidth().Height(34).Padding(0, design.Sp(3)-1, 0, design.Sp(8)-1).
					FontSize(design.TextSM.Size).FixedLineHeight(34).TextColor(t.Foreground).FocusRing(false).Label(firstNonEmpty(o.Placeholder, "Search"))
				if focus {
					in.AutoFocus()
				}
				if *query == "" && o.Placeholder != "" {
					placeholder(c, t, o.Placeholder, design.Sp(8)-1, 0, 34, design.TextSM)
				}
				composing := in.Composing()
				if dlgState != nil {
					dlgState.composing = composing
				}
				if !composing {
					switch {
					case in.Shortcut(0, ui.KeyDown):
						if len(shown) > 0 {
							st.highlight = (st.highlight + 1) % len(shown)
						}
					case in.Shortcut(0, ui.KeyUp):
						if len(shown) > 0 {
							st.highlight = (st.highlight + len(shown) - 1) % len(shown)
						}
					case in.Shortcut(0, ui.KeyPageDown):
						if len(shown) > 0 {
							st.highlight = min(len(shown)-1, st.highlight+commandPageJump)
						}
					case in.Shortcut(0, ui.KeyPageUp):
						if len(shown) > 0 {
							st.highlight = max(0, st.highlight-commandPageJump)
						}
					case in.Submitted():
						if st.highlight < len(shown) {
							chosen = items[shown[st.highlight]].ID
						}
					}
				}
			})
		})
		// The inner card (-mx-px, rounded top, border without bottom).
		// In light glass mode avoid stacking a second white veil over the modal glass.
		innerBg := t.Popover
		if t.Glass {
			if t.IsDark() {
				innerBg = white.Alpha(0.03)
			} else {
				innerBg = ui.Transparent
			}
		}
		inner := ui.Column(c).FillWidth().Margin(0, -1, 0, -1).Background(innerBg).
			BorderWidth(design.BorderWidth, design.BorderWidth, 0, design.BorderWidth).BorderColor(t.Border)
		if o.ListHeight > 0 {
			inner.Height(o.ListHeight)
		} else {
			inner.Grow(1).MinHeight(0)
		}
		if o.Footer != nil {
			inner.Radius(design.RadiusXL, design.RadiusXL, 0, 0)
		} else {
			inner.Radius(design.RadiusXL, design.RadiusXL, dlgRadius-1, dlgRadius-1)
		}
		var ish shadowList
		ish.scale(design.ShadowXs, black, 0.05)
		finish(inner, &ish, nil)
		inner.Children(func() {
			ScrollArea(c, ScrollAreaOptions{}, func() {
				ui.Column(c).FillWidth().Padding(design.Sp(2)).Role(ui.RoleList).Children(func() {
					if len(shown) == 0 {
						if o.Empty != "" {
							ui.Row(c).FillWidth().Justify(ui.Center).PaddingY(design.Sp(6)).Children(func() {
								text(c, o.Empty, design.TextSM, design.WeightNormal, t.MutedForeground)
							})
						}
						return
					}
					group := ""
					for k, idx := range shown {
						it := items[idx]
						if it.Group != "" && it.Group != group {
							if group != "" {
								border := t.Border
								ui.Box(c).Height(1).Margin(design.Sp(2), design.Sp(2)).Draw(func(p *ui.Painter, r ui.Rect) {
									design.DrawHairline(p, r, false, border)
								})
							}
							group = it.Group
							ui.Row(c).Padding(design.Sp(1.5), design.Sp(2)).Children(func() {
								text(c, it.Group, design.TextXS, design.WeightMedium, t.MutedForeground)
							})
						}
						c.Key(it.ID)
						row := ui.ButtonBase(c).FillWidth().MinWidth(0).MinHeight(28).Radius(design.RadiusSM).Gap(design.Sp(2)).Padding(design.Sp(1.5), design.Sp(2)).
							Justify(ui.Start).AlignItems(ui.Center).Clip().FocusRing(false).Role(ui.RoleListItem)
						if row.Hovered() && forced == 0 {
							st.highlight = k
						}
						fg := t.Foreground
						if k == st.highlight {
							row.Background(t.Accent)
							fg = t.AccentForeground
						}
						row.Children(func() {
							if it.Icon != IconNone {
								icon(c, it.Icon, design.IconSM, fg, false).Shrink(0)
							}
							if it.Subtitle != "" {
								text(c, it.Label, design.TextSM, design.WeightNormal, fg).Shrink(0).SingleLine().Ellipsis("…")
								text(c, it.Subtitle, design.TextXS, design.WeightNormal, t.MutedForeground).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							} else {
								text(c, it.Label, design.TextSM, design.WeightNormal, fg).MinWidth(0).SingleLine().Ellipsis("…")
							}
							if it.Shortcut != "" {
								if it.Subtitle == "" {
									ui.Spacer(c)
								}
								text(c, it.Shortcut, design.TextXS, design.WeightMedium, t.MutedForeground.Alpha(design.OpacityPlaceholder)).
									Shrink(0).LetterSpacing(design.TrackingWidest * design.TextXS.Size)
							}
						})
						if row.Clicked() {
							chosen = it.ID
						}
					}
				})
			}).FillWidth().Grow(1).MinHeight(0)
		})
		if o.Footer != nil {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(design.Sp(2)).Padding(design.Sp(3), design.Sp(5)).
				BorderWidth(design.BorderWidth, 0, 0, 0).BorderColor(t.Border).Radius(0, 0, dlgRadius-1, dlgRadius-1).
				TextColor(t.MutedForeground).FontSize(design.TextXS.Size).Children(o.Footer)
		}
	})
	return chosen
}
