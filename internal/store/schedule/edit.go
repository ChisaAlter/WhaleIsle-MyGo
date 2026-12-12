package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"whaleisle/internal/dsh/api"
)

// RuleSnapshot excludes catalog/delivery metadata from the exact CAS record.
func RuleSnapshot(raw json.RawMessage) (json.RawMessage, error) {
	var record map[string]json.RawMessage
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	kind := ""
	_ = json.Unmarshal(record["kind"], &kind)
	keys := []string{"id", "kind", "title", "prompt", "scheduledAt"}
	switch kind {
	case "at":
	case "after":
		keys = append(keys, "afterSeconds")
	case "every":
		keys = append(keys, "everySeconds")
	case "daily":
		keys = append(keys, "time", "timeZone")
	case "weekly":
		keys = append(keys, "time", "timeZone", "weekdays")
	case "cron":
		keys = append(keys, "expression", "timeZone")
	case "rrule":
		keys = append(keys, "rrule")
	default:
		return nil, fmt.Errorf("unsupported schedule kind %q", kind)
	}
	out := map[string]json.RawMessage{}
	for _, key := range keys {
		if len(record[key]) == 0 {
			return nil, fmt.Errorf("missing schedule field %s", key)
		}
		out[key] = record[key]
	}
	return json.Marshal(out)
}

// scheduleEditRequest is the pinned runtime's edit envelope: one action against
// one task, carrying the updatedAt value the editor read as its concurrency
// baseline. It replaced the rc.4 schedule/update + schedule/delete pair, whose
// request carried a full rule snapshot instead.
func scheduleEditRequest(row Entry, action string, fields map[string]any) map[string]any {
	request := map[string]any{"id": row.ID, "action": action, "expectedUpdatedAt": expectedUpdatedAt(row.Raw)}
	for key, value := range fields {
		request[key] = value
	}
	return request
}

// expectedUpdatedAt is the list record's own updatedAt, or null when the record
// carries none, which the Host accepts as "no baseline".
func expectedUpdatedAt(raw json.RawMessage) json.RawMessage {
	var record map[string]json.RawMessage
	if json.Unmarshal(raw, &record) == nil {
		if value := record["updatedAt"]; len(value) > 0 {
			return value
		}
	}
	return json.RawMessage("null")
}

// ResultError retains the Host recovery code without parsing display text.
type ResultError struct {
	Code    string
	Message string
}

func (e *ResultError) Error() string { return e.Code + ": " + e.Message }

func resultError(raw json.RawMessage) error {
	var out struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("invalid schedule result: %w", err)
	}
	if out.Code != "" {
		return &ResultError{Code: out.Code, Message: out.Message}
	}
	return nil
}

// Update commits against the record captured when editing began, never a newer list.
func (s *Store) Update(ctx context.Context, row Entry, title, prompt *string, change json.RawMessage) error {
	return s.UpdateRuleAndDestination(ctx, row, title, prompt, change, nil)
}

// UpdateRuleAndDestination keeps native target edits in the existing atomic
// edit rather than scheduling a second mutation after Save.
func (s *Store) UpdateRuleAndDestination(ctx context.Context, row Entry, title, prompt *string, change json.RawMessage, target *ScheduleDestination) error {
	expected, err := RuleSnapshot(row.Raw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if row.ID == "" || strings.TrimSpace(row.SessionID) == "" && !(s.verifiedCleanup && s.catalogEntryLocked(row, true)) {
		s.mu.Unlock()
		return fmt.Errorf("missing owning Session or task")
	}
	client := s.client
	conn := s.connL
	if s.busy || client == nil || (row.Origin != "" && row.Origin != client.Endpoint.Origin) {
		s.mu.Unlock()
		return fmt.Errorf("not connected or another schedule write is pending")
	}
	if target != nil {
		allowedPreset := target.Create == nil || target.Create.AgentPreset == "" ||
			target.Create.CWD == row.Target.Create.CWD && target.Create.AgentPreset == row.Target.Create.AgentPreset
		if !target.valid() || !allowedPreset || !s.operationsAvailableLocked() || !s.catalogEntryLocked(row, true) {
			s.mu.Unlock()
			return fmt.Errorf("schedule destination changed or is unavailable")
		}
	}
	s.busy = true
	s.lastAction = ""
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	patch := map[string]any{}
	if target != nil {
		patch["target"] = target
	}
	if title != nil {
		patch["title"] = *title
	}
	if prompt != nil {
		patch["prompt"] = *prompt
	}
	if trimmed := bytes.TrimSpace(change); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		patch["timing"] = change
	}
	rpc, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(conn.Context(), cancel)
	defer func() { stop(); cancel() }()
	rrule := expectedRRule(change)
	var out api.ScheduleEditResult
	err = client.Call(rpc, "schedule/edit", map[string]any{"request": scheduleEditRequest(row, "update", map[string]any{"patch": patch})}, &out)
	var committed json.RawMessage
	if err == nil {
		var fresh Entry
		fresh, err = committedEntry(out, row.ID)
		if err == nil && target != nil && !target.matches(fresh.Target) {
			err = fmt.Errorf("schedule edit returned no matching destination")
		}
		if err == nil && rrule != "" && expectedRRule(fresh.Raw) != rrule {
			err = fmt.Errorf("schedule edit returned no matching recurrence")
		}
		committed = fresh.Raw
	}
	// The JSON merge runs against the published rows before taking the lock;
	// the result is adopted only if no catalog replaced those rows meanwhile.
	var base, merged []Entry
	if err == nil {
		base = s.Snapshot().Value.Rows
		merged = mergeCommittedRows(base, row, expected, committed)
	}
	s.mu.Lock()
	if s.client != client || !conn.Valid() {
		s.mu.Unlock()
		return fmt.Errorf("Host connection changed; refresh to verify the result")
	}
	s.busy = false
	if err == nil {
		s.lastAction = "Schedule saved"
		if sameRows(s.rows, base) {
			s.rows = merged
		} else {
			s.rows = mergeCommittedRows(s.rows, row, expected, committed)
		}
	}
	current := s.client == client
	sid := s.sessionID
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	var failure *ResultError
	refresh := err == nil || target != nil || rrule != "" || (errors.As(err, &failure) &&
		(failure.Code == "schedule_conflict" || failure.Code == "schedule_ended" || failure.Code == "schedule_not_found"))
	if refresh && current {
		s.Refresh(ctx, sid)
	}
	return err
}

