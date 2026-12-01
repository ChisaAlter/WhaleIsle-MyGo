package settings

import (
	"encoding/json"
	"os"
	"testing"
	"whaleisle/internal/desktop/acp"
	"whaleisle/internal/ui/i18n"

	"github.com/egoist/mygo/ui"
)

func TestACPSettingsDraftAndModelPreferences(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(prev)
	var agent acp.Agent
	_ = json.Unmarshal([]byte(`{"id":"local","name":"Local coding agent","command":"node","args":["agent.mjs"],"env":{"LOCAL_ENDPOINT":"http://127.0.0.1"},"registrySource":"local","permissionPolicy":"ask","enabled":true,"binaryFound":true,"configuredModels":[],"allModels":[{"id":"fast","name":"Fast"}],"favoriteModels":[],"hiddenModels":[],"futureField":{"keep":true}}`), &agent)
	a := &ACPAccess{Catalog: acp.Catalog{Agents: []acp.Agent{agent}}, Selected: "local", Available: true, Loaded: true}
	calls := 0
	a.OnSelect = func(id string) { a.Selected = id }
	a.OnAction = func(method string, p map[string]any) {
		calls++
		if method != "agent/save" && method != "agent/test" {
			t.Fatal(method)
		}
		raw, _ := json.Marshal(p["agent"])
		var saved map[string]any
		_ = json.Unmarshal(raw, &saved)
		if saved["futureField"] == nil {
			t.Fatal("dropped unknown fields")
		}
		if calls == 1 && saved["name"] != "Draft name" {
			t.Fatalf("Host refresh erased native draft: %v", saved["name"])
		}
		if method == "agent/test" && (p["id"] != "local" || saved["name"] != "Probe draft") {
			t.Fatal("ACP test ignored unsaved config", p)
		}
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() { acpSettings(c, a, c.Theme().Text, c.Theme().TextMuted) })
	}, 880, 1400)
	if err := tt.Click("ACP Display name"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("Draft name")
	a.Catalog.Agents[0].Name = "Host refreshed name"
	tt.Frame()
	if err := tt.Click("Save agent"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	if err := tt.Click("Discard draft"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Model configuration"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Favorite fast"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Hidden fast"); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatal(calls)
	}
	if dir := os.Getenv("SETTINGS_GALLERY_DIR"); dir != "" {
		writeGalleryPNG(t, dir, "acp-settings-light.png", tt)
		tt.SetSize(430, 1200)
		tt.Frame()
		writeGalleryPNG(t, dir, "acp-settings-narrow.png", tt)
	}
	if err := tt.Click("ACP Display name"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("Probe draft")
	if err := tt.Click("Test ACP"); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatal(calls)
	}
}

func TestACPLoginLifecycleControls(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(prev)
	agent := acp.Agent{ID: "local", Enabled: true, Account: &acp.Account{Authenticated: true, AvailableMethods: []acp.Method{{ID: "key", Label: "API key", Fields: []acp.Field{{Key: "API_KEY", Label: "Key", Secret: true}}}}}, AuthFlow: &acp.Flow{FlowID: "flow", Phase: "waiting", Interaction: &acp.Interaction{ID: "browser", Type: "browser", RequiresConsent: true, AcceptsCallback: true, URL: "https://example.invalid/sign-in"}}}
	a := &ACPAccess{}
	methods := []string{}
	call := func(method string, p map[string]any) { methods = append(methods, method) }
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() { acpLogin(c, a, agent, call, c.Theme().Text, c.Theme().TextMuted) })
	}, 600, 1000)
	for _, label := range []string{"Save credentials only · API key", "Allow browser sign-in", "Cancel sign-in", "Reauthorize", "Confirm reauthorization", "Sign out", "Also remove saved API keys", "Confirm sign-out"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err)
		}
	}
	want := []string{"agent/login", "agent/login/respond", "agent/login/cancel", "agent/login/reauth", "agent/logout"}
	if len(methods) != len(want) {
		t.Fatal(methods)
	}
	for i, v := range want {
		if methods[i] != v {
			t.Fatal(methods)
		}
	}
	if dir := os.Getenv("SETTINGS_GALLERY_DIR"); dir != "" {
		tt.SetDark(true)
		tt.Frame()
		writeGalleryPNG(t, dir, "acp-login-dark.png", tt)
	}
}

