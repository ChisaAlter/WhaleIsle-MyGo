//go:build windows

package installctrl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"whaleisle/internal/paths"
)

const fsctlSetReparsePoint = 0x000900A4

// createWindowsJunction creates an NTFS directory junction directly through
// FSCTL_SET_REPARSE_POINT so no cmd.exe subprocess, Developer Mode, or
// elevated privileges are required.
func createWindowsJunction(link, target string) error {
	if strings.IndexByte(link, 0) >= 0 {
		return fmt.Errorf("create windows junction: link path contains NUL byte")
	}
	if strings.IndexByte(target, 0) >= 0 {
		return fmt.Errorf("create windows junction: target path contains NUL byte")
	}
	stripped := paths.StripExtendedPrefix(target)
	if stripped == "" {
		return fmt.Errorf("create windows junction: empty target path")
	}
	absTarget, err := filepath.Abs(stripped)
	if err != nil {
		return err
	}
	printName := filepath.Clean(paths.StripExtendedPrefix(absTarget))
	data, err := buildMountPointReparseBuffer(printName)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	_ = os.Remove(link)
	if err := os.Mkdir(link, 0o700); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(link)
		}
	}()

	name, err := syscall.UTF16PtrFromString(paths.WinExtendedPath(link))
	if err != nil {
		return err
	}
	handle, err := syscall.CreateFile(
		name,
		syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(handle)

	var returned uint32
	if err = syscall.DeviceIoControl(handle, fsctlSetReparsePoint, &data[0], uint32(len(data)), nil, 0, &returned, nil); err != nil {
		return fmt.Errorf("create windows junction: %w", err)
	}
	ok = true
	return nil
}
