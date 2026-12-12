package schedule

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

func defaultAutomationDraft() string {
	return scheduleText("请帮我创建一个自动化任务。先与我确认执行内容、频率和时区。", "Help me create an automation task. First confirm what it should do, how often it should run, and the time zone.")
}

type taskRecommendation struct {
	key, title, when, prompt string
}

func taskRecommendations() []taskRecommendation {
	return []taskRecommendation{
		{"daily-brief", scheduleText("每日简报", "Daily brief"), scheduleText("工作日 09:00", "Weekdays at 09:00"), scheduleText(
			"创建「每日简报」草案：工作日 09:00 汇总当前工作区过去一天的变化、需要我跟进的事项以及今天的优先顺序。只在这里汇总，不改文件。创建前请确认时区。",
			"Draft a Daily brief: at 09:00 on weekdays, summarize the last day of changes in this workspace, what needs my attention, and what to do first. Report here only and do not change files. Confirm the time zone before creating it.")},
		{"weekly-review", scheduleText("每周回顾", "Weekly review"), scheduleText("周五 16:00", "Fridays at 16:00"), scheduleText(
			"创建「每周回顾」草案：周五 16:00 总结当前工作区的本周进展、未完成事项和下周的第一步。只汇报，不改文件。创建前请确认时区。",
			"Draft a Weekly review: at 16:00 on Fridays, summarize this week's progress in this workspace, unfinished work, and the first step for next week. Report without changing files. Confirm the time zone before creating it.")},
		{"issue-scan", scheduleText("Issue 扫描", "Issue scan"), scheduleText("工作日 10:00", "Weekdays at 10:00"), scheduleText(
			"创建「Issue 扫描」草案：工作日 10:00 给当前仓库的新议题分类，并指出可能重复或需要我回复的议题。只在这里汇报，不发回复。创建前请确认仓库与时区。",
			"Draft an Issue scan: at 10:00 on weekdays, categorize new issues for this repository and flag possible duplicates and issues that need my reply. Report here only, without posting. Confirm the repository and time zone before creating it.")},
		{"plugin-compat", scheduleText("插件兼容检查", "Plugin compatibility check"), scheduleText("每天 10:00", "Daily at 10:00"), scheduleText(
			"创建「插件兼容检查」草案：每天 10:00 检查可用版本说明，列出需要我检查的已安装插件。不要安装、更新或改变设置。创建前请确认时区。",
			"Draft a Plugin compatibility check: at 10:00 daily, review available release notes and list installed plugins I may need to check. Do not install, update or change settings. Confirm the time zone before creating it.")},
		{"topic-tracking", scheduleText("主题和论文追踪", "Topic and paper tracking"), scheduleText("每天 09:00", "Daily at 09:00"), scheduleText(
			"创建「主题和论文追踪」草案：每天 09:00 摘要所选主题的新文章和论文。创建前请确认主题、来源和时区。",
			"Draft Topic and paper tracking: at 09:00 daily, summarize new articles and papers on selected topics. Confirm the topics, sources, and time zone before creating it.")},
		{"branch-review", scheduleText("分支和工作树检查", "Branch and worktree review"), scheduleText("周五 17:00", "Fridays at 17:00"), scheduleText(
			"创建「分支和工作树检查」草案：周五 17:00 列出当前工作区中可考虑清理的分支和工作树，注明理由并保留未提交改动。仅列清单，不执行删除。创建前请确认时区。",
			"Draft a Branch and worktree review: at 17:00 on Fridays, list candidates for cleanup in this workspace, say why, and flag any uncommitted changes. Report only; do not remove anything. Confirm the time zone before creating it.")},
		{"weather", scheduleText("天气和出行", "Weather and travel"), scheduleText("每天 07:30", "Daily at 07:30"), scheduleText(
			"创建「天气和出行」草案：每天 07:30 汇总当天和接下来三天的天气，提示需要的出行准备。创建前请确认地点和时区。",
			"Draft a Weather and travel briefing: at 07:30 daily, summarize today's weather and the next three days and note any travel preparation. Confirm the location and time zone before creating it.")},
		{"workout", scheduleText("一周运动计划", "Weekly workout plan"), scheduleText("周日 20:00", "Sundays at 20:00"), scheduleText(
			"创建「一周运动计划」草案：周日 20:00 按我可用的时间列出下一周的运动安排。创建前请确认目标、可用天数和时区。",
			"Draft a Weekly workout plan: at 20:00 on Sundays, outline workouts for next week around my availability. Confirm my goal, available days, and time zone before creating it.")},
	}
}

func taskRecommendationsView(c *ui.Context, openDraft func(string)) {
	ui.Column(c.Key("schedule-recommendations")).FillWidth().MinWidth(0).Gap(design.Sp(2)).Children(func() {
		pagekit.Title(c, scheduleText("推荐模板", "Recommended templates")).FillWidth()
		pagekit.Caption(c, scheduleText("选中模板后只会填入会话草稿。", "Choosing a template only fills a conversation draft.")).FillWidth()
		ui.Row(c.Key("schedule-recommendation-actions")).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(2)).Children(func() {
			for _, item := range taskRecommendations() {
				button := coss.Button(c, item.title, coss.ButtonOptions{
					Key: "schedule-recommendation-" + item.key, Variant: coss.ButtonOutline,
					Size: coss.ButtonSM, Icon: coss.IconClock,
				})
				button.Tooltip(item.when)
				if button.Clicked() {
					openDraft(item.prompt)
				}
			}
		})
	})
}
