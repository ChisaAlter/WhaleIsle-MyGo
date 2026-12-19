package bots

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
)

// compact.go rewrites the append-only journal to current snapshots once it
// grows past the thresholds below. Inbox mail and routine run history make
// the journal grow at runtime pace rather than user-mutation pace, so
// compaction is a correctness-of-size concern, not an optimization.
//
// Snapshot discipline: one record per live entity in current order, the
// audit tail, meta, import markers and a final sections.order record.
// Records of types this version does not know are copied verbatim at the
// end (their relative order preserved) so a newer version's data survives
// a round-trip — the same guarantee commit gives for unknown fields.

var (
	// compactBytesThreshold triggers compaction past 4 MiB of journal.
	compactBytesThreshold int64 = 4 << 20
	// compactRecordsThreshold triggers compaction past 20k records.
	compactRecordsThreshold = 20_000
)

var compactKnownTypes = map[string]bool{
	"item": true, "item.delete": true,
	"section": true, "section.delete": true, "sections.order": true,
	"routine": true, "routine.delete": true,
	"task": true, "task.delete": true,
	"audit.append": true, "meta": true, "import": true,
	"roomRuntime": true,
	"roomPlan":    true,
}

type compactSnapshot struct {
	path           string
	commitSeq      uint64
	items          []Item
	sections       []Section
	routines       []Routine
	tasks          []Task
	roomRuntimes   []*RoomRuntime
	roomPlans      []RoomPlan
	audit          []AuditEntry
	meta           Meta
	imports        []ImportMarker
	sectionOrder   []string
	unknownRecords []json.RawMessage
}

func (s *Service) captureCompactSnapshotLocked() compactSnapshot {
	snap := compactSnapshot{
		path:      s.path,
		commitSeq: s.commitSeq,
		meta:      s.meta,
	}
	for _, id := range s.itemOrder {
		if item, ok := s.items[id]; ok {
			snap.items = append(snap.items, cloneItem(item))
		}
	}
	for _, id := range s.sectionOrder {
		if sec, ok := s.sections[id]; ok {
			snap.sections = append(snap.sections, *sec)
		}
	}
	for _, id := range s.routineOrder {
		if routine, ok := s.routines[id]; ok {
			snap.routines = append(snap.routines, cloneRoutine(routine))
		}
	}
	for _, id := range s.taskOrder {
		if task, ok := s.tasks[id]; ok {
			snap.tasks = append(snap.tasks, cloneTask(task))
		}
	}
	for _, roomID := range s.roomRuntimeOrder() {
		if rt, ok := s.roomRuntimes[roomID]; ok {
			snap.roomRuntimes = append(snap.roomRuntimes, rt.clone())
		}
	}
	for _, id := range s.roomPlanOrder {
		if p, ok := s.roomPlans[id]; ok {
			snap.roomPlans = append(snap.roomPlans, *p)
		}
	}
	if len(s.audit) > 0 {
		snap.audit = append([]AuditEntry(nil), s.audit...)
	}
	if len(s.imports) > 0 {
		keys := make([]string, 0, len(s.imports))
		for k := range s.imports {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			snap.imports = append(snap.imports, s.imports[k])
		}
	}
	if len(s.sectionOrder) > 0 {
		snap.sectionOrder = append([]string(nil), s.sectionOrder...)
	}
	if len(s.unknownRecords) > 0 {
		snap.unknownRecords = make([]json.RawMessage, len(s.unknownRecords))
		for i, raw := range s.unknownRecords {
			snap.unknownRecords[i] = bytes.Clone(raw)
		}
	}
	return snap
}

