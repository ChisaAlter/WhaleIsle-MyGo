//go:build unix

package launcherctl

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"whaleisle/internal/credentials"
	"whaleisle/internal/paths"
	"whaleisle/internal/rootio"
	"whaleisle/internal/ui/i18n"
)

const (
	desktopProfileLockFileName = "lockfile"
	chromiumSingletonLockName  = "SingletonLock"
	chromiumSingletonSockName  = "SingletonSocket"
	singletonSocketProbeWait   = 250 * time.Millisecond
)

var (
	localHostnameFn = os.Hostname
	unixKillFn      = unix.Kill
)

// ClaimDesktopProfile acquires an exclusive POSIX flock lease on the active
// desktop profile lockfile and rejects profiles currently held by an active
// Electron/Chromium instance.
func ClaimDesktopProfile() (func(), error) {
	if paths.IsolatedDesktopRun() {
		canonDir, root, _, ok := paths.BoundIsolatedUserData()
		if !ok || root == nil {
			return nil, fmt.Errorf("isolated desktop profile must be prepared and bound before claiming")
		}
		return claimDesktopProfileInRoot(root, canonDir, "")
	}
	return ClaimDesktopProfileAt(paths.UserDataDir())
}

// ClaimDesktopProfileAt probes for an active Chromium SingletonLock /
// SingletonSocket and exclusively locks <profile>/lockfile via non-blocking
// flock without truncating or deleting existing lockfile contents.
func ClaimDesktopProfileAt(profile string) (func(), error) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		return nil, fmt.Errorf("desktop profile directory is required")
	}
	if err := probeChromiumSingletonAt(profile); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(profile, desktopProfileLockFileName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return lockProfileFile(f)
}

// claimDesktopProfileInRoot acquires the profile lock strictly inside a bound
// *os.Root handle, enforcing non-symlink directory traversal, handle identity
// checks, and single-hard-link regular-file checks on lockfile.
func claimDesktopProfileInRoot(root *os.Root, canonicalDir, relSubdir string) (func(), error) {
	if root == nil || strings.TrimSpace(canonicalDir) == "" {
		return nil, errors.New("bound profile root and canonical directory are required")
	}
	targetRoot := root
	targetDir := filepath.Clean(canonicalDir)
	var ownedSubdir *os.Root
	defer func() {
		if ownedSubdir != nil {
			_ = ownedSubdir.Close()
		}
	}()
	if relSubdir != "" {
		cleanRel := filepath.Clean(filepath.FromSlash(relSubdir))
		if cleanRel == "." || cleanRel == ".." || filepath.IsAbs(cleanRel) || filepath.VolumeName(cleanRel) != "" || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("invalid relative profile subdirectory %q", relSubdir)
		}
		cur := root
		for _, seg := range strings.Split(cleanRel, string(filepath.Separator)) {
			if seg == "" || seg == "." {
				continue
			}
			next, err := rootio.StepIntoVerifiedSubdir(cur, seg, true, 0o700)
			if ownedSubdir != nil {
				_ = ownedSubdir.Close()
				ownedSubdir = nil
			}
			if err != nil {
				return nil, err
			}
			ownedSubdir = next
			cur = next
		}
		targetRoot = cur
		targetDir = filepath.Join(canonicalDir, cleanRel)
	}
	tSt, err := targetRoot.Stat(".")
	if err != nil {
		return nil, err
	}
	dlSt, err := os.Lstat(targetDir)
	if err != nil {
		return nil, err
	}
	if dlSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !dlSt.IsDir() || !os.SameFile(tSt, dlSt) {
		return nil, fmt.Errorf("isolated profile directory %q diverged from bound root", targetDir)
	}
	if err := probeChromiumSingletonInRoot(targetRoot, targetDir); err != nil {
		return nil, err
	}
	f, err := rootio.OpenVerifiedExclusiveRegularLeaf(targetRoot, desktopProfileLockFileName, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return lockProfileFile(f)
}

