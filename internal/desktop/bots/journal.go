package bots

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// record is one journal line. Records are immutable once written: commit
// rewrites existing lines verbatim, so unknown fields and record types
// introduced by newer versions survive round-trips through this one.
type record struct {
	Type        string        `json:"type"`
	Item        *Item         `json:"item,omitempty"`
	ItemID      string        `json:"itemId,omitempty"`
	Section     *Section      `json:"section,omitempty"`
	SectionID   string        `json:"sectionId,omitempty"`
	Routine     *Routine      `json:"routine,omitempty"`
	RoutineID   string        `json:"routineId,omitempty"`
	Task        *Task         `json:"task,omitempty"`
	TaskID      string        `json:"taskId,omitempty"`
	Audit       *AuditEntry   `json:"audit,omitempty"`
	Meta        *Meta         `json:"meta,omitempty"`
	Import      *ImportMarker `json:"import,omitempty"`
	RoomRuntime *RoomRuntime  `json:"roomRuntime,omitempty"`
	RoomPlan    *RoomPlan     `json:"roomPlan,omitempty"`
	// SectionOrder replaces the section ordering wholesale (section/move).
	SectionOrder []string `json:"sectionOrder,omitempty"`
}

// Meta holds catalog-level scalars (index.js CatalogSchema top-level fields).
type Meta struct {
	TriggerToken         string `json:"triggerToken"`
	AvatarShapeMigration int    `json:"avatarShapeMigration"`
}

// ImportMarker records a completed one-time import from the plugin catalog.
type ImportMarker struct {
	SourceHash string `json:"sourceHash"`
	At         int64  `json:"at"`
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

	items         map[string]*Item
	itemOrder     []string
	sections      map[string]*Section
	sectionOrder  []string
	routines      map[string]*Routine
	routineOrder  []string
	tasks         map[string]*Task
	taskOrder     []string
	roomRuntimes  map[string]*RoomRuntime
	roomPlans     map[string]*RoomPlan
	roomPlanOrder []string
	audit         []AuditEntry
	meta          Meta
	imports       map[string]ImportMarker

	version uint64
	active  bool
	subs    map[chan struct{}]bool
}

// Version is the service's mutation epoch, incremented by every committed
// write. UI shells compare it cheaply to invalidate repaints.
func (s *Service) Version() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version
}

// Dir returns the native bots storage root under userData.
func Dir(userData string) string {
	return filepath.Join(userData, "assistant", "bots")
}

