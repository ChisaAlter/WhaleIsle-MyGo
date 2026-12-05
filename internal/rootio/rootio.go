// Package rootio provides kernel-confined *os.Root path stepping, single-link
// leaf verification, and atomic rename-only file writes.
package rootio

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ValidateSingleName validates that name is a clean single path segment with no
// directory separators, parent traversal, or volume prefixes.
func ValidateSingleName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return "", fmt.Errorf("invalid root-relative filename %q", name)
	}
	if strings.ContainsAny(name, `/\`) || filepath.VolumeName(name) != "" {
		return "", fmt.Errorf("filename %q must not contain separators or volume prefixes", name)
	}
	if name == "." || name == ".." {
		return "", fmt.Errorf("invalid filename %q", name)
	}
	return name, nil
}

// CreateTemp creates an exclusive temporary file inside root with a randomized name.
func CreateTemp(root *os.Root, prefix, suffix string, perm os.FileMode) (*os.File, string, error) {
	if root == nil {
		return nil, "", errors.New("root handle is required")
	}
	if _, err := ValidateSingleName(prefix + "x" + suffix); err != nil {
		return nil, "", err
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, "", err
	}
	tmpName := fmt.Sprintf("%s%d.%s%s", prefix, os.Getpid(), hex.EncodeToString(raw[:]), suffix)
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
	if err != nil {
		return nil, "", err
	}
	return f, tmpName, nil
}

// WriteFileAtomic writes data to a temporary file inside root, syncs it, and
// atomically swaps it into place at name using root.Rename.
func WriteFileAtomic(root *os.Root, name string, data []byte, perm os.FileMode) error {
	if root == nil {
		return errors.New("root handle is required")
	}
	leaf, err := ValidateSingleName(name)
	if err != nil {
		return err
	}
	f, tmpName, err := CreateTemp(root, "."+leaf+".", ".tmp", perm)
	if err != nil {
		return err
	}
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = root.Remove(tmpName)
		}
	}()
	n, writeErr := f.Write(data)
	if writeErr == nil && n != len(data) {
		writeErr = io.ErrShortWrite
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := root.Rename(tmpName, leaf); err != nil {
		return err
	}
	removeTmp = false
	return nil
}

// StepIntoVerifiedSubdir steps into one non-symlink directory segment inside
// parent and confirms handle identity with os.SameFile.
func StepIntoVerifiedSubdir(parent *os.Root, seg string, create bool, perm os.FileMode) (*os.Root, error) {
	if parent == nil {
		return nil, errors.New("parent root handle is required")
	}
	if _, err := ValidateSingleName(seg); err != nil {
		return nil, err
	}
	lSt, lErr := parent.Lstat(seg)
	if lErr != nil {
		if !create || !os.IsNotExist(lErr) {
			return nil, lErr
		}
		if mkErr := parent.Mkdir(seg, perm); mkErr != nil && !os.IsExist(mkErr) {
			return nil, mkErr
		}
		lSt, lErr = parent.Lstat(seg)
		if lErr != nil {
			return nil, lErr
		}
	}
	if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.IsDir() {
		return nil, fmt.Errorf("isolated path segment %q must be a non-symlink directory", seg)
	}
	child, openErr := parent.OpenRoot(seg)
	if openErr != nil {
		return nil, openErr
	}
	cSt, statErr := child.Stat(".")
	if statErr != nil || !os.SameFile(lSt, cSt) {
		_ = child.Close()
		if statErr != nil {
			return nil, statErr
		}
		return nil, fmt.Errorf("isolated directory segment %q changed identity while opening", seg)
	}
	return child, nil
}

// WalkVerifiedSubdirs steps from anchorRoot through each segment in parts,
// taking ownership of anchorRoot and closing intermediate handles.
func WalkVerifiedSubdirs(anchorRoot *os.Root, parts []string, create bool, perm os.FileMode) (*os.Root, error) {
	cur := anchorRoot
	for _, seg := range parts {
		next, err := StepIntoVerifiedSubdir(cur, seg, create, perm)
		_ = cur.Close()
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

// OpenVerifiedRegularLeaf opens leafName inside leafRoot, enforcing O_EXCL on
// new creates and verifying non-symlink + single-hard-link identity before any
// write, append, or truncation.
func OpenVerifiedRegularLeaf(leafRoot *os.Root, leafName string, flag int, perm os.FileMode) (*os.File, error) {
	if leafRoot == nil {
		return nil, errors.New("leaf root handle is required")
	}
	if _, err := ValidateSingleName(leafName); err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		f, err := leafRoot.OpenFile(leafName, (flag&^os.O_TRUNC)|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, nil
		}
		if !os.IsExist(err) || flag&os.O_EXCL != 0 {
			return nil, err
		}
	}
	lSt, lErr := leafRoot.Lstat(leafName)
	if lErr != nil {
		return nil, lErr
	}
	if lSt.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !lSt.Mode().IsRegular() {
		return nil, fmt.Errorf("isolated target %q must be a non-symlink regular file", leafName)
	}
	openFlag := (flag &^ (os.O_TRUNC | os.O_CREATE | os.O_EXCL)) | openNonBlockingFlag()
	f, err := leafRoot.OpenFile(leafName, openFlag, perm)
	if err != nil {
		return nil, err
	}
	fSt, statErr := f.Stat()
	if statErr != nil || !fSt.Mode().IsRegular() || !os.SameFile(lSt, fSt) {
		_ = f.Close()
		if statErr != nil {
			return nil, statErr
		}
		return nil, fmt.Errorf("isolated target %q changed identity while opening", leafName)
	}
	if err := clearNonBlocking(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_APPEND|os.O_TRUNC) != 0 {
		nlink, linkErr := FileHardLinkCount(f)
		if linkErr != nil {
			_ = f.Close()
			return nil, linkErr
		}
		if nlink != 1 {
			_ = f.Close()
			return nil, fmt.Errorf("isolated target %q has %d hard links; refusing write", leafName, nlink)
		}
	}
	if flag&os.O_TRUNC != 0 {
		if err := f.Truncate(0); err != nil {
			_ = f.Close()
			return nil, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

// ErrMultipleHardLinks marks an isolated regular leaf that shares an inode with another directory entry.
var ErrMultipleHardLinks = errors.New("multiple hard links")

// OpenVerifiedExclusiveRegularLeaf opens leafName strictly inside leafRoot and
// requires single-hard-link ownership even for read-only access.
func OpenVerifiedExclusiveRegularLeaf(leafRoot *os.Root, leafName string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := OpenVerifiedRegularLeaf(leafRoot, leafName, flag, perm)
	if err != nil {
		return nil, err
	}
	nlink, linkErr := FileHardLinkCount(f)
	if linkErr != nil {
		_ = f.Close()
		return nil, linkErr
	}
	if nlink != 1 {
		_ = f.Close()
		return nil, fmt.Errorf("isolated target %q has %d hard links; refusing access (%w)", leafName, nlink, ErrMultipleHardLinks)
	}
	return f, nil
}
