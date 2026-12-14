package diffsurface

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

var writeClipboardText = mygo.Clipboard.WriteText

type commitDetailResult struct {
	hash   string
	detail git.CommitDetail
	err    error
}

type commitDetailRequest struct {
	root   string
	hash   string
	gen    uint64
	cancel context.CancelFunc
	exited <-chan struct{}
	done   chan commitDetailResult
}

func (w *Workbench) cancelCommitDetail() {
	if w.commitDetailRequest != nil {
		w.commitDetailRequest.cancel()
		w.commitDetailRequest = nil
	}
}

func (w *Workbench) clearCommitDetail() {
	w.cancelCommitDetail()
	w.CommitDetail = nil
	w.CommitDetailHash = ""
	w.CommitDetailError = ""
}

func (w *Workbench) requestCommitDetail(hash string) {
	if w == nil || !w.Repository || strings.TrimSpace(w.Root) == "" || strings.TrimSpace(hash) == "" {
		return
	}
	gen := w.bindRoot(w.Root)
	if w.CommitDetailHash == hash && w.CommitDetail != nil && w.CommitDetailError == "" {
		return
	}
	if w.commitDetailRequest != nil && w.commitDetailRequest.root == w.Root && w.commitDetailRequest.hash == hash && (w.commitDetailRequest.gen == 0 || w.commitDetailRequest.gen == gen) {
		return
	}
	w.cancelCommitDetail()
	request := &commitDetailRequest{root: w.Root, hash: hash, gen: gen, done: make(chan commitDetailResult, 1)}
	w.commitDetailRequest = request
	w.CommitDetailHash = hash
	w.CommitDetail = nil
	w.CommitDetailError = ""
	root, loader, invalidate := w.Root, w.loader, w.invalidate
	ops := gitOps
	task := git.StartCommitDetailRead(10*time.Second, root, hash, ops.getCommitDetail, true, func(detail git.CommitDetail, err error) {
		request.done <- commitDetailResult{hash: hash, detail: detail, err: err}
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

func (w *Workbench) finishCommitDetail() {
	request := w.commitDetailRequest
	if request == nil {
		return
	}
	if request.root != w.Root || request.hash != w.CommitRef || (request.gen != 0 && request.gen != w.currentGen()) {
		w.cancelCommitDetail()
		return
	}
	select {
	case result := <-request.done:
		w.commitDetailRequest = nil
		if result.err != nil {
			w.CommitDetail = nil
			w.CommitDetailError = errcopy.Under(word("提交详情加载失败。", "Failed to load commit details."), result.err)
		} else {
			d := result.detail
			w.CommitDetail = &d
			w.CommitDetailHash = result.hash
			w.CommitDetailError = ""
		}
	default:
	}
}

type commitListResult struct {
	entries    []git.CommitEntry
	hasMore    bool
	appendPage bool
	err        error
}

type commitListRequest struct {
	root   string
	gen    uint64
	cancel context.CancelFunc
	exited <-chan struct{}
	done   chan commitListResult
}

func (w *Workbench) cancelCommitHistory() {
	if w.historyRequest != nil {
		w.historyRequest.cancel()
		w.historyRequest = nil
	}
}

func (w *Workbench) requestCommitHistory(appendPage, force bool) {
	if w == nil || !w.Repository || strings.TrimSpace(w.Root) == "" {
		return
	}
	gen := w.bindRoot(w.Root)
	if !force && !appendPage && w.historyRequest != nil && w.historyRequest.root == w.Root && (w.historyRequest.gen == 0 || w.historyRequest.gen == gen) {
		return
	}
	if !force && !appendPage && w.HistoryLoaded && w.HistoryError == "" {
		return
	}
	w.cancelCommitHistory()
	skip := 0
	if appendPage {
		skip = len(w.HistoryCommits)
	}
	request := &commitListRequest{root: w.Root, gen: gen, done: make(chan commitListResult, 1)}
	w.historyRequest = request
	root, loader, invalidate := w.Root, w.loader, w.invalidate
	ops := gitOps
	w.HistoryError = ""
	task := git.StartCommitListRead(10*time.Second, root, git.DefaultCommitLogLimit, skip, ops.listCommits, true, func(entries []git.CommitEntry, hasMore bool, err error) {
		request.done <- commitListResult{entries: entries, hasMore: hasMore, appendPage: appendPage, err: err}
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

func (w *Workbench) finishCommitHistory() {
	request := w.historyRequest
	if request == nil {
		return
	}
	if request.root != w.Root || (request.gen != 0 && request.gen != w.currentGen()) {
		w.cancelCommitHistory()
		return
	}
	select {
	case result := <-request.done:
		w.historyRequest = nil
		w.HistoryLoaded = true
		if result.err != nil {
			w.HistoryError = errcopy.Under(word("提交历史加载失败。", "Failed to load commit history."), result.err)
		} else {
			w.HistoryError = ""
			if result.appendPage {
				w.HistoryCommits = append(w.HistoryCommits, result.entries...)
			} else {
				w.HistoryCommits = result.entries
			}
			w.HistoryHasMore = result.hasMore
		}
	default:
	}
}

func paintCommitHistory(c *ui.Context, m Model, fg, muted ui.Color) {
	w := m.Workbench
	if w == nil || !w.HistoryOpen {
		return
	}
	w.finishCommitHistory()
	ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Padding(design.Sp(2)).Radius(design.RadiusMD).Border(0.5, c.Theme().Border).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			ui.Text(c, word("提交历史", "Commit history")).FontSize(fonttheme.InterfaceSize(11)).FontWeight(500).TextColor(fg).Shrink(0)
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				coss.Input(c, &w.HistoryQuery, coss.InputOptions{
					Size:        coss.InputSM,
					Placeholder: word("筛选提交…", "Filter commits…"),
					Key:         "commit-history-filter",
				})
			})
			if coss.Button(c, word("刷新", "Refresh"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Key: "commit-history-refresh"}).Shrink(0).Clicked() {
				w.requestCommitHistory(false, true)
			}
		})
		if w.HistoryError != "" {
			ui.Text(c, w.HistoryError).FontSize(fonttheme.InterfaceSize(11)).TextColor(c.Theme().Danger)
			return
		}
		if w.historyRequest != nil && len(w.HistoryCommits) == 0 {
			ui.Text(c, word("正在加载提交历史…", "Loading commit history…")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			return
		}
		if len(w.HistoryCommits) == 0 {
			ui.Text(c, word("暂无提交记录", "No commits yet")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			return
		}
		needle := strings.ToLower(strings.TrimSpace(w.HistoryQuery))
		ui.Scroll(c).FillWidth().MaxHeight(180).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
				matches := 0
				for _, commit := range w.HistoryCommits {
					item := commit
					if needle != "" &&
						!strings.Contains(strings.ToLower(item.ShortHash), needle) &&
						!strings.Contains(strings.ToLower(item.Hash), needle) &&
						!strings.Contains(strings.ToLower(item.Subject), needle) &&
						!strings.Contains(strings.ToLower(item.Author), needle) {
						continue
					}
					matches++
					selected := w.CommitRef == item.Hash
					ui.Row(c).FillWidth().MinWidth(0).MinHeight(26).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
						row := ui.ButtonBase(c.Key("commit-history-row-"+item.Hash)).
							Grow(1).MinWidth(0).MinHeight(26).Padding(design.Sp(1), design.Sp(2)).
							Gap(design.Sp(2)).Radius(design.RadiusSM).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Selected(selected).Label(item.ShortHash + " " + item.Subject)
						if selected {
							row.Background(c.Theme().SurfaceHover)
						} else if row.Hovered() {
							row.Background(c.Theme().SurfaceHover)
						}
						hashColor := muted
						if selected {
							hashColor = c.Theme().Accent
						}
						row.Children(func() {
							ui.Text(c, item.ShortHash).Shrink(0).Font("monospace").FontSize(fonttheme.InterfaceSize(11)).TextColor(hashColor)
							ui.Text(c, item.Subject).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
							ui.Text(c, item.Author).Shrink(0).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
							ui.Text(c, item.RelativeTime).Shrink(0).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
						})
						if row.Clicked() {
							w.CancelComparison()
							w.BaseRef = ""
							w.StashRef = ""
							w.CommitRef = item.Hash
							w.CommitShortHash = item.ShortHash
							w.requestCommitDetail(item.Hash)
							if m.PathFilter != nil {
								*m.PathFilter = ""
							}
							refreshWithForce(m, true)
						}
						ui.MenuButton(c, word("更多", "More"), func(menu *ui.Menu) {
							if menu.Item(word("复制完整 SHA", "Copy full SHA")).Chosen() {
								writeClipboardText(item.Hash)
								w.HistoryCopiedHash = item.ShortHash
								w.Status = word("已复制提交 SHA：", "Copied commit SHA: ") + item.Hash
							}
							menu.Separator()
							if menu.Item(word("基于此提交新建分支…", "Create branch from commit…")).Disabled(w.Operation != nil).Chosen() {
								copyItem := item
								w.CommitBranchTarget = &copyItem
								w.CommitBranchName = ""
							}
							if menu.Item(word("摘取到当前分支 (Cherry-pick)…", "Cherry-pick…")).Disabled(w.Operation != nil).Chosen() {
								copyItem := item
								w.CommitCherryPickTarget = &copyItem
							}
							if menu.Item(word("反向回滚 (Revert)…", "Revert…")).Disabled(w.Operation != nil).Chosen() {
								copyItem := item
								w.CommitRevertTarget = &copyItem
							}
						}).Key("commit-menu-" + item.Hash).MinHeight(24).Shrink(0)
					})
				}
				if matches == 0 {
					ui.Text(c, word("没有匹配的提交", "No matching commits")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				}
				if w.HistoryHasMore {
					loadingMore := w.historyRequest != nil
					label := word("加载更多", "Load more")
					if loadingMore {
						label = word("正在加载…", "Loading…")
					}
					if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: loadingMore, Key: "commit-history-load-more"}).Clicked() {
						w.requestCommitHistory(true, true)
					}
				}
			})
		})
	})
}