func serializeAndWriteCompactTemp(snap compactSnapshot) (string, int, error) {
	var next bytes.Buffer
	count := 0
	write := func(rec record) error {
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		next.Write(raw)
		next.WriteByte('\n')
		count++
		return nil
	}
	for i := range snap.items {
		cp := snap.items[i]
		if err := write(record{Type: "item", Item: &cp}); err != nil {
			return "", 0, err
		}
	}
	for i := range snap.sections {
		cp := snap.sections[i]
		if err := write(record{Type: "section", Section: &cp}); err != nil {
			return "", 0, err
		}
	}
	for i := range snap.routines {
		cp := snap.routines[i]
		if err := write(record{Type: "routine", Routine: &cp}); err != nil {
			return "", 0, err
		}
	}
	for i := range snap.tasks {
		cp := snap.tasks[i]
		if err := write(record{Type: "task", Task: &cp}); err != nil {
			return "", 0, err
		}
	}
	for _, rt := range snap.roomRuntimes {
		if err := write(record{Type: "roomRuntime", RoomRuntime: rt}); err != nil {
			return "", 0, err
		}
	}
	for i := range snap.roomPlans {
		cp := snap.roomPlans[i]
		if err := write(record{Type: "roomPlan", RoomPlan: &cp}); err != nil {
			return "", 0, err
		}
	}
	for i := range snap.audit {
		cp := snap.audit[i]
		if err := write(record{Type: "audit.append", Audit: &cp}); err != nil {
			return "", 0, err
		}
	}
	if snap.meta != (Meta{}) {
		meta := snap.meta
		if err := write(record{Type: "meta", Meta: &meta}); err != nil {
			return "", 0, err
		}
	}
	for i := range snap.imports {
		cp := snap.imports[i]
		if err := write(record{Type: "import", Import: &cp}); err != nil {
			return "", 0, err
		}
	}
	if len(snap.sectionOrder) > 0 {
		if err := write(record{Type: "sections.order", SectionOrder: snap.sectionOrder}); err != nil {
			return "", 0, err
		}
	}
	for _, raw := range snap.unknownRecords {
		next.Write(raw)
		next.WriteByte('\n')
		count++
	}

	dir := filepath.Dir(snap.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	f, err := os.CreateTemp(dir, ".bots-compact-*.tmp")
	if err != nil {
		return "", 0, err
	}
	tmp := f.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(next.Bytes()); err != nil {
		_ = f.Close()
		return "", 0, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	cleanupTmp = false
	return tmp, count, nil
}

// compactLocked rewrites the journal while the caller already holds s.mu.
func (s *Service) compactLocked() error {
	if err := s.verifyDiskLocked(); err != nil {
		return err
	}
	snap := s.captureCompactSnapshotLocked()
	tmp, count, err := serializeAndWriteCompactTemp(snap)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := s.verifyDiskLocked(); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.recordDiskStateLocked(info)
	s.diskEndsNewline = true
	s.recordCount = count
	s.needsCompact.Store(false)
	return nil
}

// compactThreePhase snapshots under s.mu, serializes and fsyncs the temp file
// outside s.mu so readers are not stalled, then re-acquires s.mu to verify no
// concurrent commit or external edit occurred before atomic rename.
func (s *Service) compactThreePhase() (raced bool, err error) {
	s.mu.Lock()
	if err := s.verifyDiskLocked(); err != nil {
		s.mu.Unlock()
		return false, err
	}
	snap := s.captureCompactSnapshotLocked()
	s.mu.Unlock()

	tmp, count, err := serializeAndWriteCompactTemp(snap)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commitSeq != snap.commitSeq {
		return true, nil
	}
	if err := s.verifyDiskLocked(); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return false, err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}
	s.recordDiskStateLocked(info)
	s.diskEndsNewline = true
	s.recordCount = count
	s.needsCompact.Store(false)
	return false, nil
}

// maybeCompact runs compaction outside s.mu when either threshold is exceeded.
// Compaction failure is non-fatal by design: the journal stays correct
// append-only, and the next mutation retries.
func (s *Service) maybeCompact() {
	if !s.needsCompact.Load() {
		return
	}
	if !s.compacting.CompareAndSwap(false, true) {
		return
	}
	defer s.compacting.Store(false)

	s.mu.Lock()
	overThreshold := s.diskSize >= compactBytesThreshold || s.recordCount >= compactRecordsThreshold
	if !overThreshold {
		s.needsCompact.Store(false)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	_, _ = s.compactThreePhase()
}

// Compact forces one compaction pass; exported for tests and ops.
func (s *Service) Compact() error {
	raced, err := s.compactThreePhase()
	if err != nil {
		return err
	}
	if !raced {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactLocked()
}
