package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"whaleisle/internal/rootio"
)

var (
	portableRootMu sync.RWMutex
	portableRoot   string
)

type boundUserDataState struct {
	rawEnv     string
	canonical  string
	root       *os.Root
	nativeRoot *os.Root
	ownedRoots []*os.Root
	info       os.FileInfo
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

func closeBoundStateHandles(st boundUserDataState, keepRoot, keepNative *os.Root) {
	for i := len(st.ownedRoots) - 1; i >= 0; i-- {
		if r := st.ownedRoots[i]; r != nil && r != keepRoot && r != keepNative {
			_ = r.Close()
		}
	}
	if st.nativeRoot != nil && st.nativeRoot != keepNative && st.nativeRoot != keepRoot {
		_ = st.nativeRoot.Close()
	}
	if st.root != nil && st.root != keepRoot && st.root != keepNative {
		_ = st.root.Close()
	}
}

// SetBoundIsolatedUserData retains the canonical user data path and verified *os.Root
// handles produced by PrepareIsolatedDesktop for the active isolated environment.
func SetBoundIsolatedUserData(rawEnv, canonicalDir string, root *os.Root, info os.FileInfo, nativeRoot *os.Root) {
	boundUserDataMu.Lock()
	prev := boundUserData
	boundUserData = boundUserDataState{
		rawEnv:     strings.TrimSpace(rawEnv),
		canonical:  canonicalDir,
		root:       root,
		nativeRoot: nativeRoot,
		info:       info,
	}
	boundUserDataMu.Unlock()
	closeBoundStateHandles(prev, root, nativeRoot)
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

// BoundIsolatedNativeRoot returns the active verified native sub-profile handle when bound.
func BoundIsolatedNativeRoot() (*os.Root, bool) {
	if !IsolatedDesktopRun() {
		return nil, false
	}
	curEnv := strings.TrimSpace(os.Getenv(EnvUserData))
	if curEnv == "" {
		return nil, false
	}
	boundUserDataMu.Lock()
	defer boundUserDataMu.Unlock()
	if boundUserData.nativeRoot == nil || boundUserData.canonical == "" {
		return nil, false
	}
	if curEnv != boundUserData.rawEnv && curEnv != boundUserData.canonical {
		return nil, false
	}
	return boundUserData.nativeRoot, true
}

// RegisterBoundIsolatedRoot registers a child handle derived from the active
// bound isolated profile so ClearBoundIsolatedUserData closes it cleanly.
func RegisterBoundIsolatedRoot(r *os.Root) {
	if r == nil {
		return
	}
	boundUserDataMu.Lock()
	active := boundUserData.root != nil && IsolatedDesktopRun()
	if active {
		boundUserData.ownedRoots = append(boundUserData.ownedRoots, r)
	}
	boundUserDataMu.Unlock()
	if !active {
		_ = r.Close()
	}
}

// OpenBoundIsolatedSubdir steps from the bound isolated profile root into rel,
// rejecting symlinks/junctions and returning a verified child *os.Root handle.
func OpenBoundIsolatedSubdir(rel string, create bool) (*os.Root, string, error) {
	canonical, root, info, ok := BoundIsolatedUserData()
	if !ok {
		return nil, "", fmt.Errorf("isolated user data directory is not bound")
	}
	if err := verifyBoundRootIdentity(canonical, root, info); err != nil {
		return nil, "", err
	}
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || trimmed == "." {
		sub, err := root.OpenRoot(".")
		if err != nil {
			return nil, "", err
		}
		sSt, statErr := sub.Stat(".")
		if statErr != nil || (info != nil && !os.SameFile(info, sSt)) {
			_ = sub.Close()
			if statErr != nil {
				return nil, "", statErr
			}
			return nil, "", fmt.Errorf("bound user data directory %q changed identity while opening", canonical)
		}
		return sub, canonical, nil
	}
	cleanRel := filepath.Clean(filepath.FromSlash(trimmed))
	if cleanRel == "." {
		return OpenBoundIsolatedSubdir(".", create)
	}
	if cleanRel == ".." || filepath.IsAbs(cleanRel) || filepath.VolumeName(cleanRel) != "" || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("invalid isolated subdirectory %q", rel)
	}
	cur := root
	var ownedCur *os.Root
	for _, seg := range strings.Split(cleanRel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		next, err := rootio.StepIntoVerifiedSubdir(cur, seg, create, 0o700)
		if ownedCur != nil {
			_ = ownedCur.Close()
		}
		if err != nil {
			return nil, "", err
		}
		ownedCur = next
		cur = next
	}
	return ownedCur, filepath.Join(canonical, cleanRel), nil
}

// WriteFileAtomicInRoot atomically writes data to fileName inside root via rename.
func WriteFileAtomicInRoot(root *os.Root, fileName string, data []byte, perm os.FileMode) error {
	return rootio.WriteFileAtomic(root, fileName, data, perm)
}

// ClearBoundIsolatedUserData closes and clears all bound isolated profile handles.
func ClearBoundIsolatedUserData() {
	boundUserDataMu.Lock()
	prev := boundUserData
	boundUserData = boundUserDataState{}
	boundUserDataMu.Unlock()
	closeBoundStateHandles(prev, nil, nil)
}
