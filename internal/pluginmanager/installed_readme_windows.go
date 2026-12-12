//go:build windows

package pluginmanager

import (
	"io/fs"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func readmeLocalVolume(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	drive := filepath.VolumeName(path)
	if len(drive) != 2 || drive[1] != ':' {
		return ""
	}
	root := drive + `\`
	name, err := windows.UTF16PtrFromString(root)
	if err != nil || windows.GetDriveType(name) != windows.DRIVE_FIXED {
		return ""
	}
	return root
}

func isReadmePlainDirectory(info fs.FileInfo) bool {
	if info == nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return false
	}
	attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
