//go:build !windows

package rootio

import (
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

func openNonBlockingFlag() int {
	return syscall.O_NONBLOCK
}

func clearNonBlocking(f *os.File) error {
	if f == nil {
		return nil
	}
	err := unix.SetNonblock(int(f.Fd()), false)
	runtime.KeepAlive(f)
	return err
}
