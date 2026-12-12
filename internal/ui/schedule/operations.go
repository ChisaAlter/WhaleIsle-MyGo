package schedule

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

type manualTaskDraft struct {
	task        *taskDraft
	destination destinationDraft
	serial      uint64
	message     string
}

type taskRunReview struct {
	row   schedstore.Entry
	shown schedstore.ViewState
}

func newManualTask() *manualTaskDraft {
	task := newTaskDraft(schedstore.Entry{})
	task.Kind = "at"
	task.At = time.Now().Add(time.Hour).Truncate(time.Minute).Format(time.RFC3339)
	task.initialTiming = ""
	return &manualTaskDraft{task: task, destination: destinationDraft{kind: "new_once"}}
}

func validDeliverySession(m Model, id string) bool {
	if id == "" {
		return false
	}
	if _, ok := m.SessionLinks[id]; !ok {
		return false
	}
	return m.SessionLinkState == nil || m.SessionLinkState(id) == "available"
}

func scheduleDestinationLabel(m Model, kind, id string) string {
	switch kind {
	case "session":
		if name := m.SessionLinks[id]; name != "" {
			return name
		}
		if id != "" {
			return id
		}
		return scheduleText("已有会话", "Existing session")
	case "new_once":
		return scheduleText("创建一个会话并复用", "Create one session and reuse it")
	case "new":
		return scheduleText("每次创建新会话", "Create a new session each time")
	}
	return ""
}

func scheduleSessionOptions(m Model) []scheduleChoiceOption {
	out := []scheduleChoiceOption{{"", scheduleText("选择已有会话", "Choose an existing session")}}
	names := map[string]int{}
	for id, label := range m.SessionLinks {
		if validDeliverySession(m, id) {
			names[label]++
			out = append(out, scheduleChoiceOption{id, label})
		}
	}
	for i := 1; i < len(out); i++ {
		if names[out[i].Label] > 1 {
			out[i].Label += " (" + out[i].ID + ")"
		}
	}
	sort.Slice(out[1:], func(i, j int) bool {
		a, b := out[i+1], out[j+1]
		if a.Label == b.Label {
			return a.ID < b.ID
		}
		return a.Label < b.Label
	})
	return out
}

func (p *Panel) manualTaskTrigger(c *ui.Context, m Model, snap schedstore.ViewState) {
	if !snap.ScheduleContract {
		return
	}
	if coss.Button(c, scheduleText("手动创建", "Create manually"), coss.ButtonOptions{
		Key: "schedule-manual-create", Variant: coss.ButtonOutline, Disabled: !snap.OperationsAvailable,
	}).Bind(&p.manualTrigger).Clicked() && p.deleting == nil && p.cleanupReview == nil && p.runReview == nil {
		p.manualTask = newManualTask()
		p.focusManualName = true
		m.Store.RequestDeliveryLimit()
	}
}

