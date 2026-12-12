//go:build windows

package launcherctl

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"whaleisle/internal/credentials"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
)

func TestDesktopProfileGuardExcludesNativeProfileWriter(t *testing.T) {
	profile := t.TempDir()
	lock := filepath.Join(profile, "lockfile")
	if err := os.WriteFile(lock, []byte("preserve fixture marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(lock)
	peer, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if release, err := ClaimDesktopProfileAt(profile); err == nil {
		release()
		t.Fatal("accepted an existing native writer")
	}
	_ = windows.CloseHandle(peer)
	release, err := ClaimDesktopProfileAt(profile)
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

func TestClaimDesktopProfileRootOnlyNonIsolated(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	profile := t.TempDir()
	lockPath := filepath.Join(profile, "lockfile")
	const marker = "preserve-non-isolated-lockfile"
	if err := os.WriteFile(lockPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHALEISLE_ISOLATED", "")
	t.Setenv(paths.EnvUserData, profile)

	rel1, err := ClaimDesktopProfile()
	if err != nil {
		t.Fatalf("first ClaimDesktopProfile: %v", err)
	}
	t.Cleanup(rel1)

	if err := credentials.Save(profile, credentials.Credentials{APIKey: "non-iso-save"}); err != nil {
		t.Fatalf("credentials.Save while holding root lock: %v", err)
	}
	if err := credentials.SaveSharedProfile(profile, credentials.Credentials{APIKey: "non-iso-shared"}); err != nil {
		t.Fatalf("credentials.SaveSharedProfile while holding root lock: %v", err)
	}

	i18n.SetLocale(i18n.LocaleZH)
	if rel2, err := ClaimDesktopProfile(); err == nil {
		rel2()
		t.Fatal("second ClaimDesktopProfile succeeded in non-isolated mode (ZH)")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy (ZH), got: %v", err)
		}
		if !strings.Contains(err.Error(), "此共享数据目录正由另一个鲸屿 MyGo") {
			t.Fatalf("expected ZH localized message, got: %v", err)
		}
	}

	i18n.SetLocale(i18n.LocaleEN)
	if rel2, err := ClaimDesktopProfile(); err == nil {
		rel2()
		t.Fatal("second ClaimDesktopProfile succeeded in non-isolated mode (EN)")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy (EN), got: %v", err)
		}
		if !strings.Contains(err.Error(), "This shared profile is in use by another Whale Isle MyGo") {
			t.Fatalf("expected EN localized message, got: %v", err)
		}
	}

	if _, err := os.Stat(filepath.Join(profile, "native", "lockfile")); !os.IsNotExist(err) {
		t.Fatalf("unexpected fallback native/lockfile created: %v", err)
	}

	rel1()
	rel3, err := ClaimDesktopProfile()
	if err != nil {
		t.Fatalf("ClaimDesktopProfile after release: %v", err)
	}
	rel3()

	if data, err := os.ReadFile(lockPath); err != nil || string(data) != marker {
		t.Fatalf("lockfile content changed: data=%q err=%v", string(data), err)
	}
}

func TestClaimDesktopProfileRootOnlyIsolated(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	t.Cleanup(paths.ClearBoundIsolatedUserData)

	isoProfile := filepath.Join(t.TempDir(), "iso-profile")
	if err := os.MkdirAll(isoProfile, 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(isoProfile, "lockfile")
	const marker = "preserve-isolated-lockfile"
	if err := os.WriteFile(lockPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv(paths.EnvUserData, isoProfile)
	if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
		t.Fatalf("PrepareIsolatedDesktop: %v", err)
	}

	rel1, err := ClaimDesktopProfile()
	if err != nil {
		t.Fatalf("first isolated ClaimDesktopProfile: %v", err)
	}
	t.Cleanup(rel1)

	if err := credentials.Save(isoProfile, credentials.Credentials{APIKey: "iso-save"}); err != nil {
		t.Fatalf("credentials.Save while holding isolated root lock: %v", err)
	}
	if err := credentials.SaveSharedProfile(isoProfile, credentials.Credentials{APIKey: "iso-shared"}); err != nil {
		t.Fatalf("credentials.SaveSharedProfile while holding isolated root lock: %v", err)
	}

	i18n.SetLocale(i18n.LocaleZH)
	if rel2, err := ClaimDesktopProfile(); err == nil {
		rel2()
		t.Fatal("second ClaimDesktopProfile succeeded in isolated mode (ZH)")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy in isolated mode (ZH), got: %v", err)
		}
		if !strings.Contains(err.Error(), "此共享数据目录正由另一个鲸屿 MyGo") {
			t.Fatalf("expected ZH localized message in isolated mode, got: %v", err)
		}
	}

	i18n.SetLocale(i18n.LocaleEN)
	if rel2, err := ClaimDesktopProfile(); err == nil {
		rel2()
		t.Fatal("second ClaimDesktopProfile succeeded in isolated mode (EN)")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy in isolated mode (EN), got: %v", err)
		}
		if !strings.Contains(err.Error(), "This shared profile is in use by another Whale Isle MyGo") {
			t.Fatalf("expected EN localized message in isolated mode, got: %v", err)
		}
	}

	if _, err := os.Stat(filepath.Join(isoProfile, "native", "lockfile")); !os.IsNotExist(err) {
		t.Fatalf("unexpected fallback native/lockfile created in isolated mode: %v", err)
	}

	rel1()
	rel3, err := ClaimDesktopProfile()
	if err != nil {
		t.Fatalf("isolated ClaimDesktopProfile after release: %v", err)
	}
	rel3()

	if data, err := os.ReadFile(lockPath); err != nil || string(data) != marker {
		t.Fatalf("isolated lockfile content changed: data=%q err=%v", string(data), err)
	}
}

func TestClaimDesktopProfileBlocksExternalExclusiveHolder(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	profile := t.TempDir()
	lockPath := filepath.Join(profile, "lockfile")
	name, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(peer) })

	t.Setenv("WHALEISLE_ISOLATED", "")
	t.Setenv(paths.EnvUserData, profile)

	i18n.SetLocale(i18n.LocaleZH)
	if rel, err := ClaimDesktopProfile(); err == nil {
		rel()
		t.Fatal("ClaimDesktopProfile succeeded while external process held lockfile (ZH)")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
		}
		if !strings.Contains(err.Error(), "此共享数据目录正由另一个鲸屿 MyGo") {
			t.Fatalf("expected ZH localized message, got: %v", err)
		}
	}

	i18n.SetLocale(i18n.LocaleEN)
	if rel, err := ClaimDesktopProfile(); err == nil {
		rel()
		t.Fatal("ClaimDesktopProfile succeeded while external process held lockfile (EN)")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
		}
		if !strings.Contains(err.Error(), "This shared profile is in use by another Whale Isle MyGo") {
			t.Fatalf("expected EN localized message, got: %v", err)
		}
	}

	if _, err := os.Stat(filepath.Join(profile, "native", "lockfile")); !os.IsNotExist(err) {
		t.Fatalf("unexpected fallback native/lockfile created under external holder: %v", err)
	}
}

