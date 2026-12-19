package settings

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/mcpconfig"
	"whaleisle/internal/shortcuts"
	store "whaleisle/internal/store/settings"
	usagestore "whaleisle/internal/store/usage"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// searchActionKind identifies how activating a cached search entry resolves
// its open/prepare callbacks against the current frame's Model.
type searchActionKind uint8

const (
	searchActionNone searchActionKind = iota
	searchActionSignIn
	searchActionNamespace
	searchActionContributed
	searchActionMCP
	searchActionSkill
	searchActionShortcut
)

// searchEntry is one row of the settings search index: the page it lives on,
// its title and the line shown under it. A row with a current value (字号 →
// 16px) shows that value where other rows show their description.
type searchEntry struct {
	section      SectionID
	title        string
	detail       string
	value        func(Model) string
	target       string
	reveal       []string
	rank         int
	open         func()
	prepare      func()
	hasOpen      bool
	actionKind   searchActionKind
	actionID     string
	actionSource string
	actionBool   bool
}

type cachedSearchEntry struct {
	entry       searchEntry
	detail      string
	subtitle    string
	lowerTitle  string
	lowerDetail string
	lowerPage   string
}

type cachedSearchMatch struct {
	entry    searchEntry
	subtitle string
}

type settingsSearchCache struct {
	indexKey    uint64
	indexValid  bool
	entries     []cachedSearchEntry
	available   map[SectionID]bool
	matchKey    uint64
	matchQuery  string
	matchValid  bool
	matches     []cachedSearchMatch
	indexBuilds int
}

type searchResultRowKey struct {
	index int
	title string
}

var planSectionOrderIndex = func() map[SectionID]int {
	order := make(map[SectionID]int, len(planSectionOrder))
	for index, id := range planSectionOrder {
		order[id] = index
	}
	return order
}()

func searchEntryFontPrefs(m Model) theme.Preferences {
	prefs := theme.CurrentPreferences()
	if m.Appearance != nil && m.Appearance.Preferences != nil {
		prefs = m.Appearance.Preferences.Saved
	} else if m.Desktop != nil && m.Desktop.Preferences != nil {
		prefs = m.Desktop.Preferences.Saved
	}
	return prefs
}

func searchEntryLocaleValue(m Model) string {
	if m.Desktop != nil && m.Desktop.Fields.Locale != nil && i18n.Language(*m.Desktop.Fields.Locale) == "en" || i18n.Speaks("en") {
		return "English"
	}
	return "中文"
}

func searchEntries(m Model) []searchEntry {
	var snap store.ViewState
	if m.version != nil {
		snap = m.snapshot()
	} else if m.Store != nil {
		snap = m.Store.Published().Value
	}
	return searchEntriesWith(m, snap, primaryNavigation(m, snap))
}

