package bots

import (
	"fmt"
	"strings"
)

// a2a_tasks.go ports the delegate_to_agent / update_task / list_tasks tool
// behaviors (task-tools.js) and the user task control commands
// (control-plane.js taskCommand / retryTaskCommand).

// DelegateResult reports a delegate_to_agent execution.
type DelegateResult struct {
	OK       bool      `json:"ok"`
	TaskID   string    `json:"taskId"`
	Status   string    `json:"status"`
	Detail   string    `json:"detail"`
	Existing bool      `json:"existing,omitempty"`
	Wake     *WakePlan `json:"wake,omitempty"`
}

func (s *Service) tasksView() []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.taskSliceLocked()
}

// TaskStatusDetail mirrors taskStatusDetail (tasks.js).
func TaskStatusDetail(task Task) string {
	result := ""
	if task.Status == TaskCompleted {
		result = task.ResultSummary
	} else if task.Status == TaskFailed {
		result = task.Error
	}
	if result != "" {
		return fmt.Sprintf("[%s] %s — %s", task.Status, task.ID, result)
	}
	return fmt.Sprintf("[%s] %s", task.Status, task.ID)
}

// DelegateTask creates one task durably (createTask idempotency) and enqueues
// the task mail in one transaction (task-tools.js delegate_to_agent execute).
func (s *Service) DelegateTask(senderID, targetID, taskText string, constraints []string, successCriteria, idempotencyKey string) (DelegateResult, error) {
	taskText = clampAgentMessage(taskText, 8000)
	if taskText == "" {
		return s.taskRefusal(senderID, targetID, "Task was empty; nothing was delegated."), nil
	}
	items := s.Items()
	to, toGroup, resolveErr := ResolveSendTarget(items, senderID, targetID)
	if resolveErr != nil {
		return s.taskRefusal(senderID, targetID, resolveErr.Error()), nil // detail-ok: tool-output detail string, never view state
	}
	if toGroup {
		return s.taskRefusal(senderID, to.ID, "Tasks target individual bots only; use send_to_agent to post into a group room."), nil
	}
	if !CanDelegate(items, senderID, to.ID) {
		return s.taskRefusal(senderID, to.ID, fmt.Sprintf(
			"Task delegation to %s is not permitted. Share a group room or add the sender to the target allowlist.",
			BotDisplayName(&to, to.ID))), nil
	}
	var sender Item
	for _, entry := range items {
		if entry.ID == senderID {
			sender = entry
			break
		}
	}
	at := s.nowMs()
	fromName := BotDisplayName(&sender, senderID)
	toName := BotDisplayName(&to, to.ID)
	key := clampRunes(idempotencyKey, 200)

	existing := s.tasksView()
	if key != "" {
		for _, task := range existing {
			if task.FromID == senderID && task.ToID == to.ID && task.IdempotencyKey == key {
				return DelegateResult{
					OK:       true,
					TaskID:   task.ID,
					Status:   task.Status,
					Detail:   fmt.Sprintf("Task already exists: %s.", TaskStatusDetail(task)),
					Existing: true,
				}, nil
			}
		}
	}

	created := Task{
		ID:              newID(),
		FromID:          senderID,
		FromName:        clampRunes(fromName, 200),
		ToID:            to.ID,
		ToName:          clampRunes(toName, 200),
		Task:            taskText,
		Constraints:     normalizeTaskConstraints(constraints),
		SuccessCriteria: clampRunes(successCriteria, 2000),
		IdempotencyKey:  key,
		Status:          TaskQueued,
		CreatedAt:       at,
		UpdatedAt:       at,
	}
	created = withTaskEvent(created, "created", senderID, "Task created", at)

	mail := InboxMail{
		Kind:            "task",
		TaskID:          created.ID,
		Task:            created.Task,
		Constraints:     created.Constraints,
		SuccessCriteria: created.SuccessCriteria,
		FromID:          senderID,
		FromName:        fromName,
		Text:            created.Task,
		TimestampMs:     at,
	}
	if err := s.mutate(func(tx *tx) error {
		item, ok := s.items[to.ID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", to.ID)
		}
		next := cloneItem(item)
		next.Inbox = enqueueInbound(next.Inbox, mail)
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		tx.putTask(created)
		tx.appendAudit(auditRow("task.created", created.ID, senderID, to.ID, "Task queued.", at))
		return nil
	}); err != nil {
		return DelegateResult{}, err
	}
	wake := &WakePlan{
		BotID:     to.ID,
		SessionID: to.SessionID,
		Prompt:    "Check your current dshbot inbox for pending tasks. Ignore paused or cancelled tasks.",
		Keys:      []string{InboxKey(mail)},
	}
	return DelegateResult{
		OK:     true,
		TaskID: created.ID,
		Status: TaskQueued,
		Detail: fmt.Sprintf("Delegated %s to %s; the recipient was woken asynchronously.", created.ID, toName),
		Wake:   wake,
	}, nil
}

