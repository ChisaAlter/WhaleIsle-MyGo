package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunValidationErrors(t *testing.T) {
	t.Run("missing out flag", func(t *testing.T) {
		var out bytes.Buffer
		err := run(nil, "", &out)
		if err == nil || !strings.Contains(err.Error(), "-out is required") {
			t.Fatalf("run(nil) err = %v, want -out is required", err)
		}
	})

	t.Run("unsupported target", func(t *testing.T) {
		var out bytes.Buffer
		err := run([]string{"-out", t.TempDir(), "-target", "plan9-386"}, "", &out)
		if err == nil {
			t.Fatal("expected error for unsupported target")
		}
	})

	t.Run("missing binding manifest", func(t *testing.T) {
		var out bytes.Buffer
		err := run([]string{"-out", t.TempDir(), "-target", "windows-amd64", "-root", t.TempDir()}, "", &out)
		if err == nil {
			t.Fatal("expected error when mygo-plugin.json is absent")
		}
	})

	t.Run("missing local library reports pinned sha256 guidance", func(t *testing.T) {
		var out bytes.Buffer
		repoRoot := filepath.Join("..", "..")
		missingSrc := filepath.Join(t.TempDir(), "missing-lib.dll")
		err := run([]string{"-out", t.TempDir(), "-target", "windows-amd64", "-root", repoRoot, "-source", missingSrc}, "", &out)
		if err == nil {
			t.Fatal("expected error when pinned native library is missing")
		}
		if !strings.Contains(err.Error(), "WHALEISLE_TERMINAL_LIBRARY") || !strings.Contains(err.Error(), "SHA256") {
			t.Fatalf("expected pinned library guidance in error, got: %v", err)
		}
	})
}
