// Package settings is the M8 generic harness settings shell.
package settings

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/pet"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/state"
	"whaleisle/internal/store/settings"
	usagestore "whaleisle/internal/store/usage"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// Model wires the settings panel to store state.
type Model struct {
	// Optional feature-owned section body, composed by the application.
	ActiveSection       SectionID
	SectionContent      func(*ui.Context)
	ContributedSections []ContributedSection
	Pet                 *pet.Companion
	PetSettings         *PetSettingsAccess
	Store               *settings.Store
	ThemeID             string
	SystemDark          bool
	OnClose             func()
	// OnOpenConfig opens the configuration file in the host editor; nil renders
	// the header action disabled with an explanation.
	OnOpenConfig func()
	OnDraft      func(key, value string)
	// DraftPtr returns a stable *string for editing one field in the selected namespace.
	DraftPtr func(key, seed string) *string
	// BoolPtr returns a stable *bool wired to the same field drafts (bool kinds).
	BoolPtr func(key, seed string) *bool
	// ConfirmReplace is the legacy synchronous callback for existing callers.
	ConfirmReplace func() bool
	// OnRequestReplace presents a controlled confirmation and invokes confirm
	// only on acceptance. The candidate is captured before presentation.
	OnRequestReplace func(confirm func())

	DesktopActive         bool
	Desktop               *DesktopAccess
	AccountActive         bool
	Account               *AccountAccess
	CredentialsActive     bool
	Credentials           *CredentialsAccess
	ReferencedCredentials *ReferencedCredentialsAccess
	AboutActive           bool
	About                 *AboutAccess
	AppearanceActive      bool
	Appearance            *AppearanceAccess
	InterfaceActive       bool
	Interface             *InterfaceAccess
	ConversationActive    bool
	Conversation          *ConversationAccess
	FeaturesActive        bool
	Features              *FeaturesAccess
	ModelsActive          bool
	Models                *ModelsAccess
	MCPActive             bool
	MCP                   *MCPAccess
	PluginsActive         bool
	Plugins               *PluginsAccess
	SkillsActive          bool
	Skills                *SkillsAccess
	AgentPresetsActive    bool
	AgentPresets          *AgentPresetsAccess
	OnSelectDesktop       func()
	OnSelectAccount       func()
	OnSignIn              func()
	OnSelectCredentials   func()
	OnSelectAbout         func()
	OnSelectAppearance    func()
	OnSelectInterface     func()
	OnSelectConversation  func()
	OnSelectFeatures      func()
	OnSelectVoice         func()
	OnSelectDeepSeekAPIs  func()
	OnSelectModels        func()
	OnSelectMCP           func()
	OnSelectPlugins       func()
	OnSelectSkills        func()
	OnSelectAgentPresets  func()
	OnSelectNamespace     func(ns string)
	// Overlay entries (plan §3.2) that leave the settings shell for dedicated panels.
	OnOpenMarket          func()
	OnOpenRemoteWorkspace func()
	OnOpenUsage           func()
	// FilterPtr is the left-nav namespace search box (schema namespaces only).
	FilterPtr *string
	// RevealSecrets, when true, shows password-like string fields in the clear.
	RevealSecrets *bool

	// version is the settings store's published version, read once by View
	// and shared by everything it builds.
	version *state.Version[settings.ViewState]
}

// withVersion reads the store's published version unless the page entry
// already did.
func (m Model) withVersion() Model {
	if m.version == nil && m.Store != nil {
		m.version = m.Store.Published()
	}
	return m
}

// snapshot is the published view state View read, or the zero state.
func (m Model) snapshot() settings.ViewState {
	if m.version == nil {
		return settings.ViewState{}
	}
	return m.version.Value
}

// rev is the published version's revision, 0 without a store.
func (m Model) rev() uint64 {
	if m.version == nil {
		return 0
	}
	return m.version.Rev
}

// View paints the settings shell: the coss sidebar rail and the options pane
// of the active section. It reads the settings store's published version
// once and hands it down; nested views never take a snapshot of their own.
func View(c *ui.Context, m Model) {
	if m.Store == nil && m.Desktop == nil && m.SectionContent == nil {
		return
	}
	finishPreferenceErrors := beginBodyPreferenceErrorNotices(c)
	defer finishPreferenceErrors()
	if close := m.OnClose; close != nil {
		m.OnClose = func() { ClearPreferenceErrorNotices(c); close() }
	}
	m = m.withVersion()
	snap := m.snapshot()
	t := tk(c)
	fg, muted, border := t.Foreground, t.MutedForeground, t.Border

	// The rail and the options column scroll independently inside one panel.
	glassActive := settingsGlassActive(t)
	root := ui.Row(c).Grow(1).MinWidth(0).MinHeight(0).Gap(0).AlignItems(ui.Stretch)
	totalW := root.Bounds().W
	if totalW <= 0 {
		if mw := *settingsModalWidthHintState(c); mw > 0 {
			totalW = mw
		} else {
			totalW, _ = c.Size()
		}
	}
	paneHint := settingsPaneWidthHintState(c)
	prevPaneW := *paneHint
	if innerW := totalW - design.Sp(52) - 2*design.Sp(6); innerW > 0 {
		*paneHint = innerW
	}
	defer func() { *paneHint = prevPaneW }()
	query := ui.Local(root, "settings-search", func() string { return "" })
	searching := strings.TrimSpace(*query) != ""
	root.Children(func() {
		nsList(c, m, snap, fg, muted, border, query)
		rightCol := ui.Column(c).Grow(1).MinWidth(0).MinHeight(0)
		if glassActive {
			rightCol.Background(settingsPaneGlassFill(t.IsDark()))
		}
		rightCol.Children(func() {
			if searching {
				headerWithTitle(c, m, i18n.T(i18n.KeySettingsParitySearchResults))
			} else {
				header(c, m, snap, fg, muted, border)
			}
			formPane(c, m, snap, fg, muted, border, ui.Transparent, query)
		})
	})
}