func (s *Service) taskRefusal(fromID, toID, detail string) DelegateResult {
	at := s.nowMs()
	_ = s.mutate(func(tx *tx) error {
		tx.appendAudit(auditRow("task.refused", "", fromID, toID, detail, at))
		return nil
	})
	return DelegateResult{OK: false, TaskID: "", Status: "refused", Detail: detail}
}

// UpdateTaskResult reports an update_task execution.
type UpdateTaskResult struct {
	OK     bool      `json:"ok"`
	TaskID string    `json:"taskId"`
	Status string    `json:"status"`
	Detail string    `json:"detail"`
	Wake   *WakePlan `json:"wake,omitempty"`
}

func (s *Service) updateRefusal(fromID, toID, detail string) UpdateTaskResult {
	at := s.nowMs()
	_ = s.mutate(func(tx *tx) error {
		tx.appendAudit(auditRow("task.update_refused", "", fromID, toID, detail, at))
		return nil
	})
	return UpdateTaskResult{OK: false, Status: "refused", Detail: detail}
}

// UpdateTask finishes one task through the update_task tool rules
// (task-tools.js): recipient-only, owning-relay-turn-only, completed/failed
// only, terminal idempotent. Ownership is the journaled claim: the task's
// mail must be claimed by exactly this session+turn — the native analog of
// taskOwnedByCurrentRelay without the plugin's WeakMap ledger.
func (s *Service) UpdateTask(senderID, taskID, status, summary, errorText, sessionID string, turn int) (UpdateTaskResult, error) {
	tasks := s.tasksView()
	index := findTaskIndex(tasks, taskID)
	if index < 0 {
		return s.updateRefusal(senderID, "", "Task not found."), nil
	}
	task := tasks[index]
	if task.ToID != senderID {
		return s.updateRefusal(senderID, task.FromID, "Only the assigned recipient can update this task."), nil
	}
	bot, ok := s.Item(senderID)
	if !ok {
		return s.updateRefusal(senderID, task.FromID, "Task not found."), nil
	}
	owned := false
	for _, mail := range bot.Inbox {
		if mail.Kind == "task" && mail.TaskID == task.ID &&
			mail.State == "claimed" && mail.ClaimSession == sessionID && mail.ClaimTurn == turn {
			owned = true
			break
		}
	}
	if !owned {
		return s.updateRefusal(senderID, task.FromID, "Only the consuming relay turn that owns this task may update it."), nil
	}
	if status != TaskCompleted && status != TaskFailed {
		return s.updateRefusal(senderID, task.FromID, "Task status must be completed or failed."), nil
	}
	if isTerminalTaskStatus(task.Status) {
		return UpdateTaskResult{
			OK:     true,
			TaskID: task.ID,
			Status: task.Status,
			Detail: fmt.Sprintf("Task already ended: %s.", TaskStatusDetail(task)),
		}, nil
	}
	if task.Status == TaskPaused {
		return s.updateRefusal(senderID, task.FromID, "Task is paused."), nil
	}

	at := s.nowMs()
	finished := task
	if finished.Status == TaskQueued {
		finished.Status = TaskDelivered
		finished.Attempts++
		finished = withTaskEvent(finished, "delivered", senderID, "Task was completed after queued delivery.", at)
	}
	finished.Status = status
	if status == TaskCompleted {
		finished.ResultSummary = clampRunes(summary, maxResultSummaryLen)
		finished.Error = ""
	} else {
		finished.Error = clampRunes(errorText, maxTaskErrorLen)
		finished.ResultSummary = ""
	}
	detail := finished.ResultSummary
	if status == TaskFailed {
		detail = finished.Error
	}
	finished = withTaskEvent(finished, status, senderID, detail, at)

	var requesterWake *WakePlan
	recipientName := BotDisplayName(&bot, senderID)
	if err := s.mutate(func(tx *tx) error {
		tx.putTask(finished)
		tx.appendAudit(auditRow("task."+status, task.ID, task.FromID, senderID, TaskStatusDetail(finished), at))
		for _, itemID := range s.itemOrder {
			candidate := s.items[itemID]
			if candidate.ID != task.FromID || candidate.Kind == "room" {
				continue
			}
			source := cloneItem(candidate)
			source.Inbox = enqueueInbound(source.Inbox, taskUpdateMail(finished, senderID, recipientName, at))
			source.UpdatedAt = at
			source.Revision++
			tx.putItem(source)
			requesterWake = &WakePlan{
				BotID:     source.ID,
				SessionID: source.SessionID,
				Prompt:    "Check your current dshbot inbox for pending task updates.",
			}
			break
		}
		// The completing bot's own work note rides in the same transaction.
		if recipient, ok := s.items[senderID]; ok {
			next := cloneItem(recipient)
			next.WorkNotes = pushWorkNote(next.WorkNotes, workNoteLine(finished))
			next.UpdatedAt = at
			next.Revision++
			tx.putItem(next)
		}
		return nil
	}); err != nil {
		return UpdateTaskResult{}, err
	}
	text := TaskStatusDetail(finished)
	if requesterWake != nil {
		text += ". The requester was notified asynchronously."
	} else {
		text += ". The result update is durable, but the requester bot is unavailable."
	}
	return UpdateTaskResult{OK: true, TaskID: finished.ID, Status: finished.Status, Detail: text, Wake: requesterWake}, nil
}

