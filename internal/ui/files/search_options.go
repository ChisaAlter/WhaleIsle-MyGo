package files

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// WorkspaceSearchOptions binds this mounted Files resource to the Store's read
// receipt and same-Host/root preferences. The legacy generic tree lister stays
// a separate path; it cannot silently take over a failed Host search.
type WorkspaceSearchOptions struct {
	Generation uint64
	Find       workspacefs.RemoteWorkspaceFileSearch
	Read       func() config.WorkspaceFileSearchPreferences
	Save       func(config.WorkspaceFileSearchPreferences) bool
}

type searchOptionsState struct {
	open    bool
	input   string
	problem string
}

// InvalidateSearchIndex drops cached file search indexes and scoped search
// results after workspace refreshes, directory watch notifications, or writes.
func (t *Tabs) InvalidateSearchIndex() {
	if t != nil && t.Search != nil {
		t.Search.InvalidateIndex()
	}
}

func watchDirectoryWithSearchInvalidation(tabs *Tabs, watch workspacefs.RemoteDirectoryWatcher) workspacefs.RemoteDirectoryWatcher {
	if watch == nil {
		return nil
	}
	return func(ctx context.Context, rel string, changed func()) error {
		return watch(ctx, rel, func() {
			tabs.InvalidateSearchIndex()
			if changed != nil {
				changed()
			}
		})
	}
}

func ensureFileSearch(c *ui.Context, m Model, root, query string) {
	if m.Tabs == nil || m.Tabs.Search == nil {
		return
	}
	if source := m.SearchOptions; source != nil {
		if query == "" {
			m.Tabs.Search.EnsureHostOnly(m.BindingID, root, query, nil, nil, m.HostOnly)
			return
		}
		prefs := source.Read()
		m.Tabs.Search.EnsureScoped(m.BindingID, root, source.Generation, session.WorkspaceFileSearchRequest(query, prefs), source.Find, c.Invalidate)
		return
	}
	m.Tabs.Search.EnsureHostOnly(m.BindingID, root, query, m.ListRemoteContext, c.Invalidate, m.HostOnly)
}

// QuickOpenState owns the dialog visibility, query text, localized error state,
// and an independent workspacefs.Search instance so Quick Open never clobbers
// the right-hand file explorer's filter state.
type QuickOpenState struct {
	Open   bool
	Query  string
	Error  string
	Search workspacefs.Search
}

// Show opens the Quick Open overlay with a clean query and error state.
func (s *QuickOpenState) Show() {
	if s == nil {
		return
	}
	s.Open = true
	s.Query = ""
	s.Error = ""
}

// Close dismisses the Quick Open overlay.
func (s *QuickOpenState) Close() {
	if s == nil {
		return
	}
	s.Open = false
	s.Error = ""
}

// QuickOpenModel binds the Quick Open overlay to workspace search, MRU tabs,
// open/dirty indicators, and file/line opening callbacks.
type QuickOpenModel struct {
	State             *QuickOpenState
	Tabs              *Tabs
	BindingID         string
	WorkspaceRoot     string
	HostOnly          bool
	ListRemoteContext workspacefs.RemoteDirectoryLister
	SearchOptions     *WorkspaceSearchOptions
	ActiveFile        string
	OpenFiles         map[string]bool
	DirtyFiles        map[string]bool
	OnOpenFile        func(relPath string, line int) error
	OnJumpLine        func(line int) error
}

func ensureQuickOpenSearch(c *ui.Context, m QuickOpenModel, root, query string) {
	if m.State == nil {
		return
	}
	if query == "" || root == "" {
		m.State.Search.EnsureHostOnly(m.BindingID, root, "", nil, nil, m.HostOnly)
		return
	}
	if source := m.SearchOptions; source != nil {
		prefs := source.Read()
		m.State.Search.EnsureScoped(m.BindingID, root, source.Generation, session.WorkspaceFileSearchRequest(query, prefs), source.Find, c.Invalidate)
		return
	}
	m.State.Search.EnsureHostOnly(m.BindingID, root, query, m.ListRemoteContext, c.Invalidate, m.HostOnly)
}

func quickOpenScorePath(rel, query string) (int, bool) {
	return workspacefs.ScoreFileSearch(rel, query)
}

func quickOpenValidRelPath(rel string) bool {
	return workspacefs.ValidateRelativePath(rel) == nil
}

func saveSearchPreference(source *WorkspaceSearchOptions, state *searchOptionsState, prefs config.WorkspaceFileSearchPreferences) bool {
	state.problem = ""
	if source.Save == nil || !source.Save(prefs) {
		state.problem = label("无法保存。请重新打开当前工作区的搜索选项。", "Could not save. Reopen search options for the current workspace.")
		return false
	}
	return true
}

