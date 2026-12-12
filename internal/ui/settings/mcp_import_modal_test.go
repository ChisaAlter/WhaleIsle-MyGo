package settings

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/mcpconfig"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/ui/i18n"
)

type mcpModalTestCaller struct {
	rows []api.McpServerSnapshotServersItem
}

func (c *mcpModalTestCaller) Call(_ context.Context, method string, _ any, out any) error {
	if method == "mcpServers/list" {
		out.(*api.McpServerSnapshot).Servers = c.rows
	}
	return nil
}

func TestMCPImportStageClosesImportModalAndShowsEditorForm(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(old) })

	var ctrl mcpconfig.Controller
	ctrl.Refresh(context.Background(), &mcpModalTestCaller{rows: []api.McpServerSnapshotServersItem{
		{
			Id:       "existing",
			Origin:   "managed",
			Enabled:  true,
			Writable: true,
			Spec:     json.RawMessage(`{"id":"existing","serverName":"existing","enabled":true,"transport":"stdio","command":"npx"}`),
		},
	}})

	buildAccess := func() *MCPAccess {
		snap := ctrl.Snapshot()
		return &MCPAccess{
			HasListRPC: snap.Ready,
			Busy:       snap.Busy,
			Err:        snap.Err,
			LastAction: snap.LastAction,
			EditingID:  snap.EditingID,
			Import: &MCPImportAccess{
				State:     snap.Import,
				OnOpen:    func() { ctrl.OpenImport() },
				OnClose:   func() { ctrl.CloseImport() },
				OnInput:   func(text, name string) { ctrl.SetImportInput(text, name) },
				OnParse:   func() { ctrl.ParseImport() },
				OnClear:   func() { ctrl.ClearImport() },
				OnSelect:  func(index int) { ctrl.SelectImport(index) },
				OnReplace: func(value bool) { ctrl.SetImportReplace(value) },
				OnStage:   func() { ctrl.StageImportExpected(snap.Import.Token, snap.Import.Selected) },
			},
			Form: &MCPFormAccess{
				Open:     snap.EditorOpen,
				JSONText: &snap.Draft,
				Error:    snap.Err,
				Draft:    snap.Form,
				Errors:   snap.FormErrors,
				OnOpen:   func() { ctrl.OpenForm() },
				OnChange: func(form mcpconfig.FormDraft) { ctrl.SetForm(form) },
				OnJSON:   func() { ctrl.ShowJSON() },
				OnCancel: func() { ctrl.CancelEdit() },
			},
			Catalog: &MCPCatalogAccess{
				Snapshot:  snap,
				OnQuery:   func(value string) { ctrl.SetQuery(value) },
				OnFilter:  func(value string) { ctrl.SetEnabledFilter(value) },
				OnInspect: func(id string) { ctrl.Inspect(id) },
			},
		}
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(16).Children(func() {
			mcpPane(c, Model{MCP: buildAccess()}, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 960, 760)

	if err := tt.Click("导入"); err != nil {
		t.Fatalf("expand import disclosure: %v", err)
	}
	tt.Frame()
	if err := tt.Click("从 JSON 导入"); err != nil {
		t.Fatalf("open import modal: %v", err)
	}
	tt.Frame()
	if !ctrl.Snapshot().Import.Open || !tt.HasText("导入 MCP 服务器") {
		t.Fatalf("import modal did not open: open=%v texts=%v", ctrl.Snapshot().Import.Open, tt.Texts())
	}

	ctrl.SetImportInput(`{"mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"]}}}`, "")
	ctrl.ParseImport()
	ctrl.SelectImport(0)
	tt.Frame()

	if err := tt.Click("确认载入所选 1 项到草稿"); err != nil {
		t.Fatalf("stage selected import candidate: %v", err)
	}
	tt.Frame()

	snap := ctrl.Snapshot()
	if snap.Import.Open {
		t.Fatal("import dialog remained open after staging draft")
	}
	if !snap.EditorOpen || snap.Form == nil || snap.Form.ID != "github" {
		t.Fatalf("editor form did not open with staged draft: %+v", snap)
	}
	if tt.HasText("导入 MCP 服务器") {
		t.Fatalf("import dialog still visible after staging: %v", tt.Texts())
	}
	if !tt.HasText("MCP 服务器") || !tt.HasText("MCP 配置表单") {
		t.Fatalf("editor form dialog not visible after staging: %v", tt.Texts())
	}
	wantNotice := "已将 github 载入草稿。请点击保存以生效；其余预览条目未受影响"
	if !tt.HasText(wantNotice) {
		t.Fatalf("expected localized staged notice %q, got texts: %v", wantNotice, tt.Texts())
	}
	if tt.HasText("Loaded github into the draft") {
		t.Fatalf("English staged notice leaked into Chinese UI: %v", tt.Texts())
	}
}

func TestMCPToolsModalAndInlineInspectAreIsolated(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(old) })

	tools := []string{"read_file", "write_file"}
	expandedID := ""
	inspectCalls := 0

	buildAccess := func() *MCPAccess {
		item := api.McpServerSnapshotServersItem{
			Id:         "srv",
			Origin:     "managed",
			Enabled:    true,
			Writable:   true,
			Connection: &api.McpServerSnapshotServersItemConnection{Tools: tools},
		}
		return &MCPAccess{
			HasListRPC: true,
			Catalog: &MCPCatalogAccess{
				Snapshot: mcpconfig.Snapshot{
					Rows:       []api.McpServerSnapshotServersItem{item},
					ExpandedID: expandedID,
				},
				OnInspect: func(id string) {
					inspectCalls++
					if expandedID == id {
						expandedID = ""
					} else {
						expandedID = id
					}
				},
			},
		}
	}
	row := MCPServerRow{ID: "srv", ServerName: "filesystem", Origin: "managed", Enabled: true, Writable: true}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(16).Children(func() {
			mcpCompactRow(c, buildAccess(), row, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 800, 540)

	// 1. Clicking "2 个工具" opens only the tools modal without calling OnInspect or expanding inline details.
	if err := tt.Click("2 个工具"); err != nil {
		t.Fatalf("click tools count button: %v", err)
	}
	tt.Frame()
	if inspectCalls != 0 || expandedID != "" {
		t.Fatalf("tools count button mutated inline inspect state: calls=%d expandedID=%q", inspectCalls, expandedID)
	}
	if !tt.HasText("filesystem 可用工具") || !tt.HasText("read_file") || !tt.HasText("write_file") {
		t.Fatalf("tools modal did not show expected tools: %v", tt.Texts())
	}
	if tt.HasText("已注册工具（上次刷新）") {
		t.Fatalf("inline tools section unexpectedly opened when clicking tools count button: %v", tt.Texts())
	}

	// 2. Refreshing to 0 tools automatically resets toolsDialogOpen and closes the modal.
	tools = nil
	tt.Frame()
	if tt.HasText("filesystem 可用工具") {
		t.Fatalf("tools modal stayed open after tools became empty: %v", tt.Texts())
	}
	if !tt.HasText("没有工具") {
		t.Fatalf("empty tools state missing after refresh: %v", tt.Texts())
	}

	// 3. Restoring tools and clicking inline "查看工具明细" expands inline details without opening the modal.
	tools = []string{"read_file", "write_file"}
	tt.Frame()
	if tt.HasText("filesystem 可用工具") {
		t.Fatalf("tools modal unexpectedly reopened after tools returned: %v", tt.Texts())
	}
	if err := tt.Click("filesystem · " + mcpRowDetail(row)); err != nil {
		t.Fatalf("expand row details disclosure: %v", err)
	}
	tt.Frame()
	if err := tt.Click("查看工具明细"); err != nil {
		t.Fatalf("click inline inspect tools button: %v", err)
	}
	tt.Frame()
	if inspectCalls != 1 || expandedID != "srv" {
		t.Fatalf("inline inspect button did not toggle ExpandedID: calls=%d expandedID=%q", inspectCalls, expandedID)
	}
	if !tt.HasText("已注册工具（上次刷新）") || !tt.HasText("read_file") {
		t.Fatalf("inline tools details did not expand: %v", tt.Texts())
	}
	if tt.HasText("filesystem 可用工具") {
		t.Fatalf("inline inspect unexpectedly opened tools modal dialog: %v", tt.Texts())
	}
}

func TestMCPImportChineseLocaleHasNoEnglishLeakage(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(old) })

	knownErr := `Duplicate JSON key "dup" is ambiguous`
	rowErr := "Tool namespace is already used by existing"
	state := mcpconfig.ImportState{
		Open:     true,
		Ready:    true,
		Selected: 0,
		Err:      knownErr,
		Notice:   "Saved github. Other preview entries were not applied",
		Candidates: []mcpconfig.ImportCandidate{
			{
				Key:       "remote",
				ID:        "remote",
				Name:      "remote",
				Transport: "streamable-http",
				URL:       "https://example.invalid/mcp",
				Enabled:   true,
				Writable:  true,
				Warnings: []string{
					"HTTP/SSE alias or URL inferred as streamable-http",
					"env: ignored non-string value for PORT",
					"Ignored empty or non-string argument, matching the original importer",
					"String arguments split on whitespace, matching the original importer",
				},
			},
			{
				Key:       "conflict",
				ID:        "conflict",
				Name:      "existing",
				Transport: "stdio",
				Err:       rowErr,
			},
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(16).Children(func() {
			mcpImportContent(c, &MCPImportAccess{State: state}, false, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 720, 960)

	for _, want := range []string{
		`存在重复的 JSON 键 "dup"，无法确定解析结果`,
		"已保存 github；其余预览条目未应用",
		"工具命名空间已被 existing 占用",
		"已将 HTTP/SSE 别名或 URL 归一化为 streamable-http",
		"环境变量：已忽略 PORT 的非字符串值",
		"已忽略空参数或非字符串参数（与原导入器行为一致）",
		"已按空白字符拆分字符串参数（与原导入器行为一致）",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing Chinese copy %q in %v", want, tt.Texts())
		}
	}
	for _, leaked := range []string{
		knownErr,
		rowErr,
		"Saved github. Other preview entries were not applied",
		"HTTP/SSE alias or URL inferred as streamable-http",
		"ignored non-string value",
		"matching the original importer",
	} {
		if tt.HasText(leaked) {
			t.Fatalf("English copy %q leaked into Chinese UI: %v", leaked, tt.Texts())
		}
	}
	if !detailHolds(t, tt, knownErr) {
		t.Fatalf("raw diagnostic error should remain accessible behind 详情: %v", tt.Texts())
	}
}
