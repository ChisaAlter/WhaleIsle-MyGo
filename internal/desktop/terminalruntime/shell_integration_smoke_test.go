package terminalruntime

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

var osc133Pattern = regexp.MustCompile(`\x1b\]133;([A-D](?:;[0-9]+)?)\x07`)

func osc133Events(output []byte) []string {
	matches := osc133Pattern.FindAllSubmatch(output, -1)
	events := make([]string, 0, len(matches))
	for _, match := range matches {
		events = append(events, string(match[1]))
	}
	return events
}

func requireCommandExitEvents(t *testing.T, shell string, output []byte) {
	t.Helper()
	events := osc133Events(output)
	var exits []string
	commandsSinceInputStart := 0
	for _, event := range events {
		switch {
		case event == "B":
			commandsSinceInputStart = 0
		case event == "C":
			commandsSinceInputStart++
		case strings.HasPrefix(event, "D;"):
			exits = append(exits, event)
			if commandsSinceInputStart != 1 {
				t.Fatalf("%s events before %s include %d C events, want exactly 1: %q\n%s", shell, event, commandsSinceInputStart, events, output)
			}
		}
	}
	if len(exits) != 2 || exits[0] != "D;1" || exits[1] != "D;0" {
		t.Fatalf("%s exit events = %q, want exactly D;1 then D;0 (all events %q)\n%s", shell, exits, events, output)
	}
}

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
	cmd.Stdin = bytes.NewBufferString("false\n\ntrue\nexit\n")
	out, _ := cmd.CombinedOutput()
	for _, want := range [][]byte{
		[]byte("\x1b]133;A\a"), []byte("\x1b]133;B\a"), []byte("\x1b]133;C\a"),
	} {
		if !bytes.Contains(out, want) {
			t.Fatalf("bash output lacks %q:\n%q", want, out)
		}
	}
	requireCommandExitEvents(t, "bash", out)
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
	// The piped host does not drive PSReadLine's AcceptLine handler, so the
	// harness performs the same two handler actions before each nonempty line.
	ps := ". '" + strings.ReplaceAll(script, "'", "''") + "'\n" +
		"function Invoke-SpikeLine([string]$Line) {\n" +
		"  if ($Line.Length -gt 0) {\n" +
		"    $global:__WhaleIsleCommandExecuted = $true\n" +
		"    __WhaleIsleWriteOsc 'C'\n" +
		"    if ($Line -eq \"cmd /c exit 1\") { cmd /c exit 1 } else { Get-Item $env:SystemRoot > $null }\n" +
		"  }\n" +
		"  $null = prompt\n" +
		"}\n" +
		"Invoke-SpikeLine 'cmd /c exit 1'\n" +
		"Invoke-SpikeLine ''\n" +
		"Invoke-SpikeLine 'Get-Item $env:SystemRoot'\n"
	out, err := exec.CommandContext(ctx, powershell, "-NoProfile", "-Command", ps).CombinedOutput()
	if err != nil {
		t.Fatalf("powershell smoke failed: %v\n%s", err, out)
	}
	for _, want := range []string{"\x1b]133;A\a", "\x1b]133;B\a", "\x1b]133;C\a"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("powershell output lacks %q:\n%q", want, out)
		}
	}
	requireCommandExitEvents(t, "powershell", out)
}
