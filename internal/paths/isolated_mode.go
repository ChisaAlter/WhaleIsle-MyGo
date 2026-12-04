package paths

import (
	"os"
	"sync"
)

var (
	portableRootMu sync.RWMutex
	portableRoot   string
)

// PortableDesktopRoot returns the verified adjacent portable bundle root, if active.
func PortableDesktopRoot() string {
	portableRootMu.RLock()
	defer portableRootMu.RUnlock()
	return portableRoot
}

// SetPortableDesktopRoot swaps the stored portable root (primarily for tests) and returns the previous value.
func SetPortableDesktopRoot(root string) string {
	portableRootMu.Lock()
	prev := portableRoot
	portableRoot = root
	portableRootMu.Unlock()
	return prev
}

// IsolatedDesktopRun reports whether the process runs in isolated QA or portable mode.
func IsolatedDesktopRun() bool {
	return os.Getenv("WHALEISLE_ISOLATED") == "1" || PortableDesktopRoot() != ""
}