func lockProfileFile(f *os.File) (func(), error) {
	if err := flockExclusiveNonBlocking(f); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, sharedProfileBusyError("flock busy")
		}
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			fd := int(f.Fd())
			for {
				err := unix.Flock(fd, unix.LOCK_UN)
				if !errors.Is(err, unix.EINTR) {
					break
				}
			}
			runtime.KeepAlive(f)
			_ = f.Close()
		})
	}, nil
}

func flockExclusiveNonBlocking(f *os.File) error {
	fd := int(f.Fd())
	for {
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		runtime.KeepAlive(f)
		return err
	}
}

func probeChromiumSingletonAt(profile string) error {
	if target, err := os.Readlink(filepath.Join(profile, chromiumSingletonLockName)); err == nil {
		if busyErr := evaluateSingletonLockTarget(target); busyErr != nil {
			return busyErr
		}
	}
	return probeSingletonSocketPath(filepath.Join(profile, chromiumSingletonSockName), true)
}

func probeChromiumSingletonInRoot(root *os.Root, targetDir string) error {
	if target, err := root.Readlink(chromiumSingletonLockName); err == nil {
		if busyErr := evaluateSingletonLockTarget(target); busyErr != nil {
			return busyErr
		}
	}
	lSt, err := root.Lstat(chromiumSingletonSockName)
	if err != nil {
		return nil
	}
	if lSt.Mode()&os.ModeSocket != 0 {
		return probeSingletonSocketPath(filepath.Join(targetDir, chromiumSingletonSockName), false)
	}
	return nil
}

func evaluateSingletonLockTarget(target string) error {
	host, pid, ok := parseSingletonLockTarget(target)
	if !ok {
		return nil
	}
	localHost, err := localHostnameFn()
	if err != nil || strings.TrimSpace(localHost) == "" {
		return sharedProfileBusyError(fmt.Sprintf("SingletonLock held by %s", target))
	}
	if host != localHost {
		return sharedProfileBusyError(fmt.Sprintf("SingletonLock held by remote host %s", host))
	}
	killErr := unixKillFn(pid, 0)
	if killErr == nil || errors.Is(killErr, unix.EPERM) {
		return sharedProfileBusyError(fmt.Sprintf("SingletonLock held by pid %d", pid))
	}
	return nil
}

func parseSingletonLockTarget(target string) (host string, pid int, ok bool) {
	idx := strings.LastIndexByte(target, '-')
	if idx <= 0 || idx >= len(target)-1 {
		return "", 0, false
	}
	host = target[:idx]
	parsedPID, err := strconv.Atoi(target[idx+1:])
	if err != nil || parsedPID <= 0 {
		return "", 0, false
	}
	return host, parsedPID, true
}

func probeSingletonSocketPath(socketPath string, followSymlink bool) error {
	lSt, err := os.Lstat(socketPath)
	if err != nil {
		return nil
	}
	dialTarget := socketPath
	if lSt.Mode()&os.ModeSymlink != 0 {
		if !followSymlink {
			return nil
		}
		linkTarget, readErr := os.Readlink(socketPath)
		if readErr != nil || strings.TrimSpace(linkTarget) == "" {
			return nil
		}
		if !filepath.IsAbs(linkTarget) {
			linkTarget = filepath.Join(filepath.Dir(socketPath), linkTarget)
		}
		dialTarget = linkTarget
	} else if lSt.Mode()&os.ModeSocket == 0 {
		return nil
	}
	conn, err := net.DialTimeout("unix", dialTarget, singletonSocketProbeWait)
	if err != nil {
		return nil
	}
	_ = conn.Close()
	return sharedProfileBusyError("SingletonSocket active")
}

func sharedProfileBusyError(detail string) error {
	msg := "此共享数据目录正由另一个鲸屿 MyGo / 鲸屿桌面占用，或无法取得独占访问。请先关闭其他桌面实例，或使用独立数据目录。"
	if i18n.Locale() == i18n.LocaleEN {
		msg = "This shared profile is in use by another Whale Isle MyGo / Whale Isle desktop, or exclusive access is unavailable. Close the other desktop or choose an independent data directory."
	}
	if detail != "" {
		return fmt.Errorf("%s (%s): %w", msg, detail, credentials.ErrSharedProfileBusy)
	}
	return fmt.Errorf("%s: %w", msg, credentials.ErrSharedProfileBusy)
}
