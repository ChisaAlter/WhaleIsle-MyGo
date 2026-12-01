package wallpapers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListFilesFiltersImagesAndSkipsMissing(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.png", "b.JPG", "note.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.png"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := ListFiles(dir, dir, filepath.Join(t.TempDir(), "missing"))
	if len(got) != 2 {
		t.Fatalf("got %d files (%v), want 2", len(got), got)
	}
}
