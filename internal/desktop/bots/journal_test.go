package bots

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
