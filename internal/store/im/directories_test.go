package im

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"whaleisle/internal/dsh"
)

func TestStartDirectoryBrowse(t *testing.T) {
	writeOK := func(w http.ResponseWriter, rpcID string, val any) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  rpcID,
			"result": map[string]any{"ok": true, "value": val},
		})
	}
	writeErr := func(w http.ResponseWriter, rpcID, msg string) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  rpcID,
			"result": map[string]any{"ok": false, "error": map[string]any{"message": msg}},
		})
	}

	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RPCID   string `json:"rpcId"`
			Payload struct {
				Args map[string]any `json:"args"`
			} `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/api/directoryPicker/list":
			switch mode {
			case "normal":
				writeOK(w, body.RPCID, map[string]any{"path": "/workspace/alpha"})
			case "empty":
				writeOK(w, body.RPCID, map[string]any{})
			case "unavailable":
				writeErr(w, body.RPCID, "directory-picker-unavailable")
			case "unreadable":
				if body.Payload.Args["path"] != nil && body.Payload.Args["path"] != "" {
					writeErr(w, body.RPCID, "directory-unreadable")
				} else {
					writeOK(w, body.RPCID, map[string]any{"path": "/workspace/root"})
				}
			}
		case "/api/directoryPicker/pick":
			writeOK(w, body.RPCID, "  /picked/path  ")
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	s := New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)

	run := func(m, path string) DirectoryBrowseResult {
		t.Helper()
		mode = m
		ch := make(chan DirectoryBrowseResult, 1)
		s.StartDirectoryBrowse(path, func(res DirectoryBrowseResult) { ch <- res })
		select {
		case res := <-ch:
			return res
		case <-time.After(3 * time.Second):
			t.Fatalf("mode %q timed out", m)
			return DirectoryBrowseResult{}
		}
	}

	if res := run("normal", "/workspace"); res.Err != nil || res.Listing == nil || res.Listing.Path != "/workspace/alpha" {
		t.Fatalf("normal browse: %+v", res)
	}
	if res := run("empty", "/workspace"); res.Err != nil || res.Listing != nil || res.Picked != "" {
		t.Fatalf("empty browse must yield nil listing: %+v", res)
	}
	if res := run("unavailable", "/workspace"); res.Err != nil || res.Picked != "/picked/path" || res.Listing != nil {
		t.Fatalf("unavailable fallback: %+v", res)
	}
	if res := run("unreadable", "/workspace/broken"); res.Err != nil || res.Listing == nil || res.Listing.Path != "/workspace/root" {
		t.Fatalf("unreadable root fallback: %+v", res)
	}
}
