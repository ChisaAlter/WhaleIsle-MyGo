package diffsurface

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/diff"
)

type hunkReadResult struct {
	plan git.HunkReview
	err  error
}

type hunkReviewState struct {
	root, path, filter, source string
	gen                        uint64
	staged                     bool
	ordinal                    int
	task                       git.AsyncTask
	done                       chan hunkReadResult
	result                     *hunkReadResult
}

type hunkDiscardState struct {
	root, path, filter, source, hunkHeader string
	gen                                    uint64
	ordinal                                int
	task                                   git.AsyncTask
	done                                   chan hunkReadResult
	result                                 *hunkReadResult
}

func (w *Workbench) cancelHunkReview() {
	if review := w.hunkReview; review != nil {
		review.task.Cancel()
		w.hunkReview = nil
	}
}

func (w *Workbench) cancelHunkDiscard() {
	if discard := w.hunkDiscard; discard != nil {
		discard.task.Cancel()
		w.hunkDiscard = nil
	}
}

func hunkScopeActive(m Model) bool {
	w := m.Workbench
	return w != nil && w.Loaded && w.Repository && w.Root == m.WorkspaceRoot && m.WorkspaceRoot != "" &&
		!w.AgainstHEAD && !w.isReadOnlyDiffScope() && !w.CommitOpen
}

func canOpenPatchFileAtLine(m Model, path string) bool {
	return safePatchPath(path) && (m.OnOpenFileAtLine != nil || m.OnOpenFile != nil)
}

func openPatchFileAtLine(m Model, path string, line int) {
	if !safePatchPath(path) {
		return
	}
	var err error
	if m.OnOpenFileAtLine != nil && line > 0 {
		err = m.OnOpenFileAtLine(path, line)
	} else if m.OnOpenFile != nil {
		err = m.OnOpenFile(path)
	}
	if err != nil && m.Workbench != nil {
		m.Workbench.Status = errcopy.Sentence(err)
	}
}

func hunkHeaderActions(c *ui.Context, m Model, item patchListItem) {
	if item.hunk < 0 {
		return
	}
	canReview := hunkScopeActive(m) && safePatchPath(item.file.Path) &&
		git.CanReviewHunkSource(item.file.Path, item.file.Source)
	if canReview {
		hunkReviewButton(c, m, item)
		if !m.Workbench.Staged {
			hunkDiscardButton(c, m, item)
		}
	}
	if canOpenPatchFileAtLine(m, item.file.Path) {
		line := max(1, item.jumpLine)
		tip := DiffLocaleFormat("hunk.jumpToLine", map[string]string{"line": strconv.Itoa(line)})
		targetLabel := fmt.Sprintf("%s: %s:%d", word("在编辑器打开此差异块", "Open hunk line"), item.file.Path, line)
		btn := coss.Button(c, DiffLocale("hunk.openLine"), coss.ButtonOptions{
			Variant: coss.ButtonGhost, Size: coss.ButtonXS, Label: targetLabel,
		}).Shrink(0).Label(targetLabel).Tooltip(tip)
		if btn.Clicked() {
			openPatchFileAtLine(m, item.file.Path, line)
		}
	}
}

func hunkReviewButton(c *ui.Context, m Model, item patchListItem) {
	if !hunkScopeActive(m) || item.hunk < 0 || !safePatchPath(item.file.Path) ||
		!git.CanReviewHunkSource(item.file.Path, item.file.Source) {
		return
	}
	w := m.Workbench
	label := word("核对暂存…", "Review stage…")
	action := word("核对暂存此差异块", "Review stage hunk")
	if w.Staged {
		label = word("核对取消暂存…", "Review unstage…")
		action = word("核对取消暂存此差异块", "Review unstage hunk")
	}
	targetLabel := fmt.Sprintf("%s: %s #%d", action, item.file.Path, item.hunk+1)
	button := coss.Button(c, label, coss.ButtonOptions{
		Variant: coss.ButtonGhost, Size: coss.ButtonXS, Label: targetLabel,
		Disabled: w.Operation != nil || w.hunkReview != nil || w.hunkDiscard != nil || w.isDiscardPreparing(),
	}).Shrink(0).Label(targetLabel).Tooltip(targetLabel)
	if !button.Clicked() {
		return
	}
	w.setInvalidate(c.Services().Invalidate)
	beginHunkReview(m, item)
}