func (p *Panel) manualTaskDialog(c *ui.Context, m Model, snap schedstore.ViewState) {
	draft := p.manualTask
	if draft == nil {
		return
	}
	if draft.serial != 0 {
		if receipt := snap.OperationNotice; receipt != nil && receipt.Serial == draft.serial {
			if receipt.Code == "" {
				p.manualTask = nil
				p.manualTrigger.RequestFocus(c)
				return
			}
			draft.message = operationMessage(*receipt)
			draft.serial = 0
		} else if snap.OperationPending == nil || snap.OperationPending.Serial != draft.serial {
			draft.message = operationMessage(schedstore.OperationResult{Code: "unverified"})
			draft.serial = 0
		}
	}
	pending := draft.serial != 0
	open := true
	title := scheduleText("手动创建自动化任务", "Create an automation task manually")
	dialog := coss.Dialog(c, &open, coss.DialogOptions{
		Key: "schedule-manual-create-dialog", Title: title, MaxWidth: 620, NoClose: true,
		DismissDisabled: pending, BackdropDismissDisabled: true,
		Description: scheduleText("在当前 Host 保存并启用任务。到时按规则投递，现在不会发送聊天消息。", "Save and enable this task on the current Host. It will deliver at the scheduled time, not send a chat message now."),
		Footer: func() {
			if coss.Button(c, scheduleText("取消", "Cancel"), coss.ButtonOptions{
				Key: "schedule-manual-cancel", Variant: coss.ButtonOutline, Disabled: pending,
				Label: scheduleText("取消手动创建", "Cancel manual creation"),
			}).Clicked() {
				open = false
			}
			if coss.Button(c, scheduleText("创建任务", "Create task"), coss.ButtonOptions{
				Key: "schedule-manual-submit", Loading: pending, Disabled: pending || !snap.OperationsAvailable,
			}).Clicked() {
				timing, err := draft.task.validatedChange()
				if err != nil {
					draft.message = validationMessage(err)
					return
				}
				if draft.task.Kind == "at" {
					at, _ := time.Parse(time.RFC3339Nano, draft.task.At)
					if !at.After(time.Now()) {
						draft.message = scheduleText("请选择未来的运行时间。", "Choose a run time in the future.")
						return
					}
				}
				destination, err := draft.destination.request(m, schedstore.DeliveryTarget{})
				if err != nil {
					draft.message = validationMessage(err)
					return
				}
				draft.serial = m.Store.StartOperation(snap, schedstore.CreateTask, schedstore.Entry{}, schedstore.OperationInput{
					Title: strings.TrimSpace(draft.task.Title), Prompt: strings.TrimSpace(draft.task.Prompt), Timing: timing, Target: destination,
				})
				draft.message = ""
				if draft.serial == 0 {
					draft.message = scheduleText("任务目录已变化。请先核对当前 Host，再创建。", "The catalog changed. Review the current Host before creating.")
				}
			}
		},
	}, func() {
		_, height := c.Size()
		coss.ScrollArea(c, coss.ScrollAreaOptions{Key: "schedule-manual-body"}, func() {
			ui.Column(c).FillWidth().Gap(design.Sp(3)).Children(func() {
				name := coss.Input(c, &draft.task.Title, coss.InputOptions{Key: "schedule-create-name", Label: scheduleText("任务名称", "Task name"), Placeholder: scheduleText("任务名称", "Task name"), Disabled: pending})
				if p.focusManualName {
					name.Focus()
					p.focusManualName = false
				}
				coss.Textarea(c, &draft.task.Prompt, coss.TextareaOptions{Key: "schedule-create-instruction", Label: scheduleText("任务指令", "Task instruction"), Placeholder: scheduleText("任务指令", "Task instruction"), MaxLines: 4, Disabled: pending})
				p.destinationFields(c, m, snap, &draft.destination, "create", !pending)
				if draft.destination.kind == "new" {
					deliveryLimit(c, snap)
				}
				p.timingEditor(c, draft.task, !pending)
				if draft.message != "" {
					pagekit.Note(c, coss.AlertWarning, draft.message, "", nil)
				}
			})
		}).Height(max(140, min(456, height-215))).Shrink(0).FillWidth()
	})
	if dialog != (ui.Element{}) {
		dialog.Label(title)
		if dialog.Bounds().H == 0 {
			c.Services().Invalidate()
		}
	}
	if !open {
		p.manualTask = nil
		p.manualTrigger.RequestFocus(c)
	}
}

func deliveryLimit(c *ui.Context, snap schedstore.ViewState) {
	message := ""
	switch {
	case snap.DeliveryLimitSeconds > 0:
		message = fmt.Sprintf(scheduleText("Host 限制：同一任务每次新建会话时，投递之间至少间隔 %d 秒。", "Host limit: at least %d seconds between deliveries for a task that creates a new session each time."), snap.DeliveryLimitSeconds)
	case snap.DeliveryLimitLoading:
		message = scheduleText("正在读取 Host 的投递间隔…", "Reading the Host delivery interval…")
	case snap.DeliveryLimitFailed:
		message = scheduleText("无法读取当前限制，实际投递仍由 Host 控制。", "Could not read the limit. Delivery still follows the Host's policy.")
	}
	if message != "" {
		pagekit.Caption(c, message).Role(ui.RoleStatus).FillWidth()
	}
}

func taskCanRun(m Model, row schedstore.Entry) bool {
	switch row.Target.Kind {
	case "session":
		return validDeliverySession(m, row.Target.SessionID)
	case "new_once":
		return m.SessionLinkState == nil || m.SessionLinkState(row.Target.SessionID) != "archived"
	default:
		return row.Target.Kind == "new"
	}
}

