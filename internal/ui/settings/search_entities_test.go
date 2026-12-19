package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/mcpconfig"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/shortcuts"
	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

func searchEntityProviderStore(t *testing.T) *store.Store {
	t.Helper()
	schema := json.RawMessage(`{"uid":1,"refs":{"1":{"type":"object","dict":{"apiKey":2,"baseURL":2}},"2":{"type":"string"}}}`)
	s := store.New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://127.0.0.1:1"}, HTTP: &http.Client{Transport: galleryTransport(func(r *http.Request) (*http.Response, error) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := map[string]any{"ok": true, "value": map[string]any{"writable": true, "namespaces": []map[string]any{
			{"ns": "llm-openai", "revision": 1, "schema": schema, "value": map[string]any{"apiKey": "sk-super-secret-openai-key", "baseURL": "https://api.openai.com/v1"}},
			{"ns": "llm-deepseek-account", "revision": 1, "schema": schema, "user": map[string]any{"models": []any{"deepseek-chat"}}, "value": map[string]any{"models": []any{"deepseek-chat"}}},
		}}}
		switch req["method"] {
		case "llm/listConfigurableProviders":
			result = map[string]any{"ok": true, "value": []map[string]any{
				{"provider": "openai", "displayName": "OpenAI", "settingsNs": "llm-openai"},
				{"provider": "deepseek-account", "displayName": "DeepSeek Account", "settingsNs": "llm-deepseek-account"},
			}}
		case "llm/listProviders":
			result = map[string]any{"ok": true, "value": []map[string]any{
				{"id": "openai"},
				{"id": "deepseek-account"},
			}}
		case "session/modelCatalog":
			result = map[string]any{"ok": true, "value": map[string]any{"providers": []any{}}}
		}
		rec := httptest.NewRecorder()
		_ = json.NewEncoder(rec).Encode(map[string]any{"type": "server-response", "rpcId": req["rpcId"], "result": result})
		return rec.Result(), nil
	})}}, nil)
	s.RefreshDescribe(context.Background())
	s.EnsureProviderDirectory(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		loadingDescribe := s.Snapshot().Value.Loading
		_, loadingDir, _ := s.ConfigurableProviders()
		if !loadingDescribe && !loadingDir {
			break
		}
		time.Sleep(time.Millisecond)
	}
	return s
}

