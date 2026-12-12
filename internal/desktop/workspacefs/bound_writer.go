package workspacefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"whaleisle/internal/rootio"
)

// A bound writer captures the directory identity at editor admission. It never
// derives write authority from the target name, even when creating a new file.
func BindTextWriter(rootName string, authorize func(string) error) func(string, string) error {
	fail := func(err error) func(string, string) error { return func(string, string) error { return err } }
	if !filepath.IsAbs(rootName) {
		return fail(errors.New("workspace save requires an absolute workspace root"))
	}
	rootName = filepath.Clean(rootName)
	bound, err := os.Open(rootName)
	if err != nil {
		return fail(err)
	}
	pinned, err := bound.Stat() // fstat: identity is obtained from the open handle.
	bound.Close()
	if err != nil {
		return fail(err)
	}
	if !pinned.IsDir() {
		return fail(ErrNotFile)
	}
	return func(rel, text string) error {
		return writeBoundText(rootName, pinned, rel, text, authorize)
	}
}

var errSaveRootChanged = errors.New("workspace directory changed; reopen the document. Draft kept")

func writeBoundText(rootName string, pinned os.FileInfo, rel, text string, authorize func(string) error) error {
	if err := ValidateRelativePath(rel); err != nil {
		return err
	}
	if rel == "" || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return errors.New("invalid workspace text save")
	}
	root, err := os.OpenRoot(rootName)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(pinned, info) {
		return errSaveRootChanged
	}
	full, err := JoinRoot(rootName, rel)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(rootName)
	if err != nil {
		return err
	}
	resolved, err := RelPath(real, full)
	if err != nil || resolved == "." || ValidateRelativePath(resolved) != nil {
		return fmt.Errorf("invalid workspace save target")
	}
	check := func() error {
		// Approval includes both the original workspace identity and any
		// document-specific permission (e.g. a Project session's lifetime).
		now, err := os.Stat(rootName)
		if err != nil || !os.SameFile(pinned, now) {
			return errSaveRootChanged
		}
		again, err := JoinRoot(rootName, rel)
		if err != nil || again != full {
			return errSaveRootChanged
		}
		if authorize != nil {
			return authorize(full)
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	dirRel, leaf := filepath.Dir(resolved), filepath.Base(resolved)
	parent := root
	if dirRel != "." {
		// Each component is opened relative to the verified handle; the
		// canonical parent cannot redirect the write through a new alias.
		for _, seg := range strings.Split(filepath.ToSlash(dirRel), "/") {
			next, err := rootio.StepIntoVerifiedSubdir(parent, seg, true, 0o755)
			if parent != root {
				parent.Close()
			}
			if err != nil {
				return err
			}
			parent = next
		}
		defer parent.Close()
	}
	parentInfo, err := parent.Stat(".")
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	old, err := parent.Lstat(leaf)
	if err == nil {
		if !old.Mode().IsRegular() || old.Mode()&(os.ModeIrregular|os.ModeSymlink) != 0 {
			return ErrNotFile
		}
		mode = old.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, name, err := openRootTempFile(parent, "", mode)
	if err != nil {
		return err
	}
	defer parent.Remove(name)
	if err = f.Chmod(mode); err == nil {
		_, err = f.WriteString(text)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := check(); err != nil {
		return err
	}
	currentParent, err := root.Stat(dirRel)
	if err != nil || !os.SameFile(parentInfo, currentParent) {
		return errSaveRootChanged
	}
	return parent.Rename(name, leaf)
}
