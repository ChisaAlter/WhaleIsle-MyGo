package files

import (
	"context"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

type treeEditKind uint8

const (
	treeEditNone treeEditKind = iota
	treeEditCreateFile
	treeEditCreateDir
	treeEditRename
)

type treeEditState struct {
	kind         treeEditKind
	parentRel    string
	targetRel    string
	targetIsDir  bool
	draft        string
	errMsg       string
	focusPending bool
	selectStem   bool
	wasFocused   bool
}

type treeDeleteConfirm struct {
	open       bool
	rel        string
	isDir      bool
	hasEntries bool
	hasUnsaved bool
	errMsg     string
}

func canMutateWorkspace(m Model) bool {
	return !m.HostOnly && m.WorkspaceFS != nil && strings.TrimSpace(m.WorkspaceRoot) != ""
}

func targetDirForCreate(m Model) string {
	if m.Tabs != nil && m.Tabs.focusedDir != "" {
		return m.Tabs.focusedDir
	}
	if m.SelectedFile != nil && *m.SelectedFile != "" {
		if idx := strings.LastIndex(*m.SelectedFile, "/"); idx > 0 {
			return (*m.SelectedFile)[:idx]
		}
	}
	return ""
}

func ensureExpandedAncestors(m Model, rel string) {
	if m.Expanded == nil || rel == "" {
		return
	}
	exp := *m.Expanded
	if exp == nil {
		exp = map[string]bool{}
	}
	parts := strings.Split(rel, "/")
	cur := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		exp[cur] = true
	}
	*m.Expanded = exp
}

func beginTreeCreate(m Model, parentRel string, isDir bool) {
	if !canMutateWorkspace(m) || m.Tabs == nil {
		return
	}
	m.Tabs.explorerError = ""
	if m.Filter != nil && strings.TrimSpace(*m.Filter) != "" {
		*m.Filter = ""
		if m.Tabs.Search != nil {
			m.Tabs.Search.Cancel()
		}
	}
	if parentRel != "" {
		ensureExpandedAncestors(m, parentRel)
	}
	kind := treeEditCreateFile
	if isDir {
		kind = treeEditCreateDir
	}
	m.Tabs.treeEdit = &treeEditState{
		kind:         kind,
		parentRel:    parentRel,
		targetIsDir:  isDir,
		focusPending: true,
	}
}

func beginTreeRename(m Model, rel string, isDir bool) {
	if !canMutateWorkspace(m) || m.Tabs == nil || rel == "" {
		return
	}
	m.Tabs.explorerError = ""
	parentRel := ""
	name := rel
	if idx := strings.LastIndex(rel, "/"); idx >= 0 {
		parentRel = rel[:idx]
		name = rel[idx+1:]
	}
	m.Tabs.treeEdit = &treeEditState{
		kind:         treeEditRename,
		parentRel:    parentRel,
		targetRel:    rel,
		targetIsDir:  isDir,
		draft:        name,
		focusPending: true,
		selectStem:   !isDir,
	}
}

func cancelTreeEdit(m Model) {
	if m.Tabs != nil {
		m.Tabs.treeEdit = nil
	}
}

func stemSelectionEnd(name string, isDir bool) int {
	if isDir {
		return utf8.RuneCountInString(name)
	}
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		return utf8.RuneCountInString(name)
	}
	return utf8.RuneCountInString(name[:dot])
}

