package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBoundWriterNormalAndRevocation(t *testing.T) {
	dir := t.TempDir()
	allowed := true
	revoked := errors.New("approval no longer current")
	write := BindTextWriter(dir, func(string) error {
		if !allowed {
			return revoked
		}
		return nil
	})
	if err := write("notes/one.txt", "original"); err != nil {
		t.Fatal(err)
	}
	allowed = false
	if err := write("notes/one.txt", "pending"); !errors.Is(err, revoked) {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "notes", "one.txt"))
	if err != nil || string(body) != "original" {
		t.Fatalf("revocation changed the file: %q, %v", body, err)
	}
}

func TestBoundWriterRejectsStaleWorkspace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := BindTextWriter(dir, nil)
	if err := os.Rename(dir, dir+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := write("notes.txt", "pending"); !errors.Is(err, errSaveRootChanged) {
		t.Fatal(err)
	}
}
