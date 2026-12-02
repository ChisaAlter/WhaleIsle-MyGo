package terminalruntime

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateWorkspaceDir(t *testing.T) {
	if err := ValidateWorkspaceDir(""); err == nil || err.Error() != "no workspace directory" {
		t.Fatalf("empty root: got %v", err)
	}
	dir := t.TempDir()
	if err := ValidateWorkspaceDir(dir); err != nil {
		t.Fatalf("existing dir: got %v", err)
	}
	file := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateWorkspaceDir(file); err == nil || err.Error() != "terminal workspace is not a directory" {
		t.Fatalf("regular file: got %v", err)
	}
	missing := filepath.Join(dir, "does-not-exist")
	if err := ValidateWorkspaceDir(missing); err == nil || !strings.Contains(err.Error(), "terminal workspace:") {
		t.Fatalf("missing path: got %v", err)
	}
}

func TestWithVerifiedLibraryPinsAndRestoresEnv(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("LOCALAPPDATA", cacheDir)
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("HOME", cacheDir)

	dir := t.TempDir()
	payload := []byte("verified-terminal-library-bytes")
	libName := "libghostty-vt-test.bin"
	libPath := filepath.Join(dir, libName)
	if err := os.WriteFile(libPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	spec := Spec{
		File: File{
			Name:   libName,
			SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)),
		},
		Target: "test-arch",
	}

	t.Run("unset prior env is restored unset", func(t *testing.T) {
		t.Setenv("MYGO_GHOSTTY_VT", "")
		if err := os.Unsetenv("MYGO_GHOSTTY_VT"); err != nil {
			t.Fatal(err)
		}
		var seen string
		err := withVerifiedLibrarySpec(spec, []string{dir}, func() error {
			seen = os.Getenv("MYGO_GHOSTTY_VT")
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want, _ := filepath.Abs(libPath)
		if seen != want {
			t.Fatalf("pinned path during load = %q, want %q", seen, want)
		}
		if v, ok := os.LookupEnv("MYGO_GHOSTTY_VT"); ok {
			t.Fatalf("MYGO_GHOSTTY_VT leaked after load: %q", v)
		}
	})

	t.Run("explicit override is restored even on load failure", func(t *testing.T) {
		t.Setenv("MYGO_GHOSTTY_VT", libPath)
		boom := errors.New("load failed")
		err := withVerifiedLibrarySpec(spec, nil, func() error {
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
		if got := os.Getenv("MYGO_GHOSTTY_VT"); got != libPath {
			t.Fatalf("MYGO_GHOSTTY_VT after error = %q, want %q", got, libPath)
		}
	})

	t.Run("corrupt library rejected without invoking load", func(t *testing.T) {
		t.Setenv("MYGO_GHOSTTY_VT", "")
		if err := os.Unsetenv("MYGO_GHOSTTY_VT"); err != nil {
			t.Fatal(err)
		}
		badSpec := spec
		badSpec.SHA256 = strings.Repeat("0", 64)
		called := false
		err := withVerifiedLibrarySpec(badSpec, []string{dir}, func() error {
			called = true
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
			t.Fatalf("expected SHA256 mismatch, got %v", err)
		}
		if called {
			t.Fatal("load must not be invoked when verification fails")
		}
	})

	t.Run("unknown target returns specification error", func(t *testing.T) {
		if err := WithVerifiedLibrary("unknown-target", nil, nil); err == nil {
			t.Fatal("expected error for unknown target")
		}
	})

	t.Run("missing library logs diagnostics", func(t *testing.T) {
		t.Setenv("MYGO_GHOSTTY_VT", "")
		_ = os.Unsetenv("MYGO_GHOSTTY_VT")
		var buf bytes.Buffer
		prevWriter := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevWriter) })
		missingSpec := spec
		missingSpec.File.Name = "missing-ghostty-vt.dll"
		if err := withVerifiedLibrarySpec(missingSpec, []string{t.TempDir()}, nil); err == nil {
			t.Fatal("expected error for missing library")
		}
		if !strings.Contains(buf.String(), "[terminalruntime] resolve missing-ghostty-vt.dll failed") {
			t.Fatalf("missing log diagnostics: %q", buf.String())
		}
	})
}
