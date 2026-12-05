//go:build !windows

package rootio

import (
	"errors"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// SetOpenFileTimes updates access and modification timestamps on the open file descriptor.
func SetOpenFileTimes(f *os.File, atime, mtime time.Time) error {
	if f == nil {
		return errors.New("file handle is required")
	}
	tv := []unix.Timeval{
		unix.NsecToTimeval(atime.UnixNano()),
		unix.NsecToTimeval(mtime.UnixNano()),
	}
	err := unix.Futimes(int(f.Fd()), tv)
	runtime.KeepAlive(f)
	return err
}
