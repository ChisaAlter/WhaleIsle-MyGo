package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"whaleisle/internal/paths"
)

func normCredentialsDir(dir string) string {
	cleaned := filepath.Clean(strings.TrimSpace(dir))
	if cleaned == "" || cleaned == "." {
		return cleaned
	}
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = filepath.Clean(abs)
	}
	return cleaned
}

func sameCredentialsDir(a, b string) bool {
	na := normCredentialsDir(a)
	nb := normCredentialsDir(b)
	if na == "" || nb == "" || na == "." || nb == "." {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(na, nb)
	}
	return na == nb
}

func targetsIsolatedProfile(dir string, boundCanon string, boundOK bool) bool {
	if boundOK && sameCredentialsDir(dir, boundCanon) {
		return true
	}
	if ud := strings.TrimSpace(paths.UserDataDir()); ud != "" && sameCredentialsDir(dir, ud) {
		return true
	}
	if envUD := strings.TrimSpace(os.Getenv(paths.EnvUserData)); envUD != "" && sameCredentialsDir(dir, envUD) {
		return true
	}
	if pRoot := strings.TrimSpace(paths.PortableDesktopRoot()); pRoot != "" && sameCredentialsDir(dir, filepath.Join(pRoot, "data")) {
		return true
	}
	return false
}

func resolveCredentialsRoot(dir string, root *os.Root) (string, *os.Root, error) {
	if root != nil {
		if strings.TrimSpace(dir) == "" {
			dir = root.Name()
		}
		return dir, root, nil
	}
	if !paths.IsolatedDesktopRun() {
		return dir, nil, nil
	}
	boundCanon, boundRoot, _, boundOK := paths.BoundIsolatedUserData()
	if !targetsIsolatedProfile(dir, boundCanon, boundOK) {
		return dir, nil, nil
	}
	if !boundOK || boundRoot == nil {
		return "", nil, errors.New("credentials: isolated desktop bound user data handle unavailable")
	}
	return boundCanon, boundRoot, nil
}
