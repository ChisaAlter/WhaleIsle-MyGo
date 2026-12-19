package files

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/egoist/mygo/ui"
	"log"
	"path/filepath"
	"strings"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/planpreview"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

// Tabs owns drafts for all open workspace files for the lifetime of this window.
// Switching tabs/workspaces never discards a draft. Runtime save queues are
// deliberately omitted from recovery; reopening never flushes a draft.
type Tabs struct {
	explorerError                     string
	resourceObserver                  *resourceObserver
	imageReadTab                      *FileTab
	textReader                        *textReadQueue
	readTab                           *FileTab
	readSerial                        uint64
	planRead                          *session.PlanResourceRead
	planReadAddress                   string // runtime-only explicit user-open gate
	planSession                       string
	Plans                             planpreview.Resources
	Preferences                       *PreviewPreferences
	floating                          *floatingPreview
	Workspaces                        map[string]*WorkspaceTabs
	Root                              string
	binding                           string
	boundRoot                         string
	saveWriterRoot, saveWriterBinding string
	saveWriter                        func(string, string) error
	workspaceFSRoot                   string
	workspaceFSBinding                string
	workspaceFS                       *workspacefs.BoundWorkspaceFS
	treeEdit                          *treeEditState
	treeDelete                        *treeDeleteConfirm
	focusedDir                        string
	closeSaving                       bool
	Tree                              *workspacefs.DirectoryTree `json:"-"`
	Search                            *workspacefs.Search        `json:"-"`
	ContentSearch                     *workspacefs.ContentSearch `json:"-"`
	searchMode                        fileSearchMode
	contentCaseSensitive              bool
	contentWholeWord                  bool
	contentRegex                      bool
	contentCollapsed                  map[string]bool
	selectedContentHit                string
}

const maxRecentFilePaths = 50

type WorkspaceTabs struct {
	// AutoRefreshDisabled is opt-out, so new workspaces watch by default.
	AutoRefreshDisabled bool
	Open                []*FileTab
	Active              string
	PendingClose        string
	RecentPaths         []string `json:"recentPaths,omitempty"`
}

func (w *WorkspaceTabs) recordRecent(rel string) {
	if w == nil {
		return
	}
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." || workspacefs.ValidateRelativePath(rel) != nil {
		return
	}
	next := make([]string, 0, min(len(w.RecentPaths)+1, maxRecentFilePaths))
	next = append(next, rel)
	for _, existing := range w.RecentPaths {
		if existing == rel || existing == "" || existing == "." {
			continue
		}
		if len(next) >= maxRecentFilePaths {
			break
		}
		next = append(next, existing)
	}
	w.RecentPaths = next
}

// RecordRecentPath moves rel to the top of the workspace MRU list (capped at 50).
func (t *Tabs) RecordRecentPath(workspaceRoot, rel string) {
	if t == nil || strings.TrimSpace(workspaceRoot) == "" {
		return
	}
	if t.Workspaces == nil {
		t.Workspaces = map[string]*WorkspaceTabs{}
	}
	root := filepath.Clean(workspaceRoot)
	w := t.Workspaces[root]
	if w == nil {
		w = &WorkspaceTabs{}
		t.Workspaces[root] = w
	}
	w.recordRecent(rel)
}

