package remote

import (
	"strings"
	"whaleisle/internal/errcopy"

	"github.com/egoist/mygo/ui"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

type FileActions struct {
	Key, Operation, Path, Name, Error string
	Directory, Submitted              bool
}

func remoteFileActionKey(s remotestore.FileSnapshot) string {
	return s.BindingID + "\x00" + s.RemoteIdentity
}

func remoteFileActionsView(c *ui.Context, m Model, s remotestore.FileSnapshot, disabled bool) {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	a := &m.FileEditor.Actions
	key := remoteFileActionKey(s)
	if a.Key != "" && a.Key != key {
		*a = FileActions{}
	}
	if a.Submitted && !s.Busy {
		a.Submitted = false
		if s.MutationApplied {
			*a = FileActions{}
		} else if s.Error != nil {
			a.Error = s.Error.SentenceText()
		}
	}
	if coss.Button(c, label("新建远程文件夹", "New remote folder"), coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonSM, Disabled: disabled || !s.Bound || !s.Loaded}).AlignSelf(ui.Start).Clicked() {
		*a = FileActions{Key: key, Operation: "mkdir", Path: s.RootPath}
	}
	if a.Operation == "" {
		return
	}
	confirm := func() {
		if disabled || !s.Bound || !s.Loaded || a.Operation != "remove" && strings.TrimSpace(a.Name) == "" {
			return
		}
		var err error
		switch a.Operation {
		case "mkdir":
			err = m.Files.MkdirAt(a.Path, a.Name)
		case "rename":
			err = m.Files.Rename(a.Path, a.Name)
		case "remove":
			err = m.Files.Remove(a.Path)
		}
		if err != nil {
			a.Error = errcopy.Sentence(err)
		} else {
			a.Error, a.Submitted = "", true
		}
	}
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		width, _ := c.Size()
		chrome.DialogSurface(c, backdrop, panel, colors, min(float32(480), max(float32(0), width-32)), design.Sp(5)).Gap(design.Sp(2.5)).Children(func() {
			title := label("新建文件夹于：", "Create folder in: ")
			if a.Operation == "rename" {
				title = label("重命名：", "Rename: ")
			}
			if a.Operation == "remove" {
				title = label("永久删除：", "Permanently delete: ")
			}
			ui.Text(c, title+a.Path).FillWidth().Bold()
			if a.Operation == "remove" {
				warning := label("此操作直接删除远程文件，无法从应用恢复。", "This deletes the remote file directly; the app cannot restore it.")
				if a.Directory {
					warning = label("此操作会递归删除远程文件夹及所有内容，无法从应用恢复。", "This recursively deletes the remote folder and its contents; the app cannot restore them.")
				}
				ui.Text(c, warning).FillWidth()
			} else {
				coss.Input(c, &a.Name, coss.InputOptions{Placeholder: label("名称", "Name"), Disabled: disabled}).AutoFocus().OnSubmit(confirm)
			}
			if a.Error != "" {
				ui.Text(c, a.Error).FillWidth()
			}
			if a.Submitted && s.Error != nil {
				ui.Text(c, s.Error.SentenceText()).FillWidth()
			}
			ui.Row(c).Gap(design.Sp(2)).Wrap().Children(func() {
				if coss.Button(c, label("取消", "Cancel"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM, Disabled: disabled}).Clicked() {
					*a = FileActions{}
				}
				title := label("确认创建", "Confirm create")
				if a.Operation == "rename" {
					title = label("确认重命名", "Confirm rename")
				}
				if a.Operation == "remove" {
					title = label("确认永久删除", "Confirm permanent deletion")
				}
				variant := coss.ButtonDefault
				if a.Operation == "remove" {
					variant = coss.ButtonDestructive
				}
				if coss.Button(c, title, coss.ButtonOptions{Variant: variant, Size: coss.ButtonSM, Disabled: disabled || !s.Bound || !s.Loaded || a.Operation != "remove" && strings.TrimSpace(a.Name) == ""}).Clicked() {
					confirm()
				}
			})
		})
	})
	if !open && !disabled {
		*a = FileActions{}
	}
}
