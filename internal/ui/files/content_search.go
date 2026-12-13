package files

import (
	"errors"
	"fmt"
	"path"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

type fileSearchMode uint8

const (
	fileSearchModeFiles fileSearchMode = iota
	fileSearchModeContent
)

func isContentSearchMode(m Model) bool {
	return m.Tabs != nil && m.Tabs.searchMode == fileSearchModeContent
}

func setFileSearchMode(m Model, mode fileSearchMode) {
	if m.Tabs == nil || m.Tabs.searchMode == mode {
		return
	}
	m.Tabs.searchMode = mode
	if mode == fileSearchModeFiles {
		if m.Tabs.ContentSearch != nil {
			m.Tabs.ContentSearch.Cancel()
		}
	} else {
		if m.Tabs.Search != nil {
			m.Tabs.Search.Cancel()
		}
	}
}

func paintFileSearchModeSwitch(c *ui.Context, m Model, colors theme.Colors) {
	if m.Tabs == nil {
		return
	}
	border := chrome.Color(colors.Border)
	surface := chrome.Color(colors.Field)
	activeBG := chrome.Color(colors.BG)
	fg := chrome.Color(colors.FG)
	muted := chrome.Color(colors.Muted)
	contentMode := m.Tabs.searchMode == fileSearchModeContent

	ui.Row(c.Key("files-search-mode-switch")).Shrink(0).Padding(design.Sp(0.5)).Gap(design.Sp(0.5)).
		Radius(design.RadiusMD).Background(surface).Border(1, border).AlignItems(ui.Center).Children(func() {
		filesBtn := ui.Row(c.Key("mode-files")).Focusable().Height(design.Sp(6)).Padding(0, design.Sp(2)).
			Radius(design.RadiusSM).AlignItems(ui.Center).Label(label("文件", "Files"))
		if !contentMode {
			filesBtn.Background(activeBG)
		}
		filesBtn.Children(func() {
			ink := muted
			if !contentMode {
				ink = fg
			}
			ui.Text(c, label("文件", "Files")).FontSize(theme.InterfaceSize(11.5)).TextColor(ink).SingleLine()
		})
		if filesBtn.Clicked() {
			setFileSearchMode(m, fileSearchModeFiles)
			c.Invalidate()
		}

		contentBtn := ui.Row(c.Key("mode-content")).Focusable().Height(design.Sp(6)).Padding(0, design.Sp(2)).
			Radius(design.RadiusSM).AlignItems(ui.Center).Label(label("内容", "Content"))
		if contentMode {
			contentBtn.Background(activeBG)
		}
		contentBtn.Children(func() {
			ink := muted
			if contentMode {
				ink = fg
			}
			ui.Text(c, label("内容", "Content")).FontSize(theme.InterfaceSize(11.5)).TextColor(ink).SingleLine()
		})
		if contentBtn.Clicked() {
			setFileSearchMode(m, fileSearchModeContent)
			c.Invalidate()
		}
	})
}

func paintContentSearchToggles(c *ui.Context, m Model, colors theme.Colors) {
	if m.Tabs == nil {
		return
	}
	paintContentToggle(c, "content-toggle-case", "Aa", label("区分大小写", "Match case"), &m.Tabs.contentCaseSensitive, colors)
	paintContentToggle(c, "content-toggle-word", "W", label("全词匹配", "Match whole word"), &m.Tabs.contentWholeWord, colors)
	paintContentToggle(c, "content-toggle-regex", ".*", label("使用正则表达式", "Use regular expression"), &m.Tabs.contentRegex, colors)
}

func paintContentToggle(c *ui.Context, key, glyph, caption string, active *bool, colors theme.Colors) {
	accent := chrome.Color(colors.Accent)
	border := chrome.Color(colors.Border)
	bg := chrome.Color(colors.BG)
	muted := chrome.Color(colors.Muted)

	btn := ui.Row(c.Key(key)).Focusable().Shrink(0).Width(design.Sp(7)).Height(design.Sp(7)).
		Radius(design.RadiusMD).Justify(ui.Center).AlignItems(ui.Center).
		Label(caption).Tooltip(caption)
	if *active {
		btn.Background(accent.Alpha(0.14)).Border(1, accent)
	} else {
		btn.Background(bg).Border(1, border)
	}
	btn.Children(func() {
		ink := muted
		if *active {
			ink = accent
		}
		ui.Text(c, glyph).FontSize(theme.InterfaceSize(11)).TextColor(ink).SingleLine()
	})
	if btn.Clicked() {
		*active = !*active
		c.Invalidate()
	}
}

func contentSearchOptionsFor(m Model) workspacefs.ContentSearchOptions {
	opts := workspacefs.ContentSearchOptions{
		RespectGitignore: true,
	}
	if m.Tabs != nil {
		opts.CaseSensitive = m.Tabs.contentCaseSensitive
		opts.WholeWord = m.Tabs.contentWholeWord
		opts.Regex = m.Tabs.contentRegex
	}
	var rules []config.WorkspaceSearchRule
	if m.SearchOptions != nil {
		prefs := m.SearchOptions.Read()
		opts.IncludeHidden = prefs.IncludeHidden
		opts.RespectGitignore = !prefs.IgnoreGitignore
		rules = prefs.RuleList()
	} else {
		rules = config.DefaultWorkspaceSearchRules()
	}
	for _, r := range rules {
		if r.Enabled && r.Path != "" {
			opts.ExcludedPaths = append(opts.ExcludedPaths, r.Path)
		}
	}
	return opts
}

func ensureContentSearch(c *ui.Context, m Model, root, query string) {
	if m.Tabs == nil {
		return
	}
	if m.Tabs.ContentSearch == nil {
		m.Tabs.ContentSearch = &workspacefs.ContentSearch{}
	}
	m.Tabs.ContentSearch.Ensure(m.BindingID, root, query, contentSearchOptionsFor(m), m.HostOnly, m.RemoteContentSearch, c.Invalidate)
}

func isContentGroupCollapsed(m Model, rel string) bool {
	if m.Tabs == nil || m.Tabs.contentCollapsed == nil {
		return false
	}
	return m.Tabs.contentCollapsed[rel]
}

func toggleContentGroupCollapsed(m Model, rel string) {
	if m.Tabs == nil {
		return
	}
	if m.Tabs.contentCollapsed == nil {
		m.Tabs.contentCollapsed = map[string]bool{}
	}
	m.Tabs.contentCollapsed[rel] = !m.Tabs.contentCollapsed[rel]
}

func collectContentSearchRows(m Model, query string, out *[]fileTreeVirtualRow) {
	if query == "" {
		*out = append(*out, fileTreeVirtualRow{
			kind: vtreeStatusText,
			key:  "content:idle",
			name: label("输入关键词以搜索工作区文件内容。", "Type a keyword to search file contents across the workspace."),
		})
		return
	}
	if m.Tabs == nil || m.Tabs.ContentSearch == nil {
		return
	}
	state := m.Tabs.ContentSearch.View()
	if state.Busy {
		*out = append(*out, fileTreeVirtualRow{
			kind: vtreeStatusText,
			key:  "content:busy",
			name: label("正在搜索文件内容…", "Searching file contents…"),
		})
		return
	}
	if state.Problem != nil {
		*out = append(*out, fileTreeVirtualRow{
			kind: vtreeErrorText,
			key:  "content:err",
			name: visibleContentSearchProblem(state.Problem),
		})
		return
	}
	if state.TotalMatches == 0 {
		*out = append(*out, fileTreeVirtualRow{
			kind: vtreeStatusText,
			key:  "content:empty",
			name: label("未找到匹配的内容。", "No matching content found."),
		})
		return
	}
	for _, group := range state.Groups {
		collapsed := isContentGroupCollapsed(m, group.Path)
		base := path.Base(group.Path)
		dir := path.Dir(group.Path)
		if dir == "." {
			dir = ""
		}
		*out = append(*out, fileTreeVirtualRow{
			kind:       vtreeContentGroupHeader,
			key:        "cgroup:" + group.Path,
			rel:        group.Path,
			name:       base,
			dir:        dir,
			totalCount: group.Total,
			expanded:   !collapsed,
		})
		if collapsed {
			continue
		}
		for _, match := range group.Matches {
			*out = append(*out, fileTreeVirtualRow{
				kind:       vtreeContentMatch,
				key:        fmt.Sprintf("cmatch:%s:%d", group.Path, match.Line),
				rel:        group.Path,
				name:       match.Text,
				line:       match.Line,
				matchStart: match.MatchStart,
				matchEnd:   match.MatchEnd,
			})
		}
	}
	if state.Incomplete || state.Truncated {
		*out = append(*out, fileTreeVirtualRow{
			kind: vtreeStatusText,
			key:  "content:partial",
			name: label("结果已达上限，仅显示部分匹配。可缩小搜索范围。", "Result limit reached; showing partial matches. Try a more specific query."),
		})
	}
	if state.ShownMatches < state.TotalMatches {
		*out = append(*out, fileTreeVirtualRow{
			kind:       vtreeContentMore,
			key:        "content:more",
			shownCount: state.ShownMatches,
			totalCount: state.TotalMatches,
		})
	}
}

func paintContentSearchSummary(c *ui.Context, m Model, query string, muted, border ui.Color) {
	if query == "" || m.Tabs == nil || m.Tabs.ContentSearch == nil {
		return
	}
	state := m.Tabs.ContentSearch.View()
	if state.Busy || state.Problem != nil || state.TotalMatches == 0 {
		return
	}
	summary := fmt.Sprintf(label("%d 处匹配 · %d 个文件", "%d matches · %d files"), state.TotalMatches, state.TotalFiles)
	ui.Row(c.Key("content-search-summary")).FillWidth().Shrink(0).
		Padding(design.Sp(1), design.Sp(3)).AlignItems(ui.Center).
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 0.5, W: r.W, H: 0.5}, border, 0)
		}).Children(func() {
		ui.Text(c, summary).FontSize(theme.InterfaceSize(11)).TextColor(muted).SingleLine()
	})
}