func (p *Panel) taskRunDialog(c *ui.Context, m Model, snap schedstore.ViewState) {
	review := p.runReview
	if review == nil {
		return
	}
	ready := snap.OperationsAvailable && snap.ConnectionEpoch == review.shown.ConnectionEpoch &&
		snap.CatalogRevision == review.shown.CatalogRevision && snap.CatalogRequest == review.shown.CatalogRequest &&
		taskCanRun(m, review.row)
	open := true
	title := scheduleText("立即投递这项自动化任务？", "Deliver this automation task now?")
	dialog := coss.AlertDialog(c, &open, coss.DialogOptions{
		Key: "schedule-run-confirm", Title: title, MaxWidth: 480,
		Description: scheduleText(
			"将按 Host 执行时保存的指令和目标投递，可能启动会话中的助手。不会更改下一次计划时间。",
			"Deliver the rule and destination saved on the Host when it runs. This can start the assistant in a session. It will not change the next scheduled run."),
		Footer: func() {
			cancel := coss.Button(c, scheduleText("取消", "Cancel"), coss.ButtonOptions{
				Key: "schedule-run-cancel", Variant: coss.ButtonOutline,
			}).Label(scheduleText("取消立即运行", "Cancel running now"))
			if p.focusRunCancel {
				cancel.Focus()
				p.focusRunCancel = false
			}
			if cancel.Clicked() {
				open = false
			}
			if coss.Button(c, scheduleText("确认立即投递", "Confirm delivery now"), coss.ButtonOptions{
				Key: "schedule-run-apply", Disabled: !ready,
			}).Clicked() {
				serial := m.Store.StartOperation(review.shown, schedstore.RunTask, review.row, schedstore.OperationInput{})
				if serial == 0 {
					p.operationMessage = scheduleText("任务状态已变化，未发起投递。", "Task state changed. No delivery was requested.")
				}
				open = false
			}
		},
	}, func() {
		pagekit.Strong(c, review.row.Title).FillWidth()
		pagekit.Caption(c, scheduleText("投递目标：", "Delivery destination: ")+scheduleDestinationLabel(m, review.row.Target.Kind, review.row.Target.SessionID)).FillWidth()
		if !ready {
			pagekit.Note(c, coss.AlertWarning, scheduleText("任务目录或投递目标已变化，请关闭后重新核对。", "Catalog or destination changed. Close this dialog to review it again."), "", nil)
		}
	})
	if dialog != (ui.Element{}) {
		dialog.Label(title)
		if dialog.Bounds().H == 0 {
			c.Services().Invalidate()
		}
	}
	if !open {
		p.runReview = nil
		p.deleteTrigger.RequestFocus(c)
	}
}

func operationMessage(out schedstore.OperationResult) string {
	switch out.Code {
	case "stale":
		return scheduleText("任务状态已变化或任务已不存在。请核对最新目录。", "The task changed or is gone. Review the latest catalog.")
	case "pending":
		return scheduleText("Host 暂不能投递：任务正在执行或尚未达到投递间隔。", "The Host cannot deliver yet: the task is running or within its delivery interval.")
	case "unverified":
		return scheduleText("无法核实 Host 操作结果；请先检查任务目录或运行记录，不要直接重试。", "Could not verify the Host outcome. Check the catalog or run records before trying again.")
	}
	switch out.Operation {
	case schedstore.CreateTask:
		return scheduleText("Host 已保存自动化任务。", "The Host saved the automation task.")
	case schedstore.PauseTask:
		return scheduleText("Host 已暂停该任务的定时投递。", "The Host paused scheduled delivery for this task.")
	case schedstore.ResumeTask:
		return scheduleText("Host 已恢复该任务的定时投递。", "The Host resumed scheduled delivery for this task.")
	case schedstore.RunTask:
		return scheduleText("Host 已确认消息投递；这不代表任务执行结束。", "The Host confirmed message delivery. Task execution may still be running.")
	}
	return ""
}

func (p *Panel) nativeOperationFeedback(c *ui.Context, snap schedstore.ViewState, taskID string) {
	if pending := snap.OperationPending; pending != nil && pending.TaskID == taskID {
		pagekit.Caption(c, scheduleText("正在等待当前 Host 确认…", "Waiting for the current Host to confirm…")).Role(ui.RoleStatus).FillWidth()
	}
	if p.operationMessage != "" && taskID != "" {
		pagekit.Note(c, coss.AlertWarning, p.operationMessage, "", nil)
	}
	if out := snap.OperationNotice; out != nil && (taskID == "" || taskID == out.TaskID && out.Operation != schedstore.CreateTask) {
		variant := coss.AlertDefault
		if out.Code != "" {
			variant = coss.AlertWarning
		}
		pagekit.Note(c, variant, operationMessage(*out), "", nil)
	}
}

func (p *Panel) destinationSummary(c *ui.Context, m Model, row schedstore.Entry) {
	if destination := scheduleDestinationLabel(m, row.Target.Kind, row.Target.SessionID); destination != "" {
		pagekit.Caption(c, scheduleText("投递目标：", "Delivery destination: ")+destination).FillWidth()
		if row.Target.Kind != "session" && row.Target.Create.CWD != "" {
			pagekit.Caption(c, row.Target.Create.CWD).FillWidth()
		}
		if row.ExecutionActive {
			pagekit.Caption(c, scheduleText("Host 正在投递或等待助手完成。", "The Host is delivering or waiting for the assistant.")).Role(ui.RoleStatus).FillWidth()
		} else if floor, err := time.Parse(time.RFC3339Nano, row.DeliveryFloorEndsAt); err == nil && floor.After(time.Now()) {
			pagekit.Caption(c, scheduleText("可再次投递：", "Available to deliver again: ")+scheduleAbsolute(floor.In(time.Local))).Role(ui.RoleStatus).FillWidth()
			c.After(time.Second)
		}
	}
}
