package captain

import (
	"strings"

	"whaleisle/internal/ui/i18n"
)

// captainLocaleEntry is one catalog row; keys register under the captain
// namespace in init, mirroring internal/ui/schedule.
type captainLocaleEntry struct {
	key string
	zh  string
	en  string
}

var captainLocaleCatalog = []captainLocaleEntry{
	{`pane.title`, `大肥鱼`, `Captain`},
	{`tab.overview`, `概览`, `Overview`},
	{`tab.items`, `工作条目`, `Items`},
	{`status.planned`, `已计划`, `Planned`},
	{`status.working`, `进行中`, `Working`},
	{`status.needs_you`, `需要你处理`, `Needs you`},
	{`status.waiting`, `等待跟进`, `Waiting`},
	{`status.done`, `已完成`, `Done`},
	{`status.canceled`, `已取消`, `Canceled`},
	{`overview.allFine`, `当前一切顺利`, `All clear right now`},
	{`overview.allFineNote`, `暂无待你处理或正在运行的工作条目`, `No items need you or are running right now`},
	{`overview.needsYou`, `有 {count} 项需要你拍板`, `{count} item(s) need your call`},
	{`overview.needsYouNote`, `正在等待你的决定`, `Waiting for your decision`},
	{`counter.active`, `推进中`, `Moving`},
	{`counter.auto`, `自动搞定`, `Done solo`},
	{`counter.needs`, `唯独这些需拍板`, `Needs your call`},
	{`items.title`, `工作条目 (Items)`, `Items`},
	{`items.empty`, `还没有工作条目。`, `No work items yet.`},
	{`items.notLoaded`, `工作条目服务尚未就绪。`, `The work-item service is not ready yet.`},
	{`filter.all`, `全部`, `All`},
	{`group.needs`, `待确认`, `Needs confirmation`},
	{`group.active`, `推进中`, `Moving`},
	{`group.auto`, `自动搞定`, `Done solo`},
	{`group.planned`, `已计划`, `Planned`},
	{`group.done`, `已完成`, `Done`},
	{`group.canceled`, `已取消`, `Canceled`},
	{`detail.back`, `返回列表`, `Back to list`},
	{`detail.assignee.owner`, `指派给你`, `Assigned to you`},
	{`detail.assignee.bot`, `指派给队友`, `Assigned to the teammate`},
	{`action.accept`, `验收通过`, `Accept`},
	{`action.snooze`, `延后`, `Snooze`},
	{`action.reassign`, `改派`, `Reassign`},
	{`action.cancel`, `取消工作项`, `Cancel item`},
	{`action.send`, `发送`, `Send`},
	{`blocked.prereq`, `暂无法验收：前置工作项 {ref} 仍未完成`, `Cannot accept yet: prerequisite {ref} is still open`},
	{`blocked.wait`, `暂无法验收：等待期未结束（{time} 前需跟进）`, `Cannot accept yet: the waiting period is active (follows up before {time})`},
	{`snooze.today`, `今天 18:00`, `Today 6:00 PM`},
	{`snooze.tomorrow`, `明天 09:00`, `Tomorrow 9:00 AM`},
	{`snooze.monday`, `下周一 09:00`, `Next Monday 9:00 AM`},
	{`cancel.title`, `取消工作项`, `Cancel work item`},
	{`cancel.description`, `取消后不可恢复，请说明原因。`, `Cancellation is final; please say why.`},
	{`cancel.reasonPlaceholder`, `取消原因（必填）`, `Cancellation reason (required)`},
	{`cancel.confirm`, `确认取消`, `Confirm cancellation`},
	{`cancel.back`, `返回`, `Back`},
	{`question.title`, `需要你做出决定`, `A decision is needed`},
	{`question.recommended`, `推荐`, `Recommended`},
	{`section.description`, `描述`, `Description`},
	{`section.doneMeans`, `验收标准`, `Acceptance criteria`},
	{`section.prerequisites`, `前置工作项`, `Prerequisites`},
	{`section.links`, `链接`, `Links`},
	{`section.timeline`, `动态时间线`, `Activity`},
	{`section.comment`, `添加评论`, `Add a comment`},
	{`comment.placeholder`, `写下给你的评论或补充说明…`, `Write a comment or follow-up…`},
	{`timeline.owner`, `队友`, `You`},
	{`timeline.bot`, `大肥鱼`, `Bot`},
	{`wait.note`, `等待事项`, `Waiting for`},
	{`wait.followUp`, `{time} 前需跟进`, `Follows up before {time}`},
	{`error.revisionConflict`, `工作项刚被更新，请基于最新状态重试。`, `The item was just updated; retry against its latest state.`},
	{`time.justNow`, `刚刚`, `just now`},
	{`time.minutesAgo`, `{n} 分钟前`, `{n} min ago`},
	{`time.hoursAgo`, `{n} 小时前`, `{n} hr ago`},
	{`time.daysAgo`, `{n} 天前`, `{n} days ago`},
	{`prereq.open`, `前置 {count}`, `{count} prerequisite(s)`},
	{`item.byBot`, `#{n}`, `#{n}`},
	{`sidebar.section`, `大肥鱼队友`, `Teammates`},
	{`empty.service`, `工作条目服务不可用。`, `Work items are unavailable.`},
	{`empty.noBot`, `在左侧选择一位大肥鱼队友。`, `Pick a teammate in the sidebar.`},
	{`counter.filtered`, `已按{counter}过滤`, `Filtered by {counter}`},
	{`event.made`, `创建了工作项`, `Created the item`},
	{`event.edited`, `编辑了工作项`, `Edited the item`},
	{`event.status`, `状态变更为 {status}`, `Status changed to {status}`},
	{`event.commented`, `{text}`, `{text}`},
	{`event.linked`, `添加了链接`, `Added a link`},
	{`event.snoozed`, `延后到 {time}`, `Snoozed until {time}`},
	{`event.unsnoozed`, `取消了延后`, `Snooze ended`},
	{`event.reassigned`, `改派了工作项`, `Reassigned the item`},
	{`event.canceled`, `取消了工作项：{text}`, `Canceled the item: {text}`},
	{`done.withoutOwner`, `验收通过`, `Accepted`},
	{`work.section`, `工作者`, `Workers`},
	{`work.settled`, `最近完成`, `Recently settled`},
	{`work.state.queued`, `排队中`, `Queued`},
	{`work.state.running`, `执行中`, `Running`},
	{`work.state.verifying`, `验证中`, `Verifying`},
	{`work.state.succeeded`, `已成功`, `Succeeded`},
	{`work.state.failed`, `已失败`, `Failed`},
	{`work.state.canceled`, `已取消`, `Canceled`},
	{`work.state.interrupted`, `已中断`, `Interrupted`},
	{`work.state.parked`, `已挂起`, `Parked`},
	{`work.mergedTag`, `已合并`, `merged`},
	{`work.discardedTag`, `已丢弃`, `discarded`},
	{`work.linkedItem`, `工作项 #{n}`, `Item #{n}`},
	{`work.openSession`, `打开会话`, `Open session`},
	{`work.viewChanges`, `查看变更`, `View changes`},
	{`work.mergeInto`, `合并到 {target}`, `Merge into {target}`},
	{`work.refresh`, `刷新`, `Refresh`},
	{`work.stop`, `停止`, `Stop`},
	{`work.discard`, `丢弃`, `Discard`},
	{`work.discardTitle`, `丢弃本次工作成果`, `Discard this work`},
	{`work.discardDescription`, `将回收工作区与分支,改动不可恢复。`, `The worktree and branch are reclaimed; the changes cannot be recovered.`},
	{`work.discardBody`, `确认丢弃后,工作区目录与分支会被删除。`, `Discarding deletes the worktree directory and its branch.`},
	{`work.discardConfirm`, `确认丢弃`, `Confirm discard`},
	{`work.worktree`, `工作区`, `Worktree`},
	{`work.branch`, `分支`, `Branch`},
	{`work.baseRef`, `基准`, `Base`},
	{`work.ahead`, `领先提交`, `Ahead`},
	{`work.diffstat`, `变更统计`, `Diffstat`},
	{`work.noChanges`, `无变更`, `no changes`},
	{`work.verify`, `验证命令`, `Verification`},
	{`work.summary`, `总结`, `Summary`},
	{`work.error`, `错误`, `Error`},
	{`work.verifyStatus.not_requested`, `未配置`, `not requested`},
	{`work.verifyStatus.not_run`, `未运行`, `not run`},
	{`work.verifyStatus.passed`, `通过`, `passed`},
	{`work.verifyStatus.failed`, `未通过`, `failed`},
	{`work.verifyStatus.error`, `错误`, `error`},
	{`work.inspecting`, `正在读取仓库状态…`, `Inspecting the repository…`},
	{`work.worktreeDirty`, `工作区有未提交改动`, `The worktree has uncommitted changes`},
	{`work.alreadyMerged`, `目标分支已包含这些改动`, `The target already contains these changes`},
	{`work.conflictFiles`, `冲突文件`, `Conflicted files`},
	{`work.changedRetry`, `请刷新仓库状态后重试。`, `Refresh the repository state and retry.`},
	{`work.mergeBlocked.state`, `仅执行成功的工作可以合并`, `Only succeeded work can be merged`},
	{`work.mergeBlocked.merged`, `已合并过`, `Already merged`},
	{`work.mergeBlocked.discarded`, `已丢弃`, `Discarded`},
	{`work.mergeBlocked.loading`, `正在读取仓库状态`, `Reading repository state`},
	{`work.mergeBlocked.inspectError`, `仓库状态读取失败`, `Repository inspection failed`},
	{`work.mergeBlocked.already`, `目标已包含改动`, `Already contained in target`},
	{`work.mergeBlocked.dirty`, `仓库有未提交改动，请先提交或暂存`, `The repository has uncommitted changes; commit or stash first`},
	{`work.mergeBlocked.parked`, `执行已挂起，待机器恢复连接`, `Execution is parked until the machine is reachable`},
	{`work.carrier`, `执行位置`, `Carrier`},
	{`work.permissionPreset`, `访问模式`, `Access mode`},
	{`work.carrier.local`, `本机`, `Local`},
	{`work.carrier.ssh`, `SSH：{machine}`, `SSH: {machine}`},
	{`work.remoteWorktree`, `远端工作区`, `Remote worktree`},
	{`work.parkedNote`, `机器不可达，执行已挂起（{reason}）；重试截止 {time}`, `Machine unreachable; execution parked ({reason}); retry deadline {time}`},
	{`work.stopBlocked.parked`, `挂起中无法停止；机器恢复或截止后自动结束`, `Cannot stop while parked; the execution resumes or expires on its own`},
}

func init() {
	for _, entry := range captainLocaleCatalog {
		i18n.Register("captain."+entry.key, entry.zh, entry.en)
	}
}

// tr renders one catalog string; params are placeholder/value pairs
// ("{count}", "3"), applied with strings.NewReplacer.
func tr(key string, params ...string) string {
	s := i18n.T("captain." + key)
	if len(params) > 0 {
		s = strings.NewReplacer(params...).Replace(s)
	}
	return s
}
