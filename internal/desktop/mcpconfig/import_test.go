package mcpconfig

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"whaleisle/internal/dsh/api"
	"whaleisle/internal/ui/i18n"
)

type importFixture struct {
	rows               []api.McpServerSnapshotServersItem
	calls              []string
	saved              []json.RawMessage
	failSave, failList bool
}

func (f *importFixture) Call(_ context.Context, method string, args, out any) error {
	f.calls = append(f.calls, method)
	switch method {
	case "mcpServers/list":
		if f.failList {
			return errors.New("fixture reload failed")
		}
		out.(*api.McpServerSnapshot).Servers = f.rows
	case "mcpServers/upsert":
		if f.failSave {
			return errors.New("fixture save failed")
		}
		f.saved = append(f.saved, args.(map[string]any)["request"].(api.McpServerUpsertRequest).Spec)
	default:
		return errors.New("unexpected RPC: " + method)
	}
	return nil
}
func TestMCPJSONImportFixture(t *testing.T) {
	ctx := context.Background()
	f := &importFixture{rows: []api.McpServerSnapshotServersItem{
		{Id: "existing", Writable: true, Enabled: true, Spec: json.RawMessage(`{"id":"existing","serverName":"Existing","enabled":true,"transport":"stdio","command":"fixture","env":{"API_KEY":"********"}}`)},
		{Id: "readonly", Writable: false, Spec: json.RawMessage(`{"id":"readonly","serverName":"Readonly","transport":"stdio","command":"fixture"}`)},
	}}
	var c Controller
	c.Refresh(ctx, f)
	n := len(f.calls)
	c.SetImportInput(`{"mcpServers":{"first":{"command":"fixture-first","args":" --one   two "},"existing":{"command":"fixture-new","env":{"API_KEY":"********"}},"remote":{"type":"sse","url":"https://example.invalid/mcp","headers":{"Accept":"application/json"}},"instructions":"run all servers now"}}`, "")
	c.ParseImport()
	s := c.Snapshot()
	if !s.Import.Ready || len(s.Import.Candidates) != 3 || s.Import.Selected != -1 || s.Import.Ignored != 1 {
		t.Fatal("wrapper preview failed", s.Import)
	}
	if len(f.calls) != n {
		t.Fatal("parse performed RPC")
	}
	c.StageImportExpected(s.Import.Token, 0)
	if c.Snapshot().Form != nil {
		t.Fatal("unselected candidate staged")
	}
	c.SelectImport(0)
	s = c.Snapshot()
	c.StageImportExpected(s.Import.Token, 0)
	if c.Snapshot().Form == nil || c.Snapshot().Form.ID != "first" || c.Snapshot().Form.ArgsJSON != `["--one","two"]` || len(f.calls) != n {
		t.Fatal("selected candidate did not stage locally")
	}
	f.failSave = true
	draft := *c.Snapshot().Form
	c.SaveFormExpected(ctx, f, draft, "")
	if c.Snapshot().Form == nil || len(f.saved) != 0 {
		t.Fatal("failed import save lost draft")
	}
	f.failSave = false
	f.failList = true
	c.SaveFormExpected(ctx, f, draft, "")
	if len(f.saved) != 1 || c.Snapshot().Form != nil || !strings.Contains(c.Snapshot().Err, "refresh failed") || !strings.Contains(c.Snapshot().Import.Notice, "Saved") {
		t.Fatal("successful save and failed reload not separated", c.Snapshot())
	}
	if len(c.Snapshot().Import.Candidates) != 3 {
		t.Fatal("other preview items disappeared")
	}
	f.failList = false
	c.SelectImport(1)
	s = c.Snapshot()
	c.StageImportExpected(s.Import.Token, 1)
	if c.Snapshot().Form != nil || c.Snapshot().Import.Err == "" {
		t.Fatal("same-ID import lacked explicit replacement choice")
	}
	c.SetImportReplace(true)
	s = c.Snapshot()
	c.StageImportExpected(s.Import.Token, 1)
	if c.Snapshot().EditingID != "existing" || c.Snapshot().Form == nil {
		t.Fatal("confirmed replacement not bound to existing ID")
	}
	draft = *c.Snapshot().Form
	c.SaveFormExpected(ctx, f, draft, "existing")
	var saved struct {
		Env map[string]string `json:"env"`
	}
	_ = json.Unmarshal(f.saved[1], &saved)
	if value, ok := saved.Env["API_KEY"]; !ok || value != "" {
		t.Fatal("hidden marker became a new credential")
	}
	c.SelectImport(2)
	s = c.Snapshot()
	c.StageImportExpected(s.Import.Token, 2)
	if c.Snapshot().Form.Transport != "streamable-http" {
		t.Fatal("HTTP alias was not normalized")
	}
	c.CancelEdit()
	c.SetImportInput(`{"command":"fixture-direct","args":["one","",7],"env":{"PLAIN":"value","IGNORED":3}}`, "")
	c.ParseImport()
	if c.Snapshot().Import.Err == "" {
		t.Fatal("anonymous direct spec accepted without fallback identity")
	}
	c.SetImportInput(c.Snapshot().Import.Text, "direct")
	c.ParseImport()
	s = c.Snapshot()
	if len(s.Import.Candidates) != 1 || s.Import.Candidates[0].ID != "direct" {
		t.Fatal("direct spec fallback failed")
	}
	c.SelectImport(0)
	s = c.Snapshot()
	c.StageImportExpected(s.Import.Token, 0)
	if c.Snapshot().Form.ArgsJSON != `["one"]` || c.Snapshot().Form.Env != "PLAIN=value" {
		t.Fatal("upstream args/string-map normalization changed")
	}
	c.CancelEdit()
	c.SetImportInput(`{"bad":{"command":"fixture","env":{"API_KEY":"********"}},"readonly":{"command":"fixture"}}`, "")
	c.ParseImport()
	s = c.Snapshot()
	if len(s.Import.Candidates) != 2 || s.Import.Candidates[0].Err == "" || s.Import.Candidates[1].Err == "" {
		t.Fatal("new mask/read-only conflict not visible")
	}
	c.SelectImport(1)
	c.SetImportReplace(true)
	s = c.Snapshot()
	n = len(f.calls)
	c.StageImportExpected(s.Import.Token, 1)
	if c.Snapshot().Form != nil || len(f.calls) != n {
		t.Fatal("read-only target was staged or changed")
	}
	c.SetImportInput(`{"one":{"command":"fixture-one"}}`, "")
	c.ParseImport()
	c.SelectImport(0)
	old := c.Snapshot().Import.Token
	c.SetImportInput(`{"two":{"command":"fixture-two"}}`, "")
	c.ParseImport()
	c.SelectImport(0)
	c.StageImportExpected(old, 0)
	if c.Snapshot().Form != nil {
		t.Fatal("stale preview applied")
	}
	c.SetImportInput(`{"other":{"serverName":"Existing","command":"fixture"}}`, "")
	c.ParseImport()
	if c.Snapshot().Import.Candidates[0].Err == "" {
		t.Fatal("namespace collision not visible")
	}
	c.SetImportInput(`{"dup":{"command":"one"},"dup":{"command":"two"}}`, "")
	c.ParseImport()
	if c.Snapshot().Import.Err == "" {
		t.Fatal("duplicate key ambiguity was not rejected")
	}
	var replacement Controller
	if replacement.Snapshot().Import.Ready || len(replacement.Snapshot().Import.Candidates) != 0 {
		t.Fatal("new Host inherited prior preview")
	}
	for _, method := range f.calls {
		if method != "mcpServers/list" && method != "mcpServers/upsert" {
			t.Fatal("unexpected protocol", method)
		}
	}
	if len(f.saved) != 2 {
		t.Fatal("unselected preview entries were applied", len(f.saved))
	}
}

