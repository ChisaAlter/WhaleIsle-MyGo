package composer

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

type modelCatalogGroup struct {
	Provider, Name string
	Choices        []session.ModelCatalogChoice
}
type modelCatalogMenu struct {
	Binding, Query, Pane string
	RootFocus            string
	Open                 bool
	Active               int
	HoveredIndex         int
	ScrollActive         bool
	Composing            bool
	Agent                string
}

// Match original ordered-subsequence scoring, retaining catalog order on ties.
func modelNameScore(name, query string) (int, bool) {
	n, q := []rune(strings.ToLower(name)), []rune(query)
	if len(q) == 0 {
		return 0, true
	}
	if len(q) > len(n) {
		return 0, false
	}
	const absent = -1 << 30
	bonus := func(i int) int {
		if i == 0 || n[i-1] == '-' || n[i-1] == '_' {
			return 8
		}
		return 0
	}
	prev := make([]int, len(n))
	for i := range n {
		prev[i] = absent
		if n[i] == q[0] {
			prev[i] = 1 + bonus(i) - i
		}
	}
	for j := 1; j < len(q); j++ {
		cur := make([]int, len(n))
		left, leftLeft, gapped := absent, absent, absent
		for i, prior := range prev {
			cur[i] = absent
			if leftLeft != absent {
				gapped = max(gapped, leftLeft+i-2)
			}
			if n[i] == q[j] {
				b := 1 + bonus(i)
				if left != absent {
					cur[i] = left + b + 4
				}
				if gapped != absent {
					cur[i] = max(cur[i], gapped+b+1-i)
				}
			}
			leftLeft, left = left, prior
		}
		prev = cur
	}
	best := absent
	for _, score := range prev {
		best = max(best, score)
	}
	return best, best != absent
}
func groupedModelChoices(s session.ViewState, query string) []modelCatalogGroup {
	metadata := map[string]session.ModelCatalogChoice{}
	for _, choice := range s.ModelCatalogChoices {
		metadata[choice.Label] = choice
	}
	groups := []modelCatalogGroup{}
	positions := map[string]int{}
	for _, label := range s.ModelLabels {
		choice, ok := metadata[label]
		if !ok {
			route := s.ModelChoices[label]
			choice = session.ModelCatalogChoice{Label: label, Name: label, Provider: route.Provider, ProviderName: route.Provider}
			if _, name, found := strings.Cut(label, " — "); found {
				choice.Name = name
			}
		}
		if choice.Name == "" {
			choice.Name = choice.Label
		}
		if choice.ProviderName == "" {
			choice.ProviderName = choice.Provider
		}
		index, ok := positions[choice.Provider]
		if !ok {
			index = len(groups)
			positions[choice.Provider] = index
			groups = append(groups, modelCatalogGroup{Provider: choice.Provider, Name: choice.ProviderName})
		}
		groups[index].Choices = append(groups[index].Choices, choice)
	}
	priority := func(p string) int {
		if p == "deepseek-account" {
			return 0
		}
		if p == "deepseek-official" {
			return 1
		}
		return 2
	}
	sort.SliceStable(groups, func(i, j int) bool { return priority(groups[i].Provider) < priority(groups[j].Provider) })
	if len(s.ModelLabels) <= 4 {
		query = ""
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return groups
	}
	filtered := groups[:0]
	for _, g := range groups {
		type ranked struct {
			choice session.ModelCatalogChoice
			score  int
			prefix bool
		}
		matches := []ranked{}
		for _, choice := range g.Choices {
			if score, ok := modelNameScore(choice.Name, query); ok {
				matches = append(matches, ranked{choice, score, strings.HasPrefix(strings.ToLower(choice.Name), query)})
			}
		}
		sort.SliceStable(matches, func(i, j int) bool {
			if matches[i].prefix != matches[j].prefix {
				return matches[i].prefix
			}
			return matches[i].score > matches[j].score
		})
		g.Choices = nil
		for _, match := range matches {
			g.Choices = append(g.Choices, match.choice)
		}
		if len(g.Choices) > 0 {
			filtered = append(filtered, g)
		}
	}
	return filtered
}
func paintGroupedModelCatalog(c *ui.Context, m *Model, height float32) {
	t := design.For(c)
	muted := t.MutedForeground
	secondary := t.SecondaryForeground
	externalAgents := hasExternalAgents(m.Snapshot)
	root := ui.Column(c.Key("grouped-model-catalog"))
	state := ui.Local(root, "menu", func() modelCatalogMenu { return modelCatalogMenu{} })
	triggerFocus := ui.Local(root, "trigger-focus", func() ui.Handle { return ui.Handle{} })
	binding := modelSelectBinding(m.Snapshot)
	if state.Binding != binding {
		*state = modelCatalogMenu{Binding: binding}
	}
	root.Children(func() {
		selectionLabel := m.Snapshot.SelectedModel
		if selectionLabel == "" && m.ModelPick != nil {
			selectionLabel = strings.TrimSpace(*m.ModelPick)
		}
		name := friendlyModelTriggerName(m.Snapshot, selectionLabel)
		if name == "" {
			name = i18n.T(i18n.KeyComposerModelMenuModel)
		}
		caption := name
		hasCurrentChoice := false
		for _, label := range m.Snapshot.ModelLabels {
			if label == selectionLabel {
				hasCurrentChoice = true
				break
			}
		}
		if m.Snapshot.SelectedModelEffort != "" {
			caption += " · " + formatEffortDisplay(m.Snapshot.SelectedModelEffort)
		}
		if m.Snapshot.ModelSelectionBusy {
			caption += " …"
		}
		trigger := chip(c, state.Open, secondary).Bind(triggerFocus).Label(composerText("模型目录", "Model catalog")).Tooltip(caption + "  ·  " + i18n.T(i18n.KeyComposerShortcutEsc)).MaxWidth(260).MaxWidthPercent(100).Disabled(m.Inert)
		triggerInk, triggerSubInk := chipInkColors(t, trigger, state.Open, secondary, muted)
		trigger.Children(func() {
			if hasCurrentChoice {
				ModelLabel(c, m.Snapshot, selectionLabel, ModelLabelTrigger, true, triggerInk, design.TextChip.Size).Grow(1)
			} else {
				modelFlipText(c, "unknown-current:"+binding, name, triggerInk, design.TextChip.Size).Grow(1)
			}
			if m.Snapshot.SelectedModelEffort != "" {
				modelFlipText(c, "trigger-effort:"+binding, formatEffortDisplay(m.Snapshot.SelectedModelEffort), triggerSubInk, design.TextChip.Size).Shrink(1000)
			}
			chevron(c, state.Open, triggerSubInk)
		})

		if trigger.Clicked() {
			state.Open = !state.Open
			state.Query = ""
			state.Active = -1
			state.Pane = "root"
			if !hasCurrentChoice {
				state.Pane = "model"
			}
			state.RootFocus = "model"
			if externalAgents {
				state.Agent = selectedModelAgent(m.Snapshot)
				state.Pane = "root"
			}
		}
		ui.PopoverBase(c, trigger, &state.Open, func(panel ui.Element) {
			panel = menuSurface(c, panel.Padding(design.Sp(1)).Gap(0).MinWidth(240).MaxWidth(420).
				AttachTo(trigger, ui.AnchorTopRight, ui.AnchorBottomRight).Margin(0, 0, design.Sp(2), 0))
			paneMinWidth := float32(232)
			if externalAgents {
				paneMinWidth = 320
			}
			pane := ui.Column(c.Key("model-pane:" + state.Pane)).MinWidth(paneMinWidth).MaxWidth(412).Gap(0)
			// HandleInput is delivered only to the focused control itself. A
			// subtree shortcut owns Escape from both menu buttons and search,
			// before Popover's fallback dismissal can discard the return focus.
			if !state.Composing && (pane.Shortcut(0, ui.KeyEscape) || pane.Shortcut(ui.Shift, ui.KeyTab)) {
				if state.Pane != "root" && (hasCurrentChoice || externalAgents) {
					state.Pane, state.Query = "root", ""
				} else {
					state.Open = false
					triggerFocus.RequestFocus(c)
					return
				}
			}
			pane.Children(func() {
				if state.Pane == "root" || state.Pane == "" {
					var buttons []ui.Element
					if externalAgents {
						name := "DeepSeek Harness"
						for _, g := range groupedModelChoices(m.Snapshot, "") {
							if g.Provider == state.Agent {
								name = g.Name
							}
						}
						button := menuRow(c).Label("Agent  " + name + "  ›")
						rowFg, rowMuted := menuRowInkColors(t, button, false)
						button.Children(func() {
							ui.Text(c, "Agent").FontSize(design.TextChip.Size).TextColor(rowFg)
							ui.Box(c).Grow(1)
							ui.Text(c, name+"  ›").FontSize(design.TextChip.Size).TextColor(rowMuted)
						})
						buttons = append(buttons, button)
						if state.RootFocus == "agent" {
							button.AutoFocus()
						}
						if button.Clicked() || button.Shortcut(0, ui.KeyRight) {
							state.Pane, state.RootFocus = "agent", "agent"
						}
					}
					modelButton := menuRow(c).Label(i18n.T(i18n.KeyComposerModelMenuModel) + "  " + m.Snapshot.SelectedModel + "  ›").Disabled(m.Inert)
					modelRowFg, modelRowMuted := menuRowInkColors(t, modelButton, false)
					modelButton.Children(func() {
						ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
							ui.Text(c, i18n.T(i18n.KeyComposerModelMenuModel)).FontSize(design.TextChip.Size).FixedLineHeight(design.TextChip.LineHeight).TextColor(modelRowFg).Shrink(0)
							ui.Box(c).Grow(1)
							ModelLabel(c, m.Snapshot, selectionLabel, ModelLabelMenu, true, modelRowMuted, design.TextChip.Size)
							cossIcon(c, coss.IconChevronRight, design.IconXS, modelRowMuted)
						})
					})
					if state.RootFocus != "effort" && state.RootFocus != "agent" {
						modelButton.AutoFocus()
					}
					buttons = append(buttons, modelButton)
					if modelButton.Clicked() || modelButton.Shortcut(0, ui.KeyRight) {
						state.Pane, state.RootFocus, state.Query, state.Active = "model", "model", "", -1
					}
					if len(m.Snapshot.ModelEffortLabels) > 0 && !externalAgents {
						effortButton := menuRow(c).Label(i18n.T(i18n.KeyComposerModelMenuEffort) + "  " + m.Snapshot.SelectedModelEffort + "  ›").Disabled(m.Inert)
						effortRowFg, effortRowMuted := menuRowInkColors(t, effortButton, false)
						effortButton.Children(func() {
							ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
								ui.Text(c, i18n.T(i18n.KeyComposerModelMenuEffort)).FontSize(design.TextChip.Size).FixedLineHeight(design.TextChip.LineHeight).TextColor(effortRowFg).Shrink(0)
								ui.Box(c).Grow(1)
								ui.Text(c, formatEffortDisplay(m.Snapshot.SelectedModelEffort)).FontSize(design.TextChip.Size).FixedLineHeight(design.TextChip.LineHeight).TextColor(effortRowMuted).SingleLine()
								cossIcon(c, coss.IconChevronRight, design.IconXS, effortRowMuted)
							})
						})
						buttons = append(buttons, effortButton)
						if state.RootFocus == "effort" {
							effortButton.AutoFocus()
						}
						if effortButton.Clicked() || effortButton.Shortcut(0, ui.KeyRight) {
							state.Pane, state.RootFocus = "effort", "effort"
						}
					}
					modelMenuKeyboard(buttons)
					return
				}
				if hasCurrentChoice || externalAgents {
					back := menuRow(c).Label(i18n.T(i18n.KeyComposerModelBack))
					backFg, _ := menuRowInkColors(t, back, false)
					back.Children(func() {
						ui.Text(c, i18n.T(i18n.KeyComposerModelBack)).Grow(1).SingleLine().FontSize(design.TextChip.Size).FixedLineHeight(design.TextChip.LineHeight).TextColor(backFg)
					})
					if back.Clicked() {
						state.Pane, state.Query = "root", ""
					}
				}
				if state.Pane == "effort" {
					var buttons []ui.Element
					for index, effort := range m.Snapshot.ModelEffortLabels {
						selected := effort == m.Snapshot.SelectedModelEffort
						button := menuRow(c).Label(composerText("选择推理强度 ", "Choose effort ") + effort).Disabled(m.Snapshot.ModelSelectionBusy)
						rowFg, _ := menuRowInkColors(t, button, false)
						button.Children(func() {
							ui.Text(c, effort).Grow(1).SingleLine().FontSize(design.TextChip.Size).FixedLineHeight(design.TextChip.LineHeight).TextColor(rowFg)
							if selected {
								cossIcon(c, coss.IconCheck, design.IconXS, rowFg)
							}
						})
						buttons = append(buttons, button)
						if selected || m.Snapshot.SelectedModelEffort == "" && index == 0 {
							button.AutoFocus()
						}
						if button.Clicked() && m.OnModelEffortChange != nil {
							state.Open = false
							triggerFocus.RequestFocus(c)
							m.OnModelEffortChange(effort)
						}
					}
					modelMenuKeyboard(buttons)
					return
				}
				if state.Pane == "agent" {
					var buttons []ui.Element
					choices := []modelCatalogGroup{{Provider: "harness", Name: "DeepSeek Harness"}}
					for _, g := range groupedModelChoices(m.Snapshot, "") {
						if strings.HasPrefix(g.Provider, "acp:") {
							choices = append(choices, g)
						}
					}
					for _, g := range choices {
						button := menuRow(c).Label(composerText("选择智能体 ", "Choose agent ") + g.Name)
						rowFg, _ := menuRowInkColors(t, button, false)
						button.Children(func() { ui.Text(c, g.Name).FontSize(design.TextChip.Size).TextColor(rowFg) })
						buttons = append(buttons, button)
						if g.Provider == state.Agent {
							button.AutoFocus()
						}
						if button.Clicked() {
							state.Agent = g.Provider
							state.Pane = "model"
							state.Query = ""
							state.Active = -1
						}
					}
					modelMenuKeyboard(buttons)
					return
				}
				groups := groupedModelChoices(m.Snapshot, state.Query)
				if externalAgents {
					groups = modelGroupsForAgent(groups, state.Agent)
				}
				visible := []session.ModelCatalogChoice{}
				for _, g := range groups {
					visible = append(visible, g.Choices...)
				}
				if state.Active < 0 {
					state.Active = 0
					for index, choice := range visible {
						if choice.Label == m.Snapshot.SelectedModel {
							state.Active = index
							break
						}
					}
				}
				if state.Active >= len(visible) {
					state.Active = 0
				}
				inert := m.Inert
				selectionBusy := m.Snapshot.ModelSelectionBusy
				modelPick := m.ModelPick
				onModelChange := m.OnModelChange
				onModelAndEffortChange := m.OnModelAndEffortChange
				choose := func(label string) {
					if inert || selectionBusy || onModelChange == nil {
						return
					}
					state.Open = false
					state.Query = ""
					// Search HandleInput runs between builds, when the captured
					// Element has expired. The stable handle requests the trigger
					// in this window after the closed menu is rebuilt.
					triggerFocus.RequestFocus(c)
					if modelPick != nil {
						*modelPick = label
					}
					onModelChange(label)
				}
				chooseEffort := func(modelLabel, effortLabel string) {
					if inert || selectionBusy || onModelAndEffortChange == nil {
						return
					}
					state.Open = false
					state.Query = ""
					triggerFocus.RequestFocus(c)
					if modelPick != nil {
						*modelPick = modelLabel
					}
					onModelAndEffortChange(modelLabel, effortLabel)
				}
				if len(m.Snapshot.ModelLabels) > 4 {
					ui.Box(c).FillWidth().Margin(design.Sp(0.5), 0, design.Sp(1), 0).Children(func() {
						coss.Input(c, &state.Query, coss.InputOptions{
							Size:        coss.InputSM,
							Placeholder: i18n.T(i18n.KeyComposerModelSearch),
							Label:       composerText("搜索模型", "Search models"),
							Unstyled:    true,
						}).AutoFocus().OnChange(func() { state.Active = 0; state.ScrollActive = true }).HandleInput(func(ev ui.InputEvent) bool {
							if ev.Kind == ui.InputCompose {
								state.Composing = ev.Text != ""
								return false
							}
							if ev.Kind != ui.InputKeyDown || state.Composing || ev.Mods != 0 {
								return false
							}
							switch ev.Key {
							case ui.KeyDown:
								if !selectionBusy && len(visible) > 0 {
									state.Active = (state.Active + 1) % len(visible)
									state.ScrollActive = true
								}
								return true
							case ui.KeyUp:
								if !selectionBusy && len(visible) > 0 {
									state.Active = (state.Active + len(visible) - 1) % len(visible)
									state.ScrollActive = true
								}
								return true
							case ui.KeyEnter, ui.KeyTab:
								if len(visible) > 0 {
									choose(visible[state.Active].Label)
								}
								return true
							}
							return false
						})
					})
				}
				coss.ScrollArea(c, coss.ScrollAreaOptions{}, func() {
					ui.Column(c).FillWidth().Gap(0).Children(func() {
						index := 0
						hoveredRow := -1
						var buttons []ui.Element
						for _, g := range groups {
							ui.Text(c, g.Name).FontSize(design.TextXS.Size).FontWeight(design.WeightMedium).FixedLineHeight(design.TextXS.LineHeight).Padding(design.Sp(1.25), design.Sp(2), design.Sp(0.5), design.Sp(2)).TextColor(muted)
							for _, choice := range g.Choices {
								selected := choice.Label == m.Snapshot.SelectedModel
								button := menuRow(c).Label(composerText("选择模型 ", "Choose model ") + choice.Label).Disabled(m.Snapshot.ModelSelectionBusy)
								if button.Hovered() {
									hoveredRow = index
									if state.HoveredIndex != index {
										state.HoveredIndex = index
										state.Active = index
									}
								}
								highlighted := (len(m.Snapshot.ModelLabels) > 4 && index == state.Active) || button.Hovered() || button.Pressed()
								rowFg, _ := menuRowInkColors(t, button, highlighted)
								if highlighted {
									button = button.Background(t.Accent).TextColor(t.AccentForeground)
								}
								if len(m.Snapshot.ModelLabels) > 4 && index == state.Active && state.ScrollActive {
									button.ScrollIntoView()
									state.ScrollActive = false
								}
								button.Children(func() {
									ui.Row(c).Grow(1).MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
										ModelLabel(c, m.Snapshot, choice.Label, ModelLabelOption, selected, rowFg, design.TextChip.Size).Grow(1)
										if externalAgents {
											for _, effort := range choice.EffortLabels {
												paintInlineModelEffortChip(c, t, m.Snapshot, choice.Label, effort, m.Inert || m.Snapshot.ModelSelectionBusy, chooseEffort)
											}
										}
										if selected {
											cossIcon(c, coss.IconCheck, design.IconXS, rowFg)
										}
									})
								})
								buttons = append(buttons, button)
								if len(m.Snapshot.ModelLabels) <= 4 && (choice.Label == m.Snapshot.SelectedModel || m.Snapshot.SelectedModel == "" && index == 0) {
									button.AutoFocus()
								}
								if button.Clicked() {
									choose(choice.Label)
								}
								index++
							}
						}
						if hoveredRow < 0 {
							state.HoveredIndex = -1
						}
						if len(m.Snapshot.ModelLabels) <= 4 {
							modelMenuKeyboard(buttons)
						}
						if len(visible) == 0 {
							ui.Text(c, i18n.T(i18n.KeyComposerModelNoMatch)).FontSize(design.TextXS.Size).Padding(design.Sp(2)).TextColor(muted)
						}
					})
				}).FillWidth().MaxHeight(320)
			})
		})
	})
}

