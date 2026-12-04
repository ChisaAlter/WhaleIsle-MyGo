//go:build windows

package launcherctl

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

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
	profileDir, err := osAuthoritativeUserHomeDir()
	if err != nil {
		return "", err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`, registry.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		if raw, _, regErr := k.GetStringValue("AppData"); regErr == nil {
			val := strings.TrimSpace(raw)
			if len(val) >= len("%USERPROFILE%") && strings.EqualFold(val[:len("%USERPROFILE%")], "%USERPROFILE%") {
				rest := val[len("%USERPROFILE%"):]
				if rest == "" {
					return profileDir, nil
				}
				if rest[0] == '\\' || rest[0] == '/' {
					return filepath.Clean(filepath.Join(profileDir, filepath.FromSlash(rest[1:]))), nil
				}
			}
			if val != "" && !strings.Contains(val, "%") && filepath.IsAbs(val) {
				return filepath.Clean(val), nil
			}
		}
	}
	return filepath.Join(profileDir, "AppData", "Roaming"), nil
}
