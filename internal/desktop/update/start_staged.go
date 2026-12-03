package update

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"whaleisle/internal/processutil"
)

// CanStartStaged reports whether this platform can hand off to this installer.
func CanStartStaged(result ApplyResult) bool {
	switch runtime.GOOS {
	case "windows":
		return strings.HasSuffix(strings.ToLower(result.Path), ".exe")
	case "darwin":
		return strings.HasSuffix(strings.ToLower(result.Path), ".dmg")
	default:
		return false
	}
}

// VerifyStaged checks platform suitability and verifies the staged installer's
// hash and byte size before tearing down the running application.
func VerifyStaged(result ApplyResult) error {
	if !CanStartStaged(result) {
		return fmt.Errorf("installer launch unsupported for this platform or file")
	}
	if result.Started {
		return fmt.Errorf("installer already started")
	}
	sum, size, err := hashFileBounded(result.Path, NativeMaxInstallerBytes)
	if err != nil {
		return err
	}
	if result.SHA256 == "" || sum != result.SHA256 || size != result.Size {
		return fmt.Errorf("staged installer changed; download and verify again")
	}
	return nil
}

// StartStaged is called only after staging/verification and lifecycle admission.
// Recheck bytes because confirmation may leave the staged file on disk for a while.
func StartStaged(result ApplyResult) (ApplyResult, error) {
	return startStaged(result, func(path string) error {
		if runtime.GOOS == "darwin" {
			// The confirmed installation opens the verified disk image in Finder.
			// The user copies the app to Applications; no privilege escalation,
			// signature bypass, or background replacement is performed here.
			return exec.Command("/usr/bin/open", path).Run()
		}
		cmd := exec.Command(path)
		processutil.DetachedGUI(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	})
}

func startStaged(result ApplyResult, start func(string) error) (ApplyResult, error) {
	if err := VerifyStaged(result); err != nil {
		return result, err
	}
	if err := start(result.Path); err != nil {
		return result, err
	}
	result.Started = true
	if runtime.GOOS == "darwin" {
		result.Message += "; disk image opened; copy Whale Isle MyGo.app to Applications to finish installation"
	} else {
		result.Message += "; installer started"
	}
	return result, nil
}
