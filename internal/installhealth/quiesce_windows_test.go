//go:build windows

package installhealth

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"whaleisle/internal/product"
)

func buildTestHelperExe(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(dir, "fixture_proc.go")
	code := `package main

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "sock-shell":
		sockPath := os.Args[2]
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			os.Exit(10)
		}
		defer ln.Close()
		_ = os.WriteFile(os.Args[3], []byte("ready"), 0o600)
		exe, _ := os.Executable()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			data, _ := io.ReadAll(io.LimitReader(c, 1<<16))
			var msg struct {
				Args []string ` + "`json:\"args\"`" + `
			}
			if json.Unmarshal(data, &msg) == nil {
				_, _ = c.Write([]byte("ok\n"))
				_ = c.Close()
				if len(msg.Args) == 2 && msg.Args[0] == "--managed-launcher-stop" && strings.EqualFold(filepath.Clean(msg.Args[1]), filepath.Clean(exe)) {
					time.Sleep(50 * time.Millisecond)
					return
				}
			} else {
				_ = c.Close()
			}
		}
	case "stub-shell-with-child":
		child := exec.Command(os.Args[2], "sleep")
		if err := child.Start(); err != nil {
			os.Exit(11)
		}
		_ = os.WriteFile(os.Args[3], []byte(strconvItoa(child.Process.Pid)), 0o600)
		time.Sleep(5 * time.Minute)
	case "sleep":
		time.Sleep(5 * time.Minute)
	case "lock-file":
		ptr, err := syscall.UTF16PtrFromString(os.Args[2])
		if err != nil {
			os.Exit(12)
		}
		h, err := syscall.CreateFile(ptr, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			os.Exit(13)
		}
		defer syscall.CloseHandle(h)
		_ = os.WriteFile(os.Args[3], []byte("locked"), 0o600)
		_, _ = io.ReadAll(os.Stdin)
	case "grandparent-stub":
		bridge := exec.Command(os.Args[2], append([]string{"bridge"}, os.Args[3:]...)...)
		if err := bridge.Start(); err != nil {
			os.Exit(21)
		}
		time.Sleep(350 * time.Millisecond)
		os.Exit(0)
	case "bridge":
		readyFile := os.Args[2]
		outFile := os.Args[3]
		cmd := exec.Command(os.Args[4], os.Args[5:]...)
		raw, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = 99
			}
		}
		_ = os.WriteFile(outFile, append([]byte(strconvItoa(code)+"\n"), raw...), 0o600)
		_ = os.WriteFile(readyFile, []byte("done"), 0o600)
		if code != 0 {
			os.Exit(code)
		}
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "fixture_proc.exe")
	if raw, err := exec.Command("go", "build", "-o", out, src).CombinedOutput(); err != nil {
		t.Fatalf("build fixture helper: %v: %s", err, raw)
	}
	return out
}

func copyBinaryFile(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0o700); err != nil {
		t.Fatal(err)
	}
}

func waitForFile(t *testing.T, path string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(raw))
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
	return ""
}

func processAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	status, err := windows.WaitForSingleObject(h, 0)
	return err == nil && status == uint32(windows.WAIT_TIMEOUT)
}

func TestQuiesceStructLayoutAndStrictDirContainment(t *testing.T) {
	if got := unsafe.Sizeof(rmProcessInfo{}); got != 668 {
		t.Fatalf("sizeof(rmProcessInfo) = %d, want 668 to match Win32 RM_PROCESS_INFO", got)
	}
	if !isStrictlyWithinDir(`C:\Programs\WhaleIsle-MyGo`, `c:\programs\whaleisle-mygo\whaleisle.exe`) {
		t.Fatal("case-insensitive child inside root was rejected")
	}
	if isStrictlyWithinDir(`C:\Programs\WhaleIsle`, `C:\Programs\WhaleIsle2\whaleisle.exe`) {
		t.Fatal("prefix sibling directory leaked past strict containment")
	}
	if isStrictlyWithinDir(`C:\Programs\WhaleIsle`, `C:\Programs\WhaleIsle`) {
		t.Fatal("root directory itself treated as executable child")
	}
}

func TestQuiesceGracefulViaAFUnixSocket(t *testing.T) {
	work := t.TempDir()
	helper := buildTestHelperExe(t, work)

	sockDir := filepath.Join(work, "s")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	listenDir := sockDir
	if s := shortPath(sockDir); s != "" && len(s) < len(listenDir) {
		listenDir = s
	}
	t.Setenv("XDG_RUNTIME_DIR", sockDir)
	t.Setenv("TEMP", sockDir)
	t.Setenv("TMP", sockDir)
	t.Setenv("LOCALAPPDATA", sockDir)

	installRoot := filepath.Join(work, "install")
	shellExe := filepath.Join(installRoot, "whaleisle.exe")
	copyBinaryFile(t, helper, shellExe)

	sum := sha256.Sum256([]byte(product.Name))
	sockFile := fmt.Sprintf("mygo-%d-%s.sock", os.Getuid(), hex.EncodeToString(sum[:6]))
	sockPath := filepath.Join(listenDir, sockFile)
	if len(sockPath) >= 107 {
		shortRoot, err := os.MkdirTemp("", "wi-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(shortRoot) })
		sockDir = shortRoot
		listenDir = shortRoot
		sockPath = filepath.Join(listenDir, sockFile)
		t.Setenv("XDG_RUNTIME_DIR", sockDir)
		t.Setenv("TEMP", sockDir)
		t.Setenv("TMP", sockDir)
		t.Setenv("LOCALAPPDATA", sockDir)
	}
	readyFile := filepath.Join(work, "sock.ready")

	cmd := exec.Command(shellExe, "sock-shell", sockPath, readyFile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	waitForFile(t, readyFile, 5*time.Second)

	reportPath := filepath.Join(work, "quiesce-graceful.json")
	report, err := Quiesce(QuiesceOptions{
		Installation: installRoot,
		Mode:         QuiesceGraceful,
		ReportPath:   reportPath,
		InitialWait:  30 * time.Millisecond,
		GraceTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Quiesce graceful failed: %v", err)
	}
	if !report.Quiesced || !report.SignaledIPC {
		t.Fatalf("unexpected report: %+v", report)
	}
	if processAlive(uint32(cmd.Process.Pid)) {
		t.Fatal("sock-shell still running after Quiesce reported clean")
	}
	_ = cmd.Wait()
}

func TestQuiesceForceStopsOwnedTreeAndPreservesExternalLocker(t *testing.T) {
	work := t.TempDir()
	helper := buildTestHelperExe(t, work)

	sockDir := filepath.Join(work, "isolated-sock")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", sockDir)
	t.Setenv("TEMP", sockDir)
	t.Setenv("TMP", sockDir)
	t.Setenv("LOCALAPPDATA", sockDir)

	installRoot := filepath.Join(work, "install")
	shellExe := filepath.Join(installRoot, "whaleisle.exe")
	nodeExe := filepath.Join(installRoot, "runtime", "node", "node.exe")
	extExe := filepath.Join(work, "external", "locker.exe")
	copyBinaryFile(t, helper, shellExe)
	copyBinaryFile(t, helper, nodeExe)
	copyBinaryFile(t, helper, extExe)

	childPIDFile := filepath.Join(work, "child.pid")
	shellCmd := exec.Command(shellExe, "stub-shell-with-child", nodeExe, childPIDFile)
	if err := shellCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if shellCmd.Process != nil {
			_ = shellCmd.Process.Kill()
		}
		_ = shellCmd.Wait()
	}()
	rawChildPID := waitForFile(t, childPIDFile, 5*time.Second)
	childPID64, err := strconv.ParseUint(rawChildPID, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	childPID := uint32(childPID64)

	lockReady := filepath.Join(work, "lock.ready")
	extCmd := exec.Command(extExe, "lock-file", shellExe, lockReady)
	extStdin, err := extCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := extCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = extStdin.Close()
		if extCmd.Process != nil {
			_ = extCmd.Process.Kill()
		}
		_ = extCmd.Wait()
	}()
	waitForFile(t, lockReady, 5*time.Second)
	extPID := uint32(extCmd.Process.Pid)

	// Graceful mode must return ErrOwnedProcessesActive while unresponsive RoleShell lives.
	if _, err := Quiesce(QuiesceOptions{
		Installation: installRoot,
		Mode:         QuiesceGraceful,
		InitialWait:  30 * time.Millisecond,
		GraceTimeout: 350 * time.Millisecond,
	}); !errors.Is(err, ErrOwnedProcessesActive) {
		t.Fatalf("expected ErrOwnedProcessesActive, got %v", err)
	}

	// Force mode must retire shell and child inside installRoot without harming external locker.
	forceReportPath := filepath.Join(work, "force-report.json")
	if _, err := Quiesce(QuiesceOptions{
		Installation:  installRoot,
		Mode:          QuiesceForce,
		ReportPath:    forceReportPath,
		InitialWait:   30 * time.Millisecond,
		TerminateWait: 3 * time.Second,
		ShellStopWait: 100 * time.Millisecond,
	}); err != nil {
		t.Fatalf("Quiesce force failed: %v", err)
	}
	_ = shellCmd.Wait()
	if processAlive(uint32(shellCmd.Process.Pid)) || processAlive(childPID) {
		t.Fatal("owned shell or child remained alive after Quiesce force")
	}
	if !processAlive(extPID) {
		t.Fatal("Quiesce force terminated process outside installation root")
	}

	// DiagnoseLocks must report the external locker without killing it.
	lockReportPath := filepath.Join(work, "locks.json")
	summaryPath := filepath.Join(work, "locks.utf16.txt")
	lockReport, err := DiagnoseLocks(installRoot, lockReportPath, summaryPath)
	if err != nil {
		t.Fatalf("DiagnoseLocks failed: %v", err)
	}
	foundExternal := false
	for _, holder := range lockReport.Holders {
		if holder.PID == extPID {
			foundExternal = true
			if holder.Owned {
				t.Fatalf("external locker flagged as owned: %+v", holder)
			}
		}
	}
	if !foundExternal {
		t.Fatalf("DiagnoseLocks missed external locker pid=%d in %+v", extPID, lockReport.Holders)
	}
	if !processAlive(extPID) {
		t.Fatal("DiagnoseLocks killed external locker")
	}

	rawSummary, err := os.ReadFile(summaryPath)
	if err != nil || len(rawSummary) < 4 || len(rawSummary)%2 != 0 {
		t.Fatalf("unexpected UTF-16LE summary bytes: len=%d err=%v", len(rawSummary), err)
	}
	if rawSummary[0] == 0xFF && rawSummary[1] == 0xFE {
		t.Fatal("UTF-16LE summary unexpectedly contains BOM")
	}
	units := make([]uint16, len(rawSummary)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(rawSummary[i*2:])
	}
	summaryText := strings.TrimSpace(string(utf16.Decode(units)))
	if !strings.Contains(summaryText, fmt.Sprintf("PID %d", extPID)) {
		t.Fatalf("summary text %q did not include external locker PID %d", summaryText, extPID)
	}

	_ = extStdin.Close()
	_ = extCmd.Wait()
}

func TestQuiesceAncestorStubVsDirectParentViaIntegrationCLI(t *testing.T) {
	work := t.TempDir()
	helper := buildTestHelperExe(t, work)
	integrationExe := filepath.Join(work, "whaleisle-integration.exe")
	if raw, err := exec.Command("go", "build", "-ldflags", "-H windowsgui", "-o", integrationExe, "../../cmd/whaleisle-integration").CombinedOutput(); err != nil {
		t.Fatalf("build whaleisle-integration: %v: %s", err, raw)
	}

	installRoot := filepath.Join(work, "install")
	uninstStub := filepath.Join(installRoot, "Uninstall.exe")
	bridgeExe := filepath.Join(work, "outside", "au.exe")
	copyBinaryFile(t, helper, uninstStub)
	copyBinaryFile(t, helper, bridgeExe)

	// Case 1: Exiting grandparent stub (depth >= 2) drains cleanly and returns exit 0.
	readyGP := filepath.Join(work, "gp.ready")
	outGP := filepath.Join(work, "gp.out")
	repGP := filepath.Join(work, "gp-report.json")
	gpCmd := exec.Command(uninstStub, "grandparent-stub", bridgeExe, readyGP, outGP, integrationExe, "--quiesce-installation", installRoot, "graceful", repGP)
	if err := gpCmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, readyGP, 10*time.Second)
	_ = gpCmd.Wait()
	codeLine, _, _ := strings.Cut(waitForFile(t, outGP, 2*time.Second), "\n")
	if strings.TrimSpace(codeLine) != "0" {
		rawRep, _ := os.ReadFile(repGP)
		t.Fatalf("grandparent stub quiesce exited %q, want 0 (report=%s)", strings.TrimSpace(codeLine), rawRep)
	}

	// Case 2: Direct parent inside installRoot is refused cleanly with exit 1.
	repDP := filepath.Join(work, "dp-report.json")
	dpCmd := exec.Command(uninstStub, "bridge", filepath.Join(work, "dp.ready"), filepath.Join(work, "dp.out"), integrationExe, "--quiesce-installation", installRoot, "graceful", repDP)
	err := dpCmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		rawRep, _ := os.ReadFile(repDP)
		t.Fatalf("direct parent quiesce exit = %v, want exit 1 (report=%s)", err, rawRep)
	}
	rawRep, err := os.ReadFile(repDP)
	if err != nil {
		t.Fatal(err)
	}
	var qr QuiesceReport
	if err := json.Unmarshal(rawRep, &qr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(qr.Error, "direct parent") {
		t.Fatalf("unexpected direct parent error: %+v", qr)
	}
}