// RecentPaths returns the workspace's MRU relative file paths, most recent first.
// Any currently open tabs not yet in RecentPaths are appended as fallback.
func (t *Tabs) RecentPaths(workspaceRoot string) []string {
	if t == nil || strings.TrimSpace(workspaceRoot) == "" || t.Workspaces == nil {
		return nil
	}
	w := t.Workspaces[filepath.Clean(workspaceRoot)]
	if w == nil {
		return nil
	}
	out := make([]string, 0, len(w.RecentPaths)+len(w.Open))
	seen := make(map[string]bool, len(w.RecentPaths)+len(w.Open))
	add := func(rel string) {
		if rel == "" || rel == "." || seen[rel] || workspacefs.ValidateRelativePath(rel) != nil {
			return
		}
		if len(out) >= maxRecentFilePaths {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	for _, rel := range w.RecentPaths {
		add(rel)
	}
	if w.Active != "" {
		add(w.Active)
	}
	for i := len(w.Open) - 1; i >= 0; i-- {
		if w.Open[i] != nil {
			add(w.Open[i].Path)
		}
	}
	return out
}

// OpenFileStatuses reports open and unsaved-draft relative paths for workspaceRoot.
func (t *Tabs) OpenFileStatuses(workspaceRoot string) (open map[string]bool, dirty map[string]bool) {
	if t == nil || strings.TrimSpace(workspaceRoot) == "" || t.Workspaces == nil {
		return nil, nil
	}
	w := t.Workspaces[filepath.Clean(workspaceRoot)]
	if w == nil || len(w.Open) == 0 {
		return nil, nil
	}
	open = make(map[string]bool, len(w.Open))
	dirty = make(map[string]bool)
	for _, tab := range w.Open {
		if tab == nil || tab.Path == "" {
			continue
		}
		open[tab.Path] = true
		if tab.Dirty() {
			dirty[tab.Path] = true
		}
	}
	return open, dirty
}

type FileTab struct {
	AutoRefreshDisabled                       bool
	externalChanged                           bool
	hasConflict                               bool
	conflictContent                           string
	conflictTruncated                         bool
	document                                  documentSurfaceState
	deliverySource                            *deliveryPreviewSource
	textPage                                  workspacefs.TextPage
	textPaged                                 bool
	tablePage                                 *workspacefs.XLSXPage
	tableRequest                              workspacefs.XLSXPageRequest
	tableCell                                 string
	tableSelectionKind                        string
	tableSelectionIndex                       int
	tableRows                                 ui.ListState
	readID                                    uint64
	readFullPath                              string
	pendingLine                               textReadLine
	readLoading, readBlocked, readResume      bool
	Path, Preview, Draft, Error, Status, Stat string
	Editing                                   bool
	sourceViews                               map[string]*sourceViewState
	sourceWidthText                           string
	sourceWidth                               float32
	sourceWidthValid                          bool
	sourceTextVer                             uint64
	sourceTextLast                            string
	sourceLinesText                           string
	sourceLineSpans                           []sourceLine
	sourceLineStrings                         []string
	sourceRangeKeySig                         string
	sourceLineRich                            [][]ui.Span
	virtualLists                              map[string]*ui.ListState
	findOpen                                  bool
	findReplaceOpen                           bool
	findQuery                                 string
	findReplaceQuery                          string
	findLastQuery                             string
	findCaseSensitive                         bool
	findWholeWord                             bool
	findRegex                                 bool
	findRegexInvalid                          bool
	findMatchIndex                            int
	findScrollPending                         bool
	findFocusPending                          bool
	findReplaceFocusPending                   bool
	findReturnFocusPending                    bool
	findCacheValid                            bool
	findCacheVersion                          uint64
	findCacheQuery                            string
	findCacheFlags                            uint8
	findCacheMatches                          []previewMatch
	findCacheRegexInvalid                     bool
	pendingReplace                            *pendingReplaceOp
	jumpOpen                                  bool
	jumpFocusPending                          bool
	revealMatchStart, revealMatchEnd          int
	revealMatchPending                        bool
	editBuffer                                *ui.TextBuffer
	editBufferVersion                         uint64
	editBufferText, editModelText             string
	RenderedMarkdown                          bool
	selectionText                             string
	selectionStart, selectionEnd              int
	lineDraft                                 string
	revealLine                                int
	image                                     *imagePreview
	markdownImages                            map[string]*markdownImageRead
	imageView                                 imageViewState
	save                                      *workspacefs.SaveQueue
	saveRevision                              uint64
	closeWhenSaved                            bool
	Remote                                    bool
	Truncated                                 bool // incomplete local prefix; persisted with tab recovery
}

func (t *FileTab) Dirty() bool {
	t.syncNativeDraft()
	return t.Draft != t.Preview
}
func label(zh, en string) string {
	return i18n.Pick(zh, en)
}
func tabsFor(m Model) *WorkspaceTabs {
	if m.Tabs == nil {
		return nil
	}
	if m.Tabs.Workspaces == nil {
		m.Tabs.Workspaces = map[string]*WorkspaceTabs{}
	}
	root := filepath.Clean(m.WorkspaceRoot)
	w := m.Tabs.Workspaces[root]
	if w == nil {
		w = &WorkspaceTabs{}
		m.Tabs.Workspaces[root] = w
	}
	return w
}
func findTab(w *WorkspaceTabs, path string) *FileTab {
	if w != nil {
		for _, t := range w.Open {
			if t.Path == path {
				return t
			}
		}
	}
	return nil
}
func capture(m Model) {
	w := tabsFor(m)
	if w == nil || m.SelectedFile == nil {
		return
	}
	t := findTab(w, *m.SelectedFile)
	if t == nil {
		return
	}
	if m.Preview != nil {
		t.Preview = *m.Preview
	}
	if m.EditDraft != nil {
		t.syncDraftModel(m.EditDraft)
	}
	if m.PreviewErr != nil {
		t.Error = *m.PreviewErr
	}
	if m.EditStatus != nil {
		t.Status = *m.EditStatus
	}
	if m.Editing != nil {
		t.Editing = *m.Editing
	}
	if m.StatNote != nil {
		t.Stat = *m.StatNote
	}
}
func restore(m Model, t *FileTab) {
	t.syncNativeDraft()
	t.selectionText = ""
	t.selectionStart, t.selectionEnd = 0, 0
	if m.SelectedFile != nil {
		*m.SelectedFile = t.Path
	}
	if m.Preview != nil {
		*m.Preview = t.Preview
	}
	if m.EditDraft != nil {
		*m.EditDraft = t.Draft
		t.editModelText = t.Draft
	}
	if m.PreviewErr != nil {
		*m.PreviewErr = t.Error
	}
	if m.EditStatus != nil {
		*m.EditStatus = t.Status
	}
	if m.Editing != nil {
		*m.Editing = t.Editing
	}
	if m.StatNote != nil {
		*m.StatNote = t.Stat
	}
}
func prepareTabs(m Model) {
	w := tabsFor(m)
	if w == nil {
		return
	}
	root := filepath.Clean(m.WorkspaceRoot)
	if m.Tabs.Root != root {
		m.Tabs.Root = root
		if t := findTab(w, w.Active); t != nil {
			restore(m, t)
			reloadSelectedFile(m)
		} else {
			restore(m, &FileTab{})
		}
		return
	}
	if m.SelectedFile != nil && *m.SelectedFile == "" && w.Active != "" {
		if active := findTab(w, w.Active); active != nil {
			restore(m, active)
		} else {
			w.Active = ""
		}
	} else if m.SelectedFile != nil && *m.SelectedFile != "" && *m.SelectedFile != w.Active {
		requested := *m.SelectedFile
		if active := findTab(w, w.Active); active != nil {
			restore(m, active)
		}
		selectFile(m, requested)
	}
	capture(m)
}
func selectTab(m Model, path string) bool {
	w := tabsFor(m)
	if w == nil {
		return false
	}
	capture(m)
	if t := findTab(w, path); t != nil {
		if path != w.Active {
			m.Tabs.stopImageRead(false)
			m.Tabs.stopTextRead(true, false)
			pauseSave(findTab(w, w.Active))
		}
		w.Active = path
		w.recordRecent(path)
		restore(m, t)
		applySaveResult(m, t)
		if t.document.enabled && t.document.surface != nil && t.document.surface.Alive() {
			return true
		}
		if !t.textPaged || t.readBlocked || t.readResume {
			reloadSelectedFile(m)
		}
		return true
	}
	return false
}
func rememberTab(m Model, path string) {
	w := tabsFor(m)
	if w == nil {
		return
	}
	w.Active = path
	w.recordRecent(path)
	if findTab(w, path) == nil {
		w.Open = append(w.Open, &FileTab{Path: path})
	}
	capture(m)
}
func closeTab(m Model, path string, discard bool) bool {
	w := tabsFor(m)
	if w == nil {
		return false
	}
	capture(m)
	t := findTab(w, path)
	if t == nil {
		return true
	}
	applySaveResult(m, t)
	if t.save != nil && t.save.View().Running {
		w.PendingClose = path
		setFileStatus(m, label("保存正在进行，草稿保留。请稍候再关闭。", "A save is in progress; draft kept. Wait before closing."))
		return false
	}
	if t.Dirty() && !discard {
		pauseSave(t)
		w.PendingClose = path
		return false
	}
	if m.Tabs != nil && m.Tabs.imageReadTab == t {
		m.Tabs.stopImageRead(false)
	}
	if m.Tabs != nil && m.Tabs.resourceObserver != nil && m.Tabs.resourceObserver.tab == t {
		m.Tabs.stopResourceObserver()
	}
	disposeSave(t)
	t.stopMarkdownImages()
	t.closeDocumentSurface()
	if m.Tabs != nil && m.Tabs.readTab == t {
		m.Tabs.stopTextRead(false, false)
	}
	for i, v := range w.Open {
		if v.Path == path {
			w.Open = append(w.Open[:i], w.Open[i+1:]...)
			break
		}
	}
	w.PendingClose = ""
	if w.Active == path {
		w.Active = ""
		if len(w.Open) > 0 {
			next := w.Open[len(w.Open)-1]
			next.readResume = isAsyncPreviewPath(next.Path) && (!next.textPaged || next.readBlocked || next.readResume)
			w.Active = next.Path
			restore(m, next)
		} else {
			restore(m, &FileTab{})
		}
	}
	return true
}
func saveDraft(m Model) error {
	capture(m)
	if err := checkPreviewComplete(m); err != nil {
		return err
	}
	if m.SelectedFile == nil || m.EditDraft == nil || m.Preview == nil || m.OnSaveEdit == nil {
		return errors.New("no editable file")
	}
	if t := selectedTab(m); t != nil && t.hasConflict {
		return errors.New(label("存在外部修改冲突，请先选择应用磁盘版本或用草稿覆盖磁盘。", "External modification conflict exists. Choose Use disk version or Overwrite disk with draft first."))
	}
	if t := selectedTab(m); t != nil && t.save != nil {
		if t.save.View().Running {
			return errors.New("save already in progress")
		}
		disposeSave(t)
	}
	if err := workspacefs.SaveTextChecked(context.Background(), m.WorkspaceRoot, *m.SelectedFile, *m.Preview, *m.EditDraft, m.OnSaveEdit); err != nil {
		return err
	}
	m.Tabs.InvalidateSearchIndex()
	*m.Preview = *m.EditDraft
	if m.PreviewErr != nil {
		*m.PreviewErr = ""
	}
	if m.EditStatus != nil {
		*m.EditStatus = i18n.T(i18n.KeyFilesSaved)
	}
	capture(m)
	return nil
}

// paintTabs paints the open-file strip: one 28px chip per tab, the active chip
// filled, the close control only while the chip is active or hovered, and the
// trailing control that returns the tree to a browsable listing. Long names
// ellipsize instead of widening the strip.
func paintTabs(c *ui.Context, m Model, fg, muted ui.Color) {
	w := tabsFor(m)
	if w == nil {
		return
	}
	ui.Column(c).Gap(design.Sp(0.5)).Padding(design.Sp(1), design.Sp(2), design.Sp(1), design.Sp(2)).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
			ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
					for _, tab := range append([]*FileTab(nil), w.Open...) {
						paintTabChip(c, m, w, tab, fg, muted)
					}
				})
			})
			paintBrowseButton(c, m, muted)
		})
		paintPendingClose(c, m, w, muted)
	})
}

