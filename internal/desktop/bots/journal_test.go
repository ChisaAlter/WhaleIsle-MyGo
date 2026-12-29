package bots

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestJournalRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	bot := mustCreateBot(t, s, "Persist")
	sec, err := s.CreateSection("Sec")
	if err != nil {
		t.Fatalf("section: %v", err)
	}
	if err := s.PutRoutine(Routine{ID: "rt", BotID: bot.ID, Name: "poll", Enabled: true}); err != nil {
		t.Fatalf("routine: %v", err)
	}
	if err := s.PutTask(Task{ID: "tk", FromID: bot.ID, ToID: bot.ID, Status: "queued", Task: "x"}); err != nil {
		t.Fatalf("task: %v", err)
	}
	if _, err := s.ObtainTriggerToken(); err != nil {
		t.Fatalf("token: %v", err)
	}
	token := s.CatalogMeta().TriggerToken

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, ok := reopened.Item(bot.ID)
	if !ok || got.Name != "Persist" || got.SessionID != bot.SessionID {
		t.Fatalf("item round trip = %+v", got)
	}
	secs := reopened.Sections()
	if len(secs) != 1 || secs[0].ID != sec.ID {
		t.Fatalf("sections = %+v", secs)
	}
	routines := reopened.Routines()
	if len(routines) != 1 || !routines[0].Enabled {
		t.Fatalf("routines = %+v", routines)
	}
	tasks := reopened.Tasks()
	if len(tasks) != 1 || tasks[0].Status != "queued" {
		t.Fatalf("tasks = %+v", tasks)
	}
	if reopened.CatalogMeta().TriggerToken != token {
		t.Fatal("token must survive")
	}
	if got.Revision != 1 {
		t.Fatalf("revision = %d", got.Revision)
	}
}

func TestJournalCrashSafetyAndCorruption(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	mustCreateBot(t, s, "Safe")
	path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	// Corrupt the journal: reopening must refuse and the original preserved.
	if err := os.WriteFile(path, append(body, []byte("{not json\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "original file preserved") {
		t.Fatalf("corrupt err = %v", err)
	}
	restored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(restored), "{not json\n") {
		t.Fatal("corrupt original must be preserved untouched")
	}
}

func TestJournalUnknownRecordsSurvive(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	mustCreateBot(t, s, "Keeper")
	path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
	// Simulate a newer version's record type with unknown fields.
	future := `{"type":"future.record","newField":{"nested":true},"itemId":"x"}` + "\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(future); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen with unknown record: %v", err)
	}
	// A further write must copy the unknown line verbatim.
	mustCreateBot(t, reopened, "Second")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), future) {
		t.Fatal("unknown record must survive verbatim")
	}
}

func TestJournalExternalModificationRefused(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	mustCreateBot(t, s, "Original")
	path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// An external writer appends a syntactically valid item record.
	foreign, _ := json.Marshal(record{Type: "audit.append", Audit: &AuditEntry{ID: "foreign"}})
	if _, err := f.Write(append(foreign, '\n')); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := s.AppendAudit(AuditEntry{ID: "mine"}); err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Fatalf("external change err = %v", err)
	}
}

func TestVersionIncrementsAndSubscribe(t *testing.T) {
	s := openTest(t)
	base := s.Version()
	ch, cancel := s.Subscribe()
	defer cancel()
	mustCreateBot(t, s, "V")
	if s.Version() != base+1 {
		t.Fatalf("version = %d want %d", s.Version(), base+1)
	}
	select {
	case <-ch:
	default:
		t.Fatal("subscriber must be signalled")
	}
}

