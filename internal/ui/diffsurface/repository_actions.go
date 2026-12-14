package diffsurface

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
)

type gitOperationResult struct {
	text          string
	repositoryURL string
	err           error
	committed     bool
	stack         *git.StackResult
}

type gitOperation struct {
	root, label string
	gen         uint64
	staging     bool
	onSuccess   func(*Workbench)
	onError     func(*Workbench, error)
	done        chan gitOperationResult
}

func beginGitOperation(c *ui.Context, w *Workbench, label string, run func(context.Context) gitOperationResult) {
	beginGitOperationWithCallbacks(c, w, label, run, nil, nil)
}

func beginGitOperationWithSuccess(c *ui.Context, w *Workbench, label string, run func(context.Context) gitOperationResult, onSuccess func(*Workbench)) {
	beginGitOperationWithCallbacks(c, w, label, run, onSuccess, nil)
}

func beginGitOperationWithCallbacks(c *ui.Context, w *Workbench, label string, run func(context.Context) gitOperationResult, onSuccess func(*Workbench), onError func(*Workbench, error)) {
	w.setInvalidate(c.Services().Invalidate)
	startGitOperationWithCallbacks(w, label, false, run, onSuccess, onError)
}

// Writes outlive their presentation. Keep their result until the workbench
// consumes it, even when read loaders were cancelled by navigation or closing.
func startGitOperation(w *Workbench, label string, staging bool, run func(context.Context) gitOperationResult) {
	startGitOperationWithCallbacks(w, label, staging, run, nil, nil)
}

func startGitOperationWithSuccess(w *Workbench, label string, staging bool, run func(context.Context) gitOperationResult, onSuccess func(*Workbench)) {
	startGitOperationWithCallbacks(w, label, staging, run, onSuccess, nil)
}

func startGitOperationWithCallbacks(w *Workbench, label string, staging bool, run func(context.Context) gitOperationResult, onSuccess func(*Workbench), onError func(*Workbench, error)) {
	admit := w.localAdmission
	if w.Operation != nil || admit != nil && !admit() {
		return
	}
	gen := w.bindRoot(w.Root)
	operation := &gitOperation{root: w.Root, label: label, gen: gen, staging: staging, onSuccess: onSuccess, onError: onError, done: make(chan gitOperationResult, 1)}
	w.Operation = operation
	w.ReviewToken = ""
	w.ReviewText = ""
	w.Status = ""
	loader := w.loader
	invalidate := w.invalidate
	progress := git.NewProgress(w.Root, label, invalidate)
	w.Progress = progress
	phases := git.ProgressOperationPhases{
		Done:                word("操作完成", "Action finished"),
		Failed:              word("操作失败；保留已完成步骤，请查看详情", "Action failed; completed steps are preserved. Review the details"),
		PartialCommitFailed: word("本地提交已创建；后续步骤失败", "Local commit created; a later step failed"),
	}
	git.StartProgressOperation(git.DefaultCommandTimeout, progress, phases, func(ctx context.Context) git.ProgressOperationOutcome {
		if admit != nil && !admit() {
			return git.ProgressOperationOutcome{Err: context.Canceled}
		}
		result := run(ctx)
		return git.ProgressOperationOutcome{
			Text:          result.text,
			RepositoryURL: result.repositoryURL,
			Err:           result.err,
			Committed:     result.committed,
			Stack:         result.stack,
		}
	}, func(out git.ProgressOperationOutcome) {
		operation.done <- gitOperationResult{
			text:          out.Text,
			repositoryURL: out.RepositoryURL,
			err:           out.Err,
			committed:     out.Committed,
			stack:         out.Stack,
		}
		if loader != nil {
			loader.notify()
		} else if invalidate != nil {
			invalidate()
		}
	})
}

