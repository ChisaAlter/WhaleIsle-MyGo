package shortcuts

// CommandGroup classifies native commands for unified command palette projection
// without introducing any UI or localization dependencies into internal/shortcuts.
type CommandGroup string

const (
	GroupConversation CommandGroup = "conversation"
	GroupWorkspace    CommandGroup = "workspace"
	GroupTerminal     CommandGroup = "terminal"
	GroupSettings     CommandGroup = "settings"
	GroupWindow       CommandGroup = "window"
)

// CommandGroupOrder defines the canonical display order for functional command groups.
var CommandGroupOrder = []CommandGroup{
	GroupConversation,
	GroupWorkspace,
	GroupTerminal,
	GroupSettings,
	GroupWindow,
}

// CommandMeta carries pure-Go grouping and bilingual search keywords for one command.
type CommandMeta struct {
	Group    CommandGroup
	Keywords string
}

var commandMetadata = map[string]CommandMeta{
	// Conversation & sessions
	"session.new":      {Group: GroupConversation, Keywords: "new chat conversation session create 新建 对话 会话 聊天"},
	"session.search":   {Group: GroupConversation, Keywords: "search find filter conversation chat session 搜索 查找 过滤 对话 会话"},
	"session.rename":   {Group: GroupConversation, Keywords: "rename title conversation chat session 重命名 改名 标题 对话 会话"},
	"session.fork":     {Group: GroupConversation, Keywords: "fork branch duplicate clone conversation session 分支 复制 派生 对话 会话"},
	"session.archive":  {Group: GroupConversation, Keywords: "archive hide conversation chat session 归档 收起 隐藏 对话 会话"},
	"session.previous": {Group: GroupConversation, Keywords: "previous prev up conversation chat session 上一个 切换 对话 会话"},
	"session.next":     {Group: GroupConversation, Keywords: "next down conversation chat session 下一个 切换 对话 会话"},
	"sessions.refresh": {Group: GroupConversation, Keywords: "refresh reload list conversations sessions 刷新 重载 列表 对话 会话"},

	// Workspace, files & panes
	"sidebar.toggle":         {Group: GroupWorkspace, Keywords: "toggle left sidebar navigation panel 切换 左侧栏 边栏 导航"},
	"sidebar.right.toggle":   {Group: GroupWorkspace, Keywords: "toggle right sidebar panel expand 展开 切换 右侧栏 边栏"},
	"tools.toggle":           {Group: GroupWorkspace, Keywords: "toggle right tools pane surfaces panel 切换 右侧 面板 工具"},
	"tools.toggle.alternate": {Group: GroupWorkspace, Keywords: "toggle right tools pane alternate backup 切换 右侧 面板 工具 备用"},
	"workspace.open":         {Group: GroupWorkspace, Keywords: "browse open workspace folder project directory 浏览 打开 工作区 目录 项目"},
	"workspace.add":          {Group: GroupWorkspace, Keywords: "add open workspace folder project directory 添加 打开 工作区 目录 项目"},
	"workspace.openLocal":    {Group: GroupWorkspace, Keywords: "open locally finder explorer editor ide 本地 打开 文件夹 编辑器"},
	"workspace.files":        {Group: GroupWorkspace, Keywords: "open workspace files tree explorer 打开 工作区 文件 文件树"},
	"page.close":             {Group: GroupWorkspace, Keywords: "close current page tab pane 关闭 当前页 标签 面板"},
	"page.refresh":           {Group: GroupWorkspace, Keywords: "refresh reload current page tab 刷新 重载 当前页"},
	"pane.split":             {Group: GroupWorkspace, Keywords: "split pane right vertical horizontal divide sp 向右 拆分 分屏 面板"},
	"pane.splitDown":         {Group: GroupWorkspace, Keywords: "split pane down bottom divide spd 向下 拆分 分屏 面板"},
	"pane.fullscreen.toggle": {Group: GroupWorkspace, Keywords: "toggle pane fullscreen maximize zoom 切换 面板 全屏 最大化"},

	// Terminal, browser & tools
	"terminal.toggle":         {Group: GroupTerminal, Keywords: "toggle terminal drawer console shell 切换 终端 控制台 命令行"},
	"terminal.host":           {Group: GroupTerminal, Keywords: "open host terminal pane console shell 打开 Host 终端 面板 命令行"},
	"terminal.new":            {Group: GroupTerminal, Keywords: "new host terminal shell tab 新建 Host 终端 命令行"},
	"terminal.find":           {Group: GroupTerminal, Keywords: "find search terminal output 查找 搜索 终端 输出"},
	"terminal.focusLeave":     {Group: GroupTerminal, Keywords: "leave exit blur terminal focus escape 移出 离开 退出 终端 焦点"},
	"terminal.promptPrevious": {Group: GroupTerminal, Keywords: "previous prev prompt command terminal shell history jump 上一个 上一条 命令 提示符 终端 跳转"},
	"terminal.promptNext":     {Group: GroupTerminal, Keywords: "next prompt command terminal shell history jump 下一个 下一条 命令 提示符 终端 跳转"},
	"browser.open":            {Group: GroupTerminal, Keywords: "open browser preview web pane 打开 浏览器 预览 网页 面板"},
	"market.open":             {Group: GroupTerminal, Keywords: "open marketplace plugins store market 打开 市场 插件 商店"},
	"schedule.open":           {Group: GroupTerminal, Keywords: "open schedules tasks cron automation calendar 打开 日程 定时 任务 计划"},
	"assistant.open":          {Group: GroupTerminal, Keywords: "open assistant whale bot agent 打开 助手 小鲸 机器人"},

	// Settings & system
	"commandPalette.open": {Group: GroupSettings, Keywords: "command palette quick open actions search 命令 面板 快捷 搜索 执行"},
	"settings.open":       {Group: GroupSettings, Keywords: "open settings preferences config 打开 设置 偏好 配置"},
	"settings.mcp":        {Group: GroupSettings, Keywords: "open mcp settings model context protocol server 打开 MCP 设置 服务器 工具"},
	"settings.skills":     {Group: GroupSettings, Keywords: "open skills settings capabilities 打开 技能 设置"},
	"settings.about":      {Group: GroupSettings, Keywords: "open about version info app 打开 关于 版本 信息"},
	"shortcuts.open":      {Group: GroupSettings, Keywords: "open shortcut keybindings settings help 打开 快捷键 键位 设置 帮助"},
	"launcher.open":       {Group: GroupSettings, Keywords: "open desktop settings general launcher 打开 桌面 通用 设置"},
	"harness.restart":     {Group: GroupSettings, Keywords: "restart harness daemon backend service 重启 服务 后端"},

	// Window & view
	"window.refresh":    {Group: GroupWindow, Keywords: "refresh reload native interface redraw 重新绘制 刷新 界面"},
	"window.zoomIn":     {Group: GroupWindow, Keywords: "zoom in larger scale magnify 放大 界面 缩放"},
	"window.zoomOut":    {Group: GroupWindow, Keywords: "zoom out smaller scale shrink 缩小 界面 缩放"},
	"window.actualSize": {Group: GroupWindow, Keywords: "actual size reset zoom 100% 实际大小 重置 缩放"},
	"window.fullscreen": {Group: GroupWindow, Keywords: "toggle app window fullscreen 切换 应用 窗口 全屏"},
}

// CommandMetadata returns the pure-Go grouping and bilingual search keywords for
// a registered native command ID.
func CommandMetadata(id string) CommandMeta {
	if meta, ok := commandMetadata[id]; ok {
		return meta
	}
	return CommandMeta{Group: GroupSettings}
}
