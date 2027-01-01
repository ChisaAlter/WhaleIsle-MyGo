package diffsurface

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

type stashListResult struct {
	entries []git.StashEntry
	err     error
}

type stashListRequest struct {
	root   string
	gen    uint64
	cancel context.CancelFunc
	exited <-chan struct{}
	done   chan stashListResult
}

func parseStashRefIndex(ref string) (int, bool) {
	if !strings.HasPrefix(ref, "stash@{") || !strings.HasSuffix(ref, "}") {
		return 0, false
	}
	numStr := ref[len("stash@{") : len(ref)-1]
	if numStr == "" {
		return 0, false
	}
	for i := 0; i < len(numStr); i++ {
		if numStr[i] < '0' || numStr[i] > '9' {
			return 0, false
		}
	}
	idx, err := strconv.Atoi(numStr)
	if err != nil || idx < 0 {
		return 0, false
	}
	return idx, true
}

func (w *Workbench) reconcileStashRefAfterRemoval(removedRef string) {
	if w == nil || w.StashRef == "" {
		return
	}
	if w.StashRef == removedRef {
		w.StashRef = ""
		return
	}
	curIdx, okCur := parseStashRefIndex(w.StashRef)
	remIdx, okRem := parseStashRefIndex(removedRef)
	if !okCur || !okRem {
		w.StashRef = ""
		return
	}
	if curIdx == remIdx {
		w.StashRef = ""
		return
	}
	if curIdx > remIdx {
		w.StashRef = fmt.Sprintf("stash@{%d}", curIdx-1)
	}
}

func (w *Workbench) cancelStashList() {
	if w.stashListRequest != nil {
		w.stashListRequest.cancel()
		w.stashListRequest = nil
	}
}

func (w *Workbench) reloadStashesIfNeeded() {
	if w == nil || !w.Repository || strings.TrimSpace(w.Root) == "" {
		return
	}
	gen := w.bindRoot(w.Root)
	if w.stashListRequest != nil && w.stashListRequest.root == w.Root && (w.stashListRequest.gen == 0 || w.stashListRequest.gen == gen) {
		return
	}
	if w.StashLoaded && w.StashError == "" {
		return
	}
	w.reloadStashesForce(false)
}

func (w *Workbench) reloadStashesForce(force bool) {
	if w == nil || strings.TrimSpace(w.Root) == "" {
		return
	}
	gen := w.bindRoot(w.Root)
	if !force && w.stashListRequest != nil && w.stashListRequest.root == w.Root && (w.stashListRequest.gen == 0 || w.stashListRequest.gen == gen) {
		return
	}
	w.cancelStashList()
	request := &stashListRequest{root: w.Root, gen: gen, done: make(chan stashListResult, 1)}
	w.stashListRequest = request
	root, loader, invalidate := w.Root, w.loader, w.invalidate
	ops := gitOps
	w.StashError = ""
	task := git.StartStashListRead(10*time.Second, root, ops.listStashes, true, func(entries []git.StashEntry, err error) {
		request.done <- stashListResult{entries: entries, err: err}
		if loader != nil {
			loader.notify()
		} else if invalidate != nil {
			invalidate()
		}
	})
	request.cancel = task.Cancel
	request.exited = task.Done()
	w.trackTask(task)
}

func (w *Workbench) finishStashList() {
	request := w.stashListRequest
	if request == nil {
		return
	}
	if request.root != w.Root || (request.gen != 0 && request.gen != w.currentGen()) {
		w.cancelStashList()
		return
	}
	select {
	case result := <-request.done:
		w.stashListRequest = nil
		w.StashLoaded = true
		if result.err != nil {
			w.StashError = errcopy.Under(word("暂存栈加载失败。", "Failed to load stashes."), result.err)
		} else {
			w.StashError = ""
			w.Stashes = result.entries
		}
	default:
	}
}

