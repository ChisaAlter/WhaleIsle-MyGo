package terminalruntime

import (
	"errors"
	"io/fs"
	"os"
	"reflect"
	"testing"
	"time"
)

type fakeFileInfo struct {
	name string
	mode fs.FileMode
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 1024 }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFileInfo) Sys() any           { return nil }

func TestDiscoverWindowsShellsAndPreferenceFallback(t *testing.T) {
	files := map[string]fs.FileMode{
		`C:\Program Files\PowerShell\7\pwsh.exe`:                    0o644,
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`: 0o644,
		`C:\Windows\System32\cmd.exe`:                               0o644,
		`C:\Program Files\Git\bin\bash.exe`:                         0o644,
		`C:\Windows\System32\wsl.exe`:                               0o644,
		`C:\Windows\System32\bash.exe`:                              0o644, // non-Git bash should be ignored for Git Bash lookPath
	}
	env := shellDiscoveryEnv{
		goos: "windows",
		lookPath: func(bin string) (string, error) {
			switch bin {
			case "pwsh.exe":
				return `C:\Program Files\PowerShell\7\pwsh.exe`, nil
			case "powershell.exe":
				return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil
			case "cmd.exe":
				return `C:\Windows\System32\cmd.exe`, nil
			case "bash.exe":
				return `C:\Windows\System32\bash.exe`, nil
			case "wsl.exe":
				return `C:\Windows\System32\wsl.exe`, nil
			default:
				return "", errors.New("not found")
			}
		},
		stat: func(p string) (os.FileInfo, error) {
			if m, ok := files[p]; ok {
				return fakeFileInfo{name: p, mode: m}, nil
			}
			return nil, os.ErrNotExist
		},
		getenv: func(k string) string {
			switch k {
			case "ProgramFiles":
				return `C:\Program Files`
			case "SystemRoot":
				return `C:\Windows`
			default:
				return ""
			}
		},
	}

	got := discoverShells(env)
	wantIDs := []string{"pwsh", "powershell", "cmd", "git-bash", "wsl"}
	if len(got) != len(wantIDs) {
		t.Fatalf("discovered %d shells (%+v), want %d", len(got), got, len(wantIDs))
	}
	for i, wantID := range wantIDs {
		if got[i].ID != wantID {
			t.Fatalf("shell[%d].ID = %q, want %q", i, got[i].ID, wantID)
		}
	}
	if got[3].Path != `C:\Program Files\Git\bin\bash.exe` {
		t.Fatalf("git-bash path = %q, want Git bin bash.exe", got[3].Path)
	}
	if !reflect.DeepEqual(got[3].Command(), []string{`C:\Program Files\Git\bin\bash.exe`, "--login", "-i"}) {
		t.Fatalf("git-bash command = %v", got[3].Command())
	}

	// Case-insensitive preference match on Windows.
	if resolved, ok := resolvePreferredShell(got, `c:\program files\powershell\7\pwsh.exe`, "windows"); !ok || resolved.ID != "pwsh" {
		t.Fatalf("expected case-insensitive pwsh match, got (%+v, %v)", resolved, ok)
	}
	// Missing/stale preference falls back to system default (ok == false).
	if _, ok := resolvePreferredShell(got, `C:\Missing\shell.exe`, "windows"); ok {
		t.Fatal("expected stale shell preference to fall back to system default")
	}
}

func TestDiscoverUnixShellsFiltersNonExecutableAndDeduplicates(t *testing.T) {
	files := map[string]fs.FileMode{
		"/bin/zsh":               0o755,
		"/bin/bash":              0o755,
		"/usr/local/bin/fish":    0o755,
		"/bin/sh":                0o755,
		"/usr/bin/nonexec-shell": 0o644,
		"/usr/bin/dir-shell":     fs.ModeDir | 0o755,
	}
	env := shellDiscoveryEnv{
		goos: "darwin",
		lookPath: func(bin string) (string, error) {
			switch bin {
			case "zsh":
				return "/bin/zsh", nil
			case "bash":
				return "/bin/bash", nil
			case "fish":
				return "/usr/local/bin/fish", nil
			case "sh":
				return "/bin/sh", nil
			default:
				return "", errors.New("not found")
			}
		},
		stat: func(p string) (os.FileInfo, error) {
			if m, ok := files[p]; ok {
				return fakeFileInfo{name: p, mode: m}, nil
			}
			return nil, os.ErrNotExist
		},
		readFile: func(p string) ([]byte, error) {
			if p != "/etc/shells" {
				return nil, os.ErrNotExist
			}
			return []byte("# comment\n/bin/zsh\n/bin/bash\n/usr/bin/nonexec-shell\n/usr/bin/dir-shell\n/bin/missing\nrelative/path\n"), nil
		},
		getenv: func(k string) string {
			if k == "SHELL" {
				return "/bin/zsh"
			}
			return ""
		},
	}

	got := discoverShells(env)
	wantPaths := []string{"/bin/zsh", "/bin/bash", "/usr/local/bin/fish", "/bin/sh"}
	if len(got) != len(wantPaths) {
		t.Fatalf("discovered %d shells (%+v), want %d", len(got), got, len(wantPaths))
	}
	for i, wantPath := range wantPaths {
		if got[i].Path != wantPath {
			t.Fatalf("shell[%d].Path = %q, want %q", i, got[i].Path, wantPath)
		}
	}
	if !reflect.DeepEqual(got[0].Command(), []string{"/bin/zsh", "-l"}) {
		t.Fatalf("zsh command = %v", got[0].Command())
	}
	if !reflect.DeepEqual(got[3].Command(), []string{"/bin/sh"}) {
		t.Fatalf("sh command = %v", got[3].Command())
	}
	if resolved, ok := resolvePreferredShell(got, "/usr/local/bin/fish", "darwin"); !ok || resolved.ID != "fish" {
		t.Fatalf("expected fish preference match, got (%+v, %v)", resolved, ok)
	}
	if _, ok := resolvePreferredShell(got, "/usr/bin/nonexec-shell", "darwin"); ok {
		t.Fatal("expected non-executable shell preference to fall back")
	}
}

func TestShellOptionCommandEmptyReturnsNil(t *testing.T) {
	if cmd := (ShellOption{}).Command(); cmd != nil {
		t.Fatalf("empty shell command = %v, want nil", cmd)
	}
}
