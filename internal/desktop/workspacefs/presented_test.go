package workspacefs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsRegularFile(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(sub, "note.txt")
	if err := os.WriteFile(filePath, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsRegularFile(root, filepath.Join("sub", "note.txt")) {
		t.Fatal("expected relative regular file to be detected")
	}
	if !IsRegularFile(root, filePath) {
		t.Fatal("expected absolute regular file to be detected")
	}
	if IsRegularFile(root, "sub") {
		t.Fatal("directory must not count as regular file")
	}
	if IsRegularFile(root, filepath.Join("sub", "missing.txt")) {
		t.Fatal("missing path must not count as regular file")
	}
}