func hunkDiscardButton(c *ui.Context, m Model, item patchListItem) {
	w := m.Workbench
	if !hunkScopeActive(m) || w.Staged || item.hunk < 0 || !safePatchPath(item.file.Path) ||
		!git.CanReviewHunkSource(item.file.Path, item.file.Source) {
		return
	}
	label := DiffLocale("hunk.reviewDiscard")
	action := word("核对还原此差异块", "Review discard hunk")
	targetLabel := fmt.Sprintf("%s: %s #%d", action, item.file.Path, item.hunk+1)
	button := coss.Button(c, label, coss.ButtonOptions{
		Variant: coss.ButtonGhost, Size: coss.ButtonXS, Label: targetLabel,
		Disabled: w.Operation != nil || w.hunkReview != nil || w.hunkDiscard != nil || w.isDiscardPreparing(),
	}).Shrink(0).Label(targetLabel).Tooltip(targetLabel)
	if !button.Clicked() {
		return
	}
	w.setInvalidate(c.Services().Invalidate)
	beginHunkDiscard(m, item)
}

func beginHunkReview(m Model, item patchListItem) {
	if !hunkScopeActive(m) {
		return
	}
	w := m.Workbench
	if w.hunkReview != nil || w.hunkDiscard != nil || w.Operation != nil || m.Text == nil {
		return
	}
	r := &hunkReviewState{
		root: m.WorkspaceRoot, path: item.file.Path, filter: derefHunkFilter(m.PathFilter),
		gen: w.currentGen(), source: *m.Text, staged: w.Staged, ordinal: item.hunk,
		done: make(chan hunkReadResult, 1),
	}
	w.hunkReview = r
	invalidate := w.invalidate
	r.task = git.StartHunkReview(r.root, r.path, item.file.Source, r.ordinal, r.staged, func(plan git.HunkReview, err error) {
		r.done <- hunkReadResult{plan: plan, err: err}
		if invalidate != nil {
			invalidate()
		}
	})
	w.trackTask(r.task)
}

func beginHunkDiscard(m Model, item patchListItem) {
	if !hunkScopeActive(m) {
		return
	}
	w := m.Workbench
	if w.Staged || w.hunkDiscard != nil || w.hunkReview != nil || w.Operation != nil || m.Text == nil {
		return
	}
	r := &hunkDiscardState{
		root: m.WorkspaceRoot, path: item.file.Path, filter: derefHunkFilter(m.PathFilter),
		gen: w.currentGen(), source: *m.Text, hunkHeader: item.line.Text, ordinal: item.hunk,
		done: make(chan hunkReadResult, 1),
	}
	w.hunkDiscard = r
	w.Status = word("正在核对差异块还原…", "Checking hunk discard…")
	invalidate := w.invalidate
	r.task = git.StartHunkDiscard(r.root, r.path, item.file.Source, r.ordinal, func(plan git.HunkReview, err error) {
		r.done <- hunkReadResult{plan: plan, err: err}
		if invalidate != nil {
			invalidate()
		}
	})
	w.trackTask(r.task)
}

func derefHunkFilter(p *string) string {
	if p != nil {
		return *p
	}
	return ""
}

func hunkReviewCurrent(m Model, r *hunkReviewState) bool {
	w := m.Workbench
	return r != nil && hunkScopeActive(m) && w.Operation == nil &&
		r == w.hunkReview && r.root == m.WorkspaceRoot && r.staged == w.Staged &&
		r.gen == w.currentGen() && m.Text != nil && r.source == *m.Text && r.filter == derefHunkFilter(m.PathFilter)
}

func hunkDiscardCurrent(m Model, r *hunkDiscardState) bool {
	w := m.Workbench
	return r != nil && hunkScopeActive(m) && !w.Staged && w.Operation == nil &&
		r == w.hunkDiscard && r.root == m.WorkspaceRoot &&
		r.gen == w.currentGen() && m.Text != nil && r.source == *m.Text && r.filter == derefHunkFilter(m.PathFilter)
}