func searchEntriesWith(m Model, snap store.ViewState, nav []navigationEntry) []searchEntry {
	row := func(section SectionID, zh, en, zhDetail, enDetail string) searchEntry {
		title := providerCopy(zh, en)
		return searchEntry{section: section, title: title, detail: providerCopy(zhDetail, enDetail), target: searchRowTarget(section, zh, title)}
	}
	value := func(section SectionID, zh, en string, current func(Model) string) searchEntry {
		title := providerCopy(zh, en)
		return searchEntry{section: section, title: title, value: current, target: searchRowTarget(section, zh, title)}
	}
	fontSize := func(role string) func(Model) string {
		return func(m Model) string {
			prefs := searchEntryFontPrefs(m)
			size := prefs.Interface.Size
			if role == "code" {
				size = prefs.Code.Size
			}
			return fmt.Sprintf("%.0fpx", size)
		}
	}
	entries := []searchEntry{
		row(SectionUsageStats, "会话累计费用", "Session cost", "在输入框下方显示峰谷状态条与当前会话累计费用。", "Show the peak/valley strip and this session's accumulated cost below the composer."),
		row(SectionUsageStats, "官方峰谷时", "Official peak and valley hours", "会话累计费用开启时，在会话统计下方显示官方峰谷时段状态条。", "With session cost on, show the official peak/valley strip below the statistics."),
		value(SectionGeneral, "语言", "Language", searchEntryLocaleValue),
		row(SectionGeneral, "显示代码工作视图", "Show coding view", "开启后显示轨迹、本轮代码差异，新对话中的 Agent 预设切换", "Show trajectory, this turn's code diff, and the Agent preset switch for new conversations."),
		row(SectionGeneral, "快捷键", "Shortcuts", "查看和编辑当前可用的快捷键和输入操作", "View and edit the available shortcuts and input actions"),
		row(SectionGeneral, "关闭窗口时", "When closing the window", "点标题栏关闭时：最小化到托盘，或退出并停止本机 Harness 服务。", "The title-bar close button can hide the app in the tray, or quit and stop the local Harness service."),
		row(SectionGeneral, "启动时", "On launch", "选择自动启动 Host，或在工作台手动启动。", "Start Host automatically or from the workbench."),
		row(SectionGeneral, "性能与用量", "Performance and usage", "选择性能与用量信息展示的详细程度", "Choose how detailed the performance and usage information is"),
		row(SectionGeneral, "在使用官方模型 API 时上传 Session Log", "Upload Session Log when using the official model API", "帮助改进 DeepSeek 模型与产品", "Help improve DeepSeek models and products"),
		row(SectionGeneral, "Harness 自动恢复", "Harness auto-recovery", "Harness 进程意外退出后自动重启，最多重试有限次数。", "Restart the Harness automatically after an unexpected exit, with a bounded number of retries."),
		row(SectionAppearance, "极简模式", "Minimal mode", "暂停壁纸、动态背景、透明模糊、指针与输入装饰、输入框流光和界面过渡；主题、字体和各项偏好原样保留，关闭后恢复。", "Pauses wallpapers, dynamic backgrounds, transparent materials, pointer and typing decorations, the composer beam and interface transitions; the theme, fonts and every preference are kept and come back when it is off."),
		row(SectionAppearance, "启动卡顿时提示", "Suggest on slow startup", "启动明显卡顿时提示开启极简模式；每次启动最多提示一次。", "Offer minimal mode when startup noticeably stutters; at most once per launch."),
		row(SectionAppearance, "颜色模式", "Color scheme", "选择浅色、深色或跟随系统。", "Choose light, dark, or follow the system."),
		row(SectionAppearance, "主题", "Theme", "浅色与深色各自选择主题。", "Pick a theme for the light and the dark half."),
		row(SectionAppearance, "背景图", "Wallpaper", "选一张图铺在整个界面后面。图要透过界面才能看见：玻璃透明度越高，图越被盖住。设好之后可以拉毛玻璃和像素化。", "Choose an image to sit behind the whole UI. It shows through the chrome: higher glass opacity hides more of it. Frost and pixelate sliders appear after it is set."),
		row(SectionAppearance, "背景特效", "Background effect", "不设置背景图时，在整个界面后面铺一层缓慢流动的渐变光斑。", "Without a background image, draw slowly moving gradient glows behind the interface."),
		row(SectionAppearance, "指针特效", "Pointer effect", "在指针划过处绘制装饰特效，可选像素拖尾或流体飞溅。", "Draw a decorative effect where the pointer passes: pixel trail or fluid splash."),
		row(SectionAppearance, "按钮悬停光泽", "Button hover shine", "鼠标悬停在按钮上时叠加一层金属扫光。", "Overlay a metallic sweep while the pointer hovers a button."),
		row(SectionAppearance, "玻璃透明度", "Glass opacity", "控制界面表层的实心程度：菜单、对话框、输入框。", "How solid the interface surfaces are: menus, dialogs and inputs."),
		row(SectionAppearance, "终端透明度", "Terminal opacity", "终端面板自己的实心程度，不跟随上面的玻璃滑杆。", "The terminal panel's own solidity; it does not follow the glass slider."),
		row(SectionAppearance, "透明主题", "Transparent theme", "开启后界面表层完全透明，壁纸色彩全量透出。", "Make the interface surfaces fully transparent so the wallpaper shows through."),
		row(SectionAppearance, "隐藏侧栏遮罩", "Hide sidebar mask", "开启后左侧栏不再叠加遮罩，与工作区底色保持一致。", "Stop overlaying a mask on the left sidebar so it matches the workspace."),
		row(SectionAppearance, "界面字体", "Interface font", "填写本机已安装的字体名。留空则用系统默认。", "Name an installed font. Leave blank for the system default."),
		value(SectionAppearance, "字号", "Size", fontSize("interface")),
		row(SectionAppearance, "等宽字体", "Monospace font", "填写本机已安装的等宽字体名。留空则用系统默认。", "Name an installed monospace font. Leave blank for the system default."),
		value(SectionAppearance, "代码字号", "Code size", fontSize("code")),
		row(SectionAppearance, "字号大小", "Font size", "仅影响会话内容的字号", "Only affects the size of conversation content"),
		row(SectionAppearance, "输入特效", "Typing effects", "键入字符时在输入框播放短暂回显，可替换光标样式。", "Echo typed characters in the composer, with an optional custom caret."),
		row(SectionAppearance, "发送消息时的思考炫光", "Thinking glow when sending", "智能体发送或思考时，在输入条周围播放彩色边光。", "Play a colored border beam on the composer while a turn is sending or thinking."),
		row(SectionInterface, "标题栏 Git 操作", "Titlebar Git actions", "显示初始化、切换分支、提交及菜单。", "Show init, branch switching, commit and menus."),
		row(SectionInterface, "终端抽屉开关", "Terminal drawer toggle", "在标题栏显示终端抽屉按钮。", "Show the terminal drawer button in the titlebar."),
		row(SectionInterface, "Shell 集成", "Shell integration", "让本地终端的 Shell 报告命令边界和退出码。", "Let local terminal shells report command boundaries and exit codes."),
		row(SectionInterface, "右侧栏按钮", "Right-panel buttons", "在标题栏显示右侧栏按钮。", "Show the right-panel button in the titlebar."),
		row(SectionInterface, "拖动调整输入框大小", "Drag to resize the composer", "允许拖动输入区上、左、右边框改变高度和宽度。", "Drag the composer's top, left and right edges to resize it."),
		row(SectionInterface, "会话统计", "Session statistics", "在输入框上方显示轮次、耗时、缓存与 token。", "Show turns, elapsed time, cache and tokens above the composer."),
		row(SectionInterface, "对话与轨迹页签", "Chat and trajectory tabs", "在会话顶栏显示「对话」「轨迹」切换。", "Show the Chat / Trajectory switch in the conversation header."),
		row(SectionInterface, "显示底部归档管理区", "Show the archive manager", "选择“隐藏已归档”时，在侧栏底部显示可折叠的“已归档”管理区。", "When archived sessions are hidden, show a collapsible Archived area at the bottom of the sidebar."),
		row(SectionConversation, "权限", "Permissions", "选择新会话的默认权限模式", "Choose the default permission mode for new sessions"),
		row(SectionConversation, "繁忙时的发送行为", "Send behavior while busy", "智能体运行时 Enter 键和发送按钮的行为；Cmd/Ctrl+Enter 使用另一行为", "What Enter and Send do while the agent runs; Cmd/Ctrl+Enter uses the other action"),
		row(SectionConversation, "工作步骤展示", "Work step display", "选择希望看到多少工具调用细节", "Choose how much tool-call detail to show"),
		row(SectionConversation, "工作步骤收起时机", "Collapse completed work steps", "选择何时自动收起工作步骤", "Choose when completed work steps collapse"),
		row(SectionConversation, "网页链接默认打开方式", "Default link opening", "对话中网页链接的打开位置", "Where links in the conversation open"),
		row(SectionConversation, "下一句提示", "Next prompt suggestions", "回复结束后建议下一句，可按 Tab 采纳，不会自动发送。", "Suggest the next message after a reply; Tab accepts it, nothing is sent automatically."),
		row(SectionConversation, "视觉回复", "Visual replies", "允许智能体生成交互式页面并在会话内展示。截图检查需要支持图片的模型，或已配置的识图模型；关闭后已生成页面仍可查看。", "Let the agent generate interactive pages and show them in the conversation."),
		row(SectionConversation, "自定义指令", "Custom instructions", "给智能体定几条规则，后续对所有任务都生效", "Give the agent a few rules that apply to every later task"),
		row(SectionModels, "识图模型", "Vision model", "主模型不支持图片时，先由该模型识别图片内容。", "When the main model cannot read images, this model describes them first."),
		row(SectionFeatures, "鲸鱼娘助理", "Whale assistant", "开启她的常驻对话与侧栏入口；切换后会重启 Harness。", "Turn on her resident conversation and sidebar entry; switching restarts the Harness."),
		row(SectionFeatures, "Project", "Project", "让一个主对话带领智能体团队，按需求清单持续完成一个目录里的开发。", "Let one lead conversation guide an agent team through a running list of requirements in a directory."),
		row(SectionFeatures, "远程工作区（SSH）", "Remote workspace (SSH)", "通过 SSH 把远程机器挂为工作区。", "Mount a remote machine as a workspace over SSH."),
	}
	for _, entry := range nestedSearchEntries() {
		if entry.section == SectionAbout && m.About == nil && slices.Contains(entry.reveal, "settings-advanced") {
			entry.section = SectionGeneral
		}
		entries = append(entries, entry)
	}
	if m.Account != nil && !usagestore.AccountStatusSignedIn(m.Account.Status) && m.OnSignIn != nil {
		entries = append(entries, searchEntry{
			section:    SectionGeneral,
			title:      providerCopy("账户登录", "Sign in"),
			detail:     providerCopy("登录账户", "Sign in to your account"),
			target:     "general-account",
			hasOpen:    true,
			actionKind: searchActionSignIn,
		})
	}
	for _, page := range nav {
		entries = append(entries, searchEntry{
			section: page.id,
			title:   navigationLabel(m, page.id),
			detail:  providerCopy("设置页面", "Settings page"),
			hasOpen: page.onSelect != nil,
		})
	}
	// Index the live description, not a fixed list of plugin names. Values and
	// secret-like fields never enter search text. Registered dedicated rows keep
	// their richer entry; all other schema fields retain a real form destination.
	seenTargets := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.target != "" {
			seenTargets[entry.target] = struct{}{}
		}
	}
	for _, ns := range snap.Namespaces {
		for _, field := range ns.Fields {
			if SecretLikeKey(field.Key) {
				continue
			}
			if _, duplicate := seenTargets[ns.NS+"."+field.Key]; duplicate {
				continue
			}
			name, key := ns.NS, field.Key
			title := field.Label
			if title == "" {
				title = key
			}
			section := SectionForNamespace(name)
			pageTitle := navigationLabel(m, section)
			section = SectionGeneral // the namespace browser is the generic General form destination
			entries = append(entries, searchEntry{
				section:    section,
				title:      title,
				detail:     field.Description + " · " + pageTitle + " · " + name,
				target:     "field-" + key,
				reveal:     []string{"settings-advanced"},
				hasOpen:    true,
				actionKind: searchActionNamespace,
				actionID:   name,
			})
		}
	}
	for _, contribution := range m.ContributedSections {
		for _, field := range contribution.SearchEntries {
			kind := searchActionNone
			if contribution.OnSelect != nil {
				kind = searchActionContributed
			}
			entries = append(entries, searchEntry{
				section:    contribution.ID,
				title:      field.Title,
				detail:     field.Description,
				target:     field.Target,
				reveal:     field.Reveal,
				hasOpen:    contribution.OnSelect != nil,
				actionKind: kind,
			})
		}
	}
	entries = appendMCPSearchEntries(entries, m)
	entries = appendSkillSearchEntries(entries, m)
	entries = appendModelProviderSearchEntries(entries, m)
	entries = appendShortcutSearchEntries(entries, m)
	return entries
}

