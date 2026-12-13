//go:build darwin || linux

package pty

import (
	"bufio"
	"errors"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
	p, err := Start(Options{
		Path: "/bin/sh",
		Args: []string{"sh", "-m", "-c", `sh -c 'trap "" HUP; echo CHILD:$$; exec sleep 60 </dev/null' & sleep 60`},
		Env:  []string{"TERM=dumb"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.Kill()
		_ = p.Close()
	})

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
	p, err := Start(Options{
		Path: "/bin/sh",
		Args: []string{"sh", "-m", "-c", `sh -c 'trap "" HUP; echo CHILD:$$; exec sleep 60 </dev/null' & sleep 60`},
		Env:  []string{"TERM=dumb"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.Kill()
		_ = p.Close()
	})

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
