// Package bots is the native Go owner of the assistant bots catalog: profiles,
// rooms, sections, routines, tasks, A2A audit and per-bot memory. It ports the
// pure-data behavior of the carried dshbot plugin
// (runtime-0.2.2-rc5/vendor/dshbot/lib/) so the plugin can be retired in
// phases 6b-6e. In phase 6a nothing in the running app uses this package; the
// service is never active outside tests, and the legacy plugin remains the
// sole catalog writer.
//
// Note: the legacy config flag `dshbotEnabled` (internal/config) is dead —
// default false and superseded by `whaleAssistantEnabled`. Phase 6e retires it.
package bots

// Group protocol constants ported from vendor/dshbot/lib/group-chat.js:6-14.
const (
	GroupConfigVersion      = 1
	GroupMinMembers         = 2
	GroupMaxMembers         = 6
	GroupMaxMemberTurns     = 10
	GroupMaxRounds          = 3
	GroupMaxContinuations   = 2
	GroupMaxMessages        = GroupMaxMemberTurns
	GroupPromptHistoryLimit = 24

	DefaultMaxSpeaks = GroupMaxMemberTurns
	DefaultMaxRounds = GroupMaxRounds
)

// Field limits ported from vendor/dshbot/lib/profile-ops.js:22-27 and
// bot-identity.js:8.
const (
	MaxName        = 120
	MaxBotTitle    = 120
	MaxSectionID   = 200
	MaxDescription = 12000
	MaxBotID       = 200
	MaxSessionID   = 240
	MaxWorkspaceID = 2000
	MaxObjective   = 2000
)

// Objective round cap bounds (profile-ops.js normalizeBotDraft).
const (
	ObjectiveMaxRoundsMin     = 1
	ObjectiveMaxRoundsMax     = 200
	ObjectiveMaxRoundsDefault = 16
)

// MaxRoutines is the catalog routine cap (control-plane.js:58).
const MaxRoutines = 100

// AuditKeep is the audit ring size (profile-ops.js cascadeDelete slice(-200)).
const AuditKeep = 200

// TerminalTaskStatuses mirrors TERMINAL_TASKS in profile-ops.js:27.
var TerminalTaskStatuses = map[string]bool{
	"completed": true,
	"failed":    true,
	"cancelled": true,
}

// Model is the per-bot model selection (index.js ModelSchema).
type Model struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
}

// Avatar is the catalog avatar record (avatar.js / index.js AvatarSchema).
// Image dataUrls stay inline exactly like the plugin (max 120k chars); the
// carried fork never externalizes them — DESKTOP-FORK.md's "blob-avatar
// migration" is a one-time shape normalization, not file externalization.
type Avatar struct {
	Kind    string `json:"kind"`
	Shape   string `json:"shape,omitempty"`
	Color   string `json:"color,omitempty"`
	DataURL string `json:"dataUrl,omitempty"`
	Crop    string `json:"crop,omitempty"`
}

// CapabilityGroup is one tools/skills/mcp allowlist policy.
type CapabilityGroup struct {
	Mode  string   `json:"mode"` // "all" or "selected"
	Names []string `json:"names"`
}

// Capabilities is the per-bot tool/skills/mcp policy.
type Capabilities struct {
	Tools  CapabilityGroup `json:"tools"`
	Skills CapabilityGroup `json:"skills"`
	MCP    CapabilityGroup `json:"mcp"`
}

// InboxContextOutput is one resolved context output on routine mail.
type InboxContextOutput struct {
	Name   string `json:"name"`
	Output string `json:"output"`
}

