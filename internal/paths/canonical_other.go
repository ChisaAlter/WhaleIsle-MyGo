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

// WinExtendedPath cleans p on non-Windows platforms.
func WinExtendedPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

// IsWithinDir reports whether candidate equals root or lies within root.
func IsWithinDir(root, candidate string) bool {
	return checkWithinDir(root, candidate, false)
}

// IsStrictlyWithinDir reports whether candidate lies strictly inside root.
func IsStrictlyWithinDir(root, candidate string) bool {
	return checkWithinDir(root, candidate, true)
}

func checkWithinDir(root, candidate string, strict bool) bool {
	r := filepath.Clean(root)
	c := filepath.Clean(candidate)
	if r == "" || c == "" {
		return false
	}
	rel, err := filepath.Rel(r, c)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !strict || rel != "."
}

func canonicalUnlinkedStat(p string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(strings.TrimSpace(p)) {
		return "", nil, fmt.Errorf("path must be absolute: %s", p)
	}
	clean := CanonicalLongPath(p)
	info, err := os.Lstat(clean)
	if err != nil {
		return "", nil, err
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", nil, err
	}
	if resolved != clean {
		return "", nil, fmt.Errorf("path resolved through link: %s -> %s", clean, resolved)
	}
	return resolved, info, nil
}

// CanonicalUnlinkedPath rejects symlinks along an existing path.
func CanonicalUnlinkedPath(p string) (string, error) {
	resolved, _, err := canonicalUnlinkedStat(p)
	return resolved, err
}

// CanonicalUnlinkedDir checks CanonicalUnlinkedPath and confirms a directory.
func CanonicalUnlinkedDir(p string) (string, error) {
	resolved, info, err := canonicalUnlinkedStat(p)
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