// header is the options pane's top bar: the page title, the configuration
// file action and the close button, over a bottom border.
func header(c *ui.Context, m Model, snap settings.ViewState, fg, muted, border ui.Color) {
	headerWithTitle(c, m, navigationLabel(m, effectiveActiveSection(c, m, snap)))
}

func headerWithTitle(c *ui.Context, m Model, title string) {
	t := tk(c)
	bar := ui.Row(c).FillWidth().Height(design.Sp(14)).Shrink(0).PaddingX(design.Sp(6)).Gap(design.Sp(2)).AlignItems(ui.Center).
		BorderWidth(0, 0, design.BorderWidth/2, 0).BorderColor(settingsGlassDivider(t)).Label(providerCopy("设置页头", "Settings header"))
	bar.Children(func() {
		kText(c, title, design.TextBase, design.WeightSemibold, t.Foreground).
			Grow(1).MinWidth(0).SingleLine().Role(ui.RoleHeading)
		configButton := kButtonDisabled(c, i18n.T(i18n.KeySurfacesSettingsOpenConfig), m.OnOpenConfig == nil)
		if m.OnOpenConfig == nil {
			configButton.Tooltip(i18n.T(KeyPass4AConfigUnavailable))
		} else if configButton.Clicked() {
			m.OnOpenConfig()
		}
		if m.OnClose != nil {
			close := coss.Button(c, "", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonIconSM, Icon: coss.IconX, Label: i18n.T(i18n.KeySettingsBack)})
			if close.Clicked() {
				*settingsSearchJumpState(c) = settingsSearchJump{}
				m.OnClose()
			}
		}
	})
}

func sectionLabel(id SectionID) string {
	switch id {
	case SectionAccount:
		return i18n.T(i18n.KeySettingsSectionAccount)
	case SectionGeneral:
		return i18n.T(i18n.KeySettingsSectionGeneral)
	case SectionAppearance:
		return i18n.T(i18n.KeySettingsSectionAppearance)
	case SectionInterface:
		return i18n.T(i18n.KeySettingsSectionInterface)
	case SectionConversation:
		return i18n.T(i18n.KeySettingsSectionConversation)
	case SectionFeatures:
		return i18n.T(i18n.KeySettingsSectionFeatures)
	case SectionVoice:
		return i18n.T(i18n.KeySettingsSectionVoice)
	case SectionDeepSeekAPIs:
		return i18n.T(i18n.KeySettingsSectionDeepSeek)
	case SectionModels:
		return i18n.T(i18n.KeySettingsSectionModels)
	case SectionPlugins:
		return i18n.T(i18n.KeySettingsSectionPlugins)
	case SectionSkills:
		return i18n.T(i18n.KeySettingsSectionSkills)
	case SectionMarket:
		return i18n.T(i18n.KeySettingsSectionMarket)
	case SectionMCP:
		return i18n.T(i18n.KeySettingsSectionMCP)
	case SectionAgentPresets:
		return i18n.T(i18n.KeySettingsSectionAgentPresets)
	case SectionPet:
		return i18n.T(i18n.KeySettingsSectionPet)
	case SectionAbout:
		return i18n.T(i18n.KeySettingsSectionAbout)
	case SectionUsageStats:
		return i18n.T(i18n.KeySettingsSectionUsageStats)
	case SectionRemoteWorkspace:
		return i18n.T(i18n.KeySettingsSectionRemoteWorkspace)
	case SectionAgentLoop:
		return providerCopy("智能体循环", "Agent loop")
	case SectionWebSearch:
		return providerCopy("网页搜索", "Web search")
	case SectionSubagent:
		return providerCopy("子智能体", "Subagents")
	case SectionShell:
		return providerCopy("命令执行", "Shell")
	case SectionOther:
		return i18n.T(i18n.KeySettingsSectionOther)
	default:
		return string(id)
	}
}

func dedicatedNamespace(ns string) bool {
	switch strings.ToLower(strings.TrimSpace(ns)) {
	case "account", "general", "appearance", "theme", "interface", "ui", "models", "model", "llm",
		"plugins", "plugin", "skills", "skill", "market", "ui-settings-market",
		"mcp", "agent-presets", "agentpresets", "agentpreset",
		"about", "usage-stats", "usagestats", "usage", "pet", "live2d":
		return true
	default:
		return false
	}
}

func effectiveActiveSection(c *ui.Context, m Model, snap settings.ViewState) SectionID {
	base := activeSection(m, snap)
	if m.ActiveSection != "" && m.SectionContent != nil {
		return base
	}
	jump := settingsSearchJumpState(c)
	if jump.Section == "" {
		return base
	}
	if base != jump.BaseActive && base != jump.Section {
		*jump = settingsSearchJump{}
		return base
	}
	for _, entry := range primaryNavigation(m, snap) {
		if entry.id == jump.Section {
			return jump.Section
		}
	}
	return base
}