// TaskLine formats one list_tasks row (task-tools.js taskLine).
func (s *Service) TaskLine(task Task) string {
	items := s.Items()
	fromName, toName := task.FromName, task.ToName
	for _, entry := range items {
		if entry.ID == task.FromID && entry.Kind != "room" {
			fromName = BotDisplayName(&entry, task.FromID)
		}
		if entry.ID == task.ToID && entry.Kind != "room" {
			toName = BotDisplayName(&entry, task.ToID)
		}
	}
	if fromName == "" {
		fromName = task.FromID
	}
	if toName == "" {
		toName = task.ToID
	}
	constraints := "(none)"
	if len(task.Constraints) > 0 {
		rows := make([]string, 0, len(task.Constraints))
		for _, entry := range task.Constraints {
			rows = append(rows, "- "+entry)
		}
		constraints = strings.Join(rows, "\n")
	}
	attempts := ""
	if task.Attempts > 0 {
		attempts = fmt.Sprintf(" attempts=%d", task.Attempts)
	}
	orEmpty := func(value string) string {
		if value == "" {
			return "(none)"
		}
		return value
	}
	return strings.Join([]string{
		fmt.Sprintf("%s (%s -> %s)%s", TaskStatusDetail(task), fromName, toName, attempts),
		fmt.Sprintf("Task: %s", orEmpty(task.Task)),
		fmt.Sprintf("Constraints:\n%s", constraints),
		fmt.Sprintf("Success criteria: %s", orEmpty(task.SuccessCriteria)),
		fmt.Sprintf("Result: %s", orEmpty(task.ResultSummary)),
		fmt.Sprintf("Error: %s", orEmpty(task.Error)), // detail-ok: task detail string field, never view state
	}, "\n")
}

// ListTasksResult reports a list_tasks execution.
type ListTasksResult struct {
	OK     bool     `json:"ok"`
	Tasks  []string `json:"tasks"`
	Detail string   `json:"detail"`
}

// validListStatus mirrors tasksForBot's Object.values(TASK_STATUS) filter.
func validListStatus(status string) bool {
	switch status {
	case TaskQueued, TaskDelivered, TaskCompleted, TaskFailed, TaskPaused, TaskCancelled:
		return true
	}
	return false
}

