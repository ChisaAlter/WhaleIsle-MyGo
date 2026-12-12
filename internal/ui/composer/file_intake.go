package composer

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

// PendingFiles is the recoverable user input, never a cached Host receipt.
type PendingFiles struct {
	Paths       []string
	RegularOnly bool
}

// FileIntake belongs to one stable draft. Only the UI thread reads or changes
// it; the worker receives a copy of Paths and returns through the shell owner.
type FileIntake struct {
	PendingFiles
	Busy, Ready bool
	Error       string
	Apply       func()
	Retry       func()
	cancel      context.CancelFunc
	client      *DraftClient
	revision    uint64
	selection   ui.TextInputRange
	editSeq     float64
}

func (d *DraftState) FileIntake() *FileIntake { return d.fileIntake }

func (d *DraftState) BeginFileIntake(paths []string, regularOnly bool, cancel context.CancelFunc) *FileIntake {
	if d == nil || d.Sending || d.Preparing > 0 || len(paths) == 0 {
		if cancel != nil {
			cancel()
		}
		return nil
	}
	if d.Client == nil {
		d.Client = NewDraftClient(&d.Text)
	}
	op := &FileIntake{PendingFiles: PendingFiles{append([]string(nil), paths...), regularOnly}, Busy: true,
		cancel: cancel, client: d.Client, revision: d.Client.Revision(), selection: d.Client.Selection().Range, editSeq: d.EditSeq}
	d.fileIntake = op
	d.Preparing++
	d.Error = ""
	return op
}

// CompleteFileIntake keeps a ready result attached to its draft if the user
// edited or moved the caret. An explicit Apply then uses the current selection.
func (d *DraftState) CompleteFileIntake(op *FileIntake, err error) bool {
	if d.fileIntake != op {
		return false
	}
	op.Busy = false
	if op.cancel != nil {
		op.cancel()
		op.cancel = nil
	}
	if err != nil {
		op.Error = errcopy.Sentence(err)
		op.Ready = false
		return false
	}
	op.Ready = true
	if d.Client != op.client || d.EditSeq != op.editSeq || d.Client.Revision() != op.revision || d.Client.Selection().Range != op.selection {
		return false
	}
	_, marked := d.Client.MarkedRange()
	return !marked
}

// ApplyFileIntake performs one undoable reference insertion and then publishes
// uploads as a single UI-owned transition. No file access occurs here.
func (d *DraftState) ApplyFileIntake(op *FileIntake, references []string, uploads []session.ComposerAttachment) ([]int, bool) {
	if d.fileIntake != op || !op.Ready || d.Sending || d.EditSeq != op.editSeq {
		return nil, false
	}
	if len(references) > 0 && !d.InsertPreparedReferences(references) {
		op.Error = composerText("请先完成输入法输入，再添加文件引用。", "Finish composing text before adding file references.")
		return nil, false
	}
	indices := make([]int, 0, len(uploads))
	for _, attachment := range uploads {
		indices = append(indices, len(d.Attachments))
		d.Attachments = append(d.Attachments, attachment)
	}
	d.CancelFileIntake()
	return indices, true
}

func (d *DraftState) CancelFileIntake() {
	if d == nil || d.fileIntake == nil {
		return
	}
	if d.fileIntake.cancel != nil {
		d.fileIntake.cancel()
	}
	d.fileIntake = nil
	if d.Preparing > 0 {
		d.Preparing--
	}
}

// InsertPreparedReferences uses the current native text selection and undo
// owner. Callers that prepare asynchronously must first validate their ticket.
func (d *DraftState) InsertPreparedReferences(references []string) bool {
	if len(references) == 0 {
		return true
	}
	if d.Client == nil {
		d.Client = NewDraftClient(&d.Text)
	}
	if _, marked := d.Client.MarkedRange(); marked {
		return false
	}
	selection := d.Client.Selection().Range
	start, end := ui.UTF16ByteOffset(d.Text, selection.Start), ui.UTF16ByteOffset(d.Text, selection.End)
	replacement := strings.Join(references, " ")
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(d.Text[:start])
		if !unicode.IsSpace(r) {
			replacement = " " + replacement
		}
	}
	if end == len(d.Text) {
		replacement += " "
	} else {
		r, _ := utf8.DecodeRuneInString(d.Text[end:])
		if !unicode.IsSpace(r) {
			replacement += " "
		}
	}
	d.Client.ReplaceText(&selection, replacement)
	d.EditFocus = true
	return true
}

func paintFileIntake(c *ui.Context, d *DraftState, muted ui.Color) {
	op := d.FileIntake()
	if op == nil {
		return
	}
	t := design.For(c)
	label := composerText("正在准备文件…", "Preparing files…")
	ink := t.MutedForeground
	retryLabel := composerText("重新准备", "Retry preparation")
	if op.Ready {
		label = composerText("文件已准备好，可添加到草稿。", "Files are ready to add to your draft.")
	} else if !op.Busy && op.Error == "" {
		// Recovery restores the selection, not prepared files or an upload
		// receipt. Only an explicit gesture starts preparation again.
		label = composerText("已恢复上次选择的文件，尚未添加到草稿。", "Your file selection was restored but not added to this draft.")
		retryLabel = composerText("继续准备", "Resume preparation")
	}
	if op.Error != "" {
		label = op.Error
		ink = t.DestructiveForeground
	}
	ui.Column(c.Key("file-intake")).FillWidth().MinWidth(0).Gap(design.Sp(1)).Padding(design.Sp(1), design.Sp(3.5)).Children(func() {
		ui.Text(c, label).Role(ui.RoleStatus).FillWidth().MinWidth(0).FontSize(design.TextXS.Size).TextColor(ink)
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Wrap().Justify(ui.End).Children(func() {
			if op.Ready && op.Apply != nil && coss.Button(c, composerText("添加文件", "Add files"), coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonXS}).Clicked() {
				op.Apply()
			} else if !op.Busy && !op.Ready && op.Retry != nil && coss.Button(c, retryLabel, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
				op.Retry()
			}
			if coss.Button(c, composerText("取消", "Cancel"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Clicked() {
				d.CancelFileIntake()
			}
		})
	})
}