func TestSettingsSearchEntitiesMatchBilingualAndExcludeSecrets(t *testing.T) {
	previous := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(previous) })

	s := searchEntityProviderStore(t)
	shortcutEditor := shortcuts.NewEditor(shortcuts.Defaults(), nil, func(map[string]string) error { return nil })

	m := fullRailModel()
	m.Store = s
	m.Desktop = &DesktopAccess{Shortcuts: shortcutEditor}
	m.MCP = &MCPAccess{
		Servers: []MCPServerRow{
			{
				ID:         "fs-local",
				ServerName: "Filesystem Server",
				Origin:     "managed",
				Enabled:    true,
				Writable:   true,
				Summary:    "stdio · npx mcp-fs",
			},
		},
		Catalog: &MCPCatalogAccess{
			Snapshot: mcpconfig.Snapshot{
				Query:         "fs",
				EnabledFilter: "enabled",
				Rows: []api.McpServerSnapshotServersItem{
					{
						Id:      "fs-local",
						Origin:  "managed",
						Enabled: true,
						Spec:    json.RawMessage(`{"serverName":"Filesystem Server","transport":"stdio","command":"npx","args":["mcp-fs"],"env":{"SECRET_TOKEN":"ghp_never_index_this_env"}}`),
					},
					{
						Id:      "github-hidden",
						Origin:  "managed",
						Enabled: false,
						Spec:    json.RawMessage(`{"serverName":"GitHub MCP","transport":"streamable-http","url":"https://mcp.github.example","headers":{"Authorization":"Bearer secret-bearer-value-123"}}`),
					},
				},
			},
		},
	}
	m.Skills = &SkillsAccess{
		Skills: []SkillRow{
			{
				Name:        "deploy-helper",
				Source:      "user-dsh",
				Description: "Deploy production release safely",
				Groups:      []string{"Backend"},
			},
		},
	}

	available := map[SectionID]bool{}
	for _, nav := range primaryNavigation(m, s.Published().Value) {
		available[nav.id] = true
	}

	// Verify both ZH and EN matching across all 4 entity categories.
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		i18n.SetLocale(locale)

		// 1. MCP visible + hidden catalog row merged by ID
		mcpMatches := settingsSearchMatches(m, available, "github-hidden")
		if len(mcpMatches) == 0 || mcpMatches[0].target != "mcp-server/github-hidden" || mcpMatches[0].section != SectionMCP {
			t.Fatalf("[%s] expected mcp-server/github-hidden match, got %+v", locale, mcpMatches)
		}
		// Ensure fs-local is not duplicated when present in both Servers and Catalog.Snapshot.Rows
		fsMatches := settingsSearchMatches(m, available, "fs-local")
		fsCount := 0
		for _, match := range fsMatches {
			if match.target == "mcp-server/fs-local" {
				fsCount++
			}
		}
		if fsCount != 1 {
			t.Fatalf("[%s] expected exactly 1 mcp-server/fs-local entry, got %d", locale, fsCount)
		}

		// 2. Skill entry with group reveal
		skillMatches := settingsSearchMatches(m, available, "deploy-helper backend")
		if len(skillMatches) == 0 || skillMatches[0].target != "skill-row/user-dsh/deploy-helper" || skillMatches[0].section != SectionSkills {
			t.Fatalf("[%s] expected skill-row/user-dsh/deploy-helper match, got %+v", locale, skillMatches)
		}
		if len(skillMatches[0].reveal) != 1 || skillMatches[0].reveal[0] != "skill-group/Backend" {
			t.Fatalf("[%s] expected reveal [skill-group/Backend], got %v", locale, skillMatches[0].reveal)
		}

		// 3. Model provider cards (standard + localized deepseek-account)
		openaiMatches := settingsSearchMatches(m, available, "openai")
		foundOpenAI := false
		for _, match := range openaiMatches {
			if match.target == "model-provider-openai" && match.section == SectionModels {
				foundOpenAI = true
				break
			}
		}
		if !foundOpenAI {
			t.Fatalf("[%s] expected model-provider-openai match, got %+v", locale, openaiMatches)
		}
		dsQuery := "DeepSeek 账号"
		if locale == i18n.LocaleEN {
			dsQuery = "DeepSeek Account"
		}
		dsMatches := settingsSearchMatches(m, available, dsQuery)
		foundDS := false
		for _, match := range dsMatches {
			if match.target == "model-provider-deepseek-account" && match.section == SectionModels {
				foundDS = true
				break
			}
		}
		if !foundDS {
			t.Fatalf("[%s] expected model-provider-deepseek-account match for %q, got %+v", locale, dsQuery, dsMatches)
		}

		// 4. Shortcut command matching by localized label, command ID, and formatted display binding
		shortcutQuery := "切换左侧栏"
		if locale == i18n.LocaleEN {
			shortcutQuery = "Toggle left sidebar"
		}
		for _, q := range []string{shortcutQuery, "sidebar.toggle", shortcuts.FormatDisplay("Mod+B")} {
			scMatches := settingsSearchMatches(m, available, q)
			foundSC := false
			for _, match := range scMatches {
				if match.target == "shortcut-sidebar.toggle" && match.section == SectionGeneral {
					foundSC = true
					break
				}
			}
			if !foundSC {
				t.Fatalf("[%s] expected shortcut-sidebar.toggle match for %q, got %+v", locale, q, scMatches)
			}
		}

		// 5. Credential / secret non-leakage check
		for _, entry := range searchEntries(m) {
			combined := entry.title + " " + entry.detail
			for _, secret := range []string{"sk-super-secret-openai-key", "ghp_never_index_this_env", "secret-bearer-value-123"} {
				if strings.Contains(combined, secret) {
					t.Fatalf("[%s] search entry %q leaked secret %q", locale, entry.target, secret)
				}
			}
		}
	}
}