func paintStashSection(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil || !w.Repository {
		return
	}
	w.finishStashList()
	if w.StashCreateOpen {
		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Padding(design.Sp(2)).Radius(design.RadiusMD).Border(0.5, c.Theme().Border).Children(func() {
			ui.Text(c, word("暂存当前更改", "Stash current changes")).FontSize(fonttheme.InterfaceSize(11)).FontWeight(500).TextColor(fg)
			coss.Input(c, &w.StashMessage, coss.InputOptions{
				Size:        coss.InputSM,
				Placeholder: word("暂存备注（可选）", "Stash message (optional)"),
				Key:         "stash-message-input",
			})
			coss.Checkbox(c, &w.StashIncludeUntracked, word("包含未跟踪文件", "Include untracked files"), coss.CheckOptions{Key: "stash-include-untracked"})
			ui.Row(c).Gap(design.Sp(1.5)).Wrap().Children(func() {
				if widgets.Button(c, colors, word("暂存更改", "Stash changes"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}).Disabled(w.Operation != nil).Clicked() {
					if !captionAdmitted(m) {
						return
					}
					root := m.WorkspaceRoot
					msg := w.StashMessage
					includeUntracked := w.StashIncludeUntracked
					w.StashCreateOpen = false
					w.StashMessage = ""
					beginGitOperation(c, w, word("正在暂存当前更改…", "Stashing local changes…"), func(ctx context.Context) gitOperationResult {
						out, err := git.PushStash(ctx, root, msg, includeUntracked)
						if err != nil {
							return gitOperationResult{err: err}
						}
						if out == "" {
							out = word("已暂存当前更改", "Stashed local changes")
						}
						return gitOperationResult{text: out}
					})
				}
				if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
					w.StashCreateOpen = false
				}
			})
		})
	}
	ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).Padding(design.Sp(1.5)).Radius(design.RadiusMD).Border(0.5, c.Theme().Border).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
			title := fmt.Sprintf(word("暂存栈 (%d)", "Stashes (%d)"), len(w.Stashes))
			ui.Text(c, title).Grow(1).MinWidth(0).FontSize(fonttheme.InterfaceSize(11)).FontWeight(500).TextColor(fg)
			if coss.Button(c, word("刷新", "Refresh"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Key: "stash-refresh"}).Shrink(0).Clicked() {
				w.reloadStashesForce(true)
			}
		})
		if w.stashListRequest != nil && len(w.Stashes) == 0 {
			ui.Text(c, word("正在加载暂存栈…", "Loading stashes…")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			return
		}
		if w.StashError != "" {
			ui.Text(c, w.StashError).FontSize(fonttheme.InterfaceSize(11)).TextColor(c.Theme().Danger)
			return
		}
		if len(w.Stashes) == 0 {
			ui.Text(c, word("暂无暂存条目", "No stash entries")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			return
		}
		for _, entry := range w.Stashes {
			item := entry
			summary := item.Ref
			if item.Branch != "" {
				summary += " · " + item.Branch
			}
			if item.Message != "" {
				summary += " · " + item.Message
			}
			ui.Column(c.Key("stash-row-" + item.Ref)).FillWidth().MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
				ui.Text(c, summary).FillWidth().MinWidth(0).SingleLine().Ellipsis("…").Font("monospace").FontSize(fonttheme.InterfaceSize(11)).TextColor(fg).Tooltip(summary)
				ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).Wrap().AlignItems(ui.Center).Children(func() {
					if coss.Button(c, word("查看差异", "View diff"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Key: "stash-diff-" + item.Ref}).Shrink(0).Clicked() {
						w.CancelComparison()
						w.BaseRef = ""
						w.CommitRef = ""
						w.CommitShortHash = ""
						w.StashRef = item.Ref
						if m.PathFilter != nil {
							*m.PathFilter = ""
						}
						refreshWithForce(m, true)
					}
					if coss.Button(c, word("应用", "Apply"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Disabled: w.Operation != nil, Key: "stash-apply-" + item.Ref}).Shrink(0).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						root, ref := m.WorkspaceRoot, item.Ref
						beginGitOperation(c, w, word("正在应用暂存…", "Applying stash…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.ApplyStash(ctx, root, ref, false); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已应用暂存：", "Applied stash: ") + ref}
						})
					}
					if coss.Button(c, word("弹出", "Pop"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Disabled: w.Operation != nil, Key: "stash-pop-" + item.Ref}).Shrink(0).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						root, ref := m.WorkspaceRoot, item.Ref
						beginGitOperationWithSuccess(c, w, word("正在弹出暂存…", "Popping stash…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.ApplyStash(ctx, root, ref, true); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已弹出暂存：", "Popped stash: ") + ref}
						}, func(w *Workbench) {
							w.reconcileStashRefAfterRemoval(ref)
						})
					}
					if coss.Button(c, word("删除", "Drop"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Disabled: w.Operation != nil, Key: "stash-drop-" + item.Ref}).Shrink(0).Clicked() {
						copyItem := item
						w.StashDropTarget = &copyItem
					}
				})
			})
		}
	})
}

func paintStashDropDialog(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil || w.StashDropTarget == nil {
		return
	}
	target := *w.StashDropTarget
	open := true
	ui.DialogBase(c.Key("drop-stash-dialog"), &open, func(backdrop, panel ui.Element) {
		chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
			ui.Text(c, word("删除暂存条目？", "Drop stash entry?")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
			ui.Text(c, word("此暂存条目将被永久删除，无法恢复。", "This stash entry will be permanently removed and cannot be undone.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).Children(func() {
				ui.Text(c, target.Ref).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				if target.Message != "" {
					ui.Text(c, target.Message).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
				}
			})
			ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
				if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
					w.StashDropTarget = nil
				}
				if widgets.Button(c, colors, word("确认删除", "Drop stash"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall}).Disabled(w.Operation != nil).Clicked() {
					if !captionAdmitted(m) {
						return
					}
					w.StashDropTarget = nil
					root, ref := m.WorkspaceRoot, target.Ref
					beginGitOperationWithSuccess(c, w, word("正在删除暂存…", "Dropping stash…"), func(ctx context.Context) gitOperationResult {
						if _, err := git.DropStash(ctx, root, ref); err != nil {
							return gitOperationResult{err: err}
						}
						return gitOperationResult{text: word("已删除暂存：", "Dropped stash: ") + ref}
					}, func(w *Workbench) {
						w.reconcileStashRefAfterRemoval(ref)
					})
				}
			})
		})
	})
	if !open {
		w.StashDropTarget = nil
	}
}