func appendMCPSearchEntries(entries []searchEntry, m Model) []searchEntry {
	if m.MCP == nil {
		return entries
	}
	seen := map[string]bool{}
	rows := make([]MCPServerRow, 0, len(m.MCP.Servers))
	for _, row := range m.MCP.Servers {
		if row.ID == "" || seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		rows = append(rows, row)
	}
	if m.MCP.Catalog != nil {
		for _, item := range m.MCP.Catalog.Snapshot.Rows {
			if item.Id == "" || seen[item.Id] {
				continue
			}
			seen[item.Id] = true
			rows = append(rows, MCPServerRow{
				ServerName: mcpconfig.ServerName(item),
				ID:         item.Id,
				Origin:     item.Origin,
				Enabled:    item.Enabled,
				Summary:    FormatMCPSummary(item.Spec),
			})
		}
	}
	for _, row := range rows {
		title := row.ServerName
		if title == "" {
			title = row.ID
		}
		parts := make([]string, 0, 3)
		if row.ID != title {
			parts = append(parts, row.ID)
		}
		if status := mcpRowDetail(row); status != "" {
			parts = append(parts, status)
		}
		if row.Summary != "" {
			parts = append(parts, row.Summary)
		}
		entries = append(entries, searchEntry{
			section:    SectionMCP,
			title:      title,
			detail:     strings.Join(parts, " · "),
			target:     "mcp-server/" + row.ID,
			actionKind: searchActionMCP,
			actionBool: row.Enabled,
		})
	}
	return entries
}

