package coss

import (
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// CommandItem is one command of a CommandPalette.
type CommandItem struct {
	ID, Label string
	// Group heads a labelled group starting at this item.
	Group    string
	Icon     Icon
	Shortcut string
	// Keywords also match the query.
	Keywords string
	// RecentRank optionally breaks ties when a query is active (1 = most recent, 0 = not recent).
	RecentRank int
	Disabled   bool
}

// CommandOptions configure a CommandPalette.
type CommandOptions struct {
	Placeholder string
	// Empty is shown when nothing matches.
	Empty string
	// Footer builds the muted 12 px strip under the list (key hints).
	Footer func()
	Key    any
}

type commandState struct {
	highlight int
	query     string
	scroll    ui.ScrollState
}

// CommandPalette is coss's Command dialog: a 576 DIP-wide, 16 DIP-radius
// popup 10% down the window with a borderless large search input, the
// matching commands in an inner card (groups, separators, shortcuts) and an
// optional footer. Up/Down move the highlight, Enter runs it, Escape
// closes. It returns the chosen command's ID and closes.
func CommandPalette(c *ui.Context, open *bool, query *string, items []CommandItem, o CommandOptions) string {
	t := tok(c)
	chosen := ""
	withKey(c, o.Key)
	ui.DialogBaseWithOptions(c, open, ui.DialogOptions{}, func(back, panel ui.Element) {
		ui.ShortcutModalScope(panel, "command-palette")
		backdropLook(back, t, "command/command-dialog-backdrop")
		_, wh := c.Size()
		back.Column().Justify(ui.Start).AlignItems(ui.Center).Padding(max(design.Sp(4), wh*0.1), design.Sp(4))
		chosen = commandPanel(c, t, panel, query, items, o, true)
		if chosen != "" {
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

type rankedCommand struct {
	index int
	score int
	rank  int
}

func commandMatches(it CommandItem, q string) bool {
	_, ok := scoreCommandMatch(it, q)
	return ok
}

// scoreCommandMatch scores one command against a normalized lowercase query.
// Multi-token queries require every whitespace-delimited token to match at
// least one indexed field (Label, Keywords, ID, or Group).
func scoreCommandMatch(it CommandItem, q string) (int, bool) {
	if q == "" {
		return 0, true
	}
	tokens := strings.Fields(q)
	if len(tokens) == 0 {
		return 0, true
	}
	total := 0
	for _, tok := range tokens {
		best := -1
		if s, ok := scoreFieldMatch(it.Label, tok, 1000); ok && s > best {
			best = s
		}
		if s, ok := scoreFieldMatch(it.Keywords, tok, 600); ok && s > best {
			best = s
		}
		if s, ok := scoreFieldMatch(it.ID, tok, 400); ok && s > best {
			best = s
		}
		if s, ok := scoreFieldMatch(it.Group, tok, 200); ok && s > best {
			best = s
		}
		if best < 0 {
			return 0, false
		}
		total += best
	}
	return total, true
}

func scoreFieldMatch(rawField, tok string, fieldWeight int) (int, bool) {
	if rawField == "" || tok == "" {
		return 0, false
	}
	lower := strings.ToLower(rawField)
	if lower == tok {
		return fieldWeight + 500, true
	}
	if strings.HasPrefix(lower, tok) {
		return fieldWeight + 400 - min(len(lower)-len(tok), 150), true
	}
	if idx := strings.Index(lower, tok); idx >= 0 {
		before := []rune(lower[:idx])
		if len(before) == 0 || isWordSeparator(before[len(before)-1]) {
			return fieldWeight + 320 - min(len(before), 120), true
		}
		return fieldWeight + 220 - min(len(before), 120), true
	}
	// Deterministic subsequence & word-initial matching over runes.
	fieldRunes := []rune(rawField)
	lowerRunes := []rune(lower)
	tokRunes := []rune(tok)
	if len(tokRunes) > len(lowerRunes) {
		return 0, false
	}
	// Prefer matching at word boundaries when possible, falling back to earliest match.
	pos := make([]int, len(tokRunes))
	cursor := 0
	for ti, tr := range tokRunes {
		boundaryHit := -1
		firstHit := -1
		for fi := cursor; fi < len(lowerRunes); fi++ {
			if lowerRunes[fi] != tr {
				continue
			}
			if firstHit < 0 {
				firstHit = fi
			}
			if isWordBoundaryAt(fieldRunes, fi) {
				boundaryHit = fi
				break
			}
		}
		if firstHit < 0 {
			return 0, false
		}
		if boundaryHit >= 0 && canCompleteSubsequence(lowerRunes[boundaryHit+1:], tokRunes[ti+1:]) {
			pos[ti] = boundaryHit
			cursor = boundaryHit + 1
		} else {
			pos[ti] = firstHit
			cursor = firstHit + 1
		}
	}
	score := fieldWeight + 100
	for i, p := range pos {
		if isWordBoundaryAt(fieldRunes, p) {
			score += 30
		}
		if i > 0 && p == pos[i-1]+1 {
			score += 20
		}
	}
	span := pos[len(pos)-1] - pos[0]
	score -= min(span*2, 120)
	score -= min(pos[0], 60)
	return score, true
}

func canCompleteSubsequence(haystack, needle []rune) bool {
	if len(needle) == 0 {
		return true
	}
	ni := 0
	for _, r := range haystack {
		if r == needle[ni] {
			ni++
			if ni == len(needle) {
				return true
			}
		}
	}
	return false
}

func isWordSeparator(r rune) bool {
	return unicode.IsSpace(r) || r == '.' || r == '-' || r == '_' || r == '/' || r == '(' || r == ')' || r == '（' || r == '）'
}

func isWordBoundaryAt(runes []rune, i int) bool {
	if i <= 0 {
		return true
	}
	prev := runes[i-1]
	if isWordSeparator(prev) {
		return true
	}
	return unicode.IsUpper(runes[i]) && unicode.IsLower(prev)
}

func rankCommandItems(items []CommandItem, q string) []int {
	if q == "" {
		shown := make([]int, 0, len(items))
		for i, it := range items {
			if !it.Disabled {
				shown = append(shown, i)
			}
		}
		return shown
	}
	ranked := make([]rankedCommand, 0, len(items))
	for i, it := range items {
		if it.Disabled {
			continue
		}
		if score, ok := scoreCommandMatch(it, q); ok {
			ranked = append(ranked, rankedCommand{index: i, score: score, rank: it.RecentRank})
		}
	}
	slices.SortStableFunc(ranked, func(a, b rankedCommand) int {
		if a.score != b.score {
			return b.score - a.score
		}
		if a.rank != b.rank {
			if a.rank == 0 {
				return 1
			}
			if b.rank == 0 {
				return -1
			}
			return a.rank - b.rank
		}
		return a.index - b.index
	})
	shown := make([]int, len(ranked))
	for i, r := range ranked {
		shown[i] = r.index
	}
	return shown
}

func scrollHighlightIntoView(c *ui.Context, st *commandState, items []CommandItem, shown []int, showGroups bool) {
	if len(shown) == 0 || st.highlight < 0 || st.highlight >= len(shown) {
		st.scroll.Y = 0
		return
	}
	const (
		rowH       float32 = 32
		groupH     float32 = 28
		separatorH float32 = 17
	)
	padTop := design.Sp(2)
	y := padTop
	group := ""
	var itemTop, itemBottom float32
	for k, idx := range shown {
		it := items[idx]
		headerTop := y
		if showGroups && it.Group != "" && it.Group != group {
			if group != "" {
				y += separatorH
				headerTop = y
			}
			group = it.Group
			y += groupH
		}
		rowBottom := y + rowH
		if k == st.highlight {
			// Include the leading group header when highlighting the first row in a group.
			itemTop = headerTop
			itemBottom = rowBottom + padTop
			break
		}
		y = rowBottom
	}
	viewH := st.scroll.Bounds(c).H
	if viewH <= 0 {
		viewH = 310
	}
	if itemTop < st.scroll.Y {
		st.scroll.Y = max(0, itemTop-padTop)
	} else if itemBottom > st.scroll.Y+viewH {
		st.scroll.Y = itemBottom - viewH
	}
	if st.scroll.MaxY > 0 && st.scroll.Y > st.scroll.MaxY {
		st.scroll.Y = st.scroll.MaxY
	}
	if st.scroll.Y < 0 {
		st.scroll.Y = 0
	}
}

func estimateCommandContentHeight(items []CommandItem, shown []int, showGroups bool) float32 {
	if len(shown) == 0 {
		return design.Sp(18)
	}
	const (
		rowH       float32 = 32
		groupH     float32 = 28
		separatorH float32 = 17
	)
	h := 2 * design.Sp(2)
	group := ""
	for _, idx := range shown {
		it := items[idx]
		if showGroups && it.Group != "" && it.Group != group {
			if group != "" {
				h += separatorH
			}
			group = it.Group
			h += groupH
		}
		h += rowH
	}
	return h
}

func commandPanel(c *ui.Context, t *design.Tokens, panel ui.Element, query *string, items []CommandItem, o CommandOptions, focus bool) string {
	ww, wh := c.Size()
	dlgRadius := theme.ContextRadii(c).Dialog
	bw := glassBorderWidth(t)
	st := ui.Local(panel, "coss.command", func() commandState { return commandState{} })
	q := strings.ToLower(strings.TrimSpace(*query))
	if q != st.query {
		st.query, st.highlight = q, 0
		st.scroll.Y = 0
	}
	shown := rankCommandItems(items, q)
	if st.highlight >= len(shown) {
		st.highlight = max(0, len(shown)-1)
	}
	showGroups := q == ""
	maxPanelH := float32(420)
	if focus && wh > 0 {
		avail := wh - 2*max(design.Sp(4), wh*0.1)
		if avail > design.Sp(30) && avail < maxPanelH {
			maxPanelH = avail
		}
	}
	chromeH := design.Sp(12)
	if o.Footer != nil {
		chromeH += design.Sp(10)
	}
	panelH := min(maxPanelH, chromeH+estimateCommandContentHeight(items, shown, showGroups))
	panel.Width(min(576, ww-2*design.Sp(4))).Height(panelH).MaxHeight(420).Radius(dlgRadius).Background(t.Popover).Border(bw, glassOuterBorder(t)).TextColor(t.PopoverForeground)
	var sh shadowList
	sh.scale(design.ShadowLg, black, 0.05)
	d := deco{border: bw, radius: dlgRadius}
	d.highlight(t, 0.04, 0.06)
	applyGlassMaterial(panel, t, modalGlassTint(t), modalGlassBlur(t))
	applyGlassElevation(t, &sh, &d, glassTierModal)
	finish(panel, &sh, &d)
	applyGlassRim(panel, t, dlgRadius, glassTierModal)
	motion(panel, "command/command-dialog-popup", 0, 0)
	keyMoved := false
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
				switch {
				case in.Shortcut(0, ui.KeyDown):
					if len(shown) > 0 {
						st.highlight = (st.highlight + 1) % len(shown)
						keyMoved = true
					}
				case in.Shortcut(0, ui.KeyUp):
					if len(shown) > 0 {
						st.highlight = (st.highlight + len(shown) - 1) % len(shown)
						keyMoved = true
					}
				case in.Submitted() && !in.Composing():
					if st.highlight < len(shown) {
						chosen = items[shown[st.highlight]].ID
					}
				}
			})
		})
		if keyMoved {
			scrollHighlightIntoView(c, st, items, shown, showGroups)
		}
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
		inner := ui.Column(c).FillWidth().Grow(1).MinHeight(0).Margin(0, -1, 0, -1).Background(innerBg).
			BorderWidth(design.BorderWidth, design.BorderWidth, 0, design.BorderWidth).BorderColor(t.Border)
		if o.Footer != nil {
			inner.Radius(design.RadiusXL, design.RadiusXL, 0, 0)
		} else {
			inner.Radius(design.RadiusXL, design.RadiusXL, dlgRadius-1, dlgRadius-1)
		}
		var ish shadowList
		ish.scale(design.ShadowXs, black, 0.05)
		finish(inner, &ish, nil)
		inner.Children(func() {
			ScrollArea(c, ScrollAreaOptions{State: &st.scroll}, func() {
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
						if showGroups && it.Group != "" && it.Group != group {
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
						row := ui.ButtonBase(c).FillWidth().MinHeight(28).Radius(design.RadiusSM).Gap(design.Sp(2)).Padding(design.Sp(1.5), design.Sp(2)).
							Justify(ui.Start).FocusRing(false).Role(ui.RoleListItem)
						if row.Hovered() && forced == 0 {
							st.highlight = k
						}
						fg := t.Foreground
						if k == st.highlight {
							row.Background(t.Accent)
							fg = t.AccentForeground
							if keyMoved && st.highlight > 0 {
								row.ScrollIntoView()
							}
						}
						row.Children(func() {
							if it.Icon != IconNone {
								icon(c, it.Icon, design.IconSM, fg, false)
							}
							text(c, it.Label, design.TextSM, design.WeightNormal, fg)
							if it.Shortcut != "" {
								ui.Spacer(c)
								text(c, it.Shortcut, design.TextXS, design.WeightMedium, t.MutedForeground.Alpha(design.OpacityPlaceholder)).
									LetterSpacing(design.TrackingWidest * design.TextXS.Size)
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
