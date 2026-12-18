package captain

import (
	"strings"
	"testing"
)

// Decisions-ledger tests: owner-action rows commit atomically with the
// action, settlement rows port verificationDecision, reads scope per bot,
// and rows survive journal replay.

func TestOwnerAnswerAppendsDecisionRow(t *testing.T) {
	s := openTest(t)
	status := StatusNeedsYou
	item := createItem(t, s, BotPrincipal("bot-a"), Command{
		OwnerBotID: "bot-a",
		Status:     &status,
		Ask: &Ask{Questions: []AskQuestion{{
			Prompt:  "which approach?",
			Options: []AskOption{{Label: "alpha"}, {Label: "beta"}},
		}}},
	})
	if rows := s.ListDecisions("bot-a", "", 10); len(rows) != 0 {
		t.Fatalf("no rows before the answer: %+v", rows)
	}
	if _, err := s.Apply(Command{
		Type: CmdComment, UID: item.UID, Text: strptr("go with alpha please"),
	}, OwnerPrincipal()); err != nil {
		t.Fatal(err)
	}
	rows := s.ListDecisions("bot-a", "", 10)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	row := rows[0]
	if row.Actor != "owner" || row.Decision != "answered" || row.Phase != "review" {
		t.Fatalf("row = %+v", row)
	}
	if row.ItemUID != item.UID || row.BotID != "bot-a" {
		t.Fatalf("row scope = %+v", row)
	}
	if !strings.Contains(row.Evidence, "which approach?") {
		t.Fatalf("evidence must carry the question: %q", row.Evidence)
	}
	if !strings.Contains(row.Notes, "go with alpha") {
		t.Fatalf("notes must carry the answer: %q", row.Notes)
	}
}

func TestOwnerAcceptAndCancelRows(t *testing.T) {
	s := openTest(t)
	item := createItem(t, s, OwnerPrincipal(), Command{OwnerBotID: "bot-a"})
	note := "looks good"
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID, Note: &note}, OwnerPrincipal()); err != nil {
		t.Fatal(err)
	}
	other := createItem(t, s, OwnerPrincipal(), Command{OwnerBotID: "bot-a"})
	reason := "no longer needed"
	if _, err := s.Apply(Command{Type: CmdCancel, UID: other.UID, Reason: &reason}, OwnerPrincipal()); err != nil {
		t.Fatal(err)
	}
	rows := s.ListDecisions("bot-a", "", 10)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	// Newest first.
	if rows[0].Decision != "canceled" || rows[1].Decision != "accepted" {
		t.Fatalf("order = %+v", rows)
	}
	if rows[0].Notes != "no longer needed" || rows[1].Notes != "looks good" {
		t.Fatalf("notes = %+v", rows)
	}
	// Item filter.
	filtered := s.ListDecisions("bot-a", item.UID, 10)
	if len(filtered) != 1 || filtered[0].Decision != "accepted" {
		t.Fatalf("filtered = %+v", filtered)
	}
	// Bot writes never mint owner decisions.
	botItem := createItem(t, s, BotPrincipal("bot-a"), Command{OwnerBotID: "bot-a"})
	cancelReason := "bot changed its mind"
	if _, err := s.Apply(Command{Type: CmdCancel, UID: botItem.UID, Reason: &cancelReason}, BotPrincipal("bot-a")); err != nil {
		t.Fatal(err)
	}
	if rows := s.ListDecisions("bot-a", botItem.UID, 10); len(rows) != 0 {
		t.Fatalf("bot cancel must not journal an owner decision: %+v", rows)
	}
}

func TestSettlementDecisionRows(t *testing.T) {
	svc, claimed, item := settleFixture(t)
	receipt := &Receipt{
		Passed: true, ExitCode: 0, VerifyStatus: "passed",
		VerifyTail: "ok 12 tests",
		Worktree:   &WorktreeReceipt{Head: "abc123", Retained: true, Path: "/tmp/wt"},
	}
	if _, err := svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying}, WorkSucceeded, receipt, &ItemOutcome{Comment: "done"}); err != nil {
		t.Fatal(err)
	}
	rows := svc.ListDecisions("bot-a", item.Item.UID, 10)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	row := rows[0]
	if row.Actor != "worker:"+claimed.DispatchID {
		t.Fatalf("actor = %q", row.Actor)
	}
	if row.Phase != "verify" || row.Decision != "verified" {
		t.Fatalf("verify mapping = %+v", row)
	}
	if !strings.Contains(row.Evidence, "exit=0") {
		t.Fatalf("evidence = %q", row.Evidence)
	}
	if !strings.Contains(row.Notes, "candidate=abc123") || !strings.Contains(row.Notes, "worktree=/tmp/wt") {
		t.Fatalf("notes = %q", row.Notes)
	}
	if row.DispatchID != claimed.DispatchID {
		t.Fatalf("dispatch scope = %+v", row)
	}
}