func appendSkillSearchEntries(entries []searchEntry, m Model) []searchEntry {
	if m.Skills == nil {
		return entries
	}
	for _, row := range m.Skills.Skills {
		if row.Name == "" {
			continue
		}
		var groups []string
		var reveal []string
		seenGroup := map[string]bool{}
		for _, g := range row.Groups {
			g = strings.TrimSpace(g)
			if g == "" || seenGroup[g] {
				continue
			}
			seenGroup[g] = true
			groups = append(groups, g)
			reveal = append(reveal, "skill-group/"+g)
		}
		if len(reveal) == 0 {
			reveal = []string{"skill-group/"}
		}
		parts := make([]string, 0, 4)
		if row.Description != "" {
			parts = append(parts, row.Description)
		}
		if src := skillSourceLabel(row.Source); src != "" {
			parts = append(parts, src)
		}
		if len(groups) > 0 {
			parts = append(parts, strings.Join(groups, ", "))
		}
		if row.WhenToUse != "" {
			parts = append(parts, row.WhenToUse)
		}
		entries = append(entries, searchEntry{
			section:      SectionSkills,
			title:        row.Name,
			detail:       strings.Join(parts, " · "),
			target:       "skill-row/" + row.Source + "/" + row.Name,
			reveal:       reveal,
			actionKind:   searchActionSkill,
			actionID:     row.Name,
			actionSource: row.Source,
		})
	}
	return entries
}