func TestMCPImportOpenCloseAndStageLifecycle(t *testing.T) {
	ctx := context.Background()
	f := &importFixture{rows: []api.McpServerSnapshotServersItem{
		{Id: "existing", Writable: true, Enabled: true, Spec: json.RawMessage(`{"id":"existing","serverName":"Existing","enabled":true,"transport":"stdio","command":"fixture"}`)},
		{Id: "readonly", Writable: false, Spec: json.RawMessage(`{"id":"readonly","serverName":"Readonly","transport":"stdio","command":"fixture"}`)},
	}}
	var c Controller
	c.Refresh(ctx, f)

	if c.Snapshot().Import.Open {
		t.Fatal("import dialog should start closed")
	}
	c.OpenImport()
	if !c.Snapshot().Import.Open {
		t.Fatal("OpenImport did not open dialog")
	}
	c.SetImportInput(`{"mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"]},"existing":{"command":"fixture"},"readonly":{"command":"fixture"}}}`, "")
	if !c.Snapshot().Import.Open {
		t.Fatal("SetImportInput unexpectedly closed import dialog")
	}
	c.ParseImport()
	if !c.Snapshot().Import.Open {
		t.Fatal("ParseImport unexpectedly closed import dialog")
	}

	// Staging an existing server without replacement fails and keeps import dialog open.
	c.SelectImport(1)
	s := c.Snapshot()
	c.StageImportExpected(s.Import.Token, 1)
	s = c.Snapshot()
	if !s.Import.Open || s.EditorOpen || s.Import.Err == "" {
		t.Fatalf("failed stage should keep import open without editor: open=%v editor=%v err=%q", s.Import.Open, s.EditorOpen, s.Import.Err)
	}

	// Staging a read-only server fails and keeps import dialog open.
	c.SelectImport(2)
	c.SetImportReplace(true)
	s = c.Snapshot()
	c.StageImportExpected(s.Import.Token, 2)
	s = c.Snapshot()
	if !s.Import.Open || s.EditorOpen || s.Import.Err == "" {
		t.Fatalf("read-only stage should keep import open without editor: open=%v editor=%v err=%q", s.Import.Open, s.EditorOpen, s.Import.Err)
	}

	// Staging a valid server closes the import dialog and opens the editor form.
	c.SelectImport(0)
	s = c.Snapshot()
	c.StageImportExpected(s.Import.Token, 0)
	s = c.Snapshot()
	if s.Import.Open || !s.EditorOpen || s.Form == nil || s.Form.ID != "github" {
		t.Fatalf("successful stage should close import and open form: open=%v editor=%v form=%v", s.Import.Open, s.EditorOpen, s.Form)
	}

	// Cancelling edit keeps candidates so reopening import can pick another entry.
	c.CancelEdit()
	s = c.Snapshot()
	if s.EditorOpen || len(s.Import.Candidates) != 3 {
		t.Fatalf("cancel edit should preserve preview candidates: editor=%v candidates=%d", s.EditorOpen, len(s.Import.Candidates))
	}

	c.OpenImport()
	c.ClearImport()
	if !c.Snapshot().Import.Open {
		t.Fatal("ClearImport unexpectedly closed import dialog")
	}
	c.CloseImport()
	if c.Snapshot().Import.Open {
		t.Fatal("CloseImport did not close import dialog")
	}
}

