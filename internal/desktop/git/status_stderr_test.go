package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRepositoryStatusKeepsStderrOutOfPorcelain(t *testing.T) {
	dir := initTempRepo(t)
	// Git's built-in trace writes a diagnostic on stderr for every command.
	t.Setenv("GIT_TRACE", "1")
	status, err := ReadRepositoryStatus(context.Background(), dir)
	if err != nil || !status.IsRepo || status.Dirty {
		t.Fatalf("clean repository with stderr: %+v, %v", status, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	status, err = ReadRepositoryStatus(context.Background(), dir)
	if err != nil || !status.Dirty {
		t.Fatalf("dirty repository with stderr: %+v, %v", status, err)
	}
}
