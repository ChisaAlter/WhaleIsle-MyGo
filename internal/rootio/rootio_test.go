package rootio

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestOpenVerifiedExclusiveRegularLeafAndSetOpenFileTimes(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside.json")
	if err := os.WriteFile(outside, []byte("secret-outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "isolated")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(dir, "linked.json")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	if f, err := OpenVerifiedExclusiveRegularLeaf(root, "linked.json", os.O_RDONLY, 0); !errors.Is(err, ErrMultipleHardLinks) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("OpenVerifiedExclusiveRegularLeaf read on hard link = %v, want ErrMultipleHardLinks", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "single.png"), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(dir, "single.png"), past, past); err != nil {
		t.Fatal(err)
	}
	f, err := OpenVerifiedExclusiveRegularLeaf(root, "single.png", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("OpenVerifiedExclusiveRegularLeaf single file: %v", err)
	}
	newer := time.Now().Truncate(time.Second)
	if err := SetOpenFileTimes(f, newer, newer); err != nil {
		_ = f.Close()
		t.Fatalf("SetOpenFileTimes: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := root.Lstat("single.png")
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().After(past) {
		t.Fatalf("ModTime not updated: got %v want > %v", st.ModTime(), past)
	}
}