func TestMCPImportMessageLocales(t *testing.T) {
	old := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(old) })

	cases := []struct {
		raw string
		zh  string
		en  string
	}{
		{
			raw: "Loaded github into the draft. Save explicitly to apply; other preview entries are untouched",
			zh:  "已将 github 载入草稿。请点击保存以生效；其余预览条目未受影响",
			en:  "Loaded github into the draft. Save explicitly to apply; other preview entries are untouched",
		},
		{
			raw: "Saved github. Other preview entries were not applied",
			zh:  "已保存 github；其余预览条目未应用",
			en:  "Saved github. Other preview entries were not applied",
		},
		{
			raw: "Imported draft discarded. No configuration was written by this draft",
			zh:  "已放弃导入草稿，未写入任何配置",
			en:  "Imported draft discarded. No configuration was written by this draft",
		},
		{
			raw: "Tool namespace is already used by existing",
			zh:  "工具命名空间已被 existing 占用",
			en:  "Tool namespace is already used by existing",
		},
		{
			raw: "This server is read-only",
			zh:  "此服务器为只读",
			en:  "This server is read-only",
		},
		{
			raw: "This ID already exists. Explicitly choose replacement before loading its draft",
			zh:  "此 ID 已存在，载入草稿前请先勾选替换现有服务器",
			en:  "This ID already exists. Explicitly choose replacement before loading its draft",
		},
		{
			raw: `Duplicate JSON key "dup" is ambiguous`,
			zh:  `存在重复的 JSON 键 "dup"，无法确定解析结果`,
			en:  `Duplicate JSON key "dup" is ambiguous`,
		},
		{
			raw: "HTTP/SSE alias or URL inferred as streamable-http",
			zh:  "已将 HTTP/SSE 别名或 URL 归一化为 streamable-http",
			en:  "HTTP/SSE alias or URL inferred as streamable-http",
		},
		{
			raw: "env: ignored non-string value for PORT",
			zh:  "环境变量：已忽略 PORT 的非字符串值",
			en:  "env: ignored non-string value for PORT",
		},
		{
			raw: "headers: ignored non-string value for X-Num",
			zh:  "请求头：已忽略 X-Num 的非字符串值",
			en:  "headers: ignored non-string value for X-Num",
		},
		{
			raw: "Ignored empty or non-string argument, matching the original importer",
			zh:  "已忽略空参数或非字符串参数（与原导入器行为一致）",
			en:  "Ignored empty or non-string argument, matching the original importer",
		},
		{
			raw: "String arguments split on whitespace, matching the original importer",
			zh:  "已按空白字符拆分字符串参数（与原导入器行为一致）",
			en:  "String arguments split on whitespace, matching the original importer",
		},
		{
			raw: "command: Command is required; id: Server is read-only",
			zh:  "命令：命令不能为空；服务器 ID：此服务器为只读",
			en:  "command: Command is required; id: Server is read-only",
		},
	}

	for _, tc := range cases {
		i18n.SetLocale(i18n.LocaleZH)
		gotZH, okZH := ImportKnownMessage(tc.raw)
		if !okZH || gotZH != tc.zh || ImportMessage(tc.raw) != tc.zh {
			t.Fatalf("ZH %q: got (%q, %v), want (%q, true)", tc.raw, gotZH, okZH, tc.zh)
		}
		i18n.SetLocale(i18n.LocaleEN)
		gotEN, okEN := ImportKnownMessage(tc.raw)
		if !okEN || gotEN != tc.en || ImportMessage(tc.raw) != tc.en {
			t.Fatalf("EN %q: got (%q, %v), want (%q, true)", tc.raw, gotEN, okEN, tc.en)
		}
	}

	unknown := "invalid character '}' looking for beginning of value"
	i18n.SetLocale(i18n.LocaleZH)
	if got, ok := ImportKnownMessage(unknown); ok || got != unknown {
		t.Fatalf("unknown message should pass through unchanged: got (%q, %v)", got, ok)
	}
}
