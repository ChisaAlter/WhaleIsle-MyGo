package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"whaleisle/internal/dsh"
)

func TestResolveMirrorUsesLocalRoute(t *testing.T) {
	var gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/dsh-remote/resolve-mirror" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{
			"local": r.URL.Query().Get("local"), "remotePath": "/srv/app", "mirrorDir": "/mirror/app",
			"mode": "remote", "resolvedVia": "query", "fallback": false,
		})
	}))
	defer server.Close()
	got, err := ResolveMirror(context.Background(), &dsh.Client{Endpoint: dsh.Endpoint{Origin: server.URL}}, `C:\mirrors\app with space`)
	if err != nil {
		t.Fatal(err)
	}
	if got.RemotePath != "/srv/app" || got.MirrorDir != "/mirror/app" || got.Mode != "remote" || got.Fallback {
		t.Fatalf("resolution = %+v", got)
	}
	if gotQuery == "" {
		t.Fatal("missing query")
	}
	if got.Local != `C:\mirrors\app with space` {
		t.Fatalf("local round-trip = %q", got.Local)
	}
}
