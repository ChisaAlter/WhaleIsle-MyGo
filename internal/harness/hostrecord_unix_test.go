//go:build !windows && !darwin

package harness

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestUnixClassifyProcExeResult(t *testing.T) {
	cases := []struct {
		name      string
		target    string
		err       error
		wantPath  string
		wantKnown bool
	}{
		{
			name:      "valid executable path",
			target:    "/usr/local/bin/dsh",
			wantPath:  "/usr/local/bin/dsh",
			wantKnown: true,
		},
		{
			name:      "empty target with nil error fails closed",
			target:    "",
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "os.ErrNotExist means process is gone",
			err:       os.ErrNotExist,
			wantPath:  "",
			wantKnown: true,
		},
		{
			name:      "ENOENT PathError means process is gone",
			err:       &os.PathError{Op: "readlink", Path: "/proc/12345/exe", Err: syscall.ENOENT},
			wantPath:  "",
			wantKnown: true,
		},
		{
			name:      "ESRCH means process is gone",
			err:       &os.PathError{Op: "readlink", Path: "/proc/12345/exe", Err: syscall.ESRCH},
			wantPath:  "",
			wantKnown: true,
		},
		{
			name:      "os.ErrPermission fails closed",
			err:       os.ErrPermission,
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "EACCES fails closed",
			err:       &os.PathError{Op: "readlink", Path: "/proc/12345/exe", Err: syscall.EACCES},
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "EPERM fails closed",
			err:       &os.PathError{Op: "readlink", Path: "/proc/12345/exe", Err: syscall.EPERM},
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "unknown error fails closed",
			err:       &os.PathError{Op: "readlink", Path: "/proc/12345/exe", Err: syscall.ENOMEM},
			wantPath:  "",
			wantKnown: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPath, gotKnown := classifyUnixProcExeResult(tc.target, tc.err)
			if gotPath != tc.wantPath || gotKnown != tc.wantKnown {
				t.Fatalf("classifyUnixProcExeResult(%q, %v) = (%q, %v), want (%q, %v)",
					tc.target, tc.err, gotPath, gotKnown, tc.wantPath, tc.wantKnown)
			}
		})
	}
}

func TestUnixReapHostProcessRespectsCancelledContext(t *testing.T) {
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
