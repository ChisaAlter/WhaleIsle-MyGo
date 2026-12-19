package diffsurface

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

// Workbench is window-owned Git UI state. No operation stages or pushes implicitly.
type Workbench struct {
	captionReview *captionReviewState
	loader        *workbenchLoader
	hunkReview    *hunkReviewState
	hunkDiscard   *hunkDiscardState
	Progress      *git.Progress
	LastStack     *git.StackResult
	Remote        *remoteWorkflowState
	Commit        *commitSelectionState
	// CommitOpen mounts the commit form as an in-app dialog; the pane keeps only
	// the launcher so the diff stays readable.
	CommitOpen                                bool
	View                                      patchViewState
	Discard                                   *git.DiscardPlan
	Root                                      string
	BaseRef, CompareQuery, CompareError       string
	CompareOpen                               bool
	CompareBranches                           []git.Branch
	comparison                                *comparisonRequest
	CommitRef, CommitShortHash, StashRef      string
	CommitDetail                              *git.CommitDetail
	CommitDetailHash, CommitDetailError       string
	CommitDetailCollapsed                     bool
	commitDetailRequest                       *commitDetailRequest
	CommitBranchTarget                        *git.CommitEntry
	CommitBranchName                          string
	CommitCherryPickTarget                    *git.CommitEntry
	CommitRevertTarget                        *git.CommitEntry
	HistoryCopiedHash                         string
	HistoryOpen, HistoryLoaded                bool
	HistoryQuery, HistoryError                string
	HistoryCommits                            []git.CommitEntry
	HistoryHasMore                            bool
	historyRequest                            *commitListRequest
	Stashes                                   []git.StashEntry
	StashLoaded                               bool
	StashError, StashMessage                  string
	StashCreateOpen, StashIncludeUntracked    bool
	StashDropTarget                           *git.StashEntry
	stashListRequest                          *stashListRequest
	invalidate                                func()
	localAdmission                            func() bool
	Changes                                   []git.Change
	Staged                                    bool
	AgainstHEAD                               bool
	Message, Status, ReviewToken, ReviewText  string
	Loaded                                    bool
	Branches                                  []git.Branch
	branchesRequest                           *branchListRequest
	BranchesOpen                              bool
	BranchDeleteTarget                        string
	BranchDeleteForce                         bool
	BranchRenameTarget, BranchRenameInput     string
	BranchMergeTarget, BranchRebaseTarget     string
	PullSyncMode                              string
	AbortOpConfirm                            bool
	RepositoryToolsOpen                       bool
	BranchQuery, BranchName, BranchStatus     string
	Repository                                bool
	RepositoryStatus                          *git.RepositoryStatus
	RepositoryStatusError                     string
	repositoryStatusRequest                   *repositoryStatusRequest
	Operation                                 *gitOperation
	PublishOpen, PublishReview, PublishPublic bool
	PublishName, PublishRemoteURL             string
	ReviewedPublish                           git.PublishInput
	PushAfterCommit                           bool
	ReviewedPush                              git.PushPlan
	pendingCaptionAction                      string
	pendingCaptionRoot                        string
	pendingCaptionGen                         uint64
}

func word(zh, en string) string {
	return i18n.Pick(zh, en)
}
func refreshWorkbench(m Model) {
	if m.Workbench != nil {
		w := m.Workbench
		w.cancelCommitPreparation()
		w.cancelRemotePreparation()
		rootChanged := (w.Root != "" && w.Root != m.WorkspaceRoot) || (w.loader != nil && w.loader.currentRoot() != "" && w.loader.currentRoot() != m.WorkspaceRoot)
		if rootChanged {
			if m.Text != nil {
				*m.Text = ""
			}
			if m.ErrMsg != nil {
				*m.ErrMsg = ""
			}
			if m.PathFilter != nil {
				*m.PathFilter = ""
			}
			w.resetStateForRoot(m.WorkspaceRoot, w.invalidate)
		}
		w.requestReload(m.WorkspaceRoot, true)
	}
	refreshWithForce(m, true)
}
func (w *Workbench) isReadOnlyDiffScope() bool {
	return w != nil && (w.BaseRef != "" || w.CommitRef != "" || w.StashRef != "")
}

