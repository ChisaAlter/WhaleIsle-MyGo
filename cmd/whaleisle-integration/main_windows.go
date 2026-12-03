//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/notifications"
	"whaleisle/internal/installhealth"
	"whaleisle/internal/paths"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "--check-installation":
		if len(os.Args) != 4 {
			os.Exit(2)
		}
		if err := installhealth.Check(os.Args[2], os.Args[3]); err != nil {
			os.Exit(1)
		}
	case "--quiesce-installation":
		if len(os.Args) < 4 || len(os.Args) > 5 {
			os.Exit(2)
		}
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
	case "--diagnose-locks":
		if len(os.Args) < 4 || len(os.Args) > 5 {
			os.Exit(2)
		}
		summary := ""
		if len(os.Args) == 5 {
			summary = os.Args[4]
		}
		if _, err := installhealth.DiagnoseLocks(os.Args[2], os.Args[3], summary); err != nil {
			os.Exit(1)
		}
	case "--remove-owned-notifications":
		if len(os.Args) != 3 {
			os.Exit(2)
		}
		target := paths.CanonicalLongPath(paths.StripExtendedPrefix(os.Args[2]))
		if !filepath.IsAbs(target) || !strings.EqualFold(filepath.Base(target), "whaleisle.exe") {
			os.Exit(2)
		}
		s := notifications.Shortcut{ProgramsDir: notifications.StartMenuProgramsDir(), Target: target}
		if err := s.UnregisterOwnedIntegration(); err != nil {
			os.Exit(1)
		}
	default:
		os.Exit(2)
	}
}
