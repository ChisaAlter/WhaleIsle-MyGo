//go:build windows

package harness

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"whaleisle/internal/processutil"
)

func TestWindowsClassifyProcessImageResult(t *testing.T) {
	cases := []struct {
		name      string
		image     string
		openErr   error
		queryErr  error
		exitCode  func() (uint32, error)
		wantPath  string
		wantKnown bool
	}{
		{
			name:      "valid executable path",
			image:     `C:\Program Files\WhaleIsle\dsh.exe`,
			wantPath:  `C:\Program Files\WhaleIsle\dsh.exe`,
			wantKnown: true,
		},
		{
			name:      "empty image with nil errors fails closed",
			image:     "",
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "ERROR_INVALID_PARAMETER means process does not exist",
			openErr:   windows.ERROR_INVALID_PARAMETER,
			wantPath:  "",
			wantKnown: true,
		},
		{
			name:      "ERROR_ACCESS_DENIED fails closed",
			openErr:   windows.ERROR_ACCESS_DENIED,
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "unknown OpenProcess error fails closed",
			openErr:   windows.ERROR_NOT_ENOUGH_MEMORY,
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "QueryFullProcessImageName failure with exited code treats process as gone",
			queryErr:  windows.ERROR_GEN_FAILURE,
			exitCode:  func() (uint32, error) { return 0, nil },
			wantPath:  "",
			wantKnown: true,
		},
		{
			name:      "QueryFullProcessImageName failure with STILL_ACTIVE fails closed",
			queryErr:  windows.ERROR_GEN_FAILURE,
			exitCode:  func() (uint32, error) { return windowsStillActive, nil },
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "QueryFullProcessImageName failure with GetExitCodeProcess error fails closed",
			queryErr:  windows.ERROR_GEN_FAILURE,
			exitCode:  func() (uint32, error) { return 0, windows.ERROR_ACCESS_DENIED },
			wantPath:  "",
			wantKnown: false,
		},
		{
			name:      "QueryFullProcessImageName failure with nil exitCode probe fails closed",
			queryErr:  windows.ERROR_GEN_FAILURE,
			wantPath:  "",
			wantKnown: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPath, gotKnown := classifyWindowsProcessImageResult(tc.image, tc.openErr, tc.queryErr, tc.exitCode)
			if gotPath != tc.wantPath || gotKnown != tc.wantKnown {
				t.Fatalf("classifyWindowsProcessImageResult = (%q, %v), want (%q, %v)",
					gotPath, gotKnown, tc.wantPath, tc.wantKnown)
			}
		})
	}
}

func TestWindowsReapCommandUsesWaitDelay(t *testing.T) {
	cmd := windowsReapCommand(context.Background(), 12345)
	if cmd.WaitDelay != processutil.PipeGrace {
		t.Fatalf("windowsReapCommand WaitDelay = %v, want %v", cmd.WaitDelay, processutil.PipeGrace)
	}
}

func TestWindowsReapHostProcessBoundedByTimeout(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	origTimeout := windowsReapTimeout
	origCmd := windowsReapCommand
	t.Cleanup(func() {
		windowsReapTimeout = origTimeout
		windowsReapCommand = origCmd
	})

	windowsReapTimeout = 150 * time.Millisecond
	windowsReapCommand = func(ctx context.Context, _ int) *exec.Cmd {
		cmd := processutil.CommandContext(ctx, exe)
		cmd.Env = append(os.Environ(), "FAKE_DSH=hold")
		processutil.Background(cmd)
		return cmd
	}

	started := time.Now()
	err = reapHostProcess(context.Background(), 12345)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("reapHostProcess succeeded on hanging command, want timeout error")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("reapHostProcess took %s, want bounded return near %s", elapsed, windowsReapTimeout)
	}
}

func TestWindowsReapHostProcessCancelledByContext(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	origTimeout := windowsReapTimeout
	origCmd := windowsReapCommand
	t.Cleanup(func() {
		windowsReapTimeout = origTimeout
		windowsReapCommand = origCmd
	})

	windowsReapTimeout = 30 * time.Second
	windowsReapCommand = func(ctx context.Context, _ int) *exec.Cmd {
		cmd := processutil.CommandContext(ctx, exe)
		cmd.Env = append(os.Environ(), "FAKE_DSH=hold")
		processutil.Background(cmd)
		return cmd
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(120*time.Millisecond, cancel)

	started := time.Now()
	err = reapHostProcess(ctx, 12345)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("reapHostProcess succeeded after context cancel, want error")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("reapHostProcess took %s after context cancel, want prompt exit", elapsed)
	}
}

func TestWindowsReapHostProcessRespectsPreCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := reapHostProcess(ctx, 12345); !errors.Is(err, context.Canceled) {
		t.Fatalf("reapHostProcess(cancelled) = %v, want context.Canceled", err)
	}
}
