//go:build unix

package singleinstance

import (
	"os"
	"path/filepath"
)

// SocketPath returns a short per-user Unix domain socket path.
func SocketPath(key string) string {
	file := SocketFileName(key)
	for _, dir := range []string{os.Getenv("XDG_RUNTIME_DIR"), os.TempDir(), "/tmp"} {
		if dir != "" && len(filepath.Join(dir, file)) < 100 {
			return filepath.Join(dir, file)
		}
	}
	return filepath.Join("/tmp", file)
}

func CandidateSocketPaths(key string) []string {
	return []string{SocketPath(key)}
}
