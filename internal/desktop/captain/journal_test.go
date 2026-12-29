package captain

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJournalAppendWriteFailureTruncateRollback(t *testing.T) {
	t.Run("partial write truncates back to previous size", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		first := createItem(t, s, OwnerPrincipal(), Command{Title: strptr("first")})
		path := filepath.Join(dir, "assistant", "captain-items.ndjson")
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		verBefore := s.Version()

		s.writeAppend = func(f *os.File, payload []byte) error {
			half := len(payload) / 2
			if half == 0 {
				half = 1
			}
			_, _ = f.Write(payload[:half])
			return errors.New("simulated short write")
		}
		if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("second")}, OwnerPrincipal()); err == nil {
			t.Fatal("expected write failure")
		}
		s.writeAppend = nil

		if s.Version() != verBefore {
			t.Fatalf("version advanced on failed commit: got %d want %d", s.Version(), verBefore)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("journal not rolled back cleanly: before=%d bytes after=%d bytes", len(before), len(after))
		}
		reopened, err := Open(dir)
		if err != nil {
			t.Fatalf("reopen after rollback failed: %v", err)
		}
		if _, err := reopened.Get(first.UID); err != nil {
			t.Fatalf("first item missing after rollback: %v", err)
		}
		// Subsequent commits on the same Service still succeed.
		second := createItem(t, s, OwnerPrincipal(), Command{Title: strptr("second-ok")})
		if second.Number <= first.Number {
			t.Fatalf("second number = %d want > %d", second.Number, first.Number)
		}
		if len(s.items) != 2 {
			t.Fatalf("items count = %d want 2", len(s.items))
		}
	})

	t.Run("sync failure truncates back to previous size", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		createItem(t, s, OwnerPrincipal(), Command{Title: strptr("first")})
		path := filepath.Join(dir, "assistant", "captain-items.ndjson")
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		s.syncFile = func(f *os.File) error {
			return errors.New("simulated fsync failure")
		}
		if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("sync-fail")}, OwnerPrincipal()); err == nil {
			t.Fatal("expected sync failure")
		}
		s.syncFile = nil

		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("journal not rolled back after sync failure: before=%d after=%d", len(before), len(after))
		}
		if _, err := Open(dir); err != nil {
			t.Fatalf("reopen after sync rollback failed: %v", err)
		}
		// Subsequent commit succeeds.
		createItem(t, s, OwnerPrincipal(), Command{Title: strptr("after-sync-fail")})
	})

	t.Run("first commit failure cleans up newly created file", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.syncFile = func(f *os.File) error {
			return errors.New("simulated initial sync failure")
		}
		if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("init-fail")}, OwnerPrincipal()); err == nil {
			t.Fatal("expected initial sync failure")
		}
		s.syncFile = nil

		path := filepath.Join(dir, "assistant", "captain-items.ndjson")
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected initial journal file to be removed on rollback, stat err = %v", err)
		}
		// Subsequent commit succeeds cleanly.
		createItem(t, s, OwnerPrincipal(), Command{Title: strptr("init-ok")})
	})
}