func showHunkReview(c *ui.Context, m Model) {
	w := m.Workbench
	if w == nil || w.hunkReview == nil {
		return
	}
	r := w.hunkReview
	if !hunkReviewCurrent(m, r) {
		w.cancelHunkReview()
		return
	}
	if r.result == nil {
		select {
		case result := <-r.done:
			r.result = &result
		default:
		}
	}
	title := fmt.Sprintf("%s: %s #%d", word("暂存差异块", "Stage hunk"), r.path, r.ordinal+1)
	confirm := word("确认暂存差异块", "Confirm stage hunk")
	working := word("正在暂存差异块：", "Staging hunk: ") + r.path
	finished := word("已暂存差异块：", "Staged hunk: ") + r.path
	if r.staged {
		title = fmt.Sprintf("%s: %s #%d", word("取消暂存差异块", "Unstage hunk"), r.path, r.ordinal+1)
		confirm = word("确认取消暂存差异块", "Confirm unstage hunk")
		working = word("正在取消暂存差异块：", "Unstaging hunk: ") + r.path
		finished = word("已取消暂存差异块：", "Unstaged hunk: ") + r.path
	}
	ui.Column(c).Key("hunk-review").FillWidth().MinWidth(0).Gap(design.Sp(1)).Padding(design.Sp(1), design.Sp(3)).Children(func() {
		ui.Text(c, title).TextColor(c.Theme().Text).Bold().FillWidth().Wrap()
		status := word("正在核对索引和工作文件…", "Checking the index and working file…")
		color := c.Theme().TextMuted
		if r.result != nil {
			if r.result.err != nil {
				status = hunkOperationProblem(r.result.err)
				color = c.Theme().Danger
			} else {
				status = word("只更改索引中这个差异块；不改工作文件或其他暂存内容。", "Only this hunk in the index changes. Your working file and other staged changes stay as they are.")
			}
		}
		ui.Text(c, status).Role(ui.RoleStatus).TextColor(color).FillWidth().Wrap()
		ui.Row(c).FillWidth().Gap(design.Sp(1)).Wrap().Children(func() {
			if coss.Button(c, word("关闭核对", "Close hunk review"), coss.ButtonOptions{
				Variant: coss.ButtonGhost, Size: coss.ButtonXS,
			}).Clicked() {
				w.cancelHunkReview()
			}
			if r.result != nil && r.result.err == nil && coss.Button(c, confirm, coss.ButtonOptions{
				Variant: coss.ButtonDefault, Size: coss.ButtonXS,
			}).Clicked() && hunkReviewCurrent(m, r) {
				plan := r.result.plan
				w.cancelHunkReview()
				w.invalidateCommitReview()
				startGitOperation(w, working, true, func(ctx context.Context) gitOperationResult {
					if err := git.ApplyReviewedHunk(ctx, plan); err != nil {
						return gitOperationResult{text: hunkOperationProblem(err), err: err}
					}
					return gitOperationResult{text: finished}
				})
			}
		})
	})
}

func hunkOperationProblem(err error) string {
	switch {
	case errors.Is(err, git.ErrHunkStale):
		return word("索引、HEAD 或工作文件已变更。请刷新差异后重新核对。", "The index, HEAD, or working file changed. Refresh the diff and review again.")
	case errors.Is(err, git.ErrHunkUnsupported):
		return word("只支持普通的已跟踪文本文件修改。", "Only ordinary tracked text modifications are supported.")
	case errors.Is(err, git.ErrHunkMergeConflict):
		return word("请先显式解决合并冲突，再还原差异块。", "Resolve this merge conflict explicitly before discarding.")
	default:
		return errcopy.Sentence(err)
	}
}

func conflictSubtypeLabel(kind string) string {
	switch kind {
	case "both-modified":
		return word("双方均修改", "Both modified")
	case "both-added":
		return word("双方均新增", "Both added")
	case "both-deleted":
		return word("双方均删除", "Both deleted")
	case "added-by-us":
		return word("当前分支新增", "Added by us")
	case "added-by-them":
		return word("传入分支新增", "Added by them")
	case "deleted-by-us":
		return word("当前分支已删除", "Deleted by us")
	case "deleted-by-them":
		return word("传入分支已删除", "Deleted by them")
	default:
		return DiffLocale("conflict.badge")
	}
}

