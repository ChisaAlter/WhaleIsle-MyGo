package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/plugininventory"
	"whaleisle/internal/dsh"
	"whaleisle/internal/shortcuts"
	"whaleisle/internal/store/session"
	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

func testAgentPresetManager(t *testing.T, presets []map[string]any) *session.AgentPresetManager {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RPCID any `json:"rpcId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var result map[string]any
		switch {
		case strings.HasSuffix(r.URL.Path, "/agentPresets/list"):
			result = map[string]any{"ok": true, "value": map[string]any{"presets": presets}}
		case strings.HasSuffix(r.URL.Path, "/settings/describe"):
			result = map[string]any{"ok": true, "value": map[string]any{
				"writable": true,
				"namespaces": []map[string]any{
					{"ns": "agent-preset-registry", "revision": 1, "value": map[string]any{"selectedDefault": "standard"}},
				},
			}}
		default:
			result = map[string]any{"ok": true, "value": map[string]any{}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": body.RPCID, "result": result})
	}))
	t.Cleanup(srv.Close)
	s := session.New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	mgr := session.NewAgentPresetManager(s)
	mgr.Refresh(context.Background())
	return mgr
}

func TestSettingsModalCmdCtrlFFocusAndGuards(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	i18n.SetLocale(i18n.LocaleZH)

	searchLabel := i18n.T(i18n.KeySettingsNavSearch)
	shortcutEditor := shortcuts.NewEditor(shortcuts.Defaults(), nil, func(map[string]string) error { return nil })
	m := fullRailModel()
	m.Store = store.New()
	m.Desktop = &DesktopAccess{Shortcuts: shortcutEditor}
	m.AppearanceActive = true
	m.OnClose = func() {}

	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
	}, 1100, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	// Ctrl+F focuses the sidebar search input from any section.
	tt.Key(ui.Ctrl, ui.KeyF)
	if !tt.Focused(searchLabel) {
		t.Fatalf("expected Ctrl+F to focus %q", searchLabel)
	}

	// Move focus away to a rail button, then verify Super+F also focuses search.
	if err := tt.Click(i18n.T(i18n.KeySettingsSectionAppearance)); err != nil {
		t.Fatalf("click appearance rail button: %v", err)
	}
	if tt.Focused(searchLabel) {
		t.Fatal("expected focus to leave search input after clicking rail button")
	}
	tt.Key(ui.Super, ui.KeyF)
	if !tt.Focused(searchLabel) {
		t.Fatalf("expected Super+F to focus %q", searchLabel)
	}

	// While shortcut recording is active, Ctrl+F must not hijack focus.
	if err := tt.Click(i18n.T(i18n.KeySettingsSectionAppearance)); err != nil {
		t.Fatalf("click appearance rail button: %v", err)
	}
	shortcutEditor.Recording = "session.new"
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyF)
	if tt.Focused(searchLabel) {
		t.Fatal("Ctrl+F must not hijack focus while shortcut recording is active")
	}
	shortcutEditor.Recording = ""
}

func TestSettingsModalLayeredEscDismissal(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	i18n.SetLocale(i18n.LocaleZH)

	open := true
	closed := 0
	m := fullRailModel()
	m.Store = store.New()
	m.DesktopActive = true
	m.OnClose = func() {
		closed++
		open = false
	}

	tt := ui.NewTester(func(c *ui.Context) {
		if open {
			ModalView(c, m)
		}
	}, 1100, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	// Focus search with Ctrl+F and type a query.
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Type("字体")
	if !tt.HasText(i18n.T(i18n.KeySettingsParitySearchResults)) {
		t.Fatal("expected search results view to render for non-empty query")
	}
	if !tt.HasText(i18n.T(i18n.KeySettingsNavSearchFooter)) {
		t.Fatal("expected search keyboard hints footer while searching")
	}

	// First Esc clears search and stays inside the settings modal.
	tt.Key(0, ui.KeyEscape)
	if !open || closed != 0 {
		t.Fatalf("first Esc with active search should not close modal: open=%v closed=%d", open, closed)
	}
	if tt.HasText(i18n.T(i18n.KeySettingsParitySearchResults)) {
		t.Fatal("first Esc should clear search results and return to active section")
	}

	// Second Esc with empty query closes the modal and calls OnClose.
	tt.Key(0, ui.KeyEscape)
	if open || closed != 1 {
		t.Fatalf("second Esc with empty search should close modal: open=%v closed=%d", open, closed)
	}
}

func TestSettingsSearchActiveDescendantKeyboardNavAndIME(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	i18n.SetLocale(i18n.LocaleZH)

	activeSection := SectionGeneral
	var searchState *settingsSearch
	var jumpState *settingsSearchJump

	m := fullRailModel()
	m.Store = store.New()
	m.OnSelectDesktop = func() { activeSection = SectionGeneral }
	m.OnSelectAppearance = func() { activeSection = SectionAppearance }
	m.OnSelectInterface = func() { activeSection = SectionInterface }
	m.OnSelectConversation = func() { activeSection = SectionConversation }
	m.OnSelectModels = func() { activeSection = SectionModels }
	m.OnSelectAgentPresets = func() { activeSection = SectionAgentPresets }
	m.OnSelectPlugins = func() { activeSection = SectionPlugins }
	m.OnClose = func() {}

	setActive := func(m Model) Model {
		m.DesktopActive = activeSection == SectionGeneral
		m.AppearanceActive = activeSection == SectionAppearance
		m.InterfaceActive = activeSection == SectionInterface
		m.ConversationActive = activeSection == SectionConversation
		m.ModelsActive = activeSection == SectionModels
		m.AgentPresetsActive = activeSection == SectionAgentPresets
		m.PluginsActive = activeSection == SectionPlugins
		return m
	}

	tt := ui.NewTester(func(c *ui.Context) {
		searchState = settingsSearchState(c)
		jumpState = settingsSearchJumpState(c)
		ModalView(c, setActive(m))
	}, 1100, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Type("字体")

	available := map[SectionID]bool{}
	for _, nav := range primaryNavigation(m, m.Store.Published().Value) {
		available[nav.id] = true
	}
	matches := settingsSearchMatches(m, available, "字体")
	if len(matches) < 2 {
		t.Fatalf("expected at least 2 matches for 字体, got %d", len(matches))
	}
	if searchState.Highlight != 0 {
		t.Fatalf("expected initial highlight 0, got %d", searchState.Highlight)
	}

	// Move highlight down to index 1, then down to index 2 (or wrap), then back up to 1.
	tt.Key(0, ui.KeyDown)
	if searchState.Highlight != 1 {
		t.Fatalf("expected highlight 1 after Down, got %d", searchState.Highlight)
	}
	tt.Key(0, ui.KeyDown)
	wantAfterSecondDown := 2 % len(matches)
	if searchState.Highlight != wantAfterSecondDown {
		t.Fatalf("expected highlight %d after second Down, got %d", wantAfterSecondDown, searchState.Highlight)
	}
	tt.Key(0, ui.KeyUp)
	if searchState.Highlight != 1 {
		t.Fatalf("expected highlight 1 after Up, got %d", searchState.Highlight)
	}

	// IME composition: Enter while composing commits preedit without activating the search result.
	tt.Compose("zi", 2)
	tt.Key(0, ui.KeyEnter)
	if strings.TrimSpace(searchState.Query) == "" {
		t.Fatal("Enter during IME composition must not activate search result")
	}
	tt.Compose("", 0)
	tt.Key(0, ui.KeyBackspace)
	tt.Key(0, ui.KeyBackspace)
	// Query changed back to "字体", resetting highlight to 0; press Down to select matches[1].
	if searchState.Highlight != 0 {
		t.Fatalf("expected highlight to reset to 0 after query edit, got %d", searchState.Highlight)
	}
	tt.Key(0, ui.KeyDown)
	if searchState.Highlight != 1 {
		t.Fatalf("expected highlight 1 after Down, got %d", searchState.Highlight)
	}

	// Now press Enter when not composing -> activates matches[1], not matches[0].
	wantTarget := matches[1].target
	wantSection := matches[1].section
	tt.Key(0, ui.KeyEnter)
	if strings.TrimSpace(searchState.Query) != "" {
		t.Fatalf("expected query to clear after Enter activation, got %q", searchState.Query)
	}
	if activeSection != wantSection {
		t.Fatalf("expected active section %q after activating matches[1], got %q", wantSection, activeSection)
	}
	if jumpState.Target != wantTarget {
		t.Fatalf("expected jump target %q (matches[1]), got %q", wantTarget, jumpState.Target)
	}
}

func TestSettingsRailKeyboardNavigation(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	i18n.SetLocale(i18n.LocaleZH)

	selected := SectionGeneral
	m := fullRailModel()
	m.Store = store.New()
	m.DesktopActive = true
	m.OnSelectDesktop = func() { selected = SectionGeneral }
	m.OnSelectAppearance = func() { selected = SectionAppearance }
	m.OnSelectInterface = func() { selected = SectionInterface }
	m.OnSelectConversation = func() { selected = SectionConversation }
	m.OnSelectModels = func() { selected = SectionModels }
	m.OnSelectAgentPresets = func() { selected = SectionAgentPresets }
	m.OnSelectSkills = func() { selected = SectionSkills }
	m.OnSelectMCP = func() { selected = SectionMCP }
	m.OnSelectPlugins = func() { selected = SectionPlugins }
	m.OnSelectFeatures = func() { selected = SectionFeatures }
	m.OnSelectAbout = func() { selected = SectionAbout }
	m.OnClose = func() {}

	entries := primaryNavigation(m, m.Store.Published().Value)
	if len(entries) < 4 {
		t.Fatalf("expected at least 4 rail entries, got %d", len(entries))
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
	}, 1100, 620)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	firstLabel := navigationLabel(m, entries[0].id)
	secondLabel := navigationLabel(m, entries[1].id)
	lastLabel := navigationLabel(m, entries[len(entries)-1].id)

	if err := tt.Click(firstLabel); err != nil {
		t.Fatalf("click first rail entry %q: %v", firstLabel, err)
	}
	if !tt.Focused(firstLabel) {
		t.Fatalf("expected %q to be focused", firstLabel)
	}

	// Down moves focus to second entry.
	tt.Key(0, ui.KeyDown)
	if !tt.Focused(secondLabel) {
		t.Fatalf("expected Down to focus %q", secondLabel)
	}

	// End jumps to the last visible rail entry.
	tt.Key(0, ui.KeyEnd)
	if !tt.Focused(lastLabel) {
		t.Fatalf("expected End to focus %q", lastLabel)
	}

	// Home jumps back to the first visible rail entry.
	tt.Key(0, ui.KeyHome)
	if !tt.Focused(firstLabel) {
		t.Fatalf("expected Home to focus %q", firstLabel)
	}

	// Up wraps to the last entry, and Enter activates it.
	tt.Key(0, ui.KeyUp)
	if !tt.Focused(lastLabel) {
		t.Fatalf("expected Up from first entry to wrap to %q", lastLabel)
	}
	tt.Key(0, ui.KeyEnter)
	if selected != entries[len(entries)-1].id {
		t.Fatalf("expected Enter on %q to select %q, got %q", lastLabel, entries[len(entries)-1].id, selected)
	}
}

func TestSettingsSearchDynamicAgentPresetsAndPluginsBilingualAndFocusHandoff(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })

	mgr := testAgentPresetManager(t, []map[string]any{
		{"id": "standard", "isDefault": true},
		{"id": "ptc"},
		{"id": "fullstack-dev", "name": "Fullstack Dev", "description": "End-to-end coding helper"},
		{"id": "hidden-ok", "name": "Hidden Healthy", "hidden": true},
		{"id": "hidden-broken", "name": "Broken Mode", "hidden": true, "broken": "invalid spec"},
	})

	clearedPluginQuery := false
	invSnap := plugininventory.Snapshot{
		Connected:  true,
		Ready:      true,
		Query:      "old-filter",
		GlobalOpen: false,
		Global: []plugininventory.Row{
			{
				Key:           "global:tool-schedule",
				EntryID:       "include:tool-schedule",
				Module:        "tool-schedule",
				Enabled:       "enabled",
				Phase:         "active",
				Title:         json.RawMessage(`"tool-schedule"`),
				Description:   json.RawMessage(`"Model-facing reminder management tools"`),
				MetadataError: "Bearer sk-never-leak-plugin-secret-999",
			},
			{
				Key:         "global:dup-plugin",
				EntryID:     "include:dup-plugin",
				Module:      "dup-plugin",
				Enabled:     "enabled",
				Phase:       "active",
				Title:       json.RawMessage(`"dup-plugin"`),
				Description: json.RawMessage(`"Duplicate inventory copy"`),
			},
		},
	}

	selectedPreset := ""
	activeSection := SectionGeneral
	m := fullRailModel()
	m.Store = store.New()
	m.AgentPresets = &AgentPresetsAccess{
		Manager:  mgr,
		Selected: &selectedPreset,
	}
	m.Plugins = &PluginsAccess{
		Rows: []PluginRow{
			{Name: "dup-plugin", Status: "enabled", Error: "sk-secret-row-error-token-777"},
			{Name: "memory-notes", Status: "disabled"},
		},
		Inventory: &PluginInventoryAccess{
			Snapshot: invSnap,
			OnQuery: func(q string) {
				if q == "" {
					clearedPluginQuery = true
				}
				invSnap.Query = q
			},
			OnToggleGlobal: func() {
				invSnap.GlobalOpen = !invSnap.GlobalOpen
			},
		},
	}
	m.OnSelectDesktop = func() { activeSection = SectionGeneral }
	m.OnSelectAgentPresets = func() { activeSection = SectionAgentPresets }
	m.OnSelectPlugins = func() { activeSection = SectionPlugins }
	m.OnClose = func() {}

	available := map[SectionID]bool{}
	for _, nav := range primaryNavigation(m, m.Store.Published().Value) {
		available[nav.id] = true
	}

	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		i18n.SetLocale(locale)

		// 1. Agent preset match by ID & description
		presetMatches := settingsSearchMatches(m, available, "fullstack-dev")
		if len(presetMatches) == 0 || presetMatches[0].target != "preset-row/fullstack-dev" || presetMatches[0].section != SectionAgentPresets {
			t.Fatalf("[%s] expected preset-row/fullstack-dev match, got %+v", locale, presetMatches)
		}

		// 2. Hidden healthy preset must be skipped; broken hidden preset is kept.
		if got := settingsSearchMatches(m, available, "hidden-ok"); len(got) != 0 {
			t.Fatalf("[%s] healthy hidden preset leaked into search: %+v", locale, got)
		}
		if got := settingsSearchMatches(m, available, "hidden-broken"); len(got) == 0 || got[0].target != "preset-row/hidden-broken" {
			t.Fatalf("[%s] expected hidden broken preset to remain searchable, got %+v", locale, got)
		}

		// 3. DisableDeveloperTools filters coding-tool presets (built-in ptc).
		if got := settingsSearchMatches(m, available, "ptc"); len(got) == 0 || got[0].target != "preset-row/ptc" {
			t.Fatalf("[%s] expected built-in ptc preset when DisableDeveloperTools=false, got %+v", locale, got)
		}
		noDev := m
		apCopy := *m.AgentPresets
		apCopy.DisableDeveloperTools = true
		noDev.AgentPresets = &apCopy
		if got := settingsSearchMatches(noDev, available, "ptc"); len(got) != 0 {
			t.Fatalf("[%s] coding-tools preset leaked when DisableDeveloperTools=true: %+v", locale, got)
		}

		// 4. Plugin rows & inventory rows are indexed and deduplicated.
		dupMatches := settingsSearchMatches(m, available, "dup-plugin")
		dupCount := 0
		for _, match := range dupMatches {
			if match.target == "builtin-plugin/dup-plugin" {
				dupCount++
			}
		}
		if dupCount != 1 {
			t.Fatalf("[%s] expected exactly 1 deduplicated dup-plugin entry, got %d", locale, dupCount)
		}

		schedMatches := settingsSearchMatches(m, available, "tool-schedule")
		if len(schedMatches) == 0 || schedMatches[0].target != "builtin-plugin/tool-schedule" || schedMatches[0].section != SectionPlugins {
			t.Fatalf("[%s] expected builtin-plugin/tool-schedule match, got %+v", locale, schedMatches)
		}

		// 5. Secrets/errors never leak into search index.
		for _, secret := range []string{"sk-never-leak-plugin-secret-999", "sk-secret-row-error-token-777"} {
			if got := settingsSearchMatches(m, available, secret); len(got) != 0 {
				t.Fatalf("[%s] secret %q leaked into search matches: %+v", locale, secret, got)
			}
		}
	}

	// 6. End-to-end jump + highlight + focus handoff to preset card and plugin card.
	i18n.SetLocale(i18n.LocaleZH)
	var jumpState *settingsSearchJump
	jumpFocused := false
	tt := ui.NewTester(func(c *ui.Context) {
		jumpState = settingsSearchJumpState(c)
		cur := m
		cur.DesktopActive = activeSection == SectionGeneral
		cur.AgentPresetsActive = activeSection == SectionAgentPresets
		cur.PluginsActive = activeSection == SectionPlugins
		cur.Plugins.Inventory.Snapshot = invSnap
		ModalView(c, cur)
		jumpFocused = jumpState.FocusHandle.Focused(c)
	}, 1100, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	// Jump to Agent Preset card via Cmd/Ctrl+F + Type + Enter
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Type("fullstack-dev")
	tt.Key(0, ui.KeyEnter)
	if activeSection != SectionAgentPresets {
		t.Fatalf("expected jump to SectionAgentPresets, got %q", activeSection)
	}
	if jumpState.HighlightedKey != "preset-row/fullstack-dev" {
		t.Fatalf("expected preset-row/fullstack-dev highlighted, got %q", jumpState.HighlightedKey)
	}
	if !jumpFocused {
		t.Fatal("expected jumped preset card to receive keyboard focus")
	}

	// Jump to Plugin card via Cmd/Ctrl+F + Type + Enter, verifying prepare() clears plugin query
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Type("tool-schedule")
	tt.Key(0, ui.KeyEnter)
	if activeSection != SectionPlugins {
		t.Fatalf("expected jump to SectionPlugins, got %q", activeSection)
	}
	if !clearedPluginQuery {
		t.Fatal("expected plugin search prepare() to clear internal plugin filter query")
	}
	if jumpState.HighlightedKey != "builtin-plugin/tool-schedule" {
		t.Fatalf("expected builtin-plugin/tool-schedule highlighted, got %q", jumpState.HighlightedKey)
	}
	if !jumpFocused {
		t.Fatal("expected jumped plugin card to receive keyboard focus")
	}
}
