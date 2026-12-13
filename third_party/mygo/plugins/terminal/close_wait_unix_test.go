//go:build darwin || linux

package terminal

import (
	"bufio"
	"context"
	"errors"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal/internal/pty"
	"github.com/egoist/mygo/plugins/terminal/internal/vt"
)

func TestCloseWaitTerminatesHangupIgnoringBackgroundProcessGroup(t *testing.T) {
	proc, childPID := startJobControlSessionWithHangupIgnoringChild(t)

	term := &Terminal{
		src:  proc,
		proc: proc,
		term: &vt.Terminal{},
		rs:   &vt.RenderState{},
		done: make(chan struct{}),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := term.CloseWait(ctx); err != nil {
		t.Fatalf("CloseWait() error = %v", err)
	}
	select {
	case <-proc.Exited():
	default:
		t.Fatal("CloseWait returned before shell exited")
	}

	waitPIDGone(t, childPID, 3*time.Second)
}

func TestCloseTerminatesHangupIgnoringBackgroundProcessGroup(t *testing.T) {
	proc, childPID := startJobControlSessionWithHangupIgnoringChild(t)

	term := &Terminal{
		src:  proc,
		proc: proc,
		term: &vt.Terminal{},
		rs:   &vt.RenderState{},
		done: make(chan struct{}),
	}

	if err := term.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case <-proc.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit after Close()")
	}

	waitPIDGone(t, childPID, 3*time.Second)
}

func startJobControlSessionWithHangupIgnoringChild(t *testing.T) (*pty.PTY, int) {
	t.Helper()
	proc, err := pty.Start(pty.Options{
		Path: "/bin/sh",
		Args: []string{"sh", "-m", "-c", `sh -c 'trap "" HUP; echo CHILD:$$; exec sleep 60 </dev/null' & sleep 60`},
		Env:  []string{"TERM=dumb"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = proc.Kill()
		_ = proc.Close()
	})

	childPIDCh := make(chan int, 1)
	go func() {
		sc := bufio.NewScanner(proc)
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
		t.Fatal("timed out waiting for background child PID")
	}

	pgid, err := syscall.Getpgid(childPID)
	if err != nil {
		t.Fatalf("Getpgid(%d) error = %v", childPID, err)
	}
	if pgid == proc.Pid() {
		t.Fatalf("expected child pid %d to run in a separate process group from shell pid %d, got pgid=%d", childPID, proc.Pid(), pgid)
	}
	return proc, childPID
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
