package launcherctl

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"whaleisle/internal/config"
	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/paths"
	"whaleisle/internal/product"
)

// IsolatedDesktopRun reports whether the process runs in isolated QA or portable mode.
func IsolatedDesktopRun() bool {
	return paths.IsolatedDesktopRun()
}

// IsolatedDesktopHidden reports whether isolated QA mode keeps windows hidden.
func IsolatedDesktopHidden() bool {
	return os.Getenv("WHALEISLE_ISOLATED") == "1" && os.Getenv("WHALEISLE_ISOLATED_VISIBLE") != "1"
}

func ensureBoundNativeDirs(profileRoot *os.Root) error {
	nativeRoot, err := stepIntoVerifiedSubdir(profileRoot, "native", true, 0o700)
	if err != nil {
		return err
	}
	defer nativeRoot.Close()
	for _, sub := range []string{"cache", "logs"} {
		r, err := stepIntoVerifiedSubdir(nativeRoot, sub, true, 0o700)
		if err != nil {
			return err
		}
		_ = r.Close()
	}
	return nil
}

// PrepareIsolatedDesktop configures an isolated data directory, distinct single-instance
// identity, and native runtime paths bound to the validated directory handle.
func PrepareIsolatedDesktop(setter NativePathSetter) error {
	if !IsolatedDesktopRun() {
		return nil
	}
	data := strings.TrimSpace(os.Getenv(paths.EnvUserData))
	if data == "" || !filepath.IsAbs(data) {
		return fmt.Errorf("WHALEISLE_ISOLATED requires an absolute %s directory", paths.EnvUserData)
	}
	absData := filepath.Clean(data)
	if filepath.Dir(absData) == absData {
		return fmt.Errorf("isolated path cannot be a filesystem root: %q", absData)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	anchorDir, tailParts, err := findDeepestCleanAnchor(absData)
	if err != nil {
		return err
	}
	anchorRoot, anchorInfo, canonAnchor, err := openAndBindAnchorRoot(anchorDir)
	if err != nil {
		return err
	}
	elems := make([]string, 0, 1+len(tailParts))
	elems = append(elems, canonAnchor)
	elems = append(elems, tailParts...)
	candidateCanon := filepath.Clean(filepath.Join(elems...))
	canonicalData, err := ValidateIsolatedUserDataDir(candidateCanon, base)
	if err != nil {
		_ = anchorRoot.Close()
		return err
	}
	if err := validateAnchorInfoNotProtected(anchorInfo, canonicalData, len(tailParts) > 0); err != nil {
		_ = anchorRoot.Close()
		return err
	}
	if afterIsolatedRootValidatedHook != nil {
		afterIsolatedRootValidatedHook()
	}
	profileRoot, err := walkVerifiedSubdirs(anchorRoot, tailParts, true, 0o700)
	if err != nil {
		return err
	}
	profileInfo, statErr := profileRoot.Stat(".")
	if statErr != nil {
		_ = profileRoot.Close()
		return statErr
	}
	if !profileInfo.IsDir() {
		_ = profileRoot.Close()
		return fmt.Errorf("isolated data path %q must be a directory", canonicalData)
	}
	if err := ensureBoundNativeDirs(profileRoot); err != nil {
		_ = profileRoot.Close()
		return err
	}
	paths.SetBoundIsolatedUserData(data, canonicalData, profileRoot, profileInfo)
	sum := sha256.Sum256([]byte(strings.ToLower(canonicalData)))
	if setter != nil {
		setter.SetName(fmt.Sprintf("%s Isolated %x", product.Name, sum[:6]))
		setter.SetUserDataPath(filepath.Join(canonicalData, "native"))
		setter.SetCachePath(filepath.Join(canonicalData, "native", "cache"))
		setter.SetLogsPath(filepath.Join(canonicalData, "native", "logs"))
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
	authoritativeUserConfigDirFn   = osAuthoritativeUserConfigDir
	authoritativeUserHomeDirFn     = osAuthoritativeUserHomeDir
	afterIsolatedRootOpenedHook    func()
	afterIsolatedRootValidatedHook func()
)

func installedAppDataDirsUnder(base string) []string {
	return []string{
		paths.DefaultUserDataDirUnder(base),
		filepath.Join(base, config.ElectronDataDirName),
	}
}

// ValidateIsolatedUserDataDir rejects empty, relative, installed-data-overlapping,
// or repository/upstream-overlapping paths (covering both MyGo and Electron profiles).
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
		rawProtected = append(rawProtected, installedAppDataDirsUnder(userConfigBase)...)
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
	rawProtected = append(rawProtected, installedAppDataDirsUnder(sysBase)...)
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

func validateAnchorInfoNotProtected(anchorInfo os.FileInfo, label string, allowHomeAncestor bool) error {
	if anchorInfo == nil {
		return nil
	}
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
	rawProtected := []string{sysBase}
	rawProtected = append(rawProtected, installedAppDataDirsUnder(sysBase)...)
	if !allowHomeAncestor {
		rawProtected = append(rawProtected, sysHome)
	}
	sysRecorded, recErr := paths.RecordedDataDirsUnder(sysBase)
	if recErr != nil {
		return fmt.Errorf("read authoritative data location record: %w", recErr)
	}
	rawProtected = append(rawProtected, sysRecorded...)
	rawProtected = append(rawProtected, protectedRepoAndUpstreamRoots()...)
	for _, rawDir := range rawProtected {
		protDir, resolveErr := ResolveCanonicalPath(rawDir)
		if resolveErr != nil {
			protDir = filepath.Clean(rawDir)
		}
		if pSt, err := os.Stat(protDir); err == nil && os.SameFile(pSt, anchorInfo) {
			return fmt.Errorf("isolated path %q aliases protected directory %q", label, protDir)
		}
	}
	return nil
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
	rawProtected = append(rawProtected, installedAppDataDirsUnder(sysBase)...)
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

func findDeepestCleanAnchor(absPath string) (string, []string, error) {
	cur := filepath.Clean(absPath)
	var reversed []string
	for {
		lSt, lErr := os.Lstat(cur)
		if lErr == nil {
			if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 && lSt.IsDir() {
				tail := make([]string, len(reversed))
				for i := range reversed {
					tail[i] = reversed[len(reversed)-1-i]
				}
				return cur, tail, nil
			}
			// Skip symlinks/junctions or regular files and anchor at a clean ancestor
			// so walkVerifiedSubdirs / verifyNoSymlinksAlongExisting rejects the traversal.
		} else if !os.IsNotExist(lErr) {
			return "", nil, lErr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", nil, fmt.Errorf("no clean non-symlink anchor directory found for %q", absPath)
		}
		reversed = append(reversed, filepath.Base(cur))
		cur = parent
	}
}

func openAndBindAnchorRoot(anchorDir string) (*os.Root, os.FileInfo, string, error) {
	root, err := os.OpenRoot(anchorDir)
	if err != nil {
		return nil, nil, "", err
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, nil, "", err
	}
	if afterIsolatedRootOpenedHook != nil {
		afterIsolatedRootOpenedHook()
	}
	lSt, lErr := os.Lstat(anchorDir)
	if lErr != nil {
		_ = root.Close()
		return nil, nil, "", fmt.Errorf("re-lstat isolated anchor %q: %w", anchorDir, lErr)
	}
	if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.IsDir() || !os.SameFile(lSt, rootInfo) {
		_ = root.Close()
		return nil, nil, "", fmt.Errorf("isolated anchor %q changed identity while opening", anchorDir)
	}
	canonAnchor, rErr := ResolveCanonicalPath(anchorDir)
	if rErr != nil {
		_ = root.Close()
		return nil, nil, "", fmt.Errorf("resolve isolated anchor %q: %w", anchorDir, rErr)
	}
	clSt, clErr := os.Lstat(canonAnchor)
	if clErr != nil {
		_ = root.Close()
		return nil, nil, "", fmt.Errorf("lstat canonical anchor %q: %w", canonAnchor, clErr)
	}
	if clSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !clSt.IsDir() {
		_ = root.Close()
		return nil, nil, "", fmt.Errorf("canonical anchor %q must be a non-symlink directory", canonAnchor)
	}
	if !os.SameFile(clSt, rootInfo) {
		_ = root.Close()
		return nil, nil, "", fmt.Errorf("isolated anchor %q diverged from canonical directory %q", anchorDir, canonAnchor)
	}
	return root, rootInfo, canonAnchor, nil
}

func stepIntoVerifiedSubdir(curRoot *os.Root, seg string, create bool, dirPerm os.FileMode) (*os.Root, error) {
	lSt, lErr := curRoot.Lstat(seg)
	if lErr != nil {
		if !os.IsNotExist(lErr) || !create {
			return nil, lErr
		}
		if mkErr := curRoot.Mkdir(seg, dirPerm); mkErr != nil && !os.IsExist(mkErr) {
			return nil, mkErr
		}
		lSt, lErr = curRoot.Lstat(seg)
		if lErr != nil {
			return nil, lErr
		}
	}
	if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.IsDir() {
		return nil, fmt.Errorf("isolated path segment %q must be a non-symlink directory", seg)
	}
	nextRoot, err := curRoot.OpenRoot(seg)
	if err != nil {
		return nil, err
	}
	nextInfo, statErr := nextRoot.Stat(".")
	if statErr != nil || !os.SameFile(lSt, nextInfo) {
		_ = nextRoot.Close()
		if statErr != nil {
			return nil, statErr
		}
		return nil, fmt.Errorf("isolated path segment %q changed identity while opening", seg)
	}
	return nextRoot, nil
}

func walkVerifiedSubdirs(startRoot *os.Root, segs []string, create bool, dirPerm os.FileMode) (*os.Root, error) {
	cur := startRoot
	for _, seg := range segs {
		next, err := stepIntoVerifiedSubdir(cur, seg, create, dirPerm)
		if err != nil {
			_ = cur.Close()
			return nil, err
		}
		_ = cur.Close()
		cur = next
	}
	return cur, nil
}

func verifyNoSymlinksAlongExisting(anchorRoot *os.Root, dirParts []string, leafName string) error {
	cur := anchorRoot
	defer func() {
		if cur != nil {
			_ = cur.Close()
		}
	}()
	for _, seg := range dirParts {
		lSt, lErr := cur.Lstat(seg)
		if lErr != nil {
			if os.IsNotExist(lErr) {
				return nil
			}
			return lErr
		}
		if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.IsDir() {
			return fmt.Errorf("isolated path segment %q cannot be a symlink or non-directory", seg)
		}
		next, err := cur.OpenRoot(seg)
		if err != nil {
			return err
		}
		nextInfo, statErr := next.Stat(".")
		if statErr != nil || !os.SameFile(lSt, nextInfo) {
			_ = next.Close()
			if statErr != nil {
				return statErr
			}
			return fmt.Errorf("isolated path segment %q changed identity while inspecting", seg)
		}
		_ = cur.Close()
		cur = next
	}
	if lSt, lErr := cur.Lstat(leafName); lErr == nil {
		if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || lSt.IsDir() {
			return fmt.Errorf("isolated diagnostic target %q cannot be a symlink or directory", leafName)
		}
	} else if !os.IsNotExist(lErr) {
		return lErr
	}
	return nil
}

func ensureLeafRegularWritable(leafRoot *os.Root, leafName string) error {
	lSt, lErr := leafRoot.Lstat(leafName)
	if lErr != nil {
		if os.IsNotExist(lErr) {
			return nil
		}
		return lErr
	}
	if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.Mode().IsRegular() {
		return fmt.Errorf("isolated target %q cannot be a symlink or non-regular file", leafName)
	}
	return nil
}

func openVerifiedRegularLeaf(leafRoot *os.Root, leafName string, flag int, perm os.FileMode) (*os.File, error) {
	if flag&os.O_CREATE != 0 {
		f, err := leafRoot.OpenFile(leafName, (flag&^os.O_TRUNC)|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, nil
		}
		if !os.IsExist(err) || flag&os.O_EXCL != 0 {
			return nil, err
		}
	}
	lSt, lErr := leafRoot.Lstat(leafName)
	if lErr != nil {
		return nil, lErr
	}
	if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.Mode().IsRegular() {
		return nil, fmt.Errorf("isolated target %q must be a non-symlink regular file", leafName)
	}
	openFlag := flag &^ (os.O_TRUNC | os.O_CREATE | os.O_EXCL)
	f, err := leafRoot.OpenFile(leafName, openFlag, perm)
	if err != nil {
		return nil, err
	}
	fSt, statErr := f.Stat()
	if statErr != nil || !fSt.Mode().IsRegular() || !os.SameFile(lSt, fSt) {
		_ = f.Close()
		if statErr != nil {
			return nil, statErr
		}
		return nil, fmt.Errorf("isolated target %q changed identity while opening", leafName)
	}
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_APPEND|os.O_TRUNC) != 0 {
		nlink, linkErr := fileHardLinkCount(f)
		if linkErr != nil {
			_ = f.Close()
			return nil, linkErr
		}
		if nlink != 1 {
			_ = f.Close()
			return nil, fmt.Errorf("isolated target %q has %d hard links; refusing write", leafName, nlink)
		}
	}
	if flag&os.O_TRUNC != 0 {
		if err := f.Truncate(0); err != nil {
			_ = f.Close()
			return nil, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

// OpenIsolatedFileWithinRoot validates rootDir as an isolated owned directory and opens
// relPath inside a kernel-confined os.Root directory handle bound directly to the validated anchor.
func OpenIsolatedFileWithinRoot(rootDir, relPath string, flag int, perm os.FileMode) (*os.File, string, error) {
	cleanRel, err := validateCleanRelPath(relPath)
	if err != nil {
		return nil, "", err
	}
	trimmedRoot := strings.TrimSpace(rootDir)
	if trimmedRoot == "" || !filepath.IsAbs(trimmedRoot) {
		return nil, "", fmt.Errorf("WHALEISLE_ISOLATED requires an absolute %s directory", paths.EnvUserData)
	}
	absRoot := filepath.Clean(trimmedRoot)
	if filepath.Dir(absRoot) == absRoot {
		return nil, "", fmt.Errorf("isolated path cannot be a filesystem root: %q", absRoot)
	}
	anchorDir, rootTailParts, err := findDeepestCleanAnchor(absRoot)
	if err != nil {
		return nil, "", err
	}
	anchorRoot, anchorInfo, canonAnchor, err := openAndBindAnchorRoot(anchorDir)
	if err != nil {
		return nil, "", err
	}
	rootElems := make([]string, 0, 1+len(rootTailParts))
	rootElems = append(rootElems, canonAnchor)
	rootElems = append(rootElems, rootTailParts...)
	canonRoot := filepath.Clean(filepath.Join(rootElems...))
	if _, err := ValidateIsolatedOwnedPath(canonRoot, ""); err != nil {
		_ = anchorRoot.Close()
		return nil, "", err
	}
	if err := validateAnchorInfoNotProtected(anchorInfo, canonRoot, len(rootTailParts) > 0); err != nil {
		_ = anchorRoot.Close()
		return nil, "", err
	}
	if afterIsolatedRootValidatedHook != nil {
		afterIsolatedRootValidatedHook()
	}
	create := flag&os.O_CREATE != 0
	profileRoot, err := walkVerifiedSubdirs(anchorRoot, rootTailParts, create, 0o700)
	if err != nil {
		return nil, "", err
	}
	var relDirParts []string
	if relDir := filepath.Dir(cleanRel); relDir != "." && relDir != "" {
		relDirParts = splitPathSegments(relDir)
	}
	leafRoot, err := walkVerifiedSubdirs(profileRoot, relDirParts, create, 0o755)
	if err != nil {
		return nil, "", err
	}
	defer leafRoot.Close()
	leafName := filepath.Base(cleanRel)
	f, err := openVerifiedRegularLeaf(leafRoot, leafName, flag, perm)
	if err != nil {
		return nil, "", err
	}
	return f, filepath.Join(canonRoot, cleanRel), nil
}

func prepareAndValidateDiagnosticAnchor(targetPath string) (*os.Root, os.FileInfo, []string, string, string, error) {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return nil, nil, nil, "", "", fmt.Errorf("isolated diagnostic target must be non-empty and absolute: %q", targetPath)
	}
	absTarget := filepath.Clean(trimmed)
	if filepath.Dir(absTarget) == absTarget {
		return nil, nil, nil, "", "", fmt.Errorf("isolated diagnostic target cannot be a filesystem root: %q", absTarget)
	}
	leafName := filepath.Base(absTarget)
	anchorDir, dirTailParts, err := findDeepestCleanAnchor(filepath.Dir(absTarget))
	if err != nil {
		return nil, nil, nil, "", "", err
	}
	anchorRoot, anchorInfo, canonAnchor, err := openAndBindAnchorRoot(anchorDir)
	if err != nil {
		return nil, nil, nil, "", "", err
	}
	elems := make([]string, 0, 2+len(dirTailParts))
	elems = append(elems, canonAnchor)
	elems = append(elems, dirTailParts...)
	elems = append(elems, leafName)
	canonicalTarget := filepath.Clean(filepath.Join(elems...))
	if err := validateCanonicalTargetNotProtected(canonicalTarget); err != nil {
		_ = anchorRoot.Close()
		return nil, nil, nil, "", "", err
	}
	if err := validateAnchorInfoNotProtected(anchorInfo, canonicalTarget, len(dirTailParts) > 0); err != nil {
		_ = anchorRoot.Close()
		return nil, nil, nil, "", "", err
	}
	return anchorRoot, anchorInfo, dirTailParts, leafName, canonicalTarget, nil
}

func openValidatedDiagnosticLeafDir(targetPath string, createDirs bool) (*os.Root, string, string, error) {
	anchorRoot, _, dirTailParts, leafName, canonicalTarget, err := prepareAndValidateDiagnosticAnchor(targetPath)
	if err != nil {
		return nil, "", "", err
	}
	if afterIsolatedRootValidatedHook != nil {
		afterIsolatedRootValidatedHook()
	}
	leafRoot, err := walkVerifiedSubdirs(anchorRoot, dirTailParts, createDirs, 0o755)
	if err != nil {
		return nil, "", "", err
	}
	if err := ensureLeafRegularWritable(leafRoot, leafName); err != nil {
		_ = leafRoot.Close()
		return nil, "", "", err
	}
	return leafRoot, leafName, canonicalTarget, nil
}

// ValidateIsolatedDiagnosticPath verifies targetPath for isolated diagnostic output
// without touching or creating directories at the destination path.
func ValidateIsolatedDiagnosticPath(targetPath string) (string, error) {
	anchorRoot, _, dirTailParts, leafName, canonicalTarget, err := prepareAndValidateDiagnosticAnchor(targetPath)
	if err != nil {
		return "", err
	}
	if err := verifyNoSymlinksAlongExisting(anchorRoot, dirTailParts, leafName); err != nil {
		return "", err
	}
	return canonicalTarget, nil
}

// OpenIsolatedDiagnosticFile validates targetPath against protected trees and opens it
// through a kernel-confined os.Root handle bound directly to the validated ancestor directory.
func OpenIsolatedDiagnosticFile(targetPath string, flag int, perm os.FileMode) (*os.File, string, error) {
	leafRoot, leafName, canonicalTarget, err := openValidatedDiagnosticLeafDir(targetPath, flag&os.O_CREATE != 0)
	if err != nil {
		return nil, "", err
	}
	defer leafRoot.Close()
	f, err := openVerifiedRegularLeaf(leafRoot, leafName, flag, perm)
	if err != nil {
		return nil, "", err
	}
	return f, canonicalTarget, nil
}

// WriteIsolatedDiagnosticFileAtomic writes data to targetPath strictly inside a validated
// kernel-confined os.Root handle using a rename-only atomic swap.
func WriteIsolatedDiagnosticFileAtomic(targetPath string, data []byte, perm os.FileMode) error {
	leafRoot, leafName, _, err := openValidatedDiagnosticLeafDir(targetPath, true)
	if err != nil {
		return err
	}
	defer leafRoot.Close()

	var suffix [8]byte
	if _, rErr := rand.Read(suffix[:]); rErr != nil {
		return rErr
	}
	tmpName := fmt.Sprintf(".%s.%d.%s.tmp", leafName, os.Getpid(), hex.EncodeToString(suffix[:]))
	f, err := leafRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = leafRoot.Remove(tmpName)
		}
	}()
	n, writeErr := f.Write(data)
	if writeErr == nil && n != len(data) {
		writeErr = io.ErrShortWrite
	}
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if renameErr := leafRoot.Rename(tmpName, leafName); renameErr != nil {
		return renameErr
	}
	removeTmp = false
	return nil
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
