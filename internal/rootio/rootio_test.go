package rootio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileAtomicPreservesHardLinkedSentinel(t *testing.T) {
	base := t.TempDir()
	sentinel := filepath.Join(base, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "dir")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(sentinel, filepath.Join(dir, "target.json")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	if err := WriteFileAtomic(root, "target.json", []byte(`{"updated":true}`), 0o600); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "keep-me" {
		t.Fatalf("sentinel modified: %q err=%v", string(got), err)
	}
	if _, _, err := CreateTemp(root, "../escape.", ".tmp", 0o600); err == nil {
		t.Fatal("CreateTemp accepted traversal prefix")
	}
}
