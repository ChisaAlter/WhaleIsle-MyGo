package main

import (
	"encoding/json"
	"testing"

	"whaleisle/internal/recovery"
	"whaleisle/internal/store/session"
)

func TestSubmissionCheckpointKeepsNewerDraftAndTerminalIdentity(t *testing.T) {
	state := recovery.State{Drafts: map[string]json.RawMessage{"a": json.RawMessage(`{"Text":"before","SendSequence":0}`)}}
	record := session.SubmissionRecord{RequestID: "r1", SessionID: "a", DraftKey: "a", DraftSequence: 1,
		Phase: "prepared", DraftSnapshot: json.RawMessage(`{"Text":"","SendSequence":1,"Sends":[{"RequestID":"r1"}]}`)}
	if err := applySubmissionRecord(&state, "profile", record); err != nil {
		t.Fatal(err)
	}
	record.Phase, record.DraftSnapshot = "confirmed", nil
	if err := applySubmissionRecord(&state, "profile", record); err != nil {
		t.Fatal(err)
	}
	applyResumeOwned(&state, recovery.State{Drafts: map[string]json.RawMessage{"a": json.RawMessage(`{"Text":"before","SendSequence":0}`)}})
	var saved session.SubmissionRecovery
	if err := json.Unmarshal(state.Submissions, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Records["r1"].Phase != "confirmed" || string(state.Drafts["a"]) != `{"Text":"","SendSequence":1,"Sends":[{"RequestID":"r1"}]}` {
		t.Fatal("stale queued checkpoint resurrected sent text or removed terminal identity")
	}
	applyResumeOwned(&state, recovery.State{Drafts: map[string]json.RawMessage{"a": json.RawMessage(`{"Text":"newer","SendSequence":1}`)}})
	saved = session.SubmissionRecovery{}
	if err := json.Unmarshal(state.Submissions, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Records) != 0 || string(state.Drafts["a"]) != `{"Text":"newer","SendSequence":1}` {
		t.Fatal("settled checkpoint failed to retire tombstone and preserve newer input")
	}
}

func TestSubmissionCheckpointDoesNotRollBackFasterNextSend(t *testing.T) {
	state := recovery.State{}
	newer := json.RawMessage(`{"Text":"typed after two sends","SendSequence":2}`)
	applyResumeOwned(&state, recovery.State{Drafts: map[string]json.RawMessage{"a": newer}})
	for _, seq := range []uint64{2, 1} {
		record := session.SubmissionRecord{RequestID: string(rune('a' + seq)), SessionID: "a", DraftKey: "a", DraftSequence: seq,
			Phase: "prepared", DraftSnapshot: json.RawMessage(`{"Text":"older capture","SendSequence":1}`)}
		if err := applySubmissionRecord(&state, "profile", record); err != nil {
			t.Fatal(err)
		}
	}
	var saved session.SubmissionRecovery
	if err := json.Unmarshal(state.Submissions, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Records) != 2 || string(state.Drafts["a"]) != string(newer) {
		t.Fatal("out-of-order stage write lost a request or replaced a newer draft")
	}
}

func TestSubmissionCheckpointRetiresMigratedScratchWhenEmptyKeyReoccupied(t *testing.T) {
	state := recovery.State{Drafts: map[string]json.RawMessage{"": json.RawMessage(`{"Text":"first scratch","SendSequence":0}`)}}
	record := session.SubmissionRecord{RequestID: "r1", SessionID: "s1", DraftKey: "", DraftSequence: 1,
		Phase: "prepared", DraftSnapshot: json.RawMessage(`{"Text":"","SendSequence":1,"Sends":[{"RequestID":"r1"}]}`)}
	if err := applySubmissionRecord(&state, "profile", record); err != nil {
		t.Fatal(err)
	}
	record.Phase, record.DraftSnapshot = "confirmed", nil
	if err := applySubmissionRecord(&state, "profile", record); err != nil {
		t.Fatal(err)
	}

	// A stale pre-send checkpoint captured before the scratch send migrated
	// has no migrated session draft and must still be blocked.
	applyResumeOwned(&state, recovery.State{Drafts: map[string]json.RawMessage{
		"": json.RawMessage(`{"Text":"first scratch","SendSequence":0}`),
	}})
	var saved session.SubmissionRecovery
	if err := json.Unmarshal(state.Submissions, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Records["r1"].Phase != "confirmed" || string(state.Drafts[""]) != `{"Text":"","SendSequence":1,"Sends":[{"RequestID":"r1"}]}` {
		t.Fatal("stale pre-send scratch checkpoint resurrected sent text or removed terminal identity")
	}

	// After the confirmed scratch draft migrates to s1, a fresh scratch draft
	// with SendSequence 0 reoccupying "" must be preserved and r1 retired.
	freshScratch := json.RawMessage(`{"Text":"second scratch","SendSequence":0}`)
	migrated := json.RawMessage(`{"Text":"","SendSequence":1}`)
	applyResumeOwned(&state, recovery.State{Drafts: map[string]json.RawMessage{
		"":   freshScratch,
		"s1": migrated,
	}})
	saved = session.SubmissionRecovery{}
	if err := json.Unmarshal(state.Submissions, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Records) != 0 || string(state.Drafts[""]) != string(freshScratch) || string(state.Drafts["s1"]) != string(migrated) {
		t.Fatalf("migrated scratch retirement failed: records=%d scratch=%s migrated=%s", len(saved.Records), state.Drafts[""], state.Drafts["s1"])
	}
}

func TestSubmissionCheckpointRetiresHigherSequenceMigratedScratchDuringSecondScratchSend(t *testing.T) {
	state := recovery.State{}
	failedFirst := session.SubmissionRecord{RequestID: "r1", SessionID: "s1", DraftKey: "", DraftSequence: 1,
		Phase: "failed", DraftSnapshot: json.RawMessage(`{"Text":"retry me","SendSequence":1}`)}
	if err := applySubmissionRecord(&state, "profile", failedFirst); err != nil {
		t.Fatal(err)
	}
	retriedFirst := session.SubmissionRecord{RequestID: "r2", SessionID: "s1", DraftKey: "", DraftSequence: 2,
		Phase: "prepared", DraftSnapshot: json.RawMessage(`{"Text":"","SendSequence":2,"Sends":[{"RequestID":"r2"}]}`)}
	if err := applySubmissionRecord(&state, "profile", retriedFirst); err != nil {
		t.Fatal(err)
	}
	retriedFirst.Phase, retriedFirst.DraftSnapshot = "confirmed", nil
	if err := applySubmissionRecord(&state, "profile", retriedFirst); err != nil {
		t.Fatal(err)
	}

	// Within the debounce window, a brand-new scratch composer starts a second
	// send (SendSequence 1 < migrated s1 SendSequence 2).
	secondSend := session.SubmissionRecord{RequestID: "r3", SessionID: "s2", DraftKey: "", DraftSequence: 1,
		Phase: "prepared", DraftSnapshot: json.RawMessage(`{"Text":"","SendSequence":1,"Sends":[{"RequestID":"r3"}]}`)}
	if err := applySubmissionRecord(&state, "profile", secondSend); err != nil {
		t.Fatal(err)
	}

	nextScratch := json.RawMessage(`{"Text":"typing after second send","SendSequence":1,"Sends":[{"RequestID":"r3"}]}`)
	migrated := json.RawMessage(`{"Text":"","SendSequence":2}`)
	applyResumeOwned(&state, recovery.State{Drafts: map[string]json.RawMessage{
		"":   nextScratch,
		"s1": migrated,
	}})

	var saved session.SubmissionRecovery
	if err := json.Unmarshal(state.Submissions, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Records) != 1 || saved.Records["r3"].Phase != "prepared" {
		t.Fatalf("expected only active r3 to remain, got records=%+v", saved.Records)
	}
	if string(state.Drafts[""]) != string(nextScratch) || string(state.Drafts["s1"]) != string(migrated) {
		t.Fatalf("expected second scratch draft and migrated draft to be preserved, got scratch=%s migrated=%s", state.Drafts[""], state.Drafts["s1"])
	}
}

func TestApplySubmissionRecordFailsClosedOnCorruptDraftEntry(t *testing.T) {
	corrupt := json.RawMessage(`"not-an-object"`)
	state := recovery.State{
		Drafts: map[string]json.RawMessage{"a": append(json.RawMessage(nil), corrupt...)},
	}
	record := session.SubmissionRecord{
		RequestID:     "r1",
		SessionID:     "a",
		DraftKey:      "a",
		DraftSequence: 1,
		Phase:         "prepared",
		DraftSnapshot: json.RawMessage(`{"Text":"replacement","SendSequence":1}`),
	}
	if err := applySubmissionRecord(&state, "profile", record); err == nil {
		t.Fatal("expected error when existing draft entry fails JSON unmarshal")
	}
	if string(state.Drafts["a"]) != string(corrupt) {
		t.Fatalf("corrupt draft entry was overwritten: got %s, want %s", state.Drafts["a"], corrupt)
	}
	if len(state.Submissions) != 0 {
		t.Fatalf("expected submissions to remain unchanged on failure, got %s", state.Submissions)
	}
}
