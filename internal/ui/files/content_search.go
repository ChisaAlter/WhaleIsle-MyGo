package files

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/errcopy"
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
	paintContentToggle(c, "content-toggle-glob", "…", label("文件过滤 (Glob)", "File filter (Glob)"), &m.Tabs.contentGlobOpen, colors)
	paintContentToggle(c, "content-toggle-replace", "⇄", label("切换替换栏", "Toggle replace"), &m.Tabs.contentReplaceOpen, colors)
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
		opts.IncludeGlobs = workspacefs.ParseGlobList(m.Tabs.contentIncludeGlob)
		opts.ExcludeGlobs = workspacefs.ParseGlobList(m.Tabs.contentExcludeGlob)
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
		var visibleMatches []workspacefs.ContentMatch
		lineCounts := map[int]int{}
		for _, match := range group.Matches {
			col := max(1, match.Column)
			hitKey := workspacefs.ContentMatchKey(group.Path, match.Line, col)
			if m.Tabs != nil && m.Tabs.contentExcludedHits[hitKey] {
				continue
			}
			visibleMatches = append(visibleMatches, match)
			lineCounts[match.Line]++
		}
		if len(visibleMatches) == 0 {
			continue
		}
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
			totalCount: len(visibleMatches),
			expanded:   !collapsed,
		})
		if collapsed {
			continue
		}
		for _, match := range visibleMatches {
			col := max(1, match.Column)
			*out = append(*out, fileTreeVirtualRow{
				kind:        vtreeContentMatch,
				key:         fmt.Sprintf("cmatch:%s:%d:%d", group.Path, match.Line, col),
				rel:         group.Path,
				name:        match.Text,
				line:        match.Line,
				column:      col,
				multiOnLine: lineCounts[match.Line] > 1,
				matchStart:  match.MatchStart,
				matchEnd:    match.MatchEnd,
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
	if m.Tabs == nil {
		return
	}
	paintContentReplaceStatusBanner(c, m, muted, border)
	if query == "" || m.Tabs.ContentSearch == nil {
		return
	}
	state := m.Tabs.ContentSearch.View()
	if state.Busy || state.Problem != nil || state.TotalMatches == 0 {
		return
	}
	activeMatches, activeFiles := countActiveContentMatches(state, m.Tabs.contentExcludedHits)
	summary := fmt.Sprintf(label("%d 处匹配 · %d 个文件", "%d matches · %d files"), activeMatches, activeFiles)
	ui.Row(c.Key("content-search-summary")).FillWidth().Shrink(0).Height(design.Sp(7)).
		Padding(0, design.Sp(3)).Gap(design.Sp(2)).AlignItems(ui.Center).
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 0.5, W: r.W, H: 0.5}, border, 0)
		}).Children(func() {
		ui.Text(c, summary).FontSize(theme.InterfaceSize(11)).TextColor(muted).Grow(1).MinWidth(0).SingleLine()
		if len(m.Tabs.contentExcludedHits) > 0 {
			if coss.Button(c, label("恢复已剔除", "Restore dismissed"), coss.ButtonOptions{
				Key:     "content-restore-dismissed",
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonXS,
			}).Shrink(0).Clicked() {
				m.Tabs.contentExcludedHits = nil
				c.Invalidate()
			}
		}
	})
}

