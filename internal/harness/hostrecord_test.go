package harness

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func deadChildPID(t *testing.T) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "FAKE_DSH=crash")
	_ = cmd.Run()
	if cmd.Process == nil || cmd.Process.Pid <= 0 {
		t.Fatal("failed to obtain exited child PID")
	}
	return cmd.Process.Pid
}

func startHoldChild(t *testing.T) (*exec.Cmd, <-chan error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "FAKE_DSH=hold")
	detach(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = terminate(cmd, true)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	return cmd, done
}

func TestProcessImageCurrentAndInvalidPID(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	img, known := processImage(os.Getpid())
	if !known {
		t.Fatal("processImage(os.Getpid()) returned known=false")
	}
	if !sameExecutable(img, exe) {
		t.Fatalf("processImage(os.Getpid()) = %q, want executable matching %q", img, exe)
	}
	for _, invalid := range []int{0, -1} {
		if got, ok := processImage(invalid); !ok || got != "" {
			t.Fatalf("processImage(%d) = (%q, %v), want (\"\", true)", invalid, got, ok)
		}
	}
	deadPID := deadChildPID(t)
	if got, ok := processImage(deadPID); !ok || got != "" {
		t.Fatalf("processImage(dead=%d) = (%q, %v), want (\"\", true)", deadPID, got, ok)
	}
}

func TestDetectOrphanAndReap(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("detects and reaps orphan when previous shell exited", func(t *testing.T) {
		recordPath := filepath.Join(t.TempDir(), "host-process.json")
		child, done := startHoldChild(t)
		deadShell := deadChildPID(t)

		if err := WriteHostRecord(recordPath, HostRecord{
			PID:        child.Process.Pid,
			ShellPID:   deadShell,
			Port:       47921,
			Image:      exe,
			ShellImage: exe,
		}); err != nil {
			t.Fatal(err)
		}

		rec, ok := DetectOrphan(recordPath, os.Getpid())
		if !ok || rec.PID != child.Process.Pid {
			t.Fatalf("DetectOrphan = (%+v, %v), want PID %d", rec, ok, child.Process.Pid)
		}
		if err := ReapOrphan(rec, recordPath); err != nil {
			t.Fatalf("ReapOrphan error = %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("orphaned child did not exit after ReapOrphan")
		}
		if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
			t.Fatalf("HostRecord still exists after ReapOrphan: %v", err)
		}
	})

	t.Run("protects host whose owning shell is still alive", func(t *testing.T) {
		recordPath := filepath.Join(t.TempDir(), "host-process.json")
		child, _ := startHoldChild(t)

		if err := WriteHostRecord(recordPath, HostRecord{
			PID:        child.Process.Pid,
			ShellPID:   os.Getpid(),
			Port:       47922,
			Image:      exe,
			ShellImage: exe,
		}); err != nil {
			t.Fatal(err)
		}

		// Pass a distinct self PID so DetectOrphan must verify the live shell via processImage.
		if rec, ok := DetectOrphan(recordPath, os.Getpid()+1); ok {
			t.Fatalf("DetectOrphan flagged host with live shell as orphan: %+v", rec)
		}
		if _, err := os.Stat(recordPath); err != nil {
			t.Fatalf("live host record should remain intact: %v", err)
		}
	})

	t.Run("clears stale record when host pid is gone", func(t *testing.T) {
		recordPath := filepath.Join(t.TempDir(), "host-process.json")
		deadHost := deadChildPID(t)
		deadShell := deadChildPID(t)

		if err := WriteHostRecord(recordPath, HostRecord{
			PID:        deadHost,
			ShellPID:   deadShell,
			Port:       47923,
			Image:      exe,
			ShellImage: exe,
		}); err != nil {
			t.Fatal(err)
		}

		if rec, ok := DetectOrphan(recordPath, os.Getpid()); ok {
			t.Fatalf("DetectOrphan flagged dead PID as orphan: %+v", rec)
		}
		if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
			t.Fatalf("stale record was not removed: %v", err)
		}
	})

	t.Run("clears stale record without killing unrelated image", func(t *testing.T) {
		recordPath := filepath.Join(t.TempDir(), "host-process.json")
		child, _ := startHoldChild(t)
		deadShell := deadChildPID(t)

		if err := WriteHostRecord(recordPath, HostRecord{
			PID:        child.Process.Pid,
			ShellPID:   deadShell,
			Port:       47924,
			Image:      filepath.Join(t.TempDir(), "some-other-binary"),
			ShellImage: exe,
		}); err != nil {
			t.Fatal(err)
		}

		if rec, ok := DetectOrphan(recordPath, os.Getpid()); ok {
			t.Fatalf("DetectOrphan matched mismatched executable: %+v", rec)
		}
		if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
			t.Fatalf("mismatched record was not removed: %v", err)
		}
	})

	t.Run("fails closed and preserves record and child when shell probe is unknown", func(t *testing.T) {
		recordPath := filepath.Join(t.TempDir(), "host-process.json")
		child, done := startHoldChild(t)
		const protectedShellPID = 999999

		if err := WriteHostRecord(recordPath, HostRecord{
			PID:        child.Process.Pid,
			ShellPID:   protectedShellPID,
			Port:       47925,
			Image:      exe,
			ShellImage: exe,
		}); err != nil {
			t.Fatal(err)
		}

		origLookup := processImageLookup
		t.Cleanup(func() { processImageLookup = origLookup })
		processImageLookup = func(pid int) (string, bool) {
			if pid == protectedShellPID {
				return "", false
			}
			return origLookup(pid)
		}

		if rec, ok := DetectOrphan(recordPath, os.Getpid()); ok {
			t.Fatalf("DetectOrphan flagged host with unknown shell probe as orphan: %+v", rec)
		}
		if _, err := os.Stat(recordPath); err != nil {
			t.Fatalf("HostRecord should remain intact when shell probe fails closed: %v", err)
		}
		select {
		case err := <-done:
			t.Fatalf("target child exited unexpectedly: %v", err)
		default:
		}
	})
}

