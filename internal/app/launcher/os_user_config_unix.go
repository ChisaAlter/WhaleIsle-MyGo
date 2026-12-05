//go:build !windows

package launcherctl

import (
	"fmt"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

func osAuthoritativeUserHomeDir() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(u.HomeDir) == "" {
		return "", fmt.Errorf("empty home directory for current user")
	}
	return u.HomeDir, nil
}

func osAuthoritativeUserConfigDir() (string, error) {
	homeDir, err := osAuthoritativeUserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(homeDir, "Library", "Application Support"), nil
	}
	return filepath.Join(homeDir, ".config"), nil
}
