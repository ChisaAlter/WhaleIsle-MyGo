package workspacefs

import (
	"os"
	"path/filepath"
	"strings"
)

// ResolveLocalPresentedPath resolves a local presented file path strictly
// within root, verifying symlink containment and that the target is either a
// regular file or the workspace root directory itself (".").
func ResolveLocalPresentedPath(root, path string) (string, bool) {
	root = strings.TrimSpace(root)
	if !filepath.IsAbs(root) {
		return "", false
	}
	// Foreign-platform paths must reach Host unchanged, not become local filenames.
	if !filepath.IsAbs(path) && (strings.HasPrefix(path, `\`) || (len(path) > 1 && path[1] == ':')) {
		return "", false
	}
	full := path
	if !filepath.IsAbs(full) {
		full = filepath.Join(root, full)
	}
	rel, err := filepath.Rel(root, full)
	if err != nil || isOutsideRoot(rel) {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	realFile, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", false
	}
	realRel, err := filepath.Rel(realRoot, realFile)
	if err != nil || isOutsideRoot(realRel) {
		return "", false
	}
	info, err := os.Stat(full)
	if err != nil || (!info.Mode().IsRegular() && !(info.IsDir() && rel == ".")) {
		return "", false
	}
	if rel == "." {
		return ".", true
	}
	return filepath.ToSlash(rel), true
}

// IsRegularFile reports whether path (resolved relative to root when not
// absolute) currently exists as a regular file on the local filesystem.
func IsRegularFile(root, path string) bool {
	literal := path
	if !filepath.IsAbs(literal) {
		literal = filepath.Join(root, literal)
	}
	info, err := os.Stat(literal)
	return err == nil && info.Mode().IsRegular()
}
