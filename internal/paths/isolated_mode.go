package paths

import (
	"os"
	"strings"
	"sync"
)

var (
	portableRootMu sync.RWMutex
	portableRoot   string
)

type boundUserDataState struct {
	rawEnv    string
	canonical string
	root      *os.Root
	info      os.FileInfo
}

var (
	boundUserDataMu sync.Mutex
	boundUserData   boundUserDataState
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

// SetBoundIsolatedUserData retains the canonical user data path and verified *os.Root
// handle produced by PrepareIsolatedDesktop for the active isolated environment.
func SetBoundIsolatedUserData(rawEnv, canonicalDir string, root *os.Root, info os.FileInfo) {
	boundUserDataMu.Lock()
	oldRoot := boundUserData.root
	boundUserData = boundUserDataState{
		rawEnv:    strings.TrimSpace(rawEnv),
		canonical: canonicalDir,
		root:      root,
		info:      info,
	}
	boundUserDataMu.Unlock()
	if oldRoot != nil && oldRoot != root {
		_ = oldRoot.Close()
	}
}

// BoundIsolatedUserData returns the active verified isolated profile handle when
// running isolated and EnvUserData still matches the bound state.
func BoundIsolatedUserData() (canonicalDir string, root *os.Root, info os.FileInfo, ok bool) {
	if !IsolatedDesktopRun() {
		return "", nil, nil, false
	}
	curEnv := strings.TrimSpace(os.Getenv(EnvUserData))
	if curEnv == "" {
		return "", nil, nil, false
	}
	boundUserDataMu.Lock()
	defer boundUserDataMu.Unlock()
	if boundUserData.root == nil || boundUserData.canonical == "" {
		return "", nil, nil, false
	}
	if curEnv != boundUserData.rawEnv && curEnv != boundUserData.canonical {
		return "", nil, nil, false
	}
	return boundUserData.canonical, boundUserData.root, boundUserData.info, true
}

// ClearBoundIsolatedUserData closes and clears any bound isolated profile handle.
func ClearBoundIsolatedUserData() {
	boundUserDataMu.Lock()
	oldRoot := boundUserData.root
	boundUserData = boundUserDataState{}
	boundUserDataMu.Unlock()
	if oldRoot != nil {
		_ = oldRoot.Close()
	}
}
