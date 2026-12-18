package bots

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

const (
	// compactBytesThreshold triggers compaction past 4 MiB of journal.
	compactBytesThreshold = 4 << 20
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

// compactLocked rewrites the journal; caller must hold s.mu and the write
// must be quiescent (no other writer exists by design — the service is the
// sole owner, and the disk-verification still fences external edits).
func (s *Service) compactLocked() error {
	var next bytes.Buffer
	records := []json.RawMessage{}
	write := func(rec record) error {
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		next.Write(raw)
		next.WriteByte('\n')
		records = append(records, raw)
		return nil
	}
	for _, id := range s.itemOrder {
		if item, ok := s.items[id]; ok {
			cp := cloneItem(item)
			if err := write(record{Type: "item", Item: &cp}); err != nil {
				return err
			}
		}
	}
	for _, id := range s.sectionOrder {
		if sec, ok := s.sections[id]; ok {
			cp := *sec
			if err := write(record{Type: "section", Section: &cp}); err != nil {
				return err
			}
		}
	}
	for _, id := range s.routineOrder {
		if routine, ok := s.routines[id]; ok {
			cp := cloneRoutine(routine)
			if err := write(record{Type: "routine", Routine: &cp}); err != nil {
				return err
			}
		}
	}
	for _, id := range s.taskOrder {
		if task, ok := s.tasks[id]; ok {
			cp := cloneTask(task)
			if err := write(record{Type: "task", Task: &cp}); err != nil {
				return err
			}
		}
	}
	for _, roomID := range s.roomRuntimeOrder() {
		if rt, ok := s.roomRuntimes[roomID]; ok {
			cp := rt.clone()
			if err := write(record{Type: "roomRuntime", RoomRuntime: cp}); err != nil {
				return err
			}
		}
	}
	for _, id := range s.roomPlanOrder {
		if p, ok := s.roomPlans[id]; ok {
			cp := *p
			if err := write(record{Type: "roomPlan", RoomPlan: &cp}); err != nil {
				return err
			}
		}
	}
	for _, entry := range s.audit {
		cp := entry
		if err := write(record{Type: "audit.append", Audit: &cp}); err != nil {
			return err
		}
	}
	if s.meta != (Meta{}) {
		meta := s.meta
		if err := write(record{Type: "meta", Meta: &meta}); err != nil {
			return err
		}
	}
	for _, marker := range s.imports {
		cp := marker
		if err := write(record{Type: "import", Import: &cp}); err != nil {
			return err
		}
	}
	if len(s.sectionOrder) > 0 {
		order := append([]string(nil), s.sectionOrder...)
		if err := write(record{Type: "sections.order", SectionOrder: order}); err != nil {
			return err
		}
	}
	// Unknown record types survive verbatim in their original relative order.
	for _, raw := range s.records {
		var probe struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			continue
		}
		if compactKnownTypes[probe.Type] || probe.Type == "" {
			continue
		}
		next.Write(raw)
		next.WriteByte('\n')
		records = append(records, bytes.Clone(raw))
	}
	return s.replaceJournalLocked(next.Bytes(), records)
}

// replaceJournalLocked shares commit's atomic discipline: same-directory
// temp file, fsync, disk-drift verification, rename.
func (s *Service) replaceJournalLocked(content []byte, records []json.RawMessage) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".bots-compact-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(content); err != nil {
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
	s.disk, s.diskExists = append([]byte(nil), content...), true
	s.records = records
	return nil
}

// maybeCompactLocked runs compaction when either threshold is exceeded.
// Compaction failure is non-fatal by design: the journal stays correct
// append-only, and the next mutation retries.
func (s *Service) maybeCompactLocked() {
	if len(s.disk) < compactBytesThreshold && len(s.records) < compactRecordsThreshold {
		return
	}
	_ = s.compactLocked()
}

// Compact forces one compaction pass; exported for tests and ops.
func (s *Service) Compact() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactLocked()
}
