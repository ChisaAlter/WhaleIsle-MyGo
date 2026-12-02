package sidebar

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestArchiveUndoRowDispatch(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale("zh")
	var restores atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		v := map[string]any{}
		switch {
		case strings.HasSuffix(r.URL.Path, "/workspace/archiveSession"):
			v["archivedSessionIds"] = []string{"a", "session-6457deadbeef"}
		case strings.HasSuffix(r.URL.Path, "/workspace/unarchiveSession"):
			restores.Add(1)
			v["archivedSessionIds"] = []string{}
		case strings.HasSuffix(r.URL.Path, "/session/list"):
			v["items"] = []any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": b["rpcId"], "result": map[string]any{"ok": true, "value": v}})
	}))
	defer srv.Close()
	s := session.New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	s.ArchiveSession(context.Background(), "a")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && s.Snapshot().LastAction != "session archived" {
		time.Sleep(time.Millisecond)
	}
	if s.Snapshot().LastAction != "session archived" {
		t.Fatal("archive did not finish")
	}
	tt := ui.NewTester(func(c *ui.Context) {
		archiveUndoRow(c, Model{ArchiveUndo: s.ArchiveUndoNotice(), OnUndoArchive: s.UndoArchive})
	}, 600, 400)
	if !tt.HasText("Session archived") {
		t.Fatal("archive undo row missing")
	}
	if err := tt.Click("Undo archive"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for restores.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if restores.Load() != 1 {
		t.Fatal("undo button did not call real restore")
	}

	// Untiled/UUID session archive omits raw session-<uuid> from notice & UI.
	s.ArchiveSession(context.Background(), "session-6457deadbeef")
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && (s.ArchiveUndoNotice() == nil || s.ArchiveUndoNotice().SessionID != "session-6457deadbeef") {
		time.Sleep(time.Millisecond)
	}
	notice := s.ArchiveUndoNotice()
	if notice == nil || notice.Title != "" {
		t.Fatalf("archive notice leaked raw ID as title: %+v", notice)
	}
	tt = ui.NewTester(func(c *ui.Context) {
		archiveUndoRow(c, Model{ArchiveUndo: notice, OnUndoArchive: s.UndoArchive})
	}, 600, 120)
	if tt.HasText("session-6457deadbeef") {
		t.Fatalf("archive undo row showed raw session ID: %v", tt.Texts())
	}

	ttWhale := ui.NewTester(func(c *ui.Context) {
		archiveUndoRow(c, Model{ArchiveUndo: &session.ArchiveUndoNotice{SessionID: "session-whale-1234", Title: "session-whale-1234", Expires: time.Now().Add(time.Minute)}})
	}, 600, 120)
	if ttWhale.HasText("session-whale-1234") || !ttWhale.HasText("Whale assistant") {
		t.Fatalf("whale archive undo did not normalize title: %v", ttWhale.Texts())
	}
}