// StartDeleteEntry runs DeleteEntry off the UI thread with context.Background
// so closing the originating popover never cancels an in-flight Host mutation.
func (s *Store) StartDeleteEntry(row Entry, onDone func()) {
	if s == nil {
		return
	}
	go func() {
		_ = s.DeleteEntry(context.Background(), row)
		if onDone != nil {
			onDone()
		}
	}()
}

func (s *Store) DeleteChecked(ctx context.Context, sessionID, id string) error {
	return s.DeleteEntry(ctx, Entry{SessionID: sessionID, ID: id})
}
func (s *Store) DeleteEntry(ctx context.Context, row Entry) error {
	sessionID, id := row.SessionID, row.ID
	if sessionID == "" || id == "" {
		return fmt.Errorf("missing owning Session or task")
	}
	s.mu.Lock()
	client := s.client
	conn := s.connL
	if s.busy || client == nil || (row.Origin != "" && row.Origin != client.Endpoint.Origin) {
		s.mu.Unlock()
		return fmt.Errorf("not connected or another schedule write is pending")
	}
	s.busy = true
	s.lastAction = ""
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	var out api.ScheduleEditResult
	err := client.Call(ctx, "schedule/edit", map[string]any{"request": scheduleEditRequest(row, "delete", nil)}, &out)
	if err == nil {
		err = resultError(out)
	}
	var failure *ResultError
	alreadyAbsent := false
	if errors.As(err, &failure) && failure.Code == "schedule_not_found" {
		// Already absent is a settled deletion; the catalog still has to confirm it.
		err = nil
		alreadyAbsent = true
		out = json.RawMessage(`{"deleted":true}`)
	}
	if err == nil {
		var result struct {
			Deleted bool `json:"deleted"`
		}
		_ = json.Unmarshal(out, &result)
		if !result.Deleted {
			err = fmt.Errorf("schedule not deleted; refresh its current status")
		}
	}
	s.mu.Lock()
	if s.client != client || !conn.Valid() {
		s.mu.Unlock()
		return fmt.Errorf("Host connection changed; refresh to verify the result")
	}
	s.busy = false
	if err == nil {
		s.lastAction = "Schedule deleted"
	}
	outcome := "failed"
	if err == nil {
		outcome = "deleted"
		if alreadyAbsent {
			outcome = "alreadyAbsent"
		}
	}
	s.publishDeletionLocked(outcome)
	current := s.client == client
	sid := s.sessionID
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	if err == nil && current {
		s.Refresh(ctx, sid)
	}
	return err
}

// mergeCommittedRows returns rows with every copy of row whose rule still
// matches expected replaced by the committed record; rows itself is never
// edited, because a published view may share it. Unchanged input is
// returned as is.
func mergeCommittedRows(rows []Entry, row Entry, expected, committed json.RawMessage) []Entry {
	out := rows
	for i := range rows {
		if rows[i].ID != row.ID || rows[i].SessionID != row.SessionID {
			continue
		}
		currentRule, snapshotErr := RuleSnapshot(rows[i].Raw)
		if snapshotErr != nil || !bytes.Equal(currentRule, expected) || rows[i].UpdatedAt != row.UpdatedAt {
			// A catalog already observed a later rule while this save was
			// in flight. Its newer CAS baseline must remain authoritative.
			continue
		}
		// The committed rule owns its new instant/zone as well as text.
		// Preserve catalog-only ownership and lifecycle metadata.
		var record, metadata map[string]json.RawMessage
		if err := json.Unmarshal(committed, &record); err != nil || record == nil {
			continue
		}
		_ = json.Unmarshal(rows[i].Raw, &metadata)
		for _, key := range []string{"sessionId", "target", "status", "lastDelivery", "executionActive", "deliveryFloorEndsAt"} {
			if len(record[key]) == 0 && len(metadata[key]) != 0 {
				record[key] = metadata[key]
			}
		}
		raw, _ := json.Marshal(record)
		fresh := parseScheduleList([]json.RawMessage{raw})[0]
		fresh.Origin = rows[i].Origin
		if !fresh.Target.known() {
			fresh.SessionID = rows[i].SessionID
		}
		if &out[0] == &rows[0] {
			out = slices.Clone(rows)
		}
		out[i] = fresh
	}
	return out
}

// sameRows reports whether a and b are the same published slice.
func sameRows(a, b []Entry) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}