// InboxMail is one durable A2A inbox entry (index.js InboxSchema). The drain
// runtime is phase 6b; here the entries are data only.
type InboxMail struct {
	RoutineID       string               `json:"routineId,omitempty"`
	RunID           string               `json:"runId,omitempty"`
	Kind            string               `json:"kind,omitempty"`
	FromID          string               `json:"fromId"`
	FromName        string               `json:"fromName"`
	Text            string               `json:"text"`
	TaskID          string               `json:"taskId,omitempty"`
	Task            string               `json:"task,omitempty"`
	Constraints     []string             `json:"constraints,omitempty"`
	SuccessCriteria string               `json:"successCriteria,omitempty"`
	TimestampMs     int64                `json:"timestampMs"`
	Priority        bool                 `json:"priority,omitempty"`
	PreviousOutput  string               `json:"previousOutput,omitempty"`
	ContextOutputs  []InboxContextOutput `json:"contextOutputs,omitempty"`
	Notepad         string               `json:"notepad,omitempty"`
	WatchContent    string               `json:"watchContent,omitempty"`
	SilentAllowed   bool                 `json:"silentAllowed,omitempty"`
	// State is the native drain state machine: "" pending, "notified" (a
	// relay wake carrying this mail was accepted by the Host), "claimed"
	// (consumed into a turn at agent/pre-step). The plugin kept this in the
	// process-local ownership ledger (inbox-drain.js); journaling it adds
	// crash durability — ReconcileInbox resets notified/claimed to pending
	// on startup, the same recovery the plugin's restorePendingInbox does.
	State        string `json:"state,omitempty"`
	ClaimSession string `json:"claimSession,omitempty"`
	ClaimTurn    int    `json:"claimTurn,omitempty"`
}

// GroupHoldStamp is one room hold marker (index.js GroupHoldStampSchema).
type GroupHoldStamp struct {
	At          int64  `json:"at"`
	ByMessageID string `json:"byMessageId"`
	Thread      string `json:"thread"`
	Noted       bool   `json:"noted"`
}

// GroupHoldCheckpoint is the room hold checkpoint (GroupHoldCheckpointSchema).
type GroupHoldCheckpoint struct {
	Version             int                       `json:"version"`
	Holds               map[string]GroupHoldStamp `json:"holds,omitempty"`
	ProcessedEventIDs   []string                  `json:"processedEventIds,omitempty"`
	ProcessedThroughSeq int                       `json:"processedThroughSeq"`
}

