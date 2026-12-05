package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"whaleisle/internal/rootio"
)

// ErrConflict reports that config.json changed on disk since this Store last
// read or wrote it. Update refuses to overwrite in that case: the caller must
// reopen the store and deliberately redo the change.
var ErrConflict = errors.New("config: configuration changed on disk since it was read")

// commitMu serializes the final compare-and-replace step across every Store in
// this process. lockCommit also takes the shared advisory .config.lock before
// each writer's final baseline check and rename. Non-cooperating writers remain
// outside that lock; the baseline check detects their edits made before it.
var commitMu sync.Mutex

func lockCommitFor(path string, root *os.Root, lockSeam func(string) (func(), error)) (func(), error) {
	commitMu.Lock()
	var (
		release func()
		err     error
	)
	if lockSeam != nil {
		release, err = lockSeam(path)
	} else if root != nil {
		release, err = acquireCommitLockInRoot(root)
	} else {
		release, err = acquireCommitLock(path)
	}
	if err != nil {
		commitMu.Unlock()
		return nil, err
	}
	return func() {
		release()
		commitMu.Unlock()
	}, nil
}

// lockCommit protects every config.json writer, including namespace-only saves.
// The caller holds s.mu and must retain the returned lock through replacement.
func (s *Store) lockCommit() (func(), error) {
	return lockCommitFor(s.path, s.root, s.commitLock)
}

func (s *Store) openFreshLocked() (*Store, error) {
	if s.root != nil {
		return OpenInRoot(filepath.Dir(s.path), s.root)
	}
	return Open(filepath.Dir(s.path))
}

// fileBaseline is the exact on-disk state a Store last observed. It is
// compared byte-for-byte so permissive reparsing or timestamps cannot mask an
// external edit.
type fileBaseline struct {
	exists bool
	data   []byte
}

func readBaseline(path string) (fileBaseline, error) {
	return readBaselineAt(path, nil)
}

func readBaselineAt(path string, root *os.Root) (fileBaseline, error) {
	var data []byte
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		if root != nil {
			data, err = root.ReadFile(FileName)
		} else {
			data, err = os.ReadFile(path)
		}
		if err == nil {
			return fileBaseline{exists: true, data: data}, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			return fileBaseline{}, nil
		}
		// Windows can briefly share-lock the file during a concurrent rename.
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	return fileBaseline{}, err
}

// matches reports whether the file on disk is still identical to the baseline.
// A read error other than "not exist" is returned so callers stop instead of
// guessing.
func (b fileBaseline) matches(path string) (bool, error) {
	return b.matchesAt(path, nil)
}

func (b fileBaseline) matchesAt(path string, root *os.Root) (bool, error) {
	cur, err := readBaselineAt(path, root)
	if err != nil {
		return false, err
	}
	return cur.exists == b.exists && bytes.Equal(cur.data, b.data), nil
}

// guardedRenameFor returns a rename wrapper that verifies expected matches
// config.json immediately before replacing it, aborting with ErrConflict if an
// external edit landed in between.
func (s *Store) guardedRenameFor(expected fileBaseline) func(oldpath, newpath string) error {
	return guardedRenameWithSeams(s.path, s.root, expected, s.rename)
}

func guardedRenameWithSeams(path string, root *os.Root, expected fileBaseline, rename func(oldpath, newpath string) error) func(oldpath, newpath string) error {
	if rename == nil {
		rename = os.Rename
	}
	return func(oldpath, newpath string) error {
		ok, err := expected.matchesAt(path, root)
		if err != nil {
			return err
		}
		if !ok {
			return ErrConflict
		}
		return rename(oldpath, newpath)
	}
}

func (s *Store) writeAtomicCommitted(expected fileBaseline, data []byte) error {
	return writeAtomicWithSeams(s.path, s.root, expected, data, s.rename)
}

func writeAtomicWithSeams(path string, root *os.Root, expected fileBaseline, data []byte, rename func(oldpath, newpath string) error) error {
	if root != nil {
		tmpFile, tmpName, err := rootio.CreateTemp(root, ".config-", ".json", 0o600)
		if err != nil {
			return err
		}
		defer root.Remove(tmpName)
		if _, err := tmpFile.Write(data); err != nil {
			_ = tmpFile.Close()
			return err
		}
		if err := tmpFile.Sync(); err != nil {
			_ = tmpFile.Close()
			return err
		}
		if err := tmpFile.Close(); err != nil {
			return err
		}
		var errRename error
		for attempt := 0; attempt < 8; attempt++ {
			ok, mErr := expected.matchesAt(path, root)
			if mErr != nil {
				return mErr
			}
			if !ok {
				return ErrConflict
			}
			if rename != nil {
				errRename = rename(filepath.Join(filepath.Dir(path), tmpName), path)
			} else {
				errRename = root.Rename(tmpName, FileName)
			}
			if errRename == nil {
				return nil
			}
			if errors.Is(errRename, ErrConflict) {
				return errRename
			}
			time.Sleep(jitteredDuration(time.Duration(attempt+1) * 5 * time.Millisecond))
		}
		return errRename
	}
	return writeAtomic(path, data, guardedRenameWithSeams(path, nil, expected, rename))
}

// commitRawLocked commits a merged raw config map under lockCommit with
// pre-rename baseline verification. Callers must hold s.mu.
func (s *Store) commitRawLocked(expected fileBaseline, merged map[string]json.RawMessage) (fileBaseline, error) {
	data, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return fileBaseline{}, err
	}
	unlock, err := s.lockCommit()
	if err != nil {
		return fileBaseline{}, err
	}
	defer unlock()
	ok, err := expected.matchesAt(s.path, s.root)
	if err != nil {
		return fileBaseline{}, err
	}
	if !ok {
		return fileBaseline{}, ErrConflict
	}
	if err := s.writeAtomicCommitted(expected, data); err != nil {
		return fileBaseline{}, err
	}
	return fileBaseline{exists: true, data: data}, nil
}

// writeAtomic writes data to a temporary file next to path and renames it into
// place. rename is injectable so tests can force a deterministic failure.
func writeAtomic(path string, data []byte, rename func(oldpath, newpath string) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if rename == nil {
		rename = os.Rename
	}
	var errRename error
	for attempt := 0; attempt < 8; attempt++ {
		errRename = rename(tmp.Name(), path)
		if errRename == nil {
			return nil
		}
		if errors.Is(errRename, ErrConflict) {
			return errRename
		}
		time.Sleep(jitteredDuration(time.Duration(attempt+1) * 5 * time.Millisecond))
	}
	return errRename
}
