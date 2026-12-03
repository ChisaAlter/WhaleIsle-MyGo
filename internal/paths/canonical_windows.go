//go:build windows

package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// StripExtendedPrefix removes Win32 extended-length prefixes (\\?\ and
// \\?\UNC\) so lexical comparisons operate on standard display paths.
func StripExtendedPrefix(p string) string {
	if len(p) >= 8 && strings.EqualFold(p[:8], `\\?\UNC\`) {
		return `\\` + p[8:]
	}
	if len(p) >= 4 && strings.EqualFold(p[:4], `\\?\`) {
		return p[4:]
	}
	return p
}

func winExtendedPath(p string) string {
	clean := filepath.Clean(StripExtendedPrefix(p))
	if len(clean) >= 2 && clean[0] == '\\' && clean[1] == '\\' {
		return `\\?\UNC\` + clean[2:]
	}
	if len(clean) >= 2 && clean[1] == ':' {
		return `\\?\` + clean
	}
	return clean
}

// CanonicalLongPath expands Windows 8.3 short components on the deepest existing
// ancestor using GetLongPathNameW without dereferencing symlinks or junctions,
// then reattaches any missing trailing segments.
func CanonicalLongPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(StripExtendedPrefix(trimmed))
	if abs, err := filepath.Abs(clean); err == nil {
		clean = filepath.Clean(abs)
	}
	cur := clean
	var tail []string
	for {
		if expanded, ok := getLongPathName(cur); ok {
			for i := len(tail) - 1; i >= 0; i-- {
				expanded = filepath.Join(expanded, tail[i])
			}
			return filepath.Clean(expanded)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func getLongPathName(p string) (string, bool) {
	in, err := windows.UTF16PtrFromString(winExtendedPath(p))
	if err != nil {
		return "", false
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetLongPathName(in, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return "", false
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetLongPathName(in, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 || int(n) >= len(buf) {
			return "", false
		}
	}
	return filepath.Clean(StripExtendedPrefix(windows.UTF16ToString(buf[:n]))), true
}

func checkNoReparseAncestors(longPath string) error {
	vol := filepath.VolumeName(longPath)
	cur := filepath.Clean(longPath)
	for {
		if cur == vol || cur == vol+string(filepath.Separator) {
			return nil
		}
		ptr, err := windows.UTF16PtrFromString(winExtendedPath(cur))
		if err != nil {
			return err
		}
		attrs, err := windows.GetFileAttributes(ptr)
		if err != nil {
			return err
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("reparse point in path: %s", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

// CanonicalUnlinkedPath verifies that p is an absolute path that exists, has no
// reparse points anywhere along itself or its ancestors (catching both symlinks
// and directory junctions), and returns its 8.3-expanded canonical path.
func CanonicalUnlinkedPath(p string) (string, error) {
	stripped := StripExtendedPrefix(strings.TrimSpace(p))
	if !filepath.IsAbs(stripped) {
		return "", fmt.Errorf("path must be absolute: %s", p)
	}
	longPath := CanonicalLongPath(stripped)
	if _, err := os.Lstat(longPath); err != nil {
		return "", err
	}
	if err := checkNoReparseAncestors(longPath); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(longPath)
	if err != nil {
		return "", err
	}
	resolved = filepath.Clean(StripExtendedPrefix(resolved))
	if !strings.EqualFold(resolved, longPath) {
		return "", fmt.Errorf("path resolved through link: %s -> %s", longPath, resolved)
	}
	return resolved, nil
}

// CanonicalUnlinkedDir verifies CanonicalUnlinkedPath and confirms the target
// is an existing directory rather than a regular file or bare volume root.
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
	if parent := filepath.Dir(resolved); parent == resolved {
		return "", fmt.Errorf("volume root is not a dedicated directory: %s", resolved)
	}
	return resolved, nil
}
