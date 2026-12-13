package diffsurface

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"strings"
	"time"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

type commitSelectionState struct {
	CaptionAction                 string
	Excluded                      map[string]bool
	NewBranch                     string
	MakeBranch, LargeAcknowledged bool
	Amend                         bool
	HeadMessageError              string
	headMessageTask               *headMessageRequest
	LargeFiles                    []git.LargeFile
	ScanError                     string
	Plan                          *git.SelectedCommitPlan
	MessageSnapshot               string
	Task                          *commitPreparation
	Push                          bool
	PushPlan                      git.PushPlan
	Source                        string
	WantPR                        bool
	PRDraft                       bool
	PRTitle, PRBody               string
	PRPlan                        *git.PullRequestPlan
	StackPlan                     *git.StackPlan
}
type headMessageResult struct {
	message string
	err     error
}
type headMessageRequest struct {
	root   string
	gen    uint64
	cancel context.CancelFunc
	exited <-chan struct{}
	done   chan headMessageResult
}
type commitPrepared struct {
	plan            git.SelectedCommitPlan
	message, source string
	push            git.PushPlan
	pr              *git.PullRequestPlan
	stack           git.StackPlan
	err             error
}
type commitPreparation struct {
	root   string
	gen    uint64
	cancel context.CancelFunc
	exited <-chan struct{}
	done   chan commitPrepared
	push   bool
}

func (w *Workbench) commitState() *commitSelectionState {
	if w.Commit == nil {
		w.Commit = &commitSelectionState{Excluded: map[string]bool{}, PRDraft: true}
	}
	return w.Commit
}
func (w *Workbench) invalidateCommitReview() {
	if w.Commit != nil {
		w.Commit.Plan = nil
		w.Commit.PRPlan = nil
		w.Commit.StackPlan = nil
		w.Commit.Source = ""
	}
	w.ReviewToken = ""
	w.ReviewText = ""
}
func (w *Workbench) cancelHeadCommitMessage() {
	if w.Commit != nil && w.Commit.headMessageTask != nil {
		w.Commit.headMessageTask.cancel()
		w.Commit.headMessageTask = nil
	}
}

func (w *Workbench) requestHeadCommitMessage(root string) {
	if w == nil || strings.TrimSpace(root) == "" {
		return
	}
	s := w.commitState()
	w.cancelHeadCommitMessage()
	gen := w.bindRoot(root)
	req := &headMessageRequest{root: root, gen: gen, done: make(chan headMessageResult, 1)}
	s.headMessageTask = req
	s.HeadMessageError = ""
	loader, invalidate := w.loader, w.invalidate
	ops := gitOps
	task := git.StartHeadCommitMessageRead(10*time.Second, root, ops.readHeadCommitMessage, true, func(msg string, err error) {
		req.done <- headMessageResult{message: msg, err: err}
		if loader != nil {
			loader.notify()
		} else if invalidate != nil {
			invalidate()
		}
	})
	req.cancel = task.Cancel
	req.exited = task.Done()
	w.trackTask(task)
}

func (w *Workbench) finishHeadCommitMessage() {
	if w == nil || w.Commit == nil || w.Commit.headMessageTask == nil {
		return
	}
	req := w.Commit.headMessageTask
	if req.root != w.Root || (req.gen != 0 && req.gen != w.currentGen()) {
		w.cancelHeadCommitMessage()
		return
	}
	select {
	case res := <-req.done:
		w.Commit.headMessageTask = nil
		if res.err != nil {
			w.Commit.HeadMessageError = errcopy.Under(word("读取上次提交说明失败。", "Failed to load the last commit message."), res.err)
		} else {
			w.Commit.HeadMessageError = ""
			if w.Commit.Amend {
				w.Message = res.message
			}
		}
	default:
	}
}

func (w *Workbench) headAlreadyPushed() bool {
	return w != nil && w.RepositoryStatus != nil && w.RepositoryStatus.HasUpstream && w.RepositoryStatus.Ahead == 0
}

func (w *Workbench) cancelCommitPreparation() {
	w.cancelHeadCommitMessage()
	if w.Commit != nil && w.Commit.Task != nil {
		w.Commit.Task.cancel()
		w.Commit.Task = nil
		if w.Progress != nil {
			w.Progress.Finish(word("准备已取消", "Preparation canceled"), false)
		}
	}
	w.invalidateCommitReview()
}
func (w *Workbench) selectedCommitPaths() []string {
	s := w.commitState()
	var paths []string
	for _, c := range w.Changes {
		if !s.Excluded[c.Path] {
			paths = append(paths, c.Path)
		}
	}
	return paths
}

