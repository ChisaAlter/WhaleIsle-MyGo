//go:build windows

package harness

import (
	"context"
	"errors"
	"os/exec"
	"strconv"

	"golang.org/x/sys/windows"

	"whaleisle/internal/processutil"
)

// windowsStillActive matches Win32 STILL_ACTIVE (STATUS_PENDING = 259), which
// GetExitCodeProcess reports while a process has not exited yet.
const windowsStillActive uint32 = 259

var (
	windowsReapTimeout = taskkillTimeout
	windowsReapCommand = func(ctx context.Context, pid int) *exec.Cmd {
		kill := processutil.CommandContext(ctx, "taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
		processutil.Background(kill)
		return kill
	}
)

// processImage names the executable behind pid. A missing or exited process
// returns ("", true) so stale records are cleaned up; permission errors or
// indeterminate queries return ("", false) so DetectOrphan fails closed.
func processImage(pid int) (string, bool) {
	if pid <= 0 {
		return "", true
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return classifyWindowsProcessImageResult("", err, nil, nil)
	}
	defer windows.CloseHandle(handle)
	var name [32768]uint16
	size := uint32(len(name))
	queryErr := windows.QueryFullProcessImageName(handle, 0, &name[0], &size)
	image := ""
	if queryErr == nil {
		image = windows.UTF16ToString(name[:size])
	}
	return classifyWindowsProcessImageResult(image, nil, queryErr, func() (uint32, error) {
		var code uint32
		err := windows.GetExitCodeProcess(handle, &code)
		return code, err
	})
}

func classifyWindowsProcessImageResult(image string, openErr, queryErr error, exitCode func() (uint32, error)) (string, bool) {
	if openErr != nil {
		if errors.Is(openErr, windows.ERROR_INVALID_PARAMETER) {
			return "", true
		}
		return "", false
	}
	if queryErr == nil {
		if image != "" {
			return image, true
		}
		return "", false
	}
	if exitCode != nil {
		if code, err := exitCode(); err == nil && code != windowsStillActive {
			return "", true
		}
	}
	return "", false
}

// reapHostProcess ends the Host's process tree with the same bounded call the
// supervisor uses for a child it owns: the Host runs in a hidden console, so
// only a forced taskkill ends it.
func reapHostProcess(ctx context.Context, pid int) error {
	if pid <= 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	killCtx, cancel := context.WithTimeout(ctx, windowsReapTimeout)
	defer cancel()
	kill := windowsReapCommand(killCtx, pid)
	return kill.Run()
}
