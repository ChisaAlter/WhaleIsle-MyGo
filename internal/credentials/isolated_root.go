package credentials

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"whaleisle/internal/paths"
)

func normCredentialsDir(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(trimmed)
}

func sameCredentialsDir(a, b string) bool {
	na := normCredentialsDir(a)
	nb := normCredentialsDir(b)
	if na == "" || nb == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(na, nb)
	}
	return na == nb
}

func resolvePathWithExistingAncestor(p string) (string, error) {
	cleaned := normCredentialsDir(p)
	if cleaned == "" {
		return "", nil
	}
	var tail []string
	cur := cleaned
	for {
		lSt, lErr := os.Lstat(cur)
		if lErr == nil {
			if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				return "", fmt.Errorf("credentials: directory ancestor %q is a symlink or irregular entry", cur)
			}
			resolved, rErr := filepath.EvalSymlinks(cur)
			if rErr != nil {
				return "", rErr
			}
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(lErr, fs.ErrNotExist) {
			return "", lErr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func isolatedProfileCandidates(boundCanon string, boundOK bool) []string {
	var candidates []string
	if boundOK && strings.TrimSpace(boundCanon) != "" {
		candidates = append(candidates, boundCanon)
	}
	if ud := strings.TrimSpace(paths.UserDataDir()); ud != "" {
		candidates = append(candidates, ud)
	}
	if envUD := strings.TrimSpace(os.Getenv(paths.EnvUserData)); envUD != "" {
		candidates = append(candidates, envUD)
	}
	if pRoot := strings.TrimSpace(paths.PortableDesktopRoot()); pRoot != "" {
		candidates = append(candidates, filepath.Join(pRoot, "data"))
	}
	return candidates
}

func targetsIsolatedProfile(dir, boundCanon string, boundInfo os.FileInfo, boundOK bool) (bool, error) {
	normDir := normCredentialsDir(dir)
	if normDir == "" {
		return false, nil
	}
	candidates := isolatedProfileCandidates(boundCanon, boundOK)

	lSt, lErr := os.Lstat(normDir)
	if lErr != nil && !errors.Is(lErr, fs.ErrNotExist) {
		return false, fmt.Errorf("credentials: cannot verify directory %q in isolated mode: %w", dir, lErr)
	}
	if lErr == nil {
		if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.IsDir() {
			return false, fmt.Errorf("credentials: refusing symlink or non-directory %q in isolated mode", dir)
		}
		if boundOK && boundInfo != nil && os.SameFile(boundInfo, lSt) {
			return true, nil
		}
		for _, cand := range candidates {
			if cSt, cErr := os.Stat(normCredentialsDir(cand)); cErr == nil && os.SameFile(cSt, lSt) {
				return true, nil
			}
		}
	}

	resolvedDir, resErr := resolvePathWithExistingAncestor(normDir)
	if resErr != nil {
		return false, resErr
	}
	for _, cand := range candidates {
		if sameCredentialsDir(normDir, cand) {
			return true, nil
		}
		resolvedCand, candErr := resolvePathWithExistingAncestor(cand)
		if candErr == nil && resolvedDir != "" && resolvedCand != "" && sameCredentialsDir(resolvedDir, resolvedCand) {
			return true, nil
		}
	}
	return false, nil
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
	boundCanon, boundRoot, boundInfo, boundOK := paths.BoundIsolatedUserData()
	isIso, err := targetsIsolatedProfile(dir, boundCanon, boundInfo, boundOK)
	if err != nil {
		return "", nil, err
	}
	if !isIso {
		return dir, nil, nil
	}
	if !boundOK || boundRoot == nil {
		return "", nil, errors.New("credentials: isolated desktop bound user data handle unavailable")
	}
	return boundCanon, boundRoot, nil
}