// ListTasks mirrors tasksForBot + the list_tasks tool formatting.
func (s *Service) ListTasks(botID, taskID, status string, limit int) ListTasksResult {
	rows := []Task{}
	for _, task := range s.tasksView() {
		if task.FromID != botID && task.ToID != botID {
			continue
		}
		if taskID != "" && task.ID != taskID {
			continue
		}
		if status != "" {
			if !validListStatus(status) {
				return ListTasksResult{OK: true, Tasks: []string{}, Detail: "No matching delegated tasks."}
			}
			if task.Status != status {
				continue
			}
		}
		rows = append(rows, task)
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	lines := make([]string, 0, len(rows))
	for _, task := range rows {
		lines = append(lines, s.TaskLine(task))
	}
	detail := "No matching delegated tasks."
	if len(lines) > 0 {
		detail = strings.Join(lines, "\n")
	}
	return ListTasksResult{OK: true, Tasks: lines, Detail: detail}
}

// ControlTask is the user task command (control-plane.js taskCommand):
// pause from queued, resume from paused (back to queued with a recipient
// wake), cancel from queued/paused/delivered with the task mail scrubbed.
func (s *Service) ControlTask(action, taskID string) (taskOut Task, wake *WakePlan, err error) {
	tasks := s.tasksView()
	index := findTaskIndex(tasks, taskID)
	if index < 0 {
		return Task{}, nil, wrapSentinel(ErrNotFound, "task %s", taskID)
	}
	task := tasks[index]
	allowed := map[string][]string{
		"pause":  {TaskQueued},
		"resume": {TaskPaused},
		"cancel": {TaskQueued, TaskPaused, TaskDelivered},
	}[action]
	if allowed == nil {
		return Task{}, nil, fmt.Errorf("unknown task control %q", action)
	}
	permitted := false
	for _, status := range allowed {
		if task.Status == status {
			permitted = true
			break
		}
	}
	if !permitted {
		return Task{}, nil, fmt.Errorf("cannot %s a %s task", action, task.Status)
	}
	status := map[string]string{"pause": TaskPaused, "resume": TaskQueued, "cancel": TaskCancelled}[action]
	at := s.nowMs()
	next := task
	next.Status = status
	next.UpdatedAt = at
	next.Events = append(append([]TaskEvent(nil), task.Events...), TaskEvent{
		Type:    status,
		ActorID: "user",
		Detail:  "User task control",
		At:      at,
	})
	if err := s.mutate(func(tx *tx) error {
		tx.putTask(next)
		tx.appendAudit(auditRow("task."+action, next.ID, "", next.ToID, "User task control", at))
		if status == TaskCancelled {
			for _, itemID := range s.itemOrder {
				candidate := s.items[itemID]
				filtered := make([]InboxMail, 0, len(candidate.Inbox))
				changed := false
				for _, mail := range candidate.Inbox {
					if mail.Kind == "task" && mail.TaskID == next.ID {
						changed = true
						continue
					}
					filtered = append(filtered, mail)
				}
				if changed {
					updated := cloneItem(candidate)
					updated.Inbox = filtered
					updated.UpdatedAt = at
					updated.Revision++
					tx.putItem(updated)
				}
			}
		}
		if status == TaskQueued {
			// User-initiated wakes are journaled for the bridge's drain poll:
			// the seam is Go-side but only the in-Host bridge can followup.
			if target, ok := s.items[next.ToID]; ok {
				targetNext := cloneItem(target)
				targetNext.WakePending = true
				targetNext.UpdatedAt = at
				targetNext.Revision++
				tx.putItem(targetNext)
				wake = &WakePlan{
					BotID:     target.ID,
					SessionID: target.SessionID,
					Prompt:    "Check your current dshbot inbox for pending tasks. Ignore paused or cancelled tasks.",
				}
			}
		}
		return nil
	}); err != nil {
		return Task{}, nil, err
	}
	return next, wake, nil
}

// RetryTask is the user retry command (control-plane.js retryTaskCommand +
// tasks.js retryTask): a new queued attempt preserving lineage and any
// non-standard fields, deduped by retryRequestId.
func (s *Service) RetryTask(taskID, requestID string) (taskOut Task, existing bool, wake *WakePlan, err error) {
	tasks := s.tasksView()
	index := findTaskIndex(tasks, taskID)
	if index < 0 {
		return Task{}, false, nil, wrapSentinel(ErrNotFound, "task %s", taskID)
	}
	current := tasks[index]
	if !isRetryableTaskStatus(current.Status) {
		return Task{}, false, nil, fmt.Errorf(
			"cannot retry a %s task: only failed or cancelled tasks can be retried", current.Status)
	}
	items := s.Items()
	requesterOK := false
	for _, entry := range items {
		if entry.ID == current.FromID && entry.Kind != "room" {
			requesterOK = true
			break
		}
	}
	if !requesterOK {
		return Task{}, false, nil, fmt.Errorf("cannot retry task %s: requester bot is unavailable", current.ID)
	}
	if !CanDelegate(items, current.FromID, current.ToID) {
		return Task{}, false, nil, fmt.Errorf("cannot retry task %s: delegation permission is not granted", current.ID)
	}
	requestID = clampRunes(requestID, 200)
	if requestID != "" {
		for _, task := range tasks {
			if task.RetryRequestID != requestID {
				continue
			}
			if task.ParentTaskID != current.ID && task.RetryOf != current.ID {
				return Task{}, false, nil, fmt.Errorf("retry request id %s is already used for a different source task", requestID)
			}
			return task, true, nil, nil
		}
	}
	at := s.nowMs()
	lineage := current.LineageRootTaskID
	if lineage == "" {
		lineage = current.ParentTaskID
	}
	if lineage == "" {
		lineage = current.RetryOf
	}
	if lineage == "" {
		lineage = current.ID
	}
	replacement := Task{
		ID:                     newID(),
		FromID:                 current.FromID,
		FromName:               current.FromName,
		ToID:                   current.ToID,
		ToName:                 current.ToName,
		Task:                   current.Task,
		Constraints:            append([]string(nil), current.Constraints...),
		SuccessCriteria:        current.SuccessCriteria,
		WorkspaceID:            current.WorkspaceID,
		Profile:                current.Profile,
		Status:                 TaskQueued,
		ParentTaskID:           current.ID,
		RetryOf:                current.ID,
		LineageRootTaskID:      clampRunes(lineage, 200),
		RetryRequestID:         requestID,
		OriginalIdempotencyKey: current.IdempotencyKey,
		CreatedAt:              at,
		UpdatedAt:              at,
	}
	replacement = withTaskEvent(replacement, "created", replacement.FromID,
		fmt.Sprintf("Retry of task %s queued.", current.ID), at)

	var requester Item
	for _, entry := range items {
		if entry.ID == current.FromID {
			requester = entry
			break
		}
	}
	fromName := replacement.FromName
	if fromName == "" {
		fromName = BotDisplayName(&requester, replacement.FromID)
	}
	mail := InboxMail{
		Kind:            "task",
		TaskID:          replacement.ID,
		Task:            replacement.Task,
		Constraints:     replacement.Constraints,
		SuccessCriteria: replacement.SuccessCriteria,
		FromID:          replacement.FromID,
		FromName:        fromName,
		Text:            replacement.Task,
		TimestampMs:     at,
	}
	if err := s.mutate(func(tx *tx) error {
		target, ok := s.items[replacement.ToID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", replacement.ToID)
		}
		next := cloneItem(target)
		next.Inbox = enqueueInbound(next.Inbox, mail)
		next.WakePending = true
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		tx.putTask(replacement)
		tx.appendAudit(auditRow("task.retried", replacement.ID, replacement.FromID, replacement.ToID,
			fmt.Sprintf("Retry of %s queued.", current.ID), at))
		wake = &WakePlan{
			BotID:     target.ID,
			SessionID: target.SessionID,
			Prompt:    "Check your current dshbot inbox for pending tasks. Ignore paused or cancelled tasks.",
			Keys:      []string{InboxKey(mail)},
		}
		return nil
	}); err != nil {
		return Task{}, false, nil, err
	}
	return replacement, false, wake, nil
}