func appendModelProviderSearchEntries(entries []searchEntry, m Model) []searchEntry {
	if m.Models == nil || m.Store == nil {
		return entries
	}
	rows, _, _ := modelProviderDirectory(m)
	for _, row := range rows {
		entry := row.entry
		if entry.Provider == "" {
			continue
		}
		title := entry.DisplayName
		if entry.Provider == "deepseek-account" {
			title = providerCopy("DeepSeek 账号", "DeepSeek Account")
		}
		if title == "" {
			title = entry.Provider
		}
		parts := []string{entry.Provider}
		if entry.Declared != nil && *entry.Declared {
			parts = append(parts, providerCopy("自定义", "Custom"))
		}
		if row.accountAvailable {
			parts = append(parts, providerCopy("已登录", "Signed in"))
		}
		entries = append(entries, searchEntry{
			section: SectionModels,
			title:   title,
			detail:  strings.Join(parts, " · "),
			target:  "model-provider-" + entry.Provider,
		})
	}
	return entries
}

func appendShortcutSearchEntries(entries []searchEntry, m Model) []searchEntry {
	if m.Desktop == nil || m.Desktop.Shortcuts == nil {
		return entries
	}
	editor := m.Desktop.Shortcuts
	for _, cmd := range shortcuts.Commands() {
		title := shortcutCommandLabel(cmd)
		binding := cmd.Default
		if draft := editor.Draft(cmd.ID); draft != nil {
			binding = *draft
		} else if def := editor.Default(cmd.ID); def != "" {
			binding = def
		}
		parts := []string{providerCopy("快捷键", "Shortcuts"), cmd.ID}
		if binding != "" {
			parts = append(parts, shortcuts.FormatDisplay(binding))
		}
		entries = append(entries, searchEntry{
			section:    SectionGeneral,
			title:      title,
			detail:     strings.Join(parts, " · "),
			target:     "shortcut-" + cmd.ID,
			actionKind: searchActionShortcut,
		})
	}
	return entries
}

