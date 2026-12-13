package diffsurface

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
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

func paintDiscard(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil {
		return
	}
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
	}
	paintHunkDiscard(c, m, fg, muted)
}

func paintHunkDiscard(c *ui.Context, m Model, fg, muted ui.Color) {
	w := m.Workbench
	if w == nil || w.hunkDiscard == nil {
		return
	}
	r := w.hunkDiscard
	if !hunkDiscardCurrent(m, r) {
		w.cancelHunkDiscard()
		return
	}
	if r.result == nil {
		select {
		case result := <-r.done:
			r.result = &result
		default:
			return
		}
	}
	if r.result.err != nil {
		w.Status = hunkOperationProblem(r.result.err)
		w.cancelHunkDiscard()
		return
	}
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	open := true
	ui.DialogBase(c.Key("discard-hunk"), &open, func(backdrop, panel ui.Element) {
		chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
			ui.Text(c, DiffLocale("hunk.discardTitle")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
			ui.Text(c, DiffLocale("hunk.discardSubtitle")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			impact := word(
				"仅丢弃此差异块的未暂存磁盘修改并恢复为已暂存版本，无法撤销。同文件其余差异块、已暂存内容及其他文件均保留，未保存的编辑器草稿不会被删除。",
				"Only unstaged disk edits in this hunk will be reverted to the staged version and cannot be undone. Other hunks in this file, staged changes, other files, and unsaved editor drafts are preserved.",
			)
			ui.Scroll(c).FillWidth().MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Children(func() {
					ui.Text(c, fmt.Sprintf("%s #%d", r.path, r.ordinal+1)).FontSize(fonttheme.InterfaceSize(12)).Bold().TextColor(fg).Selectable()
					if r.hunkHeader != "" {
						ui.Text(c, r.hunkHeader).Font("monospace").FontSize(fonttheme.CodeSize(11)).TextColor(muted).Selectable().Wrap()
					}
					ui.Text(c, impact).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				})
			})
			ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
				if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
					w.cancelHunkDiscard()
				}
				if widgets.Button(c, colors, DiffLocale("hunk.discardConfirm"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall}).Disabled(w.Operation != nil).Clicked() && hunkDiscardCurrent(m, r) {
					plan := r.result.plan
					path := r.path
					ordinal := r.ordinal
					w.cancelHunkDiscard()
					w.ReviewToken = ""
					w.ReviewText = ""
					w.invalidateCommitReview()
					w.invalidateDiffCache()
					working := word("正在还原差异块：", "Discarding hunk: ") + path
					finished := fmt.Sprintf("%s%s #%d", word("已还原差异块：", "Discarded hunk: "), path, ordinal+1)
					beginGitOperation(c, w, working, func(ctx context.Context) gitOperationResult {
						if err := git.DiscardReviewedHunk(ctx, plan); err != nil {
							return gitOperationResult{text: hunkOperationProblem(err), err: err}
						}
						return gitOperationResult{text: finished}
					})
				}
			})
		})
	})
	if !open {
		w.cancelHunkDiscard()
	}
}
