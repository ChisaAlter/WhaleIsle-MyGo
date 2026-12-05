package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"whaleisle/internal/dsh"
)

func TestFetchAttachment(t *testing.T) {
	dir := t.TempDir()
	SetAttachmentCacheDir(dir)
	t.Cleanup(func() { SetAttachmentCacheDir("") })
	raw := []byte{0x89, 0x50, 0x4e, 0x47}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasSuffix(r.URL.Path, "/session/attachment") {
			rpcOK(w, body["rpcId"], map[string]any{
				"attachment": map[string]any{
					"attachmentId": "a1",
					"mediaType":    "image/png",
					"bytes":        float64(len(raw)),
					"width":        1.0,
					"height":       1.0,
				},
				"data": base64.StdEncoding.EncodeToString(raw),
			})
			return
		}
		rpcOK(w, body["rpcId"], map[string]any{})
	}))
	defer srv.Close()

	st := New()
	st.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	st.Select("s1")
	read := st.CaptureAttachmentRead(st.PlanHistoryBinding(), "s1")
	path, err := st.FetchAttachment(context.Background(), "a1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(raw) {
		t.Fatalf("bytes=%v", got)
	}
	if filepath.Ext(path) != ".png" {
		t.Fatalf("ext=%s", path)
	}
	if read.Cached("a1") != path {
		t.Fatal("cache miss")
	}
	if CachedAttachmentPath("a1") != "" {
		t.Fatal("session attachment escaped its owner namespace")
	}
}

func TestIsolatedDesktopAttachmentCacheFailsClosedWithoutBoundRoot(t *testing.T) {
	fakeTemp := t.TempDir()
	t.Setenv("TMP", fakeTemp)
	t.Setenv("TEMP", fakeTemp)
	t.Setenv("TMPDIR", fakeTemp)
	t.Setenv("WHALEISLE_ISOLATED", "1")
	SetAttachmentCacheRoot("", nil)
	t.Cleanup(func() { SetAttachmentCacheRoot("", nil) })

	markerName := "isolated-failclosed-test-marker.bin"
	fallbackCandidate := filepath.Join(os.TempDir(), "whaleisle-attachments", markerName)

	if gotPath, err := writeAttachmentBlob(markerName, []byte("secret-blob"), 0o600); !errors.Is(err, ErrIsolatedAttachmentCacheUnavailable) || gotPath != "" {
		t.Fatalf("writeAttachmentBlob without bound root = (%q, %v), want ErrIsolatedAttachmentCacheUnavailable", gotPath, err)
	}
	if _, statErr := os.Lstat(fallbackCandidate); !os.IsNotExist(statErr) {
		t.Fatalf("fallback temp attachment file created on isolated failure: %v", statErr)
	}

	// Setting an unrooted dir in isolated mode must still fail closed.
	SetAttachmentCacheDir(t.TempDir())
	if _, err := writeAttachmentBlob(markerName, []byte("secret-blob"), 0o600); !errors.Is(err, ErrIsolatedAttachmentCacheUnavailable) {
		t.Fatalf("writeAttachmentBlob with nil root in isolated mode = %v, want ErrIsolatedAttachmentCacheUnavailable", err)
	}

	attDir := t.TempDir()
	attRoot, err := os.OpenRoot(attDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = attRoot.Close() })
	SetAttachmentCacheRoot(attDir, attRoot)

	writtenPath, err := writeAttachmentBlob(markerName, []byte("isolated-blob"), 0o600)
	if err != nil {
		t.Fatalf("writeAttachmentBlob with bound root: %v", err)
	}
	if got, err := os.ReadFile(writtenPath); err != nil || string(got) != "isolated-blob" {
		t.Fatalf("bound attachment bytes = %q, err=%v", string(got), err)
	}
}
