package workspacefs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"whaleisle/internal/rootio"
)

// openedRegularFile holds a kernel-confined parent *os.Root handle alongside
// the verified read-only *os.File opened from it. Callers must call Close.
type openedRegularFile struct {
	parent *os.Root
	leaf   string
	file   *os.File
	info   os.FileInfo
}

func (o *openedRegularFile) Close() {
	if o == nil {
		return
	}
	if o.file != nil {
		_ = o.file.Close()
		o.file = nil
	}
	if o.parent != nil {
		_ = o.parent.Close()
		o.parent = nil
	}
}

// openWorkspaceRegularReadOnly opens rel inside root using *os.Root, rejecting
// symlinks, .git segments, and non-regular files at every path component.
func openWorkspaceRegularReadOnly(root, rel string) (*openedRegularFile, error) {
	if strings.TrimSpace(root) == "" {
		return nil, ErrInvalidPath
	}
	if rel == "" {
		return nil, ErrNotFile
	}
	slashRel := filepath.ToSlash(rel)
	if err := ValidateRelativePath(slashRel); err != nil {
		for _, part := range strings.Split(slashRel, "/") {
			if strings.EqualFold(part, ".git") {
				return nil, ErrGitMetadata
			}
		}
		return nil, ErrInvalidPath
	}
	parts := strings.Split(slashRel, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, ErrInvalidPath
		}
		if strings.EqualFold(part, ".git") {
			return nil, ErrGitMetadata
		}
	}
	dirParts := parts[:len(parts)-1]
	leaf := parts[len(parts)-1]

	rootHandle, err := os.OpenRoot(filepath.Clean(root))
	if err != nil {
		return nil, err
	}
	parent, err := rootio.WalkVerifiedSubdirs(rootHandle, dirParts, false, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) ||
			errors.Is(err, os.ErrPermission) || errors.Is(err, fs.ErrPermission) {
			return nil, err
		}
		return nil, ErrSymlinkEscape
	}
	return openVerifiedLeafReadOnly(parent, leaf)
}

// openParentRootRegularReadOnly opens filePath by anchoring an *os.Root at its
// parent directory and opening the leaf with non-symlink + SameFile checks.
func openParentRootRegularReadOnly(filePath string) (*openedRegularFile, error) {
	filePath = filepath.Clean(filePath)
	if filePath == "" || filePath == "." {
		return nil, ErrNotFile
	}
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)
	if base == "" || base == "." || base == ".." || base == "/" || base == `\` {
		return nil, ErrNotFile
	}
	parent, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return openVerifiedLeafReadOnly(parent, base)
}

// openVerifiedLeafReadOnly takes ownership of parent and returns an opened
// read-only regular file handle verified via Lstat and os.SameFile.
func openVerifiedLeafReadOnly(parent *os.Root, leaf string) (*openedRegularFile, error) {
	lSt, lErr := parent.Lstat(leaf)
	if lErr != nil {
		_ = parent.Close()
		return nil, lErr
	}
	if lSt.Mode()&os.ModeSymlink != 0 {
		_ = parent.Close()
		return nil, ErrSymlinkEscape
	}
	if lSt.Mode()&os.ModeIrregular != 0 || !lSt.Mode().IsRegular() {
		_ = parent.Close()
		return nil, ErrNotFile
	}
	f, err := rootio.OpenVerifiedRegularLeaf(parent, leaf, os.O_RDONLY, 0)
	if err != nil {
		_ = parent.Close()
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) ||
			errors.Is(err, os.ErrPermission) || errors.Is(err, fs.ErrPermission) {
			return nil, err
		}
		return nil, ErrSymlinkEscape
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		_ = parent.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(lSt, info) {
		_ = f.Close()
		_ = parent.Close()
		return nil, ErrSymlinkEscape
	}
	return &openedRegularFile{
		parent: parent,
		leaf:   leaf,
		file:   f,
		info:   info,
	}, nil
}
