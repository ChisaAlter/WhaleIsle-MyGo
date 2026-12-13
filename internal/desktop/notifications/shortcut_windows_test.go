//go:build windows

package notifications

import (
	"os"
	"testing"
	"time"
)

func containsBytes(haystack, needle []byte) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// TestCreateShortcutTempProfile writes the real link under a temp directory and
// checks idempotency: the second Ensure succeeds and the link still exists.
func TestCreateShortcutTempProfile(t *testing.T) {
	dir := t.TempDir()
	target, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	link := Shortcut{ProgramsDir: dir, Target: target}
	if err := link.Ensure(); err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	stat, err := os.Stat(link.Path())
	if err != nil {
		t.Fatalf("stat link: %v", err)
	}
	if stat.Size() == 0 {
		t.Fatal("link is empty")
	}
	// Pin ModTime in the past so any redundant IPersistFile::Save write would
	// visibly advance it, whereas the early-return path leaves it untouched.
	pinned := stat.ModTime().Add(-2 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(link.Path(), pinned, pinned); err != nil {
		t.Fatalf("chtimes link: %v", err)
	}
	before, err := os.Stat(link.Path())
	if err != nil {
		t.Fatalf("stat link before second Ensure: %v", err)
	}
	if err := link.Ensure(); err != nil {
		t.Fatalf("second Ensure (idempotent update): %v", err)
	}
	again, err := os.Stat(link.Path())
	if err != nil {
		t.Fatalf("stat link after update: %v", err)
	}
	if !again.ModTime().Equal(before.ModTime()) {
		t.Fatalf("second Ensure rewrote matching shortcut: modtime %v -> %v", before.ModTime(), again.ModTime())
	}
	if also := (Shortcut{ProgramsDir: dir, Target: target}).Ensure(); also != nil {
		t.Fatalf("fresh Shortcut Ensure: %v", also)
	}
	afterFresh, err := os.Stat(link.Path())
	if err != nil {
		t.Fatalf("stat link after fresh Ensure: %v", err)
	}
	if !afterFresh.ModTime().Equal(before.ModTime()) {
		t.Fatalf("fresh Ensure rewrote matching shortcut: modtime %v -> %v", before.ModTime(), afterFresh.ModTime())
	}
	if again.Size() == 0 {
		t.Fatal("link became empty after update")
	}
	// The property store keeps the app id as a UTF-16 value inside the link.
	raw, err := os.ReadFile(link.Path())
	if err != nil {
		t.Fatal(err)
	}
	want := make([]byte, 0, len(AppUserModelID)*2)
	for _, r := range AppUserModelID {
		want = append(want, byte(r), 0)
	}
	if !containsBytes(raw, want) {
		t.Fatalf("AUMID %q not stored in the link", AppUserModelID)
	}

	// A legacy shortcut missing the toast activator property must still be
	// upgraded by Ensure rather than taking the early-return path.
	legacyDir := t.TempDir()
	legacyLink := Shortcut{ProgramsDir: legacyDir, Target: target}
	if err := writeShortcut(legacyLink.Path(), target, AppUserModelID, false); err != nil {
		t.Fatalf("write legacy shortcut: %v", err)
	}
	beforeUpgrade, err := readShortcut(legacyLink.Path())
	if err != nil {
		t.Fatalf("read legacy shortcut: %v", err)
	}
	if beforeUpgrade.HasActivator {
		t.Fatal("expected legacy shortcut to lack HasActivator before Ensure")
	}
	if err := legacyLink.Ensure(); err != nil {
		t.Fatalf("upgrade legacy shortcut via Ensure: %v", err)
	}
	afterUpgrade, err := readShortcut(legacyLink.Path())
	if err != nil {
		t.Fatalf("read upgraded shortcut: %v", err)
	}
	if !afterUpgrade.HasActivator || afterUpgrade.Activator != toastActivatorGUID {
		t.Fatalf("expected Ensure to upgrade legacy shortcut activator, got HasActivator=%v Activator=%+v", afterUpgrade.HasActivator, afterUpgrade.Activator)
	}
}