// Open loads the journal under userData, tolerating an absent file and
// refusing a corrupt one with the original preserved, mirroring
// internal/desktop/captain. The returned service is never active: the legacy
// dshbot plugin remains the sole catalog writer until phase 6e, and memory
// writes through an inactive service are refused (activeForTest only).
func Open(userData string) (*Service, error) {
	if userData == "" {
		return nil, fmt.Errorf("bots user data directory is required")
	}
	s := &Service{
		path:         filepath.Join(Dir(userData), "bots-catalog.ndjson"),
		userData:     userData,
		now:          time.Now,
		items:        map[string]*Item{},
		sections:     map[string]*Section{},
		routines:     map[string]*Routine{},
		tasks:        map[string]*Task{},
		imports:      map[string]ImportMarker{},
		roomRuntimes: map[string]*RoomRuntime{},
		roomPlans:    map[string]*RoomPlan{},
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
				return nil, fmt.Errorf("bots journal line %d: %w; original file preserved", line, err)
			}
			if err := s.applyRecord(rec); err != nil {
				return nil, fmt.Errorf("bots journal line %d: %w; original file preserved", line, err)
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
	case "item":
		if rec.Item == nil || rec.Item.ID == "" {
			return fmt.Errorf("invalid persisted item")
		}
		item := *rec.Item
		if _, seen := s.items[item.ID]; !seen {
			s.itemOrder = append(s.itemOrder, item.ID)
		}
		s.items[item.ID] = &item
	case "item.delete":
		if rec.ItemID == "" {
			return fmt.Errorf("invalid persisted item delete")
		}
		delete(s.items, rec.ItemID)
		s.itemOrder = removeString(s.itemOrder, rec.ItemID)
	case "section":
		if rec.Section == nil || rec.Section.ID == "" {
			return fmt.Errorf("invalid persisted section")
		}
		sec := *rec.Section
		if _, seen := s.sections[sec.ID]; !seen {
			s.sectionOrder = append(s.sectionOrder, sec.ID)
		}
		s.sections[sec.ID] = &sec
	case "section.delete":
		if rec.SectionID == "" {
			return fmt.Errorf("invalid persisted section delete")
		}
		delete(s.sections, rec.SectionID)
		s.sectionOrder = removeString(s.sectionOrder, rec.SectionID)
	case "routine":
		if rec.Routine == nil || rec.Routine.ID == "" {
			return fmt.Errorf("invalid persisted routine")
		}
		r := *rec.Routine
		if _, seen := s.routines[r.ID]; !seen {
			s.routineOrder = append(s.routineOrder, r.ID)
		}
		s.routines[r.ID] = &r
	case "routine.delete":
		if rec.RoutineID == "" {
			return fmt.Errorf("invalid persisted routine delete")
		}
		delete(s.routines, rec.RoutineID)
		s.routineOrder = removeString(s.routineOrder, rec.RoutineID)
	case "task":
		if rec.Task == nil || rec.Task.ID == "" {
			return fmt.Errorf("invalid persisted task")
		}
		t := *rec.Task
		if _, seen := s.tasks[t.ID]; !seen {
			s.taskOrder = append(s.taskOrder, t.ID)
		}
		s.tasks[t.ID] = &t
	case "roomRuntime":
		if rec.RoomRuntime == nil || rec.RoomRuntime.RoomID == "" {
			return fmt.Errorf("invalid persisted room runtime")
		}
		rt := *rec.RoomRuntime
		s.roomRuntimes[rt.RoomID] = &rt
	case "roomPlan":
		if rec.RoomPlan == nil || rec.RoomPlan.ID == "" {
			return fmt.Errorf("invalid persisted room plan")
		}
		p := *rec.RoomPlan
		if _, seen := s.roomPlans[p.ID]; !seen {
			s.roomPlanOrder = append(s.roomPlanOrder, p.ID)
		}
		s.roomPlans[p.ID] = &p
	case "task.delete":
		if rec.TaskID == "" {
			return fmt.Errorf("invalid persisted task delete")
		}
		delete(s.tasks, rec.TaskID)
		s.taskOrder = removeString(s.taskOrder, rec.TaskID)
	case "audit.append":
		if rec.Audit == nil || rec.Audit.ID == "" {
			return fmt.Errorf("invalid persisted audit entry")
		}
		s.audit = append(s.audit, *rec.Audit)
		if len(s.audit) > AuditKeep {
			s.audit = append([]AuditEntry(nil), s.audit[len(s.audit)-AuditKeep:]...)
		}
	case "sections.order":
		filtered := make([]string, 0, len(rec.SectionOrder))
		for _, id := range rec.SectionOrder {
			if _, ok := s.sections[id]; ok {
				filtered = append(filtered, id)
			}
		}
		for _, id := range s.sectionOrder {
			seen := false
			for _, kept := range filtered {
				if kept == id {
					seen = true
					break
				}
			}
			if !seen {
				if _, ok := s.sections[id]; ok {
					filtered = append(filtered, id)
				}
			}
		}
		s.sectionOrder = filtered
	case "meta":
		if rec.Meta == nil {
			return fmt.Errorf("invalid persisted meta")
		}
		s.meta = *rec.Meta
	case "import":
		if rec.Import == nil || rec.Import.SourceHash == "" {
			return fmt.Errorf("invalid persisted import marker")
		}
		s.imports[rec.Import.SourceHash] = *rec.Import
	case "":
		return fmt.Errorf("record type is required")
	}
	return nil
}

// commit serializes the new records, writes the whole journal to a
// same-directory temporary file, fsyncs, verifies the on-disk journal has not
// changed since load/last commit, and atomically replaces it. Only then is the
// journal log published; callers apply state mutations after commit returns
// nil — the whole transaction lands before any publish.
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
	f, err := os.CreateTemp(filepath.Dir(s.path), ".bots-*.tmp")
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
		return fmt.Errorf("bots journal changed on disk; reopen it before writing")
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.disk, s.diskExists = next.Bytes(), true
	s.records = append(s.records, encoded...)
	return nil
}