func paintCommitDetailCard(c *ui.Context, m Model, fg, muted ui.Color) {
	w := m.Workbench
	if w == nil || w.CommitRef == "" {
		return
	}
	w.finishCommitDetail()
	if w.CommitDetailHash != w.CommitRef && w.commitDetailRequest == nil {
		w.requestCommitDetail(w.CommitRef)
	}
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	hash := w.CommitRef
	short := w.CommitShortHash
	if short == "" && len(hash) > 7 {
		short = hash[:7]
	}
	headerTitle := short
	if w.CommitDetail != nil && w.CommitDetail.Subject != "" {
		headerTitle = short + " · " + w.CommitDetail.Subject
	}
	ui.Column(c).FillWidth().MinWidth(0).Padding(design.Sp(1.5), design.Sp(3)).Gap(design.Sp(1)).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(design.Sp(2)).Gap(design.Sp(1)).Radius(design.RadiusMD).Border(0.5, c.Theme().Border).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, headerTitle).FontSize(fonttheme.InterfaceSize(11)).Bold().TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				copyLabel := word("复制完整 SHA", "Copy full SHA")
				if w.HistoryCopiedHash != "" && w.HistoryCopiedHash == short {
					copyLabel = word("已复制 SHA", "SHA copied")
				}
				if widgets.Button(c, colors, copyLabel, widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Shrink(0).Clicked() {
					writeClipboardText(hash)
					w.HistoryCopiedHash = short
					w.Status = word("已复制提交 SHA：", "Copied commit SHA: ") + hash
				}
				toggleLabel := word("收起详情", "Hide details")
				if w.CommitDetailCollapsed {
					toggleLabel = word("展开详情", "Show details")
				}
				if widgets.Button(c, colors, toggleLabel, widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Shrink(0).Clicked() {
					w.CommitDetailCollapsed = !w.CommitDetailCollapsed
				}
			})
			if !w.CommitDetailCollapsed {
				metaLine := hash
				bodyText := ""
				if w.CommitDetailError != "" {
					metaLine = w.CommitDetailError
				} else if w.CommitDetail != nil {
					d := w.CommitDetail
					author := d.AuthorName
					if d.AuthorEmail != "" {
						author += " <" + d.AuthorEmail + ">"
					}
					metaLine = d.Hash
					if author != "" || d.AuthorDate != "" {
						metaLine = author + " · " + d.AuthorDate + " · " + d.Hash
					}
					bodyText = d.Body
				}
				ui.Text(c, metaLine).Font("monospace").FontSize(fonttheme.CodeSize(10)).TextColor(muted).Selectable().Wrap()
				if bodyText != "" {
					ui.Text(c, bodyText).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg).Selectable().Wrap()
				}
			}
		})
	})
}