// paintTabChip paints one 28px tab chip.
func paintTabChip(c *ui.Context, m Model, w *WorkspaceTabs, tab *FileTab, fg, muted ui.Color) {
	// The preview route displays a file through SelectedFile without the tab
	// becoming Active; the original keeps the active tab's close control at
	// rest either way.
	active := w.Active == tab.Path
	if !active && m.SelectedFile != nil && filepath.Clean(*m.SelectedFile) == filepath.Clean(tab.Path) {
		active = true
	}
	dirty := tab.Dirty()
	chip := ui.Row(c.Key("tab-"+tab.Path)).Gap(design.Sp(1.25)).Height(28).MinWidth(80).MaxWidth(170).Radius(design.RadiusSM).Padding(0, design.Sp(2), 0, design.Sp(2.5)).AlignItems(ui.Center).Clip()
	// The chip's face eases between resting, hovered and active over the fast
	// token, so switching tabs and passing the pointer move the fill instead of
	// snapping it.
	chip.Transition(widgets.HoverTransition())
	hovered := chip.Hovered()
	switch {
	case active:
		chip.Background(chrome.FrostInset(fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark), m.SystemDark, c.Theme().SurfaceHover))
	case hovered:
		chip.Background(muted.Alpha(.16))
	}
	textColor := muted
	if active {
		textColor = fg
	}
	chip.Children(func() {
		title := coss.Button(c, "", coss.ButtonOptions{
			Variant: coss.ButtonGhost,
			Label:   tab.Path,
			Content: func() {
				ui.Text(c, filepath.Base(tab.Path)).FontSize(fonttheme.InterfaceSize(13)).TextColor(textColor).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			},
		}).Grow(1).MinWidth(0).Height(26).Padding(0).Background(ui.Transparent)
		if title.Clicked() {
			selectFile(m, tab.Path)
		}
		if dirty {
			accent := chrome.Color(fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark).Accent)
			ui.Box(c).Size(6, 6).Shrink(0).Radius(design.RadiusFull).Background(accent).Tooltip(i18n.T(i18n.KeySurfacesFilesDirty))
		}
		closeLabel := i18n.T(i18n.KeySurfacesFilesClose)
		close := coss.Button(c, "", coss.ButtonOptions{
			Variant: coss.ButtonGhost,
			Label:   closeLabel,
			Content: func() {
				ui.Icon(c, tabCloseIcon).Size(10, 10).TextColor(muted).PassThrough()
			},
		}).Size(18, 18).Shrink(0).Padding(0).Radius(design.RadiusXS).AlignItems(ui.Center).Justify(ui.Center).Tooltip(closeLabel)
		if !active && !hovered && !close.Hovered() && !close.Focused() {
			close.Opacity(0)
		}
		if close.Clicked() {
			closeTab(m, tab.Path, false)
		}
	})
}

