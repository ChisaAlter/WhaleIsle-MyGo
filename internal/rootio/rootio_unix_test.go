//go:build !windows

package rootio

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestOpenVerifiedLeafRejectsFIFOImmediately(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	start := time.Now()
	if f, err := OpenVerifiedRegularLeaf(root, "pipe.fifo", os.O_RDONLY, 0); err == nil {
		_ = f.Close()
		t.Fatal("OpenVerifiedRegularLeaf opened FIFO")
	}
	if f, err := OpenVerifiedExclusiveRegularLeaf(root, "pipe.fifo", os.O_RDONLY, 0); err == nil {
		_ = f.Close()
		t.Fatal("OpenVerifiedExclusiveRegularLeaf opened FIFO")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("FIFO rejection took %v, want non-blocking failure", elapsed)
	}
}