// searchIndexMemoKey computes a content-addressed key covering every input that
// affects the settings search index, available sections, and row subtitles.
func searchIndexMemoKey(m Model, snap store.ViewState) uint64 {
	rev := m.rev()
	if rev == 0 && m.Store != nil {
		rev = m.Store.Published().Rev
	}
	prefs := searchEntryFontPrefs(m)
	k := newMemoKey(rev).u(theme.Revision()).s(i18n.Locale(), searchEntryLocaleValue(m)).
		f(float64(prefs.Interface.Size)).f(float64(prefs.Code.Size)).
		b(m.Account != nil && !usagestore.AccountStatusSignedIn(m.Account.Status) && m.OnSignIn != nil)
	navigationMemoKey(k, m, snap)

	k.u(uint64(len(snap.Namespaces)))
	for _, ns := range snap.Namespaces {
		k.s(ns.NS).f(ns.Revision).f(ns.DraftRevision).b(ns.HasDraftRevision).u(uint64(len(ns.Fields)))
		for _, field := range ns.Fields {
			k.s(field.Key, field.Label, field.Description)
		}
	}

	for _, contribution := range m.ContributedSections {
		k.u(uint64(len(contribution.SearchEntries)))
		for _, field := range contribution.SearchEntries {
			k.s(field.Title, field.Description, field.Target).u(uint64(len(field.Reveal)))
			for _, revKey := range field.Reveal {
				k.s(revKey)
			}
		}
	}

	if m.MCP != nil {
		k.b(true).u(uint64(len(m.MCP.Servers)))
		for _, row := range m.MCP.Servers {
			k.s(row.ID, row.ServerName, row.Origin, row.Status, row.Summary).b(row.Enabled)
		}
		if m.MCP.Catalog != nil {
			k.b(true).u(uint64(len(m.MCP.Catalog.Snapshot.Rows)))
			for _, item := range m.MCP.Catalog.Snapshot.Rows {
				k.s(item.Id, item.Origin, string(item.Spec)).b(item.Enabled)
			}
		} else {
			k.b(false)
		}
	} else {
		k.b(false)
	}

	if m.Skills != nil {
		k.b(true).u(uint64(len(m.Skills.Skills)))
		for _, row := range m.Skills.Skills {
			k.s(row.Name, row.Source, row.Description, row.WhenToUse).u(uint64(len(row.Groups)))
			for _, g := range row.Groups {
				k.s(g)
			}
		}
	} else {
		k.b(false)
	}

	if m.Models != nil && m.Store != nil {
		directory, _, _ := m.Store.ConfigurableProviders()
		registered, readinessKnown := m.Store.RegisteredProviders()
		accountAvailable, accountKnown := m.Store.AccountModelsAvailable()
		k.b(true, readinessKnown, accountAvailable, accountKnown).
			s(m.Store.ProviderPageOwner()).
			u(uint64(len(directory))).u(uint64(len(registered)))
		for _, provider := range registered {
			k.s(provider.Id)
		}
		for _, entry := range directory {
			k.s(entry.Provider, entry.DisplayName, entry.SettingsNs).u(uint64(len(entry.SettingsPath)))
			for _, seg := range entry.SettingsPath {
				k.s(seg)
			}
			boolPtrMemo(k, entry.Declared)
		}
	} else {
		k.b(false)
	}

	if m.Desktop != nil && m.Desktop.Shortcuts != nil {
		editor := m.Desktop.Shortcuts
		k.b(true)
		for _, cmd := range shortcuts.Commands() {
			binding := cmd.Default
			if draft := editor.Draft(cmd.ID); draft != nil {
				binding = *draft
			} else if def := editor.Default(cmd.ID); def != "" {
				binding = def
			}
			k.s(binding)
		}
	} else {
		k.b(false)
	}

	return k.sum()
}

func settingsSearchCacheState(c *ui.Context) *settingsSearchCache {
	return ui.Local(c.Root(), "settings-search-cache", func() settingsSearchCache { return settingsSearchCache{} })
}

