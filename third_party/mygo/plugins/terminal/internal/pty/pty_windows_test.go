//go:build windows

package pty

import (
	"bufio"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func processAliveWindows(pid int) bool {
	const processQueryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func TestConPTYKillTerminatesShellAndChild(t *testing.T) {
	pwsh, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not available")
	}
	script := "$c = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 60' -PassThru -WindowStyle Hidden; Write-Output ('CHILD:' + $c.Id); Start-Sleep -Seconds 60"
	p, err := Start(Options{
		Path: pwsh,
		Args: []string{"powershell.exe", "-NoProfile", "-Command", script},
		Cols: 100,
		Rows: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.Kill()
		_ = p.Close()
	})

	childPIDCh := make(chan int, 1)
	go func() {
		sc := bufio.NewScanner(p)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if idx := strings.Index(line, "CHILD:"); idx >= 0 {
				raw := strings.TrimSpace(line[idx+len("CHILD:"):])
				fields := strings.Fields(raw)
				if len(fields) > 0 {
					if pid, convErr := strconv.Atoi(fields[0]); convErr == nil && pid > 0 {
						select {
						case childPIDCh <- pid:
						default:
						}
					}
				}
			}
		}
		_, _ = io.Copy(io.Discard, p)
	}()

	var childPID int
	select {
	case childPID = <-childPIDCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for child PID")
	}

	if err := p.Kill(); err != nil {
		t.Fatalf("PTY.Kill() error = %v", err)
	}
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit after PTY.Kill()")
	}

	// Repeated Kill after exit must be safe and never touch a closed handle.
	if err := p.Kill(); err != nil {
		t.Fatalf("post-exit PTY.Kill() error = %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for processAliveWindows(childPID) {
		if time.Now().After(deadline) {
			t.Fatalf("child pid %d survived Job Object TerminateJobObject", childPID)
		}
		time.Sleep(25 * time.Millisecond)
	}

	if err := p.Close(); err != nil {
		t.Fatalf("PTY.Close() error = %v", err)
	}
	if done := p.closeDoneChan(); done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("ClosePseudoConsole did not complete")
		}
	}
}
