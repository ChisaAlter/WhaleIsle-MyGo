//go:build windows

package credentials

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCredentialWriteRespectsDesktopProfileLease(t *testing.T) {
	installEditTestProvider(t)
	dir := t.TempDir()
	file := filepath.Join(dir, FileName)
	if err := os.WriteFile(file, []byte(`{"apiKey":"keep"}`), 0600); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(filepath.Join(dir, "lockfile"))
	peer, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err != nil {
		t.Fatal("peer lease prevented reading", err)
	}
	if err := Save(dir, Credentials{APIKey: "blocked"}); !errors.Is(err, ErrSharedProfileBusy) {
		t.Fatalf("write bypassed peer lease: %v", err)
	}
	shared, err := OpenSharedProfile(dir)
	if err != nil || shared.Get().APIKey != "keep" || shared.WriteAccessError() != nil {
		t.Fatalf("shared profile read/support changed: %v", err)
	}
	if _, err := shared.CommitFields(Fields{APIKey: "blocked"}); !errors.Is(err, ErrSharedProfileBusy) {
		t.Fatalf("shared editor bypassed peer lease: %v", err)
	}
	if err := SaveSharedProfile(dir, Credentials{APIKey: "blocked"}); !errors.Is(err, ErrSharedProfileBusy) {
		t.Fatalf("shared save bypassed peer lease: %v", err)
	}
	if err := UpdateSharedProfileNamespace(dir, "fixture", func(json.RawMessage) (json.RawMessage, error) {
		t.Fatal("shared namespace callback ran while peer owned the profile")
		return nil, nil
	}); !errors.Is(err, ErrSharedProfileBusy) {
		t.Fatalf("shared namespace bypassed peer lease: %v", err)
	}
	_ = windows.CloseHandle(peer)
	if data, _ := os.ReadFile(file); string(data) != `{"apiKey":"keep"}` {
		t.Fatal("rejected write changed credentials")
	}
	release, err := ClaimDesktopProfileWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := SaveSharedProfile(dir, Credentials{APIKey: "owned"}); err != nil {
		t.Fatal("own lease blocked save", err)
	}
	leaseEnd, err := acquireProfileWrite(dir)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if peer, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0); err == nil {
		windows.CloseHandle(peer)
		t.Fatal("commit lost lease when launcher released")
	}
	leaseEnd()
	peer, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal("finished commit leaked profile lease", err)
	}
	windows.CloseHandle(peer)
}

func TestClaimDesktopProfileWriterErrorClassification(t *testing.T) {
	t.Run("isProfileLockConflict", func(t *testing.T) {
		for _, conflict := range []error{
			windows.STATUS_SHARING_VIOLATION,
			windows.ERROR_SHARING_VIOLATION,
			windows.ERROR_LOCK_VIOLATION,
		} {
			if !isProfileLockConflict(conflict) {
				t.Fatalf("expected %v to be classified as profile lock conflict", conflict)
			}
		}
		for _, nonConflict := range []error{
			nil,
			windows.ERROR_ACCESS_DENIED,
			windows.ERROR_INVALID_NAME,
			windows.ERROR_PATH_NOT_FOUND,
		} {
			if isProfileLockConflict(nonConflict) {
				t.Fatalf("expected %v not to be classified as profile lock conflict", nonConflict)
			}
		}
	})

	t.Run("sharing-conflict-wraps-busy", func(t *testing.T) {
		dir := t.TempDir()
		rel1, err := ClaimDesktopProfileWriter(dir)
		if err != nil {
			t.Fatalf("first ClaimDesktopProfileWriter: %v", err)
		}
		defer rel1()

		if rel2, err := ClaimDesktopProfileWriter(dir); err == nil {
			rel2()
			t.Fatal("second ClaimDesktopProfileWriter unexpectedly succeeded")
		} else if !errors.Is(err, ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy on sharing conflict, got: %v", err)
		}
	})

	t.Run("non-conflict-lockfile-directory-not-busy", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "lockfile"), 0o700); err != nil {
			t.Fatal(err)
		}
		if rel, err := ClaimDesktopProfileWriter(dir); err == nil {
			rel()
			t.Fatal("ClaimDesktopProfileWriter succeeded when lockfile is a directory")
		} else if errors.Is(err, ErrSharedProfileBusy) {
			t.Fatalf("non-conflict directory error should not wrap ErrSharedProfileBusy: %v", err)
		}
	})

	t.Run("invalid-path-not-busy", func(t *testing.T) {
		badPath := filepath.Join(t.TempDir(), "bad\x00profile")
		if rel, err := ClaimDesktopProfileWriter(badPath); err == nil {
			rel()
			t.Fatal("ClaimDesktopProfileWriter succeeded on invalid path")
		} else if errors.Is(err, ErrSharedProfileBusy) {
			t.Fatalf("invalid path error should not wrap ErrSharedProfileBusy: %v", err)
		}
	})
}

func TestClaimDesktopProfileWriterInRootLeaseAndCredentials(t *testing.T) {
	installEditTestProvider(t)
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "lockfile")
	const marker = "preserve-root-lockfile"
	if err := os.WriteFile(lockPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	rel1, err := ClaimDesktopProfileWriterInRoot(root, dir, "")
	if err != nil {
		t.Fatalf("ClaimDesktopProfileWriterInRoot: %v", err)
	}
	t.Cleanup(rel1)

	if rel2, err := ClaimDesktopProfileWriterInRoot(root, dir, ""); err == nil {
		rel2()
		t.Fatal("second ClaimDesktopProfileWriterInRoot unexpectedly succeeded")
	} else if !errors.Is(err, ErrSharedProfileBusy) {
		t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
	}

	if err := Save(dir, Credentials{APIKey: "saved-via-root-lease"}); err != nil {
		t.Fatalf("Save with held root lease failed: %v", err)
	}
	if err := SaveSharedProfile(dir, Credentials{APIKey: "shared-via-root-lease"}); err != nil {
		t.Fatalf("SaveSharedProfile with held root lease failed: %v", err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load after save: %v", err)
	}
	if got.APIKey != "shared-via-root-lease" {
		t.Fatalf("unexpected APIKey %q", got.APIKey)
	}

	rel1()
	rel3, err := ClaimDesktopProfileWriterInRoot(root, dir, "")
	if err != nil {
		t.Fatalf("re-claim after release failed: %v", err)
	}
	rel3()

	if data, err := os.ReadFile(lockPath); err != nil || string(data) != marker {
		t.Fatalf("lockfile content changed: data=%q err=%v", string(data), err)
	}
}