func scopeDiff(m Model, path string, staged bool) {
	if m.PathFilter != nil {
		*m.PathFilter = path
	}
	if m.Workbench != nil {
		m.Workbench.CancelComparison()
		m.Workbench.BaseRef = ""
		m.Workbench.CommitRef = ""
		m.Workbench.CommitShortHash = ""
		m.Workbench.clearCommitDetail()
		m.Workbench.StashRef = ""
		m.Workbench.Staged = staged
		m.Workbench.AgainstHEAD = false
	}
	refreshWithForce(m, true)
}

func returnToWorktreeDiff(m Model) {
	if m.PathFilter != nil {
		*m.PathFilter = ""
	}
	if m.Workbench != nil {
		m.Workbench.CancelComparison()
		m.Workbench.BaseRef = ""
		m.Workbench.CommitRef = ""
		m.Workbench.CommitShortHash = ""
		m.Workbench.clearCommitDetail()
		m.Workbench.StashRef = ""
		m.Workbench.Staged = false
		m.Workbench.AgainstHEAD = true
	}
	refreshWithForce(m, true)
}
func paintWorkbench(c *ui.Context, m Model, fg, muted ui.Color) {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	if w == nil {
		return
	}
	if w.captionReview != nil {
		seat := w.captionReview
		if seat.root == m.WorkspaceRoot && w.Root == seat.root && seat.valid != nil && seat.valid() {
			return // The same review controls are already mounted in the root modal.
		}
		closeCaptionReview(w, seat)
	}
	w.setInvalidate(c.Services().Invalidate)
	rootChanged := (w.Root != "" && w.Root != m.WorkspaceRoot) || (w.loader != nil && w.loader.currentRoot() != "" && w.loader.currentRoot() != m.WorkspaceRoot)
	if rootChanged {
		if m.Text != nil {
			*m.Text = ""
		}
		if m.ErrMsg != nil {
			*m.ErrMsg = ""
		}
		if m.PathFilter != nil {
			*m.PathFilter = ""
		}
		w.resetStateForRoot(m.WorkspaceRoot, c.Services().Invalidate)
		w.requestReload(m.WorkspaceRoot, true)
		refreshWithForce(m, true)
	} else if !w.Loaded {
		w.bindRoot(m.WorkspaceRoot)
		needDiff := !w.isReloading(m.WorkspaceRoot) && !w.hasReloadResultForRoot(m.WorkspaceRoot)
		w.requestReload(m.WorkspaceRoot, false)
		if needDiff {
			refreshWithForce(m, false)
		}
	} else {
		w.bindRoot(m.WorkspaceRoot)
	}
	w.finishAsync(m)
	ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).Padding(design.Sp(1), design.Sp(3), design.Sp(1), design.Sp(3)).Label(word("工作区差异", "Diff panel")).Children(func() {
		paintInProgressBanner(c, m, fg, muted)
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Wrap().AlignItems(ui.Center).Children(func() {
			paintDiffScope(c, m)
			if widgets.Button(c, colors, word("比较分支…", "Compare branch…"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(!w.Repository || w.Operation != nil).Clicked() {
				w.CompareOpen = !w.CompareOpen
				if w.CompareOpen {
					w.requestCompareBranches(false)
				}
			}
			if widgets.Button(c, colors, word("提交历史…", "Commit history…"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(!w.Repository || w.Operation != nil).Clicked() {
				w.HistoryOpen = !w.HistoryOpen
				if w.HistoryOpen {
					w.requestCommitHistory(false, false)
				}
			}
			if actionButtonWithReason(c, colors, word("提交…", "Commit…"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}, w.commitDisabledReason()) {
				w.CommitOpen = true
			}
			if widgets.Button(c, colors, word("仓库操作", "Repository actions"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Clicked() {
				w.RepositoryToolsOpen = !w.RepositoryToolsOpen
				if w.RepositoryToolsOpen {
					w.reloadStashesIfNeeded()
				}
			}
			if (w.CommitRef != "" || w.StashRef != "") && widgets.Button(c, colors, word("返回工作区差异", "Worktree changes"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Clicked() {
				returnToWorktreeDiff(m)
			}
		})
		if w.CompareOpen || w.comparison != nil {
			paintComparison(c, m, fg, muted)
		}
		if w.HistoryOpen {
			paintCommitHistory(c, m, fg, muted)
		}
		if w.RepositoryToolsOpen || w.PublishOpen || w.Remote != nil {
			ui.Scroll(c).FillWidth().MinHeight(0).MaxHeight(320).Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Children(func() {
					if !paintRepositoryActions(c, m, fg, muted) {
						paintBranches(c, m, fg, muted)
					}
				})
			})
		} else {
			drawGitProgress(c, w.Progress, fg, muted, func() { w.Progress = nil }, false)
			statusText := ""
			statusTooltip := ""
			if !w.Loaded && w.isReloading(m.WorkspaceRoot) {
				statusText = word("正在加载仓库状态…", "Loading repository status…")
			} else if !w.Repository {
				statusText = i18n.T(i18n.KeyDiffNotRepo)
			} else if w.Status != "" {
				statusText = w.Status
				statusTooltip = w.Status
			}
			ui.Row(c).FillWidth().MinWidth(0).MinHeight(18).AlignItems(ui.Center).Children(func() {
				if statusText != "" {
					el := ui.Text(c, statusText).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(12)).SingleLine().Ellipsis("…").TextColor(muted)
					if statusTooltip != "" {
						el.Tooltip(statusTooltip)
					}
				}
			})
		}
		paintDiscard(c, m, fg, muted)
		paintStashDropDialog(c, m, fg, muted)
		paintBranchDialogs(c, m, fg, muted)
		paintSyncAndOpDialogs(c, m, fg, muted)
		paintCommitActionDialogs(c, m, fg, muted)
		commitDialog(c, m, fg, muted)
	})
}

func paintDiffScope(c *ui.Context, m Model) {
	w := m.Workbench
	caption := word("工作区修改", "Worktree changes")
	if w.CommitRef != "" {
		short := w.CommitShortHash
		if short == "" && len(w.CommitRef) > 7 {
			short = w.CommitRef[:7]
		} else if short == "" {
			short = w.CommitRef
		}
		caption = word("提交：", "Commit: ") + short
	} else if w.StashRef != "" {
		caption = w.StashRef
	} else if w.BaseRef != "" {
		caption = w.BaseRef + "…HEAD"
	} else if w.Staged {
		caption = word("已暂存", "Staged changes")
	} else if !w.AgainstHEAD {
		caption = word("未暂存", "Unstaged changes")
	}
	ui.MenuButton(c, caption, func(menu *ui.Menu) {
		if menu.Item(word("工作区全部修改", "All worktree changes")).Checked(w.AgainstHEAD && !w.isReadOnlyDiffScope()).Chosen() {
			returnToWorktreeDiff(m)
		}
		if menu.Item(word("未暂存", "Unstaged changes")).Checked(!w.AgainstHEAD && !w.Staged && !w.isReadOnlyDiffScope()).Chosen() {
			scopeDiff(m, "", false)
		}
		if menu.Item(word("已暂存", "Staged changes")).Checked(!w.AgainstHEAD && w.Staged && !w.isReadOnlyDiffScope()).Chosen() {
			scopeDiff(m, "", true)
		}
		if len(w.Changes) > 0 {
			menu.Separator()
			for _, change := range w.Changes {
				if menu.Item(change.Path).Checked(m.PathFilter != nil && *m.PathFilter == change.Path).Chosen() {
					scopeDiff(m, change.Path, !change.Unstaged())
				}
			}
		}
	}).Key(m.WorkspaceRoot).MinHeight(28).Disabled(!w.Repository || w.Operation != nil)
}
