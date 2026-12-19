package bots

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// a2a.go ports the A2A runtime rules of vendor/dshbot/lib: agent-messaging.js
// (target resolution, enqueue, wake prompts), tasks.js (lifecycle, lineage,
// audit), inbox-drain.js (claim/ack state machine) and work-settlement.js
// (turn-end settlement). The plugin kept drain ownership and settlement
// bindings process-local; here the same states are journaled on the inbox
// entries themselves, which only adds durability — ReconcileInbox performs
// the plugin's restorePendingInbox recovery on startup.

// AgentMessageMaxText mirrors AGENT_MESSAGE_MAX_TEXT (agent-messaging.js:5).
const AgentMessageMaxText = 16000

const (
	maxConstraintText   = 500
	maxConstraints      = 12
	maxResultSummaryLen = 4000
	maxTaskErrorLen     = 2000
	maxAuditDetail      = 1000
	maxWorkNotes        = 20
	workNoteLabelMax    = 120
	workNoteDetailMax   = 200
)

// Task statuses mirror TASK_STATUS (tasks.js:6-13); "expired" is a legacy
// terminal status that is never written but still terminal when replayed.
const (
	TaskQueued    = "queued"
	TaskDelivered = "delivered"
	TaskCompleted = "completed"
	TaskFailed    = "failed"
	TaskPaused    = "paused"
	TaskCancelled = "cancelled"
)

func isTerminalTaskStatus(status string) bool {
	return TerminalTaskStatuses[status] || status == "expired"
}

func isRetryableTaskStatus(status string) bool {
	return status == TaskFailed || status == TaskCancelled
}

func clampRunes(value string, max int) string {
	text := strings.TrimSpace(value)
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}

// clampAgentMessage mirrors clampAgentMessage (agent-messaging.js:44-52).
func clampAgentMessage(value string, max int) string {
	return clampRunes(value, max)
}

// InboxKey is the plugin's inboxMessageKey (inbox-drain.js): the JSON tuple
// identity of one mail entry. Wake plans carry keys so the bridge can report
// per-entry notify results without echoing the entries themselves.
func InboxKey(mail InboxMail) string {
	row := []any{mail.TimestampMs, mail.FromID, mail.Text, mail.Kind, mail.TaskID, mail.RoutineID, mail.RunID, mail.Priority}
	encoded, err := json.Marshal(row)
	if err != nil {
		return fmt.Sprintf("%d|%s|%s", mail.TimestampMs, mail.FromID, mail.Text)
	}
	return string(encoded)
}

func normalizeTaskConstraints(value []string) []string {
	out := []string{}
	for _, entry := range value {
		text := clampRunes(entry, maxConstraintText)
		if text != "" {
			out = append(out, text)
		}
		if len(out) >= maxConstraints {
			break
		}
	}
	return out
}

func withTaskEvent(task Task, typeName, actorID, detail string, at int64) Task {
	task.Events = append(append([]TaskEvent(nil), task.Events...), TaskEvent{
		Type:    typeName,
		ActorID: actorID,
		Detail:  clampRunes(detail, 500),
		At:      at,
	})
	task.UpdatedAt = at
	return task
}

func findTaskIndex(tasks []Task, id string) int {
	for index := range tasks {
		if tasks[index].ID == id {
			return index
		}
	}
	return -1
}

// auditRow builds one A2A audit row (appendA2AAudit, tasks.js). The journal
// rings audit at AuditKeep on apply, matching the plugin's slice(-200).
func auditRow(typeName, taskID, fromID, toID, detail string, at int64) AuditEntry {
	return AuditEntry{
		ID:     newID(),
		Type:   clampRunes(typeName, 100),
		TaskID: clampRunes(taskID, 200),
		FromID: clampRunes(fromID, 200),
		ToID:   clampRunes(toID, 200),
		Detail: clampRunes(detail, maxAuditDetail),
		At:     at,
	}
}

