package remote

import (
	"path/filepath"
	"strings"
	"time"
	"whaleisle/internal/errcopy"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

type FileWorkspaceState struct {
	Files   *remotestore.Files
	Editor  FileEditor
	visible bool
}

func NewFileWorkspaceState() *FileWorkspaceState {
	return &FileWorkspaceState{Files: remotestore.NewFiles()}
}
func (s *FileWorkspaceState) Dirty() bool { return s != nil && s.Files != nil && s.Files.HasDirty() }
func (s *FileWorkspaceState) PreflightDirtyForClose() error {
	if s == nil || s.Files == nil {
		return nil
	}
	return s.Files.PreflightDirtyForClose()
}
func (s *FileWorkspaceState) SaveDirtyForClose() error {
	if s == nil || s.Files == nil {
		return nil
	}
	return s.Files.SaveDirtyForClose()
}
func (s *FileWorkspaceState) CheckDirtyForClose() (bool, error) {
	if s == nil || s.Files == nil {
		return true, nil
	}
	return s.Files.CheckDirtyForClose()
}
func (s *FileWorkspaceState) Suspend() {
	if s != nil && s.Files != nil {
		s.Files.Suspend()
		s.visible = false
	}
}

// FileWorkspace contributes only an authoritatively resolved remote session.
// State is retained by the native pane occurrence, so two panes opening
// the same path do not share edit pointers, close dialogs or resource selection.
func FileWorkspace(c *ui.Context, m Model) bool {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	anchor := ui.Column(c.Key("remote-file-workspace"))
	state := m.FileWorkspace
	if state == nil || state.Files == nil {
		return false
	}
	wasVisible := state.visible
	state.visible = true
	state.Files.BindSession(m.FileClient, m.FileSessionID, m.FileCwd, m.FileCurrent, m.OnInvalidate)
	if m.FileClient == nil || m.FileSessionID == "" || !m.HarnessReady || !m.RemoteWorkspaceEnabled {
		state.Suspend()
		return false
	}
	// A scratch session has no folder to mirror. Asking the Host to resolve one
	// returned a 404 JSON error and left the right pane with a retry button; show
	// the real reason instead of a failing remote call.
	cwd := strings.TrimSpace(m.FileCwd)
	if cwd == "" || strings.EqualFold(filepath.Base(filepath.Clean(cwd)), "no-workspace") {
		anchor.Grow(1).FillWidth().MinHeight(0).Padding(design.Sp(3), design.Sp(4), design.Sp(3), design.Sp(4)).Gap(design.Sp(1)).Children(func() {
			ui.Text(c, label("此会话没有工作区文件夹", "This session has no workspace folder")).FontSize(theme.InterfaceSize(13)).TextColor(chrome.Color(colors.FG))
			ui.Text(c, label("在左侧选择或添加项目目录后，这里会显示工作区文件。", "Choose or add a project folder on the left to see its files here.")).FontSize(theme.InterfaceSize(11)).TextColor(chrome.Color(colors.Muted))
		})
		return true
	}
	s := state.Files.Published().Value
	if !s.Resolved && !s.Resolving && s.ResolveError == nil {
		state.Files.Resolve()
	}
	if !wasVisible && s.Resolved && !s.Local && !s.Busy {
		state.Files.Browse(s.RootPath)
	}
	if !s.Resolved || s.Local || s.RootPath == "" {
		if s.ResolveError != nil {
			anchor.FillWidth().Gap(design.Sp(1)).Children(func() {
				ui.Text(c, s.ResolveError.SentenceText()).FillWidth()
				if coss.Button(c, label("重试远程工作区解析", "Retry remote workspace resolution"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Disabled: s.Resolving}).AlignSelf(ui.Start).Clicked() {
					state.Files.Resolve()
				}
			})
		}
		return false
	}
	m.Files, m.FileEditor = state.Files, &state.Editor
	anchor.Grow(1).FillWidth().MinHeight(0).MinWidth(0).Gap(design.Sp(2)).Children(func() { fileWorkspaceBody(c, m) })
	return true
}

func fileWorkspaceBody(c *ui.Context, m Model) {
	s := m.Files.Published().Value
	if m.FileEditor.CopyBinding != remoteFileActionKey(s) {
		m.FileEditor.CopyBinding = remoteFileActionKey(s)
		m.FileEditor.CopiedPath, m.FileEditor.CopyError = "", ""
	}
	disabled := s.Busy || !m.HarnessReady || !m.RemoteWorkspaceEnabled
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	ui.Row(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		ui.Text(c, label("远程文件", "Remote files")).Bold().Grow(1).MinWidth(0)
		if coss.Button(c, label("刷新", "Refresh"), coss.ButtonOptions{Variant: coss.ButtonSecondary, Size: coss.ButtonSM, Disabled: disabled}).Clicked() {
			m.Files.Browse(s.RootPath)
		}
	})
	if s.RootPath != "" {
		ui.Text(c, s.RootPath).FillWidth().FontSize(theme.InterfaceSize(11)).TextColor(chrome.Color(colors.Muted))
	}
	if s.MirrorDir != "" {
		ui.Text(c, s.MirrorDir).FillWidth().FontSize(theme.InterfaceSize(11)).TextColor(chrome.Color(colors.Muted))
	}
	if s.TreeError != nil {
		ui.Text(c, s.TreeError.SentenceText()).FillWidth().Selectable()
	}
	if m.FileEditor.CopyError != "" {
		ui.Text(c, m.FileEditor.CopyError).FillWidth()
	}
	if s.ResolveError != nil {
		ui.Text(c, s.ResolveError.SentenceText()).FillWidth()
		if coss.Button(c, label("重试解析", "Retry resolution"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Disabled: s.Resolving}).AlignSelf(ui.Start).Clicked() {
			m.Files.Resolve()
		}
	}
	_, height := c.Size()
	treeHeight := min(float32(300), max(float32(120), height*.4))
	ui.Scroll(c.Key("remote-tree")).FillWidth().Height(treeHeight).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(0).Children(func() {
			if s.RootPath == "" {
				if s.Error != nil {
					ui.Text(c, s.Error.SentenceText()).FillWidth()
				} else {
					ui.Text(c, label("正在解析远程工作区…", "Resolving remote workspace…"))
				}
				return
			}
			root := remotestore.DirectoryEntry{Name: label("远程工作区", "Remote workspace"), Path: s.RootPath, Type: "dir"}
			fileTreeRow(c, m, s, root, 0, disabled)
			var level func(string, int)
			level = func(path string, depth int) {
				if !s.Expanded[path] {
					return
				}
				d := s.Tree[path]
				if d.Error != nil {
					ui.Text(c, d.Error.SentenceText()).FillWidth().FontSize(theme.InterfaceSize(11))
					if coss.Button(c, label("重试目录", "Retry directory"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Disabled: disabled}).AlignSelf(ui.Start).Clicked() {
						m.Files.Browse(path)
					}
				}
				if d.Missing {
					ui.Text(c, label("远程目录不存在。", "Remote directory is missing."))
				}
				if d.Loaded && len(d.Items) == 0 {
					ui.Text(c, label("空目录", "Empty directory")).FontSize(theme.InterfaceSize(11))
				}
				for _, entry := range d.Items {
					fileTreeRow(c, m, s, entry, depth, disabled)
					if entry.IsDirectory() {
						level(entry.Path, depth+1)
					}
				}
			}
			level(s.RootPath, 1)
		})
	})
	remoteFileActionsView(c, m, s, disabled)
	ui.Row(c.Key("remote-resources")).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1)).Role(ui.RoleTabList).Children(func() {
		for _, resource := range s.Tabs {
			resource := resource
			title := strings.ReplaceAll(resource.Path, "\\", "/")
			if slash := strings.LastIndex(title, "/"); slash >= 0 {
				title = title[slash+1:]
			}
			if resource.Dirty() {
				title += " •"
			}
			ui.Row(c.Key(remotestore.ResourceAddress(s.SessionID, resource.Path))).Gap(design.Sp(0.5)).Children(func() {
				tabSelected := s.FilePath == resource.Path
				tabVariant := coss.ButtonGhost
				if tabSelected {
					tabVariant = coss.ButtonSecondary
				}
				if coss.Button(c, title, coss.ButtonOptions{Variant: tabVariant, Size: coss.ButtonSM, Disabled: s.Busy, Pressed: tabSelected}).Role(ui.RoleTab).Selected(tabSelected).Clicked() {
					m.Files.Open(resource.Path)
				}
				if coss.Button(c, "×", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Disabled: s.Busy}).Label(label("关闭远程文件 ", "Close remote file ") + resource.Path).Clicked() {
					m.Files.RequestClose(resource.Path)
				}
			})
		}
	})
	ui.Column(c.Key("remote-resource:" + s.FilePath)).FillWidth().Grow(1).MinWidth(0).MinHeight(0).Gap(design.Sp(1.5)).Children(func() { fileResourceView(c, m, s) })
	if s.PendingClose != "" {
		open := true
		ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
			width, _ := c.Size()
			chrome.DialogSurface(c, backdrop, panel, colors, min(float32(480), max(float32(0), width-32)), design.Sp(5)).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, label("关闭未保存的远程文件？", "Close an unsaved remote file?")).Bold()
				ui.Text(c, s.PendingClose).FillWidth()
				ui.Row(c).Gap(design.Sp(2)).Wrap().Children(func() {
					if coss.Button(c, label("取消", "Cancel"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM}).Clicked() {
						m.Files.ConfirmClose(false)
					}
					if coss.Button(c, label("放弃草稿并关闭", "Discard draft and close"), coss.ButtonOptions{Variant: coss.ButtonDestructive, Size: coss.ButtonSM}).Clicked() {
						m.Files.ConfirmClose(true)
					}
				})
			})
		})
		if !open {
			m.Files.ConfirmClose(false)
		}
	}
}

