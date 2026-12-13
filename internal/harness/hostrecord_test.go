package harness

import (
	"os"
	"os/exec"
	"path/filepath"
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
}
