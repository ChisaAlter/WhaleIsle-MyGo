//go:build windows

package paths

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestStripExtendedPrefix(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{`\\?\C:\Programs\WhaleIsle`, `C:\Programs\WhaleIsle`},
		{`\\?\UNC\server\share\dir`, `\\server\share\dir`},
		{`C:\Normal\Path`, `C:\Normal\Path`},
	} {
		if got := StripExtendedPrefix(tc.in); got != tc.want {
			t.Errorf("StripExtendedPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCanonicalLongPathAndUnlinkedChecks(t *testing.T) {
	base := t.TempDir()

	realDir := filepath.Join(base, "real target")
	junctionDir := filepath.Join(base, "junction dir")
	if err := os.MkdirAll(filepath.Join(realDir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if raw, err := exec.Command("cmd.exe", "/c", "mklink", "/J", junctionDir, realDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v: %s", err, raw)
	}
	if _, err := CanonicalUnlinkedDir(junctionDir); err == nil {
		t.Fatal("CanonicalUnlinkedDir accepted directory junction")
	}
	if _, err := CanonicalUnlinkedDir(filepath.Join(junctionDir, "sub")); err == nil {
		t.Fatal("CanonicalUnlinkedDir accepted descendant under directory junction")
	}
	if _, err := CanonicalUnlinkedDir(filepath.VolumeName(base) + `\`); err == nil {
		t.Fatal("CanonicalUnlinkedDir accepted bare volume root")
	}

	longDir := filepath.Join(base, "WhaleIsle Canonical Dir")
	if err := os.MkdirAll(longDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wantLong := mustLongPathName(t, longDir)
	ptr, err := windows.UTF16PtrFromString(wantLong)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	shortDir := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(shortDir, wantLong) {
		t.Skip("NTFS 8.3 short names disabled on test volume")
	}

	if got := CanonicalLongPath(`\\?\` + shortDir); !strings.EqualFold(got, wantLong) {
		t.Fatalf("CanonicalLongPath(%q) = %q, want %q", shortDir, got, wantLong)
	}
	missingTailShort := filepath.Join(shortDir, "missing-child", "Uninstall.exe")
	missingTailLong := filepath.Join(wantLong, "missing-child", "Uninstall.exe")
	if got := CanonicalLongPath(missingTailShort); !strings.EqualFold(got, missingTailLong) {
		t.Fatalf("CanonicalLongPath with missing tail = %q, want %q", got, missingTailLong)
	}
	unlinked, err := CanonicalUnlinkedDir(shortDir)
	if err != nil {
		t.Fatalf("CanonicalUnlinkedDir(%q) failed: %v", shortDir, err)
	}
	if !strings.EqualFold(unlinked, wantLong) {
		t.Fatalf("CanonicalUnlinkedDir(%q) = %q, want %q", shortDir, unlinked, wantLong)
	}
}

func mustLongPathName(t *testing.T, path string) string {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 260)
	for {
		n, err := windows.GetLongPathName(ptr, &buf[0], uint32(len(buf)))
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatalf("GetLongPathName(%q) returned 0", path)
		}
		if n <= uint32(len(buf)) {
			return windows.UTF16ToString(buf[:n])
		}
		buf = make([]uint16, n)
	}
}