func paintFileSearchOptions(c *ui.Context, m Model, state *searchOptionsState, fg, muted ui.Color) {
	source := m.SearchOptions
	if source == nil || !state.open {
		return
	}
	prefs := source.Read()
	rules := prefs.RuleList()
	ui.Column(c.Key("workspace-file-search-options")).FillWidth().Shrink(0).MinWidth(0).
		Padding(design.Sp(2), design.Sp(3)).Gap(design.Sp(1.5)).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
			ui.Text(c, label("搜索选项", "Search options")).FontSize(theme.InterfaceSize(12)).Bold().TextColor(fg).Grow(1).MinWidth(0)
			closeLabel := label("关闭搜索选项", "Close search options")
			if previewTool(c, "files-close-search-options", closeLabel, coss.IconX.SVG(), muted).Clicked() {
				*state = searchOptionsState{}
			}
		})
		hidden, respect := prefs.IncludeHidden, !prefs.IgnoreGitignore
		if coss.Checkbox(c, &hidden, label("包含隐藏项", "Include hidden entries"), coss.CheckOptions{Disabled: source.Save == nil}).Changed() {
			next := source.Read()
			next.IncludeHidden = hidden
			saveSearchPreference(source, state, next)
		}
		if coss.Checkbox(c, &respect, label("遵循 .gitignore", "Respect .gitignore"), coss.CheckOptions{Disabled: source.Save == nil}).Changed() {
			next := source.Read()
			next.IgnoreGitignore = !respect
			saveSearchPreference(source, state, next)
		}
		ui.Text(c, label("按名称或工作区相对路径排除。版本控制元数据始终隐藏。", "Exclude by name or workspace-relative path. Version-control metadata stays hidden.")).
			FontSize(theme.InterfaceSize(11)).TextColor(muted).Wrap()
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(2)).Children(func() {
			input := coss.Input(c, &state.input, coss.InputOptions{Key: "file-search-exclusion-input", Size: coss.InputSM,
				Label: label("排除路径", "Exclusion path"), Placeholder: label("路径或文件名", "Path or file name"),
				Disabled: source.Save == nil}).Grow(1).MinWidth(0)
			add := coss.Button(c, label("添加", "Add"), coss.ButtonOptions{Key: "add-exclusion-rule", Size: coss.ButtonSM,
				Variant: coss.ButtonOutline, Disabled: source.Save == nil || strings.TrimSpace(state.input) == ""}).Shrink(0)
			if !input.Composing() && (input.Submitted() || add.Clicked()) && source.Save != nil {
				addFileSearchRule(source, state)
			}
		})
		ui.Scroll(c.Key("file-search-exclusion-list")).Height(design.Sp(24)).FillWidth().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
				for _, rule := range rules {
					showFileSearchRule(c.Key(rule.Path), source, state, rule, muted)
				}
			})
		})
		if coss.Button(c, label("恢复搜索默认值", "Restore search defaults"), coss.ButtonOptions{Key: "restore-file-search-defaults",
			Size: coss.ButtonSM, Variant: coss.ButtonGhost, Disabled: source.Save == nil}).Shrink(0).Clicked() {
			if saveSearchPreference(source, state, config.WorkspaceFileSearchPreferences{}) {
				state.input = ""
			}
		}
		if state.problem != "" {
			ui.Text(c, state.problem).FontSize(theme.InterfaceSize(11)).TextColor(fg).Wrap()
		}
	})
}

func addFileSearchRule(source *WorkspaceSearchOptions, state *searchOptionsState) {
	path, ok := config.WorkspaceSearchRulePath(state.input)
	if !ok {
		state.problem = label("请输入名称或相对路径，不要使用通配符。", "Enter a name or relative path without wildcards.")
		return
	}
	prefs := source.Read()
	rules := slices.DeleteFunc(prefs.RuleList(), func(r config.WorkspaceSearchRule) bool { return r.Path == path })
	if len(rules) >= config.WorkspaceSearchRuleLimit {
		state.problem = fmt.Sprintf(label("排除项目已满（%d 条）。", "Exclusion list is full (%d rules)."), config.WorkspaceSearchRuleLimit)
		return
	}
	prefs.Rules = append([]config.WorkspaceSearchRule{{Path: path, Enabled: true}}, rules...)
	if saveSearchPreference(source, state, prefs) {
		state.input = ""
	}
}

func showFileSearchRule(c *ui.Context, source *WorkspaceSearchOptions, state *searchOptionsState, rule config.WorkspaceSearchRule, muted ui.Color) {
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1)).Children(func() {
		checked := rule.Enabled
		changed := coss.Checkbox(c, &checked, rule.Path, coss.CheckOptions{Disabled: source.Save == nil}).
			MinWidth(0).Grow(1).Changed()
		removeLabel := fmt.Sprintf(label("移除排除项 %s", "Remove exclusion %s"), rule.Path)
		remove := previewTool(c, "remove-exclusion", removeLabel, coss.IconX.SVG(), muted).Disabled(source.Save == nil).Clicked()
		if !changed && !remove {
			return
		}
		next := source.Read()
		next.Rules = next.RuleList()
		if remove {
			next.Rules = slices.DeleteFunc(next.Rules, func(r config.WorkspaceSearchRule) bool { return r.Path == rule.Path })
		} else {
			for j, r := range next.Rules {
				if r.Path == rule.Path {
					next.Rules[j].Enabled = checked
					break
				}
			}
		}
		saveSearchPreference(source, state, next)
	})
}

func openSearchDirectory(m Model, rel string) {
	if m.Expanded == nil || m.Filter == nil {
		return
	}
	if *m.Expanded == nil {
		*m.Expanded = make(map[string]bool)
	}
	path := ""
	for _, part := range strings.Split(rel, "/") {
		if path == "" {
			path = part
		} else {
			path += "/" + part
		}
		(*m.Expanded)[path] = true
	}
	*m.Filter = ""
}

func visibleSearchProblem(err error) string {
	if errors.Is(err, workspacefs.ErrSearchUnavailable) {
		return label("当前 Host 不支持工作区搜索。仍可浏览文件树。", "This Host cannot search the workspace. You can still browse the file tree.")
	}
	return label("未能搜索工作区。请刷新并重试。", "The workspace search failed. Refresh and try again.")
}
