// Package projectlegacy reads the carried dsh-project 0.1.0 catalog and
// materials read-only, and imports legacy requests into Captain work items.
//
// On-disk format (verified against the rc.5 runtime):
//   - catalog: <DSH_HOME>/storages/whale_project_local.json — the storage-json
//     backend's single-layout document
//     {unit:{name,version}, global, tables:{state:{catalog:<v2 catalog>}}}
//     (storage-json/lib/index.js serialize/parse, single unit at
//     `<root>/<name>.json`; root configured as dshHomePath('storages') in
//     deepseek-harness packages/bundle/base/cordis.patch.yml:192-195).
//   - materials: <DSH_HOME>/projects/<projectId>/{notes.md, preferences.md,
//     charter.md, research-hosts.txt, decisions.md, docs/} — created by
//     projectDirectory (dsh-project lib/files.js:44-48).
//   - writer lock: <DSH_HOME>/project-writer.lock {pid, generation} with a
//     30s heartbeat and a 5-minute stale window (lib/files.js:73-77).
//
// Everything in this package is read-only against those locations.
package projectlegacy

import "encoding/json"

// Catalog is the dsh-project 0.1.0 v2 catalog shape (lib/domain.js:67-68),
// decoded leniently: unknown fields are ignored and malformed rows are
// skipped per-record with a reason instead of failing the whole read.
type Catalog struct {
	Version     int          `json:"version"`
	Revision    int          `json:"revision"`
	Projects    []Project    `json:"projects"`
	Workstreams []Workstream `json:"workstreams"`
	Workers     []Worker     `json:"workers"`
	Requests    []Request    `json:"requests"`
	Deliveries  []Delivery   `json:"deliveries"`
	Skipped     []SkipReason `json:"-"`
}

// SkipReason records one row dropped during lenient decoding.
type SkipReason struct {
	Collection string `json:"collection"`
	Index      int    `json:"index"`
	Reason     string `json:"reason"`
}

// Project mirrors lib/domain.js:5-7.
type Project struct {
	ID                        string   `json:"id"`
	Title                     string   `json:"title"`
	WorkspaceID               string   `json:"workspaceId,omitempty"`
	CanonicalWorkingDirectory string   `json:"canonicalWorkingDirectory"`
	DirectoryIdentity         string   `json:"directoryIdentity"`
	CoordinatorSessionID      string   `json:"coordinatorSessionId"`
	StorageRoot               string   `json:"storageRoot"`
	Lifecycle                 string   `json:"lifecycle"` // creating|ready|archived
	Paused                    bool     `json:"paused"`
	Diagnostics               []string `json:"diagnostics,omitempty"`
	CreatedAt                 int64    `json:"createdAt"`
	UpdatedAt                 int64    `json:"updatedAt"`
}

// Request mirrors lib/domain.js:36-38 with its version/queue/ask shapes.
type Request struct {
	ID         string           `json:"id"`
	ProjectID  string           `json:"projectId"`
	Title      string           `json:"title"`
	Revision   int              `json:"revision"`
	Versions   []RequestVersion `json:"versions"`
	Queue      *RequestQueue    `json:"queue,omitempty"`
	Ask        *HumanAsk        `json:"ask,omitempty"`
	ArchivedAt int64            `json:"archivedAt,omitempty"`
	CreatedAt  int64            `json:"createdAt"`
	UpdatedAt  int64            `json:"updatedAt"`
}

// RequestVersion mirrors lib/domain.js:21.
type RequestVersion struct {
	Revision    int      `json:"revision"`
	Title       string   `json:"title,omitempty"`
	Goal        string   `json:"goal"`
	Constraints []string `json:"constraints,omitempty"`
	Conditions  []string `json:"conditions,omitempty"`
	Scope       string   `json:"scope"`
	WritePaths  []string `json:"writePaths,omitempty"`
	At          int64    `json:"at"`
}

// RequestQueue mirrors lib/domain.js:22-24.
type RequestQueue struct {
	State     string `json:"state"` // discussing|queued|active|cancelled
	Order     *int   `json:"order,omitempty"`
	Released  bool   `json:"released,omitempty"`
	Suspended bool   `json:"suspended,omitempty"`
}

// HumanAsk mirrors lib/domain.js:25-27.
type HumanAsk struct {
	ID              string   `json:"id"`
	RequestRevision int      `json:"requestRevision"`
	Question        string   `json:"question"`
	Options         []string `json:"options,omitempty"`
	IfUnanswered    string   `json:"ifUnanswered,omitempty"`
	By              string   `json:"by"`
	At              int64    `json:"at"`
}

// Workstream mirrors lib/domain.js:54-60 — imported only for dependency
// context in the legacy view.
type Workstream struct {
	ID        string   `json:"id"`
	ProjectID string   `json:"projectId"`
	Title     string   `json:"title"`
	Status    string   `json:"status"`
	BlockedBy []string `json:"blockedBy,omitempty"`
}

// Worker mirrors lib/domain.js:61-66 (view context only).
type Worker struct {
	SessionID    string `json:"sessionId"`
	ProjectID    string `json:"projectId"`
	WorkstreamID string `json:"workstreamId"`
	Role         string `json:"role"`
	Phase        string `json:"phase"`
}

// Delivery mirrors lib/domain.js:40-41 (view context only).
type Delivery struct {
	ID              string   `json:"id"`
	ProjectID       string   `json:"projectId"`
	RequestID       string   `json:"requestId"`
	RequestRevision int      `json:"requestRevision"`
	Title           string   `json:"title"`
	Summary         string   `json:"summary"`
	Outcome         string   `json:"outcome"`
	Evidence        []string `json:"evidence,omitempty"`
	RemainingIssues []string `json:"remainingIssues,omitempty"`
	Status          string   `json:"status"`
	At              int64    `json:"at"`
}

// catalogRows is the lenient intermediate: every collection decays to raw
// messages so one corrupt row skips instead of failing the read.
type catalogRows struct {
	Version     int               `json:"version"`
	Revision    int               `json:"revision"`
	Projects    []json.RawMessage `json:"projects"`
	Workstreams []json.RawMessage `json:"workstreams"`
	Workers     []json.RawMessage `json:"workers"`
	Requests    []json.RawMessage `json:"requests"`
	Deliveries  []json.RawMessage `json:"deliveries"`
}
