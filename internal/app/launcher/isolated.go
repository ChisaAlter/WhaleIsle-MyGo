package launcherctl

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/paths"
	"whaleisle/internal/product"
)

// IsolatedDesktopRun reports whether the process runs in isolated QA or portable mode.
func IsolatedDesktopRun() bool {
	return os.Getenv("WHALEISLE_ISOLATED") == "1" || PortableDesktopRoot() != ""
}

// IsolatedDesktopHidden reports whether isolated QA mode keeps windows hidden.
func IsolatedDesktopHidden() bool {
	return os.Getenv("WHALEISLE_ISOLATED") == "1" && os.Getenv("WHALEISLE_ISOLATED_VISIBLE") != "1"
}

// PrepareIsolatedDesktop configures an isolated data directory, distinct single-instance
// identity, and native runtime paths when IsolatedDesktopRun is true.
func PrepareIsolatedDesktop(setter NativePathSetter) error {
	if !IsolatedDesktopRun() {
		return nil
	}
	data := strings.TrimSpace(os.Getenv(paths.EnvUserData))
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	canonicalData, err := ValidateIsolatedUserDataDir(data, base)
	if err != nil {
		return err
	}
	data = filepath.Clean(data)
	sum := sha256.Sum256([]byte(strings.ToLower(canonicalData)))
	if setter != nil {
		setter.SetName(fmt.Sprintf("%s Isolated %x", product.Name, sum[:6]))
		setter.SetUserDataPath(filepath.Join(data, "native"))
		setter.SetCachePath(filepath.Join(data, "native", "cache"))
		setter.SetLogsPath(filepath.Join(data, "native", "logs"))
	}
	return nil
}

func sameOrInsideDir(root, target string) bool {
	a, b := filepath.Clean(root), filepath.Clean(target)
	if runtime.GOOS == "windows" {
		a = strings.ToLower(a)
		b = strings.ToLower(b)
	}
	return relContainsDir(a, b)
}

func relContainsDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func anyAncestorSameFile(targetInfo os.FileInfo, candidate string) bool {
	cur := filepath.Clean(candidate)
	for {
		if st, err := os.Stat(cur); err == nil && os.SameFile(targetInfo, st) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

type ancestorWithTail struct {
	dir  string
	tail string
	info os.FileInfo
}

func existingAncestorsWithTails(target string) []ancestorWithTail {
	cur := filepath.Clean(target)
	var tailParts []string
	var out []ancestorWithTail
	for {
		if st, err := os.Stat(cur); err == nil {
			tail := ""
			if len(tailParts) > 0 {
				rev := make([]string, len(tailParts))
				for i := range tailParts {
					rev[i] = tailParts[len(tailParts)-1-i]
				}
				tail = filepath.Join(rev...)
			}
			out = append(out, ancestorWithTail{dir: cur, tail: tail, info: st})
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		base := filepath.Base(cur)
		if base != "" && base != "." && base != string(filepath.Separator) {
			tailParts = append(tailParts, base)
		}
		cur = parent
	}
	return out
}

func toggleOneASCIIAlpha(name string) (string, bool) {
	b := []byte(name)
	for i, ch := range b {
		if ch >= 'a' && ch <= 'z' {
			b[i] = ch - ('a' - 'A')
			return string(b), true
		}
		if ch >= 'A' && ch <= 'Z' {
			b[i] = ch + ('a' - 'A')
			return string(b), true
		}
	}
	return "", false
}

func volumeIsCaseInsensitive(dir string) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	cur := filepath.Clean(dir)
	if entries, err := os.ReadDir(cur); err == nil {
		for _, entry := range entries {
			if toggled, ok := toggleOneASCIIAlpha(entry.Name()); ok {
				info1, err1 := os.Stat(filepath.Join(cur, entry.Name()))
				if err1 != nil {
					continue
				}
				info2, err2 := os.Stat(filepath.Join(cur, toggled))
				return err2 == nil && os.SameFile(info1, info2)
			}
		}
	}
	for {
		if st, err := os.Stat(cur); err == nil {
			if toggled, ok := toggleOneASCIIAlpha(filepath.Base(cur)); ok {
				parent := filepath.Dir(cur)
				if parent != cur {
					st2, err2 := os.Stat(filepath.Join(parent, toggled))
					return err2 == nil && os.SameFile(st, st2)
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return runtime.GOOS == "darwin"
}

func pathsAliasOrOverlap(installedDir, candidateDir string) bool {
	if sameOrInsideDir(installedDir, candidateDir) || sameOrInsideDir(candidateDir, installedDir) {
		return true
	}
	if instInfo, err := os.Stat(installedDir); err == nil && anyAncestorSameFile(instInfo, candidateDir) {
		return true
	}
	if candInfo, err := os.Stat(candidateDir); err == nil && anyAncestorSameFile(candInfo, installedDir) {
		return true
	}
	instAncs := existingAncestorsWithTails(installedDir)
	candAncs := existingAncestorsWithTails(candidateDir)
	for _, ia := range instAncs {
		for _, ca := range candAncs {
			if !os.SameFile(ia.info, ca.info) {
				continue
			}
			if ia.tail == "" || ca.tail == "" {
				return true
			}
			if volumeIsCaseInsensitive(ia.dir) {
				a := filepath.Join(string(filepath.Separator), strings.ToLower(ia.tail))
				b := filepath.Join(string(filepath.Separator), strings.ToLower(ca.tail))
				return relContainsDir(a, b) || relContainsDir(b, a)
			}
			return false
		}
	}
	return false
}

func pathWithinCanonicalRoot(canonicalRoot, canonicalTarget string) bool {
	canonicalRoot = filepath.Clean(canonicalRoot)
	canonicalTarget = filepath.Clean(canonicalTarget)
	if rootInfo, err := os.Stat(canonicalRoot); err == nil {
		return anyAncestorSameFile(rootInfo, canonicalTarget)
	}
	rootAncs := existingAncestorsWithTails(canonicalRoot)
	candAncs := existingAncestorsWithTails(canonicalTarget)
	for _, ra := range rootAncs {
		for _, ca := range candAncs {
			if !os.SameFile(ra.info, ca.info) {
				continue
			}
			if ra.tail == "" {
				return true
			}
			if ca.tail == "" {
				continue
			}
			return strictTailContains(ra.tail, ca.tail)
		}
	}
	return false
}

func strictTailContains(rootTail, targetTail string) bool {
	a := splitPathSegments(rootTail)
	b := splitPathSegments(targetTail)
	if len(b) < len(a) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ValidatePathWithinRoot ensures target resolves cleanly inside root (after
// evaluating symlinks and Windows junctions) and returns the canonical target.
func ValidatePathWithinRoot(target, root string) (string, error) {
	target = strings.TrimSpace(target)
	root = strings.TrimSpace(root)
	if target == "" || !filepath.IsAbs(target) {
		return "", fmt.Errorf("target path must be non-empty and absolute: %q", target)
	}
	if root == "" || !filepath.IsAbs(root) {
		return "", fmt.Errorf("root path must be non-empty and absolute: %q", root)
	}
	canonicalRoot, err := ResolveCanonicalPath(root)
	if err != nil {
		return "", fmt.Errorf("resolve root directory: %w", err)
	}
	canonicalTarget, err := ResolveCanonicalPath(target)
	if err != nil {
		return "", fmt.Errorf("resolve target path: %w", err)
	}
	if !pathWithinCanonicalRoot(canonicalRoot, canonicalTarget) {
		return "", fmt.Errorf("target path %q escapes root %q", canonicalTarget, canonicalRoot)
	}
	return canonicalTarget, nil
}

func protectedRepoAndUpstreamRoots() []string {
	var roots []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		roots = append(roots, p)
	}
	for _, envKey := range []string{"WHALEISLE_ELECTRON_SOURCE", "WHALEISLE_CURRENT_ELECTRON_SOURCE"} {
		add(os.Getenv(envKey))
	}
	addFromStart := func(startDir string) {
		if strings.TrimSpace(startDir) == "" {
			return
		}
		cur := filepath.Clean(startDir)
		for {
			_, gitErr := os.Stat(filepath.Join(cur, ".git"))
			_, modErr := os.Stat(filepath.Join(cur, "go.mod"))
			if gitErr == nil || modErr == nil {
				add(cur)
				add(filepath.Join(filepath.Dir(cur), "Deepseek-Harness-Desktop"))
				if strings.EqualFold(filepath.Base(filepath.Dir(cur)), "wt") {
					add(filepath.Join(filepath.Dir(filepath.Dir(cur)), "Deepseek-Harness-Desktop"))
				}
				break
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	if wd, err := os.Getwd(); err == nil {
		addFromStart(wd)
	}
	if exe, err := os.Executable(); err == nil {
		addFromStart(filepath.Dir(exe))
	}
	if _, srcFile, _, ok := runtime.Caller(0); ok {
		addFromStart(filepath.Dir(srcFile))
	}
	return roots
}

// ValidateIsolatedTreeClean walks an existing directory tree without following
// symlinks or junctions and rejects any link whose resolved target escapes root.
func ValidateIsolatedTreeClean(root string) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return fmt.Errorf("isolated root cannot be empty")
	}
	canonRoot, err := ResolveCanonicalPath(root)
	if err != nil {
		return fmt.Errorf("resolve isolated root %q: %w", root, err)
	}
	rootSt, err := os.Lstat(canonRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if rootSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !rootSt.IsDir() {
		return fmt.Errorf("isolated root %q must be a non-symlink directory", canonRoot)
	}
	queue := []string{canonRoot}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				continue
			}
			return readErr
		}
		for _, entry := range entries {
			entryPath := filepath.Join(dir, entry.Name())
			est, lerr := os.Lstat(entryPath)
			if lerr != nil {
				if os.IsNotExist(lerr) {
					continue
				}
				return lerr
			}
			if est.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				resolved, rerr := ResolveCanonicalPath(entryPath)
				if rerr != nil {
					return fmt.Errorf("isolated entry %q has unresolvable link target: %w", entryPath, rerr)
				}
				if !pathWithinCanonicalRoot(canonRoot, resolved) {
					return fmt.Errorf("isolated entry %q escapes root %q (resolved %q)", entryPath, canonRoot, resolved)
				}
				continue
			}
			if est.IsDir() {
				queue = append(queue, entryPath)
			}
		}
	}
	return nil
}

var (
	authoritativeUserConfigDirFn = osAuthoritativeUserConfigDir
	authoritativeUserHomeDirFn   = osAuthoritativeUserHomeDir
)

// ValidateIsolatedUserDataDir rejects empty, relative, installed-data-overlapping,
// or repository/upstream-overlapping paths.
func ValidateIsolatedUserDataDir(data, userConfigBase string) (string, error) {
	data = strings.TrimSpace(data)
	if data == "" || !filepath.IsAbs(data) {
		return "", fmt.Errorf("WHALEISLE_ISOLATED requires an absolute %s directory", paths.EnvUserData)
	}
	canonicalData, err := ResolveCanonicalPath(data)
	if err != nil {
		return "", fmt.Errorf("resolve isolated %s directory: %w", paths.EnvUserData, err)
	}

	var rawProtected []string
	if strings.TrimSpace(userConfigBase) != "" {
		rawProtected = append(rawProtected, paths.DefaultUserDataDirUnder(userConfigBase))
		recorded, err := paths.RecordedDataDirsUnder(userConfigBase)
		if err != nil {
			return "", fmt.Errorf("read data location record under config base: %w", err)
		}
		rawProtected = append(rawProtected, recorded...)
	}

	sysBase, sysErr := authoritativeUserConfigDirFn()
	if sysErr != nil {
		return "", fmt.Errorf("resolve authoritative user config directory: %w", sysErr)
	}
	if strings.TrimSpace(sysBase) == "" {
		return "", fmt.Errorf("resolve authoritative user config directory: empty path")
	}
	rawProtected = append(rawProtected, paths.DefaultUserDataDirUnder(sysBase))
	sysRecorded, recErr := paths.RecordedDataDirsUnder(sysBase)
	if recErr != nil {
		return "", fmt.Errorf("read authoritative data location record: %w", recErr)
	}
	rawProtected = append(rawProtected, sysRecorded...)

	for _, rawDir := range rawProtected {
		protDir, resolveErr := ResolveCanonicalPath(rawDir)
		if resolveErr != nil {
			protDir = filepath.Clean(rawDir)
		}
		if pathsAliasOrOverlap(protDir, canonicalData) {
			return "", fmt.Errorf("WHALEISLE_ISOLATED cannot alias or overlap the installed application's data directory")
		}
	}
	for _, rawRoot := range protectedRepoAndUpstreamRoots() {
		protDir, resolveErr := ResolveCanonicalPath(rawRoot)
		if resolveErr != nil {
			protDir = filepath.Clean(rawRoot)
		}
		if pathsAliasOrOverlap(protDir, canonicalData) {
			return "", fmt.Errorf("isolated path %q overlaps protected tree %q", canonicalData, protDir)
		}
	}
	if err := ValidateIsolatedTreeClean(canonicalData); err != nil {
		return "", err
	}
	return canonicalData, nil
}

// ValidateIsolatedOwnedPath validates an auxiliary isolated directory (such as a QA
// workspace or output directory) against installed profile dirs, filesystem/home
// roots, config bases, and protected repo/upstream trees.
func ValidateIsolatedOwnedPath(target, userConfigBase string) (string, error) {
	canonicalTarget, err := ValidateIsolatedUserDataDir(target, userConfigBase)
	if err != nil {
		return "", err
	}
	if filepath.Dir(canonicalTarget) == canonicalTarget {
		return "", fmt.Errorf("isolated path cannot be a filesystem root: %q", canonicalTarget)
	}
	sysBase, sysErr := authoritativeUserConfigDirFn()
	if sysErr != nil {
		return "", fmt.Errorf("resolve authoritative user config directory: %w", sysErr)
	}
	if strings.TrimSpace(sysBase) == "" {
		return "", fmt.Errorf("resolve authoritative user config directory: empty path")
	}
	sysHome, homeErr := authoritativeUserHomeDirFn()
	if homeErr != nil {
		return "", fmt.Errorf("resolve authoritative user home directory: %w", homeErr)
	}
	if strings.TrimSpace(sysHome) == "" {
		return "", fmt.Errorf("resolve authoritative user home directory: empty path")
	}
	nonAncestors := []string{sysBase, sysHome}
	if strings.TrimSpace(userConfigBase) != "" {
		nonAncestors = append(nonAncestors, userConfigBase)
		if homeDir, err := os.UserHomeDir(); err == nil && strings.TrimSpace(homeDir) != "" {
			nonAncestors = append(nonAncestors, homeDir)
		}
	}
	for _, rawProtected := range nonAncestors {
		protDir, resolveErr := ResolveCanonicalPath(rawProtected)
		if resolveErr != nil {
			protDir = filepath.Clean(rawProtected)
		}
		if pathWithinCanonicalRoot(canonicalTarget, protDir) {
			return "", fmt.Errorf("isolated path %q cannot equal or contain protected directory %q", canonicalTarget, protDir)
		}
	}
	return canonicalTarget, nil
}

func validateCanonicalTargetNotProtected(canonicalTarget string) error {
	var rawProtected []string
	sysBase, sysErr := authoritativeUserConfigDirFn()
	if sysErr != nil {
		return fmt.Errorf("resolve authoritative user config directory: %w", sysErr)
	}
	if strings.TrimSpace(sysBase) == "" {
		return fmt.Errorf("resolve authoritative user config directory: empty path")
	}
	sysHome, homeErr := authoritativeUserHomeDirFn()
	if homeErr != nil {
		return fmt.Errorf("resolve authoritative user home directory: %w", homeErr)
	}
	if strings.TrimSpace(sysHome) == "" {
		return fmt.Errorf("resolve authoritative user home directory: empty path")
	}
	rawProtected = append(rawProtected, paths.DefaultUserDataDirUnder(sysBase))
	sysRecorded, recErr := paths.RecordedDataDirsUnder(sysBase)
	if recErr != nil {
		return fmt.Errorf("read authoritative data location record: %w", recErr)
	}
	rawProtected = append(rawProtected, sysRecorded...)
	for _, rawDir := range rawProtected {
		protDir, resolveErr := ResolveCanonicalPath(rawDir)
		if resolveErr != nil {
			protDir = filepath.Clean(rawDir)
		}
		if pathsAliasOrOverlap(protDir, canonicalTarget) {
			return fmt.Errorf("isolated path %q cannot alias or overlap installed application data directory %q", canonicalTarget, protDir)
		}
	}
	for _, rawRoot := range protectedRepoAndUpstreamRoots() {
		protDir, resolveErr := ResolveCanonicalPath(rawRoot)
		if resolveErr != nil {
			protDir = filepath.Clean(rawRoot)
		}
		if pathsAliasOrOverlap(protDir, canonicalTarget) {
			return fmt.Errorf("isolated path %q overlaps protected tree %q", canonicalTarget, protDir)
		}
	}
	canonDir := filepath.Dir(canonicalTarget)
	if canonDir == canonicalTarget {
		return fmt.Errorf("isolated diagnostic target cannot be a filesystem root: %q", canonicalTarget)
	}
	canonSysBase, err := ResolveCanonicalPath(sysBase)
	if err != nil {
		canonSysBase = filepath.Clean(sysBase)
	}
	if pathWithinCanonicalRoot(canonicalTarget, canonSysBase) || pathWithinCanonicalRoot(canonSysBase, canonicalTarget) {
		return fmt.Errorf("isolated diagnostic path %q cannot overlap authoritative user config directory %q", canonicalTarget, canonSysBase)
	}
	canonSysHome, err := ResolveCanonicalPath(sysHome)
	if err != nil {
		canonSysHome = filepath.Clean(sysHome)
	}
	if pathWithinCanonicalRoot(canonicalTarget, canonSysHome) {
		return fmt.Errorf("isolated diagnostic path %q cannot equal or contain home directory %q", canonicalTarget, canonSysHome)
	}
	if homeSt, herr := os.Stat(canonSysHome); herr == nil {
		if dirSt, derr := os.Stat(canonDir); derr == nil && os.SameFile(homeSt, dirSt) {
			return fmt.Errorf("isolated diagnostic path %q cannot reside directly inside home directory %q", canonicalTarget, canonSysHome)
		}
	}
	if sameOrInsideDir(canonSysHome, canonDir) && sameOrInsideDir(canonDir, canonSysHome) {
		return fmt.Errorf("isolated diagnostic path %q cannot reside directly inside home directory %q", canonicalTarget, canonSysHome)
	}
	return nil
}

func validateCleanRelPath(relPath string) (string, error) {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" || filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" {
		return "", fmt.Errorf("relative isolated path must be non-empty and relative: %q", relPath)
	}
	cleanRel := filepath.Clean(filepath.FromSlash(trimmed))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) || filepath.IsAbs(cleanRel) || filepath.VolumeName(cleanRel) != "" {
		return "", fmt.Errorf("relative isolated path escapes root: %q", relPath)
	}
	return cleanRel, nil
}

func openVerifiedRootHandle(dir string, create bool) (*os.Root, error) {
	lSt, lErr := os.Lstat(dir)
	if lErr != nil {
		if !os.IsNotExist(lErr) || !create {
			return nil, lErr
		}
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return nil, mkErr
		}
		lSt, lErr = os.Lstat(dir)
		if lErr != nil {
			return nil, lErr
		}
	}
	if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.IsDir() {
		return nil, fmt.Errorf("isolated root %q must be a non-symlink directory", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	rSt, rErr := root.Stat(".")
	if rErr != nil || !os.SameFile(lSt, rSt) {
		_ = root.Close()
		if rErr != nil {
			return nil, rErr
		}
		return nil, fmt.Errorf("isolated root %q changed identity while opening", dir)
	}
	return root, nil
}

// OpenIsolatedFileWithinRoot validates rootDir as an isolated owned directory and opens
// relPath inside a kernel-confined os.Root directory handle without symlink/junction escape.
func OpenIsolatedFileWithinRoot(rootDir, relPath string, flag int, perm os.FileMode) (*os.File, string, error) {
	cleanRel, err := validateCleanRelPath(relPath)
	if err != nil {
		return nil, "", err
	}
	canonicalRoot, err := ValidateIsolatedOwnedPath(rootDir, "")
	if err != nil {
		return nil, "", err
	}
	root, err := openVerifiedRootHandle(canonicalRoot, flag&os.O_CREATE != 0)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	if relDir := filepath.Dir(cleanRel); relDir != "." && relDir != "" && flag&os.O_CREATE != 0 {
		if err := root.MkdirAll(relDir, 0o755); err != nil {
			return nil, "", err
		}
	}
	f, err := root.OpenFile(cleanRel, flag, perm)
	if err != nil {
		return nil, "", err
	}
	return f, filepath.Join(canonicalRoot, cleanRel), nil
}

func prepareIsolatedDiagnosticAnchor(targetPath string) (anchorDir, cleanRel, canonicalTarget string, err error) {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return "", "", "", fmt.Errorf("isolated diagnostic target must be non-empty and absolute: %q", targetPath)
	}
	absTarget := filepath.Clean(trimmed)
	if filepath.Dir(absTarget) == absTarget {
		return "", "", "", fmt.Errorf("isolated diagnostic target cannot be a filesystem root: %q", absTarget)
	}
	if st, lerr := os.Lstat(absTarget); lerr == nil {
		if st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || st.IsDir() {
			return "", "", "", fmt.Errorf("isolated diagnostic target %q cannot be a symlink or directory", absTarget)
		}
	} else if !os.IsNotExist(lerr) {
		return "", "", "", lerr
	}
	canonicalTarget, err = ResolveCanonicalPath(absTarget)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve diagnostic path %q: %w", absTarget, err)
	}
	if err := validateCanonicalTargetNotProtected(canonicalTarget); err != nil {
		return "", "", "", err
	}
	cur := filepath.Dir(absTarget)
	for {
		st, lerr := os.Lstat(cur)
		if lerr == nil && st.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 && st.IsDir() {
			anchorDir = cur
			break
		}
		if lerr != nil && !os.IsNotExist(lerr) {
			return "", "", "", lerr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", "", "", fmt.Errorf("no clean directory anchor found for %q", absTarget)
		}
		cur = parent
	}
	rel, rerr := filepath.Rel(anchorDir, absTarget)
	if rerr != nil {
		return "", "", "", rerr
	}
	cleanRel, verr := validateCleanRelPath(rel)
	if verr != nil {
		return "", "", "", verr
	}
	return anchorDir, cleanRel, canonicalTarget, nil
}

// ValidateIsolatedDiagnosticPath verifies targetPath for isolated diagnostic output
// without touching or opening the destination path.
func ValidateIsolatedDiagnosticPath(targetPath string) (string, error) {
	_, _, canonicalTarget, err := prepareIsolatedDiagnosticAnchor(targetPath)
	return canonicalTarget, err
}

// OpenIsolatedDiagnosticFile validates targetPath against protected trees and opens it
// through a kernel-confined os.Root handle anchored at the deepest clean ancestor directory.
func OpenIsolatedDiagnosticFile(targetPath string, flag int, perm os.FileMode) (*os.File, string, error) {
	anchorDir, cleanRel, canonicalTarget, err := prepareIsolatedDiagnosticAnchor(targetPath)
	if err != nil {
		return nil, "", err
	}
	root, err := openVerifiedRootHandle(anchorDir, false)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	if relDir := filepath.Dir(cleanRel); relDir != "." && relDir != "" && flag&os.O_CREATE != 0 {
		if err := root.MkdirAll(relDir, 0o755); err != nil {
			return nil, "", err
		}
	}
	f, err := root.OpenFile(cleanRel, flag, perm)
	if err != nil {
		return nil, "", err
	}
	return f, canonicalTarget, nil
}

// ResolveCanonicalPath evaluates symlinks and NTFS junctions across existing
// path prefixes while preserving any not-yet-created suffix cleanly.
func ResolveCanonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	vol := filepath.VolumeName(abs)
	rest := abs[len(vol):]
	cur := vol
	if len(rest) > 0 && os.IsPathSeparator(rest[0]) {
		cur += string(filepath.Separator)
		rest = rest[1:]
	}
	parts := splitPathSegments(rest)
	const maxLinkHops = 40
	hops := 0
	for len(parts) > 0 {
		seg := parts[0]
		parts = parts[1:]
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, seg)
		st, lerr := os.Lstat(next)
		if lerr != nil {
			if os.IsNotExist(lerr) {
				resolvedCur, evalErr := filepath.EvalSymlinks(cur)
				if evalErr != nil {
					return "", evalErr
				}
				elems := make([]string, 0, 2+len(parts))
				elems = append(elems, resolvedCur, seg)
				elems = append(elems, parts...)
				return filepath.Clean(filepath.Join(elems...)), nil
			}
			return "", lerr
		}
		if st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			target, linkErr := os.Readlink(next)
			if linkErr == nil {
				hops++
				if hops > maxLinkHops {
					return "", os.ErrInvalid
				}
				target = stripWindowsNTPrefix(target)
				if filepath.IsAbs(target) {
					tVol := filepath.VolumeName(target)
					tRest := target[len(tVol):]
					cur = tVol
					if len(tRest) > 0 && os.IsPathSeparator(tRest[0]) {
						cur += string(filepath.Separator)
						tRest = tRest[1:]
					}
					parts = append(splitPathSegments(tRest), parts...)
				} else if len(target) > 0 && os.IsPathSeparator(target[0]) {
					cur = filepath.VolumeName(cur) + string(filepath.Separator)
					parts = append(splitPathSegments(target[1:]), parts...)
				} else {
					parts = append(splitPathSegments(target), parts...)
				}
				continue
			}
			if st.Mode()&os.ModeSymlink != 0 {
				return "", linkErr
			}
		}
		cur = next
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func splitPathSegments(raw string) []string {
	var parts []string
	start := -1
	for i := 0; i < len(raw); i++ {
		if os.IsPathSeparator(raw[i]) {
			if start >= 0 {
				parts = append(parts, raw[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		parts = append(parts, raw[start:])
	}
	return parts
}

func stripWindowsNTPrefix(target string) string {
	if len(target) >= 8 && (target[:8] == `\??\UNC\` || target[:8] == `\??\unc\`) {
		return `\\` + target[8:]
	}
	if len(target) >= 4 && target[:4] == `\??\` {
		return target[4:]
	}
	return target
}

// DesktopSystemIntegration invokes apply only when not running isolated.
func DesktopSystemIntegration(apply func() error) error {
	if IsolatedDesktopRun() {
		return nil
	}
	return apply()
}

// DesktopComponentRoots returns roots scanned for desktop components.
func DesktopComponentRoots() []string {
	if IsolatedDesktopRun() {
		return []string{paths.UserDataDir()}
	}
	return []string{paths.UserDataDir(), importer.ElectronUserDataDir()}
}
