//go:build windows

package credentials

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func sharedProfileWriteSupport() error { return nil }

func acquirePrivateProfileWrite(dir string) (func(), error) { return acquireProfileWrite(dir) }

func acquirePrivateProfileWriteInRoot(dir string, root *os.Root) (func(), error) {
	return acquireProfileWriteInRoot(dir, root)
}

var heldDesktopProfiles = struct {
	sync.Mutex
	paths map[string]*desktopProfileLease
}{paths: make(map[string]*desktopProfileLease)}

type desktopProfileLease struct {
	handle windows.Handle
	refs   int
}

func profileReleaser(key string, lease *desktopProfileLease) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			heldDesktopProfiles.Lock()
			defer heldDesktopProfiles.Unlock()
			lease.refs--
			if lease.refs == 0 {
				delete(heldDesktopProfiles.paths, key)
				_ = windows.CloseHandle(lease.handle)
			}
		})
	}
}

func profileKey(dir string) string {
	path, err := filepath.Abs(dir)
	if err != nil {
		path = filepath.Clean(dir)
	}
	if canonical, err := filepath.EvalSymlinks(path); err == nil {
		path = canonical
	}
	return strings.ToLower(path)
}

func stripWinLongPathPrefix(p string) string {
	if strings.HasPrefix(p, `\\?\UNC\`) {
		return `\\` + p[8:]
	}
	if strings.HasPrefix(p, `\\?\`) {
		return p[4:]
	}
	return p
}

// ClaimDesktopProfileWriterInRoot locks <canonicalDir>/<relSubdir>/lockfile while binding
// creation and identity checks strictly through the verified *os.Root directory handle.
func ClaimDesktopProfileWriterInRoot(root *os.Root, canonicalDir, relSubdir string) (func(), error) {
	if root == nil || strings.TrimSpace(canonicalDir) == "" {
		return nil, errors.New("bound profile root and canonical directory are required")
	}
	targetRoot := root
	targetDir := filepath.Clean(canonicalDir)
	if relSubdir != "" {
		cleanRel := filepath.Clean(filepath.FromSlash(relSubdir))
		if cleanRel == "." || cleanRel == ".." || filepath.IsAbs(cleanRel) || filepath.VolumeName(cleanRel) != "" || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("invalid relative profile subdirectory %q", relSubdir)
		}
		cur := root
		var ownedCur *os.Root
		defer func() {
			if ownedCur != nil {
				_ = ownedCur.Close()
			}
		}()
		for _, seg := range strings.Split(cleanRel, string(filepath.Separator)) {
			if seg == "" || seg == "." {
				continue
			}
			lSt, lErr := cur.Lstat(seg)
			if lErr != nil {
				if !os.IsNotExist(lErr) {
					return nil, lErr
				}
				if mkErr := cur.Mkdir(seg, 0o700); mkErr != nil && !os.IsExist(mkErr) {
					return nil, mkErr
				}
				lSt, lErr = cur.Lstat(seg)
				if lErr != nil {
					return nil, lErr
				}
			}
			if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.IsDir() {
				return nil, fmt.Errorf("isolated profile segment %q must be a non-symlink directory", seg)
			}
			next, openErr := cur.OpenRoot(seg)
			if openErr != nil {
				return nil, openErr
			}
			nSt, statErr := next.Stat(".")
			if statErr != nil || !os.SameFile(lSt, nSt) {
				_ = next.Close()
				if statErr != nil {
					return nil, statErr
				}
				return nil, fmt.Errorf("isolated profile segment %q changed identity while opening", seg)
			}
			if ownedCur != nil {
				_ = ownedCur.Close()
			}
			ownedCur = next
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
	if lfSt, lfErr := targetRoot.Lstat("lockfile"); lfErr == nil {
		if lfSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lfSt.Mode().IsRegular() {
			return nil, fmt.Errorf("isolated profile lockfile in %q must be a regular non-symlink file", targetDir)
		}
	} else if !os.IsNotExist(lfErr) {
		return nil, lfErr
	}

	dirName, err := windows.UTF16PtrFromString(targetDir)
	if err != nil {
		return nil, err
	}
	dirHandle, err := windows.CreateFile(
		dirName,
		windows.FILE_LIST_DIRECTORY|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, err
	}
	var dirFI windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(dirHandle, &dirFI); err != nil {
		_ = windows.CloseHandle(dirHandle)
		return nil, err
	}
	if dirFI.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || dirFI.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		_ = windows.CloseHandle(dirHandle)
		return nil, fmt.Errorf("isolated profile directory %q cannot be a reparse point or non-directory", targetDir)
	}
	dirFile := os.NewFile(uintptr(dirHandle), targetDir)
	defer dirFile.Close()
	dirInfo, err := dirFile.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(tSt, dirInfo) {
		return nil, fmt.Errorf("isolated profile directory %q diverged from bound handle", targetDir)
	}

	ntName, err := windows.NewNTUnicodeString("lockfile")
	if err != nil {
		return nil, err
	}
	var iosb windows.IO_STATUS_BLOCK
	oa := windows.OBJECT_ATTRIBUTES{
		Length:        uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory: windows.Handle(dirFile.Fd()),
		ObjectName:    ntName,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}

	heldDesktopProfiles.Lock()
	defer heldDesktopProfiles.Unlock()
	var h windows.Handle
	err = windows.NtCreateFile(
		&h,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.SYNCHRONIZE,
		&oa,
		&iosb,
		nil,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
		windows.FILE_OPEN_IF,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT,
		0,
		0,
	)
	runtime.KeepAlive(dirFile)
	runtime.KeepAlive(ntName)
	if err != nil {
		if isProfileLockConflict(err) {
			return nil, fmt.Errorf("%w: %v", ErrSharedProfileBusy, err)
		}
		return nil, err
	}
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("query lockfile handle info: %w", err)
	}
	if fi.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("isolated profile lockfile in %q cannot be a reparse point or directory", targetDir)
	}
	if fi.NumberOfLinks != 1 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("isolated profile lockfile in %q has %d hard links; refusing lock", targetDir, fi.NumberOfLinks)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, pathErr := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if pathErr != nil || n == 0 || int(n) >= len(buf) {
		_ = windows.CloseHandle(h)
		if pathErr != nil {
			return nil, fmt.Errorf("resolve lockfile handle path: %w", pathErr)
		}
		return nil, fmt.Errorf("unexpected lockfile handle path length: %d", n)
	}
	finalLockPath := stripWinLongPathPrefix(windows.UTF16ToString(buf[:n]))
	actualParent := filepath.Dir(finalLockPath)
	adInfo, adErr := os.Stat(actualParent)
	if adErr != nil || !strings.EqualFold(filepath.Base(finalLockPath), "lockfile") || !os.SameFile(tSt, adInfo) {
		_ = windows.CloseHandle(h)
		if adErr != nil {
			return nil, fmt.Errorf("verify lockfile parent dir: %w", adErr)
		}
		return nil, fmt.Errorf("isolated profile lockfile %q opened outside bound directory %q", finalLockPath, targetDir)
	}

	key := profileKey(actualParent)
	lease := &desktopProfileLease{handle: h, refs: 1}
	heldDesktopProfiles.paths[key] = lease
	return profileReleaser(key, lease), nil
}

func isProfileLockConflict(err error) bool {
	return errors.Is(err, windows.STATUS_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// ClaimDesktopProfileWriter owns Chromium's no-share profile lockfile. The
// launcher uses this same handle for its lifetime; credential commits can then
// recognize their own lock rather than treating it as another application's.
func ClaimDesktopProfileWriter(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(filepath.Join(dir, "lockfile"))
	if err != nil {
		return nil, err
	}
	heldDesktopProfiles.Lock()
	defer heldDesktopProfiles.Unlock()
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if isProfileLockConflict(err) {
			return nil, fmt.Errorf("%w: %v", ErrSharedProfileBusy, err)
		}
		return nil, err
	}
	key := profileKey(dir)
	lease := &desktopProfileLease{handle: h, refs: 1}
	heldDesktopProfiles.paths[key] = lease
	return profileReleaser(key, lease), nil
}

func acquireProfileWrite(dir string) (func(), error) {
	key := profileKey(dir)
	heldDesktopProfiles.Lock()
	if lease := heldDesktopProfiles.paths[key]; lease != nil {
		lease.refs++
		heldDesktopProfiles.Unlock()
		return profileReleaser(key, lease), nil
	}
	heldDesktopProfiles.Unlock()
	return ClaimDesktopProfileWriter(dir)
}

func acquireProfileWriteInRoot(dir string, root *os.Root) (func(), error) {
	if root == nil {
		return acquireProfileWrite(dir)
	}
	tSt, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	dlSt, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if dlSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !dlSt.IsDir() || !os.SameFile(tSt, dlSt) {
		return nil, fmt.Errorf("isolated credentials directory %q diverged from bound root", dir)
	}
	key := profileKey(dir)
	heldDesktopProfiles.Lock()
	if lease := heldDesktopProfiles.paths[key]; lease != nil {
		lease.refs++
		heldDesktopProfiles.Unlock()
		return profileReleaser(key, lease), nil
	}
	heldDesktopProfiles.Unlock()
	return ClaimDesktopProfileWriterInRoot(root, dir, "")
}
