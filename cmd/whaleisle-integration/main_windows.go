//go:build windows

// whaleisle-integration is a standalone windowsgui installation helper embedded
// directly by the installer, never executed from a previously installed directory.
package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/notifications"
	"whaleisle/internal/installhealth"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "--check-installation" {
		if err := installhealth.Check(os.Args[2], os.Args[3]); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 4 && len(os.Args) <= 5 && os.Args[1] == "--quiesce-installation" {
		report := ""
		if len(os.Args) == 5 {
			report = os.Args[4]
		}
		_, err := installhealth.Quiesce(installhealth.QuiesceOptions{
			Installation: os.Args[2],
			Mode:         installhealth.QuiesceMode(os.Args[3]),
			ReportPath:   report,
		})
		if errors.Is(err, installhealth.ErrOwnedProcessesActive) {
			os.Exit(3)
		}
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 4 && len(os.Args) <= 5 && os.Args[1] == "--diagnose-locks" {
		summary := ""
		if len(os.Args) == 5 {
			summary = os.Args[4]
		}
		if _, err := installhealth.DiagnoseLocks(os.Args[2], os.Args[3], summary); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 3 || os.Args[1] != "--remove-owned-notifications" {
		os.Exit(2)
	}
	target := os.Args[2]
	if !filepath.IsAbs(target) || !strings.EqualFold(filepath.Base(target), "whaleisle.exe") {
		os.Exit(2)
	}
	s := notifications.Shortcut{ProgramsDir: notifications.StartMenuProgramsDir(), Target: filepath.Clean(target)}
	if err := s.UnregisterOwnedIntegration(); err != nil {
		os.Exit(1)
	}
}