// nsList is the settings rail as coss's Sidebar: the sidebar surface and
// border, a title, the search field, then labelled groups of menu buttons
// (32 DIPs, rounded-lg). The scroll container spans the rail's full inner width
// and reserves a right gutter so the overlay scrollbar never overlaps a button's
// pill edge. The groups are a memo region keyed by everything they show, so a
// frame that changes nothing in the rail does not rebuild it.
func nsList(c *ui.Context, m Model, snap settings.ViewState, fg, muted, border ui.Color, query *string) {
	t := tk(c)
	active := effectiveActiveSection(c, m, snap)
	searching := strings.TrimSpace(*query) != ""
	// The search hit pulse fills with the same sidebar-accent wash.
	settingsSearchJumpState(c).HitFill = t.SidebarAccent
	glassActive := settingsGlassActive(t)
	key := newMemoKey(m.rev()).u(design.Revision()).u(theme.Revision()).s(string(active), i18n.Locale()).b(searching, glassActive, t.IsDark())
	navigationMemoKey(key, m, snap)
	railBg := t.Sidebar
	if glassActive {
		railBg = settingsRailGlassFill(t.IsDark())
	}
	rail := ui.Column(c).Key("settings-rail").Width(design.Sp(52)).Shrink(0).MinHeight(0).Padding(design.Sp(4), 0, 0, 0).Gap(design.Sp(3)).
		Background(railBg).BorderWidth(0, design.BorderWidth/2, 0, 0).BorderColor(settingsGlassDivider(t)).
		Label(providerCopy("设置导航", "Settings navigation"))
	rail.Children(func() {
		kText(c, i18n.T(i18n.KeySettingsTitle), design.TextBase, design.WeightSemibold, t.SidebarAccentForeground).PaddingX(design.Sp(4)).Role(ui.RoleHeading)
		settingsRailSearch(c, m, snap, query, fg, muted, border)
		// Reserve a dedicated right gutter (16 DIPs) inside the full-width
		// scroll container so the vertical overlay scrollbar thumb and drag
		// track stay strictly right of every navigation pill. Keep Memo on
		// the inner column rather than ui.Scroll so scroll state stays live.
		ui.Scroll(c.Key("settings-rail-scroll")).FillWidth().Grow(1).MinHeight(0).Padding(0, design.Sp(4), 0, design.Sp(2)).Children(func() {
			ui.Column(c.Key("settings-rail-groups")).FillWidth().MinWidth(0).Memo(key.sum()).Children(func() {
				groups := navigationGroups(m, snap)
				for _, group := range groups {
					ui.Column(c.Key("settings-group-"+group.label)).FillWidth().MinWidth(0).Gap(design.Sp(1)).Padding(0, 0, design.Sp(2), 0).Children(func() {
						ui.Row(c).FillWidth().Height(design.Sp(8)).Shrink(0).PaddingX(design.Sp(2)).AlignItems(ui.Center).Children(func() {
							kText(c, group.label, design.TextXS, design.WeightMedium, t.MutedForeground).SingleLine()
						})
						for _, entry := range group.entries {
							// The rail keeps no selection while the search lists results.
							railButton(c, m, entry, entry.id == active && !searching, query)
						}
					})
				}
			})
		})
	})
}

// railButton is one SidebarMenuButton. Selected paints coss's borderless
// sidebar-accent pill with neutral accent-foreground ink; hover uses a
// noticeably lighter wash so a hovered neighbor never reads as a second
// active section. Font weight stays constant across states so text width
// never shifts on hover or selection.
func railButton(c *ui.Context, m Model, entry navigationEntry, selected bool, query *string) {
	t := tk(c)
	label := navigationLabel(m, entry.id)
	button := ui.ButtonBase(c.Key(string(entry.id))).Label(label).FillWidth().Height(design.Sp(8)).Shrink(0).
		Radius(design.RadiusLG).BorderWidth(0).Padding(0, design.Sp(2)).Gap(design.Sp(2)).AlignItems(ui.Center).FocusRing(false).Cursor(ui.CursorPointer)
	if selected {
		button.Selected(true)
	}
	hovered, pressed := button.Hovered(), button.Pressed()
	iconInk := t.SidebarForeground
	textInk := t.SidebarForeground.Mix(t.Foreground, 0.55)
	weight := design.WeightMedium
	hoverFill := t.SidebarAccent.Alpha(0.45)
	pressFill := t.SidebarAccent.Alpha(0.75)
	selFill := t.SidebarAccent
	if settingsGlassActive(t) && t.SidebarAccent.A < 255 {
		hoverFill, pressFill, selFill = settingsGlassListWash(t.IsDark())
	}
	switch {
	case selected:
		button.Background(selFill)
		iconInk = t.SidebarAccentForeground
		textInk = t.SidebarAccentForeground
	case pressed:
		button.Background(pressFill)
		iconInk = t.SidebarAccentForeground
		textInk = t.SidebarAccentForeground
	case hovered:
		button.Background(hoverFill)
		iconInk = t.SidebarForeground.Mix(t.SidebarAccentForeground, 0.45)
		textInk = textInk.Mix(t.SidebarAccentForeground, 0.45)
	}
	if button.FocusVisible() {
		button.Shadow(0, 0, 0, design.RingWidth, t.SidebarRing)
	}
	button.Children(func() {
		ui.Icon(c, settingsIcons[entry.icon]).Size(design.IconSM, design.IconSM).Shrink(0).TextColor(iconInk).PassThrough()
		kText(c, label, design.TextSM, weight, textInk).Grow(1).MinWidth(0).SingleLine()
	})
	if button.Clicked() {
		*query = ""
		*settingsSearchJumpState(c) = settingsSearchJump{}
		if entry.onSelect != nil {
			entry.onSelect()
		}
	}
}

// settingsRailSearch is the rail's SidebarInput: a small coss input group
// with the search icon, and a clear button once there is text.
func settingsRailSearch(c *ui.Context, m Model, snap settings.ViewState, query *string, fg, muted, border ui.Color) {
	label := i18n.T(i18n.KeySettingsNavSearch)
	var end func()
	if *query != "" {
		end = func() {
			clearLabel := i18n.T(i18n.KeySettingsNavSearchClear)
			clear := coss.Button(c, "", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonIconXS, Icon: coss.IconX, Label: clearLabel})
			clear.Tooltip(clearLabel)
			if clear.Clicked() {
				*query = ""
			}
		}
	}
	ui.Box(c.Key("settings-search")).FillWidth().Shrink(0).PaddingX(design.Sp(2)).Label(label).Children(func() {
		input := coss.InputGroup(c, query, coss.InputGroupOptions{
			InputOptions: coss.InputOptions{Size: coss.InputSM, Placeholder: label, Label: label},
			Start:        func() { coss.AddonIcon(c, coss.IconSearch) },
			End:          end,
		})
		input.OnSubmit(func() {
			ids := map[SectionID]bool{}
			for _, entry := range primaryNavigation(m, snap) {
				ids[entry.id] = true
			}
			if matches := settingsSearchMatches(m, ids, *query); len(matches) > 0 {
				activateSettingsSearchEntry(c, m, snap, matches[0], func() { *query = "" })
			}
		})
		if input.Changed() {
			*settingsSearchJumpState(c) = settingsSearchJump{}
		}
	})
}