func paintCommitActionDialogs(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil {
		return
	}

	if w.CommitBranchTarget != nil {
		target := *w.CommitBranchTarget
		open := true
		ui.DialogBase(c.Key("commit-branch-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("基于提交新建分支", "Create branch from commit")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, target.ShortHash+" · "+target.Subject).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Selectable().Wrap()
				coss.Input(c, &w.CommitBranchName, coss.InputOptions{
					Size:        coss.InputSM,
					Label:       word("新分支名称", "New branch name"),
					Placeholder: word("输入新分支名称", "Enter new branch name"),
					Key:         "commit-branch-name-input",
				})
				name := strings.TrimSpace(w.CommitBranchName)
				disabled := w.Operation != nil || name == "" || isLocalBranchTaken(w.Branches, name)
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.CommitBranchTarget = nil
						w.CommitBranchName = ""
					}
					if widgets.Button(c, colors, word("创建并切换", "Create and switch"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall, Disabled: disabled}).Disabled(disabled).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.CommitBranchTarget = nil
						w.CommitBranchName = ""
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在基于提交创建分支…", "Creating branch from commit…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.CreateBranchFromCommitContext(ctx, root, name, target.Hash); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已创建并切换分支：", "Created and switched to branch: ") + name}
						})
					}
				})
			})
		})
		if !open {
			w.CommitBranchTarget = nil
			w.CommitBranchName = ""
		}
	}

	if w.CommitCherryPickTarget != nil {
		target := *w.CommitCherryPickTarget
		open := true
		ui.DialogBase(c.Key("commit-cherry-pick-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("摘取提交到当前分支 (Cherry-pick)？", "Cherry-pick commit onto current branch?")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, target.ShortHash+" · "+target.Subject).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable().Wrap()
				ui.Text(c, word("将在当前分支上应用此提交的改动并生成新提交。仅支持单父提交；如遇冲突可在顶部状态栏继续或中止。", "Applies this commit's changes onto the current branch as a new commit. Only single-parent commits are supported; conflicts can be continued or aborted from the top banner.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.CommitCherryPickTarget = nil
					}
					if widgets.Button(c, colors, word("确认 Cherry-pick", "Confirm cherry-pick"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.CommitCherryPickTarget = nil
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在执行 Cherry-pick…", "Cherry-picking commit…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.CherryPickContext(ctx, root, target.Hash); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已摘取提交：", "Cherry-picked commit: ") + target.ShortHash}
						})
					}
				})
			})
		})
		if !open {
			w.CommitCherryPickTarget = nil
		}
	}

	if w.CommitRevertTarget != nil {
		target := *w.CommitRevertTarget
		open := true
		ui.DialogBase(c.Key("commit-revert-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("反向回滚提交 (Revert)？", "Revert commit?")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, target.ShortHash+" · "+target.Subject).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable().Wrap()
				ui.Text(c, word("将在当前分支创建一条新的反向提交来撤销该提交的更改（git revert --no-edit）。仅支持单父提交；如遇冲突可在顶部状态栏继续或中止。", "Creates a new commit on the current branch that reverses this commit (git revert --no-edit). Only single-parent commits are supported; conflicts can be continued or aborted from the top banner.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.CommitRevertTarget = nil
					}
					if widgets.Button(c, colors, word("确认 Revert", "Confirm revert"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.CommitRevertTarget = nil
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在执行 Revert…", "Reverting commit…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.RevertCommitContext(ctx, root, target.Hash); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已回滚提交：", "Reverted commit: ") + target.ShortHash}
						})
					}
				})
			})
		})
		if !open {
			w.CommitRevertTarget = nil
		}
	}
}