func TestSettingsSearchEntitiesNilSafe(t *testing.T) {
	entries := searchEntries(Model{})
	if len(entries) == 0 {
		t.Fatalf("expected static search entries even with zero Model")
	}
	entries = searchEntries(Model{
		Desktop: &DesktopAccess{},
		MCP:     &MCPAccess{},
		Skills:  &SkillsAccess{},
		Models:  &ModelsAccess{},
	})
	if len(entries) == 0 {
		t.Fatalf("expected static search entries with nil sub-accessors")
	}
}

func TestSettingsSearchJumpMCPClearsLocalFilterAndHighlights(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	allServers := []MCPServerRow{
		{ID: "fs-local", ServerName: "Filesystem Server", Origin: "managed", Enabled: true, Writable: true, Summary: "stdio · npx mcp-fs"},
		{ID: "github-hidden", ServerName: "GitHub MCP", Origin: "managed", Enabled: false, Writable: true, Summary: "HTTP · https://mcp.github.example"},
	}
	m := fullRailModel()
	queryCleared := false
	filterReset := false
	m.MCP = &MCPAccess{
		HasListRPC: true,
		Servers:    []MCPServerRow{allServers[0]},
		Catalog: &MCPCatalogAccess{
			Snapshot: mcpconfig.Snapshot{
				Query:         "fs",
				EnabledFilter: "enabled",
				Rows: []api.McpServerSnapshotServersItem{
					{Id: "fs-local", Origin: "managed", Enabled: true, Spec: json.RawMessage(`{"serverName":"Filesystem Server","transport":"stdio","command":"npx"}`)},
					{Id: "github-hidden", Origin: "managed", Enabled: false, Spec: json.RawMessage(`{"serverName":"GitHub MCP","transport":"streamable-http","url":"https://mcp.github.example"}`)},
				},
			},
		},
	}
	m.MCP.Catalog.OnQuery = func(q string) {
		m.MCP.Catalog.Snapshot.Query = q
		if q == "" {
			queryCleared = true
			m.MCP.Servers = allServers
		}
	}
	m.MCP.Catalog.OnFilter = func(f string) {
		m.MCP.Catalog.Snapshot.EnabledFilter = f
		if f == "all" {
			filterReset = true
			m.MCP.Servers = allServers
		}
	}

	var highlightedKey string
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
		highlightedKey = settingsSearchJumpState(c).HighlightedKey
	}, 1440, 920)

	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("GitHub MCP")
	if !tt.HasText("GitHub MCP") {
		t.Fatalf("search results missing GitHub MCP: %v", tt.Texts())
	}
	if err := tt.Click("GitHub MCP"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !queryCleared || !filterReset {
		t.Fatalf("expected MCP local filters to be cleared, queryCleared=%v filterReset=%v", queryCleared, filterReset)
	}
	if highlightedKey != "mcp-server/github-hidden" {
		t.Fatalf("expected mcp-server/github-hidden to be highlighted, got %q", highlightedKey)
	}
}

