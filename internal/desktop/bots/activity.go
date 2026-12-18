package bots

import (
	"strings"
)

// activity.go ports the unread/activity derivation of profile-ops.js
// (activityFor, markRead) plus the objective control intent of
// control-plane.js objectiveCommand. The plugin derives activity live from
// session transcript events; the native owner journals a compact mirror the
// bridge feeds through RecordActivityEvent, so bot/activity is pure Go.

// maxAttentionIDs bounds the open approval/question id set per bot. The
// plugin scans the full transcript; the mirror only needs enough ids to
// answer "is anything undecided".
const maxAttentionIDs = 32

// compactPreview mirrors compactPreview (profile-ops.js:167-171): whitespace
// collapsed, 240 code points, ellipsis.
func compactPreview(value string, maximum int) string {
	text := strings.Join(strings.Fields(value), " ")
	points := []rune(text)
	if len(points) <= maximum {
		return text
	}
	return string(points[:maximum-1]) + "…"
}

// ActivityEventInput is one mirrored session event the bridge reports.
type ActivityEventInput struct {
	Type       string `json:"type"`
	SourceKind string `json:"sourceKind,omitempty"`
	Text       string `json:"text,omitempty"`
	ID         string `json:"id,omitempty"`
	Seq        int    `json:"seq"`
	At         int64  `json:"at"`
	Turn       int    `json:"turn,omitempty"`
}

// silentTurn mirrors silentTurnsFor (profile-ops.js:192-203): a terminal
// routine run marked silent keeps its whole turn out of the activity surface.
func silentTurn(item *Item, routines []Routine, sessionID string, turn int) bool {
	if item.Kind == "room" || turn <= 0 {
		return false
	}
	for _, routine := range routines {
		if routine.BotID != item.ID {
			continue
		}
		for _, run := range routine.RunHistory {
			if run.Silent && run.SessionID == sessionID && run.Turn == turn {
				return true
			}
		}
	}
	return false
}

func isActivityEvent(typeName string) bool {
	switch typeName {
	case "turn/end", "assistant/message", "user/message", "tool/result":
		return true
	}
	return false
}

