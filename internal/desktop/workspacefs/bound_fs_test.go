package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBoundWorkspaceFSCreateRenameDelete(t *testing.T) {
	dir := t.TempDir()
	bfs := BindWorkspaceFS(dir, nil)

	if err := bfs.CreateFile("hello.go"); err != nil {
		t.Fatalf("CreateFile root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hello.go")); err != nil {
		t.Fatalf("created file missing: %v", err)
	}
	if err := bfs.CreateFile("hello.go"); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate CreateFile = %v, want ErrAlreadyExists", err)
	}

	if err := bfs.CreateFile("notes/todo.md"); err != nil {
		t.Fatalf("CreateFile nested: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes", "todo.md")); err != nil {
		t.Fatalf("nested file missing: %v", err)
	}

	if err := bfs.CreateDir("pkg/sub"); err != nil {
		t.Fatalf("CreateDir nested: %v", err)
	}
	if st, err := os.Stat(filepath.Join(dir, "pkg", "sub")); err != nil || !st.IsDir() {
		t.Fatalf("created dir missing: %v", err)
	}
	if err := bfs.CreateDir("pkg/sub"); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate CreateDir = %v, want ErrAlreadyExists", err)
	}

	// Rename file within same directory and across directories.
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := bfs.Rename("hello.go", "main.go"); err != nil {
		t.Fatalf("Rename file: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil || string(raw) != "package main\n" {
		t.Fatalf("renamed file content = %q, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hello.go")); !os.IsNotExist(err) {
		t.Fatalf("old file still exists: %v", err)
	}

	// Cross-directory rename conflict must fail without clobbering target.
	if err := bfs.Rename("main.go", "notes/todo.md"); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("conflict Rename = %v, want ErrAlreadyExists", err)
	}
	if err := bfs.Rename("main.go", "pkg/sub/main.go"); err != nil {
		t.Fatalf("cross-dir Rename: %v", err)
	}

	// Rename directory into itself must fail.
	if err := bfs.Rename("pkg", "pkg/nested"); !errors.Is(err, ErrRenameIntoSelf) {
		t.Fatalf("self Rename = %v, want ErrRenameIntoSelf", err)
	}

	// Rename directory and verify nested file moved.
	if err := bfs.Rename("pkg", "packages"); err != nil {
		t.Fatalf("Rename dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "packages", "sub", "main.go")); err != nil {
		t.Fatalf("renamed dir child missing: %v", err)
	}

	// Delete file.
	if err := bfs.Delete("notes/todo.md"); err != nil {
		t.Fatalf("Delete file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes", "todo.md")); !os.IsNotExist(err) {
		t.Fatalf("deleted file still exists: %v", err)
	}

	// Delete non-empty directory recursively.
	if err := bfs.Delete("packages"); err != nil {
		t.Fatalf("Delete non-empty dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "packages")); !os.IsNotExist(err) {
		t.Fatalf("deleted dir still exists: %v", err)
	}
}

func TestBoundWorkspaceFSSecurityBoundaries(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("git"), 0o600); err != nil {
		t.Fatal(err)
	}

	bfs := BindWorkspaceFS(dir, nil)

	// Invalid paths and root targets.
	invalidPaths := []string{"../escape.txt", "a/../b.txt", "/abs.txt", `a\b.txt`, "bad\x00.txt", "trail.", "trail ", "a//b.txt", "C:drive.txt"}
	for _, p := range invalidPaths {
		if err := bfs.CreateFile(p); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("CreateFile(%q) = %v, want ErrInvalidPath", p, err)
		}
		if err := bfs.CreateDir(p); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("CreateDir(%q) = %v, want ErrInvalidPath", p, err)
		}
	}
	for _, rootTarget := range []string{"", "."} {
		if err := bfs.Delete(rootTarget); !errors.Is(err, ErrRootTarget) {
			t.Errorf("Delete(%q) = %v, want ErrRootTarget", rootTarget, err)
		}
		if err := bfs.Rename(rootTarget, "other"); !errors.Is(err, ErrRootTarget) {
			t.Errorf("Rename(%q, other) = %v, want ErrRootTarget", rootTarget, err)
		}
	}

	// .git protection.
	for _, gitPath := range []string{".git", ".GIT", ".git/config", "sub/.git/hooks"} {
		if err := bfs.CreateFile(gitPath); !errors.Is(err, ErrGitMetadata) {
			t.Errorf("CreateFile(%q) = %v, want ErrGitMetadata", gitPath, err)
		}
		if err := bfs.Delete(gitPath); !errors.Is(err, ErrGitMetadata) {
			t.Errorf("Delete(%q) = %v, want ErrGitMetadata", gitPath, err)
		}
	}

	// Symlink escape protection (skip only if symlink creation is unsupported on host OS).
	linkDir := filepath.Join(dir, "escape-link")
	if err := os.Symlink(outside, linkDir); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatalf("symlink setup failed: %v", err)
		}
	} else {
		if err := bfs.CreateFile("escape-link/pwn.txt"); !errors.Is(err, ErrSymlinkEscape) {
			t.Errorf("CreateFile through symlink = %v, want ErrSymlinkEscape", err)
		}
		if err := bfs.CreateDir("escape-link/pwn-dir"); !errors.Is(err, ErrSymlinkEscape) {
			t.Errorf("CreateDir through symlink = %v, want ErrSymlinkEscape", err)
		}
		if err := bfs.Delete("escape-link/secret.txt"); !errors.Is(err, ErrSymlinkEscape) {
			t.Errorf("Delete through symlink = %v, want ErrSymlinkEscape", err)
		}
		if _, err := os.Stat(outsideFile); err != nil {
			t.Fatalf("outside file was modified: %v", err)
		}
	}
}

func TestBoundWorkspaceFSRejectsStaleRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ws")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bfs := BindWorkspaceFS(dir, nil)
	if err := os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := bfs.CreateFile("a.txt"); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("CreateFile on replaced root = %v, want ErrRootChanged", err)
	}
	if err := bfs.CreateDir("sub"); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("CreateDir on replaced root = %v, want ErrRootChanged", err)
	}
}
