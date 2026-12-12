package terminal

import (
	"bufio"
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal/internal/pty"
	"github.com/egoist/mygo/plugins/terminal/internal/vt"
)

func TestCloseWaitEscalatesSignalIgnoringProcessBeforeDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh trap")
	}
	proc, err := pty.Start(pty.Options{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", "trap '' HUP; echo READY; sleep 30"},
		Env:  []string{"TERM=dumb"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = proc.Kill()
		_ = proc.Close()
	})

	ready := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(proc)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "READY") {
				close(ready)
				return
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shell to install SIGHUP trap")
	}

	term := &Terminal{
		src:  proc,
		proc: proc,
		term: &vt.Terminal{},
		rs:   &vt.RenderState{},
		done: make(chan struct{}),
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := term.CloseWait(ctx); err != nil {
		t.Fatalf("CloseWait() error = %v", err)
	}
	elapsed := time.Since(start)
	select {
	case <-proc.Exited():
	default:
		t.Fatal("CloseWait returned before process exited")
	}
	if elapsed >= 2500*time.Millisecond {
		t.Fatalf("CloseWait took %v, expected kill escalation well before 3s deadline", elapsed)
	}
}

func TestStartEscalatesToKillWhenClosedInFlight(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	term := &Terminal{
		size:     gridSize{80, 24, 8, 16},
		closed:   true,
		starting: true,
		done:     make(chan struct{}),
	}
	// Exercise the pre-start check first.
	term.start(&pty.Options{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", "sleep 30"},
		Env:  []string{"TERM=dumb"},
	})
	select {
	case <-term.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("terminal.Done() did not close after aborted start")
	}

	// Exercise the in-flight race: CloseWait while start is launching.
	term2 := &Terminal{
		size:     gridSize{80, 24, 8, 16},
		starting: true,
		done:     make(chan struct{}),
	}
	go func() {
		term2.start(&pty.Options{
			Path: "/bin/sh",
			Args: []string{"sh", "-c", "trap '' HUP; sleep 30"},
			Env:  []string{"TERM=dumb"},
		})
	}()
	time.Sleep(10 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := term2.CloseWait(ctx); err != nil {
		t.Fatalf("CloseWait during start returned error: %v", err)
	}
	select {
	case <-term2.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("term2.Done() did not close after CloseWait")
	}
}