// paintBrowseButton is the strip's trailing control. The owner binds OnNewTab to
// its own new-tab flow; the strip only calls it, and stays out of the way when
// the owner binds nothing.
func paintBrowseButton(c *ui.Context, m Model, muted ui.Color) {
	if m.OnNewTab == nil {
		return
	}
	caption := i18n.T(i18n.KeySurfacesFilesOpen)
	control := coss.Button(c, "", coss.ButtonOptions{
		Variant: coss.ButtonGhost,
		Size:    coss.ButtonIconSM,
		Label:   caption,
		Content: func() {
			ui.Icon(c, tabPlusIcon).Size(12, 12).TextColor(muted).PassThrough()
		},
	}).Shrink(0).Radius(design.RadiusMD).Tooltip(caption)
	if control.Clicked() {
		m.OnNewTab()
	}
}

// paintPendingClose shows the unsaved-tab decision for the tab that requested a
// close, instead of a second modal over the editor.
func paintPendingClose(c *ui.Context, m Model, w *WorkspaceTabs, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	if w.PendingClose == "" {
		return
	}
	path := w.PendingClose
	busy := false
	saveErr := ""
	if tab := findTab(w, path); tab != nil {
		if tab.save != nil {
			snap := tab.save.View()
			busy = snap.Running || (tab.closeWhenSaved && snap.Pending)
			if snap.Error != "" {
				saveErr = snap.Error
			}
		}
		if saveErr == "" && tab.Error != "" {
			saveErr = tab.Error
		}
	}
	ui.Text(c, label("有未保存的修改：", "Unsaved changes: ")+path).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	ui.Text(c, FilesLocale("unsaved.body")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	if saveErr != "" {
		ui.Text(c, saveErr).FontSize(fonttheme.InterfaceSize(11)).TextColor(chrome.Color(colors.Danger))
	}
	ui.Row(c).Gap(design.Sp(1)).Children(func() {
		if widgets.Button(c, colors, label("继续编辑", "Keep editing"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Disabled(busy).Clicked() {
			w.PendingClose = ""
		}
		if widgets.Button(c, colors, label("保存并关闭", "Save and close"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}).Disabled(busy).Clicked() {
			if tab := findTab(w, path); tab != nil {
				capture(m)
				if path != w.Active {
					m.Tabs.stopImageRead(false)
					m.Tabs.stopTextRead(true, false)
					pauseSave(findTab(w, w.Active))
					w.Active = path
					restore(m, tab)
					applySaveResult(m, tab)
				}
				tab.Error = ""
			} else {
				selectFile(m, path)
			}
			if err := requestSaveDraft(m); err != nil {
				log.Printf("files save draft: %v", err)
				if m.EditStatus != nil {
					*m.EditStatus = errcopy.Sentence(err)
				}
				if tab := findTab(w, path); tab != nil {
					tab.Error = errcopy.Sentence(err)
				}
			} else if tab := selectedTab(m); tab != nil {
				tab.closeWhenSaved = true
			} else {
				closeTab(m, path, false)
			}
		}
		if widgets.Button(c, colors, label("丢弃", "Discard"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall}).Disabled(busy).Clicked() {
			closeTab(m, path, true)
		}
	})
}

// Export captures tab/draft state for the application recovery store.
func (t *Tabs) Export() ([]byte, error) { return json.Marshal(t) }

// Restore rehydrates drafts without saving them to workspace files.
func (t *Tabs) Restore(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	var restored Tabs
	if err := json.Unmarshal(data, &restored); err != nil {
		return err
	}
	for _, w := range restored.Workspaces {
		if w == nil {
			return errors.New("invalid saved workspace")
		}
		for _, tab := range w.Open {
			if tab == nil || tab.Path == "" {
				return errors.New("invalid saved tab")
			}
			if err := workspacefs.ValidateRelativePath(tab.Path); err != nil {
				return err
			}
		}
		w.PendingClose = ""
		if len(w.RecentPaths) > 0 {
			cleaned := make([]string, 0, min(len(w.RecentPaths), maxRecentFilePaths))
			seen := make(map[string]bool, len(w.RecentPaths))
			for _, rel := range w.RecentPaths {
				rel = strings.TrimSpace(rel)
				if rel == "" || rel == "." || seen[rel] || workspacefs.ValidateRelativePath(rel) != nil {
					continue
				}
				seen[rel] = true
				cleaned = append(cleaned, rel)
				if len(cleaned) >= maxRecentFilePaths {
					break
				}
			}
			w.RecentPaths = cleaned
		}
	}
	restored.Root = ""
	t.Dispose()
	*t = restored
	return nil
}

// Bind cancels obsolete background reads even while the Files pane is hidden.
// Drafts stay attached to their workspace and are never flushed on a switch.
func (t *Tabs) Bind(binding, root string) {
	t.Plans.BindOwner(planpreview.HostOwner(binding))
	if t.binding == binding && t.boundRoot == root {
		return
	}
	t.stopResourceObserver()
	t.stopImageRead(false)
	t.CancelPlanRead()
	t.stopTextRead(true, false)
	if t.Search != nil {
		t.Search.Cancel()
	}
	if t.ContentSearch != nil {
		t.ContentSearch.Cancel()
	}
	t.contentCollapsed = nil
	t.selectedContentHit = ""
	if t.Tree != nil {
		t.Tree.Cancel()
	}
	for _, w := range t.Workspaces {
		if w != nil {
			for _, tab := range w.Open {
				disposeSave(tab)
				tab.closeDocumentSurface()
				tab.pendingLine.reset()
				tab.revealLine = 0
				if isTablePreviewPath(tab.Path) {
					tab.tablePage = nil
					tab.tableRequest = workspacefs.XLSXPageRequest{}
				}
				if isAsyncPreviewPath(tab.Path) {
					tab.readBlocked, tab.readResume = true, true
				}
			}
		}
	}
	t.closeFloatingPreview()
	t.explorerError = ""
	t.saveWriter = nil
	t.workspaceFS = nil
	t.treeEdit = nil
	t.treeDelete = nil
	t.focusedDir = ""
	t.binding, t.boundRoot = binding, root
}

// HasDirtyPath reports whether any open tab under workspaceRoot matching rel
// (or a descendant of rel) has unsaved edits.
func (t *Tabs) HasDirtyPath(workspaceRoot, rel string) bool {
	if t == nil || rel == "" || t.Workspaces == nil {
		return false
	}
	w := t.Workspaces[filepath.Clean(workspaceRoot)]
	if w == nil {
		return false
	}
	for _, tab := range w.Open {
		if tab != nil && pathMatchesOrUnder(tab.Path, rel) && tab.Dirty() {
			return true
		}
	}
	return false
}

// MigrateRenamedPath updates all open tabs, active path, and pending close
// markers under workspaceRoot from oldRel (or oldRel/...) to newRel while
// preserving unsaved drafts and edit state.
func (t *Tabs) MigrateRenamedPath(workspaceRoot, oldRel, newRel string) {
	if t == nil || oldRel == "" || newRel == "" || oldRel == newRel || t.Workspaces == nil {
		return
	}
	w := t.Workspaces[filepath.Clean(workspaceRoot)]
	if w == nil {
		return
	}
	for _, tab := range w.Open {
		if tab == nil {
			continue
		}
		if updated, ok := replacePathPrefix(tab.Path, oldRel, newRel); ok {
			tab.Path = updated
			tab.readFullPath = ""
			disposeSave(tab)
		}
	}
	if updated, ok := replacePathPrefix(w.Active, oldRel, newRel); ok {
		w.Active = updated
	}
	if updated, ok := replacePathPrefix(w.PendingClose, oldRel, newRel); ok {
		w.PendingClose = updated
	}
	if len(w.RecentPaths) > 0 {
		next := make([]string, 0, len(w.RecentPaths))
		seen := make(map[string]bool, len(w.RecentPaths))
		for _, rel := range w.RecentPaths {
			if updated, ok := replacePathPrefix(rel, oldRel, newRel); ok {
				rel = updated
			}
			if rel == "" || seen[rel] {
				continue
			}
			seen[rel] = true
			next = append(next, rel)
		}
		w.RecentPaths = next
	}
}

// CloseDeletedPath closes clean open tabs matching rel (or descendants of rel)
// and retains dirty tabs with a localized status notice so unsaved drafts are
// never silently discarded.
func (t *Tabs) CloseDeletedPath(m Model, rel string) {
	if t == nil || rel == "" || t.Workspaces == nil {
		return
	}
	w := t.Workspaces[filepath.Clean(m.WorkspaceRoot)]
	if w == nil {
		return
	}
	snapshot := append([]*FileTab(nil), w.Open...)
	for _, tab := range snapshot {
		if tab == nil || !pathMatchesOrUnder(tab.Path, rel) {
			continue
		}
		if tab.Dirty() {
			tab.Status = FilesLocale("crud.deletedDraftKept")
			if m.SelectedFile != nil && *m.SelectedFile == tab.Path && m.EditStatus != nil {
				*m.EditStatus = tab.Status
			}
			continue
		}
		closeTab(m, tab.Path, false)
	}
	if len(w.RecentPaths) > 0 {
		kept := w.RecentPaths[:0]
		for _, path := range w.RecentPaths {
			if pathMatchesOrUnder(path, rel) && !t.HasDirtyPath(m.WorkspaceRoot, path) {
				continue
			}
			kept = append(kept, path)
		}
		w.RecentPaths = kept
	}
}

func pathMatchesOrUnder(path, target string) bool {
	if path == "" || target == "" {
		return false
	}
	return path == target || strings.HasPrefix(path, target+"/")
}

func replacePathPrefix(path, oldRel, newRel string) (string, bool) {
	if path == oldRel {
		return newRel, true
	}
	if strings.HasPrefix(path, oldRel+"/") {
		return newRel + path[len(oldRel):], true
	}
	return path, false
}
