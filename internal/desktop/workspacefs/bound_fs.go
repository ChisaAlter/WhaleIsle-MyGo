package workspacefs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"whaleisle/internal/rootio"
)

type fsError struct {
	code string
	msg  string
}

func (e *fsError) Error() string       { return e.msg }
func (e *fsError) ErrCopyCode() string { return e.code }

var (
	// ErrInvalidPath is returned when a relative workspace path or entry name is malformed.
	ErrInvalidPath error = &fsError{code: "WORKSPACE_FS_INVALID_PATH", msg: "workspacefs: invalid relative path"}
	// ErrGitMetadata is returned when an operation targets .git or any path inside it.
	ErrGitMetadata error = &fsError{code: "WORKSPACE_FS_GIT_METADATA", msg: "workspacefs: git metadata is outside file access"}
	// ErrRootTarget is returned when an operation attempts to rename or delete the workspace root itself.
	ErrRootTarget error = &fsError{code: "WORKSPACE_FS_ROOT_TARGET", msg: "workspacefs: workspace root cannot be modified or deleted"}
	// ErrRootChanged is returned when the pinned workspace root directory identity changed on disk.
	ErrRootChanged error = &fsError{code: "WORKSPACE_FS_ROOT_CHANGED", msg: "workspacefs: workspace directory changed"}
	// ErrAlreadyExists is returned when creating or renaming onto an existing file or directory.
	ErrAlreadyExists error = &fsError{code: "WORKSPACE_FS_ALREADY_EXISTS", msg: "workspacefs: target already exists"}
	// ErrNotFound is returned when the requested source or target entry does not exist.
	ErrNotFound error = &fsError{code: "WORKSPACE_FS_NOT_FOUND", msg: "workspacefs: path not found"}
	// ErrSymlinkEscape is returned when a symlink, irregular entry, or path boundary escape is detected.
	ErrSymlinkEscape error = &fsError{code: "WORKSPACE_FS_SYMLINK_ESCAPE", msg: "workspacefs: target crosses symlink or escapes workspace root"}
	// ErrRenameIntoSelf is returned when attempting to rename a directory into itself or its descendant.
	ErrRenameIntoSelf error = &fsError{code: "WORKSPACE_FS_RENAME_INTO_SELF", msg: "workspacefs: cannot rename directory into itself"}
	// ErrPermission is returned when the OS denies access to perform the workspace filesystem operation.
	ErrPermission error = &fsError{code: "WORKSPACE_FS_PERMISSION", msg: "workspacefs: permission denied"}
)

// BoundWorkspaceFS pins a local workspace root directory handle identity at
// bind time and confines CreateFile, CreateDir, Rename, and Delete operations
// strictly within that *os.Root boundary.
type BoundWorkspaceFS struct {
	rootName  string
	pinned    os.FileInfo
	initErr   error
	authorize func(string) error
}

// BindWorkspaceFS captures the directory identity of rootName for subsequent
// local workspace CRUD operations.
func BindWorkspaceFS(rootName string, authorize func(string) error) *BoundWorkspaceFS {
	if !filepath.IsAbs(rootName) {
		return &BoundWorkspaceFS{initErr: ErrInvalidPath}
	}
	rootName = filepath.Clean(rootName)
	bound, err := os.Open(rootName)
	if err != nil {
		return &BoundWorkspaceFS{rootName: rootName, initErr: classifyFSErr(err)}
	}
	pinned, err := bound.Stat()
	_ = bound.Close()
	if err != nil {
		return &BoundWorkspaceFS{rootName: rootName, initErr: classifyFSErr(err)}
	}
	if !pinned.IsDir() {
		return &BoundWorkspaceFS{rootName: rootName, initErr: ErrInvalidPath}
	}
	return &BoundWorkspaceFS{
		rootName:  rootName,
		pinned:    pinned,
		authorize: authorize,
	}
}