func formPane(c *ui.Context, m Model, snap settings.ViewState, fg, muted, border, paneBG ui.Color, query *string) {
	active := effectiveActiveSection(c, m, snap)
	jump := settingsSearchJumpState(c)
	jump.Active = active
	if m.FilterPtr != nil {
		jump.FilterQuery = strings.TrimSpace(*m.FilterPtr)
	} else {
		jump.FilterQuery = ""
	}
	jump.HighlightedKey = ""
	jump.HighlightedTitle = ""
	// Row lists own their rhythm (each row its padding and rule); other pages
	// stack cards and groups 24 DIPs apart, coss's form gap.
	gap := design.Sp(6)
	if active == SectionGeneral || active == SectionInterface || active == SectionConversation || active == SectionFeatures {
		gap = 0
	}
	searching := strings.TrimSpace(*query) != ""
	scrollKey := "settings-options-" + string(active)
	if searching {
		scrollKey = "settings-options-search"
	}
	pane := settingsOptionsScroll(c, scrollKey, gap, paneBG)
	paneHint := settingsPaneWidthHintState(c)
	prevPaneW := *paneHint
	if bw := pane.Bounds().W - 2*design.Sp(6); bw > 0 {
		*paneHint = bw
	}
	defer func() { *paneHint = prevPaneW }()
	// A section switch fades the page in over the swap token — the original's
	// dsh-motion-swap-in keyframe is an opacity-only 100 ms ease-in-out. The
	// pane is keyed by its section, so each switch builds a new element whose
	// lifetime is one opening, and Reveal runs the enter by hand.
	pane.Opacity(chrome.Reveal(c, pane, chrome.SwapDuration))
	renderBody := func() {
		if searching {
			settingsSearchResults(c, m, snap, *query, fg, muted, tk(c).Accent, func() { *query = "" })
			return
		}
		if m.SectionContent != nil && m.ActiveSection != "" {
			m.SectionContent(c)
			return
		}
		if active == SectionGeneral && m.CredentialsActive && m.Credentials != nil {
			credentialsPane(c, m, fg, muted)
			return
		}
		if active == SectionGeneral && m.Desktop != nil && !m.AccountActive {
			desktopPane(c, m, fg, muted)
			// The reference keeps its General rows (permission, language,
			// font, work detail, shortcuts, links, busy/close) at the top;
			// the account shortcut and the namespace browser sit last.
			generalNavigation(c, m, snap, fg, muted)
			return
		}
		if active == SectionGeneral && !m.AccountActive {
			generalNavigation(c, m, snap, fg, muted)
		}
		if active == SectionConversation && m.Conversation != nil {
			conversationPane(c, m, fg, muted)
			return
		}
		if active == SectionFeatures && m.Features != nil {
			featuresPane(c, m, fg, muted)
			return
		}
		if active == SectionAccount && m.Account != nil {
			accountPane(c, m, fg, muted)
			return
		}
		if active == SectionAppearance && m.Appearance != nil {
			appearancePane(c, m, fg, muted)
			return
		}
		if active == SectionInterface && m.Interface != nil {
			interfacePane(c, m, fg, muted)
			return
		}
		if active == SectionModels && m.Models != nil {
			modelsPane(c, m, fg, muted)
			return
		}
		if active == SectionPlugins && m.Plugins != nil {
			pluginsPane(c, m, fg, muted)
			return
		}
		if active == SectionSkills && m.Skills != nil {
			skillsPane(c, m, fg, muted)
			return
		}
		if active == SectionAgentPresets && m.AgentPresets != nil {
			agentPresetsPane(c, m, fg, muted)
			return
		}
		if active == SectionMCP && m.MCP != nil {
			mcpPane(c, m, fg, muted)
			return
		}
		if active == SectionAbout && m.About != nil {
			aboutPane(c, m, fg, muted)
			return
		}
		if (snap.SelectedNS == "pet" || snap.SelectedNS == "live2d") && m.Pet != nil {
			petPane(c, theme.Resolve(m.ThemeID).Active(m.SystemDark), m.Pet, fg, muted, m.PetSettings)
			if m.PetSettings == nil {
				petLookPane(c, m.Pet, m.Store, fg, muted)
			}
			return
		}
		namespaceForm(c, m, snap, fg, muted)
	}
	pane.Children(func() {
		if bodyMemoKey, ok := formPaneMemoKey(c, m, snap, active, *query); ok {
			// Keep Memo on an inner column (never ui.Scroll itself) so scroll
			// offsets and post-scroll hit-testing stay completely live.
			ui.Column(c.Key("settings-body-memo-" + scrollKey)).FillWidth().MinWidth(0).Gap(gap).Memo(bodyMemoKey).Children(renderBody)
			return
		}
		renderBody()
	})
}

func bodySettingsAccessMemo(k *memoKey, a *BodySettingsAccess) {
	if a == nil {
		k.b(false)
		return
	}
	s := a.Snapshot
	k.b(true, a.OnChange != nil, a.OnPatch != nil,
		s.ClientReady, s.HasDocument, s.Described, s.Loading, s.Saving, s.Writable, s.Dirty).
		u(a.Owner).s(s.Err, s.LastAction, s.SelectedNS).
		u(uint64(len(s.Namespaces))).u(uint64(len(s.PreferencePending))).u(uint64(len(s.PreferenceErrors)))
	for _, ns := range s.Namespaces {
		k.s(ns.NS, string(ns.Value)).f(ns.Revision).u(uint64(len(ns.Fields)))
	}
	var pendingXor uint64
	for fieldKey, pending := range s.PreferencePending {
		if pending {
			pendingXor ^= newMemoKey(1).s(fieldKey).sum()
		}
	}
	k.u(pendingXor)
	var errXor uint64
	for fieldKey, errText := range s.PreferenceErrors {
		errXor ^= newMemoKey(2).s(fieldKey, errText, s.PreferenceErrorDetails[fieldKey]).sum()
	}
	k.u(errXor)
	k.b(s.PermissionDefaults.Loaded).s(s.PermissionDefaults.DefaultPreset, s.PermissionDefaults.Err).u(uint64(len(s.PermissionDefaults.Options)))
	for _, opt := range s.PermissionDefaults.Options {
		k.s(opt.Value, opt.Name, opt.Description)
	}
}

