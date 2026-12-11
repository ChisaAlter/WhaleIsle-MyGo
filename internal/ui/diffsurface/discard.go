package diffsurface

import (
	"context"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

func reviewDiscard(m Model, path string) {
	if m.Workbench == nil {
		return
	}
	m.Workbench.requestDiscardPrepare(m, path)
}

func reviewDiscardHunk(m Model, path, patch string) {
	if m.Workbench == nil {
		return
	}
	m.Workbench.requestHunkDiscardPrepare(m, path, patch)
}

func paintDiscard(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).Active(m.SystemDark)
	w := m.Workbench
	if w.Discard != nil {
		plan := *w.Discard
		open := true
		ui.DialogBase(c.Key("discard-file"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("还原工作区更改？", "Discard working-tree changes?")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, word("未暂存的更改将被丢弃，无法恢复。", "Unstaged changes will be lost and cannot be undone.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
				impact := word("此文件的未暂存磁盘修改将被已暂存版本覆盖，无法撤销。已暂存内容及其他文件保留。未保存的编辑器草稿不会被删除。", "Unstaged disk edits to this file will be overwritten by its staged version and cannot be undone. Staged changes and other files are preserved. Unsaved editor drafts are retained.")
				if plan.Untracked {
					impact = word("将永久删除此未跟踪文件，无法通过 Git 恢复。其他文件保留。未保存的编辑器草稿不会被删除。", "This untracked file will be permanently deleted and cannot be recovered through Git. Other files and unsaved editor drafts are retained.")
				}
				ui.Scroll(c).FillWidth().MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2.5)).Children(func() {
						ui.Text(c, plan.Path).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
						ui.Text(c, impact).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
					})
				})
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.Discard = nil
					}
					if widgets.Button(c, colors, word("还原", "Discard"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall}).Disabled(w.Operation != nil).Clicked() {
						// Capture and clear before running: repeated clicks cannot replay this review.
						w.Discard = nil
						w.ReviewToken = ""
						w.ReviewText = ""
						w.invalidateCommitReview()
						w.invalidateDiffCache()
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在还原文件…", "Discarding file changes…"), func(ctx context.Context) gitOperationResult {
							if ctx.Err() != nil {
								return gitOperationResult{err: ctx.Err()}
							}
							if err := gitOps.discardReviewed(root, plan); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已还原：", "Discarded: ") + plan.Path}
						})
					}
				})
			})
		})
		if !open {
			w.Discard = nil
		}
		return
	}
	if w.HunkDiscard == nil {
		return
	}
	plan := *w.HunkDiscard
	open := true
	ui.DialogBase(c.Key("discard-hunk"), &open, func(backdrop, panel ui.Element) {
		chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
			ui.Text(c, DiffLocale("hunk.discard.title")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
			ui.Text(c, DiffLocale("hunk.discard.body")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			ui.Scroll(c).FillWidth().MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Children(func() {
					ui.Text(c, plan.Path).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
					if plan.Header != "" {
						ui.Text(c, plan.Header).Font("monospace").FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
					}
					ui.Text(c, DiffLocale("hunk.discard.impact")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
				})
			})
			ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
				if widgets.Button(c, colors, DiffLocale("discard.cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
					w.HunkDiscard = nil
				}
				if widgets.Button(c, colors, DiffLocale("hunk.discard.confirm"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall}).Disabled(w.Operation != nil).Clicked() {
					w.HunkDiscard = nil
					w.ReviewToken = ""
					w.ReviewText = ""
					w.invalidateCommitReview()
					w.invalidateDiffCache()
					root := m.WorkspaceRoot
					beginGitOperation(c, w, word("正在还原区块…", "Discarding hunk…"), func(ctx context.Context) gitOperationResult {
						if ctx.Err() != nil {
							return gitOperationResult{err: ctx.Err()}
						}
						if err := gitOps.discardHunkReviewed(root, plan); err != nil {
							return gitOperationResult{err: err}
						}
						return gitOperationResult{text: word("已还原区块：", "Discarded hunk: ") + plan.Path}
					})
				}
			})
		})
	})
	if !open {
		w.HunkDiscard = nil
	}
}
