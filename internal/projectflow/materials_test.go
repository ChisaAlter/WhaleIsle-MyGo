package projectflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectMaterialEditing(t *testing.T) {
	fail := false
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Method, RPCID string
			Payload       map[string]any
		}
		json.NewDecoder(r.Body).Decode(&q)
		if r.URL.Path != "/dsh-project/"+q.Method || q.Payload["projectId"] != "p" {
			t.Error("wrong route or project")
		}
		path := q.Payload["path"].(string)
		text := "existing"
		if q.Method == "store/write" {
			writes++
			text = q.Payload["text"].(string)
		} else if q.Method != "store/read" {
			t.Error("invented RPC")
		}
		if fail {
			json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": false, "error": map[string]any{"message": "archived"}}})
			return
		}
		v := map[string]any{"path": path, "text": text}
		if path == "notes.md" {
			v["text"] = "generated" + NotesMarker + text
			v["generatedText"] = "generated"
			v["userText"] = text
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": v}})
	}))
	defer srv.Close()
	c := Client{Origin: srv.URL}
	ctx := context.Background()
	drafts := map[string]*MaterialDraft{}
	for _, path := range []string{"notes.md", "preferences.md", "charter.md", "research-hosts.txt"} {
		d := &MaterialDraft{ProjectID: "p", Path: path}
		drafts[path] = d
		m, e := c.ReadMaterial(ctx, "p", path)
		d.Apply(m, e)
		if e != nil || d.Draft != "existing" {
			t.Fatal(d, e)
		}
		d.Draft = "user edit"
		fail = true
		m, e = c.WriteMaterial(ctx, "p", path, d.Draft)
		d.Apply(m, e)
		if e == nil || d.Draft != "user edit" || !d.Dirty() {
			t.Fatal("failed save lost draft")
		}
		fail = false
		m, e = c.WriteMaterial(ctx, "p", path, d.Draft)
		d.Apply(m, e)
		if e != nil || d.Dirty() {
			t.Fatal(d, e)
		}
	}
	before := writes
	if _, e := c.WriteMaterial(ctx, "p", "notes.md", NotesMarker); e == nil || writes != before {
		t.Fatal("generated notes writable")
	}
	if drafts["notes.md"] == drafts["preferences.md"] {
		t.Fatal("draft identities collided")
	}
	if _, e := c.WriteMaterial(ctx, "p", "charter.md", strings.Repeat("界", 5334)); e == nil || writes != before {
		t.Fatal("oversized UTF-8 charter reached Host")
	}
	if _, e := c.WriteMaterial(ctx, "p", "charter.md", strings.Repeat("a", 16000)); e != nil || writes != before+1 {
		t.Fatal("exact charter limit rejected", e)
	}
}

func TestIsMaterialPathAndErrorMessage(t *testing.T) {
	for _, valid := range []string{"notes.md", "preferences.md", "charter.md", "research-hosts.txt"} {
		if !IsMaterialPath(valid) {
			t.Fatalf("expected %q to be a valid material path", valid)
		}
	}
	for _, invalid := range []string{"", "decisions.md", "../notes.md", "research-hosts.md"} {
		if IsMaterialPath(invalid) {
			t.Fatalf("expected %q to be rejected", invalid)
		}
	}
	c := Client{Origin: "http://127.0.0.1:0"}
	_, err := c.ReadMaterial(context.Background(), "p", "unknown.txt")
	if err == nil || !strings.Contains(err.Error(), "research-hosts.txt") {
		t.Fatalf("expected error mentioning research-hosts.txt, got %v", err)
	}
}
