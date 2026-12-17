package terminalruntime

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBashIntegrationSmoke(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	dir, err := PrepareShellIntegration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "--rcfile", filepath.ToSlash(filepath.Join(dir, "bash-rcfile.sh")), "-i")
	cmd.Stdin = bytes.NewBufferString("false\nexit\n")
	out, _ := cmd.CombinedOutput()
	for _, want := range [][]byte{
		[]byte("\x1b]133;A\a"), []byte("\x1b]133;B\a"), []byte("\x1b]133;C\a"), []byte("\x1b]133;D;1\a"),
	} {
		if !bytes.Contains(out, want) {
			t.Fatalf("bash output lacks %q:\n%q", want, out)
		}
	}
}

func TestWindowsPowerShellIntegrationSmoke(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell smoke runs on Windows")
	}
	powershell, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not available")
	}
	dir, err := PrepareShellIntegration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "powershell-integration.ps1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ps := ". '" + strings.ReplaceAll(script, "'", "''") + "'; $global:__WhaleIsleCommandExecuted=$true; $LASTEXITCODE=3; $out = prompt"
	out, err := exec.CommandContext(ctx, powershell, "-NoProfile", "-Command", ps).CombinedOutput()
	if err != nil {
		t.Fatalf("powershell smoke failed: %v\n%s", err, out)
	}
	for _, want := range []string{"\x1b]133;D;3\a", "\x1b]133;A\a", "\x1b]133;B\a"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("powershell output lacks %q:\n%q", want, out)
		}
	}
}