// RecordActivityEvent folds one mirrored session event into the bot's
// journaled activity state. Events arrive in transcript order; a seq that
// does not advance the mirror is ignored, matching the plugin's "latest
// activity" scan. Silent routine turns never surface (their events are
// dropped as they arrive — the run's silent flag is settled by turn end,
// and routine completions are the only silent turns).
func (s *Service) RecordActivityEvent(botID string, in ActivityEventInput) error {
	at := s.nowMs()
	return s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		next := cloneItem(item)
		changed := false
		if isActivityEvent(in.Type) && in.Seq > next.Activity.Seq {
			routines := make([]Routine, 0, len(s.routineOrder))
			for _, id := range s.routineOrder {
				if routine, exists := s.routines[id]; exists {
					routines = append(routines, *routine)
				}
			}
			if !silentTurn(&next, routines, next.SessionID, in.Turn) {
				next.Activity.Seq = in.Seq
				next.Activity.At = in.At
				changed = true
			}
		}
		// directPreview (profile-ops.js:173-189): assistant text, or user
		// text only from genuine user/agent-message sources.
		if in.Text != "" {
			switch {
			case in.Type == "assistant/message":
				next.Activity.Preview = compactPreview(in.Text, 240)
				changed = true
			case in.Type == "user/message" && (in.SourceKind == "user" || in.SourceKind == "agent-message"):
				next.Activity.Preview = compactPreview(in.Text, 240)
				changed = true
			}
		}
		if in.ID != "" {
			switch in.Type {
			case "approval/asked", "user-questions/asked":
				found := false
				for _, id := range next.Activity.Attention {
					if id == in.ID {
						found = true
						break
					}
				}
				if !found {
					next.Activity.Attention = append(next.Activity.Attention, in.ID)
					if len(next.Activity.Attention) > maxAttentionIDs {
						next.Activity.Attention = next.Activity.Attention[len(next.Activity.Attention)-maxAttentionIDs:]
					}
					changed = true
				}
			case "approval/decided", "user-questions/answered":
				filtered := make([]string, 0, len(next.Activity.Attention))
				for _, id := range next.Activity.Attention {
					if id != in.ID {
						filtered = append(filtered, id)
					}
				}
				if len(filtered) != len(next.Activity.Attention) {
					next.Activity.Attention = filtered
					changed = true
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
}

// ActivityRow is one bot/activity entry (profile-ops.js activityFor).
type ActivityRow struct {
	Goal            *ObjectiveMirror `json:"goal,omitempty"`
	LastRun         *ActivityLastRun `json:"lastRun,omitempty"`
	BotID           string           `json:"botId"`
	SessionID       string           `json:"sessionId"`
	Preview         string           `json:"preview"`
	WorkSummary     string           `json:"workSummary"`
	ReadInitialized bool             `json:"readInitialized"`
	Attention       bool             `json:"attention"`
	LastSeenSeq     int              `json:"lastSeenSeq"`
	ActivitySeq     int              `json:"activitySeq"`
	ActivityAt      int64            `json:"activityAt"`
}

// ActivityLastRun mirrors the lastRun row (profile-ops.js:224-240).
type ActivityLastRun struct {
	RoutineID string `json:"routineId"`
	RunID     string `json:"runId"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Silent    bool   `json:"silent"`
	EndedAt   int64  `json:"endedAt"`
}

// lastRoutineRun mirrors lastRoutineRun: the bot's latest run across its
// catalog routines.
func lastRoutineRun(item *Item, routines []Routine) *ActivityLastRun {
	if item.Kind == "room" {
		return nil
	}
	var latest *ActivityLastRun
	for _, routine := range routines {
		if routine.BotID != item.ID {
			continue
		}
		for _, run := range routine.RunHistory {
			endedAt := run.EndedAt
			if endedAt == 0 {
				endedAt = run.StartedAt
			}
			if endedAt == 0 {
				endedAt = run.CreatedAt
			}
			if latest != nil && endedAt <= latest.EndedAt {
				continue
			}
			latest = &ActivityLastRun{
				RoutineID: routine.ID,
				RunID:     run.RunID,
				Name:      routine.Name,
				Status:    run.Status,
				Silent:    run.Silent,
				EndedAt:   endedAt,
			}
		}
	}
	return latest
}

// ActivityRows derives the bot/activity report for the requested ids,
// preserving request order.
func (s *Service) ActivityRows(ids []string) []ActivityRow {
	items := s.Items()
	routines := s.Routines()
	byID := map[string]int{}
	for index := range items {
		byID[items[index].ID] = index
	}
	rows := make([]ActivityRow, 0, len(ids))
	for _, id := range ids {
		index, ok := byID[id]
		if !ok {
			continue
		}
		item := items[index]
		lastRun := lastRoutineRun(&item, routines)
		workSummary := ""
		if len(item.WorkNotes) > 0 {
			workSummary = item.WorkNotes[len(item.WorkNotes)-1]
		} else if lastRun != nil && !lastRun.Silent {
			workSummary = lastRun.Name + ": " + lastRun.Status
		}
		row := ActivityRow{
			BotID:           item.ID,
			SessionID:       item.SessionID,
			ActivitySeq:     item.Activity.Seq,
			ActivityAt:      item.Activity.At,
			Preview:         item.Activity.Preview,
			ReadInitialized: item.ReadInitialized,
			LastSeenSeq:     item.LastSeenSeq,
			Attention:       len(item.Activity.Attention) > 0,
			LastRun:         lastRun,
			WorkSummary:     workSummary,
		}
		if item.ObjectiveMirror.Phase != "" {
			mirror := item.ObjectiveMirror
			row.Goal = &mirror
		}
		rows = append(rows, row)
	}
	return rows
}

// --- objective control intent (control-plane.js objectiveCommand) ----------
//
// The Host goals service owns the live goal; Go owns the user's intent and
// the catalog objective text. The bridge reconciles live goals to intent on
// agent/created, agent/status idle and catalog refreshes (objective.js
// registerObjective), reporting the resulting goal view back through
// ReportObjectiveMirror.

// ObjectiveControlStart validates and records the start intent
// (objectiveCommand 'start'): the objective text must exist.
func (s *Service) ObjectiveControlStart(botID string) error {
	at := s.nowMs()
	return s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		if strings.TrimSpace(item.Objective) == "" {
			return invalid("objective: set a Bot objective before starting it")
		}
		next := cloneItem(item)
		next.ObjectiveControl = "started"
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		return nil
	})
}

// ObjectiveControlPause records the pause intent (objectiveCommand 'pause').
func (s *Service) ObjectiveControlPause(botID string) error {
	at := s.nowMs()
	return s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		next := cloneItem(item)
		next.ObjectiveControl = "paused"
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		return nil
	})
}

// ObjectiveControlClear wipes the objective text and intent with the audit
// row (objectiveCommand 'clear').
func (s *Service) ObjectiveControlClear(botID string, expectedRevision int) error {
	at := s.nowMs()
	return s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		if expectedRevision > 0 && item.Revision != expectedRevision {
			return wrapSentinel(ErrRevisionConflict, "bot %s", botID)
		}
		next := cloneItem(item)
		next.Objective = ""
		next.ObjectiveControl = ""
		next.ObjectiveMirror = ObjectiveMirror{}
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		tx.appendAudit(AuditEntry{
			ID:     newID(),
			Type:   "bot.objective.cleared",
			ToID:   botID,
			Detail: "Cleared " + BotDisplayName(&next, botID) + " objective.",
			At:     at,
		})
		return nil
	})
}

// ReportObjectiveMirror stores the bridge-reported live goal view.
func (s *Service) ReportObjectiveMirror(botID string, mirror ObjectiveMirror) error {
	at := s.nowMs()
	return s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		if item.ObjectiveMirror == mirror {
			return nil
		}
		next := cloneItem(item)
		next.ObjectiveMirror = mirror
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		return nil
	})
}
