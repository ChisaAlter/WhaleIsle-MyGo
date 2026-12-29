package session

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"whaleisle/internal/dsh"
)

func TestRenderOfficePDF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/api/officeKit/render" {
			// Select may kick off follow/goals/skills; ignore.
			rpcOK(w, body["rpcId"], map[string]any{})
			return
		}
		args := body["payload"].(map[string]any)["args"].(map[string]any)
		location, _ := args["location"].(map[string]any)
		if args["workspaceFileScopeId"] != "sess-1" || location["path"] != `C:\tmp\doc.docx` {
			t.Errorf("wrong Office location: %v", args)
		}
		rpcOK(w, body["rpcId"], map[string]any{
			"missingFonts": []string{},
			"generation":   "g1",
			"offset":       0,
			"data":         nil,
			"eof":          true,
			"absolutePath": `C:\tmp\out.pdf`,
			"version":      "1",
		})
	}))
	defer srv.Close()

	st := New()
	st.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	st.Select("sess-1")
	st.SetWorkspaceCwd(`C:\tmp`)
	abs, err := st.RenderOfficePDF(context.Background(), "doc.docx")
	if err != nil {
		t.Fatal(err)
	}
	if abs != `C:\tmp\out.pdf` {
		t.Fatalf("%q", abs)
	}
}