func finishGitOperation(m Model) {
	w := m.Workbench
	operation := w.Operation
	if operation == nil {
		return
	}
	select {
	case result := <-operation.done:
		w.Operation = nil
		sameRoot := operation.root == m.WorkspaceRoot && (operation.gen == 0 || operation.gen == w.currentGen())
		if sameRoot {
			if result.err == nil && operation.onSuccess != nil {
				operation.onSuccess(w)
			}
			if result.err != nil && operation.onError != nil {
				operation.onError(w, result.err)
			}
			if result.stack != nil {
				w.LastStack = mergeStackHistory(w.LastStack, result.stack)
			}
			w.invalidateDiffCache()
			w.requestReload(m.WorkspaceRoot, true)
			w.reloadRepositoryStatusForce(true)
			if w.BranchesOpen {
				w.reloadBranches()
			}
			if w.RepositoryToolsOpen {
				w.reloadStashesForce(true)
			} else {
				w.StashLoaded = false
			}
			if w.HistoryOpen {
				w.requestCommitHistory(false, true)
			} else {
				w.HistoryLoaded = false
			}
			refreshWithForce(m, true)
			if result.committed {
				w.Message = ""
				if w.Commit != nil {
					w.Commit.Amend = false
				}
			}
			if result.err == nil && !operation.staging {
				w.PublishOpen, w.PublishReview = false, false
			}
		}
		w.Status = result.text
		if result.err != nil {
			if w.Status != "" {
				w.Status += "\n"
			}
			w.Status += errcopy.Sentence(result.err)
		}
		if w.Status == "" {
			w.Status = word("操作已完成", "Action finished")
		}
		if !sameRoot {
			w.Status = operation.root + "\n" + w.Status
		}
	default:
	}
}

