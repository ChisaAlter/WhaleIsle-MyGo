package projects

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"strings"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
)

func stateLabel(state string) string {
	labels := map[string][2]string{
		"ready": {"就绪", "Ready"}, "running": {"运行中", "Running"}, "inactive": {"未运行", "Inactive"}, "assigned": {"已分配，未运行", "Assigned, not running"}, "completed": {"工作已完成", "Work completed"}, "delivered": {"已交付", "Delivered"}, "reported": {"已提交报告", "Report submitted"}, "paused": {"已停止", "Stopped"}, "stopping": {"正在停止", "Stopping"}, "provisioning": {"准备中", "Preparing"}, "queued": {"排队中", "Queued"}, "blocked": {"受阻", "Blocked"}, "failed": {"失败", "Failed"}, "summaryFailed": {"汇总失败", "Summary failed"}, "pendingSummary": {"等待汇总", "Awaiting summary"}, "needsReview": {"依赖已改变，需复核", "Dependencies changed; review needed"}, "unavailable": {"运行状态不可用", "Runtime status unavailable"}, "pending": {"待处理", "Pending"}, "in_progress": {"进行中", "In progress"}}
	if pair, ok := labels[state]; ok {
		return tr(pair[0], pair[1])
	}
	return state
}
func teamView(c *ui.Context, m Model) {
	if m.Detail != nil {
		detailView(c, m)
		return
	}
	ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1)).Children(func() {
		if pButton(c, tr("刷新 Team", "Refresh Team"), m.Busy).Clicked() && m.OnTeam != nil {
			m.OnTeam(m.TeamID)
		}
	})
	if m.Team == nil {
		if !m.Busy {
			ui.Text(c, tr("Team 当前不可用，请刷新重试。", "Team is unavailable; refresh to retry.")).FontSize(fonttheme.InterfaceSize(13))
		}
		return
	}
	teamSearchControls(c, &m)
	ui.Row(c).Gap(design.Sp(1.5)).Children(func() {
		for _, option := range []struct {
			label   string
			history bool
		}{{tr("当前工作", "Current"), false}, {tr("历史", "History"), true}} {
			if pFilterButton(c, option.label, m.TeamHistory == option.history, m.TeamHistory == option.history).Clicked() && m.OnTeamHistory != nil {
				m.OnTeamHistory(option.history)
			}
		}
	})
	o := m.Team
	if o.Team != nil && o.Team.Failure != "" {
		ui.Text(c, o.Team.Failure).FontSize(fonttheme.InterfaceSize(13)).Selectable()
	}
	ui.Text(c, o.Project.Title+" · Team").FontSize(fonttheme.InterfaceSize(14))
	if m.RefreshNote == "" {
		ui.Text(c, tr("最近读取的状态；刷新以获取最新进展。", "Last fetched state; refresh for current progress.")).FontSize(fonttheme.InterfaceSize(12))
	}
	if m.TeamNote != "" {
		ui.Text(c, m.TeamNote).FontSize(fonttheme.InterfaceSize(13))
	}
	disabled := m.Busy || !m.Listing.Available || o.Team == nil || o.Team.Failure != "" || o.Project.Lifecycle != "ready"
	ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1)).Children(func() {
		if pDanger(c, tr("停止全部工作", "Stop all work"), disabled).Clicked() && m.OnControl != nil {
			m.OnControl("stop", "")
		}
		if o.Project.Paused && pPrimary(c, tr("解除暂停", "Unpause"), disabled).Clicked() && m.OnControl != nil {
			m.OnControl("resume", "")
		}
	})
	if o.Project.Paused {
		ui.Text(c, tr("解除暂停后需在 Lead 对话中发新指令；不会自动重启旧任务。", "After unpausing, send a new instruction in the Lead conversation. Old work is not restarted automatically.")).FontSize(fonttheme.InterfaceSize(12))
	}
	ui.Column(c).FillWidth().MinWidth(0).Children(func() {
		ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
			if o.Team == nil {
				return
			}
			allMembers, scopedTasks := o.CurrentTeam(m.TeamHistory)
			members := make([]projectflow.TeamMember, 0, len(allMembers))
			for _, member := range allMembers {
				if teamMemberMatches(o, member, m.TeamQuery) {
					members = append(members, member)
				}
			}
			if len(members) == 0 && m.TeamQuery != "" {
				ui.Text(c, tr("没有匹配成员", "No matching members")).FontSize(fonttheme.InterfaceSize(13))
			}
			ui.Text(c, fmt.Sprintf(tr("成员（%d）", "Members (%d)"), len(members))).FontSize(fonttheme.InterfaceSize(13))
			for _, member := range members {
				member := member
				name := strings.TrimSpace(member.Name)
				if member.Role == "lead" {
					name = "Lead"
				}
				if generatedProjectMemberName(name, member.ID) {
					name = member.Description
					if name == "" {
						name = member.ID
					}
				}
				ui.Text(c, name+" · "+stateLabel(o.MemberState(member))).FontSize(fonttheme.InterfaceSize(13))
				if member.ModelLabel != "" {
					ui.Text(c, member.ModelLabel).FontSize(fonttheme.InterfaceSize(12))
				}
				if member.Role != "lead" && pButton(c, tr("查看成员", "View member"), m.Busy).Clicked() && m.OnInspect != nil {
					m.OnInspect("", member.ID)
				}
				if member.Description != "" {
					ui.Text(c, member.Description).FontSize(fonttheme.InterfaceSize(12))
				}
				if member.Error != "" {
					ui.Text(c, member.Error).FontSize(fonttheme.InterfaceSize(12))
				}
				for _, work := range o.Workstreams {
					if work.WorkerSessionID == member.ID && work.Delegation.Phase == "queued" {
						if reason := waitingReasonLabel(work.Delegation.WaitingReason); reason != "" {
							ui.Text(c, reason).FontSize(fonttheme.InterfaceSize(12))
						}
					}
				}
			}
			tasks := make([]projectflow.TeamTask, 0, len(o.Team.Tasks))
			for _, task := range scopedTasks {
				if teamTaskMatches(task, m.TeamQuery) {
					tasks = append(tasks, task)
				}
			}
			ui.Text(c, fmt.Sprintf(tr("Team 任务（%d）", "Team tasks (%d)"), len(tasks))).FontSize(fonttheme.InterfaceSize(13))
			for _, task := range tasks {
				ui.Text(c, task.Subject+" · "+stateLabel(task.Status)).FontSize(fonttheme.InterfaceSize(13))
				owner := task.OwnerName
				if owner == "" {
					owner = tr("未分配", "Unassigned")
				}
				ui.Text(c, owner).FontSize(fonttheme.InterfaceSize(12))
				if task.Description != "" {
					ui.Text(c, task.Description).FontSize(fonttheme.InterfaceSize(12))
				}
				if len(task.BlockedBy) > 0 {
					ui.Text(c, tr("依赖：", "Dependencies: ")+strings.Join(task.BlockedBy, ", ")).FontSize(fonttheme.InterfaceSize(12))
				}
				if len(task.WriteScopes) > 0 {
					ui.Text(c, tr("写入范围：", "Write scopes: ")+strings.Join(task.WriteScopes, ", ")).FontSize(fonttheme.InterfaceSize(12))
				}
				for _, warning := range task.WriteScopeWarnings {
					ui.Text(c, warning).FontSize(fonttheme.InterfaceSize(12))
				}
			}
			works := make([]projectflow.Workstream, 0, len(o.Workstreams))
			for _, work := range o.Workstreams {
				if teamWorkMatches(work, m.TeamQuery) {
					works = append(works, work)
				}
			}
			ui.Text(c, fmt.Sprintf(tr("工作流（本页匹配 %d；当前总数 %d）", "Workstreams (%d matching on page; %d current total)"), len(works), o.WorkPage.CurrentTotal)).FontSize(fonttheme.InterfaceSize(13))
			for _, work := range works {
				work := work
				if pButton(c, tr("查看工作详情", "View work details"), m.Busy).Clicked() && m.OnInspect != nil {
					m.OnInspect(work.ID, "")
				}
				ui.Text(c, work.Title+" · "+stateLabel(work.Status)+" · "+work.Group).FontSize(fonttheme.InterfaceSize(13))
				if work.Delegation.Phase == "queued" {
					if reason := waitingReasonLabel(work.Delegation.WaitingReason); reason != "" {
						ui.Text(c, reason).FontSize(fonttheme.InterfaceSize(12))
					}
				}
				if work.BlockedReason != "" {
					ui.Text(c, projectFailureText("", work.BlockedReason)).FontSize(fonttheme.InterfaceSize(12))
				}
				if work.SummaryFailure != nil {
					ui.Text(c, projectFailureText(work.SummaryFailure.Error.Code, work.SummaryFailure.Error.Message)).FontSize(fonttheme.InterfaceSize(12))
				}
				live := false
				for _, worker := range o.Workers {
					if worker.SessionID == work.WorkerSessionID && !worker.Stopped {
						live = worker.ActiveRunID != "" || len(worker.Jobs) > 0 || worker.Phase == "stopping" || work.Delegation.Phase == "queued" || work.Delegation.Phase == "preparing"
					}
				}
				if live && pDanger(c, tr("停止这项工作", "Stop this work"), disabled).Clicked() && m.OnControl != nil {
					m.OnControl("stop", work.ID)
				}
			}
			ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1)).Children(func() {
				if len(o.CurrentCursors) > 1 && pButton(c, tr("上一页当前工作", "Previous current-work page"), m.Busy || !m.Listing.Available).Clicked() && m.OnPreviousWork != nil {
					m.OnPreviousWork()
				}
				if o.WorkPage.CurrentNextCursor != nil && pButton(c, tr("下一页当前工作", "Next current-work page"), m.Busy || !m.Listing.Available).Clicked() && m.OnNextWork != nil {
					m.OnNextWork(*o.WorkPage.CurrentNextCursor)
				}
			})
		})
	})
}

func waitingReasonLabel(waiting *projectflow.WaitingReason) string {
	if waiting == nil {
		return ""
	}
	label := tr("排队中", "Queued")
	switch waiting.Kind {
	case "dependencies":
		label = tr("等待前置工作", "Waiting for prerequisite work")
	case "directory":
		label = tr("等待工作目录释放", "Waiting for the work directory")
	case "capacity":
		label = tr("等待 Team 容量", "Waiting for Team capacity")
	}
	if len(waiting.WorkTitles) > 0 {
		label += " · " + strings.Join(waiting.WorkTitles, ", ")
	}
	if waiting.Code != "" {
		label += " · " + errcopy.SentenceFor(waiting.Code, "")
	}
	return label
}