// mutate runs fn under the service lock; fn stages entity changes on the
// transaction and returns the records to commit. State is only published when
// the commit succeeds.
func (s *Service) mutate(fn func(tx *tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := &tx{s: s, records: nil}
	if err := fn(t); err != nil {
		return err
	}
	if len(t.records) == 0 {
		return nil
	}
	if err := s.commit(t.records...); err != nil {
		return err
	}
	for _, rec := range t.records {
		if err := s.applyRecord(rec); err != nil {
			return fmt.Errorf("committed record failed replay: %w", err)
		}
	}
	s.version++
	s.maybeCompactLocked()
	s.notifyLocked()
	return nil
}

func (s *Service) notifyLocked() {
	if s.subs == nil {
		return
	}
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Subscribe returns a channel signalled (non-blocking) on every committed
// mutation, and a cancel function.
func (s *Service) Subscribe() (<-chan struct{}, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs == nil {
		s.subs = map[chan struct{}]bool{}
	}
	ch := make(chan struct{}, 1)
	s.subs[ch] = true
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subs, ch)
	}
}

// tx stages one atomic transaction: the records and the post-commit entity
// state are computed up front so a validation failure writes nothing.
type tx struct {
	s       *Service
	records []record
}

func (t *tx) putItem(item Item) {
	cp := item
	t.records = append(t.records, record{Type: "item", Item: &cp})
}

func (t *tx) deleteItem(id string) {
	t.records = append(t.records, record{Type: "item.delete", ItemID: id})
}

func (t *tx) putSection(sec Section) {
	cp := sec
	t.records = append(t.records, record{Type: "section", Section: &cp})
}

func (t *tx) deleteSection(id string) {
	t.records = append(t.records, record{Type: "section.delete", SectionID: id})
}

func (t *tx) putRoutine(r Routine) {
	cp := r
	t.records = append(t.records, record{Type: "routine", Routine: &cp})
}

func (t *tx) deleteRoutine(id string) {
	t.records = append(t.records, record{Type: "routine.delete", RoutineID: id})
}

func (t *tx) putTask(task Task) {
	cp := task
	t.records = append(t.records, record{Type: "task", Task: &cp})
}

func (t *tx) appendAudit(entry AuditEntry) {
	cp := entry
	t.records = append(t.records, record{Type: "audit.append", Audit: &cp})
}

func (t *tx) putMeta(meta Meta) {
	cp := meta
	t.records = append(t.records, record{Type: "meta", Meta: &cp})
}

func (t *tx) putImport(marker ImportMarker) {
	cp := marker
	t.records = append(t.records, record{Type: "import", Import: &cp})
}

// roomRuntimeOrder returns deterministic (sorted) room ids for compaction.
func (s *Service) roomRuntimeOrder() []string {
	out := make([]string, 0, len(s.roomRuntimes))
	for id := range s.roomRuntimes {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (t *tx) putRoomRuntime(rt RoomRuntime) {
	cp := rt
	t.records = append(t.records, record{Type: "roomRuntime", RoomRuntime: &cp})
}

func (t *tx) putRoomPlan(p RoomPlan) {
	cp := p
	t.records = append(t.records, record{Type: "roomPlan", RoomPlan: &cp})
}

// nowMs returns the service clock in the plugin's millisecond epoch format.
func (s *Service) nowMs() int64 {
	return s.now().UnixMilli()
}

func removeString(list []string, id string) []string {
	out := list[:0]
	for _, v := range list {
		if v != id {
			out = append(out, v)
		}
	}
	for i := len(out); i < len(list); i++ {
		list[i] = ""
	}
	return out
}

// activeForTest flips the memory-write gate. Nothing outside tests may call
// this in phase 6a: while the legacy plugin is mounted it owns the memory
// files, and dual writers would corrupt the CAS revisions.
func (s *Service) activeForTest() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = true
}

// ActivateMemoryWrites flips the memory-write gate for production use. The
// phase-6b contract: exactly one activation path exists — the app flips it
// after a successful first-enable import, in the same run where the legacy
// dshbot plugin is no longer mounted, so the memory files never have dual
// writers. Activation is one-way for the process lifetime.
func (s *Service) ActivateMemoryWrites() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = true
}

// NowMs exposes the service clock in the plugin's unix-ms epoch. The routine
// scheduler consumes it so tests pinning the clock see one consistent 'now'
// across scan, queue and settle.
func (s *Service) NowMs() int64 {
	return s.nowMs()
}

// SetClockForTest overrides the service clock; passing nil restores the real
// clock. Nothing outside tests may call this — production time is real time.
func (s *Service) SetClockForTest(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now == nil {
		s.now = time.Now
		return
	}
	s.now = now
}
