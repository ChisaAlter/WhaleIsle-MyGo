package diffsurface

import (
	"context"
	"strings"
	"time"
	"whaleisle/internal/errcopy"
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
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Tooltip(hint).Children(func() {
					label := b.Name
					if b.Current {
						label += word("（当前）", " (current)")
					} else if b.Remote {
						label += word("（远程）", " (remote)")
					}
					ui.Text(c, label).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Row(c).Shrink(0).Tooltip(hint).Children(func() {
						if widgets.Button(c, colors, word("切换", "Switch"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall, Disabled: b.Current || b.Unsupported}).Shrink(0).Disabled(b.Current || b.Unsupported).Tooltip(hint).Clicked() {
							root, name := m.WorkspaceRoot, b.Name
							beginGitOperation(c, w, word("正在切换分支…", "Switching branch…"), func(ctx context.Context) gitOperationResult {
								out, err := git.SwitchBranchContext(ctx, root, name)
								return gitOperationResult{text: out, err: err}
							})
						}
					})
				})
			}
			if matches == 0 && w.BranchStatus == "" && w.branchesRequest == nil {
				ui.Text(c, word("没有匹配的分支", "No matching branches")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			}
		})
	})
	ui.Text(c, word("首版只支持基于当前 HEAD 创建并切换。", "This version only creates and switches from the current HEAD.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			coss.Input(c, &w.BranchName, coss.InputOptions{Size: coss.InputSM, Placeholder: word("新分支名称", "New branch name")})
		})
		taken := false
		for _, branch := range w.Branches {
			if !branch.Remote && branch.Name == strings.TrimSpace(w.BranchName) {
				taken = true
				break
			}
		}
		if widgets.Button(c, colors, word("创建并切换", "Create and switch"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}).Shrink(0).Disabled(strings.TrimSpace(w.BranchName) == "" || taken).Clicked() {
			root, name := m.WorkspaceRoot, strings.TrimSpace(w.BranchName)
			beginGitOperation(c, w, word("正在创建分支…", "Creating branch…"), func(ctx context.Context) gitOperationResult {
				out, err := git.CreateBranchContext(ctx, root, name)
				return gitOperationResult{text: out, err: err}
			})
		}
	})
	if w.BranchStatus != "" {
		ui.Text(c, w.BranchStatus).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	}
}