func paintContentGroupHeaderRow(rc *ui.Context, m Model, vr fileTreeVirtualRow, colors theme.Colors, fg, muted ui.Color) {
	row := ui.Row(rc).Key(vr.key).Focusable().Height(design.Sp(7)).Radius(design.RadiusMD).
		Padding(0, design.Sp(2)).Gap(design.Sp(1.5)).FillWidth().MinWidth(0).AlignItems(ui.Center).
		Label(fmt.Sprintf(label("文件分组 %s", "File group %s"), vr.rel))
	if row.Hovered() || row.FocusWithin() {
		row.Background(chrome.Color(colors.Hover))
	}
	row.Children(func() {
		paintTreeTwist(rc, vr.expanded, muted)
		paintTreeEntryIcon(rc, false, muted)
		ui.Text(rc, vr.name).FontSize(theme.InterfaceSize(12.5)).Bold().TextColor(fg).Shrink(0).SingleLine()
		if vr.dir != "" {
			ui.Text(rc, vr.dir).FontSize(theme.InterfaceSize(11.5)).TextColor(muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		} else {
			ui.Box(rc).Grow(1).MinWidth(0)
		}
		ui.Text(rc, fmt.Sprintf("%d", vr.totalCount)).FontSize(theme.InterfaceSize(11)).TextColor(muted).Shrink(0).SingleLine()
	})
	if row.Clicked() {
		toggleContentGroupCollapsed(m, vr.rel)
		rc.Invalidate()
	}
}

func paintContentMatchRow(rc *ui.Context, m Model, vr fileTreeVirtualRow, colors theme.Colors, fg, muted, accent ui.Color) {
	hitKey := fmt.Sprintf("%s:%d", vr.rel, vr.line)
	selected := m.Tabs != nil && m.Tabs.selectedContentHit == hitKey
	row := ui.Row(rc).Key(vr.key).Focusable().Height(design.Sp(7)).Radius(design.RadiusMD).
		Padding(0, design.Sp(2), 0, design.Sp(7)).Gap(design.Sp(2)).FillWidth().MinWidth(0).AlignItems(ui.Center).
		Label(fmt.Sprintf(label("内容匹配 %s 第 %d 行", "Content match %s line %d"), vr.rel, vr.line))
	if selected {
		row.Background(accent.Alpha(0.14))
	} else if row.Hovered() || row.FocusWithin() {
		row.Background(chrome.Color(colors.Hover))
	}
	row.Children(func() {
		ui.Text(rc, fmt.Sprintf("%d", vr.line)).FontSize(theme.InterfaceSize(11.5)).TextColor(muted).
			Width(design.Sp(7)).Shrink(0).SingleLine()
		spans := contentMatchSpans(vr.name, vr.matchStart, vr.matchEnd, fg, accent.Alpha(0.24))
		ui.RichText(rc, spans...).FontSize(theme.InterfaceSize(12)).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
	})
	if row.Clicked() {
		if m.Tabs != nil {
			m.Tabs.selectedContentHit = hitKey
		}
		openContentSearchMatch(m, vr.rel, vr.line)
	}
}

func contentMatchSpans(text string, start, end int, fg, matchBG ui.Color) []ui.Span {
	runes := []rune(text)
	if len(runes) == 0 {
		return []ui.Span{{Text: "", Color: fg}}
	}
	if start < 0 || end <= start || start >= len(runes) {
		return []ui.Span{{Text: text, Color: fg}}
	}
	end = min(end, len(runes))
	var spans []ui.Span
	if start > 0 {
		spans = append(spans, ui.Span{Text: string(runes[:start]), Color: fg})
	}
	spans = append(spans, ui.Span{
		Text:       string(runes[start:end]),
		Color:      fg,
		Weight:     600,
		Background: matchBG,
	})
	if end < len(runes) {
		spans = append(spans, ui.Span{Text: string(runes[end:]), Color: fg})
	}
	return spans
}

func openContentSearchMatch(m Model, rel string, line int) {
	if line < 1 {
		line = 1
	}
	if m.TreeOnly {
		openTreeFile(m, fmt.Sprintf("%s:%d", rel, line))
		return
	}
	if m.SelectedFile == nil || *m.SelectedFile != rel || selectedTab(m) == nil {
		selectFile(m, rel)
	}
	RequestLine(m, line)
}

func visibleContentSearchProblem(err error) string {
	switch {
	case errors.Is(err, workspacefs.ErrInvalidRegex):
		return label("正则表达式语法无效，请检查后重试。", "Invalid regular expression. Check the syntax and try again.")
	case errors.Is(err, workspacefs.ErrContentSearchUnavailable):
		return label("当前远端工作区暂不支持全文内容搜索。可切换为「文件」模式筛选路径，或打开本机工作区。", "Content search is not available for this remote workspace yet. Switch to Files mode to filter by path, or open a local workspace.")
	default:
		return label("内容搜索未能完成，请刷新后重试。", "Content search failed. Refresh and try again.")
	}
}

func paintSearchInputRow(c *ui.Context, m Model, colors theme.Colors, size coss.InputSize) {
	if m.Filter == nil {
		return
	}
	contentMode := isContentSearchMode(m)
	inputLabel := i18n.T(i18n.KeyFilesFilter)
	placeholder := i18n.T(i18n.KeyFilesFilter)
	if contentMode {
		inputLabel = label("搜索内容", "Search content")
		placeholder = label("搜索文件内容…", "Search file contents…")
	}
	ui.Row(c.Key("files-search-input-row")).FillWidth().Shrink(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			input := coss.Input(c, m.Filter, coss.InputOptions{
				Key:         "files-search-input",
				Size:        size,
				Label:       inputLabel,
				Placeholder: placeholder,
			})
			if !input.Composing() && input.Shortcut(0, ui.KeyEscape) {
				*m.Filter = ""
				if m.Tabs != nil {
					if m.Tabs.Search != nil {
						m.Tabs.Search.Cancel()
					}
					if m.Tabs.ContentSearch != nil {
						m.Tabs.ContentSearch.Cancel()
					}
				}
			}
		})
		if contentMode {
			paintContentSearchToggles(c, m, colors)
		}
	})
}
