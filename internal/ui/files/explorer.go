package files

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// viewExplorer is the ordinary Files resource. It intentionally does not prepare
// preview tabs, resume an editor or mount a second set of resource chips.
func viewExplorer(c *ui.Context, m Model) {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	fg, muted, border := chrome.Color(colors.FG), chrome.Color(colors.Muted), chrome.Color(colors.Border)
	root := strings.TrimSpace(m.WorkspaceRoot)
	if m.Tabs != nil && root != "" {
		if m.Tabs.Tree == nil {
			m.Tabs.Tree = &workspacefs.DirectoryTree{}
		}
		if m.Tabs.Search == nil {
			m.Tabs.Search = &workspacefs.Search{}
		}
		if m.Tabs.ContentSearch == nil {
			m.Tabs.ContentSearch = &workspacefs.ContentSearch{}
		}
		m.Tabs.Tree.EnsureHostOnly(m.BindingID, root, m.HostOnly)
		m.Tabs.Tree.Observe(watchDirectoryWithSearchInvalidation(m.Tabs, m.WatchRemoteContext), !tabsFor(m).AutoRefreshDisabled)
	}
	explorer := ui.Column(c.Key("files-explorer")).Fill().MinWidth(0).MinHeight(0).Background(ui.Transparent).Label(label("文件面板", "Files panel"))
	searchOptions := ui.Local(explorer, "workspace-search-options:"+m.BindingID, func() searchOptionsState { return searchOptionsState{} })
	explorer.Children(func() {
		if root == "" {
			ui.Text(c, i18n.T(i18n.KeyFilesNoWorkspace)).FontSize(theme.InterfaceSize(12)).TextColor(muted).Padding(design.Sp(3))
			return
		}
		// Top toolbar row: Files / Content mode switch beside new/refresh/options actions.
		topBar := ui.Row(c).FillWidth().Shrink(0).Padding(design.Sp(2), design.Sp(3), 0, design.Sp(3)).Gap(design.Sp(2)).AlignItems(ui.Center).Radius(design.RadiusMD)
		wireTreeDropTarget(c, m, topBar, "", chrome.Color(colors.Accent), false)
		topBar.Children(func() {
			paintFileSearchModeSwitch(c, m, colors)
			ui.Box(c).Grow(1).MinWidth(0)
			canMutate := canMutateWorkspace(m)
			newFileBtn := previewTool(c, "tree-new-file", FilesLocale("crud.newFile"), previewNewFileIcon, muted).Disabled(!canMutate || m.Tabs == nil)
			if m.HostOnly {
				newFileBtn.Tooltip(FilesLocale("crud.remoteReadOnly"))
			}
			if newFileBtn.Clicked() {
				beginTreeCreate(m, targetDirForCreate(m), false)
			}
			newFolderBtn := previewTool(c, "tree-new-folder", FilesLocale("crud.newFolder"), previewNewFolderIcon, muted).Disabled(!canMutate || m.Tabs == nil)
			if m.HostOnly {
				newFolderBtn.Tooltip(FilesLocale("crud.remoteReadOnly"))
			}
			if newFolderBtn.Clicked() {
				beginTreeCreate(m, targetDirForCreate(m), true)
			}
			if previewTool(c, "tree-refresh", label("刷新文件树", "Refresh files"), previewReloadIcon, muted).Disabled(m.Tabs == nil).Clicked() {
				m.Tabs.Tree.Refresh()
				m.Tabs.InvalidateSearchIndex()
				if m.Tabs.ContentSearch != nil {
					m.Tabs.ContentSearch.Cancel()
				}
				m.Tabs.explorerError = ""
			}
			previewTool(c, "tree-options", label("文件树选项", "Files options"), previewChevronIcon, muted).Menu(func(menu *ui.Menu) {
				if m.SearchOptions != nil && menu.Item(label("搜索选项…", "Search options…")).Checked(searchOptions.open).Chosen() {
					searchOptions.open = !searchOptions.open
				}
				if menu.Item(label("复制工作区路径", "Copy workspace path")).Chosen() {
					mygo.Clipboard.WriteText(root)
				}
				if m.OnReveal != nil && menu.Item(label("在文件管理器中显示", "Show in folder")).Chosen() {
					m.OnReveal(root)
				}
				if w := tabsFor(m); w != nil {
					if menu.Item(label("自动刷新文件树", "Auto-refresh files")).Checked(!w.AutoRefreshDisabled).Chosen() {
						w.AutoRefreshDisabled = !w.AutoRefreshDisabled
						m.Tabs.Tree.Observe(watchDirectoryWithSearchInvalidation(m.Tabs, m.WatchRemoteContext), !w.AutoRefreshDisabled)
					}
				}
			})
		})
		if m.Filter != nil {
			ui.Box(c).FillWidth().Shrink(0).Padding(design.Sp(2), design.Sp(3), 0, design.Sp(3)).Children(func() {
				paintSearchInputRow(c, m, colors, coss.InputMD)
			})
		}
		filter := ""
		if m.Filter != nil {
			filter = strings.TrimSpace(*m.Filter)
		}
		if m.Tabs != nil && m.Tabs.explorerError != "" {
			ui.Text(c, m.Tabs.explorerError).FontSize(theme.InterfaceSize(12)).TextColor(chrome.Color(colors.Danger)).Padding(design.Sp(1), design.Sp(3))
		}
		paintFileSearchOptions(c, m, searchOptions, fg, muted)
		if isContentSearchMode(m) {
			ensureContentSearch(c, m, root, filter)
			paintContentSearchSummary(c, m, filter, muted, border)
		} else {
			ensureFileSearch(c, m, root, filter)
		}
		paintVirtualizedFileTree(c, m, root, filter, false, fg, muted, chrome.Color(colors.Accent))
		paintTreeDeleteDialog(c, m)
	})
}

func openTreeFile(m Model, path string) {
	if !m.TreeOnly {
		selectFile(m, path)
		return
	}
	problem := label("文件资源入口未连接", "File resource opener is unavailable")
	if m.OnOpenResource != nil {
		if err := m.OnOpenResource(path); err != nil {
			problem = errcopy.Sentence(err)
		} else {
			problem = ""
		}
	}
	if m.Tabs != nil {
		m.Tabs.explorerError = problem
	}
}