// ResolveSendTarget validates a send_to_agent target
// (agent-messaging.js resolveSendToAgentTarget): no self-messaging, room
// posts are member-only, a non-empty allowlist must name the sender.
func ResolveSendTarget(items []Item, fromBotID, toBotID string) (to Item, toGroup bool, err error) {
	if toBotID == "" || toBotID == fromBotID {
		return Item{}, false, fmt.Errorf("an agent can't message itself")
	}
	fromOK, toOK := false, false
	var target Item
	for _, entry := range items {
		if entry.ID == fromBotID && entry.Kind != "room" {
			fromOK = true
		}
		if entry.ID == toBotID {
			target, toOK = entry, true
		}
	}
	if !fromOK {
		return Item{}, false, fmt.Errorf("sender is not a catalog bot")
	}
	if !toOK {
		return Item{}, false, fmt.Errorf("no agent found with id %s", toBotID)
	}
	if target.Kind == "room" {
		member := false
		for _, id := range target.MemberBotIDs {
			if id == fromBotID {
				member = true
				break
			}
		}
		if !member {
			return Item{}, false, fmt.Errorf("you are not a member of group %s; only members can post into a room", BotDisplayName(&target, toBotID))
		}
		return target, true, nil
	}
	if len(target.AllowedSenderIDs) > 0 {
		allowed := false
		for _, id := range target.AllowedSenderIDs {
			if id == fromBotID {
				allowed = true
				break
			}
		}
		if !allowed {
			return Item{}, false, fmt.Errorf("agent %s does not allow messages from this bot", BotDisplayName(&target, toBotID))
		}
	}
	return target, false, nil
}

// CanDelegate mirrors canDelegateToAgent (tasks.js): explicit allowlist, or a
// shared room when the allowlist is empty. An empty allowlist does NOT grant
// delegation by itself.
func CanDelegate(items []Item, fromBotID, toBotID string) bool {
	var target *Item
	for index := range items {
		if items[index].ID == toBotID && items[index].Kind != "room" {
			target = &items[index]
			break
		}
	}
	if target == nil {
		return false
	}
	if len(target.AllowedSenderIDs) > 0 {
		for _, id := range target.AllowedSenderIDs {
			if id == fromBotID {
				return true
			}
		}
		return false
	}
	for _, entry := range items {
		if entry.Kind != "room" {
			continue
		}
		hasFrom, hasTo := false, false
		for _, id := range entry.MemberBotIDs {
			if id == fromBotID {
				hasFrom = true
			}
			if id == toBotID {
				hasTo = true
			}
		}
		if hasFrom && hasTo {
			return true
		}
	}
	return false
}

// WakePlan is one Host-side wake the bridge must perform after a Go state
// transition. The bridge resolves the agent, issues the relay followup and
// reports back through NotifyWakeResult; Go never touches the Host.
type WakePlan struct {
	BotID     string   `json:"botId"`
	SessionID string   `json:"sessionId"`
	Prompt    string   `json:"prompt"`
	Keys      []string `json:"keys,omitempty"`
	// Relay wakes carry the mail as a genuine user message with the
	// agent-message relay source; generic nudges ("check your inbox") do not.
	Relay bool `json:"relay,omitempty"`
}

func enqueueInbound(inbox []InboxMail, mail InboxMail) []InboxMail {
	queued := append([]InboxMail(nil), inbox...)
	if mail.Priority {
		return append([]InboxMail{mail}, queued...)
	}
	return append(queued, mail)
}

// SendResult reports a send_to_agent execution (send-to-agent.js).
type SendResult struct {
	OK     bool      `json:"ok"`
	Detail string    `json:"detail"`
	Wake   *WakePlan `json:"wake,omitempty"`
	// Group is true when the target is a room: the bridge posts the body
	// verbatim with no inbox write — rooms have no offline inbox.
	Group bool `json:"group,omitempty"`
}

