//go:build windows

package media

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

func isReadOnlyFSError(err error) bool {
	return errors.Is(err, windows.ERROR_WRITE_PROTECT) || errors.Is(err, syscall.EROFS)
}
