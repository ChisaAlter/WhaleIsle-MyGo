//go:build darwin || linux

package pty

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const ptyKillHelperEnv = "MYGO_PTY_KILL_TEST_HELPER"

func helperEnv(mode string) []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, ptyKillHelperEnv+"=") || strings.HasPrefix(kv, "TERM=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "TERM=dumb", ptyKillHelperEnv+"="+mode)
}

// TestPTYKillChildHelper is invoked via os.Executable() by the separate process
// group tests so Linux and macOS both deterministically place a SIGHUP-immune
// child in its own process group within the PTY leader's POSIX session (macOS
// /bin/sh non-interactive `sh -m -c` does not create separate process groups).
func TestPTYKillChildHelper(t *testing.T) {
	switch os.Getenv(ptyKillHelperEnv) {
	case "child":
		signal.Ignore(syscall.SIGHUP)
		_ = syscall.Setpgid(0, 0)
		_, _ = fmt.Fprintln(os.Stdout, "READY")
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "leader":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		cmd := exec.Command(exe, "-test.run=^TestPTYKillChildHelper$")
		cmd.Env = helperEnv("child")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			os.Exit(3)
		}
		if err := cmd.Start(); err != nil {
			os.Exit(4)
		}
		ready := false
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.TrimSpace(sc.Text()) == "READY" {
				ready = true
				break
			}
		}
		if !ready {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			os.Exit(5)
		}
		_, _ = fmt.Fprintf(os.Stdout, "CHILD:%d\n", cmd.Process.Pid)
		time.Sleep(60 * time.Second)
		os.Exit(0)
	default:
		return
	}
}

func startSeparateProcessGroupHelper(t *testing.T) *PTY {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(Options{
		Path: exe,
		Args: []string{exe, "-test.run=^TestPTYKillChildHelper$"},
		Env:  helperEnv("leader"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.Kill()
		_ = p.Close()
	})
	return p
}

func TestKillTerminatesShellAndSpawnedChild(t *testing.T) {
	p, err := Start(Options{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", "sleep 60 & echo CHILD:$!; wait"},
		Env:  []string{"TERM=dumb"},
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
			if after, ok := strings.CutPrefix(line, "CHILD:"); ok {
				if pid, err := strconv.Atoi(strings.TrimSpace(after)); err == nil && pid > 0 {
					childPIDCh <- pid
					return
				}
			}
		}
	}()

	var childPID int
	select {
	case childPID = <-childPIDCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for spawned child PID")
	}

	if err := p.Kill(); err != nil {
		t.Fatalf("PTY.Kill() error = %v", err)
	}
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit after PTY.Kill()")
	}

	// Verify the spawned child process was also terminated by process-group kill.
	waitPIDGone(t, childPID, 3*time.Second)
}

func TestKillTerminatesSeparateProcessGroupUnderJobControl(t *testing.T) {
	p := startSeparateProcessGroupHelper(t)

	childPID := waitForChildPID(t, p)
	pgid, err := syscall.Getpgid(childPID)
	if err != nil {
		t.Fatalf("Getpgid(%d) error = %v", childPID, err)
	}
	if pgid == p.Pid() {
		t.Fatalf("expected child pid %d to run in a separate process group from shell pid %d, got pgid=%d", childPID, p.Pid(), pgid)
	}

	if err := p.Kill(); err != nil {
		t.Fatalf("PTY.Kill() error = %v", err)
	}
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit after PTY.Kill()")
	}

	waitPIDGone(t, childPID, 3*time.Second)

	// Calling Kill again after the session is gone must remain idempotent.
	if err := p.Kill(); err != nil {
		t.Fatalf("second PTY.Kill() after exit error = %v", err)
	}
}

func TestKillCleansUpSurvivingSessionChildAfterShellExits(t *testing.T) {
	p := startSeparateProcessGroupHelper(t)

	childPID := waitForChildPID(t, p)
	pgid, err := syscall.Getpgid(childPID)
	if err != nil {
		t.Fatalf("Getpgid(%d) error = %v", childPID, err)
	}
	if pgid == p.Pid() {
		t.Fatalf("expected child pid %d to run in a separate process group from shell pid %d, got pgid=%d", childPID, p.Pid(), pgid)
	}

	// Kill only the leader shell so the background job-control child survives in the same session.
	if err := syscall.Kill(p.Pid(), syscall.SIGKILL); err != nil {
		t.Fatalf("killing shell pid %d: %v", p.Pid(), err)
	}
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit after direct SIGKILL")
	}

	// Confirm child is still alive before PTY.Kill().
	if err := syscall.Kill(childPID, 0); err != nil {
		t.Fatalf("expected child pid %d to survive shell exit before PTY.Kill(), got err=%v", childPID, err)
	}

	if err := p.Kill(); err != nil {
		t.Fatalf("PTY.Kill() after shell exit error = %v", err)
	}
	waitPIDGone(t, childPID, 3*time.Second)
}

func waitForChildPID(t *testing.T, p *PTY) int {
	t.Helper()
	childPIDCh := make(chan int, 1)
	go func() {
		sc := bufio.NewScanner(p)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if after, ok := strings.CutPrefix(line, "CHILD:"); ok {
				if pid, err := strconv.Atoi(strings.TrimSpace(after)); err == nil && pid > 0 {
					childPIDCh <- pid
					return
				}
			}
		}
	}()
	select {
	case pid := <-childPIDCh:
		return pid
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for spawned child PID")
		return 0
	}
}

func waitPIDGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("child pid %d still alive after timeout (err=%v)", pid, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