// Item is one bot or room catalog entry (index.js ItemSchema:180-218) plus the
// native optimistic Revision used instead of the plugin's whole-catalog CAS.
type Item struct {
	Capabilities       Capabilities              `json:"capabilities"`
	MaxRounds          int                       `json:"maxRounds"`
	MaxSpeaks          int                       `json:"maxSpeaks"`
	ID                 string                    `json:"id"`
	Kind               string                    `json:"kind"` // "bot" or "room"
	SessionID          string                    `json:"sessionId"`
	Name               string                    `json:"name"`
	Title              string                    `json:"title,omitempty"`
	SectionID          string                    `json:"sectionId,omitempty"`
	Description        string                    `json:"description,omitempty"`
	Avatar             Avatar                    `json:"avatar"`
	Model              Model                     `json:"model"`
	WorkspaceID        string                    `json:"workspaceId"`
	Pinned             bool                      `json:"pinned,omitempty"`
	Hidden             bool                      `json:"hidden,omitempty"`
	PinOrder           float64                   `json:"pinOrder,omitempty"`
	AllowedSenderIDs   []string                  `json:"allowedSenderIds,omitempty"`
	MemberBotIDs       []string                  `json:"memberBotIds,omitempty"`
	Objective          string                    `json:"objective,omitempty"`
	ObjectiveMaxRounds int                       `json:"objectiveMaxRounds"`
	MemoryReview       bool                      `json:"memoryReview"`
	Notify             bool                      `json:"notify"`
	Holds              map[string]GroupHoldStamp `json:"holds,omitempty"`
	HoldCheckpoint     GroupHoldCheckpoint       `json:"holdCheckpoint"`
	Inbox              []InboxMail               `json:"inbox,omitempty"`
	ReadInitialized    bool                      `json:"readInitialized"`
	LastSeenSeq        int                       `json:"lastSeenSeq"`
	// WorkNotes is the durable analog of memory-review.js's process-local
	// work ring (cap 20): settlement lines the next memory review sees.
	WorkNotes []string `json:"workNotes,omitempty"`
	// Activity is the mirrored session-activity state the bridge reports
	// (profile-ops.js activityFor derives it live in the plugin; the native
	// owner journals it so bot/activity is pure Go).
	Activity ActivityMirror `json:"activity,omitempty"`
	// ObjectiveControl is the user's control intent ("", "started", "paused");
	// the bridge reconciles the Host goal service to it (objective.js port).
	ObjectiveControl string          `json:"objectiveControl,omitempty"`
	ObjectiveMirror  ObjectiveMirror `json:"objectiveMirror,omitempty"`
	// WakePending marks a user-initiated wake the bridge must issue (task
	// resume/retry) — tool-driven and settlement wakes execute inline in the
	// bridge; only seam-originated ones need this journaled handoff. The
	// bridge's drain poll clears it after the attempt either way, matching
	// the plugin's one-shot wake semantics.
	WakePending bool `json:"wakePending,omitempty"`
	// ReviewTurns is the journaled memory-review cadence counter
	// (memory-review.js state.turns — process-local in the plugin; journaling
	// it only survives restarts, never skips a due review).
	ReviewTurns int   `json:"reviewTurns,omitempty"`
	CreatedAt   int64 `json:"createdAt"`
	UpdatedAt   int64 `json:"updatedAt"`
	// Revision is the native per-item optimistic-concurrency counter,
	// incremented by every write that touches this item. The plugin's
	// whole-catalog revision CAS is dropped: this service is the single
	// in-process owner. UI callers pass ExpectedRevision like captain items.
	Revision int `json:"revision"`
}

// ActivityMirror is the journaled per-bot activity state (profile-ops.js
// activityFor). Seq mirrors the Host session event seq so lastSeenSeq
// comparisons stay in the same units the plugin used.
type ActivityMirror struct {
	Seq       int      `json:"seq,omitempty"`
	At        int64    `json:"at,omitempty"`
	Preview   string   `json:"preview,omitempty"`
	Attention []string `json:"attention,omitempty"`
}

// ObjectiveMirror is the last bridge-reported Host goal view for the bot
// (objective.js goalViewFor). It is a mirror, not a truth source: the Host
// goals service owns the live goal.
type ObjectiveMirror struct {
	Phase      string `json:"phase,omitempty"`
	Activation string `json:"activation,omitempty"`
	Rounds     int    `json:"rounds,omitempty"`
}

// Section is one sidebar grouping (index.js SectionSchema).
type Section struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

// RoutineWatch is the optional watch config (index.js RoutineWatchSchema).
// INVARIANT (index.js:220-222): never exposed to model tools — watch.command
// runs a local shell. Data only in this package; execution is phase 6c.
type RoutineWatch struct {
	Kind      string `json:"kind"` // "url" or "command"
	Value     string `json:"value"`
	TimeoutMs int    `json:"timeoutMs"`
}

// RoutineRun is one run history row (index.js RoutineRunSchema).
type RoutineRun struct {
	RunID     string `json:"runId"`
	RoutineID string `json:"routineId"`
	BotID     string `json:"botId"`
	Trigger   string `json:"trigger"` // "manual" or "schedule"
	Status    string `json:"status"`  // queued|running|completed|failed|interrupted
	SessionID string `json:"sessionId,omitempty"`
	Turn      int    `json:"turn,omitempty"`
	Error     string `json:"error,omitempty"`
	Output    string `json:"output,omitempty"`
	Silent    bool   `json:"silent,omitempty"`
	CreatedAt int64  `json:"createdAt,omitempty"`
	StartedAt int64  `json:"startedAt,omitempty"`
	EndedAt   int64  `json:"endedAt,omitempty"`
}