func projectPreferenceMemo(k *memoKey, a *ProjectPreferenceAccess) {
	if a == nil {
		k.b(false)
		return
	}
	k.b(true, a.OnSet != nil, a.State.Enabled, a.State.Busy, a.State.RestartCancelled).s(a.State.Error)
}

func boolPtrMemo(k *memoKey, p *bool) {
	if p == nil {
		k.b(false)
		return
	}
	k.b(true, *p)
}

func strPtrMemo(k *memoKey, p *string) {
	if p == nil {
		k.b(false)
		return
	}
	k.b(true).s(*p)
}

func dataLocationMemo(k *memoKey, d *DataLocationAccess) {
	if d == nil {
		k.b(false)
		return
	}
	k.b(true, d.RecordBroken, d.ReadOnly, d.ImportAvailable, d.ImportChecking,
		d.OnChange != nil, d.OnOpen != nil, d.OnReset != nil, d.OnImport != nil, d.OnImportPrevious != nil).
		s(d.Current, d.Default, d.Recorded, d.ReadOnlyReason, d.Err, d.LastAction, d.PreviousPath)
}

func wallpaperPrefsMemo(k *memoKey, p wallpapers.Preferences) {
	k.s(p.Original, p.Effect, p.Preset, p.Variant, p.CursorEffect, p.CursorPreset).
		f(p.Glass).f(p.Terminal).f(p.Blur).f(p.Pixelate).f(p.Speed).f(p.CursorSpeed).f(p.CursorSize).
		u(uint64(p.Count)).
		b(p.Transparent, p.HideSidebarMask, p.SkinWallpaperEnabled, p.MetallicButtons, p.EffectExplicit, p.CursorEnabled)
	for i := range p.Colors {
		k.s(p.Colors[i])
	}
	for i := range p.CursorColors {
		k.s(p.CursorColors[i])
	}
}

func themeFontPrefMemo(k *memoKey, f theme.FontPreference) {
	k.s(f.Family).f(float64(f.Size))
}

func themeSeedMemo(k *memoKey, s theme.Seed) {
	k.s(s.Background, s.Foreground, s.Accent).u(uint64(len(s.Overrides)))
	if s.Contrast != nil {
		k.b(true).f(*s.Contrast)
	} else {
		k.b(false)
	}
	var ovXor uint64
	for key, val := range s.Overrides {
		ovXor ^= newMemoKey(7).s(key, val).sum()
	}
	k.u(ovXor)
}

func themePrefsMemo(k *memoKey, p theme.Preferences) {
	k.s(p.Light, p.Dark).u(uint64(len(p.Custom)))
	themeFontPrefMemo(k, p.Interface)
	themeFontPrefMemo(k, p.Chat)
	themeFontPrefMemo(k, p.Code)
	themeFontPrefMemo(k, p.Composer)
	themeFontPrefMemo(k, p.Terminal)
	for _, f := range p.Custom {
		k.s(f.ID, f.Name, f.Skin, f.Wallpaper)
		themeSeedMemo(k, f.Light)
		themeSeedMemo(k, f.Dark)
	}
}

func themeEditorMemo(k *memoKey, e *theme.Editor) {
	if e == nil {
		k.b(false)
		return
	}
	k.b(true, e.OnSave != nil, e.OnImport != nil).s(e.Status, e.StatusDetail, e.Selected)
	themePrefsMemo(k, e.Draft)
	themePrefsMemo(k, e.Saved)
}