// RequestCommit routes all native entry points to the same selection/review flow.
func (w *Workbench) RequestCommit(root, message string) {
	if w == nil {
		return
	}
	w.cancelCommitPreparation()
	w.cancelRemotePreparation()
	w.Remote = nil
	w.pendingCaptionAction = ""
	w.pendingCaptionRoot = ""
	w.pendingCaptionGen = 0
	if w.Root != "" && w.Root != root {
		w.resetStateForRoot(root, w.invalidate)
	}
	w.requestReload(root, w.Loaded && w.Root == root)
	w.commitState().CaptionAction = ""
	w.Message = message
	w.Status = word("选择本次提交的文件并核对实际 diff。", "Select the files for this commit, then review the exact diff.")
}
func finishCommitPreparation(m Model) {
	w := m.Workbench
	if w == nil || w.Commit == nil || w.Commit.Task == nil {
		return
	}
	s := w.Commit
	task := s.Task
	if task.root != m.WorkspaceRoot || (task.gen != 0 && task.gen != w.currentGen()) {
		w.cancelCommitPreparation()
		return
	}
	select {
	case result := <-task.done:
		task.cancel()
		s.Task = nil
		if result.err != nil {
			w.Status = errcopy.Sentence(result.err)
			return
		}
		s.Plan = &result.plan
		s.StackPlan = &result.stack
		s.PRPlan = result.pr
		if result.pr != nil {
			s.PRTitle, s.PRBody = result.pr.Title, result.pr.Body
		}
		s.MessageSnapshot = result.message
		s.Source = result.source
		s.Push, s.PushPlan = task.push, result.push
		w.Message = result.message
		w.ReviewText = result.plan.Patch
		w.ReviewToken = "selected"
		w.CancelComparison()
		w.BaseRef = ""
		w.CommitRef = ""
		w.CommitShortHash = ""
		w.StashRef = ""
		w.Status = word("核对下方所选文件的完整 diff，再确认。未选文件的暂存内容保持不变。", "Review the selected files' complete diff below, then confirm. Unselected staging is preserved.")
	default:
	}
}
func beginCommitPreparation(c *ui.Context, m Model, push, createPR bool) {
	if !captionAdmitted(m) {
		return
	}
	w := m.Workbench
	s := w.commitState()
	if s.Task != nil || w.Operation != nil {
		return
	}
	paths := w.selectedCommitPaths()
	if !s.Amend && len(paths) == 0 {
		w.Status = word("至少选择一个文件", "Select at least one file")
		return
	}
	if s.ScanError != "" {
		w.Status = s.ScanError
		return
	}
	for _, f := range s.LargeFiles {
		if !s.Excluded[f.Path] && !s.LargeAcknowledged {
			w.Status = word("所选文件超过 100 MiB；请排除或明确保留后重试。", "A selected file exceeds 100 MiB. Exclude it or explicitly keep large files before reviewing.")
			return
		}
	}
	branch := ""
	if s.Amend {
		createPR = false
		if w.headAlreadyPushed() {
			push = false
		}
	} else if s.MakeBranch {
		branch = strings.TrimSpace(s.NewBranch)
		if branch == "" {
			w.Status = word("请填写新分支名称", "Enter a new branch name")
			return
		}
	}
	largeAcknowledged := s.LargeAcknowledged
	amend := s.Amend
	root, message := m.WorkspaceRoot, w.Message
	prTitle, prBody, prDraft := s.PRTitle, s.PRBody, s.PRDraft
	w.setInvalidate(c.Services().Invalidate)
	gen := w.bindRoot(root)
	task := &commitPreparation{root: root, gen: gen, done: make(chan commitPrepared, 1), push: push}
	w.invalidateCommitReview()
	s.Task = task
	w.Status = ""
	loader := w.loader
	invalidate := c.Services().Invalidate
	progress := git.NewProgress(root, word("正在准备所选文件…", "Preparing selected files…"), invalidate)
	w.Progress = progress
	in := git.CommitPreparationInput{
		Root:                   root,
		Paths:                  paths,
		Branch:                 branch,
		Amend:                  amend,
		Message:                message,
		LargeAcknowledged:      largeAcknowledged,
		Push:                   push,
		CreatePR:               createPR,
		PRTitle:                prTitle,
		PRBody:                 prBody,
		PRDraft:                prDraft,
		GeneratingMessagePhase: word("正在生成提交说明…", "Generating commit message…"),
		DonePhase:              word("核对内容已准备好", "Review ready"),
		FailedPhase:            word("准备失败，可重试或手写说明", "Preparation failed; retry or enter a message"),
	}
	asyncTask := git.StartCommitPreparation(2*time.Minute, progress, in, func(out git.CommitPreparationOutput) {
		task.done <- commitPrepared{
			plan:    out.Plan,
			message: out.Message,
			source:  out.Source,
			push:    out.Push,
			pr:      out.PR,
			stack:   out.Stack,
			err:     out.Err,
		}
		if loader != nil {
			loader.notify()
		} else if invalidate != nil {
			invalidate()
		}
	})
	task.cancel = asyncTask.Cancel
	task.exited = asyncTask.Done()
	w.trackTask(asyncTask)
}