// CreateFile creates a new empty regular file at rel inside the pinned workspace,
// creating missing non-symlink parent directories along the way.
func (b *BoundWorkspaceFS) CreateFile(rel string) error {
	cleanRel, err := validateBoundRel(rel)
	if err != nil {
		return err
	}
	root, realRoot, err := b.openPinnedRoot()
	if err != nil {
		return err
	}
	defer root.Close()

	resolved, full, err := b.resolveTarget(realRoot, cleanRel)
	if err != nil {
		return err
	}
	if err := b.verifyAuthority(cleanRel, full); err != nil {
		return err
	}

	dirRel, leaf := splitSlashPath(resolved)
	parent, closeParent, err := stepVerifiedParent(root, dirRel, true)
	if err != nil {
		return err
	}
	defer closeParent()

	if _, statErr := parent.Lstat(leaf); statErr == nil {
		return ErrAlreadyExists
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return classifyFSErr(statErr)
	}
	if err := b.verifyAuthority(cleanRel, full); err != nil {
		return err
	}
	f, err := parent.OpenFile(leaf, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return classifyFSErr(err)
	}
	if closeErr := f.Close(); closeErr != nil {
		return classifyFSErr(closeErr)
	}
	return nil
}

// CreateDir creates a new directory at rel inside the pinned workspace,
// creating missing non-symlink parent directories along the way.
func (b *BoundWorkspaceFS) CreateDir(rel string) error {
	cleanRel, err := validateBoundRel(rel)
	if err != nil {
		return err
	}
	root, realRoot, err := b.openPinnedRoot()
	if err != nil {
		return err
	}
	defer root.Close()

	resolved, full, err := b.resolveTarget(realRoot, cleanRel)
	if err != nil {
		return err
	}
	if err := b.verifyAuthority(cleanRel, full); err != nil {
		return err
	}

	dirRel, leaf := splitSlashPath(resolved)
	parent, closeParent, err := stepVerifiedParent(root, dirRel, true)
	if err != nil {
		return err
	}
	defer closeParent()

	if _, statErr := parent.Lstat(leaf); statErr == nil {
		return ErrAlreadyExists
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return classifyFSErr(statErr)
	}
	if err := b.verifyAuthority(cleanRel, full); err != nil {
		return err
	}
	if err := parent.Mkdir(leaf, 0o755); err != nil {
		return classifyFSErr(err)
	}
	return nil
}

// Rename atomically renames oldRel to newRel within the pinned workspace.
func (b *BoundWorkspaceFS) Rename(oldRel, newRel string) error {
	cleanOld, err := validateBoundRel(oldRel)
	if err != nil {
		return err
	}
	cleanNew, err := validateBoundRel(newRel)
	if err != nil {
		return err
	}
	if cleanOld == cleanNew {
		return nil
	}
	if strings.HasPrefix(cleanNew, cleanOld+"/") {
		return ErrRenameIntoSelf
	}

	root, realRoot, err := b.openPinnedRoot()
	if err != nil {
		return err
	}
	defer root.Close()

	oldResolved, oldFull, err := b.resolveTarget(realRoot, cleanOld)
	if err != nil {
		return err
	}
	newResolved, newFull, err := b.resolveTarget(realRoot, cleanNew)
	if err != nil {
		return err
	}
	if oldResolved == newResolved {
		return nil
	}
	if strings.HasPrefix(newResolved, oldResolved+"/") {
		return ErrRenameIntoSelf
	}
	if err := b.verifyAuthority(cleanOld, oldFull); err != nil {
		return err
	}
	if err := b.verifyAuthority(cleanNew, newFull); err != nil {
		return err
	}

	oldDir, oldLeaf := splitSlashPath(oldResolved)
	oldParent, closeOldParent, err := stepVerifiedParent(root, oldDir, false)
	if err != nil {
		return err
	}
	defer closeOldParent()

	oldInfo, err := oldParent.Lstat(oldLeaf)
	if err != nil {
		return classifyFSErr(err)
	}
	if oldInfo.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return ErrSymlinkEscape
	}
	if oldInfo.IsDir() {
		if err := ensureNoGitSubtree(oldParent, oldLeaf); err != nil {
			return err
		}
	}

	newDir, newLeaf := splitSlashPath(newResolved)
	var newParent *os.Root
	var closeNewParent func()
	if newDir == oldDir {
		newParent = oldParent
		closeNewParent = func() {}
	} else {
		newParent, closeNewParent, err = stepVerifiedParent(root, newDir, true)
		if err != nil {
			return err
		}
	}
	defer closeNewParent()

	if newInfo, statErr := newParent.Lstat(newLeaf); statErr == nil {
		// Allow case-only renames on case-insensitive filesystems when both paths
		// refer to the exact same directory entry.
		caseOnlySame := strings.EqualFold(oldResolved, newResolved) && oldResolved != newResolved && os.SameFile(oldInfo, newInfo)
		if !caseOnlySame {
			return ErrAlreadyExists
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return classifyFSErr(statErr)
	}

	if err := b.verifyAuthority(cleanOld, oldFull); err != nil {
		return err
	}
	if err := b.verifyAuthority(cleanNew, newFull); err != nil {
		return err
	}

	if oldDir == newDir {
		if err := oldParent.Rename(oldLeaf, newLeaf); err != nil {
			return classifyFSErr(err)
		}
		return nil
	}

	oldParentInfo, err := oldParent.Stat(".")
	if err != nil {
		return classifyFSErr(err)
	}
	newParentInfo, err := newParent.Stat(".")
	if err != nil {
		return classifyFSErr(err)
	}
	curOldParent, err := root.Stat(dirRelOrDot(oldDir))
	if err != nil || !os.SameFile(oldParentInfo, curOldParent) {
		return ErrRootChanged
	}
	curNewParent, err := root.Stat(dirRelOrDot(newDir))
	if err != nil || !os.SameFile(newParentInfo, curNewParent) {
		return ErrRootChanged
	}
	if err := root.Rename(oldResolved, newResolved); err != nil {
		return classifyFSErr(err)
	}
	return nil
}