func commitTreeEdit(m Model) bool {
	if !canMutateWorkspace(m) || m.Tabs == nil || m.Tabs.treeEdit == nil {
		return false
	}
	edit := m.Tabs.treeEdit
	raw := edit.draft
	if strings.TrimSpace(raw) == "" {
		edit.errMsg = FilesLocale("crud.errEmpty")
		return false
	}

	switch edit.kind {
	case treeEditRename:
		if strings.ContainsAny(raw, `/\`) {
			edit.errMsg = errcopy.Sentence(workspacefs.ErrInvalidPath)
			return false
		}
		newRel := raw
		if edit.parentRel != "" {
			newRel = edit.parentRel + "/" + raw
		}
		if newRel == edit.targetRel {
			m.Tabs.treeEdit = nil
			return true
		}
		if err := m.WorkspaceFS.Rename(edit.targetRel, newRel); err != nil {
			edit.errMsg = errcopy.Sentence(err)
			return false
		}
		applyTreeRenameMigration(m, edit.targetRel, newRel)
		refreshTreeAfterMutation(m)
		m.Tabs.treeEdit = nil
		return true

	case treeEditCreateFile:
		rel := raw
		if edit.parentRel != "" {
			rel = edit.parentRel + "/" + raw
		}
		if err := m.WorkspaceFS.CreateFile(rel); err != nil {
			edit.errMsg = errcopy.Sentence(err)
			return false
		}
		if idx := strings.LastIndex(rel, "/"); idx > 0 {
			ensureExpandedAncestors(m, rel[:idx])
			m.Tabs.focusedDir = rel[:idx]
		}
		refreshTreeAfterMutation(m)
		m.Tabs.treeEdit = nil
		openTreeFile(m, rel)
		return true

	case treeEditCreateDir:
		rel := raw
		if edit.parentRel != "" {
			rel = edit.parentRel + "/" + raw
		}
		if err := m.WorkspaceFS.CreateDir(rel); err != nil {
			edit.errMsg = errcopy.Sentence(err)
			return false
		}
		ensureExpandedAncestors(m, rel)
		m.Tabs.focusedDir = rel
		refreshTreeAfterMutation(m)
		m.Tabs.treeEdit = nil
		return true
	}
	return false
}

func beginTreeDelete(m Model, rel string, isDir bool) {
	if !canMutateWorkspace(m) || m.Tabs == nil || rel == "" {
		return
	}
	m.Tabs.explorerError = ""
	hasEntries := false
	if isDir {
		if m.Tabs.Tree != nil {
			snap := m.Tabs.Tree.Get(rel, nil, nil)
			if len(snap.Entries) > 0 {
				hasEntries = true
			}
		}
		if !hasEntries {
			if entries, err := workspacefs.ListWorkspaceDir(context.Background(), m.WorkspaceRoot, rel); err == nil && len(entries) > 0 {
				hasEntries = true
			}
		}
	}
	hasUnsaved := m.Tabs.HasDirtyPath(m.WorkspaceRoot, rel)
	if !hasUnsaved && m.HasUnsavedForPath != nil {
		hasUnsaved = m.HasUnsavedForPath(rel)
	}
	m.Tabs.treeDelete = &treeDeleteConfirm{
		open:       true,
		rel:        rel,
		isDir:      isDir,
		hasEntries: hasEntries,
		hasUnsaved: hasUnsaved,
	}
}

func commitTreeDelete(m Model) bool {
	if !canMutateWorkspace(m) || m.Tabs == nil || m.Tabs.treeDelete == nil {
		return false
	}
	confirm := m.Tabs.treeDelete
	if err := m.WorkspaceFS.Delete(confirm.rel); err != nil {
		confirm.errMsg = errcopy.Sentence(err)
		return false
	}
	removeExpandedDeleted(m, confirm.rel)
	m.Tabs.CloseDeletedPath(m, confirm.rel)
	if pathMatchesOrUnder(m.Tabs.focusedDir, confirm.rel) {
		m.Tabs.focusedDir = ""
	}
	if m.OnPathDeleted != nil {
		m.OnPathDeleted(confirm.rel)
	}
	refreshTreeAfterMutation(m)
	m.Tabs.treeDelete = nil
	return true
}

func applyTreeRenameMigration(m Model, oldRel, newRel string) {
	migrateExpandedRenamed(m, oldRel, newRel)
	if m.Tabs != nil {
		m.Tabs.MigrateRenamedPath(m.WorkspaceRoot, oldRel, newRel)
	}
	if m.SelectedFile != nil {
		if updated, ok := replacePathPrefix(*m.SelectedFile, oldRel, newRel); ok {
			*m.SelectedFile = updated
		}
	}
	if m.Tabs != nil {
		if updated, ok := replacePathPrefix(m.Tabs.focusedDir, oldRel, newRel); ok {
			m.Tabs.focusedDir = updated
		}
	}
	if m.OnPathRenamed != nil {
		m.OnPathRenamed(oldRel, newRel)
	}
}

// moveTreeEntry atomically moves oldRel into targetDirRel ("" for workspace
// root) using BoundWorkspaceFS.Rename, migrates tabs/expanded/selection state,
// and refreshes the tree and Git status projection.
func moveTreeEntry(m Model, oldRel, targetDirRel string) bool {
	if !canMutateWorkspace(m) || m.Tabs == nil {
		return false
	}
	src := normalizeTreeRel(oldRel)
	dstDir := normalizeTreeRel(targetDirRel)
	if src == "" {
		return false
	}
	base := path.Base(src)
	if base == "" || base == "." || base == "/" {
		return false
	}
	newRel := base
	if dstDir != "" {
		newRel = dstDir + "/" + base
	}
	if newRel == src {
		return false
	}
	if err := m.WorkspaceFS.Rename(src, newRel); err != nil {
		m.Tabs.explorerError = errcopy.Sentence(err)
		return false
	}
	m.Tabs.explorerError = ""
	applyTreeRenameMigration(m, src, newRel)
	if dstDir != "" {
		ensureExpandedAncestors(m, dstDir)
	}
	refreshTreeAfterMutation(m)
	return true
}

func refreshTreeAfterMutation(m Model) {
	if m.Tabs != nil {
		if m.Tabs.Tree != nil {
			m.Tabs.Tree.Refresh()
		}
		m.Tabs.InvalidateSearchIndex()
		if m.Tabs.ContentSearch != nil {
			m.Tabs.ContentSearch.Cancel()
		}
	}
	if m.OnGitStatusMutated != nil && !m.HostOnly {
		m.OnGitStatusMutated()
	}
}

func migrateExpandedRenamed(m Model, oldRel, newRel string) {
	if m.Expanded == nil || *m.Expanded == nil {
		return
	}
	next := make(map[string]bool, len(*m.Expanded))
	for k, v := range *m.Expanded {
		if updated, ok := replacePathPrefix(k, oldRel, newRel); ok {
			next[updated] = v
		} else {
			next[k] = v
		}
	}
	*m.Expanded = next
}

func removeExpandedDeleted(m Model, rel string) {
	if m.Expanded == nil || *m.Expanded == nil {
		return
	}
	for k := range *m.Expanded {
		if pathMatchesOrUnder(k, rel) {
			delete(*m.Expanded, k)
		}
	}
	if m.Tabs != nil && m.Tabs.Tree != nil {
		m.Tabs.Tree.Collapse(rel)
	}
}

func paintInlineEditRow(c *ui.Context, m Model, depth int, colors theme.Colors, muted, accent ui.Color) {
	if m.Tabs == nil || m.Tabs.treeEdit == nil {
		return
	}
	edit := m.Tabs.treeEdit
	placeholder := FilesLocale("crud.newFilePlaceholder")
	inputLabel := FilesLocale("crud.newFile")
	switch edit.kind {
	case treeEditCreateDir:
		placeholder = FilesLocale("crud.newFolderPlaceholder")
		inputLabel = FilesLocale("crud.newFolder")
	case treeEditRename:
		placeholder = FilesLocale("crud.renamePlaceholder")
		inputLabel = FilesLocale("crud.rename")
	}

	ui.Column(c).FillWidth().MinWidth(0).Margin(0, 0, 0, float32(depth*12)).Padding(design.Sp(0.5), design.Sp(2)).Gap(design.Sp(0.5)).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
			if !edit.targetIsDir {
				ui.Box(c).Width(12)
			}
			paintTreeEntryIcon(c, edit.targetIsDir, accent)
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				in := coss.Input(c, &edit.draft, coss.InputOptions{
					Size:        coss.InputSM,
					Key:         "tree-inline-crud-input",
					Label:       inputLabel,
					Placeholder: placeholder,
					Invalid:     edit.errMsg != "",
					Error:       edit.errMsg,
				})
				if in.Changed() && edit.errMsg != "" {
					edit.errMsg = ""
				}
				if edit.focusPending {
					in.Focus()
					if edit.selectStem {
						in.SetTextSelection(0, stemSelectionEnd(edit.draft, edit.targetIsDir))
					}
					edit.focusPending = false
				}
				if !in.Composing() && in.Submitted() {
					commitTreeEdit(m)
					return
				}
				if !in.Composing() && in.Shortcut(0, ui.KeyEscape) {
					cancelTreeEdit(m)
					return
				}
				focused := in.Focused()
				if focused {
					edit.wasFocused = true
				} else if edit.wasFocused && !edit.focusPending && edit.errMsg == "" {
					cancelTreeEdit(m)
				}
			})
		})
		if edit.errMsg != "" {
			ui.Text(c, edit.errMsg).FontSize(theme.InterfaceSize(11)).TextColor(chrome.Color(colors.Danger)).Padding(0, design.Sp(2), 0, design.Sp(5))
		} else {
			ui.Text(c, FilesLocale("crud.inlineHint")).FontSize(theme.InterfaceSize(10)).TextColor(muted).Padding(0, design.Sp(2), 0, design.Sp(5))
		}
	})
}

func paintTreeDeleteDialog(c *ui.Context, m Model) {
	if m.Tabs == nil || m.Tabs.treeDelete == nil || !m.Tabs.treeDelete.open {
		return
	}
	confirm := m.Tabs.treeDelete
	title := FilesLocale("crud.deleteFileTitle")
	if confirm.isDir {
		title = FilesLocale("crud.deleteFolderTitle")
	}
	open := confirm.open
	coss.AlertDialog(c, &open, coss.DialogOptions{
		Key:           "tree-delete-confirm",
		Title:         title,
		Description:   FilesLocale("crud.deleteDesc"),
		MaxWidth:      440,
		FooterVariant: coss.FooterBare,
		Footer: func() {
			if coss.Button(c, FilesLocale("crud.deleteCancel"), coss.ButtonOptions{
				Variant: coss.ButtonOutline,
				Key:     "tree-delete-cancel",
			}).Clicked() {
				open = false
			}
			if coss.Button(c, FilesLocale("crud.deleteConfirm"), coss.ButtonOptions{
				Variant: coss.ButtonDestructive,
				Key:     "tree-delete-confirm-btn",
			}).Clicked() {
				if commitTreeDelete(m) {
					open = false
				}
			}
		},
	}, func() {
		ui.Column(c).FillWidth().Gap(design.Sp(2)).Children(func() {
			ui.Text(c, confirm.rel).FontSize(theme.InterfaceSize(12.5)).Bold().TextColor(c.Theme().Text)
			if confirm.isDir && confirm.hasEntries {
				coss.Alert(c, "", FilesLocale("crud.deleteNonEmptyWarn"), coss.AlertOptions{Variant: coss.AlertWarning})
			}
			if confirm.hasUnsaved {
				coss.Alert(c, "", FilesLocale("crud.deleteUnsavedWarn"), coss.AlertOptions{Variant: coss.AlertWarning})
			}
			if confirm.errMsg != "" {
				coss.Alert(c, "", confirm.errMsg, coss.AlertOptions{Variant: coss.AlertError})
			}
		})
	})
	if !open {
		m.Tabs.treeDelete = nil
	}
}