func TestJournalAppendWriteFailureTruncateRollback(t *testing.T) {
	t.Run("partial write truncates back to previous size", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		bot := mustCreateBot(t, s, "First")
		path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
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
		if err := s.AppendAudit(AuditEntry{ID: "failed-partial"}); err == nil {
			t.Fatal("expected partial write error")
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
			t.Fatalf("journal not rolled back: before=%d after=%d", len(before), len(after))
		}
		reopened, err := Open(dir)
		if err != nil {
			t.Fatalf("reopen after rollback: %v", err)
		}
		if _, ok := reopened.Item(bot.ID); !ok {
			t.Fatal("first bot missing after rollback")
		}
		// Subsequent commit succeeds.
		if err := s.AppendAudit(AuditEntry{ID: "ok-after-rollback"}); err != nil {
			t.Fatalf("commit after rollback failed: %v", err)
		}
	})

	t.Run("sync failure truncates back to previous size", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		mustCreateBot(t, s, "First")
		path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		s.syncFile = func(f *os.File) error {
			return errors.New("simulated fsync error")
		}
		if err := s.AppendAudit(AuditEntry{ID: "failed-sync"}); err == nil {
			t.Fatal("expected sync error")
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
			t.Fatalf("reopen after sync rollback: %v", err)
		}
		if err := s.AppendAudit(AuditEntry{ID: "ok-after-sync-fail"}); err != nil {
			t.Fatalf("commit after sync rollback failed: %v", err)
		}
	})

	t.Run("first commit failure cleans up newly created file", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.syncFile = func(f *os.File) error {
			return errors.New("simulated initial sync error")
		}
		if err := s.AppendAudit(AuditEntry{ID: "init-fail"}); err == nil {
			t.Fatal("expected initial sync failure")
		}
		s.syncFile = nil

		path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected initial journal file removed, stat err = %v", err)
		}
		if err := s.AppendAudit(AuditEntry{ID: "init-ok"}); err != nil {
			t.Fatalf("subsequent commit failed: %v", err)
		}
	})
}

func TestJournalExternalRenameAndDeleteRefused(t *testing.T) {
	t.Run("external rename replacement refused even with identical size", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		mustCreateBot(t, s, "Orig")
		path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		replacement := filepath.Join(Dir(dir), "replacement.ndjson")
		if err := os.WriteFile(replacement, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, path); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendAudit(AuditEntry{ID: "after-rename"}); err == nil || !strings.Contains(err.Error(), "changed on disk") {
			t.Fatalf("external rename err = %v", err)
		}
	})

	t.Run("external deletion refused", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		mustCreateBot(t, s, "Orig")
		path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendAudit(AuditEntry{ID: "after-delete"}); err == nil || !strings.Contains(err.Error(), "changed on disk") {
			t.Fatalf("external delete err = %v", err)
		}
	})

	t.Run("external creation on absent journal refused", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(Dir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
		if err := os.WriteFile(path, []byte(`{"type":"future.created"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendAudit(AuditEntry{ID: "after-create"}); err == nil || !strings.Contains(err.Error(), "changed on disk") {
			t.Fatalf("external create err = %v", err)
		}
	})
}

func TestCompactionPreservesUnknownRecords(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	bot := mustCreateBot(t, s, "Keeper")
	path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
	future := `{"type":"future.record","newField":{"nested":true},"itemId":"x"}` + "\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(future); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.AppendAudit(AuditEntry{ID: "a1"}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Compact(); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), future) {
		t.Fatal("unknown record dropped by compaction")
	}
	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Item(bot.ID); !ok {
		t.Fatal("bot lost after compaction")
	}
}

func TestVersionLockFreeUnderConcurrentWrites(t *testing.T) {
	s := openTest(t)
	var done atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer done.Store(true)
		for i := 0; i < 40; i++ {
			if err := s.AppendAudit(AuditEntry{ID: "concurrent"}); err != nil {
				t.Errorf("audit %d: %v", i, err)
				return
			}
		}
	}()
	var prev uint64
	for !done.Load() {
		v := s.Version()
		if v < prev {
			t.Fatalf("Version went backwards: %d < %d", v, prev)
		}
		prev = v
		view := s.SettingsView()
		if uint64(view.Revision) < v {
			// SettingsView acquires s.mu so its revision must be >= any previously observed Version().
			t.Fatalf("SettingsView revision %d < observed Version %d", view.Revision, v)
		}
		runtime.Gosched()
	}
	wg.Wait()
	if s.Version() != 40 {
		t.Fatalf("final version = %d want 40", s.Version())
	}
}