func TestClaimDesktopProfileNonConflictErrorPassthrough(t *testing.T) {
	t.Run("non-isolated", func(t *testing.T) {
		profile := t.TempDir()
		if err := os.Mkdir(filepath.Join(profile, "lockfile"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WHALEISLE_ISOLATED", "")
		t.Setenv(paths.EnvUserData, profile)

		if rel, err := ClaimDesktopProfile(); err == nil {
			rel()
			t.Fatal("ClaimDesktopProfile succeeded when lockfile is a directory")
		} else if errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("non-conflict error should not wrap ErrSharedProfileBusy: %v", err)
		}
		if _, err := os.Stat(filepath.Join(profile, "native", "lockfile")); !os.IsNotExist(err) {
			t.Fatalf("non-conflict error unexpectedly fell back to native/lockfile: %v", err)
		}
	})

	t.Run("isolated", func(t *testing.T) {
		t.Cleanup(paths.ClearBoundIsolatedUserData)
		isoProfile := filepath.Join(t.TempDir(), "iso-nonconflict")
		if err := os.MkdirAll(filepath.Join(isoProfile, "lockfile"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WHALEISLE_ISOLATED", "1")
		t.Setenv(paths.EnvUserData, isoProfile)
		if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
			t.Fatalf("PrepareIsolatedDesktop: %v", err)
		}

		if rel, err := ClaimDesktopProfile(); err == nil {
			rel()
			t.Fatal("isolated ClaimDesktopProfile succeeded when lockfile is a directory")
		} else if errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("isolated non-conflict error should not wrap ErrSharedProfileBusy: %v", err)
		}
		if _, err := os.Stat(filepath.Join(isoProfile, "native", "lockfile")); !os.IsNotExist(err) {
			t.Fatalf("isolated non-conflict error unexpectedly fell back to native/lockfile: %v", err)
		}
	})
}