// SendA2AMessage validates and durably enqueues one 1:1 message, mirroring
// the non-group path of send-to-agent.js execute. Room targets return the
// group post body in Wake without any inbox write.
func (s *Service) SendA2AMessage(senderID, targetID, text string, priority bool) (SendResult, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return SendResult{OK: false, Detail: "Message was empty; nothing was sent."}, nil
	}
	if length := len([]rune(text)); length > AgentMessageMaxText {
		return SendResult{OK: false, Detail: fmt.Sprintf("Message too long (%d chars > %d). Nothing was sent.", length, AgentMessageMaxText)}, nil
	}
	items := s.Items()
	to, toGroup, resolveErr := ResolveSendTarget(items, senderID, targetID)
	at := s.nowMs()
	if resolveErr != nil {
		detail := resolveErr.Error() // detail-ok: tool-output detail string, never view state
		_ = s.mutate(func(tx *tx) error {
			tx.appendAudit(auditRow("message.refused", "", senderID, targetID, detail, at))
			return nil
		})
		return SendResult{OK: false, Detail: detail}, nil
	}
	var sender Item
	for _, entry := range items {
		if entry.ID == senderID {
			sender = entry
			break
		}
	}
	fromName := BotDisplayName(&sender, senderID)
	if toGroup {
		body := fmt.Sprintf("[%s]\n%s", fromName, text)
		note := ""
		if priority {
			note = " Note: priority is 1:1 only — this post did not interrupt members."
		}
		return SendResult{
			OK:     true,
			Detail: fmt.Sprintf("Posted to group %s.%s", BotDisplayName(&to, to.ID), note),
			Wake:   &WakePlan{BotID: to.ID, SessionID: to.SessionID, Prompt: body, Relay: true},
			Group:  true,
		}, nil
	}
	mail := InboxMail{
		FromID:      senderID,
		FromName:    fromName,
		Text:        text,
		TimestampMs: at,
		Priority:    priority,
	}
	detail := "Message queued."
	if priority {
		detail = "Priority message queued."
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
		tx.appendAudit(auditRow("message.queued", "", senderID, to.ID, detail, at))
		return nil
	}); err != nil {
		return SendResult{}, err
	}
	wake := &WakePlan{
		BotID:     to.ID,
		SessionID: to.SessionID,
		Prompt:    BuildInboundWakePrompt(mail),
		Keys:      []string{InboxKey(mail)},
		Relay:     true,
	}
	return SendResult{OK: true, Detail: fmt.Sprintf("Sent to %s.", BotDisplayName(&to, to.ID)), Wake: wake}, nil
}

// NotifyWakeResult records the outcome of one relay wake the bridge issued:
// accepted wakes move the entries to notified and append message.delivered;
// rejected wakes leave them pending for the next explicit wake
// (send-to-agent.js markInboxMessageAdmitted/unmark pair).
func (s *Service) NotifyWakeResult(botID string, keys []string, accepted bool, senderID string) error {
	if len(keys) == 0 {
		return nil
	}
	at := s.nowMs()
	return s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		keySet := map[string]bool{}
		for _, key := range keys {
			keySet[key] = true
		}
		next := cloneItem(item)
		changed := false
		for index := range next.Inbox {
			if !keySet[InboxKey(next.Inbox[index])] {
				continue
			}
			if accepted && next.Inbox[index].State == "" {
				next.Inbox[index].State = "notified"
				changed = true
			}
		}
		if !changed {
			return nil
		}
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		if accepted && senderID != "" {
			tx.appendAudit(auditRow("message.delivered", "", senderID, botID, "Recipient wake accepted.", at))
		}
		return nil
	})
}

// ClaimResult reports the mail one turn consumed at agent/pre-step.
type ClaimResult struct {
	Claimed []InboxMail `json:"claimed"`
}

