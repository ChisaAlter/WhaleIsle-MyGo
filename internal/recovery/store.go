// Package recovery persists a bounded desktop resume snapshot. It never writes
// workspace files, session history, credentials, or starts terminal commands.
package recovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"whaleisle/internal/rootio"
)

const FileName = "go-resume.json"
const MaxBytes = 32 << 20

var ErrConflict = errors.New("resume data changed in another instance; keep this window open and resolve the other instance before retrying")
var ErrBusy = errors.New("resume data is being saved by another instance; retry after it finishes (if all other windows have closed, remove go-resume.json.lock)")

// Layout stores preferences, never viewport-constrained measurements.
type Layout struct {
	TranscriptWidth float32         `json:"transcriptWidth,omitempty"`
	WorkspacePanes  json.RawMessage `json:"workspacePanes,omitempty"`
	Sidebar         float32         `json:"sidebar"`
	SidebarExpanded float32         `json:"sidebarExpanded,omitempty"`
	Right           float32         `json:"right"`
	Bottom          float32         `json:"bottom"`
	TerminalOpen    bool            `json:"terminalOpen,omitempty"`
	RightTree       float32         `json:"rightTree"`
	RightOpen       bool            `json:"rightOpen"`
	RightTab        string          `json:"rightTab"`
	ChatTab         string          `json:"chatTab"`
	PlanOpen        bool            `json:"planOpen"`
	TodoCollapsed   bool            `json:"todoCollapsed"`
}

type State struct {
	Version         int    `json:"version"`
	Workspace       string `json:"workspace"`
	SelectedSession string `json:"selectedSession"`
	Layout          Layout `json:"layout"`
	// Drafts are scoped by session id; the empty key means the new-session composer.
	Drafts map[string]json.RawMessage `json:"drafts,omitempty"`
	// Files belongs to the files editor, including unsaved buffers. It is opaque
	// here to avoid coupling persistence to the UI or the file-writing machinery.
	Files json.RawMessage `json:"files,omitempty"`
	// QuestionDrafts is an opaque, explicit Host-profile-owned answer draft
	// envelope. Loading it cannot recreate a Host interaction or submit an answer.
	QuestionDrafts json.RawMessage `json:"questionDrafts,omitempty"`
	// Submissions owns dispatch identities independently of UI checkpoint timing.
	Submissions json.RawMessage `json:"submissions,omitempty"`
}

type Store struct {
	mu       sync.Mutex
	path     string
	root     *os.Root
	data     State
	baseline []byte
	exists   bool
}

func read(path string) ([]byte, bool, error) {
	return readAt(path, nil)
}

