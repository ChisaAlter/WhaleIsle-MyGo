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

// WinExtendedPath converts p to a Win32 extended-length path (\\?\ or
// \\?\UNC\) so deep directory traversals bypass MAX_PATH limits.
func WinExtendedPath(p string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, `\\.\`) {
		return p
	}
	trimmed := strings.TrimSpace(StripExtendedPrefix(p))
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = filepath.Clean(abs)
	}
	if strings.HasPrefix(clean, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(clean, `\\`)
	}
	if len(clean) >= 2 && clean[1] == ':' {
		return `\\?\` + clean
	}
	return clean
}

// IsWithinDir reports whether candidate equals root or lies within root.
func IsWithinDir(root, candidate string) bool {
	return checkWithinDir(root, candidate, false)
}

// IsStrictlyWithinDir reports whether candidate lies strictly inside root
// without equaling root or escaping via parent segments.
func IsStrictlyWithinDir(root, candidate string) bool {
	return checkWithinDir(root, candidate, true)
}

func checkWithinDir(root, candidate string, strict bool) bool {
	r := strings.ToLower(StripExtendedPrefix(filepath.Clean(root)))
	c := strings.ToLower(StripExtendedPrefix(filepath.Clean(candidate)))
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
	in, err := windows.UTF16PtrFromString(WinExtendedPath(p))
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
		ptr, err := windows.UTF16PtrFromString(WinExtendedPath(cur))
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

func canonicalUnlinkedStat(p string) (string, os.FileInfo, error) {
	stripped := StripExtendedPrefix(strings.TrimSpace(p))
	if !filepath.IsAbs(stripped) {
		return "", nil, fmt.Errorf("path must be absolute: %s", p)
	}
	longPath := CanonicalLongPath(stripped)
	info, err := os.Lstat(longPath)
	if err != nil {
		return "", nil, err
	}
	if err := checkNoReparseAncestors(longPath); err != nil {
		return "", nil, err
	}
	resolved, err := filepath.EvalSymlinks(longPath)
	if err != nil {
		return "", nil, err
	}
	resolved = filepath.Clean(StripExtendedPrefix(resolved))
	if !strings.EqualFold(resolved, longPath) {
		return "", nil, fmt.Errorf("path resolved through link: %s -> %s", longPath, resolved)
	}
	return resolved, info, nil
}

// CanonicalUnlinkedPath verifies that p is an absolute path that exists, has no
// reparse points anywhere along itself or its ancestors (catching both symlinks
// and directory junctions), and returns its 8.3-expanded canonical path.
func CanonicalUnlinkedPath(p string) (string, error) {
	resolved, _, err := canonicalUnlinkedStat(p)
	return resolved, err
}

// CanonicalUnlinkedDir verifies CanonicalUnlinkedPath and confirms the target
// is an existing directory rather than a regular file or bare volume root.
func CanonicalUnlinkedDir(p string) (string, error) {
	resolved, info, err := canonicalUnlinkedStat(p)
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
