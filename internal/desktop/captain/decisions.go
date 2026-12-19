package captain

// Append-only per-bot decisions ledger, the native port of Wisle's
// decisions/<itemUid>.tsv (vendor/dsh-whale lib/bots/fs-home.js
// appendDecisionTsv). Rows journal atomically inside the same commit as the
// action they record, so a crash never tears the decision from its effect.
// Stricter than Wisle on purpose: bots cannot append rows — the ledger is an
// owner/worker-authored source of truth bots only read (Wisle exposes a
// bot_decision_append tool; MyGo does not).

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Decision is one ledger row. Field names mirror the TSV columns:
// ts, actor, phase, decision, evidence, notes.
type Decision struct {
	BotID      string `json:"botId"`
	ItemUID    string `json:"itemUid,omitempty"`
	DispatchID string `json:"dispatchId,omitempty"`
	Ts         int64  `json:"ts"`
	Actor      string `json:"actor"`
	Phase      string `json:"phase"`
	Decision   string `json:"decision"`
	Evidence   string `json:"evidence,omitempty"`
	Notes      string `json:"notes,omitempty"`
}

const (
	limitDecisionText = 300
	limitDecisionEv   = 500
)

func clipDecisionText(text string, max int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	runes := []rune(text)
	if len(runes) > max {
		return string(runes[:max])
	}
	return text
}

// decisionRecord wraps a row in its journal record envelope.
func decisionRecord(d Decision) record {
	row := d
	return record{Type: "decision", Decision: &row}
}

// appendDecisionLocked prepends the row to the record list the caller is
// about to commit. Caller must hold s.mu.
func appendDecisionRecords(records []record, rows ...Decision) []record {
	for _, row := range rows {
		records = append(records, decisionRecord(row))
	}
	return records
}

// storeDecisionLocked mutates the in-memory index after a successful commit.
func (s *Service) storeDecisionLocked(d Decision) {
	s.decisions[d.BotID] = append(s.decisions[d.BotID], d)
}

// ownerDecisionRowsLocked derives the owner-decision rows a committed item
// command implies. pre is the item state before the mutation (nil for
// creates); events/snapshots come from the command result. Caller holds s.mu.
func ownerDecisionRowsLocked(s *Service, cmd Command, p Principal, pre *Item, result Result, now int64) []Decision {
	if !p.owner() || result.Item == nil {
		return nil
	}
	item := result.Item
	evidence := fmt.Sprintf("#%d %s", item.Number, item.Title)
	base := Decision{
		BotID:   item.OwnerBotID,
		ItemUID: item.UID,
		Ts:      now,
		Actor:   "owner",
		Phase:   "review",
	}
	noteText := func() string {
		if cmd.Note != nil {
			return clipDecisionText(*cmd.Note, limitDecisionText)
		}
		if cmd.Reason != nil {
			return clipDecisionText(*cmd.Reason, limitDecisionText)
		}
		return ""
	}
	switch cmd.Type {
	case CmdOwnerAccept:
		row := base
		row.Decision = "accepted"
		row.Evidence = clipDecisionText(evidence, limitDecisionEv)
		row.Notes = noteText()
		return []Decision{row}
	case CmdCancel:
		row := base
		row.Decision = "canceled"
		row.Evidence = clipDecisionText(evidence, limitDecisionEv)
		row.Notes = noteText()
		return []Decision{row}
	case CmdComment:
		if pre == nil || pre.Status != StatusNeedsYou || pre.QuestionEvent == 0 {
			return nil
		}
		answered := false
		for _, ev := range result.Events {
			if ev.Kind == EventStatus {
				if cause, _ := ev.Data["cause"].(string); cause == "answer" {
					answered = true
				}
			}
		}
		if !answered {
			return nil
		}
		row := base
		row.Decision = "answered"
		row.Evidence = clipDecisionText(questionSummaryLocked(s, pre), limitDecisionEv)
		if cmd.Text != nil {
			row.Notes = clipDecisionText(*cmd.Text, limitDecisionText)
		}
		return []Decision{row}
	}
	return nil
}

