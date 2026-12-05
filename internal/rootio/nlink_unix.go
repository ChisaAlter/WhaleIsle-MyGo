//go:build !windows

package rootio

import (
	"fmt"
	"os"
	"syscall"
)

// FileHardLinkCount returns the hard link count on the opened file handle.
func FileHardLinkCount(f *os.File) (uint64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat file handle: %w", err)
	}
	sys, ok := info.Sys().(*syscall.Stat_t)
	if !ok || sys == nil {
		return 0, fmt.Errorf("unexpected file stat sys type %T", info.Sys())
	}
	return uint64(sys.Nlink), nil
}
