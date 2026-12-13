package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUpdateProtectionStagedHandoff(t *testing.T) {
	ext := ".exe"
	if runtime.GOOS == "darwin" {
		ext = ".dmg"
	}
	supported := runtime.GOOS == "windows" || runtime.GOOS == "darwin"

	for _, mode := range []string{"success", "changed", "launch-failed", "already-started"} {
		t.Run(mode, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "fixture"+ext)
			data := []byte("not an executable; fixture only")
			if err := os.WriteFile(p, data, 0600); err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256(data)
			staged := ApplyResult{Path: p, SHA256: hex.EncodeToString(hash[:]), Size: int64(len(data))}
			if mode == "changed" {
				if err := os.WriteFile(p, []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "already-started" {
				staged.Started = true
			}
			calls := 0
			out, err := startStaged(staged, func(path string) error {
				calls++
				if path != p {
					t.Fatal("wrong installer")
				}
				if mode == "launch-failed" {
					return errors.New("fixture failure")
				}
				return nil
			})
			if !supported {
				if err == nil {
					t.Fatalf("expected unsupported-platform rejection on %s", runtime.GOOS)
				}
				if calls != 0 {
					t.Fatalf("unsupported platform invoked launcher %d times", calls)
				}
				if mode != "already-started" && out.Started {
					t.Fatal("unsupported platform reported installer started")
				}
				return
			}
			if (err == nil) != (mode == "success") {
				t.Fatalf("unexpected error: %v", err)
			}
			if (calls == 1) != (mode == "success" || mode == "launch-failed") {
				t.Fatalf("launch calls=%d", calls)
			}
			if mode != "already-started" && out.Started != (mode == "success") {
				t.Fatal("false installer start result")
			}
		})
	}
}

func TestVerifyStagedMatchesStartPreconditions(t *testing.T) {
	dir := t.TempDir()
	ext := ".exe"
	p := filepath.Join(dir, "setup"+ext)
	data := []byte("staged bytes")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(data)
	good := ApplyResult{Path: p, SHA256: hex.EncodeToString(hash[:]), Size: int64(len(data))}
	if CanStartStaged(good) {
		if err := VerifyStaged(good); err != nil {
			t.Fatalf("VerifyStaged failed for intact staged payload: %v", err)
		}
	}
	bad := good
	bad.SHA256 = "0000"
	if err := VerifyStaged(bad); err == nil {
		t.Fatal("VerifyStaged accepted wrong digest")
	}
}