func TestJournalExternalModificationRefused(t *testing.T) {
	t.Run("external append refused", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		createItem(t, s, OwnerPrincipal(), Command{Title: strptr("orig")})
		path := filepath.Join(dir, "assistant", "captain-items.ndjson")
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		foreign := `{"type":"future.external","note":"foreign"}` + "\n"
		if _, err := f.WriteString(foreign); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("mine")}, OwnerPrincipal())
		if errCode(err) != ErrCodeItemChanged || !strings.Contains(err.Error(), "changed on disk") {
			t.Fatalf("external append err = %v", err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatal("refused write must not alter disk contents")
		}
	})

	t.Run("external rename replacement refused even with identical size", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		createItem(t, s, OwnerPrincipal(), Command{Title: strptr("orig")})
		path := filepath.Join(dir, "assistant", "captain-items.ndjson")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		replacement := filepath.Join(dir, "assistant", "replacement.ndjson")
		if err := os.WriteFile(replacement, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, path); err != nil {
			t.Fatal(err)
		}
		_, err = s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("after-rename")}, OwnerPrincipal())
		if errCode(err) != ErrCodeItemChanged || !strings.Contains(err.Error(), "changed on disk") {
			t.Fatalf("external rename err = %v", err)
		}
	})

	t.Run("external deletion refused", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		createItem(t, s, OwnerPrincipal(), Command{Title: strptr("orig")})
		path := filepath.Join(dir, "assistant", "captain-items.ndjson")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		_, err = s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("after-delete")}, OwnerPrincipal())
		if errCode(err) != ErrCodeItemChanged {
			t.Fatalf("external delete err = %v", err)
		}
	})

	t.Run("external creation on absent journal refused", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		assistantDir := filepath.Join(dir, "assistant")
		if err := os.MkdirAll(assistantDir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(assistantDir, "captain-items.ndjson")
		if err := os.WriteFile(path, []byte(`{"type":"future.created"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err = s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("after-create")}, OwnerPrincipal())
		if errCode(err) != ErrCodeItemChanged {
			t.Fatalf("external create err = %v", err)
		}
	})
}

func TestCaptainCompactionPreservesStateAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{Title: strptr("compact-item"), RequestID: "req-compact"})
	if _, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusWorking)}, BotPrincipal("bot-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID}, owner); err != nil {
		t.Fatal(err)
	}

	// Create two executions and update the first several times to generate duplicates.
	exec1, err := s.SubmitWork(Spec{Title: "goal-1", Prompt: "run goal-1", Cwd: "/tmp/r1", Into: "new-worktree"}, item.UID, "work-req-1", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	exec2, err := s.SubmitWork(Spec{Title: "goal-2", Prompt: "run goal-2", Cwd: "/tmp/r2", Into: "new-worktree"}, item.UID, "work-req-2", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimWork(exec1.DispatchID, "ws-1", "/tmp/r1", "/tmp/wt1"); err != nil || !ok {
		t.Fatalf("claim exec1: ok=%v err=%v", ok, err)
	}
	if _, err := s.ParkWork(exec1.DispatchID, 1, []string{WorkRunning}, "net", "step1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ResumeWork(exec1.DispatchID, 1); err != nil || !ok {
		t.Fatalf("resume exec1: ok=%v err=%v", ok, err)
	}
	if _, err := s.TransitionWork(exec1.DispatchID, 1, WorkRunning, WorkVerifying); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SettleWork(exec1.DispatchID, 1, []string{WorkVerifying}, WorkSucceeded, &Receipt{Passed: true}); err != nil {
		t.Fatal(err)
	}

	// Duplicate worktree.cleanup records for the same dispatchId.
	if err := s.JournalWorktreeCleanup(WorktreeCleanup{DispatchID: exec1.DispatchID, RepoRoot: "/tmp/r1", Path: "/tmp/wt1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCleanupDone(exec1.DispatchID); err != nil {
		t.Fatal(err)
	}

	// Inject unknown fields onto an item.event line and the final execution line,
	// plus an unknown record type at the end.
	path := filepath.Join(dir, "assistant", "captain-items.ndjson")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for i, line := range lines {
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			obj["futureEventField"] = "event-preserved"
		}
		if obj["type"] == "execution" {
			if ex, ok := obj["execution"].(map[string]any); ok && ex["dispatchId"] == exec1.DispatchID && ex["state"] == WorkSucceeded {
				obj["futureExecField"] = "exec-preserved"
			}
		}
		out, _ := json.Marshal(obj)
		lines[i] = string(out)
	}
	unknownLine := `{"type":"future.captain.record","nested":{"ok":true}}`
	lines = append(lines, unknownLine)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	beforeSize := reopened.diskSize
	beforeCount := reopened.recordCount

	if err := reopened.Compact(); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if reopened.diskSize >= beforeSize || reopened.recordCount >= beforeCount {
		t.Fatalf("expected compaction to shrink journal: size %d -> %d, count %d -> %d",
			beforeSize, reopened.diskSize, beforeCount, reopened.recordCount)
	}

	compactedRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	compactedText := string(compactedRaw)
	if !strings.Contains(compactedText, `"futureEventField":"event-preserved"`) {
		t.Fatal("compaction dropped unknown field on item.event")
	}
	if !strings.Contains(compactedText, `"futureExecField":"exec-preserved"`) {
		t.Fatal("compaction dropped unknown field on latest execution")
	}
	if !strings.Contains(compactedText, unknownLine) {
		t.Fatal("compaction dropped unknown record type")
	}

	// Reopen compacted journal and verify full state fidelity.
	after, err := Open(dir)
	if err != nil {
		t.Fatalf("Open after Compact: %v", err)
	}
	gotItem, err := after.Get(item.UID)
	if err != nil || gotItem.Status != StatusDone || gotItem.Title != "compact-item" {
		t.Fatalf("item after compact = %+v, %v", gotItem, err)
	}
	if len(after.events[item.UID]) != 3 {
		t.Fatalf("events after compact = %d want 3", len(after.events[item.UID]))
	}
	if len(after.decisions["bot-a"]) == 0 {
		t.Fatal("decisions lost after compact")
	}
	if len(after.execOrder) != 2 || after.execOrder[0] != exec1.DispatchID || after.execOrder[1] != exec2.DispatchID {
		t.Fatalf("execOrder after compact = %v want [%s %s]", after.execOrder, exec1.DispatchID, exec2.DispatchID)
	}
	if after.executions[exec1.DispatchID].State != WorkSucceeded {
		t.Fatalf("exec1 state = %s want %s", after.executions[exec1.DispatchID].State, WorkSucceeded)
	}
	if !after.cleanups[exec1.DispatchID].Done {
		t.Fatal("cleanup done flag lost after compact")
	}
	// Idempotency receipt still works after compaction.
	dedup, err := after.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("compact-item"), RequestID: "req-compact"}, owner)
	if err != nil || !dedup.Deduplicated {
		t.Fatalf("receipt after compact = %+v, %v", dedup, err)
	}
	// Mutations still append cleanly on the compacted service.
	verBefore := reopened.Version()
	createItem(t, reopened, owner, Command{Title: strptr("post-compact")})
	if reopened.Version() != verBefore+1 {
		t.Fatalf("version after post-compact mutation = %d want %d", reopened.Version(), verBefore+1)
	}
}

func TestCaptainCompactionThresholdAutoTrigger(t *testing.T) {
	origRecords := compactRecordsThreshold
	compactRecordsThreshold = 6
	t.Cleanup(func() {
		compactRecordsThreshold = origRecords
	})

	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	exec1, err := s.SubmitWork(Spec{Title: "auto-compact", Prompt: "run", Cwd: "/tmp/r", Into: "new-worktree"}, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimWork(exec1.DispatchID, "ws-1", "/tmp/r", "/tmp/wt"); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	// Repeatedly park/resume to exceed compactRecordsThreshold = 6.
	for i := 0; i < 3; i++ {
		if _, err := s.ParkWork(exec1.DispatchID, 1, []string{WorkRunning}, "net", "step"); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.ResumeWork(exec1.DispatchID, 1); err != nil || !ok {
			t.Fatalf("resume %d: ok=%v err=%v", i, ok, err)
		}
	}
	// Auto-compaction should have collapsed all duplicate execution records to 1.
	if s.recordCount >= 6 {
		t.Fatalf("expected auto-compaction to shrink recordCount below 6, got %d", s.recordCount)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.executions[exec1.DispatchID].State != WorkRunning {
		t.Fatalf("reopened state = %s want %s", reopened.executions[exec1.DispatchID].State, WorkRunning)
	}
}
