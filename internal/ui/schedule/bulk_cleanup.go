package schedule

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/pagekit"
)

func (p *Panel) endedCleanupAction(c *ui.Context, m Model, snap schedstore.ViewState) {
	if !snap.EndedCleanupAvailable {
		return
	}
	label := scheduleText("清除已结束的任务", "Clear ended tasks")
	trigger := coss.Button(c, "", coss.ButtonOptions{
		Key: "schedule-ended-cleanup", Variant: coss.ButtonOutline, Size: coss.ButtonIconSM,
		Icon: coss.IconTrash, Label: label,
	}).Bind(&p.cleanupTrigger).Tooltip(label)
	if p.deleting == nil && p.manualTask == nil && p.runReview == nil && trigger.Clicked() {
		p.cleanupReview = m.Store.ReviewEndedCleanup(snap)
		p.focusCleanupCancel = p.cleanupReview != nil
	}
}

func (p *Panel) endedCleanupDialog(c *ui.Context, m Model, snap schedstore.ViewState) {
	review := p.cleanupReview
	if review == nil {
		return
	}
	if m.DetailID != "" || !review.Current(m.Store, snap) {
		p.cleanupReview, p.focusCleanupCancel = nil, false
		p.headingFocus.RequestFocus(c)
		return
	}
	title := scheduleText("清除本 Host 的所有已结束任务？", "Clear all ended tasks on this Host?")
	open := true
	dialog := coss.AlertDialog(c, &open, coss.DialogOptions{
		Key: "schedule-ended-cleanup-confirm", Title: title, MaxWidth: 460,
		Description: scheduleText(
			"这会永久删除当前 Host 上所有工作区及会话中已结束的任务，以及这些任务已保存的运行记录，无法撤销。由 Host 在执行时判定已结束任务；当前搜索和筛选不限制范围。启用中的任务、会话和消息不受影响。",
			"This permanently removes ended tasks and their saved run records across all workspaces and sessions on the current Host. It cannot be undone. The Host determines which tasks have ended at execution; search and filters do not restrict the scope. Active tasks, sessions and messages remain."),
		Footer: func() {
			cancel := coss.Button(c, scheduleText("取消", "Cancel"), coss.ButtonOptions{
				Key: "schedule-ended-cleanup-cancel", Variant: coss.ButtonOutline,
			}).Bind(&p.cleanupCancel)
			cancel.Label(scheduleText("取消清除已结束任务", "Cancel clearing ended tasks"))
			if p.focusCleanupCancel {
				cancel.Focus()
				p.focusCleanupCancel = false
			}
			if cancel.Clicked() {
				open = false
			}
			if coss.Button(c, scheduleText("确认清除", "Confirm clearing ended tasks"), coss.ButtonOptions{
				Key: "schedule-ended-cleanup-apply", Variant: coss.ButtonDestructive,
			}).Clicked() {
				p.cleanupReview = nil
				p.headingFocus.RequestFocus(c)
				if !review.Confirm() {
					c.Services().Invalidate()
				}
			}
		},
	}, nil)
	if dialog != (ui.Element{}) {
		dialog.Label(title)
		if dialog.Bounds().H == 0 {
			c.Services().Invalidate()
		}
	}
	if !open && p.cleanupReview != nil {
		p.cleanupReview, p.focusCleanupCancel = nil, false
		p.cleanupTrigger.RequestFocus(c)
	}
}

func endedCleanupFeedback(c *ui.Context, notice *schedstore.EndedCleanupNotice) {
	if notice == nil {
		return
	}
	if notice.Stale {
		pagekit.Note(c, coss.AlertWarning, scheduleText("目录在清理开始前已变化，没有删除任何任务。", "The catalog changed before cleanup started. No tasks were deleted."), "", nil)
		return
	}
	if notice.Failure {
		pagekit.Note(c, coss.AlertError, scheduleText(
			"无法确认清理结果。已请求重新读取任务，请核实目录后再试。",
			"Could not confirm the cleanup result. The catalog was requested again; verify it before trying again."), "", nil)
		return
	}
	pagekit.Caption(c, fmt.Sprintf(scheduleText("已清除 %d 个已结束的任务。", "Cleared %d ended tasks."), notice.Deleted)).FillWidth()
}