func paintConflictHeader(c *ui.Context, m Model, view *patchViewState, item patchListItem, st diff.Style) {
	_ = st
	w := m.Workbench
	tokens := design.For(c)
	busy := w != nil && (w.Operation != nil || w.isStagingBusy() || w.isDiscardPreparing())
	readOnly := w == nil || w.isReadOnlyDiffScope() || !safePatchPath(item.file.Path) || m.WorkspaceRoot == ""
	row := ui.Row(c).MinWidth(0).Wrap().Margin(design.Sp(1), 0, design.Sp(0.5), diffHunksIndent).
		Padding(design.Sp(1), design.Sp(2)).
		Gap(design.Sp(1.5)).
		Radius(design.RadiusSM).
		Background(tokens.Warning.Alpha(0.10)).
		Border(design.BorderWidth, tokens.Warning.Alpha(0.30)).
		AlignItems(ui.Center).
		Unselectable().
		Label(DiffLocaleFormat("conflict.blockLabel", map[string]string{"index": strconv.Itoa(item.conflict + 1)}))
	if !view.Wrap && view.viewportW > 24+diffHunksIndent {
		row.Width(view.viewportW - 24 - diffHunksIndent)
	} else {
		row.FillWidth()
	}
	row.Children(func() {
		coss.Badge(c, DiffLocaleFormat("conflict.blockLabel", map[string]string{
			"index": strconv.Itoa(item.conflict + 1),
		}), coss.BadgeOptions{
			Variant: coss.BadgeWarning,
			Size:    coss.BadgeSM,
		})
		path := item.file.Path
		conflictIdx := item.conflict
		if coss.Button(c, DiffLocale("conflict.acceptOurs"), coss.ButtonOptions{
			Variant:  coss.ButtonOutline,
			Size:     coss.ButtonXS,
			Disabled: readOnly || busy,
			Key:      fmt.Sprintf("conflict-ours-%s-%d", path, conflictIdx),
		}).Shrink(0).Clicked() {
			resolveConflictHunk(c, m, path, conflictIdx, git.ConflictOurs)
		}
		if coss.Button(c, DiffLocale("conflict.acceptTheirs"), coss.ButtonOptions{
			Variant:  coss.ButtonOutline,
			Size:     coss.ButtonXS,
			Disabled: readOnly || busy,
			Key:      fmt.Sprintf("conflict-theirs-%s-%d", path, conflictIdx),
		}).Shrink(0).Clicked() {
			resolveConflictHunk(c, m, path, conflictIdx, git.ConflictTheirs)
		}
		if coss.Button(c, DiffLocale("conflict.keepBoth"), coss.ButtonOptions{
			Variant:  coss.ButtonOutline,
			Size:     coss.ButtonXS,
			Disabled: readOnly || busy,
			Key:      fmt.Sprintf("conflict-both-%s-%d", path, conflictIdx),
		}).Shrink(0).Clicked() {
			resolveConflictHunk(c, m, path, conflictIdx, git.ConflictBoth)
		}
		if canOpenPatchFileAtLine(m, path) {
			line := max(1, item.jumpLine)
			if coss.Button(c, DiffLocale("conflict.openInEditor"), coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonXS,
				Key:     fmt.Sprintf("conflict-open-%s-%d", path, conflictIdx),
			}).Shrink(0).Clicked() {
				openPatchFileAtLine(m, path, line)
			}
		}
	})
}

func paintConflictedFileActions(c *ui.Context, m Model, change git.Change, busy bool) {
	tip := conflictSubtypeLabel(change.ConflictKind())
	coss.Badge(c, DiffLocale("conflict.badge"), coss.BadgeOptions{
		Variant: coss.BadgeWarning,
		Size:    coss.BadgeSM,
	}).Tooltip(tip)
	if coss.Button(c, DiffLocale("conflict.acceptOurs"), coss.ButtonOptions{
		Variant:  coss.ButtonOutline,
		Size:     coss.ButtonXS,
		Disabled: busy,
		Key:      "conflict-file-ours-" + change.Path,
	}).Shrink(0).Clicked() {
		resolveConflictFile(c, m, change.Path, git.ConflictOurs)
	}
	if coss.Button(c, DiffLocale("conflict.acceptTheirs"), coss.ButtonOptions{
		Variant:  coss.ButtonOutline,
		Size:     coss.ButtonXS,
		Disabled: busy,
		Key:      "conflict-file-theirs-" + change.Path,
	}).Shrink(0).Clicked() {
		resolveConflictFile(c, m, change.Path, git.ConflictTheirs)
	}
	ui.MenuButton(c, word("更多", "More"), func(menu *ui.Menu) {
		if menu.Item(DiffLocale("conflict.markResolved")).Disabled(busy).Chosen() {
			markConflictResolved(c, m, change.Path)
		}
		if menu.Item(DiffLocale("conflict.deleteFile")).Disabled(busy).Chosen() {
			resolveConflictFile(c, m, change.Path, git.ConflictDelete)
		}
	}).MinHeight(24).Shrink(0).FontSize(fonttheme.InterfaceSize(12))
}

