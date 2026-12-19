//go:build darwin

package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDarwinProcessImageSelfAndNonexistent(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	img, known := processImage(os.Getpid())
	if !known {
		t.Fatal("darwin processImage(os.Getpid()) returned known=false")
	}
	if !sameExecutable(img, exe) {
		t.Fatalf("darwin processImage(os.Getpid()) = %q, want executable matching %q", img, exe)
	}

	if got, ok := processImage(0); !ok || got != "" {
		t.Fatalf("darwin processImage(0) = (%q, %v), want (\"\", true)", got, ok)
	}
	deadPID := deadChildPID(t)
	if got, ok := processImage(deadPID); !ok || got != "" {
		t.Fatalf("darwin processImage(dead=%d) = (%q, %v), want (\"\", true)", deadPID, got, ok)
	}
}

func TestDarwinClassifyProcPidPathResult(t *testing.T) {
	cases := []struct {
		name         string
		path         string
		errno        syscall.Errno
		apiAvailable bool
		probe        func(int) error
		wantPath     string
		wantKnown    bool
	}{
		{
			name:         "valid path",
			path:         "/usr/local/bin/dsh",
			apiAvailable: true,
			wantPath:     "/usr/local/bin/dsh",
			wantKnown:    true,
		},
		{
			name:         "ESRCH means process does not exist",
			errno:        syscall.ESRCH,
			apiAvailable: true,
			wantPath:     "",
			wantKnown:    true,
		},
		{
			name:         "EPERM fails closed",
			errno:        syscall.EPERM,
			apiAvailable: true,
			wantPath:     "",
			wantKnown:    false,
		},
		{
			name:         "EACCES fails closed",
			errno:        syscall.EACCES,
			apiAvailable: true,
			wantPath:     "",
			wantKnown:    false,
		},
		{
			name:         "unknown errno fails closed",
			errno:        syscall.ENOMEM,
			apiAvailable: true,
			wantPath:     "",
			wantKnown:    false,
		},
		{
			name:         "unavailable API fails closed",
			errno:        syscall.ESRCH,
			apiAvailable: false,
			wantPath:     "",
			wantKnown:    false,
		},
		{
			name:         "zero errno with ESRCH probe treats process as gone",
			apiAvailable: true,
			probe:        func(int) error { return syscall.ESRCH },
			wantPath:     "",
			wantKnown:    true,
		},
		{
			name:         "zero errno with EPERM probe fails closed",
			apiAvailable: true,
			probe:        func(int) error { return syscall.EPERM },
			wantPath:     "",
			wantKnown:    false,
		},
		{
			name:         "zero errno with nil probe fails closed",
			apiAvailable: true,
			probe:        func(int) error { return nil },
			wantPath:     "",
			wantKnown:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPath, gotKnown := classifyDarwinProcPidPathResult(tc.path, tc.errno, tc.apiAvailable, tc.probe, 12345)
			if gotPath != tc.wantPath || gotKnown != tc.wantKnown {
				t.Fatalf("classifyDarwinProcPidPathResult = (%q, %v), want (%q, %v)", gotPath, gotKnown, tc.wantPath, tc.wantKnown)
			}
		})
	}
}

func TestDarwinDetectOrphanFindsExitedShellRecord(t *testing.T) {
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
		Port:       47931,
		Image:      exe,
		ShellImage: exe,
	}); err != nil {
		t.Fatal(err)
	}

	rec, ok := DetectOrphan(recordPath, os.Getpid())
	if !ok || rec.PID != child.Process.Pid {
		t.Fatalf("darwin DetectOrphan = (%+v, %v), want PID %d", rec, ok, child.Process.Pid)
	}
}

func TestDarwinReapHostProcessRespectsCancelledContext(t *testing.T) {
	child, done := startHoldChild(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := reapHostProcess(ctx, child.Process.Pid); !errors.Is(err, context.Canceled) {
		t.Fatalf("reapHostProcess(cancelled) = %v, want context.Canceled", err)
	}
	select {
	case err := <-done:
		t.Fatalf("child exited despite cancelled context: %v", err)
	default:
	}
}
