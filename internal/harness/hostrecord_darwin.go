//go:build darwin

package harness

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// procPidPathInfoMaxSize matches PROC_PIDPATHINFO_MAXSIZE (4 * MAXPATHLEN) in
// macOS <libproc.h>.
const procPidPathInfoMaxSize = 4096

var (
	darwinProcOnce    sync.Once
	darwinProcPidPath func(pid int32, buffer unsafe.Pointer, bufferSize uint32) int32
	darwinErrnoPtr    func() *int32
)

func initDarwinProcPidPath() {
	darwinProcOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		if sym, err := purego.Dlsym(lib, "proc_pidpath"); err == nil && sym != 0 {
			purego.RegisterFunc(&darwinProcPidPath, sym)
		}
		if sym, err := purego.Dlsym(lib, "__error"); err == nil && sym != 0 {
			purego.RegisterFunc(&darwinErrnoPtr, sym)
		}
	})
}

// processImage names the executable behind pid on macOS via libSystem's
// proc_pidpath without CGO. A missing process returns ("", true) so stale
// records are cleaned up; permission errors or unavailable system symbols
// return ("", false) so DetectOrphan never guesses an identity from a bare pid.
func processImage(pid int) (string, bool) {
	if pid <= 0 {
		return "", true
	}
	initDarwinProcPidPath()
	if darwinProcPidPath == nil {
		return "", false
	}
	path, errno := queryDarwinProcPidPath(pid)
	return classifyDarwinProcPidPathResult(path, errno, true, func(p int) error {
		return syscall.Kill(p, 0)
	}, pid)
}

func queryDarwinProcPidPath(pid int) (string, syscall.Errno) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var errPtr *int32
	if darwinErrnoPtr != nil {
		errPtr = darwinErrnoPtr()
		if errPtr != nil {
			*errPtr = 0
		}
	}

	var buf [procPidPathInfoMaxSize]byte
	n := darwinProcPidPath(int32(pid), unsafe.Pointer(&buf[0]), uint32(len(buf)))
	if n > 0 {
		if int(n) > len(buf) {
			n = int32(len(buf))
		}
		raw := buf[:n]
		if nul := bytes.IndexByte(raw, 0); nul >= 0 {
			raw = raw[:nul]
		}
		return string(raw), 0
	}
	if errPtr != nil && *errPtr != 0 {
		return "", syscall.Errno(*errPtr)
	}
	return "", 0
}

func classifyDarwinProcPidPathResult(path string, errno syscall.Errno, apiAvailable bool, probe func(int) error, pid int) (string, bool) {
	if !apiAvailable {
		return "", false
	}
	if path != "" {
		return path, true
	}
	if errno == syscall.ESRCH {
		return "", true
	}
	if errno != 0 {
		return "", false
	}
	if probe != nil && errors.Is(probe(pid), syscall.ESRCH) {
		return "", true
	}
	return "", false
}

// reapHostProcess ends the Host's process group; the child was detached into
// its own group at spawn, so its pid is the group's id.
func reapHostProcess(ctx context.Context, pid int) error {
	if pid <= 0 {
		return nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}
