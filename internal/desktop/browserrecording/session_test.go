package browserrecording

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRegularFileExistsAndStartExportExtension(t *testing.T) {
	dir := t.TempDir()
	if RegularFileExists(dir) {
		t.Fatal("directory reported as regular file")
	}
	f := filepath.Join(dir, "clip.webm")
	if RegularFileExists(f) {
		t.Fatal("missing file reported as existing")
	}
	if err := os.WriteFile(f, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if !RegularFileExists(f) {
		t.Fatal("regular file not detected")
	}

	gotPath := make(chan string, 1)
	StartExport(
		context.Background(),
		Artifact{MIME: "video/webm", Data: make([]byte, 64)},
		func() (string, error) { return filepath.Join(dir, "picked"), nil },
		func(path string, err error, reply func(string, bool)) {
			if err != nil {
				t.Errorf("unexpected pick err: %v", err)
			}
			gotPath <- path
			reply("", false)
		},
		func(string, error) {
			t.Error("onDone called after declined confirmation")
		},
	)
	select {
	case p := <-gotPath:
		if filepath.Ext(p) != ".webm" {
			t.Fatalf("picked path = %q, want .webm suffix", p)
		}
	case <-time.After(time.Second):
		t.Fatal("StartExport confirmation timed out")
	}
}
