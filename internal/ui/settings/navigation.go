package settings

import (
	"context"

	"github.com/egoist/mygo/ui"

	store "whaleisle/internal/store/settings"
	usagestore "whaleisle/internal/store/usage"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

// navigationEntry is one feature's place in the original settings rail.
type navigationEntry struct {
	id       SectionID
	icon     string
	onSelect func()
}

// navigationGroup is one labelled block of the rail. The installed 0.3.13 rail
// is grouped (账户 / 通用 / 智能体 / 功能 / 其他) rather than one flat list.
type navigationGroup struct {
	label   string
	entries []navigationEntry
}

// ContributedSection is a real plugin-owned native settings destination. The
// application retains its owner handle and supplies the existing SectionContent
// when selected; the rail never mounts a separate plugin navigation instance.
type ContributedSection struct {
	ID            SectionID
	Label         string
	OnSelect      func()
	SearchEntries []ContributedSearchEntry
}

// ContributedSearchEntry uses the same target/reveal IDs as the actual body.
type ContributedSearchEntry struct {
	Title, Description, Target string
	Reveal                     []string
}

func navigationLabel(m Model, id SectionID) string {
	for _, contribution := range m.ContributedSections {
		if contribution.ID == id && contribution.Label != "" {
			return contribution.Label
		}
	}
	return sectionLabel(id)
}

func sectionEnabled(m Model, snap store.ViewState, id SectionID) bool {
	switch id {
	case SectionAccount:
		return m.Account != nil && (usagestore.AccountStatusSignedIn(m.Account.Status) || m.AccountActive)
	case SectionUsageStats:
		return m.OnOpenUsage != nil
	case SectionGeneral:
		return true
	case SectionAppearance:
		return m.Appearance != nil
	case SectionInterface:
		return m.Interface != nil
	case SectionConversation:
		return m.Conversation != nil
	case SectionModels:
		return m.Models != nil
	case SectionAgentPresets:
		return m.AgentPresets != nil
	case SectionSkills:
		return m.Skills != nil
	case SectionMCP:
		return m.MCP != nil
	case SectionPlugins:
		return m.Plugins != nil
	case SectionMarket:
		return m.OnOpenMarket != nil
	case SectionFeatures:
		return m.Features != nil
	case SectionVoice:
		return m.OnSelectVoice != nil
	case SectionDeepSeekAPIs:
		return m.OnSelectDeepSeekAPIs != nil
	case SectionPet:
		return m.Pet != nil
	case SectionRemoteWorkspace:
		return m.OnOpenRemoteWorkspace != nil
	case SectionAbout:
		return m.About != nil
	}
	for _, contribution := range m.ContributedSections {
		if contribution.ID == id && contribution.ID != "" && contribution.ID != SectionAbout && contribution.Label != "" && contribution.OnSelect != nil {
			return true
		}
	}
	return false
}

func activeSection(m Model, snap store.ViewState) (active SectionID) {
	defer func() {
		if sectionEnabled(m, snap, active) {
			return
		}
		if m.Account != nil && (usagestore.AccountStatusSignedIn(m.Account.Status) || m.AccountActive) {
			active = SectionAccount
			return
		}
		if m.OnOpenUsage != nil {
			active = SectionUsageStats
			return
		}
		active = SectionGeneral
	}()
	if m.ActiveSection != "" && m.SectionContent != nil {
		return m.ActiveSection
	}
	for _, item := range []struct {
		active bool
		id     SectionID
	}{
		{m.DesktopActive, SectionGeneral}, {m.AccountActive, SectionAccount},
		{m.CredentialsActive, SectionGeneral}, {m.AppearanceActive, SectionAppearance},
		{m.InterfaceActive, SectionInterface}, {m.ConversationActive, SectionConversation},
		{m.FeaturesActive, SectionFeatures}, {m.ModelsActive, SectionModels},
		{m.PluginsActive, SectionPlugins}, {m.SkillsActive, SectionSkills},
		{m.AgentPresetsActive, SectionAgentPresets}, {m.MCPActive, SectionMCP}, {m.AboutActive, SectionAbout},
	} {
		if item.active {
			return item.id
		}
	}
	switch snap.SelectedNS {
	case "pet", "live2d":
		return SectionPet
	}
	return SectionGeneral
}

func navigationMemoKey(k *memoKey, m Model, snap store.ViewState) {
	k.b(
		m.Account != nil && (usagestore.AccountStatusSignedIn(m.Account.Status) || m.AccountActive),
		m.OnOpenUsage != nil,
		m.Appearance != nil,
		m.Interface != nil,
		m.Conversation != nil,
		m.Models != nil,
		m.AgentPresets != nil,
		m.Skills != nil,
		m.MCP != nil,
		m.Plugins != nil,
		m.OnOpenMarket != nil,
		m.Features != nil,
		m.OnSelectVoice != nil,
		m.OnSelectDeepSeekAPIs != nil,
		m.Pet != nil,
		m.OnOpenRemoteWorkspace != nil,
		m.About != nil,
		m.Desktop != nil,
		m.OnSelectDesktop != nil,
		m.OnSelectNamespace != nil,
		m.Store != nil,
	).u(uint64(len(m.ContributedSections)))
	if len(m.ContributedSections) > 0 {
		for _, c := range m.ContributedSections {
			k.s(string(c.ID), c.Label).b(c.OnSelect != nil)
		}
	}
	k.s(generalNamespace(snap))
}

// ActiveSectionID reports the same effective destination the settings body
// paints, including contributed and namespace-backed sections.
func ActiveSectionID(m Model) SectionID {
	var snapshot store.ViewState
	if m.Store != nil {
		snapshot = m.Store.Published().Value
	}
	return activeSection(m, snapshot)
}

// primaryNavigation is the feature rail flattened in reading order.
func primaryNavigation(m Model, snap store.ViewState) []navigationEntry {
	var entries []navigationEntry
	for _, group := range navigationGroups(m, snap) {
		entries = append(entries, group.entries...)
	}
	return entries
}

// navigationGroups is the feature rail as the installed build lays it out.
// Implementation namespaces such as remote-workspace are configuration sections
// inside a page, never top-level destinations.
func navigationGroups(m Model, snap store.ViewState) []navigationGroup {
	var account, general, agents, features, other []navigationEntry
	add := func(into *[]navigationEntry, id SectionID, icon string, enabled bool, selectPage func()) {
		if enabled {
			*into = append(*into, navigationEntry{id, icon, selectPage})
		}
	}
	selectNamespace := func(ns string) func() {
		return func() {
			if m.OnSelectNamespace != nil {
				m.OnSelectNamespace(ns)
			} else if m.Store != nil {
				m.Store.Select(ns)
			}
		}
	}
	selectGeneral := m.OnSelectDesktop
	if m.Desktop == nil || selectGeneral == nil {
		selectGeneral = selectNamespace(generalNamespace(snap))
	}
	// The installed account contribution registers only after credentials are
	// stored. An explicitly opened sign-in flow keeps its dedicated page, while
	// the existing account menu/General sign-in entry remains available unsigned.
	add(&account, SectionAccount, "SettingsOutline", m.Account != nil && (usagestore.AccountStatusSignedIn(m.Account.Status) || m.AccountActive), m.OnSelectAccount)
	add(&account, SectionUsageStats, "ChartOutline", m.OnOpenUsage != nil, m.OnOpenUsage)
	add(&general, SectionGeneral, "SettingsOutline", true, selectGeneral)
	add(&general, SectionAppearance, "LightOutline", m.Appearance != nil, m.OnSelectAppearance)
	add(&general, SectionInterface, "PanelLeftOutline", m.Interface != nil, m.OnSelectInterface)
	add(&general, SectionConversation, "BrowseOutline", m.Conversation != nil, m.OnSelectConversation)
	add(&agents, SectionModels, "DataOutline", m.Models != nil, m.OnSelectModels)
	add(&agents, SectionAgentPresets, "AgentPresetOutline", m.AgentPresets != nil, m.OnSelectAgentPresets)
	add(&agents, SectionSkills, "SkillOutline", m.Skills != nil, m.OnSelectSkills)
	add(&agents, SectionMCP, "ServerOutline", m.MCP != nil, m.OnSelectMCP)
	add(&agents, SectionPlugins, "PersonalizationOutline", m.Plugins != nil, m.OnSelectPlugins)
	add(&agents, SectionMarket, "BrowseOutline", m.OnOpenMarket != nil, m.OnOpenMarket)
	add(&features, SectionFeatures, "PersonalizationOutline", m.Features != nil, m.OnSelectFeatures)
	add(&features, SectionVoice, "MicrophoneOutline", m.OnSelectVoice != nil, m.OnSelectVoice)
	add(&features, SectionDeepSeekAPIs, "CodeOutline", m.OnSelectDeepSeekAPIs != nil, m.OnSelectDeepSeekAPIs)
	add(&features, SectionPet, "SettingsOutline", m.Pet != nil, selectNamespace("pet"))
	add(&features, SectionRemoteWorkspace, "ServerOutline", m.OnOpenRemoteWorkspace != nil, m.OnOpenRemoteWorkspace)
	seen := map[SectionID]bool{}
	for _, list := range [][]navigationEntry{account, general, agents, features} {
		for _, entry := range list {
			seen[entry.id] = true
		}
	}
	for _, contribution := range m.ContributedSections {
		if contribution.ID == "" || contribution.ID == SectionAbout || seen[contribution.ID] || contribution.Label == "" || contribution.OnSelect == nil {
			continue
		}
		seen[contribution.ID] = true
		add(&features, contribution.ID, "SettingsOutline", true, contribution.OnSelect)
	}
	add(&other, SectionAbout, "InfoOutline", m.About != nil, m.OnSelectAbout)
	var groups []navigationGroup
	for _, group := range []navigationGroup{
		{i18n.T(i18n.KeySettingsNavGroupAccount), account},
		{i18n.T(i18n.KeySettingsNavGroupGeneral), general},
		{i18n.T(i18n.KeySettingsNavGroupAgents), agents},
		{i18n.T(i18n.KeySettingsNavGroupFeatures), features},
		{i18n.T(i18n.KeySettingsNavGroupOther), other},
	} {
		if len(group.entries) > 0 {
			groups = append(groups, group)
		}
	}
	return groups
}

// generalNavigation paints the General page's own rows: the account entry, then
// the configuration browser folded under Advanced. The browser used to lead the
// page as a button strip plus a namespace dropdown, which read as an internal
// tool rather than as settings.
func generalNavigation(c *ui.Context, m Model, snap store.ViewState, fg, muted ui.Color) {
	if m.Account != nil && !usagestore.AccountStatusSignedIn(m.Account.Status) && (m.OnSignIn != nil || m.OnSelectAccount != nil) {
		bodyPreferenceRow(c, "general-account", i18n.T(i18n.KeySettingsSectionAccount), "", fg, muted, func() {
			if kPrimary(c, i18n.T(i18n.KeySettingsAccountSignIn), false).Clicked() {
				if m.OnSignIn != nil {
					m.OnSignIn()
				} else {
					m.OnSelectAccount()
				}
			}
		})
	}
	bodyDisclosure(c, "settings-advanced", i18n.T(i18n.KeySurfacesSettingsAdvanced), func() {
		advancedNavigation(c, m, snap, fg, muted)
	})
}

// advancedNavigation is the namespace browser: the backed desktop and credential
// pages, the live filter, the namespace chooser and a describe refresh.
func advancedNavigation(c *ui.Context, m Model, snap store.ViewState, fg, muted ui.Color) {
	ui.Text(c, i18n.T(i18n.KeySurfacesSettingsDevHint)).FillWidth().FontSize(11).FixedLineHeight(16).TextColor(muted)
	ui.Row(c).FillWidth().Wrap().Gap(design.Sp(2)).Children(func() {
		if m.Desktop != nil && m.OnSelectDesktop != nil && kButton(c, i18n.T(i18n.KeySettingsDesktopNav)).Clicked() {
			m.OnSelectDesktop()
		}
		if m.OnSelectNamespace != nil && kButton(c, sectionLabel(SectionGeneral)).Clicked() {
			m.OnSelectNamespace(generalNamespace(snap))
		}
		if m.Credentials != nil && m.OnSelectCredentials != nil && kButton(c, i18n.T(i18n.KeySettingsCredNav)).Clicked() {
			m.OnSelectCredentials()
		}
	})
	if m.About == nil && hasDesktopDiagnostics(m.Desktop) {
		desktopDiagnostics(c, m.Desktop, fg, muted)
	}
	if m.Store == nil {
		return
	}
	ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Children(func() {
		if m.FilterPtr != nil {
			kInput(c, m.FilterPtr, coss.InputOptions{Placeholder: i18n.T(i18n.KeySurfacesSettingsFilter)})
		}
		names := []string{}
		for _, ns := range snap.Namespaces {
			if !dedicatedNamespace(ns.NS) || ns.NS == "general" {
				names = append(names, ns.NS)
			}
		}
		query := ""
		if m.FilterPtr != nil {
			query = *m.FilterPtr
		}
		filtered := FilterNamespaces(names, query)
		if len(filtered) > 0 {
			labels := make([]string, len(filtered))
			selected := ""
			for index, ns := range filtered {
				labels[index] = sectionLabel(SectionForNamespace(ns)) + " · " + ns
				if ns == snap.SelectedNS {
					selected = labels[index]
				}
			}
			kSelect(c, &selected, labels, i18n.T(i18n.KeySurfacesSettingsNamespace), false).FillWidth().OnChange(func() {
				for index, label := range labels {
					if label != selected {
						continue
					}
					namespace := filtered[index]
					if m.OnSelectNamespace != nil {
						m.OnSelectNamespace(namespace)
					} else {
						m.Store.Select(namespace)
					}
					break
				}
			})
		} else if len(names) > 0 {
			ui.Text(c, i18n.T(i18n.KeySurfacesSettingsFilterEmpty)).FontSize(11).TextColor(muted)
		}
		if kButton(c, i18n.T(i18n.KeySurfacesSettingsRefresh)).AlignSelf(ui.Start).Clicked() {
			m.Store.RefreshDescribe(context.Background())
		}
	})
}