// Returns true while only repository-level controls should be displayed.
func paintRepositoryActions(c *ui.Context, m Model, fg, muted ui.Color) bool {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	finishGitOperation(m)
	drawGitProgress(c, w.Progress, fg, muted, func() { w.Progress = nil }, false)
	if w.Operation != nil {
		ui.Text(c, w.Operation.label+" · "+w.Operation.root).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
		ui.Text(c, word("操作进行中，请勿重复提交。", "Operation in progress. Do not submit it again.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		return true
	}
	if w.RepositoryStatus != nil {
		status := *w.RepositoryStatus
		ui.Text(c, fmt.Sprintf("%s  ↑%d  ↓%d", w.statusBranchLabel(), status.Ahead, status.Behind)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		if status.IsDefault {
			ui.Text(c, word("警告：目标为默认分支", "Warning: default branch")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		}
		if notice := w.statusNotice(); notice != "" {
			ui.Text(c, notice).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		}
	} else if w.RepositoryStatusError != "" {
		ui.Text(c, w.RepositoryStatusError).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
	paintGitFollowups(c, m, fg, muted)
	if paintRemoteWorkflow(c, m, fg, muted) {
		return true
	}
	if !w.Repository {
		ui.Text(c, word("此目录尚未初始化 Git。初始化会创建本地 main 分支，不提交文件。", "This folder has no Git repository. Initialize creates a local main branch without committing files.")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		if widgets.Button(c, colors, word("初始化 Git", "Initialize Git"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}).Disabled(strings.TrimSpace(m.WorkspaceRoot) == "").Clicked() {
			root := m.WorkspaceRoot
			beginGitOperation(c, w, word("正在初始化", "Initializing"), func(ctx context.Context) gitOperationResult {
				out, err := git.Initialize(root)
				return gitOperationResult{text: out, err: err}
			})
		}
		if w.Status != "" {
			ui.Text(c, w.Status).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
		}
		return true
	}
	w.reloadStashesIfNeeded()
	pushReason := w.pushDisabledReason()
	dirtyBlocksPush := pushReason != "" && w.isDirty()
	ui.Row(c).Gap(design.Sp(1.5)).Wrap().AlignItems(ui.Center).Children(func() {
		if actionButtonWithReason(c, colors, word("推送…", "Push…"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}, pushReason) {
			w.requestRemote(m.WorkspaceRoot, "push")
		}
		if w.RepositoryStatus != nil && w.RepositoryStatus.Behind > 0 && w.RepositoryStatus.InProgressOp == git.OperationNone {
			syncReason := ""
			if w.Operation != nil {
				syncReason = word("Git 操作进行中。", "Git action in progress.")
			} else if w.isDirty() {
				syncReason = word("拉取同步前请先提交或暂存本地更改。", "Commit or stash local changes before syncing with upstream.")
			}
			if actionButtonWithReason(c, colors, word("变基拉取…", "Pull --rebase…"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}, syncReason) {
				w.PullSyncMode = "rebase"
			}
			if actionButtonWithReason(c, colors, word("合并拉取…", "Pull --no-rebase…"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}, syncReason) {
				w.PullSyncMode = "merge"
			}
		}
		if dirtyBlocksPush {
			ui.Text(c, pushReason).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		}
		if w.isDirty() {
			if widgets.Button(c, colors, word("暂存当前更改…", "Stash changes…"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Disabled(w.Operation != nil).Clicked() {
				w.StashCreateOpen = !w.StashCreateOpen
			}
		}
		if actionButtonWithReason(c, colors, word("核对草稿 PR…", "Review draft PR…"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}, w.createPRDisabledReason()) {
			w.RequestPR(m.WorkspaceRoot)
		}
		if actionButtonWithReason(c, colors, word("发布仓库…", "Publish repository…"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}, w.publishDisabledReason()) {
			w.PublishOpen = !w.PublishOpen
			w.PublishReview = false
			if w.PublishName == "" {
				w.PublishName = filepath.Base(m.WorkspaceRoot)
			}
		}
	})
	if w.PublishOpen {
		paintPublish(c, m, fg, muted)
	}
	paintStashSection(c, m, fg, muted)
	return false
}

func actionButtonWithReason(c *ui.Context, colors fonttheme.Colors, label string, spec widgets.ButtonSpec, reason string) bool {
	clicked := false
	disabled := reason != ""
	spec.Disabled = disabled
	ui.Row(c).Shrink(0).Tooltip(reason).Children(func() {
		if widgets.Button(c, colors, label, spec).Disabled(disabled).Tooltip(reason).Clicked() {
			clicked = true
		}
	})
	return clicked
}

func paintPublish(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	w.finishPublishPrepare(m)
	if !w.PublishReview {
		ui.Text(c, word("填写已有 HTTPS/SSH 远端 URL，或用已登录的 gh 创建 GitHub 仓库。新仓库默认私有。", "Enter an existing HTTPS/SSH remote URL, or create a GitHub repository using your signed-in gh account. New repositories default to private.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		ui.Text(c, GitLocale("publish.description")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		ui.Text(c, GitLocale("publish.note")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		coss.Input(c, &w.PublishRemoteURL, coss.InputOptions{Size: coss.InputSM, Placeholder: word("已有远端 URL（可留空）", "Existing remote URL (optional)")})
		coss.Input(c, &w.PublishName, coss.InputOptions{Size: coss.InputSM, Placeholder: word("仓库名称或 owner/name", "Repository name or owner/name")})
		if strings.TrimSpace(w.PublishRemoteURL) == "" {
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Wrap().AlignItems(ui.Center).Children(func() {
				privateLabel := word("私有", "Private")
				publicLabel := word("公开", "Public")
				if w.PublishPublic {
					publicLabel = "▸ " + publicLabel
				} else {
					privateLabel = "▸ " + privateLabel
				}
				if coss.Button(c, privateLabel, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Pressed: !w.PublishPublic}).Clicked() {
					w.PublishPublic = false
				}
				if coss.Button(c, publicLabel, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Pressed: w.PublishPublic}).Clicked() {
					w.PublishPublic = true
				}
			})
		}
		preparing := w.isPublishPreparing()
		reviewLabel := word("核对发布目标", "Review publish target")
		if preparing {
			reviewLabel = word("正在核对发布目标…", "Checking publish destination…")
		}
		if widgets.Button(c, colors, reviewLabel, widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall, Disabled: preparing}).Disabled(preparing).Clicked() {
			w.setInvalidate(c.Services().Invalidate)
			w.requestPublishPrepare(m, git.PublishInput{Name: w.PublishName, RemoteURL: w.PublishRemoteURL, Public: w.PublishPublic})
		}
		if widgets.Button(c, colors, word("取消发布", "Cancel publish"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
			w.PublishOpen, w.PublishReview = false, false
		}
		return
	}
	input := w.ReviewedPublish
	target := input.RemoteURL
	if target == "" {
		visibility := word("私有", "private")
		if input.Public {
			visibility = word("公开，任何人可查看", "public, visible to everyone")
		}
		target = "GitHub " + input.Name + " (" + visibility + ")"
	}
	ui.Text(c, word("发布目标：", "Publish destination: ")+target).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	ui.Text(c, word("将设置 origin；若已有提交，会上传当前分支及其提交历史。空仓库仅设置远端。未提交文件与编辑器草稿不会上传。", "This sets origin and uploads the current branch and its commit history when commits exist. An empty repository gets the remote only. Uncommitted files and editor drafts are excluded.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Wrap().AlignItems(ui.Center).Children(func() {
		if widgets.Button(c, colors, word("确认发布仓库", "Confirm publish repository"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}).Clicked() {
			if !captionAdmitted(m) {
				return
			}
			root := m.WorkspaceRoot
			w.PublishReview = false
			beginGitOperation(c, w, word("正在发布仓库", "Publishing repository"), func(ctx context.Context) gitOperationResult {
				result, err := git.PublishRepositoryWithResult(root, input)
				return gitOperationResult{text: result.Output, repositoryURL: result.URL, err: err}
			})
		}
		if widgets.Button(c, colors, word("返回修改", "Back"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
			w.PublishReview = false
		}
		if widgets.Button(c, colors, word("取消发布", "Cancel publish"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
			w.PublishOpen, w.PublishReview = false, false
		}
	})
}

func pushReviewText(plan git.PushPlan) string {
	text := fmt.Sprintf("%s → %s/%s\n%s", plan.Branch, plan.Remote, plan.Target, plan.URL)
	if plan.DefaultBranch {
		text += "\n" + word("目标是默认分支。仅在确认要更新它时继续。", "The destination is the default branch. Continue only if you intend to update it.")
	}
	return text
}

func paintInProgressBanner(c *ui.Context, m Model, fg, muted ui.Color) {
	w := m.Workbench
	if w == nil || w.RepositoryStatus == nil || w.RepositoryStatus.InProgressOp == git.OperationNone {
		return
	}
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	status := *w.RepositoryStatus
	opLabel := inProgressOpLabel(status.InProgressOp)
	summary := fmt.Sprintf(word("进行中：%s", "In progress: %s"), opLabel)
	if status.UnmergedCount > 0 {
		summary = fmt.Sprintf(word("进行中：%s（%d 个冲突文件）", "In progress: %s (%d conflicted files)"), opLabel, status.UnmergedCount)
	}
	continueReason := ""
	if w.Operation != nil {
		continueReason = word("Git 操作进行中。", "Git action in progress.")
	} else if status.UnmergedCount > 0 {
		continueReason = word("请先解决并暂存所有冲突文件后再继续。", "Resolve and stage all conflicted files before continuing.")
	}
	ui.Row(c).FillWidth().MinWidth(0).Padding(design.Sp(1.5), design.Sp(2)).Gap(design.Sp(1.5)).Wrap().AlignItems(ui.Center).Radius(design.RadiusMD).Border(0.5, c.Theme().Danger).Background(c.Theme().SurfaceHover).Children(func() {
		ui.Text(c, summary).FontSize(fonttheme.InterfaceSize(11)).Bold().TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if actionButtonWithReason(c, colors, word("继续", "Continue"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}, continueReason) {
			if !captionAdmitted(m) {
				return
			}
			root := m.WorkspaceRoot
			beginGitOperation(c, w, word("正在继续操作…", "Continuing operation…"), func(ctx context.Context) gitOperationResult {
				if _, err := git.ContinueOperationContext(ctx, root); err != nil {
					return gitOperationResult{err: err}
				}
				return gitOperationResult{text: word("已完成进行中的 Git 操作。", "Completed in-progress Git operation.")}
			})
		}
		if widgets.Button(c, colors, word("中止…", "Abort…"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
			w.AbortOpConfirm = true
		}
	})
}

func paintSyncAndOpDialogs(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil {
		return
	}
	if w.PullSyncMode != "" {
		mode := w.PullSyncMode
		open := true
		ui.DialogBase(c.Key("pull-sync-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				title := word("使用变基拉取同步上游？", "Sync with upstream using Pull --rebase?")
				desc := word("将执行 git pull --rebase，把本地提交重放到上游最新提交之上。若发生冲突，可在顶部状态栏继续或中止。", "Runs git pull --rebase to replay local commits on top of upstream. If conflicts occur, you can continue or abort from the top banner.")
				confirmLabel := word("确认变基拉取", "Pull --rebase")
				if mode == "merge" {
					title = word("使用合并拉取同步上游？", "Sync with upstream using Pull --no-rebase?")
					desc = word("将执行 git pull --no-rebase --no-edit，合并上游提交到当前分支。若发生冲突，可在顶部状态栏继续或中止。", "Runs git pull --no-rebase --no-edit to merge upstream commits into the current branch. If conflicts occur, you can continue or abort from the top banner.")
					confirmLabel = word("确认合并拉取", "Pull --no-rebase")
				}
				ui.Text(c, title).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				ui.Text(c, desc).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.PullSyncMode = ""
					}
					if widgets.Button(c, colors, confirmLabel, widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.PullSyncMode = ""
						root := m.WorkspaceRoot
						if mode == "merge" {
							beginGitOperation(c, w, word("正在合并拉取…", "Pulling with merge…"), func(ctx context.Context) gitOperationResult {
								if _, err := git.PullMergeContext(ctx, root); err != nil {
									return gitOperationResult{err: err}
								}
								return gitOperationResult{text: word("已完成合并拉取。", "Pull merge completed.")}
							})
						} else {
							beginGitOperation(c, w, word("正在变基拉取…", "Pulling with rebase…"), func(ctx context.Context) gitOperationResult {
								if _, err := git.PullRebaseContext(ctx, root); err != nil {
									return gitOperationResult{err: err}
								}
								return gitOperationResult{text: word("已完成变基拉取。", "Pull rebase completed.")}
							})
						}
					}
				})
			})
		})
		if !open {
			w.PullSyncMode = ""
		}
	}

	if w.AbortOpConfirm {
		opLabel := ""
		if w.RepositoryStatus != nil {
			opLabel = inProgressOpLabel(w.RepositoryStatus.InProgressOp)
		}
		open := true
		ui.DialogBase(c.Key("abort-op-dialog"), &open, func(backdrop, panel ui.Element) {
			chrome.DialogSurfaceTheme(c, backdrop, panel, c.Theme(), 480, 20).MaxHeightPercent(88).Gap(design.Sp(3)).Children(func() {
				ui.Text(c, word("中止进行中的 Git 操作？", "Abort in-progress Git operation?")).FontSize(fonttheme.InterfaceSize(16)).Bold().TextColor(fg)
				if opLabel != "" {
					ui.Text(c, opLabel).Font("monospace").FontSize(fonttheme.InterfaceSize(12)).TextColor(fg)
				}
				ui.Text(c, word("将中止当前操作并恢复到操作开始前的状态，尚未提交的冲突解决进度会被丢弃。", "Aborts the current operation and restores the repository to its pre-operation state. Uncommitted conflict resolution progress will be discarded.")).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted).Wrap()
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(design.Sp(1.5)).Children(func() {
					if widgets.Button(c, colors, word("取消", "Cancel"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
						w.AbortOpConfirm = false
					}
					if widgets.Button(c, colors, word("确认中止", "Abort operation"), widgets.ButtonSpec{Variant: widgets.ButtonDanger, Size: widgets.ButtonSmall, Disabled: w.Operation != nil}).Disabled(w.Operation != nil).Clicked() {
						if !captionAdmitted(m) {
							return
						}
						w.AbortOpConfirm = false
						root := m.WorkspaceRoot
						beginGitOperation(c, w, word("正在中止操作…", "Aborting operation…"), func(ctx context.Context) gitOperationResult {
							if _, err := git.AbortOperationContext(ctx, root); err != nil {
								return gitOperationResult{err: err}
							}
							return gitOperationResult{text: word("已中止进行中的 Git 操作。", "Aborted in-progress Git operation.")}
						})
					}
				})
			})
		})
		if !open {
			w.AbortOpConfirm = false
		}
	}
}