// ClaimTurn is the step-1 pre-step claim (inbox-drain.js claimInboxMessages
// plus the delivered/running side effects): every unacked entry — pending or
// notified — is bound to this session+turn in one transaction; task mail
// marks its queued task delivered (attempts++, delivered audit deduped per
// task); routine mail moves its queued run to running.
func (s *Service) ClaimTurn(botID, sessionID string, turn int) (ClaimResult, error) {
	var result ClaimResult
	at := s.nowMs()
	err := s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		next := cloneItem(item)
		changed := false
		delivered := map[string]bool{}
		for index := range next.Inbox {
			mail := &next.Inbox[index]
			if mail.State == "claimed" {
				continue
			}
			mail.State = "claimed"
			mail.ClaimSession = sessionID
			mail.ClaimTurn = turn
			changed = true
			result.Claimed = append(result.Claimed, *mail)
			if mail.Kind == "task" && mail.TaskID != "" && !delivered[mail.TaskID] {
				delivered[mail.TaskID] = true
				tasks := s.taskSliceLocked()
				if taskIndex := findTaskIndex(tasks, mail.TaskID); taskIndex >= 0 {
					task := tasks[taskIndex]
					if task.Status == TaskQueued {
						updated := task
						updated.Status = TaskDelivered
						updated.Attempts++
						updated = withTaskEvent(updated, "delivered", botID, "Task reached the recipient.", at)
						tx.putTask(updated)
						if !s.auditHasDeliveredLocked(mail.TaskID) {
							tx.appendAudit(auditRow("task.delivered", mail.TaskID, task.FromID, botID, "Task reached the recipient.", at))
						}
					}
				}
			}
			if mail.Kind == "routine" && mail.RoutineID != "" && mail.RunID != "" {
				if routine, ok := s.routines[mail.RoutineID]; ok {
					updated := cloneRoutine(routine)
					runChanged := false
					for runIndex := range updated.RunHistory {
						run := &updated.RunHistory[runIndex]
						if run.RunID == mail.RunID && run.Status == "queued" {
							run.Status = "running"
							run.StartedAt = at
							run.SessionID = sessionID
							run.Turn = turn
							runChanged = true
						}
					}
					if runChanged {
						updated.RunSessionID = sessionID
						updated.RunTurn = turn
						// LastOutcome is the routine-level run state machine
						// (queued → running → completed/failed): SettleRuns
						// gates on it, so the claim must advance it too.
						updated.LastOutcome = RunRunning
						updated.UpdatedAt = at
						tx.putRoutine(updated)
					}
				}
			}
		}
		if !changed {
			return nil
		}
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		return nil
	})
	return result, err
}

func (s *Service) taskSliceLocked() []Task {
	out := make([]Task, 0, len(s.taskOrder))
	for _, id := range s.taskOrder {
		if task, ok := s.tasks[id]; ok {
			out = append(out, *task)
		}
	}
	return out
}

func (s *Service) auditHasDeliveredLocked(taskID string) bool {
	for _, row := range s.audit {
		if row.Type == "task.delivered" && row.TaskID == taskID {
			return true
		}
	}
	return false
}

// TurnEndResult reports a turn-end transition: acked/released mail counts,
// settled task ids, the requester wake plans and whether further mail is
// pending (the self-drain decision, inbox-drain.js turn/end branch).
type TurnEndResult struct {
	Acked          int        `json:"acked"`
	Released       int        `json:"released"`
	Pending        int        `json:"pending"`
	SettledTaskIDs []string   `json:"settledTaskIds,omitempty"`
	Wakes          []WakePlan `json:"wakes,omitempty"`
}