// Routine is one scheduled routine row (index.js CatalogSchema.routines).
// Data only; the scheduler runtime is phase 6c.
type Routine struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	BotID            string        `json:"botId"`
	Prompt           string        `json:"prompt"`
	Schedule         string        `json:"schedule,omitempty"`
	Timezone         string        `json:"timezone,omitempty"`
	MaxRuns          int           `json:"maxRuns,omitempty"`
	IntervalMinutes  int           `json:"intervalMinutes,omitempty"`
	Enabled          bool          `json:"enabled"`
	NextRunAt        int64         `json:"nextRunAt"`
	CreatedAt        int64         `json:"createdAt"`
	UpdatedAt        int64         `json:"updatedAt"`
	LastRunAt        int64         `json:"lastRunAt,omitempty"`
	FailureCount     int           `json:"failureCount,omitempty"`
	LastError        string        `json:"lastError,omitempty"`
	PendingRunID     string        `json:"pendingRunId,omitempty"`
	RunCount         int           `json:"runCount,omitempty"`
	LastOutcome      string        `json:"lastOutcome,omitempty"`
	RunSessionID     string        `json:"runSessionId,omitempty"`
	RunTurn          int           `json:"runTurn,omitempty"`
	ContextFrom      []string      `json:"contextFrom,omitempty"`
	SilentAllowed    bool          `json:"silentAllowed"`
	LastOutput       string        `json:"lastOutput,omitempty"`
	Watch            *RoutineWatch `json:"watch"`
	WatchHash        string        `json:"watchHash,omitempty"`
	LastWatchCheckAt string        `json:"lastWatchCheckAt,omitempty"`
	RunHistory       []RoutineRun  `json:"runHistory,omitempty"`
}

// TaskEvent is one task timeline event (index.js TaskEventSchema).
type TaskEvent struct {
	Type    string `json:"type"`
	ActorID string `json:"actorId"`
	Detail  string `json:"detail,omitempty"`
	At      int64  `json:"at"`
}

// Task is one A2A task (index.js TaskSchema:128). Runtime is phase 6b.
type Task struct {
	ID                     string      `json:"id"`
	FromID                 string      `json:"fromId"`
	FromName               string      `json:"fromName"`
	ToID                   string      `json:"toId"`
	ToName                 string      `json:"toName"`
	Task                   string      `json:"task"`
	Constraints            []string    `json:"constraints,omitempty"`
	SuccessCriteria        string      `json:"successCriteria,omitempty"`
	IdempotencyKey         string      `json:"idempotencyKey,omitempty"`
	OriginalIdempotencyKey string      `json:"originalIdempotencyKey,omitempty"`
	ParentTaskID           string      `json:"parentTaskId,omitempty"`
	RetryOf                string      `json:"retryOf,omitempty"`
	LineageRootTaskID      string      `json:"lineageRootTaskId,omitempty"`
	RetryRequestID         string      `json:"retryRequestId,omitempty"`
	WorkspaceID            string      `json:"workspaceId,omitempty"`
	Profile                string      `json:"profile,omitempty"`
	Status                 string      `json:"status"`
	Attempts               int         `json:"attempts,omitempty"`
	ResultSummary          string      `json:"resultSummary,omitempty"`
	Error                  string      `json:"error,omitempty"`
	CreatedAt              int64       `json:"createdAt"`
	UpdatedAt              int64       `json:"updatedAt"`
	Events                 []TaskEvent `json:"events,omitempty"`
}

// AuditEntry is one A2A audit row (index.js A2AAuditSchema).
type AuditEntry struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	TaskID string `json:"taskId,omitempty"`
	FromID string `json:"fromId"`
	ToID   string `json:"toId,omitempty"`
	Detail string `json:"detail,omitempty"`
	At     int64  `json:"at"`
}
