//go:build !windows

// Package processutil configures non-interactive desktop child processes.
package processutil

import (
	"os"
	"os/exec"
)

// Background leaves non-Windows process attributes unchanged.
func Background(cmd *exec.Cmd) {}

// BackgroundTree leaves non-Windows process attributes unchanged.
func BackgroundTree(cmd *exec.Cmd) {}

// DetachedGUI prepares a child process to run from a temporary working
// directory outside the application's installation tree.
func DetachedGUI(cmd *exec.Cmd) {
	cmd.Dir = os.TempDir()
}
