//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/credentials"
	"whaleisle/internal/paths"
)

func TestDesktopProfileGuardExcludesNativeProfileWriter(t *testing.T) {
	profile := t.TempDir()
	lock := filepath.Join(profile, "lockfile")
	if err := os.WriteFile(lock, []byte("preserve fixture marker"), 0600); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(lock)
	peer, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if release, err := launcherctl.ClaimDesktopProfileAt(profile); err == nil {
		release()
		t.Fatal("accepted an existing native writer")
	}
	_ = windows.CloseHandle(peer)
	release, err := launcherctl.ClaimDesktopProfileAt(profile)
	if err != nil {
		t.Fatal(err)
	}
	if peer, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0); err == nil {
		windows.CloseHandle(peer)
		release()
		t.Fatal("a native writer bypassed the desktop guard")
	}
	release()
	release()
	if b, err := os.ReadFile(lock); err != nil || string(b) != "preserve fixture marker" {
		t.Fatal("lock content was truncated or deleted")
	}
}

func TestClaimDesktopProfileRejectsSecondInstanceWithoutNativeFallback(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("WHALEISLE_ISOLATED", "")
	t.Setenv(paths.EnvUserData, profile)

	rel1, err := claimDesktopProfile()
	if err != nil {
		t.Fatalf("first claimDesktopProfile: %v", err)
	}
	t.Cleanup(rel1)

	if rel2, err := claimDesktopProfile(); err == nil {
		rel2()
		t.Fatal("second claimDesktopProfile unexpectedly succeeded")
	} else if !errors.Is(err, credentials.ErrSharedProfileBusy) {
		t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
	}
	if _, err := os.Stat(filepath.Join(profile, "native", "lockfile")); !os.IsNotExist(err) {
		t.Fatalf("unexpected fallback native/lockfile created: %v", err)
	}

	rel1()
	rel3, err := claimDesktopProfile()
	if err != nil {
		t.Fatalf("claimDesktopProfile after release: %v", err)
	}
	rel3()
}
