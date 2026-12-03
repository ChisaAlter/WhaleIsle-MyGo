package main

import (
	"os"
	"path/filepath"
	"strings"

	"whaleisle/internal/paths"
)

const managedLauncherStopFlag = "--managed-launcher-stop"

func isManagedLauncherStopRequest(args []string) bool {
	return len(args) >= 1 && args[0] == managedLauncherStopFlag
}

// Only the matching installation may accept an external launcher's stop
// request. The existing quitProtected path still owns all task confirmations.
func managedLauncherStop(args []string) bool {
	if len(args) != 2 || args[0] != managedLauncherStopFlag {
		return false
	}
	current, err := os.Executable()
	if err != nil {
		return false
	}
	return filepath.IsAbs(args[1]) && strings.EqualFold(paths.CanonicalLongPath(args[1]), paths.CanonicalLongPath(current))
}