// formPaneMemoKey returns a complete content-addressed memo version for
// settings sections whose full view state is enumerable. Sections backed by
// arbitrary callbacks, live meters, or async background state return ok=false.
func formPaneMemoKey(c *ui.Context, m Model, snap settings.ViewState, active SectionID, query string) (uint64, bool) {
	if strings.TrimSpace(query) != "" || (m.SectionContent != nil && m.ActiveSection != "") {
		return 0, false
	}
	jump := settingsSearchJumpState(c)
	if jump.Pending || jump.FilterQuery != "" || c.Now().Before(jump.HighlightUntil) {
		return 0, false
	}
	t := tk(c)
	notices := preferenceErrorNotices(c)
	k := newMemoKey(m.rev()).u(design.Revision()).u(theme.Revision()).
		s(string(active), i18n.Locale(), query, jump.FilterQuery, jump.Target, string(jump.Section), string(jump.Active), m.ThemeID).
		b(t.Glass, t.IsDark(), chrome.BackdropActive(), c.Theme().Dark, m.SystemDark, notices.closed).
		u(uint64(len(jump.Revealed))).u(uint64(len(notices.rows))).
		u(uint64(*settingsPaneWidthHintState(c) * 10))

	switch {
	case active == SectionGeneral && !m.CredentialsActive && m.Desktop != nil && !m.AccountActive:
		d := m.Desktop
		if d.Shortcuts != nil && (d.Shortcuts.ReferenceOpen || d.Shortcuts.Recording != "" || d.Shortcuts.ResetPending) {
			return 0, false
		}
		if m.FilterPtr != nil && *m.FilterPtr != "" {
			return 0, false
		}
		bodySettingsAccessMemo(k, d.Host)
		k.b(d.Shortcuts != nil, d.UpdateBusy,
			d.OnSave != nil, d.OnSetLocale != nil, d.OnSetCloseToTray != nil, d.OnSetAutoStartDesktop != nil,
			d.OnSetRestartPreference != nil, d.OnDetectElectron != nil, d.OnCheckUpdates != nil,
			d.OnBrowseWorkspace != nil, d.OnOpenComponents != nil, d.OnOpenImport != nil,
			d.OnOpenHostDiagnostics != nil, d.OnOpenUpdatePreferences != nil).
			s(d.Version, d.LastAction, d.Err)
		boolPtrMemo(k, d.AutoStartDesktop)
		boolPtrMemo(k, d.Fields.CloseToTray)
		boolPtrMemo(k, d.Fields.HarnessAutoRestart)
		boolPtrMemo(k, d.Fields.OpenAtLogin)
		strPtrMemo(k, d.Fields.Locale)
		strPtrMemo(k, d.Fields.Workspace)
		strPtrMemo(k, d.Fields.Port)
		strPtrMemo(k, d.Fields.Theme)
		strPtrMemo(k, d.Fields.WallpaperPath)
		strPtrMemo(k, d.Fields.HarnessRestartMaxAttempts)
		strPtrMemo(k, d.Fields.HarnessRestartBaseDelayMs)
		if d.RestartPolicy != nil {
			k.b(true, d.RestartPolicy.AutoRestart).u(uint64(d.RestartPolicy.MaxAttempts)).u(uint64(d.RestartPolicy.BaseDelayMs))
		} else {
			k.b(false)
		}
		dataLocationMemo(k, d.DataLocation)
		themeEditorMemo(k, d.Preferences)
		localeFailure := ui.Local(c.Root(), "desktop-locale-failure", func() settingsRefusal { return settingsRefusal{} })
		accountSignIn := m.Account != nil && !usagestore.AccountStatusSignedIn(m.Account.Status) && (m.OnSignIn != nil || m.OnSelectAccount != nil)
		k.b(accountSignIn, m.OnSignIn != nil, m.OnSelectAccount != nil, m.OnSelectDesktop != nil,
			m.OnSelectNamespace != nil, m.Credentials != nil && m.OnSelectCredentials != nil,
			m.About == nil && hasDesktopDiagnostics(d), m.Store != nil, m.FilterPtr != nil, localeFailure.failed()).
			s(snap.SelectedNS, localeFailure.sentence, localeFailure.detail).u(uint64(len(snap.Namespaces)))
		for _, ns := range snap.Namespaces {
			k.s(ns.NS)
		}
		return k.sum(), true

	case active == SectionAppearance && m.Appearance != nil:
		a := m.Appearance
		if a.Preferences != nil && a.Preferences.Selected != "" {
			return 0, false
		}
		if a.Background != nil {
			g := a.Background
			pending := g.Pending != nil && g.Pending()
			if g.galleryOpen || g.sourcesOpen || g.sourceEditOpen || g.cropOpen || g.Busy || g.filterKey != "" || g.Status != "" || g.previewPending || g.failure != "" {
				return 0, false
			}
			prefs := g.currentPreferences()
			wallpaperPrefsMemo(k, prefs)
			k.b(true, g.LowPowerGPU, g.Save != nil, g.Apply != nil, g.Run != nil, pending).
				s(g.explicitWallpaper()).u(uint64(len(g.Items))).u(uint64(len(g.Thumbs)))
		} else {
			k.b(false)
		}
		bodySettingsAccessMemo(k, a.Host)
		k.b(renderpolicy.Minimal(), a.LowPowerGPU, a.OnBrowseWallpaper != nil, a.OnSetTheme != nil, a.OnSave != nil).
			s(a.LastAction, a.Err).u(uint64(len(a.WallpaperChoices)))
		strPtrMemo(k, a.Theme)
		strPtrMemo(k, a.WallpaperPath)
		if a.Minimal != nil {
			k.b(true, a.Minimal.OnToggle != nil, a.Minimal.OnToggleSuggestions != nil)
			boolPtrMemo(k, a.Minimal.Enabled)
			boolPtrMemo(k, a.Minimal.Suggestions)
		} else {
			k.b(false)
		}
		if a.Glass != nil {
			k.b(true, a.Glass.OnToggle != nil)
			boolPtrMemo(k, a.Glass.Enabled)
		} else {
			k.b(false)
		}
		themeEditorMemo(k, a.Preferences)
		return k.sum(), true

	case active == SectionPlugins && m.Plugins != nil && len(m.Plugins.Tabs) == 0:
		a := m.Plugins
		k.b(a.HasListRPC, a.ClientReady, a.Loading, a.Busy, a.CanRestart,
			a.Activation.Pending, a.Activation.Failed, a.Activation.Restarting,
			a.OnRestart != nil, a.OnRefresh != nil, a.OnOpenMarket != nil, a.OnOpenManager != nil,
			a.OnSetDisabled != nil, a.OnInspect != nil, a.OnOpenView != nil).
			s(a.Err, a.LastAction, a.OperationMessage).
			u(uint64(len(a.Rows))).
			u(pluginInventoryMemoKey(c, a.Inventory, *settingsPaneWidthHintState(c)))
		for _, row := range a.Rows {
			k.s(row.Name, row.Status, row.ReadOnlyReason, row.Error).b(row.Disabled, row.CanToggle)
		}
		return k.sum(), true

	case active == SectionConversation && m.Conversation != nil:
		bodySettingsAccessMemo(k, m.Conversation.Host)
		return k.sum(), true

	case active == SectionInterface && m.Interface != nil:
		a := m.Interface
		failure := ui.Local(c.Root(), "interface-write-failure", func() settingsRefusal { return settingsRefusal{} })
		bodySettingsAccessMemo(k, a.Host)
		boolPtrMemo(k, a.ShowArchivedList)
		boolPtrMemo(k, a.ShowViewTabs)
		boolPtrMemo(k, a.AutoAllowTools)
		projectPreferenceMemo(k, a.Project)
		k.b(a.OnSetShowArchivedList != nil, a.OnSetViewTabs != nil, a.OnSetAutoAllowTools != nil, failure.failed()).
			s(failure.sentence, failure.detail)
		return k.sum(), true

	case active == SectionFeatures && m.Features != nil:
		a := m.Features
		boolPtrMemo(k, a.AssistantEnabled)
		boolPtrMemo(k, a.RemoteWorkspaceEnabled)
		projectPreferenceMemo(k, a.Project)
		projectPreferenceMemo(k, a.Assistant)
		projectPreferenceMemo(k, a.RemoteWorkspace)
		k.b(a.OnSetAssistant != nil, a.OnSetRemoteWorkspace != nil, m.Interface != nil)
		if m.Interface != nil {
			boolPtrMemo(k, m.Interface.DshbotEnabled)
			k.b(m.Interface.OnSetDshbot != nil)
		}
		return k.sum(), true

	case active != SectionGeneral && active != SectionAccount && active != SectionAppearance &&
		active != SectionModels && active != SectionPlugins && active != SectionSkills &&
		active != SectionAgentPresets && active != SectionMCP && active != SectionAbout &&
		snap.SelectedNS != "pet" && snap.SelectedNS != "live2d" &&
		m.Store != nil && m.ReferencedCredentials == nil:
		k.s(snap.SelectedNS, snap.Err, snap.LastAction).
			b(snap.Writable, snap.Dirty, snap.Loading, snap.Saving, m.DraftPtr != nil, m.BoolPtr != nil, m.OnDraft != nil).
			u(uint64(len(snap.Drafts))).u(uint64(len(snap.Resets)))
		boolPtrMemo(k, m.RevealSecrets)
		return k.sum(), true
	}
	return 0, false
}

