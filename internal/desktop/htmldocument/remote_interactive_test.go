package htmldocument

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type htmlHostFixture struct {
	files map[string]string
	paths []string
}

func (h *htmlHostFixture) Call(ctx context.Context, method string, args any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a := args.(map[string]any)
	if a["workspaceFileScopeId"] != "owner" {
		return fmt.Errorf("wrong source authority")
	}
	location, _ := a["location"].(map[string]string)
	if len(location) != 1 || a["path"] != nil {
		return fmt.Errorf("missing workspace location")
	}
	path := location["path"]
	h.paths = append(h.paths, path)
	value, ok := h.files[path]
	if !ok {
		return fmt.Errorf("missing fixture %s", path)
	}
	result := map[string]any{"absolutePath": "/workspace/" + path, "version": "v1", "bytes": len(value)}
	if method == "workspaceFiles/readBytes" {
		result["data"] = []byte(value)
		result["offset"] = 0
		result["eof"] = true
	} else if method != "workspaceFiles/stat" {
		return fmt.Errorf("unexpected method %s", method)
	}
	raw, _ := json.Marshal(result)
	return json.Unmarshal(raw, out)
}
func TestHostHTMLInteractiveSnapshotSurvivesReadContext(t *testing.T) {
	host := &htmlHostFixture{files: map[string]string{"page.html": `<button onclick="this.textContent='changed'">Run</button><script src="page.js"></script>`, "page.js": "window.originalScript=true"}}
	live := true
	readCtx, cancel := context.WithCancel(context.Background())
	doc, err := OpenRemote(readCtx, host, "owner", "page.html", func() bool { return live })
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	cancel()
	if !doc.CanRunScripts() {
		t.Fatal("Host HTML did not expose interaction")
	}
	// Only the initial document is retained; the interaction gets a fresh scoped
	// resource read context and must never reread editor/file source changes.
	host.files["page.html"] = "changed saved file"
	prepared, _, err := doc.InteractiveSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prepared, "onclick") || !strings.Contains(prepared, base64.StdEncoding.EncodeToString([]byte(host.files["page.js"]))) || strings.Contains(prepared, "changed saved file") {
		t.Fatalf("lost source/scripts: %s", prepared)
	}
	live = false
	if _, _, err = doc.InteractiveSnapshot(context.Background()); err == nil {
		t.Fatal("revoked Host source still usable")
	}
}

func TestRemoteDocumentKeepsAbsoluteHostRootOutsideResourceGraph(t *testing.T) {
	for _, root := range []string{"C:/owned/", "/owned/"} {
		host := &htmlHostFixture{files: map[string]string{
			root + "page.html": `<script src="page.js"></script><script src="../escape.js"></script>`,
			root + "page.js":   "window.originalScript=true",
		}}
		doc, err := OpenRemote(context.Background(), host, "owner", root+"page.html", func() bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(doc.Close)
		prepared, _, err := doc.InteractiveSnapshot(context.Background())
		if err != nil || !strings.Contains(prepared, base64.StdEncoding.EncodeToString([]byte(host.files[root+"page.js"]))) {
			t.Fatalf("failed to load sibling script %q: %s, %v", root, prepared, err)
		}
		for _, path := range host.paths {
			if path != root+"page.html" && path != root+"page.js" {
				t.Fatalf("unexpected dependency read: %q", path)
			}
		}
	}
}
