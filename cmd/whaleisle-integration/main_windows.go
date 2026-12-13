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
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) < 1 {
		return 2
	}
	switch args[0] {
	case "--check-installation":
		if len(args) != 3 {
			return 2
		}
		if err := installhealth.Check(args[1], args[2]); err != nil {
			return 1
		}
	case "--quiesce-installation":
		if len(args) < 3 || len(args) > 4 {
			return 2
		}
		report := ""
		if len(args) == 4 {
			report = args[3]
		}
		_, err := installhealth.Quiesce(installhealth.QuiesceOptions{
			Installation: args[1],
			Mode:         installhealth.QuiesceMode(args[2]),
			ReportPath:   report,
		})
		if errors.Is(err, installhealth.ErrOwnedProcessesActive) {
			return 3
		}
		if err != nil {
			return 1
		}
	case "--diagnose-locks":
		if len(args) < 3 || len(args) > 4 {
			return 2
		}
		summary := ""
		if len(args) == 4 {
			summary = args[3]
		}
		if _, err := installhealth.DiagnoseLocks(args[1], args[2], summary); err != nil {
			return 1
		}
	case "--remove-owned-notifications":
		if len(args) != 2 {
			return 2
		}
		target := paths.CanonicalLongPath(paths.StripExtendedPrefix(args[1]))
		if !filepath.IsAbs(target) || !strings.EqualFold(filepath.Base(target), "whaleisle.exe") {
			return 2
		}
		s := notifications.Shortcut{ProgramsDir: notifications.StartMenuProgramsDir(), Target: target}
		if err := s.UnregisterOwnedIntegration(); err != nil {
			return 1
		}
	default:
		return 2
	}
	return 0
}