func paintContentGroupHeaderRow(rc *ui.Context, m Model, vr fileTreeVirtualRow, colors theme.Colors, fg, muted ui.Color) {
	row := ui.Row(rc).Key(vr.key).Focusable().Height(design.Sp(7)).Radius(design.RadiusMD).
		Padding(0, design.Sp(2)).Gap(design.Sp(1.5)).FillWidth().MinWidth(0).AlignItems(ui.Center).
		Label(fmt.Sprintf(label("文件分组 %s", "File group %s"), vr.rel))
	if row.Hovered() || row.FocusWithin() {
		row.Background(chrome.Color(colors.Hover))
	}
	replaceClicked := false
	row.Children(func() {
		paintTreeTwist(rc, vr.expanded, muted)
		paintTreeEntryIcon(rc, false, muted)
		ui.Text(rc, vr.name).FontSize(theme.InterfaceSize(12.5)).Bold().TextColor(fg).Shrink(0).SingleLine()
		if vr.dir != "" {
			ui.Text(rc, vr.dir).FontSize(theme.InterfaceSize(11.5)).TextColor(muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		} else {
			ui.Box(rc).Grow(1).MinWidth(0)
		}
		if m.Tabs != nil && m.Tabs.contentReplaceOpen && !m.HostOnly {
			btn := coss.Button(rc, label("替换此文件", "Replace file"), coss.ButtonOptions{
				Key:      "creplace-file:" + vr.rel,
				Variant:  coss.ButtonGhost,
				Size:     coss.ButtonXS,
				Disabled: isContentReplaceBusy(m.Tabs),
			}).Shrink(0).Label(fmt.Sprintf(label("仅替换文件 %s", "Replace in %s"), vr.rel))
			if btn.Clicked() {
				replaceClicked = true
			}
		}
		ui.Text(rc, fmt.Sprintf("%d", vr.totalCount)).FontSize(theme.InterfaceSize(11)).TextColor(muted).Shrink(0).SingleLine()
	})
	if replaceClicked {
		openContentReplaceConfirm(m, vr.rel)
		rc.Invalidate()
		return
	}
	if row.Clicked() {
		toggleContentGroupCollapsed(m, vr.rel)
		rc.Invalidate()
	}
}

func paintContentMatchRow(rc *ui.Context, m Model, vr fileTreeVirtualRow, colors theme.Colors, fg, muted, accent ui.Color) {
	col := max(1, vr.column)
	hitKey := workspacefs.ContentMatchKey(vr.rel, vr.line, col)
	selected := m.Tabs != nil && m.Tabs.selectedContentHit == hitKey
	rowLabel := fmt.Sprintf(label("内容匹配 %s 第 %d 行", "Content match %s line %d"), vr.rel, vr.line)
	if vr.multiOnLine {
		rowLabel = fmt.Sprintf(label("内容匹配 %s 第 %d 行第 %d 列", "Content match %s line %d col %d"), vr.rel, vr.line, col)
	}
	row := ui.Row(rc).Key(vr.key).Focusable().Height(design.Sp(7)).Radius(design.RadiusMD).
		Padding(0, design.Sp(2), 0, design.Sp(7)).Gap(design.Sp(2)).FillWidth().MinWidth(0).AlignItems(ui.Center).
		Label(rowLabel)
	if selected {
		row.Background(accent.Alpha(0.14))
	} else if row.Hovered() || row.FocusWithin() {
		row.Background(chrome.Color(colors.Hover))
	}
	dismissClicked := false
	row.Children(func() {
		lineText := fmt.Sprintf("%d", vr.line)
		if vr.multiOnLine {
			lineText = fmt.Sprintf("%d:%d", vr.line, col)
		}
		ui.Text(rc, lineText).FontSize(theme.InterfaceSize(11.5)).TextColor(muted).
			Width(design.Sp(9)).Shrink(0).SingleLine()
		spans := contentMatchSpans(vr.name, vr.matchStart, vr.matchEnd, fg, accent.Alpha(0.24))
		ui.RichText(rc, spans...).FontSize(theme.InterfaceSize(12)).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if m.Tabs != nil && m.Tabs.contentReplaceOpen {
			dismissBtn := coss.Button(rc, "×", coss.ButtonOptions{
				Key:     "cdismiss:" + hitKey,
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonXS,
			}).Shrink(0).Label(fmt.Sprintf(label("剔除匹配 %s", "Dismiss match %s"), hitKey)).
				Tooltip(label("剔除此匹配", "Dismiss this match"))
			if dismissBtn.Clicked() {
				dismissClicked = true
			}
		}
	})
	if dismissClicked {
		dismissContentMatch(m.Tabs, hitKey)
		rc.Invalidate()
		return
	}
	if row.Clicked() {
		if m.Tabs != nil {
			m.Tabs.selectedContentHit = hitKey
		}
		matchLen := max(0, vr.matchEnd-vr.matchStart)
		openContentSearchMatchAt(m, vr.rel, vr.line, col, matchLen, vr.multiOnLine)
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
	openContentSearchMatchAt(m, rel, line, 0, 0, false)
}

func openContentSearchMatchAt(m Model, rel string, line, col, matchLen int, includeColInAddress bool) {
	if line < 1 {
		line = 1
	}
	if m.TreeOnly {
		if includeColInAddress && col > 0 {
			openTreeFile(m, fmt.Sprintf("%s:%d:%d", rel, line, col))
			return
		}
		openTreeFile(m, fmt.Sprintf("%s:%d", rel, line))
		return
	}
	if m.SelectedFile == nil || *m.SelectedFile != rel || selectedTab(m) == nil {
		selectFile(m, rel)
	}
	RequestLineColumn(m, line, col, matchLen)
}

func visibleContentSearchProblem(err error) string {
	switch {
	case errors.Is(err, workspacefs.ErrInvalidRegex):
		return label("正则表达式语法无效，请检查后重试。", "Invalid regular expression. Check the syntax and try again.")
	case errors.Is(err, workspacefs.ErrInvalidGlob):
		return label("文件过滤 Glob 语法无效，请检查括号或通配符后重试。", "Invalid file filter glob pattern. Check brackets or wildcards and try again.")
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
	ui.Column(c.Key("files-search-controls")).FillWidth().Shrink(0).Gap(design.Sp(1.5)).Children(func() {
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
		if contentMode && m.Tabs != nil {
			if m.Tabs.contentGlobOpen {
				paintContentGlobFilterBar(c, m, colors, size)
			}
			if m.Tabs.contentReplaceOpen {
				paintContentReplaceBar(c, m, colors, size)
			}
		}
	})
}

func paintContentGlobFilterBar(c *ui.Context, m Model, colors theme.Colors, size coss.InputSize) {
	if m.Tabs == nil {
		return
	}
	ui.Column(c.Key("content-glob-bar")).FillWidth().Shrink(0).Gap(design.Sp(1)).Children(func() {
		if coss.Input(c, &m.Tabs.contentIncludeGlob, coss.InputOptions{
			Key:         "content-glob-include",
			Size:        size,
			Label:       label("包含文件", "Files to include"),
			Placeholder: label("包含文件，例如 internal/**/*.go", "Files to include, e.g. internal/**/*.go"),
		}).Changed() {
			c.Invalidate()
		}
		if coss.Input(c, &m.Tabs.contentExcludeGlob, coss.InputOptions{
			Key:         "content-glob-exclude",
			Size:        size,
			Label:       label("排除文件", "Files to exclude"),
			Placeholder: label("排除文件，例如 **/*_test.go", "Files to exclude, e.g. **/*_test.go"),
		}).Changed() {
			c.Invalidate()
		}
	})
}

func paintContentReplaceBar(c *ui.Context, m Model, colors theme.Colors, size coss.InputSize) {
	if m.Tabs == nil {
		return
	}
	query := ""
	if m.Filter != nil {
		query = strings.TrimSpace(*m.Filter)
	}
	var snap workspacefs.ContentSearchSnapshot
	if m.Tabs.ContentSearch != nil {
		snap = m.Tabs.ContentSearch.View()
	}
	activeMatches, _ := countActiveContentMatches(snap, m.Tabs.contentExcludedHits)
	busy := isContentReplaceBusy(m.Tabs)
	canReplace := !m.HostOnly && query != "" && !snap.Busy && snap.Problem == nil && activeMatches > 0 && !busy
	muted := chrome.Color(colors.Muted)

	ui.Column(c.Key("content-replace-bar")).FillWidth().Shrink(0).Gap(design.Sp(1)).Children(func() {
		ui.Row(c.Key("content-replace-row")).FillWidth().Shrink(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				if coss.Input(c, &m.Tabs.contentReplaceQuery, coss.InputOptions{
					Key:         "content-replace-input",
					Size:        size,
					Label:       label("替换为", "Replace with"),
					Placeholder: label("替换为…", "Replace with…"),
					Disabled:    m.HostOnly,
				}).Changed() {
					c.Invalidate()
				}
			})
			replaceBtn := coss.Button(c, label("全部替换", "Replace all"), coss.ButtonOptions{
				Key:      "content-replace-all",
				Variant:  coss.ButtonOutline,
				Size:     coss.ButtonSM,
				Disabled: !canReplace,
			}).Shrink(0)
			if m.HostOnly {
				replaceBtn.Tooltip(label("远端工作区为只读，暂不支持批量替换。", "Remote workspace is read-only; batch replace is unavailable."))
			}
			if replaceBtn.Clicked() {
				openContentReplaceConfirm(m, "")
				c.Invalidate()
			}
			if m.Tabs.contentLastReplace != nil {
				undoBtn := coss.Button(c, label("撤销上次替换", "Undo last replace"), coss.ButtonOptions{
					Key:      "content-replace-undo",
					Variant:  coss.ButtonGhost,
					Size:     coss.ButtonSM,
					Disabled: m.HostOnly || busy,
				}).Shrink(0)
				if undoBtn.Clicked() {
					startContentReplaceUndo(c, m)
				}
			}
		})
		if m.HostOnly {
			ui.Row(c.Key("content-replace-readonly-hint")).FillWidth().Shrink(0).Height(design.Sp(5)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label("远端工作区为只读，暂不支持批量替换。", "Remote workspace is read-only; batch replace is unavailable.")).
					FontSize(theme.InterfaceSize(11)).TextColor(muted).SingleLine()
			})
		}
	})
}

