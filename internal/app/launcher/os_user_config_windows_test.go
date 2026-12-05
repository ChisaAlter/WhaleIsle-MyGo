//go:build windows

package launcherctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsTokenEnvExpansionIgnoresProcessEnv(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\redirected-profile`)
	t.Setenv("HOMEDRIVE", "Z:")
	t.Setenv("HOMEPATH", `\redirected-home`)
	t.Setenv("NONEXISTENT_TOKEN_ENV_PROBE", "injected")

	tok := windows.GetCurrentProcessToken()
	home, err := osAuthoritativeUserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	expandedHome, err := expandUserEnvString(tok, `%USERPROFILE%\AppData\Roaming`)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "AppData", "Roaming")
	if !strings.EqualFold(filepath.Clean(expandedHome), want) {
		t.Fatalf("expand %%USERPROFILE%%\\AppData\\Roaming = %q, want %q", expandedHome, want)
	}
	expandedDrive, err := expandUserEnvString(tok, `%HOMEDRIVE%%HOMEPATH%\AppData\Roaming`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(filepath.Clean(expandedDrive), want) {
		t.Fatalf("expand %%HOMEDRIVE%%%%HOMEPATH%%\\AppData\\Roaming = %q, want %q", expandedDrive, want)
	}
	unexpanded, err := expandUserEnvString(tok, `%NONEXISTENT_TOKEN_ENV_PROBE%\AppData`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unexpanded, "%NONEXISTENT_TOKEN_ENV_PROBE%") || strings.Contains(unexpanded, "injected") {
		t.Fatalf("expected process env var to be ignored by token expansion, got %q", unexpanded)
	}
	if v, err := osAuthoritativeUserConfigDir(); err != nil || strings.Contains(strings.ToLower(v), "redirected") || !filepath.IsAbs(v) {
		t.Fatalf("unexpected authoritative config dir under redirected env: %q err=%v", v, err)
	}
	_ = os.Getenv("USERPROFILE")
}