func TestReapOrphanContextCancelledAbortsWithoutKilling(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(t.TempDir(), "host-process.json")
	child, done := startHoldChild(t)
	deadShell := deadChildPID(t)
	rec := HostRecord{
		PID:        child.Process.Pid,
		ShellPID:   deadShell,
		Port:       47926,
		Image:      exe,
		ShellImage: exe,
	}
	if err := WriteHostRecord(recordPath, rec); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ReapOrphanContext(ctx, rec, recordPath); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReapOrphanContext(cancelled) = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("HostRecord was removed despite cancelled reap: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("child exited despite cancelled reap: %v", err)
	default:
	}
}

func TestSupervisorStopCancelsBlockingReapOrphanBeforeFreePort(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(t.TempDir(), "host-process.json")
	child, _ := startHoldChild(t)
	deadShell := deadChildPID(t)
	if err := WriteHostRecord(recordPath, HostRecord{
		PID:        child.Process.Pid,
		ShellPID:   deadShell,
		Port:       47927,
		Image:      exe,
		ShellImage: exe,
	}); err != nil {
		t.Fatal(err)
	}

	reapStarted := make(chan struct{})
	reapCancelled := make(chan error, 1)
	var freePortCalled atomic.Bool

	origReap := reapHostProcessFunc
	origFreePort := selectFreePort
	t.Cleanup(func() {
		reapHostProcessFunc = origReap
		selectFreePort = origFreePort
	})
	reapHostProcessFunc = func(ctx context.Context, pid int) error {
		close(reapStarted)
		<-ctx.Done()
		reapCancelled <- ctx.Err()
		return ctx.Err()
	}
	selectFreePort = func(host string, port int, reserved []int) (int, error) {
		freePortCalled.Store(true)
		return origFreePort(host, port, reserved)
	}

	s := supervisorFor(t, "serve", Options{RecordPath: recordPath})
	s.Start()

	select {
	case <-reapStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("reapHostProcess was not called")
	}

	stopDone := make(chan struct{})
	go func() {
		s.Stop()
		close(stopDone)
	}()

	select {
	case err := <-reapCancelled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("reap ctx.Err() = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not cancel launchCtx during reapOrphan")
	}
	select {
	case <-stopDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not return promptly")
	}

	if freePortCalled.Load() {
		t.Fatal("Supervisor.run entered freePort after Stop cancelled reapOrphan")
	}
	if st := s.Status(); st.State != Stopped {
		t.Fatalf("Status after Stop = %v, want Stopped", st.State)
	}
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("HostRecord should remain intact when reap was cancelled: %v", err)
	}
}

func TestSupervisorCancelRecoveryCancelsBlockingReapOrphanBeforeFreePort(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(t.TempDir(), "host-process.json")
	child, _ := startHoldChild(t)
	deadShell := deadChildPID(t)
	if err := WriteHostRecord(recordPath, HostRecord{
		PID:        child.Process.Pid,
		ShellPID:   deadShell,
		Port:       47928,
		Image:      exe,
		ShellImage: exe,
	}); err != nil {
		t.Fatal(err)
	}

	reapStarted := make(chan struct{})
	reapCancelled := make(chan error, 1)
	var freePortCalled atomic.Bool

	origReap := reapHostProcessFunc
	origFreePort := selectFreePort
	t.Cleanup(func() {
		reapHostProcessFunc = origReap
		selectFreePort = origFreePort
	})
	reapHostProcessFunc = func(ctx context.Context, pid int) error {
		close(reapStarted)
		<-ctx.Done()
		reapCancelled <- ctx.Err()
		return ctx.Err()
	}
	selectFreePort = func(host string, port int, reserved []int) (int, error) {
		freePortCalled.Store(true)
		return origFreePort(host, port, reserved)
	}

	s := supervisorFor(t, "serve", Options{
		RecordPath:  recordPath,
		AutoRestart: true,
		MaxAttempts: 2,
		BaseDelay:   time.Hour,
	})
	s.mu.Lock()
	s.gen = 7
	s.recoveryActive = true
	s.setLocked(Status{State: Starting})
	s.mu.Unlock()

	runDone := make(chan struct{})
	go func() {
		s.run(7)
		close(runDone)
	}()

	select {
	case <-reapStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("reapHostProcess was not called during recovery")
	}

	st := s.CancelRecovery()
	if st.State != Failed || !st.RecoveryCancelled {
		t.Fatalf("CancelRecovery status = %+v, want Failed with RecoveryCancelled", st)
	}

	select {
	case err := <-reapCancelled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("reap ctx.Err() = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("CancelRecovery did not cancel launchCtx during reapOrphan")
	}
	select {
	case <-runDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Supervisor.run did not exit after CancelRecovery")
	}

	if freePortCalled.Load() {
		t.Fatal("Supervisor.run entered freePort after CancelRecovery cancelled reapOrphan")
	}
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("HostRecord should remain intact when recovery reap was cancelled: %v", err)
	}
}
