package files

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/filelink"
	"whaleisle/internal/ui/i18n"
)

type treeCopies struct{ relative, absolute, reference string }

// Match deferred native menu choices to the same active resource generation.
// The reference already scopes the row to its Host/session/workspace path.
type treeFileKey struct {
	reference filelink.Reference
	active    previewToolbarOwner
}

func treeFileRowKey(m Model, path string) treeFileKey {
	var active previewToolbarOwner
	if m.SelectedFile != nil && *m.SelectedFile == path {
		active = previewToolbarOwnerFor(m, path)
	}
	return treeFileKey{workspaceReference(m, path), active}
}

// Copying a path is lexical, like FilesPanel.absoluteOf, and works for Host
// workspaces whose filesystem is not mounted on the native client's computer.
func treePathCopies(m Model, path string) (treeCopies, bool) {
	reference, ok := filelink.Serialize(path)
	if !ok || strings.TrimSpace(m.WorkspaceRoot) == "" {
		return treeCopies{}, false
	}
	root := strings.TrimRight(strings.ReplaceAll(m.WorkspaceRoot, `\`, "/"), "/")
	return treeCopies{path, root + "/" + path, reference}, true
}

func revealTreePath(m Model, path string) {
	values, ok := treePathCopies(m, path)
	if !ok || m.OnReveal == nil {
		return
	}
	if m.ListRemoteContext != nil {
		// session/openWorkspacePath resolves relative paths against the Host
		// process, not the selected workspace, so pass the Client-resolved path.
		m.OnReveal(values.absolute)
		return
	}
	full, err := workspacefs.JoinRoot(m.WorkspaceRoot, path)
	if err != nil {
		setFileError(m, err)
		return
	}
	m.OnReveal(full)
}

func treePathCopyMenu(menu *ui.Menu, m Model, path string) bool {
	values, ok := treePathCopies(m, path)
	if !ok {
		return false
	}
	if menu.Item(label("复制引用", "Copy reference")).Chosen() {
		mygo.Clipboard.WriteText(values.reference)
	}
	if menu.Item(label("复制相对路径", "Copy relative path")).Chosen() {
		mygo.Clipboard.WriteText(values.relative)
	}
	if menu.Item(label("复制绝对路径", "Copy absolute path")).Chosen() {
		mygo.Clipboard.WriteText(values.absolute)
	}
	if m.OnReveal != nil && menu.Item(label("在文件管理器中显示", "Show in folder")).Chosen() {
		revealTreePath(m, path)
	}
	return true
}

// Tree path actions share a context menu; occasional copy actions do not
// consume every file row's width. Directories do not need a preview tab.
func treeDirectoryMenu(m Model, path string) func(*ui.Menu) {
	return func(menu *ui.Menu) {
		if _, ok := treePathCopies(m, path); !ok {
			return
		}
		mutable := canMutateWorkspace(m)
		if mutable {
			if menu.Item(FilesLocale("crud.newFileMenu")).Chosen() {
				beginTreeCreate(m, path, false)
			}
			if menu.Item(FilesLocale("crud.newFolderMenu")).Chosen() {
				beginTreeCreate(m, path, true)
			}
			if menu.Item(FilesLocale("crud.rename")).Chosen() {
				beginTreeRename(m, path, true)
			}
			menu.Separator()
		}
		treePathCopyMenu(menu, m, path)
		if mutable {
			menu.Separator()
			if menu.Item(FilesLocale("crud.delete")).Danger(true).Chosen() {
				beginTreeDelete(m, path, true)
			}
		}
	}
}

func treeFileMenu(m Model, path string) func(*ui.Menu) {
	return func(menu *ui.Menu) {
		if _, ok := treePathCopies(m, path); !ok {
			return
		}
		mutable := canMutateWorkspace(m)
		if mutable {
			if menu.Item(FilesLocale("crud.rename")).Chosen() {
				beginTreeRename(m, path, false)
			}
			menu.Separator()
		}
		treePathCopyMenu(menu, m, path)
		if m.OnOpenDoc != nil && menu.Item(i18n.T(i18n.KeyFilesOpenExternal)).Chosen() {
			withToolbarPath(m, path, textPreviewPath(m, path), func(full string) { m.OnOpenDoc(full, workspacefs.ClassifyDoc(path), false) })
		}
		if m.SelectedFile == nil || *m.SelectedFile != path {
			previewEditorMenu(menu, m, path)
		}
		previewContextActions(menu, m, path)
		if mutable {
			menu.Separator()
			if menu.Item(FilesLocale("crud.delete")).Danger(true).Chosen() {
				beginTreeDelete(m, path, false)
			}
		}
	}
}

func paintTreeTwist(c *ui.Context, expanded bool, ink ui.Color) {
	twist := ui.Box(c).Width(12).Height(12).Draw(func(p *ui.Painter, r ui.Rect) {
		path := &ui.Path{}
		path.MoveTo(r.X+4, r.Y+3)
		path.LineTo(r.X+7, r.Y+6)
		path.LineTo(r.X+4, r.Y+9)
		p.StrokePath(path, 1.2, ink)
	})
	// FileTree.module.css: the one chevron rotates 90deg on open under the
	// fast ease-in-out transform transition.
	target := float32(0)
	if expanded {
		target = 1
	}
	turn := twist.AnimateWith("turn", target, 100*time.Millisecond, ui.EaseInOut)
	twist.Rotate(90 * turn)
}

func paintTreeReferenceButton(c *ui.Context, m Model, row ui.Element, path string, muted ui.Color) {
	if m.OnReferenceFile == nil {
		return
	}
	button := coss.Button(c, "", coss.ButtonOptions{
		Variant:  coss.ButtonGhost,
		Key:      "tree-reference",
		Label:    label("引用文件 ", "Reference file ") + path,
		Disabled: !m.CanAddToChat,
		Content: func() {
			ui.Text(c, "@").FontSize(12).TextColor(muted)
		},
	}).Tooltip(label("引用此文件到对话", "Reference file in chat")).Width(20).Height(20).Margin(0, design.Sp(1), 0, 0).Radius(design.RadiusLG).Padding(0)
	if !row.Hovered() && !row.FocusWithin() && !button.Focused() {
		button.Opacity(0)
	}
	if button.Clicked() {
		if err := m.OnReferenceFile(workspaceReference(m, path)); err != nil {
			setFileError(m, err)
		} else {
			setFileStatus(m, label("文件引用已插入对话草稿", "File reference inserted into chat draft"))
		}
	}
}

func paintTreeEntryIcon(c *ui.Context, folder bool, ink ui.Color) {
	ui.Box(c).Width(14).Height(14).Draw(func(p *ui.Painter, r ui.Rect) {
		path := &ui.Path{}
		if folder {
			path.MoveTo(r.X+1, r.Y+4)
			path.LineTo(r.X+5, r.Y+4)
			path.LineTo(r.X+6, r.Y+6)
			path.LineTo(r.X+13, r.Y+6)
			path.LineTo(r.X+13, r.Y+12)
			path.LineTo(r.X+1, r.Y+12)
			path.Close()
		} else {
			path.MoveTo(r.X+4, r.Y+4)
			path.LineTo(r.X+1, r.Y+7)
			path.LineTo(r.X+4, r.Y+10)
			path.MoveTo(r.X+10, r.Y+4)
			path.LineTo(r.X+13, r.Y+7)
			path.LineTo(r.X+10, r.Y+10)
			path.MoveTo(r.X+8, r.Y+3)
			path.LineTo(r.X+6, r.Y+11)
		}
		p.StrokePath(path, 1, ink)
	})
}
