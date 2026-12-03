//go:build !windows

package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// StripExtendedPrefix is a no-op outside Windows.
func StripExtendedPrefix(p string) string {
	return p
}

// CanonicalLongPath returns the cleaned path on non-Windows platforms.
func CanonicalLongPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(trimmed)
}

// CanonicalUnlinkedPath rejects symlinks along an existing path.
func CanonicalUnlinkedPath(p string) (string, error) {
	if !filepath.IsAbs(strings.TrimSpace(p)) {
		return "", fmt.Errorf("path must be absolute: %s", p)
	}
	clean := CanonicalLongPath(p)
	if _, err := os.Lstat(clean); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", err
	}
	if resolved != clean {
		return "", fmt.Errorf("path resolved through link: %s -> %s", clean, resolved)
	}
	return resolved, nil
}

// CanonicalUnlinkedDir checks CanonicalUnlinkedPath and confirms a directory.
func CanonicalUnlinkedDir(p string) (string, error) {
	resolved, err := CanonicalUnlinkedPath(p)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", resolved)
	}
	if filepath.Dir(resolved) == resolved {
		return "", fmt.Errorf("filesystem root is not a dedicated directory: %s", resolved)
	}
	return resolved, nil
}
