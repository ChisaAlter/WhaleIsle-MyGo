//go:build windows

package rootio

import (
	"errors"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

// SetOpenFileTimes updates access and modification timestamps on the open file handle.
func SetOpenFileTimes(f *os.File, atime, mtime time.Time) error {
	if f == nil {
		return errors.New("file handle is required")
	}
	ftA := windows.NsecToFiletime(atime.UnixNano())
	ftW := windows.NsecToFiletime(mtime.UnixNano())
	err := windows.SetFileTime(windows.Handle(f.Fd()), nil, &ftA, &ftW)
	runtime.KeepAlive(f)
	return err
}
