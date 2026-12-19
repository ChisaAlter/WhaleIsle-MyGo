package projectlegacy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// storageUnitEnvelope is the storage-json single-layout document
// (storage-json/lib/index.js serialize): the file is always the current net
// state, so reading it is reading the last committed snapshot.
type storageUnitEnvelope struct {
	Unit struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
	} `json:"unit"`
	Tables map[string]map[string]json.RawMessage `json:"tables"`
}

// Snapshot is one consistent read of the legacy project data.
type Snapshot struct {
	Catalog Catalog
	// LockHeld reports that a live writer lock was present at read time:
	// the file is still the last committed state (writes publish atomically),
	// but a running Host may have newer in-memory state. Surfaced, never hidden.
	LockHeld  bool
	LockStale bool
	// Path is the catalog file read; Home the DSH_HOME root.
	Path string
	Home string
}

// CatalogPath locates the 0.1.0 catalog inside a DSH_HOME root.
func CatalogPath(home string) string {
	return filepath.Join(home, "storages", "whale_project_local.json")
}

// LockPath locates the cross-process writer lock (lib/files.js:73-77).
func LockPath(home string) string {
	return filepath.Join(home, "project-writer.lock")
}

const (
	writerStaleMs             = int64(5 * 60 * 1000) // lib/files.js WRITER_STALE_MS
	writerLockMaxAgeDeviation = int64(30 * 1000)
)

// HasCatalog reports whether a legacy catalog exists under home.
func HasCatalog(home string) bool {
	if home == "" {
		return false
	}
	info, err := os.Stat(CatalogPath(home))
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// LockState inspects the writer lock without ever mutating it. A lock whose
// mtime is refreshed within the stale window belongs to a live writer
// (lib/files.js heartbeat); older locks are stale crash residue.
func LockState(home string, nowMs int64) (held, stale bool) {
	info, err := os.Stat(LockPath(home))
	if err != nil {
		return false, false
	}
	age := nowMs - info.ModTime().UnixMilli()
	if age < 0 {
		age = 0
	}
	if age >= writerStaleMs {
		return false, true
	}
	return true, false
}

// ReadCatalog reads the catalog file once, tolerating per-record corruption.
// The file publish protocol is atomic replace (storage-json atomic.js), so a
// successful parse is always one committed snapshot; a parse failure of the
// envelope itself is reported as an error, never papered over.
func ReadCatalog(home string, nowMs int64) (Snapshot, error) {
	snap := Snapshot{Home: home, Path: CatalogPath(home)}
	if home == "" {
		return snap, errors.New("projectlegacy: DSH_HOME is empty")
	}
	raw, err := os.ReadFile(snap.Path)
	if err != nil {
		return snap, err
	}
	var envelope storageUnitEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return snap, fmt.Errorf("projectlegacy: catalog is not valid JSON: %w", err)
	}
	if envelope.Unit.Name != "whale_project_local" {
		return snap, fmt.Errorf("projectlegacy: foreign or missing unit header %q", envelope.Unit.Name)
	}
	// Envelope version 1 holds catalog content versions 1 and 2; v1 rows were
	// migrated in-place by the plugin's migrateCatalog, so a still-v1 catalog
	// means the plugin never opened it after the format change. Both shapes
	// share the fields the importer needs; the v1-only extras are ignored.
	state, ok := envelope.Tables["state"]
	if !ok {
		return snap, errors.New("projectlegacy: catalog has no state table")
	}
	row, ok := state["catalog"]
	if !ok {
		return snap, errors.New("projectlegacy: state table has no catalog row")
	}
	catalog, err := decodeCatalogLenient(row)
	if err != nil {
		return snap, err
	}
	snap.Catalog = catalog
	snap.LockHeld, snap.LockStale = LockState(home, nowMs)
	return snap, nil
}

func decodeCatalogLenient(raw json.RawMessage) (Catalog, error) {
	var rows catalogRows
	if err := json.Unmarshal(raw, &rows); err != nil {
		return Catalog{}, fmt.Errorf("projectlegacy: catalog row is not valid JSON: %w", err)
	}
	catalog := Catalog{Version: rows.Version, Revision: rows.Revision}
	decodeEach(rows.Projects, "projects", &catalog.Projects, &catalog.Skipped, func() any { return &Project{} })
	decodeEach(rows.Workstreams, "workstreams", &catalog.Workstreams, &catalog.Skipped, func() any { return &Workstream{} })
	decodeEach(rows.Workers, "workers", &catalog.Workers, &catalog.Skipped, func() any { return &Worker{} })
	decodeEach(rows.Requests, "requests", &catalog.Requests, &catalog.Skipped, func() any { return &Request{} })
	decodeEach(rows.Deliveries, "deliveries", &catalog.Deliveries, &catalog.Skipped, func() any { return &Delivery{} })
	return catalog, nil
}

// decodeEach unmarshals rows individually, appending decode failures to
// skipped with their collection and index. A row that parses but loses its
// identity fields is skipped as well — importing a record you cannot name is
// worse than dropping it.
func decodeEach[T any](raws []json.RawMessage, collection string, out *[]T, skipped *[]SkipReason, factory func() any) {
	for i, raw := range raws {
		row := factory()
		if err := json.Unmarshal(raw, row); err != nil {
			*skipped = append(*skipped, SkipReason{Collection: collection, Index: i, Reason: "invalid JSON: " + err.Error()})
			continue
		}
		typed, ok := row.(*T)
		if !ok {
			*skipped = append(*skipped, SkipReason{Collection: collection, Index: i, Reason: "internal decode mismatch"})
			continue
		}
		*out = append(*out, *typed)
	}
}
