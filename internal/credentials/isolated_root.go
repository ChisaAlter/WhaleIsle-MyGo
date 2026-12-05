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

func normCredentialsTargetDir(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		trimmed = "."
	}
	return normCredentialsDir(trimmed)
}

func isDarwinSystemSymlinkPrefix(p string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	clean := filepath.Clean(p)
	return clean == "/tmp" || clean == "/var" || clean == "/etc"
}

func rejectUserSymlinkAncestors(cleaned string) error {
	if cleaned == "" {
		return nil
	}
	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(cleaned, vol)
	sep := string(filepath.Separator)
	var cur string
	if vol != "" {
		if strings.HasPrefix(rest, sep) {
			cur = vol + sep
			rest = strings.TrimPrefix(rest, sep)
		} else {
			cur = vol
		}
	} else if strings.HasPrefix(rest, sep) {
		cur = sep
		rest = strings.TrimPrefix(rest, sep)
	}
	checkSegment := func(p string, isFinal bool) (bool, error) {
		lSt, lErr := os.Lstat(p)
		if errors.Is(lErr, fs.ErrNotExist) {
			return false, nil
		}
		if lErr != nil {
			return false, fmt.Errorf("credentials: cannot verify directory %q in isolated mode: %w", cleaned, lErr)
		}
		if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if isDarwinSystemSymlinkPrefix(p) {
				return true, nil
			}
			return false, fmt.Errorf("credentials: refusing symlink or irregular ancestor %q in isolated mode", p)
		}
		if !lSt.IsDir() && isFinal {
			return false, fmt.Errorf("credentials: refusing non-directory %q in isolated mode", cleaned)
		}
		if !lSt.IsDir() {
			return false, fmt.Errorf("credentials: refusing non-directory ancestor %q in isolated mode", p)
		}
		return true, nil
	}
	parts := strings.Split(rest, sep)
	var nonEmpty []string
	for _, part := range parts {
		if part != "" {
			nonEmpty = append(nonEmpty, part)
		}
	}
	if cur != "" {
		cont, err := checkSegment(cur, len(nonEmpty) == 0)
		if err != nil || !cont {
			return err
		}
	}
	for idx, seg := range nonEmpty {
		if cur == "" {
			cur = seg
		} else {
			cur = filepath.Join(cur, seg)
		}
		cont, err := checkSegment(cur, idx == len(nonEmpty)-1)
		if err != nil || !cont {
			return err
		}
	}
	return nil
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
	normDir := normCredentialsTargetDir(dir)
	if normDir == "" {
		return false, nil
	}
	if err := rejectUserSymlinkAncestors(normDir); err != nil {
		return false, err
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
