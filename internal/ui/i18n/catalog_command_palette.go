package i18n

const (
	KeyCmdPalettePlaceholder    = "cmd_palette.placeholder"
	KeyCmdPaletteEmpty          = "cmd_palette.empty"
	KeyCmdPaletteFooterHints    = "cmd_palette.footer_hints"
	KeyCmdPaletteGroupRecent    = "cmd_palette.group.recent"
	KeyCmdPaletteGroupConvo     = "cmd_palette.group.conversation"
	KeyCmdPaletteGroupWorkspace = "cmd_palette.group.workspace"
	KeyCmdPaletteGroupTerminal  = "cmd_palette.group.terminal"
	KeyCmdPaletteGroupSettings  = "cmd_palette.group.settings"
	KeyCmdPaletteGroupWindow    = "cmd_palette.group.window"
)

func init() {
	Register(KeyCmdPalettePlaceholder, "搜索命令…", "Search commands…")
	Register(KeyCmdPaletteEmpty, "未找到匹配的命令", "No matching commands")
	Register(KeyCmdPaletteFooterHints, "↑↓ 选择   Enter 执行   Esc 关闭", "↑↓ Navigate   Enter Run   Esc Close")
	Register(KeyCmdPaletteGroupRecent, "最近使用", "Recent")
	Register(KeyCmdPaletteGroupConvo, "对话与会话", "Conversations")
	Register(KeyCmdPaletteGroupWorkspace, "工作区与面板", "Workspace & Panes")
	Register(KeyCmdPaletteGroupTerminal, "终端与工具", "Terminal & Tools")
	Register(KeyCmdPaletteGroupSettings, "设置与系统", "Settings & System")
	Register(KeyCmdPaletteGroupWindow, "窗口与视图", "Window & View")
}
