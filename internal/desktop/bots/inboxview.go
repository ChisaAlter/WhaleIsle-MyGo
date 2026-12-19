package bots

import "strings"

// inboxview.go renders the dshbot:inbox system prompt section (inbox-drain.js
// section registration at :792-821) from journaled state.

// deliverableMail mirrors isDeliverableMail (inbox-drain.js:139-148): routine
// mail is deliverable only while its run is the routine's pending one and the
// last outcome is queued/running; task mail only while the task is
// queued/delivered; ordinary mail always.
func deliverableMail(item *Item, routines []Routine, tasks []Task, mail InboxMail) bool {
	if mail.Kind == "routine" {
		for _, routine := range routines {
			if routine.ID == mail.RoutineID && routine.PendingRunID == mail.RunID &&
				(routine.LastOutcome == "queued" || routine.LastOutcome == "running") {
				return true
			}
		}
		return false
	}
	if mail.Kind != "task" {
		return true
	}
	for _, task := range tasks {
		if task.ID == mail.TaskID {
			return task.Status == TaskQueued || task.Status == TaskDelivered
		}
	}
	return false
}

// InboxSectionText is the section body for one bot: deliverable unnotified
// mail rendered as wake prompts joined by blank lines. Notified entries are
// omitted exactly like admitted mail in the plugin — their content already
// rides the relay user message; claimed entries are being consumed.
func (s *Service) InboxSectionText(botID string) string {
	item, ok := s.Item(botID)
	if !ok || len(item.Inbox) == 0 {
		return ""
	}
	routines := s.Routines()
	tasks := s.tasksView()
	deliverable := []InboxMail{}
	for _, mail := range item.Inbox {
		if mail.State != "" {
			continue
		}
		if deliverableMail(&item, routines, tasks, mail) {
			deliverable = append(deliverable, mail)
		}
	}
	// prioritizeAgentInbound: priority entries first, stable within class.
	ordered := make([]InboxMail, 0, len(deliverable))
	for _, mail := range deliverable {
		if mail.Priority {
			ordered = append(ordered, mail)
		}
	}
	for _, mail := range deliverable {
		if !mail.Priority {
			ordered = append(ordered, mail)
		}
	}
	parts := make([]string, 0, len(ordered))
	for _, mail := range ordered {
		parts = append(parts, BuildInboundWakePrompt(mail))
	}
	return strings.Join(parts, "\n\n")
}

// DrainPendingRow is one seam-originated wake the bridge's drain poll must
// issue (WakePending handoff, types.go).
type DrainPendingRow struct {
	BotID     string `json:"botId"`
	SessionID string `json:"sessionId"`
	Prompt    string `json:"prompt"`
}

// DrainPending lists the bots with a user-initiated wake outstanding.
func (s *Service) DrainPending() []DrainPendingRow {
	rows := []DrainPendingRow{}
	for _, item := range s.Items() {
		if item.Kind == "room" || !item.WakePending || item.SessionID == "" {
			continue
		}
		// The instruction follows the mail mix: routine mail gets the plugin's
		// routine execution instruction (control-plane.js:554), task-only
		// inboxes the task instruction.
		prompt := "Check your current dshbot inbox for pending tasks. Ignore paused or cancelled tasks."
		for _, mail := range item.Inbox {
			if mail.Kind == "routine" && mail.State == "" {
				prompt = RoutineWakeInstruction
				break
			}
		}
		rows = append(rows, DrainPendingRow{
			BotID:     item.ID,
			SessionID: item.SessionID,
			Prompt:    prompt,
		})
	}
	return rows
}

// DrainWakeDone clears the handoff after the bridge's attempt — accepted or
// not, matching the plugin's one-shot wake semantics: a failed wake leaves
// the mail queued for a later explicit wake, not a retry loop.
func (s *Service) DrainWakeDone(botID string, accepted bool) error {
	at := s.nowMs()
	return s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok || !item.WakePending {
			return nil
		}
		next := cloneItem(item)
		next.WakePending = false
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		if !accepted {
			// One-shot wake semantics (control-plane.js:563-570): the failed
			// wake fails every still-queued routine run of the bot.
			for _, routine := range s.routineSliceLocked() {
				if routine.BotID != botID || routine.LastOutcome != RunQueued {
					continue
				}
				s.failRoutineLocked(tx, cloneRoutine(&routine), routine.PendingRunID,
					"Routine wake failed: recipient wake was not accepted", at, 0, "")
			}
		}
		return nil
	})
}