// TurnEnd is the session/event turn/end transition (inbox-drain.js +
// work-settlement.js settleTurn), one atomic commit:
//   - completed turns ack this turn's claimed mail — except task mail whose
//     task is paused (ackInboxMessages pause skip);
//   - any other ending releases claimed entries back to pending;
//   - notified entries this turn never claimed return to pending (the relay
//     content evaporated with the turn; the section surfaces them again);
//   - settlement: task mail consumed by this turn whose task was never
//     finished through update_task is auto-failed with the exact plugin
//     failure detail, a durable task-update mail to the requester, a work
//     note and the requester wake plan.
func (s *Service) TurnEnd(botID, sessionID string, turn int, reasonKind, reasonMessage string) (TurnEndResult, error) {
	var result TurnEndResult
	at := s.nowMs()
	completed := reasonKind == "completed"
	err := s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		next := cloneItem(item)
		tasks := s.taskSliceLocked()
		taskByID := map[string]int{}
		for index := range tasks {
			taskByID[tasks[index].ID] = index
		}
		taskDirty := map[string]bool{}
		settle := map[string]bool{}
		kept := make([]InboxMail, 0, len(next.Inbox))
		for _, mail := range next.Inbox {
			owned := mail.State == "claimed" && mail.ClaimSession == sessionID && mail.ClaimTurn == turn
			switch {
			case owned && completed:
				// Paused tasks keep their mail (ackInboxMessages skip).
				if mail.Kind == "task" && mail.TaskID != "" {
					if taskIndex, exists := taskByID[mail.TaskID]; exists && tasks[taskIndex].Status == TaskPaused {
						kept = append(kept, mail)
						continue
					}
				}
				result.Acked++
				if mail.Kind == "task" && mail.TaskID != "" {
					settle[mail.TaskID] = true
				}
				continue
			case owned:
				mail.State = ""
				mail.ClaimSession = ""
				mail.ClaimTurn = 0
				result.Released++
				if mail.Kind == "task" && mail.TaskID != "" {
					settle[mail.TaskID] = true
				}
				kept = append(kept, mail)
			case mail.State == "notified":
				// The wake this entry rode on is over: either this turn
				// consumed nothing or the entries never reached a turn.
				mail.State = ""
				kept = append(kept, mail)
			default:
				kept = append(kept, mail)
			}
		}
		next.Inbox = kept
		result.Pending = 0
		for _, mail := range kept {
			if mail.State != "claimed" {
				result.Pending++
			}
		}

		// Settlement (work-settlement.js settleTurn): tasks this turn consumed
		// that are still non-terminal are auto-failed — a turn end is never a
		// business result; only update_task is.
		detail := settlementDetail(reasonKind, reasonMessage)
		type requesterWake struct {
			botID     string
			sessionID string
		}
		wakeTargets := map[string]requesterWake{}
		for taskID := range settle {
			taskIndex, exists := taskByID[taskID]
			if !exists {
				continue
			}
			current := tasks[taskIndex]
			if current.ToID != botID || isTerminalTaskStatus(current.Status) || current.Status == TaskPaused {
				continue
			}
			finished := current
			if finished.Status == TaskQueued {
				finished.Status = TaskDelivered
				finished.Attempts++
				finished = withTaskEvent(finished, "delivered", botID, "Task was completed after queued delivery.", at)
			}
			finished.Status = TaskFailed
			finished.ResultSummary = ""
			finished.Error = clampRunes(detail, maxTaskErrorLen)
			finished = withTaskEvent(finished, TaskFailed, botID, detail, at)
			tasks[taskIndex] = finished
			taskDirty[taskID] = true
			result.SettledTaskIDs = append(result.SettledTaskIDs, taskID)

			update := taskUpdateMail(finished, botID, BotDisplayName(&next, botID), at)
			for _, itemID := range s.itemOrder {
				candidate := s.items[itemID]
				if candidate.ID == current.FromID && candidate.Kind != "room" {
					source := cloneItem(candidate)
					source.Inbox = enqueueInbound(source.Inbox, update)
					source.UpdatedAt = at
					source.Revision++
					tx.putItem(source)
					wakeTargets[current.FromID] = requesterWake{botID: current.FromID, sessionID: source.SessionID}
					break
				}
			}
			tx.appendAudit(auditRow("task.failed", taskID, current.FromID, botID, detail, at))
			if note := workNoteLine(finished); note != "" {
				next.WorkNotes = pushWorkNote(next.WorkNotes, note)
			}
		}
		for taskID := range taskDirty {
			tx.putTask(tasks[taskByID[taskID]])
		}
		for _, target := range wakeTargets {
			result.Wakes = append(result.Wakes, WakePlan{
				BotID:     target.botID,
				SessionID: target.sessionID,
				Prompt:    "Check your current dshbot inbox for pending task updates.",
			})
		}
		sort.Slice(result.Wakes, func(i, j int) bool { return result.Wakes[i].BotID < result.Wakes[j].BotID })
		sort.Strings(result.SettledTaskIDs)

		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		return nil
	})
	return result, err
}