func TestSettingsSearchJumpSkillExpandsCollapsedGroupClearsFilterAndHighlights(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	skillQuery := ""
	sourceFilter := ""
	m := fullRailModel()
	m.DesktopActive = false
	m.SkillsActive = true
	m.Skills = &SkillsAccess{
		Query:        &skillQuery,
		SourceFilter: &sourceFilter,
		Skills: []SkillRow{
			{Name: "deploy-helper", Source: "user-dsh", Description: "Deploy production release", Groups: []string{"Backend"}, Writable: true},
			{Name: "lint-runner", Source: "bundled", Description: "Run repository linters", Groups: []string{"Quality"}, Writable: false},
		},
	}

	var highlightedKey string
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
		highlightedKey = settingsSearchJumpState(c).HighlightedKey
	}, 1440, 920)

	// Collapse the Backend skill group first.
	if err := tt.Click(providerCopy("技能分组 · ", "Skill group · ") + "Backend"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("deploy-helper") {
		t.Fatalf("expected Backend group to be collapsed before global search jump")
	}

	// Apply conflicting local query and source filter.
	skillQuery = "lint-runner"
	sourceFilter = "bundled"
	tt.Frame()

	// Search for deploy-helper globally and click it.
	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("deploy-helper")
	if !tt.HasText("deploy-helper") {
		t.Fatalf("search results missing deploy-helper: %v", tt.Texts())
	}
	if err := tt.Click("deploy-helper"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if skillQuery != "" || sourceFilter != "" {
		t.Fatalf("expected conflicting skill filters to be cleared, got query=%q source=%q", skillQuery, sourceFilter)
	}
	if !tt.HasText("deploy-helper") {
		t.Fatalf("expected collapsed Backend group to auto-expand and render deploy-helper: %v", tt.Texts())
	}
	if highlightedKey != "skill-row/user-dsh/deploy-helper" {
		t.Fatalf("expected skill-row/user-dsh/deploy-helper to be highlighted, got %q", highlightedKey)
	}

	// Verify non-conflicting source filter is preserved when jumping to a matching skill.
	sourceFilter = "user"
	tt.Frame()
	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("deploy-helper")
	if err := tt.Click("deploy-helper"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if sourceFilter != "user" {
		t.Fatalf("expected non-conflicting source filter to be preserved, got %q", sourceFilter)
	}
}

func TestSettingsSearchJumpModelProviderHighlightsCard(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	s := searchEntityProviderStore(t)
	m := fullRailModel()
	m.Store = s

	var highlightedKey string
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
		highlightedKey = settingsSearchJumpState(c).HighlightedKey
	}, 1440, 920)

	if err := tt.Click("Search settings"); err != nil {
		t.Fatal(err)
	}
	tt.Type("OpenAI")
	if !tt.HasText("OpenAI") {
		t.Fatalf("search results missing OpenAI: %v", tt.Texts())
	}
	if err := tt.Click("OpenAI"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if highlightedKey != "model-provider-openai" {
		t.Fatalf("expected model-provider-openai to be highlighted, got %q", highlightedKey)
	}
}

func TestSettingsSearchJumpShortcutOpensDialogClearsQueryAndHighlights(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	editor := shortcuts.NewEditor(shortcuts.Defaults(), nil, func(map[string]string) error { return nil })
	editor.Query = "nonexistent-shortcut-filter"
	editor.ReferenceOpen = false

	m := fullRailModel()
	m.Desktop = &DesktopAccess{
		Host:      bodyFixtureHost(),
		Shortcuts: editor,
	}

	var highlightedKey string
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
		highlightedKey = settingsSearchJumpState(c).HighlightedKey
	}, 1440, 920)

	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("sidebar.toggle")
	if !tt.HasText("切换左侧栏") {
		t.Fatalf("search results missing 切换左侧栏: %v", tt.Texts())
	}
	if err := tt.Click("切换左侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !editor.ReferenceOpen {
		t.Fatalf("expected shortcut reference dialog to open on search jump")
	}
	if editor.Query != "" {
		t.Fatalf("expected shortcut dialog query to be cleared, got %q", editor.Query)
	}
	if highlightedKey != "shortcut-sidebar.toggle" {
		t.Fatalf("expected shortcut-sidebar.toggle to be highlighted, got %q", highlightedKey)
	}

	// Verify inline editor row also preserves the highlight target when clicked into recording mode.
	if err := tt.Click("shortcut-sidebar.toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if highlightedKey != "shortcut-sidebar.toggle" {
		t.Fatalf("expected shortcut-sidebar.toggle to remain highlighted in inline editor, got %q", highlightedKey)
	}
}