func paintCommitPreparation(c *ui.Context, m Model, fg, muted ui.Color) bool {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	finishCommitPreparation(m)
	w := m.Workbench
	if w.Commit == nil || w.Commit.Task == nil {
		return false
	}
	ui.Text(c, word("正在准备所选文件并生成说明…", "Preparing the selected files and generating a message…")).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	ui.Text(c, word("生成失败可重试或手写说明；此时还未创建提交。", "If generation fails, retry or write a message. No commit has been created yet.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	if widgets.Button(c, colors, word("取消准备", "Cancel preparation"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
		w.cancelCommitPreparation()
		w.Status = word("已取消，可修改选择或手写说明。", "Canceled. Change the selection or enter a message.")
	}
	return true
}
func paintCommitCheckbox(c *ui.Context, w *Workbench, path string) {
	s := w.commitState()
	selected := !s.Excluded[path]
	if coss.Checkbox(c, &selected, "", coss.CheckOptions{Label: path}).Changed() {
		s.Excluded[path] = !selected
		s.LargeAcknowledged = false
		w.invalidateCommitReview()
	}
}
func paintCommitSelection(c *ui.Context, m Model, fg, muted ui.Color) {
	paintCommitSelectionWithBar(c, m, fg, muted, true)
}

func paintCommitSelectionWithBar(c *ui.Context, m Model, fg, muted ui.Color, showSelectBar bool) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	w := m.Workbench
	s := w.commitState()
	ui.Text(c, word("勾选文件将提交其已保存的完整工作副本（含该文件未暂存修改）；未勾选的暂存保持不变。", "Checked files commit their complete saved working copies, including unstaged edits. Unchecked staging is preserved.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	if showSelectBar {
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1.5)).Children(func() {
			if widgets.Button(c, colors, word("全选", "Select all"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Shrink(0).Clicked() {
				s.Excluded = map[string]bool{}
				s.LargeAcknowledged = false
				w.invalidateCommitReview()
			}
			if widgets.Button(c, colors, word("全不选", "Select none"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Shrink(0).Clicked() {
				for _, ch := range w.Changes {
					s.Excluded[ch.Path] = true
				}
				s.LargeAcknowledged = false
				w.invalidateCommitReview()
			}
		})
	}
	if s.ScanError != "" {
		ui.Text(c, word("大文件扫描失败：", "Large-file scan failed: ")+s.ScanError).FontSize(fonttheme.InterfaceSize(10)).TextColor(fg)
	}
	if len(s.LargeFiles) > 0 {
		ui.Text(c, word("警告：以下文件超过 100 MiB，远端可能拒绝。", "Warning: these files exceed 100 MiB and may be rejected by the remote.")).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
		ui.Text(c, GitLocale("commit.largeFileWarning")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		ui.Text(c, GitLocale("commit.largeFileHint")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
		for _, file := range s.LargeFiles {
			f := file
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
				ui.Text(c, fmt.Sprintf("%s · %.2f MiB", f.Path, float64(f.Size)/(1024*1024))).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(fonttheme.InterfaceSize(10)).TextColor(fg)
				caption := word("排除此文件", "Exclude file")
				if s.Excluded[f.Path] {
					caption = word("已排除（点此包含）", "Excluded (include)")
				}
				if coss.Button(c, caption, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Shrink(0).Clicked() {
					s.Excluded[f.Path] = !s.Excluded[f.Path]
					s.LargeAcknowledged = false
					w.invalidateCommitReview()
				}
			})
		}
		if coss.Checkbox(c, &s.LargeAcknowledged, word("保留仍被勾选的大文件；我已了解风险，并愿意继续", "Keep checked large files; I understand they may be rejected"), coss.CheckOptions{}).Changed() {
			w.invalidateCommitReview()
		}
	}
	w.finishHeadCommitMessage()
	amendChanged := coss.Checkbox(c, &s.Amend, word("修订上次提交 (Amend)", "Amend last commit (Amend)"), coss.CheckOptions{Key: "commit-amend"}).Changed()
	if amendChanged {
		w.invalidateCommitReview()
		if s.Amend {
			s.MakeBranch = false
			s.NewBranch = ""
			s.WantPR = false
			w.setInvalidate(c.Services().Invalidate)
			w.requestHeadCommitMessage(m.WorkspaceRoot)
		} else {
			w.cancelHeadCommitMessage()
			s.HeadMessageError = ""
		}
	}
	headPushed := w.headAlreadyPushed()
	if s.Amend {
		if s.HeadMessageError != "" {
			ui.Text(c, s.HeadMessageError).FontSize(fonttheme.InterfaceSize(10)).TextColor(c.Theme().Danger)
		}
		if headPushed {
			tokens := design.For(c)
			ui.Row(c).FillWidth().MinWidth(0).Padding(design.Sp(1.5), design.Sp(2)).Radius(design.RadiusSM).Border(0.5, tokens.DestructiveForeground).Children(func() {
				ui.Text(c, word("此提交已推送至上游，修订将改写提交历史；已禁用直接普通推送。", "This commit has already been pushed to upstream; amending will rewrite commit history. Ordinary push is disabled.")).
					FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(11)).TextColor(tokens.DestructiveForeground)
			})
		}
	}
	messagePlaceholder := word("提交说明（留空自动生成，可修改后确认）", "Commit message (leave empty to generate, then review)")
	if s.Amend && s.headMessageTask != nil {
		messagePlaceholder = word("正在读取上次提交说明…", "Loading last commit message…")
	}
	ui.Text(c, GitLocale("commit.message")).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	messageChanged := coss.Input(c, &w.Message, coss.InputOptions{Size: coss.InputSM, Placeholder: messagePlaceholder}).AutoFocus().Changed()
	makeBranchChanged := coss.Checkbox(c, &s.MakeBranch, word("在新分支提交", "Commit on a new branch"), coss.CheckOptions{Disabled: s.Amend}).Changed()
	newBranchChanged := false
	if s.MakeBranch && !s.Amend {
		newBranchChanged = coss.Input(c, &s.NewBranch, coss.InputOptions{Size: coss.InputSM, Placeholder: "feature/my-change"}).Changed()
	}
	if messageChanged || makeBranchChanged || newBranchChanged {
		w.invalidateCommitReview()
	}
	wantPRChanged := coss.Checkbox(c, &s.WantPR, word("准备提交、推送并创建 PR", "Prepare commit, push and PR"), coss.CheckOptions{Disabled: s.Amend}).Changed()
	prDraftChanged, prTitleChanged, prBodyChanged := false, false, false
	if s.WantPR && !s.Amend {
		prDraftChanged = coss.Checkbox(c, &s.PRDraft, word("创建草稿 PR（取消勾选为普通 PR）", "Create draft PR (uncheck for ready PR)"), coss.CheckOptions{}).Changed()
		prTitleChanged = coss.Input(c, &s.PRTitle, coss.InputOptions{Size: coss.InputSM, Placeholder: word("PR 标题（空白时取提交标题）", "PR title (defaults to commit subject)")}).Changed()
		prBodyChanged = coss.Textarea(c, &s.PRBody, coss.TextareaOptions{Size: coss.InputSM, MaxLines: 5, Placeholder: word("PR 正文（空白时取文件摘要）", "PR body (defaults to file summary)")}).Changed()
		ui.Text(c, word("PR 使用手写文案；会展示收件仓库和目标分支，创建前要求仓库干净。", "PR text is editable. Review the recipient and base; PR creation requires a clean repository.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	}
	if wantPRChanged || prDraftChanged || prTitleChanged || prBodyChanged {
		w.invalidateCommitReview()
	}
	if s.Plan == nil {
		if s.CaptionAction != "" {
			push := (s.CaptionAction != "commit" || s.WantPR) && !(s.Amend && headPushed)
			createPR := s.WantPR && !s.Amend
			caption := word("核对所选文件并提交…", "Review selected files to commit…")
			if s.Amend {
				caption = word("核对修订并提交…", "Review amend…")
			} else if push {
				caption = word("核对提交并推送…", "Review commit and push…")
			}
			if createPR {
				caption = word("核对提交、推送及 PR…", "Review commit, push and PR…")
			}
			if coss.Button(c, caption, coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonSM}).Clicked() {
				beginCommitPreparation(c, m, push, createPR)
			}
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1.5)).Children(func() {
			reviewLabel := word("核对所选文件并提交…", "Review selected files to commit…")
			if s.Amend {
				reviewLabel = word("核对修订并提交…", "Review amend…")
			}
			if widgets.Button(c, colors, reviewLabel, widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonMedium}).Shrink(0).Clicked() {
				beginCommitPreparation(c, m, false, false)
			}
			if !(s.Amend && headPushed) {
				if widgets.Button(c, colors, word("核对提交并推送…", "Review commit and push…"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonMedium}).Shrink(0).Clicked() {
					beginCommitPreparation(c, m, true, false)
				}
			}
		})
		if s.WantPR && !s.Amend && widgets.Button(c, colors, word("核对提交、推送及 PR…", "Review commit, push and PR…"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonMedium}).Clicked() {
			beginCommitPreparation(c, m, true, true)
		}
		return
	}
	plan := *s.Plan
	branch := plan.Branch
	if plan.NewBranch != "" {
		branch += " → " + plan.NewBranch
	}
	ui.Text(c, word("提交分支：", "Commit branch: ")+branch).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	ui.Text(c, plan.Summary).FontSize(fonttheme.InterfaceSize(10)).TextColor(fg)
	ui.Text(c, s.MessageSnapshot).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	if s.Source != "" {
		source := word("按文件列表生成", "Generated from file list")
		if s.Source == "model" {
			source = word("由已配置模型生成", "Generated by configured model")
		}
		ui.Text(c, source).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
	}
	if s.Push {
		ui.Text(c, pushReviewText(s.PushPlan)).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
	}
	if s.PRPlan != nil {
		paintPRReview(c, *s.PRPlan, fg, muted)
	}
	ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1.5)).Children(func() {
		caption := word("确认提交所选文件", "Confirm selected commit")
		if plan.Amend {
			caption = word("确认修订上次提交", "Confirm amend commit")
			if s.Push {
				caption = word("确认修订并推送", "Confirm amend and push")
			}
		} else {
			if s.Push {
				caption = word("确认所选提交并推送", "Confirm selected commit and push")
			}
			if s.PRPlan != nil {
				caption = word("确认提交、推送并创建", "Confirm commit, push and create ") + pullRequestModeLabel(s.PRPlan.Draft)
			}
		}
		if coss.Button(c, caption, coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonSM}).Shrink(0).Clicked() {
			confirmSelectedCommit(c, m)
		}
		if widgets.Button(c, colors, word("取消核对", "Cancel review"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Shrink(0).Clicked() {
			w.invalidateCommitReview()
			w.Status = ""
		}
	})
}
func confirmSelectedCommit(c *ui.Context, m Model) {
	if !captionAdmitted(m) {
		return
	}
	w := m.Workbench
	s := w.commitState()
	if s.Plan == nil || s.StackPlan == nil {
		return
	}
	if w.Message != s.MessageSnapshot {
		w.invalidateCommitReview()
		w.Status = word("说明已更改，请重新核对。", "Message changed; review again.")
		return
	}
	root, plan := m.WorkspaceRoot, *s.StackPlan
	w.invalidateCommitReview()
	beginGitOperation(c, w, word("正在执行已核对的 Git 操作", "Running reviewed Git actions"), func(ctx context.Context) gitOperationResult {
		result, e := git.RunCommitStack(ctx, root, plan)
		return gitOperationResult{text: result.Output, err: e, committed: result.Committed, stack: &result}
	})
}