func TestACPCustomAgentKeepsChineseNameAndRejectsExistingID(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(prev)
	a := &ACPAccess{Catalog: acp.Catalog{Agents: []acp.Agent{{ID: "existing"}}}}
	calls := 0
	call := func(method string, p map[string]any) {
		calls++
		raw, _ := json.Marshal(p["agent"])
		var saved map[string]any
		_ = json.Unmarshal(raw, &saved)
		if method != "agent/save" || saved["id"] != "my-agent" || saved["name"] != "我的编程助手" || saved["enabled"] != false {
			t.Fatal(method, saved)
		}
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() {
			acpAgentEditor(c, a, acp.Agent{RegistrySource: "local", PermissionPolicy: "ask"}, call, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 680, 1100)
	if err := tt.Click("ACP Display name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("我的编程助手")
	if err := tt.Click("ACP Agent ID (lowercase letters, numbers, - or _)"); err != nil {
		t.Fatal(err)
	}
	tt.Type("existing")
	if err := tt.Click("Save agent"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || !tt.HasText("This agent ID already exists") {
		t.Fatal("custom creation overwrote existing config")
	}
	if err := tt.Click("ACP Agent ID (lowercase letters, numbers, - or _)"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("my-agent")
	if err := tt.Click("Save agent"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestACPAllowAsSubagentToggleSavesThroughAgentPatch(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(prev)
	var agent acp.Agent
	if err := json.Unmarshal([]byte(`{"id":"local","name":"Local coding agent","enabled":true,"allowAsSubagent":false,"futureField":{"keep":true}}`), &agent); err != nil {
		t.Fatal(err)
	}
	a := &ACPAccess{Catalog: acp.Catalog{Agents: []acp.Agent{agent}}, Selected: "local", Available: true, Loaded: true}
	var method string
	var payload map[string]any
	a.OnAction = func(m string, p map[string]any) { method, payload = m, p }
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() { acpSettings(c, a, c.Theme().Text, c.Theme().TextMuted) })
	}, 880, 1400)
	if !tt.HasText("Allow as subagent") || !tt.HasText("When enabled, other models can delegate background tasks to this Agent as a subagent.") {
		t.Fatalf("subagent control or helper missing: %v", tt.Texts())
	}
	if err := tt.Click("Allow as subagent"); err != nil {
		t.Fatal(err)
	}
	if method != "agent/save" {
		t.Fatalf("subagent toggle method = %q, want agent/save", method)
	}
	raw, _ := json.Marshal(payload["agent"])
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["allowAsSubagent"] != true {
		t.Fatalf("subagent toggle payload = %v", saved["allowAsSubagent"])
	}
	if saved["futureField"] == nil || saved["name"] != "Local coding agent" {
		t.Fatalf("subagent save dropped existing agent fields: %v", saved)
	}
}

func TestACPAllowAsSubagentDisabledUntilAgentEnabled(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(prev)
	agent := acp.Agent{ID: "local", Name: "Local coding agent", Enabled: false, AllowAsSubagent: true}
	a := &ACPAccess{Catalog: acp.Catalog{Agents: []acp.Agent{agent}}, Selected: "local", Available: true, Loaded: true}
	calls := 0
	a.OnAction = func(string, map[string]any) { calls++ }
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() { acpSettings(c, a, c.Theme().Text, c.Theme().TextMuted) })
	}, 880, 1400)
	if !tt.HasText("Enable this Agent first before allowing other models to invoke it as a subagent.") {
		t.Fatalf("disabled helper missing: %v", tt.Texts())
	}
	for _, interactive := range tt.Interactives() {
		if interactive.Label == "Allow as subagent" {
			t.Fatalf("disabled subagent checkbox is interactive: %+v", interactive)
		}
	}
	if err := tt.Click("Allow as subagent"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("disabled subagent checkbox issued %d calls", calls)
	}
}

func TestACPActionFailureUsesAlert(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(prev)
	sentence := "Saving the agent setting: could not reach the service. Try again."
	rawDetail := "rpc status 500: agent binary missing"
	a := &ACPAccess{Available: true, Loaded: true, FailureSentence: sentence, FailureDetail: rawDetail}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() { acpSettings(c, a, c.Theme().Text, c.Theme().TextMuted) })
	}, 880, 900)
	if !tt.HasText(sentence) {
		t.Fatalf("ACP classified failure sentence missing: %v", tt.Texts())
	}
	if tt.HasText(rawDetail) {
		t.Fatalf("raw ACP error leaked into primary sentence before expanding details: %v", tt.Texts())
	}
	if _, ok := tt.Find("Error"); !ok {
		t.Fatalf("ACP failure is not on the semantic Alert surface: %v", tt.Texts())
	}
	if err := tt.Click("Details"); err != nil {
		t.Fatalf("ACP alert Details toggle missing: %v", err)
	}
	if !tt.HasText(rawDetail) {
		t.Fatalf("ACP raw error detail missing after expanding Details: %v", tt.Texts())
	}
	if announced := tt.Announcements(); len(announced) != 0 {
		t.Fatalf("ACP failure used a toast announcement: %v", announced)
	}

	// If only a raw diagnostic detail is provided, fall back to a localized sentence
	// and keep the raw text behind Details.
	fallback := &ACPAccess{Available: true, Loaded: true, FailureDetail: rawDetail}
	ttFallback := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() { acpSettings(c, fallback, c.Theme().Text, c.Theme().TextMuted) })
	}, 880, 900)
	if !ttFallback.HasText("The external agent action did not finish. Try again.") {
		t.Fatalf("ACP fallback failure sentence missing: %v", ttFallback.Texts())
	}
	if ttFallback.HasText(rawDetail) {
		t.Fatalf("raw ACP detail leaked into fallback primary sentence: %v", ttFallback.Texts())
	}
	if err := ttFallback.Click("Details"); err != nil {
		t.Fatalf("ACP fallback Details toggle missing: %v", err)
	}
	if !ttFallback.HasText(rawDetail) {
		t.Fatalf("ACP raw detail missing after expanding fallback Details: %v", ttFallback.Texts())
	}
}