type contentReplaceConfirmState struct {
	open         bool
	onlyPath     string
	query        string
	replacement  string
	options      workspacefs.ContentSearchOptions
	excludedHits map[string]bool
	totalFiles   int
	totalMatches int
	dirtyPaths   []string
	applyToDirty bool
}

func isContentReplaceBusy(tabs *Tabs) bool {
	if tabs == nil || tabs.contentReplaceRunner == nil {
		return false
	}
	return tabs.contentReplaceRunner.View().Busy
}

func dismissContentMatch(tabs *Tabs, hitKey string) {
	if tabs == nil || hitKey == "" {
		return
	}
	if tabs.contentExcludedHits == nil {
		tabs.contentExcludedHits = map[string]bool{}
	}
	tabs.contentExcludedHits[hitKey] = true
}

func countActiveContentMatches(snap workspacefs.ContentSearchSnapshot, excluded map[string]bool) (matches int, files int) {
	for _, g := range snap.Groups {
		fileHits := 0
		for _, m := range g.Matches {
			key := workspacefs.ContentMatchKey(g.Path, m.Line, max(1, m.Column))
			if excluded != nil && excluded[key] {
				continue
			}
			fileHits++
		}
		if fileHits > 0 {
			files++
			matches += fileHits
		}
	}
	return matches, files
}