func TestSettlementDecisionWithoutVerify(t *testing.T) {
	svc, claimed, _ := settleFixture(t)
	receipt := &Receipt{Passed: false, ExitCode: 1, Error: "worker_turn_failed"}
	if _, err := svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying}, WorkFailed, receipt, &ItemOutcome{Comment: "failed", NeedsYou: true}); err != nil {
		t.Fatal(err)
	}
	rows := svc.ListDecisions("bot-a", "", 10)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Phase != "execute" || rows[0].Decision != "failed" {
		t.Fatalf("not_requested mapping = %+v", rows[0])
	}
	if !strings.Contains(rows[0].Evidence, "verification=not_requested") {
		t.Fatalf("evidence = %q", rows[0].Evidence)
	}
}

func TestMergeAndDiscardRows(t *testing.T) {
	svc, claimed, item := settleFixture(t)
	receipt := &Receipt{Passed: true, ExitCode: 0, VerifyStatus: "not_requested"}
	if _, err := svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying}, WorkSucceeded, receipt, &ItemOutcome{Comment: "done"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.markWorkMerged(claimed.DispatchID, &MergedInfo{
		CommitOid: "0123456789abcdef", Branch: "captain/x", At: svc.now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	rows := svc.ListDecisions("bot-a", "", 10)
	var mergeRow *Decision
	for i := range rows {
		if rows[i].Decision == "merged" {
			mergeRow = &rows[i]
		}
	}
	if mergeRow == nil {
		t.Fatalf("no merged row: %+v", rows)
	}
	if mergeRow.Actor != "owner" || !strings.Contains(mergeRow.Evidence, "branch=captain/x") {
		t.Fatalf("merge row = %+v", mergeRow)
	}
	if mergeRow.ItemUID != item.Item.UID {
		t.Fatalf("merge row item = %+v", mergeRow)
	}
	if err := svc.markWorkDiscarded(claimed.DispatchID); err != nil {
		t.Fatal(err)
	}
	rows = svc.ListDecisions("bot-a", "", 10)
	if rows[0].Decision != "discarded" || rows[0].Actor != "owner" {
		t.Fatalf("discard row = %+v", rows[0])
	}
	// Idempotent marks never double-journal.
	if err := svc.markWorkDiscarded(claimed.DispatchID); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, row := range svc.ListDecisions("bot-a", "", 100) {
		if row.Decision == "discarded" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("discarded rows = %d", count)
	}
}

func TestDecisionsSurviveReplay(t *testing.T) {
	s := openTest(t)
	item := createItem(t, s, OwnerPrincipal(), Command{OwnerBotID: "bot-a"})
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID, Note: strptr("ok")}, OwnerPrincipal()); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(svcDir(s))
	if err != nil {
		t.Fatal(err)
	}
	rows := reopened.ListDecisions("bot-a", "", 10)
	if len(rows) != 1 || rows[0].Decision != "accepted" {
		t.Fatalf("replayed rows = %+v", rows)
	}
}

func TestDecisionsReadDispatchScoping(t *testing.T) {
	s := openTest(t)
	item := createItem(t, s, OwnerPrincipal(), Command{OwnerBotID: "bot-a"})
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID}, OwnerPrincipal()); err != nil {
		t.Fatal(err)
	}
	out, err := s.DispatchBridged(t.Context(), "decisions/read", BotPrincipal("bot-a"), []byte(`{"limit":5}`))
	if err != nil {
		t.Fatal(err)
	}
	body := out.(map[string]any)
	if body["botId"] != "bot-a" {
		t.Fatalf("scope = %+v", body)
	}
	rows := body["decisions"].([]Decision)
	if len(rows) != 1 || rows[0].Decision != "accepted" {
		t.Fatalf("rows = %+v", rows)
	}
	// Another bot sees nothing.
	out, err = s.DispatchBridged(t.Context(), "decisions/read", BotPrincipal("bot-b"), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if rows := out.(map[string]any)["decisions"].([]Decision); len(rows) != 0 {
		t.Fatalf("cross-bot rows = %+v", rows)
	}
	// Owner principal refused.
	if _, err := s.Dispatch(t.Context(), "decisions/read", []byte(`{}`)); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("owner err = %v", err)
	}
}

func TestDecisionsLimitCap(t *testing.T) {
	s := openTest(t)
	for range 30 {
		item := createItem(t, s, OwnerPrincipal(), Command{OwnerBotID: "bot-a"})
		if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID}, OwnerPrincipal()); err != nil {
			t.Fatal(err)
		}
	}
	if rows := s.ListDecisions("bot-a", "", 0); len(rows) != 20 {
		t.Fatalf("default limit rows = %d", len(rows))
	}
	if rows := s.ListDecisions("bot-a", "", 500); len(rows) != 30 {
		t.Fatalf("rows = %d", len(rows))
	}
}
