package diffsurface

import (
	"context"
	"errors"
	"strings"
	"time"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
)

type branchListResult struct {
	branches []git.Branch
	err      error
}

type branchListRequest struct {
	root   string
	gen    uint64
	cancel context.CancelFunc
	exited <-chan struct{}
	done   chan branchListResult
}

func (w *Workbench) cancelBranchList() {
	if w.branchesRequest != nil {
		w.branchesRequest.cancel()
		w.branchesRequest = nil
	}
}

func (w *Workbench) reloadBranchesIfNeeded() {
	if w == nil {
		return
	}
	gen := w.bindRoot(w.Root)
	if w.branchesRequest != nil && w.branchesRequest.root == w.Root && (w.branchesRequest.gen == 0 || w.branchesRequest.gen == gen) {
		return
	}
	w.reloadBranches()
}

func (w *Workbench) reloadBranches() {
	if w == nil {
		return
	}
	gen := w.bindRoot(w.Root)
	w.cancelBranchList()
	request := &branchListRequest{root: w.Root, gen: gen, done: make(chan branchListResult, 1)}
	w.branchesRequest = request
	root, loader, invalidate := w.Root, w.loader, w.invalidate
	ops := gitOps
	w.Branches = nil
	w.BranchStatus = ""
	task := git.StartBranchListRead(10*time.Second, root, ops.branchesContext, true, func(branches []git.Branch, err error) {
		request.done <- branchListResult{branches: branches, err: err}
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

func (w *Workbench) finishBranchList() {
	request := w.branchesRequest
	if request == nil {
		return
	}
	if request.root != w.Root || !w.BranchesOpen || (request.gen != 0 && request.gen != w.currentGen()) {
		w.cancelBranchList()
		return
	}
	select {
	case result := <-request.done:
		w.branchesRequest = nil
		if result.err != nil {
			w.BranchStatus = errcopy.Under(word("分支列表加载失败。", "Failed to load branches."), result.err)
		} else {
			w.Branches = result.branches
		}
	default:
	}
}

func paintBranches(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil {
		return
	}
	w.finishBranchList()
	ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Wrap().AlignItems(ui.Center).Children(func() {
		if widgets.Button(c, colors, word("分支…", "Branches…"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Clicked() {
			w.BranchesOpen = !w.BranchesOpen
			if w.BranchesOpen {
				w.reloadBranchesIfNeeded()
			} else {
				w.cancelBranchList()
			}
		}
		loadingBranches := w.branchesRequest != nil
		refreshFeedback := ""
		if loadingBranches {
			refreshFeedback = word("正在读取分支…", "Loading branches…")
		}
		if w.BranchesOpen && widgets.Button(c, colors, word("刷新分支", "Refresh branches"), widgets.ButtonSpec{
			Variant:  widgets.ButtonToolbar,
			Size:     widgets.ButtonSmall,
			Disabled: loadingBranches,
			Busy:     loadingBranches,
			Feedback: refreshFeedback,
		}).Clicked() {
			w.reloadBranches()
		}
	})
	if !w.BranchesOpen {
		return
	}
	ui.Text(c, word("切换分支会更新磁盘文件；未保存草稿会保留，保存时仍核对磁盘变化。", "Switching updates disk files. Unsaved editor drafts are retained and checked for disk changes on Save.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	coss.Input(c, &w.BranchQuery, coss.InputOptions{Size: coss.InputSM, Label: word("筛选分支", "Filter branches"), Placeholder: word("搜索分支…", "Search branches…")})
	needle := strings.ToLower(strings.TrimSpace(w.BranchQuery))
	ui.Scroll(c).Height(120).FillWidth().Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(0.75)).Children(func() {
			matches := 0
			for _, branch := range w.Branches {
				b := branch
				if !strings.Contains(strings.ToLower(b.Name), needle) {
					continue
				}
				matches++
				hint := ""
				if b.Unsupported {
					hint = branchUnsupportedReason()
				}
				ui.Row(c).FillWidth().MinWidth(0).MinHeight(26).AlignItems(ui.Center).Gap(design.Sp(1.5)).Tooltip(hint).Children(func() {
					label := b.Name
					if b.Current {
						label += word("（当前）", " (current)")
					} else if b.Remote {
						label += word("（远程）", " (remote)")
					}
					ui.Text(c, label).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Row(c).Shrink(0).Gap(design.Sp(1)).AlignItems(ui.Center).Tooltip(hint).Children(func() {
						if widgets.Button(c, colors, word("切换", "Switch"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall, Disabled: b.Current || b.Unsupported || w.Operation != nil}).Shrink(0).Disabled(b.Current || b.Unsupported || w.Operation != nil).Tooltip(hint).Clicked() {
							root, name := m.WorkspaceRoot, b.Name
							beginGitOperation(c, w, word("正在切换分支…", "Switching branch…"), func(ctx context.Context) gitOperationResult {
								out, err := git.SwitchBranchContext(ctx, root, name)
								if err != nil {
									return gitOperationResult{err: err}
								}
								return gitOperationResult{text: out}
							})
						}
						deleteBlocked := b.Current || b.Remote || b.Unsupported || isProtectedDefaultBranch(w, b.Name) || w.Operation != nil
						renameBlocked := b.Remote || b.Unsupported || w.Operation != nil
						integrateBlocked := b.Current || b.Unsupported || w.Operation != nil
						ui.MenuButton(c, word("更多", "More"), func(menu *ui.Menu) {
							if menu.Item(word("重命名…", "Rename…")).Disabled(renameBlocked).Chosen() {
								w.BranchRenameTarget = b.Name
								w.BranchRenameInput = b.Name
							}
							if menu.Item(word("合并到当前分支…", "Merge into current…")).Disabled(integrateBlocked).Chosen() {
								w.BranchMergeTarget = b.Name
							}
							if menu.Item(word("变基到此分支…", "Rebase onto this branch…")).Disabled(integrateBlocked).Chosen() {
								w.BranchRebaseTarget = b.Name
							}
							menu.Separator()
							if menu.Item(word("删除…", "Delete…")).Disabled(deleteBlocked).Chosen() {
								w.BranchDeleteTarget = b.Name
								w.BranchDeleteForce = false
							}
						}).Key("branch-menu-" + b.Name).MinHeight(24).Disabled(b.Unsupported || w.Operation != nil)
					})
				})
			}
			if matches == 0 && w.BranchStatus == "" && w.branchesRequest == nil {
				ui.Text(c, word("没有匹配的分支", "No matching branches")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			}
		})
	})
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			coss.Input(c, &w.BranchName, coss.InputOptions{Size: coss.InputSM, Placeholder: word("新分支名称", "New branch name")})
		})
		taken := isLocalBranchTaken(w.Branches, strings.TrimSpace(w.BranchName))
		if widgets.Button(c, colors, word("创建并切换", "Create and switch"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}).Shrink(0).Disabled(strings.TrimSpace(w.BranchName) == "" || taken || w.Operation != nil).Clicked() {
			root, name := m.WorkspaceRoot, strings.TrimSpace(w.BranchName)
			beginGitOperation(c, w, word("正在创建分支…", "Creating branch…"), func(ctx context.Context) gitOperationResult {
				out, err := git.CreateBranchContext(ctx, root, name)
				if err != nil {
					return gitOperationResult{err: err}
				}
				return gitOperationResult{text: out}
			})
		}
	})
	if w.BranchStatus != "" {
		ui.Text(c, w.BranchStatus).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	}
}

func isProtectedDefaultBranch(w *Workbench, name string) bool {
	if name == "" {
		return false
	}
	if w != nil && w.RepositoryStatus != nil && w.RepositoryStatus.DefaultBranch != "" {
		return name == w.RepositoryStatus.DefaultBranch
	}
	return name == "main" || name == "master"
}

func isLocalBranchTaken(branches []git.Branch, name string) bool {
	if name == "" {
		return false
	}
	for _, branch := range branches {
		if !branch.Remote && branch.Name == name {
			return true
		}
	}
	return false
}

func paintBranchDialogs(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil {
		return
	}
	if w.BranchRenameTarget != "" {
		oldName := w.BranchRenameTarget
		open := true
		ui.DialogBase(c.Key("branch-rename-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("重命名本地分支", "Rename local branch")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, word("原分支：", "Current name: ")+oldName).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Selectable()
				coss.Input(c, &w.BranchRenameInput, coss.InputOptions{
					Size:        coss.InputSM,
					Label:       word("新分支名称", "New branch name"),
					Placeholder: word("输入新的分支名称", "Enter new branch name"),
					Key:         "branch-rename-input",
				})
				newName := strings.TrimSpace(w.BranchRenameInput)
				disabled := w.Operation != nil || newName == "" || newName == oldName || isLocalBranchTaken(w.Branches, newName)
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.BranchRenameTarget = ""
						w.BranchRenameInput = ""
					}
					if widgets.Button(c, colors, word("确认重命名", "Rename branch"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall, Disabled: disabled}).Disabled(disabled).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.BranchRenameTarget = ""
						w.BranchRenameInput = ""
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在重命名分支…", "Renaming branch…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.RenameBranchContext(ctx, root, oldName, newName); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已重命名分支：", "Renamed branch: ") + oldName + " → " + newName}
						})
					}
				})
			})
		})
		if !open {
			w.BranchRenameTarget = ""
			w.BranchRenameInput = ""
		}
	}

	if w.BranchDeleteTarget != "" {
		target := w.BranchDeleteTarget
		force := w.BranchDeleteForce
		open := true
		ui.DialogBase(c.Key("branch-delete-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				title := word("删除本地分支？", "Delete local branch?")
				desc := word("将使用安全删除（git branch -d）移除该本地分支；若包含未合并提交会被阻止。", "Safe delete (git branch -d) removes this local branch and blocks if it has unmerged commits.")
				confirmLabel := word("确认删除", "Delete branch")
				if force {
					title = word("强制删除未合并分支？", "Force delete unmerged branch?")
					desc = word("该分支包含尚未合并的提交。强制删除（git branch -D）后，这些提交将无法通过分支引用访问。", "This branch contains unmerged commits. Force deleting (git branch -D) will remove the branch ref and make those commits unreachable.")
					confirmLabel = word("确认强制删除", "Force delete branch")
				}
				ui.Text(c, title).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, target).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				ui.Text(c, desc).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.BranchDeleteTarget = ""
						w.BranchDeleteForce = false
					}
					if widgets.Button(c, colors, confirmLabel, widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.BranchDeleteTarget = ""
						w.BranchDeleteForce = false
						root := m.WorkspaceRoot
						label := word("正在删除分支…", "Deleting branch…")
						if force {
							label = word("正在强制删除分支…", "Force deleting branch…")
						}
						beginGitOperationWithCallbacks(c, w, label, func(ctx context.Context) gitOperationResult {
							if _, err := git.DeleteBranchContext(ctx, root, target, force); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已删除分支：", "Deleted branch: ") + target}
						}, nil, func(wb *Workbench, err error) {
							if !force && errors.Is(err, git.ErrBranchNotFullyMerged) {
								wb.BranchDeleteTarget = target
								wb.BranchDeleteForce = true
							}
						})
					}
				})
			})
		})
		if !open {
			w.BranchDeleteTarget = ""
			w.BranchDeleteForce = false
		}
	}

	if w.BranchMergeTarget != "" {
		source := w.BranchMergeTarget
		current := w.statusBranchLabel()
		open := true
		ui.DialogBase(c.Key("branch-merge-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("合并分支到当前分支？", "Merge branch into current branch?")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, source+" → "+current).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				ui.Text(c, word("将把源分支的提交合并到当前分支（git merge --no-edit）。建议先保持工作区清洁；如发生冲突，可在顶部状态栏继续或中止。", "Commits from the source branch will be merged into the current branch (git merge --no-edit). A clean working tree is recommended; conflicts can be continued or aborted from the top banner.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.BranchMergeTarget = ""
					}
					if widgets.Button(c, colors, word("确认合并", "Merge branch"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.BranchMergeTarget = ""
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在合并分支…", "Merging branch…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.MergeBranchContext(ctx, root, source); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已合并分支：", "Merged branch: ") + source}
						})
					}
				})
			})
		})
		if !open {
			w.BranchMergeTarget = ""
		}
	}

	if w.BranchRebaseTarget != "" {
		onto := w.BranchRebaseTarget
		current := w.statusBranchLabel()
		open := true
		ui.DialogBase(c.Key("branch-rebase-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("变基当前分支到目标分支？", "Rebase current branch onto target?")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, current+" → "+onto).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				ui.Text(c, word("将把当前分支的本地提交重放到目标分支之上（git rebase），会改写本地提交哈希。需要清洁工作区；如遇冲突可在顶部状态栏继续或中止。", "Local commits on the current branch will be replayed onto the target branch (git rebase), rewriting local commit hashes. A clean working tree is required; conflicts can be continued or aborted from the top banner.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.BranchRebaseTarget = ""
					}
					if widgets.Button(c, colors, word("确认变基", "Rebase branch"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.BranchRebaseTarget = ""
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在变基分支…", "Rebasing branch…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.RebaseBranchContext(ctx, root, onto); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已变基到：", "Rebased onto: ") + onto}
						})
					}
				})
			})
		})
		if !open {
			w.BranchRebaseTarget = ""
		}
	}
}
