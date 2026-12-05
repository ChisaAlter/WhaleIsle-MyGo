//go:build !windows

package media

import (
	"errors"
	"syscall"
)

func isReadOnlyFSError(err error) bool {
	return errors.Is(err, syscall.EROFS)
}
