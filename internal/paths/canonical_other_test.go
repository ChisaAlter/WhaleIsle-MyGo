//go:build !windows

package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCanonicalPathsAndSymlinkRejection(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real-app")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link-app")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	got, err := CanonicalUnlinkedDir(realDir)
	if err != nil || got != CanonicalLongPath(realDir) {
		t.Fatalf("CanonicalUnlinkedDir(realDir) = (%q, %v)", got, err)
	}
	if _, err := CanonicalUnlinkedDir(linkDir); err == nil {
		t.Fatal("CanonicalUnlinkedDir accepted symlink")
	}
	if _, err := CanonicalUnlinkedDir("relative/path"); err == nil {
		t.Fatal("CanonicalUnlinkedDir accepted relative path")
	}
	if !IsWithinDir(realDir, realDir) || IsStrictlyWithinDir(realDir, realDir) {
		t.Fatal("unexpected within-dir self check result")
	}
	if !IsStrictlyWithinDir(realDir, filepath.Join(realDir, "child.txt")) {
		t.Fatal("expected child inside realDir to match strictly within")
	}
	if IsWithinDir(realDir, filepath.Join(base, "other")) {
		t.Fatal("sibling reported inside realDir")
	}
}
