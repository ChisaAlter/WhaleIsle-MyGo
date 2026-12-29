package captain

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// record is one journal line. Domain events carry the post-transaction item
// snapshot so replay is exact; receipts persist idempotency results. Unknown
// fields survive because daily commits only append new lines and compaction
// preserves existing lines verbatim.
type record struct {
	Type      string           `json:"type"`
	Event     *Event           `json:"event,omitempty"`
	Item      *Item            `json:"item,omitempty"`
	Receipt   *storedReceipt   `json:"receipt,omitempty"`
	Execution *Execution       `json:"execution,omitempty"`
	Cleanup   *WorktreeCleanup `json:"cleanup,omitempty"`
	Decision  *Decision        `json:"decision,omitempty"`
}

var knownRecordTypes = map[string]bool{
	"item.event":       true,
	"receipt":          true,
	"execution":        true,
	"worktree.cleanup": true,
	"decision":         true,
}

type storedReceipt struct {
	Principal string          `json:"principal"`
	RequestID string          `json:"requestId"`
	Digest    string          `json:"digest"`
	Result    json.RawMessage `json:"result"`
}

// Service is the sole journal writer in a desktop profile. The application's
// profile lock owns interprocess exclusion; mu serializes all callers.
type Service struct {
	mu              sync.Mutex
	path            string
	userData        string
	now             func() time.Time
	diskExists      bool
	diskSize        int64
	diskModTime     time.Time
	diskInfo        os.FileInfo
	diskEndsNewline bool
	recordCount     int
	unknownRecords  []json.RawMessage
	commitSeq       uint64
	needsCompact    atomic.Bool
	compacting      atomic.Bool

	items      map[string]*Item
	order      []string
	events     map[string][]Event
	receipts   map[string]storedReceipt
	nextNumber int
	version    atomic.Uint64

	executions     map[string]*Execution
	execOrder      []string
	cleanups       map[string]*WorktreeCleanup
	decisions      map[string][]Decision
	turnGates      map[string]*turnGateState
	subs           map[chan struct{}]bool
	sshExecFactory func(ctx context.Context, machine SSHMachine) (SSHExecutor, error)
	sshMirrorRoot  string

	// Optional unexported hooks for deterministic failure and scaling tests.
	writeAppend func(f *os.File, payload []byte) error
	syncFile    func(f *os.File) error
}

// Version is the service's mutation epoch, incremented by every committed
// write. UI shells compare it cheaply and lock-free to invalidate repaints
// when the Host bridge or another surface mutates items behind their back.
func (s *Service) Version() uint64 {
	return s.version.Load()
}

