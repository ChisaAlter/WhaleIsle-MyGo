package remote

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
	"whaleisle/internal/dsh"
)

func TestSessionFileReadConflictAndDownload(t *testing.T) {
	writes := 0
	conflict := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if r.Method == "POST" {
			json.NewDecoder(r.Body).Decode(&b)
			if b["sessionId"] != "session-fixture" {
				t.Error("missing explicit session binding")
			}
		} else if r.URL.Query().Get("sessionId") != "session-fixture" {
			t.Error("missing GET binding")
		}
		switch r.URL.Path {
		case "/api/dsh-remote/status":
			json.NewEncoder(w).Encode(map[string]any{"sessionBound": true, "sessionMode": "remote"})
		case "/api/dsh-remote/ls":
			json.NewEncoder(w).Encode(map[string]any{"bound": true, "path": "/work", "items": []any{map[string]any{"path": "/work/a.txt", "name": "a.txt", "type": "file"}}})
		case "/api/dsh-remote/read":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "content": "original", "mtime": 10, "size": 8})
		case "/api/dsh-remote/write":
			writes++
			if b["expectedMtime"] != float64(10) {
				t.Error("mtime not preserved")
			}
			if conflict {
				w.WriteHeader(409)
				w.Write([]byte(`{"error":"mtime conflict"}`))
			} else {
				w.Write([]byte(`{"ok":true,"mtime":11}`))
			}
		case "/api/dsh-remote/fs":
			if b["op"] != "download" {
				t.Error("invented sync operation")
			}
			w.Write([]byte(`{"ok":true,"local":"/mirror/a.txt","bytes":8}`))
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}))
	defer srv.Close()
	s := NewFiles()
	s.Bind(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, "session-fixture", nil)
	wait := func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for s.Snapshot().Value.Busy && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if s.Snapshot().Value.Busy {
			t.Fatal("request did not settle")
		}
	}
	s.Browse("")
	wait()
	s.Open("/work/a.txt")
	wait()
	s.SetDraft("edited")
	s.Save()
	wait()
	v := s.Snapshot().Value
	if writes != 1 || v.Draft != "edited" || !v.Stale || v.Error == nil {
		t.Fatal(v)
	}
	s.Open("/work/a.txt")
	wait()
	if s.Snapshot().Value.Draft != "edited" {
		t.Fatal("reload discarded dirty draft")
	}
	s.Discard()
	s.Reload() // Opening a loaded tab retains its cache; explicit Reload reconciles stale mtime.
	wait()
	conflict = false
	s.SetDraft("saved")
	s.Save()
	wait()
	if s.Snapshot().Value.Dirty() || s.Snapshot().Value.Stale {
		t.Fatal(s.Snapshot().Value)
	}
	s.Download()
	wait()
	if s.Snapshot().Value.Downloaded != "/mirror/a.txt" {
		t.Fatal(s.Snapshot().Value)
	}
	s.SetDraft("keep me")
	s.Bind(nil, "", nil)
	if s.Snapshot().Value.SessionID != "" {
		t.Fatal("leaked prior session")
	}
}

func TestFilesBindEpochRejectsStaleAndAllowsSameOrNewer(t *testing.T) {
	var oldHits, newHits atomic.Int32
	newServer := func(counter *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			switch r.URL.Path {
			case "/api/dsh-remote/status":
				_ = json.NewEncoder(w).Encode(map[string]any{"sessionBound": true, "sessionMode": "remote"})
			case "/api/dsh-remote/ls":
				_ = json.NewEncoder(w).Encode(map[string]any{"bound": true, "path": "/work", "items": []any{}})
			default:
				http.NotFound(w, r)
			}
		}))
	}
	oldSrv := newServer(&oldHits)
	defer oldSrv.Close()
	newSrv := newServer(&newHits)
	defer newSrv.Close()

	oldClient := &dsh.Client{Endpoint: dsh.Endpoint{Origin: oldSrv.URL}}
	newClient := &dsh.Client{Endpoint: dsh.Endpoint{Origin: newSrv.URL}}

	s := NewFiles()
	// Unbinding on a fresh store must still advance bindEpoch so older binds are rejected.
	s.BindEpoch(nil, "", 2, nil)
	s.BindEpoch(oldClient, "session-a", 1, nil)
	if got := s.Snapshot().Value.SessionID; got != "" {
		t.Fatalf("expected stale epoch bind to be ignored, got session %q", got)
	}
	s.Browse("")
	if oldHits.Load() != 0 {
		t.Fatalf("expected no requests to stale client, got %d", oldHits.Load())
	}

	// Same-epoch bind and session switch must succeed.
	s.BindEpoch(oldClient, "session-a", 2, nil)
	if got := s.Snapshot().Value.SessionID; got != "session-a" {
		t.Fatalf("expected session-a at epoch 2, got %q", got)
	}
	s.BindEpoch(oldClient, "session-b", 2, nil)
	if got := s.Snapshot().Value.SessionID; got != "session-b" {
		t.Fatalf("expected same-epoch switch to session-b, got %q", got)
	}

	// Higher-epoch unbind must reject subsequent lower-epoch rebind.
	s.BindEpoch(nil, "", 3, nil)
	if got := s.Snapshot().Value.SessionID; got != "" {
		t.Fatalf("expected unbound session at epoch 3, got %q", got)
	}
	s.BindEpoch(oldClient, "session-b", 2, nil)
	if got := s.Snapshot().Value.SessionID; got != "" {
		t.Fatalf("expected stale rebind after unbind to be ignored, got %q", got)
	}
	s.Browse("")
	if oldHits.Load() != 0 {
		t.Fatalf("expected no requests to old client after stale rebind, got %d", oldHits.Load())
	}

	// Newer-epoch bind with a new client must succeed and route requests to newClient.
	s.BindEpoch(newClient, "session-c", 4, nil)
	if got := s.Snapshot().Value.SessionID; got != "session-c" {
		t.Fatalf("expected session-c at epoch 4, got %q", got)
	}
	s.Browse("")
	deadline := time.Now().Add(time.Second)
	for s.Snapshot().Value.Busy && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.Snapshot().Value.Busy {
		t.Fatal("browse request on new client did not settle")
	}
	if newHits.Load() == 0 {
		t.Fatal("expected browse request to hit new client")
	}
	if oldHits.Load() != 0 {
		t.Fatalf("expected zero requests to old client, got %d", oldHits.Load())
	}
	if got := s.Snapshot().Value.Path; got != "/work" {
		t.Fatalf("expected browsed path /work, got %q", got)
	}
}
