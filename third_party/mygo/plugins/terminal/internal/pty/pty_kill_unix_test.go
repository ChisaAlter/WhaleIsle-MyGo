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
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(childPID, syscall.SIGKILL)
			t.Fatalf("child pid %d still alive after PTY.Kill() (err=%v)", childPID, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