// Open loads the journal under userData, tolerating an absent file and
// refusing a corrupt one with the original preserved, mirroring
// internal/desktop/proactive.
func Open(userData string) (*Service, error) {
	if userData == "" {
		return nil, fmt.Errorf("captain user data directory is required")
	}
	s := &Service{
		path:            filepath.Join(userData, "assistant", "captain-items.ndjson"),
		userData:        userData,
		now:             time.Now,
		diskEndsNewline: true,
		items:           map[string]*Item{},
		events:          map[string][]Event{},
		receipts:        map[string]storedReceipt{},
		nextNumber:      1,
		executions:      map[string]*Execution{},
		cleanups:        map[string]*WorktreeCleanup{},
		decisions:       map[string][]Decision{},
		turnGates:       map[string]*turnGateState{},
	}
	f, err := os.Open(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(f)
	line := 0
	var lastByte byte
	var hasBytes bool
	for {
		raw, readErr := r.ReadBytes('\n')
		if len(raw) > 0 {
			lastByte = raw[len(raw)-1]
			hasBytes = true
		}
		line++
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 {
			var rec record
			if err := json.Unmarshal(trimmed, &rec); err != nil {
				return nil, fmt.Errorf("captain journal line %d: %w; original file preserved", line, err)
			}
			if err := s.applyRecord(rec); err != nil {
				return nil, fmt.Errorf("captain journal line %d: %w; original file preserved", line, err)
			}
			s.recordCount++
			if !knownRecordTypes[rec.Type] {
				s.unknownRecords = append(s.unknownRecords, bytes.Clone(trimmed))
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	s.recordDiskStateLocked(info)
	s.diskEndsNewline = !hasBytes || lastByte == '\n'
	if s.diskSize >= compactBytesThreshold || s.recordCount >= compactRecordsThreshold {
		s.needsCompact.Store(true)
	}
	return s, nil
}

func (s *Service) applyRecord(rec record) error {
	switch rec.Type {
	case "item.event":
		if rec.Event == nil || rec.Item == nil || rec.Item.UID == "" {
			return fmt.Errorf("invalid persisted item event")
		}
		if !validEventKind(rec.Event.Kind) {
			return fmt.Errorf("invalid persisted event kind %q", rec.Event.Kind)
		}
		item := *rec.Item
		s.items[item.UID] = &item
		s.events[item.UID] = append(s.events[item.UID], *rec.Event)
		if item.Number >= s.nextNumber {
			s.nextNumber = item.Number + 1
		}
		seen := false
		for _, uid := range s.order {
			if uid == item.UID {
				seen = true
				break
			}
		}
		if !seen {
			s.order = append(s.order, item.UID)
		}
	case "receipt":
		if rec.Receipt == nil || rec.Receipt.Principal == "" || rec.Receipt.RequestID == "" {
			return fmt.Errorf("invalid persisted receipt")
		}
		s.receipts[rec.Receipt.Principal+"\x00"+rec.Receipt.RequestID] = *rec.Receipt
	case "execution":
		if rec.Execution == nil || rec.Execution.DispatchID == "" {
			return fmt.Errorf("invalid persisted execution")
		}
		x := *rec.Execution
		if _, seen := s.executions[x.DispatchID]; !seen {
			s.execOrder = append(s.execOrder, x.DispatchID)
		}
		s.executions[x.DispatchID] = &x
	case "worktree.cleanup":
		if rec.Cleanup == nil || rec.Cleanup.DispatchID == "" {
			return fmt.Errorf("invalid persisted worktree cleanup")
		}
		c := *rec.Cleanup
		s.cleanups[c.DispatchID] = &c
	case "decision":
		if rec.Decision == nil || rec.Decision.BotID == "" || rec.Decision.Decision == "" {
			return fmt.Errorf("invalid persisted decision")
		}
		s.decisions[rec.Decision.BotID] = append(s.decisions[rec.Decision.BotID], *rec.Decision)
	case "":
		return fmt.Errorf("record type is required")
	}
	return nil
}

func validEventKind(kind string) bool {
	switch kind {
	case EventMade, EventEdited, EventStatus, EventCommented, EventLinked, EventSnoozed, EventUnsnoozed, EventReassigned:
		return true
	}
	return false
}

func (s *Service) recordDiskStateLocked(info os.FileInfo) {
	s.diskExists = true
	s.diskInfo = info
	s.diskSize = info.Size()
	s.diskModTime = info.ModTime()
}

func (s *Service) verifyDiskLocked() error {
	curInfo, err := os.Stat(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			if !s.diskExists {
				return nil
			}
			return fail(ErrCodeItemChanged, "captain journal changed on disk; reopen it before writing")
		}
		return err
	}
	if !s.diskExists {
		return fail(ErrCodeItemChanged, "captain journal changed on disk; reopen it before writing")
	}
	if s.diskInfo == nil || !os.SameFile(s.diskInfo, curInfo) ||
		curInfo.Size() != s.diskSize ||
		!curInfo.ModTime().Equal(s.diskModTime) {
		return fail(ErrCodeItemChanged, "captain journal changed on disk; reopen it before writing")
	}
	return nil
}

func (s *Service) rollbackAppendLocked(f *os.File) {
	_ = f.Close()
	if !s.diskExists {
		_ = os.Remove(s.path)
		return
	}
	// Reopen without os.O_APPEND: on Windows, O_APPEND opens with
	// FILE_APPEND_DATA only (no FILE_WRITE_DATA), so SetEndOfFile/Truncate
	// fails with Access is denied on the append handle.
	wf, err := os.OpenFile(s.path, os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	truncErr := wf.Truncate(s.diskSize)
	syncErr := wf.Sync()
	closeErr := wf.Close()
	if truncErr == nil && syncErr == nil && closeErr == nil {
		if info, statErr := os.Stat(s.path); statErr == nil && info.Size() == s.diskSize {
			s.diskInfo = info
			s.diskModTime = info.ModTime()
		}
	}
}

// commit serializes only the new records into a contiguous NDJSON buffer,
// verifies on-disk file metadata via os.Stat, appends once via O_APPEND, and
// fsyncs before closing. On partial write or sync failure, the file is
// truncated back to s.diskSize and synced so no half-line garbage remains.
// Callers apply state mutations only after commit returns nil.
func (s *Service) commit(records ...record) error {
	if len(records) == 0 {
		return nil
	}
	var payload bytes.Buffer
	payload.Grow(len(records) * 256)
	if s.diskExists && s.diskSize > 0 && !s.diskEndsNewline {
		payload.WriteByte('\n')
	}
	for i := range records {
		raw, err := json.Marshal(records[i])
		if err != nil {
			return err
		}
		payload.Write(raw)
		payload.WriteByte('\n')
	}
	if err := s.verifyDiskLocked(); err != nil {
		return err
	}
	if !s.diskExists {
		if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	buf := payload.Bytes()
	if s.writeAppend != nil {
		err = s.writeAppend(f, buf)
	} else {
		var n int
		n, err = f.Write(buf)
		if err == nil && n != len(buf) {
			err = io.ErrShortWrite
		}
	}
	if err == nil {
		if s.syncFile != nil {
			err = s.syncFile(f)
		} else {
			err = f.Sync()
		}
	}
	if err != nil {
		s.rollbackAppendLocked(f)
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.recordDiskStateLocked(info)
	s.diskEndsNewline = true
	s.recordCount += len(records)
	s.commitSeq++
	if s.diskSize >= compactBytesThreshold || s.recordCount >= compactRecordsThreshold {
		s.needsCompact.Store(true)
	}
	return nil
}
