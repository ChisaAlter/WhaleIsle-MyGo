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
	"time"
)

// record is one journal line. Domain events carry the post-transaction item
// snapshot so replay is exact; receipts persist idempotency results. Unknown
// fields survive because commit rewrites existing lines verbatim.
type record struct {
	Type      string           `json:"type"`
	Event     *Event           `json:"event,omitempty"`
	Item      *Item            `json:"item,omitempty"`
	Receipt   *storedReceipt   `json:"receipt,omitempty"`
	Execution *Execution       `json:"execution,omitempty"`
	Cleanup   *WorktreeCleanup `json:"cleanup,omitempty"`
	Decision  *Decision        `json:"decision,omitempty"`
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
	mu         sync.Mutex
	path       string
	userData   string
	now        func() time.Time
	records    []json.RawMessage
	disk       []byte
	diskExists bool

	items      map[string]*Item
	order      []string
	events     map[string][]Event
	receipts   map[string]storedReceipt
	nextNumber int
	version    uint64

	executions     map[string]*Execution
	execOrder      []string
	cleanups       map[string]*WorktreeCleanup
	decisions      map[string][]Decision
	turnGates      map[string]*turnGateState
	subs           map[chan struct{}]bool
	sshExecFactory func(ctx context.Context, machine SSHMachine) (SSHExecutor, error)
	sshMirrorRoot  string
}

// Version is the service's mutation epoch, incremented by every committed
// write. UI shells compare it cheaply to invalidate repaints when the Host
// bridge or another surface mutates items behind their back.
func (s *Service) Version() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version
}

// Open loads the journal under userData, tolerating an absent file and
// refusing a corrupt one with the original preserved, mirroring
// internal/desktop/proactive.
func Open(userData string) (*Service, error) {
	if userData == "" {
		return nil, fmt.Errorf("captain user data directory is required")
	}
	s := &Service{
		path:       filepath.Join(userData, "assistant", "captain-items.ndjson"),
		userData:   userData,
		now:        time.Now,
		items:      map[string]*Item{},
		events:     map[string][]Event{},
		receipts:   map[string]storedReceipt{},
		nextNumber: 1,
		executions: map[string]*Execution{},
		cleanups:   map[string]*WorktreeCleanup{},
		decisions:  map[string][]Decision{},
		turnGates:  map[string]*turnGateState{},
	}
	f, err := os.Open(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s.diskExists = true
	r := bufio.NewReader(f)
	line := 0
	for {
		raw, readErr := r.ReadBytes('\n')
		s.disk = append(s.disk, raw...)
		line++
		if len(bytes.TrimSpace(raw)) > 0 {
			var rec record
			if err := json.Unmarshal(raw, &rec); err != nil {
				return nil, fmt.Errorf("captain journal line %d: %w; original file preserved", line, err)
			}
			if err := s.applyRecord(rec); err != nil {
				return nil, fmt.Errorf("captain journal line %d: %w; original file preserved", line, err)
			}
			s.records = append(s.records, bytes.Clone(bytes.TrimSpace(raw)))
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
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

// commit serializes the new records, writes the whole journal to a
// same-directory temporary file, fsyncs, verifies the on-disk journal has not
// changed since load/last commit, and atomically replaces it. Only then is the
// in-memory journal log published; callers apply state mutations after commit
// returns nil.
func (s *Service) commit(records ...record) error {
	if len(records) == 0 {
		return nil
	}
	encoded := make([]json.RawMessage, len(records))
	var next bytes.Buffer
	for _, raw := range s.records {
		next.Write(raw)
		next.WriteByte('\n')
	}
	for i := range records {
		raw, err := json.Marshal(records[i])
		if err != nil {
			return err
		}
		encoded[i] = raw
		next.Write(raw)
		next.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".captain-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(next.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	current, err := os.ReadFile(s.path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if s.diskExists != (err == nil) || !bytes.Equal(s.disk, current) {
		return fail(ErrCodeItemChanged, "captain journal changed on disk; reopen it before writing")
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.disk, s.diskExists = next.Bytes(), true
	s.records = append(s.records, encoded...)
	return nil
}