// Delete removes a regular file or directory tree at rel within the pinned workspace.
// Symlinks are never traversed; the workspace root and .git are always refused.
func (b *BoundWorkspaceFS) Delete(rel string) error {
	cleanRel, err := validateBoundRel(rel)
	if err != nil {
		return err
	}
	root, realRoot, err := b.openPinnedRoot()
	if err != nil {
		return err
	}
	defer root.Close()

	resolved, full, err := b.resolveTarget(realRoot, cleanRel)
	if err != nil {
		return err
	}
	if err := b.verifyAuthority(cleanRel, full); err != nil {
		return err
	}

	dirRel, leaf := splitSlashPath(resolved)
	parent, closeParent, err := stepVerifiedParent(root, dirRel, false)
	if err != nil {
		return err
	}
	defer closeParent()

	info, err := parent.Lstat(leaf)
	if err != nil {
		return classifyFSErr(err)
	}
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return ErrSymlinkEscape
	}
	if err := b.verifyAuthority(cleanRel, full); err != nil {
		return err
	}
	if !info.IsDir() {
		if err := parent.Remove(leaf); err != nil {
			return classifyFSErr(err)
		}
		return nil
	}
	if err := ensureNoGitSubtree(parent, leaf); err != nil {
		return err
	}
	if err := removeVerifiedDir(parent, leaf); err != nil {
		return err
	}
	return nil
}

func (b *BoundWorkspaceFS) openPinnedRoot() (*os.Root, string, error) {
	if b == nil {
		return nil, "", ErrInvalidPath
	}
	if b.initErr != nil {
		return nil, "", b.initErr
	}
	root, err := os.OpenRoot(b.rootName)
	if err != nil {
		return nil, "", classifyFSErr(err)
	}
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(b.pinned, info) {
		_ = root.Close()
		return nil, "", ErrRootChanged
	}
	realRoot, err := filepath.EvalSymlinks(b.rootName)
	if err != nil {
		_ = root.Close()
		return nil, "", classifyFSErr(err)
	}
	return root, realRoot, nil
}

func (b *BoundWorkspaceFS) resolveTarget(realRoot, cleanRel string) (string, string, error) {
	full, err := JoinRoot(b.rootName, cleanRel)
	if err != nil {
		return "", "", classifyJoinErr(err)
	}
	resolved, err := RelPath(realRoot, full)
	if err != nil {
		return "", "", ErrSymlinkEscape
	}
	if resolved == "" || resolved == "." {
		return "", "", ErrRootTarget
	}
	validated, err := validateBoundRel(resolved)
	if err != nil {
		return "", "", err
	}
	return validated, full, nil
}

func (b *BoundWorkspaceFS) verifyAuthority(cleanRel, expectedFull string) error {
	now, err := os.Stat(b.rootName)
	if err != nil || !os.SameFile(b.pinned, now) {
		return ErrRootChanged
	}
	again, err := JoinRoot(b.rootName, cleanRel)
	if err != nil || again != expectedFull {
		return ErrRootChanged
	}
	if b.authorize != nil {
		return b.authorize(expectedFull)
	}
	return nil
}

