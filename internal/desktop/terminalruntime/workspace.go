package terminalruntime

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// ValidateWorkspaceDir verifies that root is a non-empty existing directory
// before launching a native PTY.
func ValidateWorkspaceDir(root string) error {
	if root == "" {
		return errors.New("no workspace directory")
	}
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("terminal workspace: %w", err)
	}
	if !info.IsDir() {
		return errors.New("terminal workspace is not a directory")
	}
	return nil
}

// WithVerifiedLibrary verifies the pinned native terminal runtime for target,
// pins MYGO_GHOSTTY_VT to the verified path while invoking load, and restores
// the caller's environment before returning. It never downloads or loads
// executable code itself.
func WithVerifiedLibrary(target string, extraDirs []string, load func() error) error {
	spec, err := Specification(target)
	if err != nil {
		return err
	}
	return withVerifiedLibrarySpec(spec, extraDirs, load)
}

func withVerifiedLibrarySpec(spec Spec, extraDirs []string, load func() error) error {
	dirs := make([]string, 0, len(extraDirs)+2)
	dirs = append(dirs, extraDirs...)
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, CacheDirectory(spec))
	prior, hadOverride := os.LookupEnv("MYGO_GHOSTTY_VT")
	path, err := Resolve(spec, prior, dirs)
	if err != nil {
		log.Printf("[terminalruntime] resolve %s failed (target=%s override=%v dirs=%v): %v", spec.Name, spec.Target, prior != "", dirs, err)
		return err
	}
	// Pin this verified path for load: even a removed file cannot fall through
	// to MyGo's development downloader. Restore the caller's environment afterwards.
	if err := os.Setenv("MYGO_GHOSTTY_VT", path); err != nil {
		return err
	}
	defer func() {
		if hadOverride {
			_ = os.Setenv("MYGO_GHOSTTY_VT", prior)
		} else {
			_ = os.Unsetenv("MYGO_GHOSTTY_VT")
		}
	}()
	if load == nil {
		return nil
	}
	if err := load(); err != nil {
		log.Printf("[terminalruntime] load %s failed (target=%s path=%q): %v", spec.Name, spec.Target, path, err)
		return err
	}
	return nil
}