// settlementDetail mirrors failureDetail (work-settlement.js:84-93).
func settlementDetail(reasonKind, reasonMessage string) string {
	if reasonKind == "completed" {
		return "Automatic failure: recipient turn ended normally without submitting update_task."
	}
	kind := reasonKind
	if kind == "" {
		kind = "error"
	}
	message := strings.TrimSpace(reasonMessage)
	if message != "" {
		return fmt.Sprintf("Automatic failure: recipient turn %s: %s.", kind, message)
	}
	return fmt.Sprintf("Automatic failure: recipient turn %s.", kind)
}

// taskUpdateMail mirrors taskUpdateMessage (work-settlement.js:96-109).
func taskUpdateMail(task Task, actorID, actorName string, at int64) InboxMail {
	detail := task.Error
	if task.Status == TaskCompleted {
		detail = task.ResultSummary
		if detail == "" {
			detail = "completed without a summary"
		}
	} else if detail == "" {
		detail = "failed without a reason"
	}
	return InboxMail{
		Kind:        "task-update",
		TaskID:      task.ID,
		FromID:      actorID,
		FromName:    actorName,
		Text:        fmt.Sprintf("[Task update] %s is %s: %s", task.ID, task.Status, detail),
		TimestampMs: at,
	}
}

func workNoteLine(task Task) string {
	label := strings.Join(strings.Fields(task.Task), " ")
	if label == "" {
		label = task.ID
	}
	if len([]rune(label)) > workNoteLabelMax {
		label = string([]rune(label)[:workNoteLabelMax])
	}
	detail := task.Error
	if detail == "" {
		detail = task.ResultSummary
	}
	detail = clampRunes(detail, workNoteDetailMax)
	if detail != "" {
		return fmt.Sprintf("[work] task \"%s\": %s %s", label, task.Status, detail)
	}
	return fmt.Sprintf("[work] task \"%s\": %s", label, task.Status)
}

func pushWorkNote(notes []string, line string) []string {
	line = strings.Join(strings.Fields(line), " ")
	if line == "" {
		return notes
	}
	out := append(append([]string(nil), notes...), line)
	if len(out) > maxWorkNotes {
		out = out[len(out)-maxWorkNotes:]
	}
	return out
}

// ReconcileInbox is the startup reconcile (inbox-drain.js restorePendingInbox):
// process death can strand entries in notified/claimed; every non-acked entry
// returns to pending so the next explicit wake or user turn delivers it.
func (s *Service) ReconcileInbox() (int, error) {
	count := 0
	at := s.nowMs()
	err := s.mutate(func(tx *tx) error {
		for _, id := range s.itemOrder {
			item := s.items[id]
			dirty := false
			next := cloneItem(item)
			for index := range next.Inbox {
				if next.Inbox[index].State != "" {
					next.Inbox[index].State = ""
					next.Inbox[index].ClaimSession = ""
					next.Inbox[index].ClaimTurn = 0
					dirty = true
					count++
				}
			}
			if dirty {
				next.UpdatedAt = at
				next.Revision++
				tx.putItem(next)
			}
		}
		return nil
	})
	return count, err
}