func cachedSettingsSearchMatches(c *ui.Context, m Model, snap store.ViewState, query string) []cachedSearchMatch {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil
	}
	cache := settingsSearchCacheState(c)
	indexKey := searchIndexMemoKey(m, snap)
	if !cache.indexValid || cache.indexKey != indexKey {
		nav := primaryNavigation(m, snap)
		available := make(map[SectionID]bool, len(nav))
		for _, entry := range nav {
			available[entry.id] = true
		}
		raw := searchEntriesWith(m, snap, nav)
		indexed := make([]cachedSearchEntry, 0, len(raw))
		pageLabels := make(map[SectionID]string, len(nav)+4)
		pageLower := make(map[SectionID]string, len(nav)+4)
		for _, entry := range raw {
			detail := entry.detail
			if entry.value != nil {
				detail = entry.value(m)
			}
			pageLabel, ok := pageLabels[entry.section]
			if !ok {
				pageLabel = navigationLabel(m, entry.section)
				pageLabels[entry.section] = pageLabel
				pageLower[entry.section] = strings.ToLower(pageLabel)
			}
			subtitle := pageLabel
			if detail != "" {
				subtitle += " · " + detail
			}
			// Never hold closures across frames in the cache.
			stored := entry
			stored.value = nil
			stored.open = nil
			stored.prepare = nil
			indexed = append(indexed, cachedSearchEntry{
				entry:       stored,
				detail:      detail,
				subtitle:    subtitle,
				lowerTitle:  strings.ToLower(entry.title),
				lowerDetail: strings.ToLower(detail),
				lowerPage:   pageLower[entry.section],
			})
		}
		cache.indexKey = indexKey
		cache.indexValid = true
		cache.entries = indexed
		cache.available = available
		cache.matchValid = false
		cache.matches = nil
		cache.indexBuilds++
	}
	if cache.matchValid && cache.matchKey == indexKey && cache.matchQuery == trimmed {
		return cache.matches
	}
	terms := strings.Fields(strings.ToLower(trimmed))
	if len(terms) == 0 {
		cache.matchKey = indexKey
		cache.matchQuery = trimmed
		cache.matchValid = true
		cache.matches = nil
		return nil
	}
	var matches []cachedSearchMatch
	for _, item := range cache.entries {
		if !cache.available[item.entry.section] && !item.entry.hasOpen {
			continue
		}
		matched, allTitle := true, true
		for _, term := range terms {
			inTitle := strings.Contains(item.lowerTitle, term)
			allTitle = allTitle && inTitle
			if !inTitle && !strings.Contains(item.lowerDetail, term) && !strings.Contains(item.lowerPage, term) {
				matched = false
				break
			}
		}
		if matched {
			entry := item.entry
			entry.rank = 2
			if allTitle {
				entry.rank = 1
				if strings.HasPrefix(item.lowerTitle, terms[0]) {
					entry.rank = 0
				}
			}
			matches = append(matches, cachedSearchMatch{entry: entry, subtitle: item.subtitle})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].entry.rank != matches[j].entry.rank {
			return matches[i].entry.rank < matches[j].entry.rank
		}
		return planSectionOrderIndex[matches[i].entry.section] < planSectionOrderIndex[matches[j].entry.section]
	})
	cache.matchKey = indexKey
	cache.matchQuery = trimmed
	cache.matchValid = true
	cache.matches = matches
	return matches
}

// settingsSearchMatches matches every word across the title, description and
// page name, ranking title matches first and keeping the rail's stable order.
func settingsSearchMatches(m Model, available map[SectionID]bool, query string) []searchEntry {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nil
	}
	var matches []searchEntry
	for _, entry := range searchEntries(m) {
		if !available[entry.section] && !entry.hasOpen && entry.open == nil {
			continue
		}
		detail := entry.detail
		if entry.value != nil {
			detail = entry.value(m)
		}
		title, description, page := strings.ToLower(entry.title), strings.ToLower(detail), strings.ToLower(navigationLabel(m, entry.section))
		matched, allTitle := true, true
		for _, term := range terms {
			inTitle := strings.Contains(title, term)
			allTitle = allTitle && inTitle
			if !inTitle && !strings.Contains(description, term) && !strings.Contains(page, term) {
				matched = false
				break
			}
		}
		if matched {
			entry.rank = 2
			if allTitle {
				entry.rank = 1
				if strings.HasPrefix(title, terms[0]) {
					entry.rank = 0
				}
			}
			matches = append(matches, entry)
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].rank != matches[j].rank {
			return matches[i].rank < matches[j].rank
		}
		return planSectionOrderIndex[matches[i].section] < planSectionOrderIndex[matches[j].section]
	})
	return matches
}

func resolveSearchEntryOpen(m Model, snap store.ViewState, entry searchEntry) func() {
	if entry.open != nil {
		return entry.open
	}
	switch entry.actionKind {
	case searchActionSignIn:
		if m.OnSignIn != nil {
			return m.OnSignIn
		}
	case searchActionNamespace:
		name := entry.actionID
		return func() {
			if m.OnSelectNamespace != nil {
				m.OnSelectNamespace(name)
			} else if m.Store != nil {
				m.Store.Select(name)
			}
		}
	case searchActionContributed:
		for _, contribution := range m.ContributedSections {
			if contribution.ID == entry.section && contribution.OnSelect != nil {
				return contribution.OnSelect
			}
		}
	}
	for _, nav := range primaryNavigation(m, snap) {
		if nav.id == entry.section {
			return nav.onSelect
		}
	}
	return nil
}