func readAt(path string, root *os.Root) ([]byte, bool, error) {
	var (
		f   *os.File
		err error
	)
	if root != nil {
		f, err = root.Open(FileName)
	} else {
		f, err = os.Open(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if len(b) > MaxBytes {
		return nil, true, fmt.Errorf("resume file exceeds %d MiB; original preserved at %s", MaxBytes>>20, path)
	}
	return b, true, err
}

// Open is read-only. Invalid/newer files are left exactly where they were;
// callers must show the error rather than silently replace them with defaults.
func Open(dir string) (*Store, error) {
	return openStore(dir, nil)
}

// OpenInRoot reads and persists go-resume.json strictly inside root.
func OpenInRoot(dir string, root *os.Root) (*Store, error) {
	if root == nil {
		return nil, errors.New("resume: bound root handle is required")
	}
	return openStore(dir, root)
}

func openStore(dir string, root *os.Root) (*Store, error) {
	s := &Store{path: filepath.Join(dir, FileName), root: root, data: State{Version: 1}}
	b, exists, err := readAt(s.path, s.root)
	if err != nil {
		return nil, fmt.Errorf("resume: %w", err)
	}
	if exists {
		if err = json.Unmarshal(b, &s.data); err != nil {
			return nil, fmt.Errorf("cannot read resume file %s; original preserved: %w", s.path, err)
		}
		if s.data.Version != 1 {
			return nil, fmt.Errorf("unsupported resume version %d at %s; original preserved", s.data.Version, s.path)
		}
	}
	s.baseline, s.exists = b, exists
	return s, nil
}

func clone(s State) State {
	s.Layout.WorkspacePanes = append(json.RawMessage(nil), s.Layout.WorkspacePanes...)
	if s.Drafts != nil {
		drafts := make(map[string]json.RawMessage, len(s.Drafts))
		for k, v := range s.Drafts {
			drafts[k] = append(json.RawMessage(nil), v...)
		}
		s.Drafts = drafts
	}
	s.Files = append(json.RawMessage(nil), s.Files...)
	s.QuestionDrafts = append(json.RawMessage(nil), s.QuestionDrafts...)
	s.Submissions = append(json.RawMessage(nil), s.Submissions...)
	return s
}
func (s *Store) Snapshot() State { s.mu.Lock(); defer s.mu.Unlock(); return clone(s.data) }
func (s *Store) Path() string    { return s.path }

// Update commits all-or-nothing. Cross-process lock plus exact baseline prevents
// a second stale instance from overwriting unsaved work. No automatic lock
// stealing or automatic conflict resolution can discard the other writer.
func (s *Store) Update(fn func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := clone(s.data)
	fn(&next)
	next.Version = 1
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > MaxBytes {
		return fmt.Errorf("resume snapshot exceeds %d MiB; nothing was discarded", MaxBytes>>20)
	}
	if s.root == nil {
		if err = os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
			return err
		}
	}
	release, err := acquireLockAt(s.path+".lock", s.root)
	if err != nil {
		return err
	}
	defer release()
	current, exists, err := readAt(s.path, s.root)
	if err != nil {
		return err
	}
	if exists != s.exists || !bytes.Equal(current, s.baseline) {
		return ErrConflict
	}
	if bytes.Equal(b, s.baseline) {
		return nil
	}
	if s.root != nil {
		if err = rootio.WriteFileAtomic(s.root, FileName, b, 0o600); err != nil {
			return err
		}
	} else {
		tmp, err := os.CreateTemp(filepath.Dir(s.path), ".go-resume-*.json")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if _, err = tmp.Write(b); err != nil {
			tmp.Close()
			return err
		}
		if err = tmp.Sync(); err != nil {
			tmp.Close()
			return err
		}
		if err = tmp.Close(); err != nil {
			return err
		}
		if err = os.Rename(tmp.Name(), s.path); err != nil {
			return err
		}
	}
	s.data, s.baseline, s.exists = clone(next), b, true
	return nil
}

type lockOwnerInfo struct {
	PID       int    `json:"pid"`
	CreatedAt string `json:"createdAt"`
}

func acquireLock(lockPath string) (func(), error) {
	return acquireLockAt(lockPath, nil)
}

func acquireLockAt(lockPath string, root *os.Root) (func(), error) {
	const lockName = FileName + ".lock"
	for attempt := 0; attempt < 2; attempt++ {
		var (
			f   *os.File
			err error
		)
		if root != nil {
			f, err = root.OpenFile(lockName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		} else {
			f, err = os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		}
		if errors.Is(err, os.ErrExist) {
			if attempt == 0 && reclaimStaleLockAt(lockPath, root) {
				continue
			}
			return nil, ErrBusy
		}
		if err != nil {
			return nil, err
		}
		rmLock := func() {
			if root != nil {
				_ = root.Remove(lockName)
			} else {
				_ = os.Remove(lockPath)
			}
		}
		payload, err := json.Marshal(lockOwnerInfo{
			PID:       os.Getpid(),
			CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			_ = f.Close()
			rmLock()
			return nil, err
		}
		if _, err := f.Write(append(payload, '\n')); err != nil {
			_ = f.Close()
			rmLock()
			return nil, err
		}
		if err := f.Close(); err != nil {
			rmLock()
			return nil, err
		}
		return rmLock, nil
	}
	return nil, ErrBusy
}

// reclaimStaleLock removes a lock file only when it carries a valid owner PID
// whose process is confirmed dead. Empty/malformed locks or locks owned by a
// live process (including the current PID) are preserved and rejected as ErrBusy.
func reclaimStaleLock(lockPath string) bool {
	return reclaimStaleLockAt(lockPath, nil)
}

func reclaimStaleLockAt(lockPath string, root *os.Root) bool {
	const lockName = FileName + ".lock"
	var (
		raw []byte
		err error
	)
	if root != nil {
		raw, err = root.ReadFile(lockName)
	} else {
		raw, err = os.ReadFile(lockPath)
	}
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	var owner lockOwnerInfo
	if json.Unmarshal(raw, &owner) != nil || owner.PID <= 0 {
		return false
	}
	if owner.PID == os.Getpid() || lockProcessAlive(owner.PID) {
		return false
	}
	if root != nil {
		staleName := fmt.Sprintf("%s.stale.%d.%d", lockName, os.Getpid(), time.Now().UnixNano())
		if err := root.Rename(lockName, staleName); err != nil {
			return errors.Is(err, os.ErrNotExist)
		}
		_ = root.Remove(staleName)
		return true
	}
	// Atomically move the stale lock aside before removing so two concurrent
	// reclaimers cannot unlink a newly acquired live lock.
	stalePath := fmt.Sprintf("%s.stale.%d.%d", lockPath, os.Getpid(), time.Now().UnixNano())
	if err := os.Rename(lockPath, stalePath); err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	_ = os.Remove(stalePath)
	return true
}
