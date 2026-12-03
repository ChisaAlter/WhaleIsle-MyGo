package appuninstall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"whaleisle/internal/paths"
	"whaleisle/internal/product"
)

// These identifiers are the native NSIS contract in scripts/nsis/whaleisle.nsi.
const RegistryKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + product.AppID
const NativeMarker = "WhaleIsle-MyGo"

var ErrNotNative = errors.New("no verified current native installation; use Installed apps")

type Record struct{ DisplayName, NativeRuntime, InstallLocation, UninstallString string }
type Plan struct{ executable, current string }

func (p Plan) InstallLocation() string { return filepath.Dir(p.executable) }

func validDisplayName(name string) bool {
	switch name {
	case product.Name, product.EnglishName, "鲸屿go", "Whale Isle":
		return true
	default:
		return false
	}
}

// Resolve accepts only this running native installation and the fixed NSIS
// executable. Registry command text is compared, never parsed or executed.
func Resolve(current string, r Record) (Plan, error) {
	if r.NativeRuntime != NativeMarker || !validDisplayName(r.DisplayName) || !filepath.IsAbs(current) || !filepath.IsAbs(r.InstallLocation) {
		return Plan{}, ErrNotNative
	}
	root := paths.CanonicalLongPath(r.InstallLocation)
	currentLong := paths.CanonicalLongPath(current)
	if !strings.EqualFold(filepath.Base(currentLong), "whaleisle.exe") || !strings.EqualFold(filepath.Dir(currentLong), root) {
		return Plan{}, ErrNotNative
	}
	if len(r.UninstallString) < 2 || !strings.HasPrefix(r.UninstallString, `"`) || !strings.HasSuffix(r.UninstallString, `"`) {
		return Plan{}, ErrNotNative
	}
	rawExe := r.UninstallString[1 : len(r.UninstallString)-1]
	if strings.Contains(rawExe, `"`) || !filepath.IsAbs(rawExe) {
		return Plan{}, ErrNotNative
	}
	exe := filepath.Join(root, "Uninstall.exe")
	if !strings.EqualFold(paths.CanonicalLongPath(rawExe), exe) {
		return Plan{}, ErrNotNative
	}
	return Plan{executable: exe, current: currentLong}, nil
}

// Validate rejects symlinks/reparse-resolved paths leaving the recorded directory.
func (p Plan) Validate() error {
	if p.executable == "" {
		return ErrNotNative
	}
	for _, path := range []string{p.current, p.executable} {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return ErrNotNative
		}
		if _, err := paths.CanonicalUnlinkedPath(path); err != nil {
			return ErrNotNative
		}
	}
	return nil
}

// Launch revalidates immediately before dispatch, never supplies silent flags,
// and only reports process creation. The native NSIS confirmation remains visible.
func (p Plan) Launch(start func(string) error) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if start == nil {
		return ErrUnavailable
	}
	return start(p.executable)
}