// BuildInboundWakePrompt ports buildAgentInboundWakePrompt
// (agent-messaging.js:130-183): the exact relay user-message text for one
// mail entry.
func BuildInboundWakePrompt(mail InboxMail) string {
	if mail.Kind == "routine" {
		fromName := mail.FromName
		if fromName == "" {
			fromName = "Routine"
		}
		lines := []string{
			fmt.Sprintf("[Scheduled user instruction: %s]", fromName),
			"Execute this pending scheduled instruction from the user in this bot conversation. It is not a delegated A2A task or a message from another bot.",
			"",
			clampAgentMessage(mail.Text, AgentMessageMaxText),
		}
		if previous := clampAgentMessage(mail.PreviousOutput, 8000); previous != "" {
			lines = append(lines, "", "## Previous result",
				fmt.Sprintf("Last run output:\n%s\nContinue from where it stopped; do not repeat already-reported work.", previous))
		}
		outputs := mail.ContextOutputs
		if len(outputs) > 3 {
			outputs = outputs[:3]
		}
		for _, entry := range outputs {
			name := strings.TrimSpace(entry.Name)
			if name == "" {
				name = "Routine"
			}
			if output := clampAgentMessage(entry.Output, 8000); output != "" {
				lines = append(lines, "", fmt.Sprintf("## From routine \"%s\"", name), output)
			}
		}
		if notepad := clampAgentMessage(mail.Notepad, 4000); notepad != "" {
			lines = append(lines, "", "## Notepad", notepad)
		}
		if watch := clampAgentMessage(mail.WatchContent, 8000); watch != "" {
			lines = append(lines, "", "## Watched change", watch)
		}
		lines = append(lines, "",
			"Report the requested result here. Do not replace this instruction with an inbox status report or send_to_agent to the user.")
		if mail.SilentAllowed {
			lines = append(lines, "If there is nothing new to report, reply exactly [SILENT].")
		}
		return strings.Join(lines, "\n")
	}
	if mail.Kind == "task" || (mail.TaskID != "" && mail.Task != "") {
		return buildTaskWakePrompt(mail)
	}
	fromName := strings.TrimSpace(mail.FromName)
	if fromName == "" {
		fromName = "An agent"
	}
	fromID := strings.TrimSpace(mail.FromID)
	body := clampAgentMessage(mail.Text, AgentMessageMaxText)
	cue := fmt.Sprintf("[agent] A message just arrived from another of your user's agents: %s", fromName)
	if fromID != "" {
		cue += fmt.Sprintf(" (id: %s)", fromID)
	}
	cue += "."
	var second string
	if mail.Priority {
		second = "This is a PRIORITY instruction from another assistant - not the user typing here. It is queued ahead of ordinary pending messages and will be handled before them once the next turn starts; it does not interrupt work already in progress. Your user can already see it in this chat."
	} else {
		second = "This is another assistant reaching out — not the user typing here. It arrived asynchronously, and your user can already see it in this chat."
	}
	reply := fmt.Sprintf("If it needs a reply or an action, handle it: reply to %s with send_to_agent", fromName)
	if fromID != "" {
		reply += fmt.Sprintf(" (their id: %s)", fromID)
	}
	reply += ", which reaches them on a later turn — not a live back-and-forth — and use SendMessage / your user chat only when you have a real result to share. If it is just an FYI with nothing for you to do, it is fine to stay silent — no need to reply just to acknowledge it."
	return strings.Join([]string{cue, second, "", fmt.Sprintf("%s: %s", fromName, body), "", reply}, "\n")
}

// buildTaskWakePrompt ports buildTaskWakePrompt (agent-messaging.js:99-123).
func buildTaskWakePrompt(mail InboxMail) string {
	fromName := mail.FromName
	if fromName == "" {
		fromName = "An agent"
	}
	task := clampAgentMessage(mail.Task, AgentMessageMaxText)
	constraints := []string{}
	for _, entry := range mail.Constraints {
		if text := strings.TrimSpace(entry); text != "" {
			constraints = append(constraints, text)
		}
	}
	success := clampAgentMessage(mail.SuccessCriteria, 2000)
	cue := fmt.Sprintf("[agent] A delegated task arrived from %s", fromName)
	if mail.TaskID != "" {
		cue += fmt.Sprintf(" (task id: %s)", mail.TaskID)
	}
	cue += "."
	lines := []string{
		cue,
		"This is an asynchronous task from another assistant, not a user message. Work on it only within the stated constraints.",
		"",
		fmt.Sprintf("Task: %s", task),
	}
	if len(constraints) > 0 {
		lines = append(lines, "Constraints:")
		for _, entry := range constraints {
			lines = append(lines, fmt.Sprintf("- %s", entry))
		}
	}
	if success != "" {
		lines = append(lines, fmt.Sprintf("Success criteria: %s", success))
	}
	finish := "When you finish, call update_task with taskId"
	if mail.TaskID != "" {
		finish += fmt.Sprintf(" \"%s\"", mail.TaskID)
	}
	finish += " and status completed or failed. Include a concise result or failure reason. Do not claim completion only in prose."
	lines = append(lines, "", finish)
	return strings.Join(lines, "\n")
}