// questionSummaryLocked renders the open question of the pre-answer item for
// the evidence column: the ask prompts, or the question comment text.
func questionSummaryLocked(s *Service, pre *Item) string {
	for _, ev := range s.events[pre.UID] {
		if ev.ID != pre.QuestionEvent {
			continue
		}
		var parts []string
		if ask, ok := ev.Data["ask"]; ok {
			if raw, err := json.Marshal(ask); err == nil {
				var structured Ask
				if json.Unmarshal(raw, &structured) == nil {
					for _, q := range structured.Questions {
						parts = append(parts, q.Prompt)
					}
				}
			}
		}
		if len(parts) == 0 {
			if text, _ := ev.Data["text"].(string); text != "" {
				parts = append(parts, text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " / ")
		}
	}
	return fmt.Sprintf("#%d %s", pre.Number, pre.Title)
}

// settlementDecisionRow is the port of maybeAppendSettlementDecision +
// verificationDecision (execution-engine.js / verification.js): the worker
// settlement row in the owning bot's ledger.
func settlementDecisionRow(x *Execution, state string, receipt *Receipt, now int64) Decision {
	passed := receipt != nil && receipt.Passed
	row := Decision{
		BotID:      x.BotID,
		ItemUID:    x.ItemUID,
		DispatchID: x.DispatchID,
		Ts:         now,
		Actor:      "worker:" + x.DispatchID,
	}
	verifyStatus := "not_requested"
	verifyTail := ""
	exitCode := 0
	hasExit := false
	if receipt != nil {
		verifyStatus = receipt.VerifyStatus
		verifyTail = receipt.VerifyTail
		if receipt.VerifyStatus != "" && receipt.VerifyStatus != "not_requested" {
			exitCode = receipt.ExitCode
			hasExit = true
		}
	}
	if verifyStatus == "" {
		verifyStatus = "not_requested"
	}
	if verifyStatus == "not_requested" {
		row.Phase = "execute"
		if passed {
			row.Decision = "completed"
		} else {
			row.Decision = "failed"
		}
		row.Evidence = clipDecisionText(fmt.Sprintf("dispatch=%s verification=not_requested", x.DispatchID), limitDecisionEv)
	} else {
		row.Phase = "verify"
		if verifyStatus == "passed" {
			row.Decision = "verified"
		} else {
			row.Decision = verifyStatus
		}
		result := verifyStatus
		if hasExit {
			tail := strings.Join(strings.Fields(verifyTail), " ")
			if tail == "" {
				tail = "(no output)"
			}
			result = fmt.Sprintf("exit=%d %s", exitCode, tail)
		}
		row.Evidence = clipDecisionText(fmt.Sprintf("cmd=%s %s", formatVerifyArgv(x.Spec.VerifyArgv), result), limitDecisionEv)
	}
	var notes []string
	notes = append(notes, fmt.Sprintf("execution=%s attempt=%d", x.DispatchID, x.AttemptEpoch))
	if receipt != nil && receipt.Worktree != nil && receipt.Worktree.Head != "" {
		notes = append(notes, "candidate="+receipt.Worktree.Head)
	}
	if x.Spec.DoneMeans != "" {
		notes = append(notes, clipDecisionText(x.Spec.DoneMeans, 220))
	}
	if receipt != nil && receipt.Worktree != nil && receipt.Worktree.Retained && receipt.Worktree.Path != "" {
		notes = append(notes, "worktree="+receipt.Worktree.Path)
	}
	row.Notes = clipDecisionText(strings.Join(notes, " | "), limitDecisionText)
	return row
}

// formatVerifyArgv renders the verify argv the way verification.js's
// formatVerifyCommand does: shell-joined for the evidence column.
func formatVerifyArgv(argv []string) string {
	return strings.Join(argv, " ")
}

// ListDecisions returns the bot's most recent ledger rows, newest first,
// optionally filtered to one item. limit <= 0 defaults to 20, capped at 100.
func (s *Service) ListDecisions(botID, itemUID string, limit int) []Decision {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows := s.decisions[botID]
	out := make([]Decision, 0, limit)
	for i := len(rows) - 1; i >= 0 && len(out) < limit; i-- {
		row := rows[i]
		if itemUID != "" && row.ItemUID != itemUID {
			continue
		}
		out = append(out, row)
	}
	return out
}
