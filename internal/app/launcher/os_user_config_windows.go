//go:build windows

package launcherctl

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	modUserenv                          = windows.NewLazySystemDLL("userenv.dll")
	procExpandEnvironmentStringsForUser = modUserenv.NewProc("ExpandEnvironmentStringsForUserW")
)

func expandUserEnvString(tok windows.Token, src string) (string, error) {
	srcPtr, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return "", err
	}
	n := uint32(32768)
	for {
		buf := make([]uint16, n)
		r1, _, e1 := procExpandEnvironmentStringsForUser.Call(
			uintptr(tok),
			uintptr(unsafe.Pointer(srcPtr)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		if r1 == 0 {
			if errors.Is(e1, windows.ERROR_INSUFFICIENT_BUFFER) && n < 65536 {
				n *= 2
				continue
			}
			return "", e1
		}
		return syscall.UTF16ToString(buf), nil
	}
}

func osAuthoritativeUserHomeDir() (string, error) {
	dir, err := windows.GetCurrentProcessToken().GetUserProfileDirectory()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("empty user profile directory from process token")
	}
	return filepath.Clean(dir), nil
}

func osAuthoritativeUserConfigDir() (string, error) {
	tok := windows.GetCurrentProcessToken()
	profileDir, err := osAuthoritativeUserHomeDir()
	if err != nil {
		return "", err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return filepath.Join(profileDir, "AppData", "Roaming"), nil
		}
		return "", fmt.Errorf("open User Shell Folders key: %w", err)
	}
	defer k.Close()
	raw, _, regErr := k.GetStringValue("AppData")
	if regErr != nil {
		if errors.Is(regErr, registry.ErrNotExist) {
			return filepath.Join(profileDir, "AppData", "Roaming"), nil
		}
		return "", fmt.Errorf("read User Shell Folders AppData: %w", regErr)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty AppData value in User Shell Folders")
	}
	expanded, expErr := expandUserEnvString(tok, raw)
	if expErr != nil {
		return "", fmt.Errorf("expand AppData %q for token user: %w", raw, expErr)
	}
	expanded = strings.TrimSpace(expanded)
	if expanded == "" || strings.Contains(expanded, "%") || !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("resolved AppData path %q from %q is incomplete or non-absolute", expanded, raw)
	}
	return filepath.Clean(expanded), nil
}