// RequestReplace confirms (optional) then posts a full settings/replace from drafts.
func RequestReplace(m Model) {
	if m.Store == nil {
		return
	}
	confirm := m.Store.PrepareReplaceFromDrafts(context.Background())
	if m.OnRequestReplace != nil {
		if confirm != nil {
			m.OnRequestReplace(confirm)
		}
		return
	}
	if m.ConfirmReplace != nil && !m.ConfirmReplace() {
		return
	}
	if confirm != nil {
		confirm()
	}
}

// namespaceForm paints the schema-driven form of the selected namespace: the
// title row, feature-owned hints, one row per field and the action bar.
func namespaceForm(c *ui.Context, m Model, snap settings.ViewState, fg, muted ui.Color) {
	var ns *settings.Namespace
	for i := range snap.Namespaces {
		if snap.Namespaces[i].NS == snap.SelectedNS {
			ns = &snap.Namespaces[i]
			break
		}
	}
	if ns == nil {
		coss.Empty(c, coss.EmptyOptions{Icon: coss.IconFile, Description: i18n.T(i18n.KeySurfacesSettingsPick)}, nil)
		return
	}
	ui.Row(c).FillWidth().Gap(design.Sp(2)).Padding(design.Sp(4), 0, design.Sp(1), 0).AlignItems(ui.Center).Children(func() {
		kText(c, ns.NS, design.TextBase, design.WeightSemibold, tk(c).Foreground).Grow(1).MinWidth(0).Role(ui.RoleHeading)
		coss.Badge(c, fmt.Sprintf("%s %g", i18n.T(i18n.KeySurfacesSettingsRevision), ns.Revision), coss.BadgeOptions{Variant: coss.BadgeOutline})
		if snap.Writable {
			coss.Badge(c, i18n.T(i18n.KeySurfacesSettingsWritable), coss.BadgeOptions{Variant: coss.BadgeSecondary})
		} else {
			coss.Badge(c, i18n.T(i18n.KeySurfacesSettingsReadOnly), coss.BadgeOptions{Variant: coss.BadgeWarning})
		}
	})
	if m.RevealSecrets != nil && hasSecretField(ns) {
		reveal := *m.RevealSecrets
		settingsFieldRow(c, "reveal-secrets", i18n.T(i18n.KeySurfacesSettingsReveal), "", fg, muted, nil, func() {
			if coss.Switch(c, &reveal, "", coss.CheckOptions{Label: i18n.T(i18n.KeySurfacesSettingsReveal)}).Changed() {
				*m.RevealSecrets = reveal
			}
		})
	}
	if snap.SelectedNS == settings.VisualRepliesNamespace {
		kHint(c, i18n.T(i18n.KeySurfacesSettingsVisualHint))
	}
	if ns.NS == "llm-deepseek" || ns.NS == "llm-pi-ai" || ns.NS == "web-search-deepseek" {
		referencedCredentialsPane(c, m.ReferencedCredentials, ns.NS, fg, muted)
	}
	if snap.SelectedNS == "general" && m.OnSelectNamespace != nil {
		ui.Row(c).FillWidth().Wrap().Gap(design.Sp(2)).Children(func() {
			for _, candidate := range snap.Namespaces {
				switch candidate.NS {
				case "permission":
					if kButton(c, providerCopy("新任务默认权限", "Default permissions for new tasks")).Clicked() {
						m.OnSelectNamespace("permission")
					}
				case settings.CustomInstructionsNamespace:
					if kButton(c, i18n.T(i18n.KeyCustomInstructionsTitle)).Clicked() {
						m.OnSelectNamespace(settings.CustomInstructionsNamespace)
					}
				}
			}
		})
	}
	for _, raw := range ns.Fields {
		field := raw
		if permissionDefaultField(c, m, snap, field, fg, muted) {
			continue
		}
		if configurationField(c, m, snap, *ns, field, fg, muted) {
			continue
		}
		fieldRow(c, m, snap, field, fg, muted)
	}
	settingsActions(c, m, snap, ns, fg, muted)
}

