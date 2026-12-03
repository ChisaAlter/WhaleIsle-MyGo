//go:build windows

package singleinstance

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL       = syscall.NewLazyDLL("kernel32.dll")
	getShortPathNameW = kernel32DLL.NewProc("GetShortPathNameW")
)

func shortPathName(path string) string {
	p16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	buf := make([]uint16, 260)
	n, _, _ := getShortPathNameW.Call(uintptr(unsafe.Pointer(p16)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, _, _ = getShortPathNameW.Call(uintptr(unsafe.Pointer(p16)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || int(n) >= len(buf) {
			return ""
		}
	}
	return syscall.UTF16ToString(buf[:n])
}

func dirExists(dir string) bool {
	if dir == "" {
		return false
	}
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}

// SocketPath returns a short per-user AF_UNIX socket path on Windows.
// Windows AF_UNIX sun_path holds up to 108 bytes (107 + NUL); when TEMP is
// long, GetShortPathNameW is tried before falling back to shorter Windows temp
// locations (never POSIX "/tmp").
func SocketPath(key string) string {
	file := SocketFileName(key)
	tryDir := func(dir string, limit int) (string, bool) {
		if dir == "" {
			return "", false
		}
		p := filepath.Join(dir, file)
		if len(p) < limit {
			return p, true
		}
		if short := shortPathName(dir); short != "" {
			sp := filepath.Join(short, file)
			if len(sp) < limit {
				return sp, true
			}
		}
		return "", false
	}
	if p, ok := tryDir(os.Getenv("XDG_RUNTIME_DIR"), 100); ok {
		return p
	}
	tempDir := os.TempDir()
	if p, ok := tryDir(tempDir, 100); ok {
		return p
	}
	if p, ok := tryDir(tempDir, 107); ok {
		return p
	}
	for _, dir := range fallbackTempDirs() {
		if p, ok := tryDir(dir, 107); ok {
			return p
		}
	}
	return filepath.Join(tempDir, file)
}

func fallbackTempDirs() []string {
	var dirs []string
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		candidate := filepath.Join(localAppData, "Temp")
		if dirExists(candidate) {
			dirs = append(dirs, candidate)
		}
	}
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		candidate := filepath.Join(sysRoot, "Temp")
		if dirExists(candidate) {
			dirs = append(dirs, candidate)
		}
	}
	return dirs
}

// CandidateSocketPaths returns deduplicated Windows AF_UNIX socket paths within
// sun_path limits across all socket directory fallbacks.
func CandidateSocketPaths(key string) []string {
	file := SocketFileName(key)
	var dirs []string
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		dirs = append(dirs, v)
	}
	if tempDir := os.TempDir(); tempDir != "" {
		dirs = append(dirs, tempDir)
	}
	dirs = append(dirs, fallbackTempDirs()...)

	seen := map[string]bool{}
	var out []string
	addPath := func(dir string) {
		p := filepath.Join(filepath.Clean(dir), file)
		if len(p) >= 107 {
			return
		}
		lower := strings.ToLower(p)
		if !seen[lower] {
			seen[lower] = true
			out = append(out, p)
		}
	}
	for _, d := range dirs {
		addPath(d)
		if short := shortPathName(d); short != "" {
			addPath(short)
		}
	}
	return out
}