func fileTreeRow(c *ui.Context, m Model, s remotestore.FileSnapshot, item remotestore.DirectoryEntry, depth int, disabled bool) {
	caption := item.Name
	if item.IsDirectory() {
		prefix := "▸ "
		if s.Expanded[item.Path] {
			prefix = "▾ "
		}
		if s.Tree[item.Path].Loading {
			prefix = "◌ "
		}
		caption = prefix + caption
	} else {
		caption = "  " + caption
	}
	open := func() {
		if item.IsDirectory() {
			m.Files.ToggleDirectory(item.Path)
		} else {
			m.Files.Open(item.Path)
		}
	}
	ui.Row(c.Key(s.BindingID+"\x00"+s.RemoteIdentity+"\x00"+item.Path)).FillWidth().MinWidth(0).Padding(0, 0, 0, float32(depth)*design.Sp(3.5)).Children(func() {
		row := coss.Button(c, caption, coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Disabled: disabled || !s.Bound}).Grow(1).MinWidth(0).Height(26).Justify(ui.Start)
		row.ContextMenu(func(menu *ui.Menu) {
			if menu.Item(label("打开 / 展开", "Open / expand")).Disabled(disabled).Chosen() {
				open()
			}
			if menu.Item(label("下载到会话镜像", "Download to session mirror")).Disabled(disabled || !s.Bound).Chosen() {
				m.Files.DownloadEntry(item.Path)
			}
			if menu.Item(label("复制相对路径", "Copy relative path")).Chosen() {
				path, root := strings.ReplaceAll(item.Path, "\\", "/"), strings.TrimRight(strings.ReplaceAll(s.RootPath, "\\", "/"), "/")
				if strings.HasPrefix(path, root+"/") {
					path = strings.TrimPrefix(path, root+"/")
				}
				copyRemoteTreePath(m.FileEditor, path, item.Path)
			}
			if menu.Item(label("复制完整路径", "Copy absolute path")).Chosen() {
				copyRemoteTreePath(m.FileEditor, item.Path, item.Path)
			}
			menu.Separator()
			blocked := disabled || !s.Bound || !s.Loaded || item.Drive
			if menu.Item(label("重命名", "Rename")).Disabled(blocked || item.Path == s.RootPath).Chosen() {
				m.FileEditor.Actions = FileActions{Key: remoteFileActionKey(s), Operation: "rename", Path: item.Path, Name: item.Name, Directory: item.IsDirectory()}
			}
			if menu.Item(label("新建文件夹", "New folder")).Disabled(blocked).Chosen() {
				base := item.Path
				if !item.IsDirectory() {
					base = remotestore.ParentDirectory(base)
				}
				m.FileEditor.Actions = FileActions{Key: remoteFileActionKey(s), Operation: "mkdir", Path: base}
			}
			menu.Separator()
			if menu.Item(label("删除", "Delete")).Disabled(blocked || item.Path == s.RootPath).Chosen() {
				m.FileEditor.Actions = FileActions{Key: remoteFileActionKey(s), Operation: "remove", Path: item.Path, Directory: item.IsDirectory()}
			}
		})
		if row.Clicked() {
			open()
		}
		if m.FileEditor.CopiedPath == item.Path && time.Now().Before(m.FileEditor.CopiedUntil) {
			ui.Text(c, label("已复制", "Copied")).FontSize(theme.InterfaceSize(11))
			c.After(time.Until(m.FileEditor.CopiedUntil))
		}
	})
}

func copyRemoteTreePath(editor *FileEditor, text, path string) {
	if err := mygo.Clipboard.Write(transfer.TextData(text), mygo.ClipboardOptions{}); err != nil {
		editor.CopyError = errcopy.Sentence(err)
		return
	}
	editor.CopyError, editor.CopiedPath = "", path
	editor.CopiedUntil = time.Now().Add(1200 * time.Millisecond)
}