func inlineModelEffortActive(s session.ViewState, modelLabel, effortLabel string) bool {
	choices, ok := s.ModelCatalogEffortChoices[modelLabel]
	if !ok {
		return false
	}
	choice, ok := choices[effortLabel]
	if !ok {
		return false
	}
	route, ok := s.ModelChoices[modelLabel]
	if !ok {
		return false
	}
	if choice.ReasoningEffort == nil || route.ReasoningEffort == nil {
		return choice.ReasoningEffort == nil && route.ReasoningEffort == nil
	}
	return *choice.ReasoningEffort == *route.ReasoningEffort
}

func paintInlineModelEffortChip(c *ui.Context, t *design.Tokens, s session.ViewState, modelLabel, effortLabel string, disabled bool, choose func(modelLabel, effortLabel string)) {
	chip := ui.Row(c.Key("effort-chip:"+modelLabel+":"+effortLabel)).Center().Shrink(0).MinHeight(design.Sp(5)).Padding(design.Sp(0.25), design.Sp(1.25)).
		Radius(design.RadiusFull).Role(ui.RoleButton).Label(composerText("选择推理强度 ", "Choose effort ") + effortLabel + composerText("，用于 ", " for ") + modelLabel).Cursor(ui.CursorPointer).Disabled(disabled)
	active := inlineModelEffortActive(s, modelLabel, effortLabel)
	fg := t.MutedForeground
	bg := ui.Transparent
	border := t.Border
	if active {
		fg, bg, border = t.PrimaryForeground, t.Primary, t.Primary
	} else if chip.Hovered() {
		fg, bg = t.AccentForeground, t.Accent
	}
	chip.Background(bg).Border(design.BorderWidth, border)
	tr := design.TransitionFor("button/button")
	chip.Transition(ui.ElementTransition{Duration: tr.Duration, Ease: design.EaseInOut, Colors: true})
	chip.Children(func() {
		ui.Text(c, formatEffortDisplay(effortLabel)).FontSize(design.TextXS.Size).FontWeight(design.WeightMedium).FixedLineHeight(design.TextXS.LineHeight).TextColor(fg).SingleLine()
	})
	if chip.Clicked() {
		choose(modelLabel, effortLabel)
	}
}

func modelMenuKeyboard(buttons []ui.Element) {
	for index, button := range buttons {
		next := -1
		if button.Shortcut(0, ui.KeyDown) {
			next = (index + 1) % len(buttons)
		}
		if button.Shortcut(0, ui.KeyUp) {
			next = (index + len(buttons) - 1) % len(buttons)
		}
		if next >= 0 {
			buttons[next].Focus()
			buttons[next].ScrollIntoView()
			return
		}
	}
}