func runSearchEntryPrepare(m Model, entry searchEntry) {
	if entry.prepare != nil {
		entry.prepare()
		return
	}
	switch entry.actionKind {
	case searchActionMCP:
		if m.MCP == nil || m.MCP.Catalog == nil {
			return
		}
		catalog := m.MCP.Catalog
		if strings.TrimSpace(catalog.Snapshot.Query) != "" && catalog.OnQuery != nil {
			catalog.OnQuery("")
		}
		if catalog.OnFilter != nil && ((catalog.Snapshot.EnabledFilter == "enabled" && !entry.actionBool) || (catalog.Snapshot.EnabledFilter == "disabled" && entry.actionBool)) {
			catalog.OnFilter("all")
		}
	case searchActionSkill:
		if m.Skills == nil {
			return
		}
		skills := m.Skills
		row := SkillRow{Name: entry.actionID, Source: entry.actionSource}
		for _, candidate := range skills.Skills {
			if candidate.Name == entry.actionID && candidate.Source == entry.actionSource {
				row = candidate
				break
			}
		}
		if skills.Query != nil && strings.TrimSpace(*skills.Query) != "" && len(filterSkillRows([]SkillRow{row}, skills.Query, nil)) == 0 {
			*skills.Query = ""
		}
		if skills.SourceFilter != nil && *skills.SourceFilter != "" && *skills.SourceFilter != "all" && len(filterSkillRows([]SkillRow{row}, nil, skills.SourceFilter)) == 0 {
			*skills.SourceFilter = ""
		}
	case searchActionShortcut:
		if m.Desktop == nil || m.Desktop.Shortcuts == nil {
			return
		}
		m.Desktop.Shortcuts.Query = ""
		m.Desktop.Shortcuts.ReferenceOpen = true
	}
}

func activateSettingsSearchEntry(c *ui.Context, m Model, snap store.ViewState, entry searchEntry, clear func()) {
	base := activeSection(m, snap)
	if clear != nil {
		clear()
	}
	open := resolveSearchEntryOpen(m, snap, entry)
	jump := settingsSearchJumpState(c)
	*jump = settingsSearchJump{
		Section:        entry.section,
		BaseActive:     base,
		Target:         entry.target,
		Reveal:         append([]string(nil), entry.reveal...),
		Pending:        true,
		HighlightUntil: c.Now().Add(1600 * time.Millisecond),
		Revealed:       map[string]bool{},
	}
	if open != nil {
		open()
	}
	runSearchEntryPrepare(m, entry)
}

// settingsSearchResults is the options pane while the search box holds text:
// one button per matching row (title, then "page · line"), or the empty state.
func settingsSearchResults(c *ui.Context, m Model, snap store.ViewState, query string, fg, muted, hover ui.Color, clear func()) {
	matches := cachedSettingsSearchMatches(c, m, snap, query)
	if len(matches) == 0 {
		ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeySettingsNavSearchEmpty), strings.TrimSpace(query))).FillWidth().Padding(design.Sp(6), 0, 0, 0).
			FontSize(theme.InterfaceSize(14)).FixedLineHeight(theme.InterfaceSize(22)).TextColor(muted)
		return
	}
	ui.Column(c.Key("settings-search-results")).FillWidth().MinWidth(0).Padding(design.Sp(2.5), 0, 0, 0).Gap(design.Sp(1)).Children(func() {
		for index, item := range matches {
			entry := item.entry
			button := ui.ButtonBase(c.Key(searchResultRowKey{index: index, title: entry.title})).Label(entry.title).
				FillWidth().MinWidth(0).Height(60).Shrink(0).Padding(design.Sp(2.5), design.Sp(3)).Radius(design.SettingsRadiusCard).BorderWidth(0).Background(ui.Transparent).
				AlignItems(ui.Start).Cursor(ui.CursorPointer).FocusRing(false)
			button.Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(0).Children(func() {
					ui.Text(c, entry.title).FillWidth().FontSize(theme.InterfaceSize(14)).FixedLineHeight(theme.InterfaceSize(22)).FontWeight(500).TextColor(fg).SingleLine()
					ui.Text(c, item.subtitle).FillWidth().FontSize(theme.InterfaceSize(12)).FixedLineHeight(theme.InterfaceSize(18)).TextColor(muted).SingleLine()
				})
			})
			if button.Hovered() {
				button.Background(hover)
			}
			coss.ApplyFocusRing(c, button, coss.FocusRingOptions{Radius: design.SettingsRadiusCard, Inset: true})
			if button.Clicked() {
				activateSettingsSearchEntry(c, m, snap, entry, clear)
			}
		}
	})
}
