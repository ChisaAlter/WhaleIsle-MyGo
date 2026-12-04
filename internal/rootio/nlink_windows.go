//go:build windows

package rootio

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// FileHardLinkCount returns the hard link count on the opened file handle.
func FileHardLinkCount(f *os.File) (uint64, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, fmt.Errorf("query file link count: %w", err)
	}
	return uint64(info.NumberOfLinks), nil
}