func TestSettingsSearchCacheAvoidsSteadyRebuildsAndUsesLatestCallbacks(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	m := fullRailModel()
	mcpSelectVersion := 0
	mcpQueryVersion := 0
	m.OnSelectMCP = func() { mcpSelectVersion = 1 }
	m.MCP = &MCPAccess{
		HasListRPC: true,
		Servers: []MCPServerRow{
			{ID: "fs-local", ServerName: "Filesystem Server", Origin: "managed", Enabled: true, Writable: true, Summary: "stdio · npx mcp-fs"},
		},
		Catalog: &MCPCatalogAccess{
			Snapshot: mcpconfig.Snapshot{
				Query:         "stale",
				EnabledFilter: "all",
				Rows: []api.McpServerSnapshotServersItem{
					{Id: "fs-local", Origin: "managed", Enabled: true, Spec: json.RawMessage(`{"serverName":"Filesystem Server","transport":"stdio","command":"npx"}`)},
				},
			},
			OnQuery: func(string) { mcpQueryVersion = 1 },
		},
	}

	var indexBuilds int
	tt := ui.NewTester(func(c *ui.Context) {
		ModalView(c, m)
		indexBuilds = settingsSearchCacheState(c).indexBuilds
	}, 1440, 920)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})

	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Filesystem Server")
	if !tt.HasText("Filesystem Server") {
		t.Fatalf("search results missing Filesystem Server: %v", tt.Texts())
	}
	buildsAfterSearch := indexBuilds
	if buildsAfterSearch != 1 {
		t.Fatalf("expected 1 search index build after typing query, got %d", buildsAfterSearch)
	}

	// Steady frames and hovering over the result row must not rebuild the index.
	for range 4 {
		tt.Frame()
	}
	if rect, ok := tt.Find("Filesystem Server"); ok {
		tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Frame()
	}
	if indexBuilds != buildsAfterSearch {
		t.Fatalf("steady/hover frames rebuilt search index: got %d, want %d", indexBuilds, buildsAfterSearch)
	}

	// Swap callbacks without changing index data; clicking must invoke the latest callbacks.
	m.OnSelectMCP = func() { mcpSelectVersion = 2 }
	m.MCP.Catalog.OnQuery = func(string) { mcpQueryVersion = 2 }
	tt.Frame()
	if indexBuilds != buildsAfterSearch {
		t.Fatalf("callback swap unexpectedly rebuilt search index: got %d, want %d", indexBuilds, buildsAfterSearch)
	}
	if err := tt.Click("Filesystem Server"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if mcpSelectVersion != 2 || mcpQueryVersion != 2 {
		t.Fatalf("click invoked stale callbacks: select=%d query=%d, want (2, 2)", mcpSelectVersion, mcpQueryVersion)
	}

	// Verify Enter submit also reuses the cache and invokes the latest callbacks.
	if err := tt.Click("搜索设置"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Filesystem Server")
	m.OnSelectMCP = func() { mcpSelectVersion = 3 }
	m.MCP.Catalog.OnQuery = func(string) { mcpQueryVersion = 3 }
	tt.Frame()
	buildsBeforeSubmit := indexBuilds
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if indexBuilds != buildsBeforeSubmit {
		t.Fatalf("Enter submit rebuilt search index: got %d, want %d", indexBuilds, buildsBeforeSubmit)
	}
	if mcpSelectVersion != 3 || mcpQueryVersion != 3 {
		t.Fatalf("Enter submit invoked stale callbacks: select=%d query=%d, want (3, 3)", mcpSelectVersion, mcpQueryVersion)
	}
}