func collectDirtyAffectedPaths(m Model, targetPaths []string) []string {
	dirtySet := map[string]bool{}
	for _, rel := range targetPaths {
		if m.Tabs != nil && m.Tabs.hasExactDirtyTab(m.WorkspaceRoot, rel) {
			dirtySet[rel] = true
			continue
		}
		if m.HasUnsavedForPath != nil && m.HasUnsavedForPath(rel) {
			dirtySet[rel] = true
		}
	}
	if len(dirtySet) == 0 {
		return nil
	}
	out := make([]string, 0, len(dirtySet))
	for rel := range dirtySet {
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}

func (t *Tabs) hasExactDirtyTab(workspaceRoot, rel string) bool {
	if t == nil || rel == "" || t.Workspaces == nil {
		return false
	}
	w := t.Workspaces[filepath.Clean(workspaceRoot)]
	if w == nil {
		return false
	}
	for _, tab := range w.Open {
		if tab != nil && tab.Path == rel && tab.Dirty() {
			return true
		}
	}
	return false
}

func openContentReplaceConfirm(m Model, onlyPath string) {
	if m.HostOnly || m.Tabs == nil || m.Tabs.ContentSearch == nil || m.Filter == nil {
		return
	}
	query := strings.TrimSpace(*m.Filter)
	if query == "" {
		return
	}
	snap := m.Tabs.ContentSearch.View()
	if snap.Busy || snap.Problem != nil || snap.TotalMatches == 0 {
		return
	}
	var targetPaths []string
	totalMatches := 0
	for _, g := range snap.Groups {
		if onlyPath != "" && g.Path != onlyPath {
			continue
		}
		hits := 0
		for _, match := range g.Matches {
			key := workspacefs.ContentMatchKey(g.Path, match.Line, max(1, match.Column))
			if m.Tabs.contentExcludedHits[key] {
				continue
			}
			hits++
		}
		if hits > 0 {
			targetPaths = append(targetPaths, g.Path)
			totalMatches += hits
		}
	}
	if len(targetPaths) == 0 || totalMatches == 0 {
		return
	}
	excludedCopy := make(map[string]bool, len(m.Tabs.contentExcludedHits))
	maps.Copy(excludedCopy, m.Tabs.contentExcludedHits)
	m.Tabs.contentReplaceConfirm = &contentReplaceConfirmState{
		open:         true,
		onlyPath:     onlyPath,
		query:        query,
		replacement:  m.Tabs.contentReplaceQuery,
		options:      contentSearchOptionsFor(m),
		excludedHits: excludedCopy,
		totalFiles:   len(targetPaths),
		totalMatches: totalMatches,
		dirtyPaths:   collectDirtyAffectedPaths(m, targetPaths),
		applyToDirty: false,
	}
}

func paintContentReplaceDialog(c *ui.Context, m Model) {
	if m.Tabs == nil || m.Tabs.contentReplaceConfirm == nil || !m.Tabs.contentReplaceConfirm.open {
		return
	}
	confirm := m.Tabs.contentReplaceConfirm
	open := confirm.open
	desc := fmt.Sprintf(
		label("将在 %d 个文件中替换 %d 处匹配。", "Will replace %d matches across %d files."),
		confirm.totalFiles, confirm.totalMatches,
	)
	if !isZHLocale() {
		desc = fmt.Sprintf(
			label("将在 %d 个文件中替换 %d 处匹配。", "Will replace %d matches across %d files."),
			confirm.totalMatches, confirm.totalFiles,
		)
	}
	coss.AlertDialog(c, &open, coss.DialogOptions{
		Key:           "content-replace-confirm",
		Title:         label("确认批量替换", "Confirm batch replace"),
		Description:   desc,
		MaxWidth:      460,
		FooterVariant: coss.FooterBare,
		Footer: func() {
			if coss.Button(c, label("取消", "Cancel"), coss.ButtonOptions{
				Variant: coss.ButtonOutline,
				Key:     "content-replace-cancel",
			}).Clicked() {
				open = false
			}
			if coss.Button(c, label("确认替换", "Replace"), coss.ButtonOptions{
				Variant: coss.ButtonDefault,
				Key:     "content-replace-confirm-btn",
			}).Clicked() {
				commitContentReplace(c, m, confirm)
				open = false
			}
		},
	}, func() {
		ui.Column(c).FillWidth().Gap(design.Sp(2)).Children(func() {
			if confirm.onlyPath != "" {
				ui.Text(c, confirm.onlyPath).FontSize(theme.InterfaceSize(12.5)).Bold().TextColor(c.Theme().Text)
			}
			if len(confirm.dirtyPaths) > 0 {
				dirtyList := strings.Join(confirm.dirtyPaths, ", ")
				warn := fmt.Sprintf(
					label("以下文件存在未保存草稿，默认跳过磁盘写入以防止丢失：%s", "The following files have unsaved drafts and are skipped on disk by default: %s"),
					dirtyList,
				)
				coss.Alert(c, "", warn, coss.AlertOptions{Variant: coss.AlertWarning})
				if coss.Checkbox(c, &confirm.applyToDirty, label("同时应用到未保存草稿", "Also apply to unsaved drafts"), coss.CheckOptions{
					Key: "content-replace-apply-dirty",
				}).Changed() {
					c.Invalidate()
				}
			}
		})
	})
	if !open {
		m.Tabs.contentReplaceConfirm = nil
	}
}

func isZHLocale() bool {
	return label("zh", "en") == "zh"
}

func commitContentReplace(c *ui.Context, m Model, confirm *contentReplaceConfirmState) {
	if m.HostOnly || m.Tabs == nil || confirm == nil {
		return
	}
	root := strings.TrimSpace(m.WorkspaceRoot)
	if root == "" {
		return
	}
	skipPaths := make(map[string]bool, len(confirm.dirtyPaths))
	for _, rel := range confirm.dirtyPaths {
		skipPaths[rel] = true
	}

	dirtyApplied := 0
	if confirm.applyToDirty && len(confirm.dirtyPaths) > 0 {
		dirtyApplied = applyReplaceToDirtyTabs(m, confirm)
	}

	req := workspacefs.ContentReplaceRequest{
		Query:        confirm.query,
		Replacement:  confirm.replacement,
		Options:      confirm.options,
		OnlyPath:     confirm.onlyPath,
		ExcludedHits: confirm.excludedHits,
		SkipPaths:    skipPaths,
	}
	if m.Tabs.contentReplaceRunner == nil {
		m.Tabs.contentReplaceRunner = &workspacefs.ContentReplaceRunner{}
	}
	m.Tabs.contentReplaceNotice = ""
	m.Tabs.contentReplaceError = ""
	writer := m.Tabs.LocalTextWriter(m.BindingID, root)
	m.Tabs.contentReplaceRunner.StartReplace(root, req, writer, dirtyApplied, c.Invalidate)
	c.Invalidate()
}

func applyReplaceToDirtyTabs(m Model, confirm *contentReplaceConfirmState) int {
	w := tabsFor(m)
	if w == nil {
		return 0
	}
	dirtySet := make(map[string]bool, len(confirm.dirtyPaths))
	for _, rel := range confirm.dirtyPaths {
		dirtySet[rel] = true
	}
	applied := 0
	for _, tab := range w.Open {
		if tab == nil || !dirtySet[tab.Path] || !tab.Dirty() {
			continue
		}
		tab.syncNativeDraft()
		newDraft, spans, err := workspacefs.ComputeTextReplacements(
			tab.Draft, confirm.query, confirm.replacement, confirm.options, tab.Path, confirm.excludedHits,
		)
		if err != nil || len(spans) == 0 || newDraft == tab.Draft {
			continue
		}
		edits := make([]ui.BufferEdit, 0, len(spans))
		for _, sp := range spans {
			edits = append(edits, ui.BufferEdit{
				Start: sp.RuneStart,
				End:   sp.RuneEnd,
				Text:  sp.Replacement,
			})
		}
		if tab.editBuffer != nil && tab.Editing {
			tab.pendingReplace = &pendingReplaceOp{
				edits:        edits,
				advanceMatch: false,
			}
		} else {
			tab.Draft = newDraft
			if m.SelectedFile != nil && *m.SelectedFile == tab.Path && m.EditDraft != nil {
				*m.EditDraft = newDraft
				tab.syncDraftModel(m.EditDraft)
			}
		}
		tab.findCacheValid = false
		applied++
	}
	return applied
}

func startContentReplaceUndo(c *ui.Context, m Model) {
	if m.HostOnly || m.Tabs == nil || m.Tabs.contentLastReplace == nil {
		return
	}
	if m.Tabs.contentReplaceRunner == nil {
		m.Tabs.contentReplaceRunner = &workspacefs.ContentReplaceRunner{}
	}
	m.Tabs.contentReplaceNotice = ""
	m.Tabs.contentReplaceError = ""
	rec := m.Tabs.contentLastReplace
	writer := m.Tabs.LocalTextWriter(m.BindingID, rec.Root)
	m.Tabs.contentReplaceRunner.StartUndo(rec, writer, c.Invalidate)
	c.Invalidate()
}

func syncContentReplace(m Model) {
	if m.Tabs == nil || m.Tabs.contentReplaceRunner == nil {
		return
	}
	snap, ok := m.Tabs.contentReplaceRunner.ConsumeDone()
	if !ok {
		return
	}
	switch snap.Kind {
	case workspacefs.ContentReplaceOpApply:
		if snap.Err != nil {
			m.Tabs.contentReplaceError = errcopy.Sentence(snap.Err)
		}
		res := snap.ReplaceRes
		for _, f := range res.ReplacedFiles {
			refreshCleanOpenTabAfterBatchWrite(m, f.Path, f.NewText)
		}
		if res.Record != nil {
			m.Tabs.contentLastReplace = res.Record
		}
		m.Tabs.contentReplaceNotice = formatReplaceNotice(res, snap.DirtyDraftApplied)
		if len(res.FailedFiles) > 0 && m.Tabs.contentReplaceError == "" {
			m.Tabs.contentReplaceError = fmt.Sprintf(
				label("%d 个文件写入失败。", "%d files failed to write."),
				len(res.FailedFiles),
			)
		}
		m.Tabs.contentExcludedHits = nil
		m.Tabs.InvalidateSearchIndex()
		if m.Tabs.ContentSearch != nil {
			m.Tabs.ContentSearch.Cancel()
		}

	case workspacefs.ContentReplaceOpUndo:
		if snap.Err != nil {
			m.Tabs.contentReplaceError = errcopy.Sentence(snap.Err)
		}
		res := snap.UndoRes
		for _, f := range res.RestoredFiles {
			refreshCleanOpenTabAfterBatchWrite(m, f.Path, f.OriginalText)
		}
		m.Tabs.contentLastReplace = nil
		m.Tabs.contentReplaceNotice = formatUndoNotice(res)
		if len(res.ConflictPaths) > 0 {
			m.Tabs.contentReplaceError = fmt.Sprintf(
				label("已跳过被外部修改的文件：%s", "Skipped externally modified files: %s"),
				strings.Join(res.ConflictPaths, ", "),
			)
		} else if len(res.FailedFiles) > 0 && m.Tabs.contentReplaceError == "" {
			m.Tabs.contentReplaceError = fmt.Sprintf(
				label("%d 个文件恢复失败。", "%d files failed to restore."),
				len(res.FailedFiles),
			)
		}
		m.Tabs.InvalidateSearchIndex()
		if m.Tabs.ContentSearch != nil {
			m.Tabs.ContentSearch.Cancel()
		}
	}
}

func refreshCleanOpenTabAfterBatchWrite(m Model, rel, newText string) {
	w := tabsFor(m)
	if w == nil {
		return
	}
	tab := findTab(w, rel)
	if tab == nil || tab.Dirty() {
		return
	}
	disposeSave(tab)
	tab.Preview = newText
	tab.Draft = newText
	tab.syncNativeDraft()
	tab.findCacheValid = false
	tab.externalChanged = false
	tab.hasConflict = false
	tab.conflictContent = ""
	tab.conflictTruncated = false
	tab.readBlocked = false
	tab.saveRevision++
	if m.SelectedFile != nil && *m.SelectedFile == rel {
		if m.Preview != nil {
			*m.Preview = newText
		}
		if m.EditDraft != nil {
			*m.EditDraft = newText
			tab.editModelText = newText
		}
	}
}

func formatReplaceNotice(res workspacefs.ContentReplaceResult, dirtyApplied int) string {
	var parts []string
	if len(res.ReplacedFiles) > 0 {
		if isZHLocale() {
			parts = append(parts, fmt.Sprintf("已在 %d 个文件中替换 %d 处匹配", len(res.ReplacedFiles), res.TotalMatches))
		} else {
			parts = append(parts, fmt.Sprintf("Replaced %d matches in %d files", res.TotalMatches, len(res.ReplacedFiles)))
		}
	}
	if dirtyApplied > 0 {
		parts = append(parts, fmt.Sprintf(label("已更新 %d 个未保存草稿", "updated %d unsaved drafts"), dirtyApplied))
	}
	skippedDirty := len(res.SkippedPaths) - dirtyApplied
	if skippedDirty > 0 {
		parts = append(parts, fmt.Sprintf(label("已跳过 %d 个未保存文件", "skipped %d dirty files"), skippedDirty))
	}
	if len(res.SkippedReadOnly) > 0 {
		parts = append(parts, fmt.Sprintf(label("已跳过 %d 个只读文件", "skipped %d read-only files"), len(res.SkippedReadOnly)))
	}
	if len(parts) == 0 {
		return label("未修改任何文件。", "No files were modified.")
	}
	return strings.Join(parts, label("，", "; "))
}

func formatUndoNotice(res workspacefs.ContentUndoResult) string {
	if len(res.RestoredFiles) == 0 && len(res.ConflictPaths) == 0 {
		return label("没有可撤销的替换记录。", "Nothing to undo.")
	}
	if len(res.ConflictPaths) > 0 {
		if isZHLocale() {
			return fmt.Sprintf("已恢复 %d 个文件，跳过 %d 个外部修改文件", len(res.RestoredFiles), len(res.ConflictPaths))
		}
		return fmt.Sprintf("Restored %d files; skipped %d externally modified files", len(res.RestoredFiles), len(res.ConflictPaths))
	}
	return fmt.Sprintf(label("已撤销并恢复 %d 个文件。", "Undid replace and restored %d files."), len(res.RestoredFiles))
}

func paintContentReplaceStatusBanner(c *ui.Context, m Model, muted, border ui.Color) {
	if m.Tabs == nil || (m.Tabs.contentReplaceNotice == "" && m.Tabs.contentReplaceError == "") {
		return
	}
	msg := m.Tabs.contentReplaceNotice
	if m.Tabs.contentReplaceError != "" {
		if msg != "" {
			msg = msg + " · " + m.Tabs.contentReplaceError
		} else {
			msg = m.Tabs.contentReplaceError
		}
	}
	ui.Row(c.Key("content-replace-notice")).FillWidth().Shrink(0).Height(design.Sp(7)).
		Padding(0, design.Sp(3)).Gap(design.Sp(1.5)).AlignItems(ui.Center).
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 0.5, W: r.W, H: 0.5}, border, 0)
		}).Children(func() {
		ui.Text(c, msg).FontSize(theme.InterfaceSize(11)).TextColor(muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if coss.Button(c, "×", coss.ButtonOptions{
			Key:     "content-replace-notice-dismiss",
			Variant: coss.ButtonGhost,
			Size:    coss.ButtonXS,
		}).Shrink(0).Label(label("关闭替换提示", "Dismiss replace notice")).Clicked() {
			m.Tabs.contentReplaceNotice = ""
			m.Tabs.contentReplaceError = ""
			c.Invalidate()
		}
	})
}
