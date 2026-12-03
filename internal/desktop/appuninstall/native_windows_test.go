//go:build windows

package appuninstall

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"whaleisle/internal/product"
)

func TestNativeUninstallHandles83ShortPathAndRejectsJunction(t *testing.T) {
	base := t.TempDir()

	// Reject directory junction ancestor even with matching registry record.
	realRoot := filepath.Join(base, "real-app")
	junctionRoot := filepath.Join(base, "junction-app")
	if err := os.MkdirAll(realRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if raw, err := exec.Command("cmd.exe", "/c", "mklink", "/J", junctionRoot, realRoot).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, raw)
	}
	jCurrent := filepath.Join(junctionRoot, "whaleisle.exe")
	jUninst := filepath.Join(junctionRoot, "Uninstall.exe")
	for _, f := range []string{jCurrent, jUninst} {
		if err := os.WriteFile(f, []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	jPlan, err := Resolve(jCurrent, Record{product.Name, NativeMarker, junctionRoot, `"` + jUninst + `"`})
	if err != nil {
		t.Fatalf("Resolve failed unexpectedly before Validate: %v", err)
	}
	if err := jPlan.Validate(); !errors.Is(err, ErrNotNative) {
		t.Fatalf("Validate accepted installation under directory junction: %v", err)
	}

	// Accept 8.3 short paths when Resolve receives short registry paths.
	longRoot := filepath.Join(base, "WhaleIsle Uninstall Test")
	if err := os.MkdirAll(longRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"whaleisle.exe", "Uninstall.exe"} {
		if err := os.WriteFile(filepath.Join(longRoot, name), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	in, err := windows.UTF16PtrFromString(longRoot)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(in, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	shortRoot := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(shortRoot, longRoot) {
		t.Skip("NTFS 8.3 short names disabled on test volume")
	}
	plan, err := Resolve(
		filepath.Join(longRoot, "whaleisle.exe"),
		Record{product.Name, NativeMarker, shortRoot, `"` + filepath.Join(shortRoot, "Uninstall.exe") + `"`},
	)
	if err != nil {
		t.Fatalf("Resolve rejected 8.3 registry path: %v", err)
	}
	if !strings.EqualFold(plan.InstallLocation(), longRoot) {
		t.Fatalf("InstallLocation = %q, want canonical %q", plan.InstallLocation(), longRoot)
	}
	if err := plan.Validate(); err != nil {
		t.Fatalf("Validate rejected canonical 8.3 plan: %v", err)
	}
}