// settingsActions is the footer of a namespace page: the save state on the left,
// then discard, the rare full replace and the save action. Replace asks in the
// application's own dialog, so a destructive write never opens an operating
// system message box over the themed window. A failed save shows its sentence
// inline, as a coss error Alert above the actions.
func settingsActions(c *ui.Context, m Model, snap settings.ViewState, ns *settings.Namespace, fg, muted ui.Color) {
	blocked := snap.Loading || snap.Saving || !snap.Writable || snap.SelectedNS == "" ||
		customInstructionsInvalid(snap) || configurationInvalid(snap) || permissionDefaultUnavailable(snap)
	anchor := ui.Column(c.Key("settings-actions")).FillWidth().MinWidth(0).Gap(design.Sp(2)).Padding(design.Sp(4), 0, design.Sp(1), 0)
	confirming := ui.Local(anchor, "confirm-replace", func() bool { return false })
	preparedReplace := ui.Local(anchor, "prepared-replace", func() func() { return nil })
	anchor.Children(func() {
		settingsAlert(c, "settings-actions", snap.Err != "", providerCopy("没能保存设置，请重试。", "The settings could not be saved. Try again."), snap.Err)
		ui.Row(c).FillWidth().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			switch {
			case snap.Saving:
				settingsStatusLine(c, i18n.T(i18n.KeySurfacesSettingsSaving), muted)
			case snap.Dirty:
				settingsStatusLine(c, i18n.T(i18n.KeySurfacesSettingsUnsaved), muted)
			}
			ui.Box(c).Grow(1)
			if ns != nil && !ns.HasSecrets {
				if kDanger(c, i18n.T(i18n.KeySurfacesSettingsReplace), blocked).Clicked() {
					submit := m.Store.PrepareReplaceFromDrafts(context.Background())
					if submit != nil {
						*preparedReplace = submit
						*confirming = true
					}
				}
			}
			if kGhost(c, i18n.T(i18n.KeySurfacesSettingsDiscard), snap.Loading || snap.Saving).Clicked() {
				m.Store.DiscardDrafts(context.Background())
			}
			if coss.Button(c, i18n.T(i18n.KeySurfacesSettingsSave), coss.ButtonOptions{Size: coss.ButtonSM, Disabled: blocked || !snap.Dirty, Loading: snap.Saving}).Clicked() {
				m.Store.SaveUpdate(context.Background())
			}
		})
		if ns != nil && ns.HasSecrets {
			kHint(c, i18n.T(i18n.KeySurfacesSettingsSecretsHint))
		}
		kHint(c, i18n.T(i18n.KeySurfacesSettingsSaveHint))
	})
	if !*confirming {
		return
	}
	ConfirmDialog(c, ConfirmOptions{
		Title:        i18n.T(i18n.KeySurfacesSettingsConfirmTitle),
		Body:         i18n.T(i18n.KeySurfacesSettingsConfirmBody),
		Detail:       i18n.T(i18n.KeySurfacesSettingsReplaceHint),
		ConfirmLabel: i18n.T(i18n.KeySurfacesSettingsConfirmOK),
		CancelLabel:  i18n.T(i18n.KeySurfacesSettingsCancel),
		Danger:       true,
		OnConfirm: func() {
			*confirming = false
			submit := *preparedReplace
			*preparedReplace = nil
			if submit != nil {
				submit()
			}
		},
		OnCancel: func() { *confirming = false; *preparedReplace = nil },
	})
}

// hasSecretField reports whether a namespace holds any password-like string
// field, which gates the full-replace action.
func hasSecretField(ns *settings.Namespace) bool {
	if ns == nil {
		return false
	}
	for _, f := range ns.Fields {
		if f.Kind == settings.FieldString && secretField(f) {
			return true
		}
	}
	return false
}

// fieldRow paints one schema field as a settings row: the switch, the select or
// the input sits at the row's end, and only long-form text takes a full block.
func fieldRow(c *ui.Context, m Model, snap settings.ViewState, f settings.Field, fg, muted ui.Color) {
	if snap.SelectedNS == settings.CustomInstructionsNamespace && f.Key == settings.CustomInstructionsField {
		customInstructionsRow(c, m, snap, fg, muted)
		return
	}
	if m.DraftPtr == nil {
		return
	}
	label := strings.TrimSpace(f.Label)
	if label == "" {
		label = f.Key
	}
	if f.Required {
		label += " *"
	}
	hint := f.Description
	if snap.Resets[f.Key] {
		hint = i18n.T(i18n.KeySurfacesSettingsInherit)
	}
	disabled := snap.Loading || snap.Saving || !snap.Writable
	var reset func()
	if m.Store != nil && !disabled {
		reset = func() { m.Store.ResetDraft(f.Key) }
	}
	seed := snap.Drafts[f.Key]
	key := "field-" + f.Key
	changed := func(e ui.Element, value *string) {
		if e.Changed() && m.OnDraft != nil {
			m.OnDraft(f.Key, *value)
		}
	}
	switch f.Kind {
	case settings.FieldBool:
		if m.BoolPtr == nil {
			return
		}
		checked := m.BoolPtr(f.Key, seed)
		settingsFieldRow(c, key, label, hint, fg, muted, reset, func() {
			ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if coss.Switch(c, checked, "", coss.CheckOptions{Label: label, Disabled: disabled}).Changed() && m.OnDraft != nil {
					m.OnDraft(f.Key, fmt.Sprint(*checked))
				}
			})
		})
	case settings.FieldEnum:
		value := m.DraftPtr(f.Key, seed)
		settingsFieldRow(c, key, label, hint, fg, muted, reset, func() {
			changed(kSelect(c, value, f.EnumOptions, label, disabled), value)
		})
	case settings.FieldJSON:
		value := m.DraftPtr(f.Key, seed)
		settingsFieldBlock(c, key, label, hint, fg, muted, func() {
			changed(coss.Textarea(c, value, coss.TextareaOptions{Label: label, Disabled: disabled, MaxLines: 12}), value)
		})
	case settings.FieldNumber:
		value := m.DraftPtr(f.Key, seed)
		settingsFieldRow(c, key, label, hint, fg, muted, reset, func() {
			changed(kInput(c, value, coss.InputOptions{Label: label, Disabled: disabled}), value)
		})
	default:
		value := m.DraftPtr(f.Key, seed)
		if secretField(f) {
			settingsFieldRow(c, key, label, hint, fg, muted, reset, func() {
				hidden := m.RevealSecrets == nil || !*m.RevealSecrets
				changed(kInput(c, value, coss.InputOptions{Label: label, Disabled: disabled, Password: hidden}), value)
			})
			return
		}
		if MultilineStringField(f) || strings.Contains(seed, "\n") || strings.Contains(*value, "\n") {
			settingsFieldBlock(c, key, label, hint, fg, muted, func() {
				changed(coss.Textarea(c, value, coss.TextareaOptions{Label: label, Disabled: disabled, MaxLines: 10}), value)
			})
			return
		}
		settingsFieldRow(c, key, label, hint, fg, muted, reset, func() {
			changed(kInput(c, value, coss.InputOptions{Label: label, Disabled: disabled}), value)
		})
	}
}