func resolveConflictHunk(c *ui.Context, m Model, path string, hunkIndex int, choice git.ConflictChoice) {
	w := m.Workbench
	if w == nil || m.WorkspaceRoot == "" {
		return
	}
	root := m.WorkspaceRoot
	ops := gitOps
	label := word("正在解决冲突块…", "Resolving conflict block…")
	beginGitOperation(c, w, label, func(ctx context.Context) gitOperationResult {
		cf, err := ops.readConflictFile(ctx, root, path)
		if err != nil {
			return gitOperationResult{err: err}
		}
		if _, err := ops.resolveConflictHunk(ctx, root, path, hunkIndex, choice, cf.Token); err != nil {
			return gitOperationResult{err: err}
		}
		return gitOperationResult{text: word("已应用冲突块选择", "Applied conflict block resolution")}
	})
}

func resolveConflictFile(c *ui.Context, m Model, path string, choice git.ConflictChoice) {
	w := m.Workbench
	if w == nil || m.WorkspaceRoot == "" {
		return
	}
	root := m.WorkspaceRoot
	ops := gitOps
	label := word("正在解决冲突文件…", "Resolving conflicted file…")
	beginGitOperation(c, w, label, func(ctx context.Context) gitOperationResult {
		cf, err := ops.readConflictFile(ctx, root, path)
		if err != nil {
			return gitOperationResult{err: err}
		}
		if err := ops.resolveConflictFile(ctx, root, path, choice, cf.Token); err != nil {
			return gitOperationResult{err: err}
		}
		return gitOperationResult{text: word("已解决冲突文件", "Resolved conflicted file")}
	})
}

func markConflictResolved(c *ui.Context, m Model, path string) {
	w := m.Workbench
	if w == nil || m.WorkspaceRoot == "" {
		return
	}
	root := m.WorkspaceRoot
	ops := gitOps
	label := word("正在标记文件已解决…", "Marking conflict resolved…")
	beginGitOperation(c, w, label, func(ctx context.Context) gitOperationResult {
		if err := ops.markConflictResolved(ctx, root, path); err != nil {
			return gitOperationResult{err: err}
		}
		return gitOperationResult{text: word("已标记冲突文件为已解决", "Marked conflict file as resolved")}
	})
}

func continueGitOperation(c *ui.Context, m Model) {
	w := m.Workbench
	if w == nil || m.WorkspaceRoot == "" {
		return
	}
	root := m.WorkspaceRoot
	ops := gitOps
	label := word("正在继续操作…", "Continuing operation…")
	beginGitOperationWithSuccess(c, w, label, func(ctx context.Context) gitOperationResult {
		out, err := ops.continueOperation(ctx, root)
		return gitOperationResult{text: out, err: err}
	}, func(wb *Workbench) {
		wb.ConflictsOnly = false
	})
}

func abortGitOperation(c *ui.Context, m Model) {
	w := m.Workbench
	if w == nil || m.WorkspaceRoot == "" {
		return
	}
	root := m.WorkspaceRoot
	ops := gitOps
	label := word("正在中止操作…", "Aborting operation…")
	beginGitOperationWithSuccess(c, w, label, func(ctx context.Context) gitOperationResult {
		out, err := ops.abortOperation(ctx, root)
		return gitOperationResult{text: out, err: err}
	}, func(wb *Workbench) {
		wb.ConflictsOnly = false
	})
}

// findSplitConflictIndex returns the 0-based conflict block ordinal when
// rows[targetIdx] starts a complete 2-way or diff3 conflict block on the new
// side of a split diff, or -1 otherwise.
func findSplitConflictIndex(rows []patchRow, targetIdx int) int {
	conflictIdx := 0
	for i := 0; i < len(rows); {
		if rows[i].Meta != "" || rows[i].New == "" || !isConflictStartText(splitCellText(rows[i].New)) {
			i++
			continue
		}
		sepIdx := -1
		endIdx := -1
		for j := i + 1; j < len(rows); j++ {
			if rows[j].Meta != "" || rows[j].New == "" {
				continue
			}
			t := splitCellText(rows[j].New)
			switch {
			case isConflictStartText(t):
				j = len(rows)
			case isConflictSepText(t) && sepIdx < 0:
				sepIdx = j
			case isConflictEndText(t) && sepIdx >= 0:
				endIdx = j
				j = len(rows)
			}
		}
		if sepIdx < 0 || endIdx < 0 {
			i++
			continue
		}
		if i == targetIdx {
			return conflictIdx
		}
		conflictIdx++
		i = endIdx + 1
	}
	return -1
}