func validateBoundRel(rel string) (string, error) {
	if rel == "" || rel == "." {
		return "", ErrRootTarget
	}
	if strings.ContainsAny(rel, "\\\x00:") || filepath.VolumeName(rel) != "" || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return "", ErrInvalidPath
	}
	parts := strings.Split(rel, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", ErrInvalidPath
		}
		if strings.EqualFold(part, ".git") {
			return "", ErrGitMetadata
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "", ErrInvalidPath
		}
	}
	if err := ValidateRelativePath(rel); err != nil {
		return "", ErrInvalidPath
	}
	return rel, nil
}

func splitSlashPath(rel string) (dirRel, leaf string) {
	idx := strings.LastIndex(rel, "/")
	if idx < 0 {
		return "", rel
	}
	return rel[:idx], rel[idx+1:]
}

func dirRelOrDot(dirRel string) string {
	if dirRel == "" {
		return "."
	}
	return dirRel
}

func stepVerifiedParent(root *os.Root, dirRel string, create bool) (*os.Root, func(), error) {
	if dirRel == "" || dirRel == "." {
		return root, func() {}, nil
	}
	parent := root
	for _, seg := range strings.Split(dirRel, "/") {
		next, err := rootio.StepIntoVerifiedSubdir(parent, seg, create, 0o755)
		if parent != root {
			_ = parent.Close()
		}
		if err != nil {
			return nil, func() {}, classifyStepErr(err)
		}
		parent = next
	}
	return parent, func() { _ = parent.Close() }, nil
}

func ensureNoGitSubtree(parent *os.Root, dirName string) error {
	sub, err := rootio.StepIntoVerifiedSubdir(parent, dirName, false, 0)
	if err != nil {
		return classifyStepErr(err)
	}
	defer sub.Close()

	f, err := sub.Open(".")
	if err != nil {
		return classifyFSErr(err)
	}
	entries, readErr := f.ReadDir(-1)
	closeErr := f.Close()
	if readErr != nil {
		return classifyFSErr(readErr)
	}
	if closeErr != nil {
		return classifyFSErr(closeErr)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.EqualFold(name, ".git") {
			return ErrGitMetadata
		}
		info, lerr := sub.Lstat(name)
		if lerr != nil {
			return classifyFSErr(lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			if err := ensureNoGitSubtree(sub, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeVerifiedDir(parent *os.Root, dirName string) error {
	sub, err := rootio.StepIntoVerifiedSubdir(parent, dirName, false, 0)
	if err != nil {
		return classifyStepErr(err)
	}
	f, err := sub.Open(".")
	if err != nil {
		_ = sub.Close()
		return classifyFSErr(err)
	}
	entries, readErr := f.ReadDir(-1)
	closeErr := f.Close()
	if readErr != nil {
		_ = sub.Close()
		return classifyFSErr(readErr)
	}
	if closeErr != nil {
		_ = sub.Close()
		return classifyFSErr(closeErr)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.EqualFold(name, ".git") {
			_ = sub.Close()
			return ErrGitMetadata
		}
		info, lerr := sub.Lstat(name)
		if lerr != nil {
			_ = sub.Close()
			return classifyFSErr(lerr)
		}
		// Never traverse symlinks: unlink the symlink entry itself.
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			if rmErr := sub.Remove(name); rmErr != nil {
				_ = sub.Close()
				return classifyFSErr(rmErr)
			}
			continue
		}
		if rmErr := removeVerifiedDir(sub, name); rmErr != nil {
			_ = sub.Close()
			return rmErr
		}
	}
	_ = sub.Close()
	if err := parent.Remove(dirName); err != nil {
		return classifyFSErr(err)
	}
	return nil
}

func classifyJoinErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "git metadata"):
		return ErrGitMetadata
	case strings.Contains(msg, "outside root"):
		return ErrSymlinkEscape
	case strings.Contains(msg, "invalid relative path"):
		return ErrInvalidPath
	default:
		return classifyFSErr(err)
	}
}

func classifyStepErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, fs.ErrPermission) {
		return ErrPermission
	}
	msg := err.Error()
	if strings.Contains(msg, "non-symlink directory") || strings.Contains(msg, "changed identity") {
		return ErrSymlinkEscape
	}
	return fmt.Errorf("%w", classifyFSErr(err))
}

func classifyFSErr(err error) error {
	if err == nil {
		return nil
	}
	var coded *fsError
	if errors.As(err, &coded) {
		return err
	}
	switch {
	case errors.Is(err, os.ErrExist) || errors.Is(err, fs.ErrExist):
		return ErrAlreadyExists
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, os.ErrPermission) || errors.Is(err, fs.ErrPermission):
		return ErrPermission
	default:
		return err
	}
}
