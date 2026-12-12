package mcpconfig

import (
	"fmt"
	"strconv"
	"strings"

	"whaleisle/internal/ui/i18n"
)

var importStaticMessages = [][2]string{
	// Import notices & validation errors
	{"This server is read-only", "此服务器为只读"},
	{"This ID already exists. Explicitly choose replacement before loading its draft", "此 ID 已存在，载入草稿前请先勾选替换现有服务器"},
	{"Imported draft discarded. No configuration was written by this draft", "已放弃导入草稿，未写入任何配置"},
	{"Import must be a JSON object", "导入内容必须是 JSON 对象"},
	{"Invalid object key", "无效的 JSON 对象键名"},
	{"Import preview is limited to 1 MiB of pasted JSON", "导入预览最多支持 1 MiB 的 JSON 文本"},
	{"A single spec needs a default name or current editor identity; alternatively use a named object", "单个配置需要填写默认名称或沿用当前编辑标识，也可改用带名称的 JSON 对象"},
	{"Preview is limited to 256 server entries; split this input", "预览最多支持 256 个服务器条目，请拆分后再导入"},
	{"No supported server spec was found", "未找到受支持的服务器配置"},
	// Normalization warnings
	{"HTTP/SSE alias or URL inferred as streamable-http", "已将 HTTP/SSE 别名或 URL 归一化为 streamable-http"},
	{"Ignored empty or non-string argument, matching the original importer", "已忽略空参数或非字符串参数（与原导入器行为一致）"},
	{"String arguments split on whitespace, matching the original importer", "已按空白字符拆分字符串参数（与原导入器行为一致）"},
	// Form parsing / validation errors surfaced via import preview
	{"Enter one server JSON object before opening the form", "打开表单前请输入单个服务器 JSON 对象"},
	{"Transport must be stdio or streamable-http", "传输方式必须是 stdio 或 streamable-http"},
	{"enabled must be a boolean", "enabled 必须是布尔值"},
	{"toolCallTimeoutMs must be a number", "toolCallTimeoutMs 必须是数字"},
	{"args must be a JSON string array", "args 必须是 JSON 字符串数组"},
	{"Use 1–32 letters, digits, underscores or hyphens", "请使用 1–32 个英文字母、数字、下划线或连字符"},
	{"Keep the existing server ID when editing", "编辑现有服务器时不能修改服务器 ID"},
	{"This ID already exists; use its Edit action", "此 ID 已存在，请使用该条目的编辑操作"},
	{"Server is read-only", "此服务器为只读"},
	{"Original JSON is unavailable", "原始 JSON 不可用"},
	{"Enter a positive integer in milliseconds", "请输入正整数（毫秒）"},
	{"A hidden-value marker is only valid for the original server and key", "隐藏值占位符仅适用于原服务器的原有键"},
	{"Command is required", "命令不能为空"},
	{`Enter a JSON array of strings, for example ["--flag", "path with spaces"]`, `请输入 JSON 字符串数组，例如 ["--flag", "path with spaces"]`},
	{"Enter a valid http:// or https:// URL", "请输入有效的 http:// 或 https:// URL"},
}

var importFieldLabels = [][2]string{
	{"id", "服务器 ID"},
	{"serverName", "工具命名空间"},
	{"transport", "传输方式"},
	{"command", "命令"},
	{"args", "参数"},
	{"cwd", "工作目录"},
	{"url", "HTTP URL"},
	{"timeout", "工具超时"},
	{"env", "环境变量"},
	{"headers", "请求头"},
	{"form", "表单"},
}

func init() {
	for index, row := range importStaticMessages {
		i18n.Register(fmt.Sprintf("mcp-import.message.%d", index), row[1], row[0])
	}
	for _, field := range importFieldLabels {
		i18n.Register("mcp-import.field."+field[0], field[1], field[0])
	}
	i18n.Register("mcp-import.notice.loaded", "已将 %s 载入草稿。请点击保存以生效；其余预览条目未受影响", "Loaded %s into the draft. Save explicitly to apply; other preview entries are untouched")
	i18n.Register("mcp-import.notice.saved", "已保存 %s；其余预览条目未应用", "Saved %s. Other preview entries were not applied")
	i18n.Register("mcp-import.err.namespace-used", "工具命名空间已被 %s 占用", "Tool namespace is already used by %s")
	i18n.Register("mcp-import.err.duplicate-json-key", "存在重复的 JSON 键 %q，无法确定解析结果", "Duplicate JSON key %q is ambiguous")
	i18n.Register("mcp-import.warn.non-string-map", "%s：已忽略 %s 的非字符串值", "%s: ignored non-string value for %s")
	i18n.Register("mcp-import.err.must-be-string", "%s 必须是字符串，请使用原 JSON 编辑器修正", "%s must be a string; use the JSON editor to correct it")
	i18n.Register("mcp-import.err.must-be-string-map", "%s 必须是字符串键值映射", "%s must be a string map")
	i18n.Register("mcp-import.err.multiline-map", "%s 包含需要原 JSON 编辑器处理的键名或多行值", "%s contains a key or multiline value that requires the JSON editor")
	i18n.Register("mcp-import.err.pair-line", "第 %d 行必须是 KEY=value 格式且键名不能包含空格", "Line %d must be KEY=value without spaces in the key")
	i18n.Register("mcp-import.err.duplicate-pair-key", "键 %s 重复", "Duplicate key %s")
	i18n.Register("mcp-import.issue.pair", "%s：%s", "%s: %s")
	i18n.Register("mcp-import.issue.sep", "；", "; ")
}

// ImportMessage resolves persisted MCP import notices, warnings, and validation
// errors at render time so switching the active language updates existing state.
func ImportMessage(value string) string {
	translated, _ := ImportKnownMessage(value)
	return translated
}

// ImportKnownMessage resolves a known MCP import message in the active locale
// and reports whether value matched a registered bilingual message or template.
func ImportKnownMessage(value string) (string, bool) {
	if value == "" {
		return "", false
	}
	if translated, ok := importSingleMessage(value); ok {
		return translated, true
	}
	if strings.Contains(value, ": ") {
		parts := strings.Split(value, "; ")
		resolved := make([]string, 0, len(parts))
		allKnown := true
		for _, part := range parts {
			field, detail, found := strings.Cut(part, ": ")
			if !found {
				allKnown = false
				break
			}
			fieldLabel, fieldKnown := importFieldLabel(field)
			detailMsg, detailKnown := importSingleMessage(detail)
			if !fieldKnown || !detailKnown {
				allKnown = false
				break
			}
			resolved = append(resolved, fmt.Sprintf(i18n.T("mcp-import.issue.pair"), fieldLabel, detailMsg))
		}
		if allKnown && len(resolved) > 0 {
			return strings.Join(resolved, i18n.T("mcp-import.issue.sep")), true
		}
	}
	return value, false
}

func importFieldLabel(field string) (string, bool) {
	for _, row := range importFieldLabels {
		if row[0] == field {
			return i18n.T("mcp-import.field." + row[0]), true
		}
	}
	return field, false
}

func importSingleMessage(value string) (string, bool) {
	for index, row := range importStaticMessages {
		if value == row[0] {
			return i18n.T(fmt.Sprintf("mcp-import.message.%d", index)), true
		}
	}
	if rest, ok := strings.CutPrefix(value, "Loaded "); ok {
		if id, ok := strings.CutSuffix(rest, " into the draft. Save explicitly to apply; other preview entries are untouched"); ok && id != "" {
			return fmt.Sprintf(i18n.T("mcp-import.notice.loaded"), id), true
		}
	}
	if rest, ok := strings.CutPrefix(value, "Saved "); ok {
		if id, ok := strings.CutSuffix(rest, ". Other preview entries were not applied"); ok && id != "" {
			return fmt.Sprintf(i18n.T("mcp-import.notice.saved"), id), true
		}
	}
	if id, ok := strings.CutPrefix(value, "Tool namespace is already used by "); ok && id != "" {
		return fmt.Sprintf(i18n.T("mcp-import.err.namespace-used"), id), true
	}
	if rest, ok := strings.CutPrefix(value, "Duplicate JSON key "); ok {
		if quoted, ok := strings.CutSuffix(rest, " is ambiguous"); ok {
			if key, err := strconv.Unquote(quoted); err == nil {
				return fmt.Sprintf(i18n.T("mcp-import.err.duplicate-json-key"), key), true
			}
		}
	}
	if field, key, found := strings.Cut(value, ": ignored non-string value for "); found && (field == "env" || field == "headers") && key != "" {
		fieldLabel, _ := importFieldLabel(field)
		return fmt.Sprintf(i18n.T("mcp-import.warn.non-string-map"), fieldLabel, key), true
	}
	if field, ok := strings.CutSuffix(value, " must be a string; use the JSON editor to correct it"); ok && field != "" {
		return fmt.Sprintf(i18n.T("mcp-import.err.must-be-string"), field), true
	}
	if field, ok := strings.CutSuffix(value, " must be a string map"); ok && field != "" {
		return fmt.Sprintf(i18n.T("mcp-import.err.must-be-string-map"), field), true
	}
	if field, ok := strings.CutSuffix(value, " contains a key or multiline value that requires the JSON editor"); ok && field != "" {
		return fmt.Sprintf(i18n.T("mcp-import.err.multiline-map"), field), true
	}
	if rest, ok := strings.CutPrefix(value, "Line "); ok {
		if numStr, ok := strings.CutSuffix(rest, " must be KEY=value without spaces in the key"); ok {
			if lineNum, err := strconv.Atoi(numStr); err == nil {
				return fmt.Sprintf(i18n.T("mcp-import.err.pair-line"), lineNum), true
			}
		}
	}
	if key, ok := strings.CutPrefix(value, "Duplicate key "); ok && key != "" {
		return fmt.Sprintf(i18n.T("mcp-import.err.duplicate-pair-key"), key), true
	}
	return value, false
}
