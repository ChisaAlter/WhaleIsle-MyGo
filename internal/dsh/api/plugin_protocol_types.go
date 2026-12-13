package api

import "encoding/json"

// Dshbot and Whale plugin protocol DTOs shared between transport (pluginrpc),
// store/app orchestration, and UI surfaces.

type DshbotSettingsView struct {
	NS       string             `json:"ns"`
	Revision int                `json:"revision"`
	Value    DshbotCatalogValue `json:"value"`
	Schema   json.RawMessage    `json:"schema,omitempty"`
	Applies  string             `json:"applies,omitempty"`
}
type DshbotCatalogValue struct {
	Items    []DshbotCatalogItem `json:"items"`
	Sections []DshbotSection     `json:"sections,omitempty"`
}
type DshbotCatalogItem struct {
	ReadInitialized bool     `json:"readInitialized"`
	LastSeenSeq     int      `json:"lastSeenSeq"`
	Notify          *bool    `json:"notify"` // nil is unavailable evidence, never guessed true
	ID              string   `json:"id"`
	Kind            string   `json:"kind"`
	SessionID       string   `json:"sessionId"`
	WorkspaceID     string   `json:"workspaceId"`
	Name            string   `json:"name"`
	Title           string   `json:"title"`
	Hidden          bool     `json:"hidden"`
	Pinned          bool     `json:"pinned"`
	MemberBotIDs    []string `json:"memberBotIds"`
}
type DshbotSection struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type DshbotDescribeResult struct {
	View         DshbotSettingsView `json:"view"`
	Capabilities json.RawMessage    `json:"capabilities,omitempty"`
}
type DshbotRosterRow struct {
	MemberBotIDs []string
	ID           string
	Kind         string // "bot" or "room"
	Name         string
	Title        string
	SessionID    string
	Hidden       bool
	Pinned       bool
	MemberCount  int
	SectionID    string
	DisplayLabel string
}
type DshbotGroupRuntimeResult struct {
	RoomID    string                     `json:"roomId"`
	SessionID string                     `json:"sessionId"`
	Members   []DshbotGroupRuntimeMember `json:"members"`
}
type DshbotGroupRuntimeMember struct {
	RoomSessionID string `json:"roomSessionId"`
	BotID         string `json:"botId"`
	SessionID     string `json:"sessionId"`
	Status        string `json:"status"`
}
type DshbotActivityResult struct {
	Entries []DshbotActivityEntry `json:"entries"`
}
type DshbotActivityEntry struct {
	ReadInitialized        bool            `json:"readInitialized"`
	LastSeenSeq            int             `json:"lastSeenSeq"`
	NotificationShapeKnown bool            `json:"-"`
	Goal                   json.RawMessage `json:"goal"`
	LastRun                json.RawMessage `json:"lastRun"`
	BotID                  string          `json:"botId"`
	SessionID              string          `json:"sessionId"`
	Preview                string          `json:"preview"`
	Attention              bool            `json:"attention"`
	ActivityAt             int64           `json:"activityAt"`
	ActivitySeq            int             `json:"activitySeq"`
	Error                  string          `json:"error,omitempty"`
}
type DshbotAvatarValues struct {
	Kind    string `json:"kind"`
	Shape   string `json:"shape,omitempty"`
	Color   string `json:"color,omitempty"`
	DataURL string `json:"dataUrl,omitempty"`
	Crop    string `json:"crop,omitempty"`
}
type DshbotAvatarCommand struct {
	Expected DshbotCapabilityStatus
	Values   DshbotAvatarValues
}
type DshbotBotDraft struct {
	Name, Title, Description, WorkspaceID, ScratchCwd string
	Provider, Model, ReasoningEffort                  string
	MemoryReview, Notify                              bool
}
type DshbotBotItem struct {
	DshbotCatalogItem
	Profile map[string]json.RawMessage
}
type DshbotBotCatalog struct {
	Revision int
	Items    []DshbotBotItem
}
type DshbotBotCreateCommand struct {
	ID, SessionID string
	Expected      DshbotBotCatalog
	Draft         DshbotBotDraft
}
type DshbotBotCreateResult struct {
	Attempted, Rejected bool
	Catalog             DshbotBotCatalog
	Item                DshbotBotItem
}
type DshbotDeleteCatalog struct {
	Revision               int
	Items                  []DshbotBotItem
	Routines, Tasks, Audit []map[string]json.RawMessage
}
type DshbotDeleteIdentity struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}
type DshbotDeleteNamed struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type DshbotDeleteGroup struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Removed bool   `json:"removed"`
}
type DshbotDeleteTask struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
type DshbotDeleteDependencies struct {
	Groups   []DshbotDeleteGroup `json:"groups"`
	Routines []DshbotDeleteNamed `json:"routines"`
	Tasks    []DshbotDeleteTask  `json:"tasks"`
	Sources  []DshbotDeleteNamed `json:"sources"`
}
type DshbotDeletePreview struct {
	Item         DshbotDeleteIdentity     `json:"item"`
	Dependencies DshbotDeleteDependencies `json:"dependencies"`
	Preserves    []string                 `json:"preserves"`
	Warnings     []string                 `json:"warnings,omitempty"`
}
type DshbotBotDeletePlan struct {
	Catalog DshbotDeleteCatalog
	Preview DshbotDeletePreview
	Target  DshbotBotItem
	Impact  json.RawMessage
}
type DshbotBotDeleteCommand struct {
	Plan                       DshbotBotDeletePlan
	ConfirmedID, ConfirmedName string
	Acknowledged               bool
}
type DshbotBotDeleteResult struct {
	Attempted, Rejected               bool
	Removed                           string
	Catalog                           DshbotDeleteCatalog
	PreservedHistory, PreservedMemory bool
	Warnings                          []string
}
type DshbotBotDuplicateCommand struct {
	SourceID, Name, ScratchCwd string
	Expected                   DshbotBotCatalog
	AllowObjectiveExecution    bool // local explicit consent only; never a wire field
}
type DshbotBotDuplicateResult struct {
	Attempted, Rejected bool
	Catalog             DshbotBotCatalog
	Item                DshbotBotItem
	Warnings            []string
}
type DshbotCapabilityPolicy struct {
	Mode  string   `json:"mode"`
	Names []string `json:"names"`
}
type DshbotCapabilityPolicies map[string]DshbotCapabilityPolicy
type DshbotCapabilityEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}
type DshbotCapabilityCatalog struct {
	Tools           []DshbotCapabilityEntry `json:"tools"`
	Skills          []DshbotCapabilityEntry `json:"skills"`
	MCP             []DshbotCapabilityEntry `json:"mcp"`
	Active          bool                    `json:"active"`
	SkillsAvailable bool                    `json:"skillsAvailable"`
}
type DshbotCapabilityStatus struct {
	Bot        DshbotCatalogItem
	Revision   int
	Profile    map[string]json.RawMessage
	Policies   DshbotCapabilityPolicies
	Catalog    DshbotCapabilityCatalog
	PeerIDs    []string
	WriteError string
}
type DshbotCapabilityCommand struct {
	Expected DshbotCapabilityStatus
	Desired  DshbotCapabilityPolicies
}
type DshbotCapabilityReceipt struct {
	Status    DshbotCapabilityStatus
	Warnings  []string
	Attempted bool
}
type DshbotContactSection struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}
type DshbotContactCatalog struct {
	DshbotBotCatalog
	Sections []DshbotContactSection
}
type DshbotSectionSnapshot struct {
	Section   DshbotContactSection `json:"section"`
	Index     int                  `json:"index"`
	MemberIDs []string             `json:"memberIds"`
}
type DshbotContactCommand struct {
	Expected                               DshbotContactCatalog
	Action, ID, SessionID, Name, SectionID string
	Delta                                  int
	Pinned                                 bool
	UpdatedAt                              int64
	Snapshot                               *DshbotSectionSnapshot
}
type DshbotContactResult struct {
	Attempted, Rejected bool
	Catalog             DshbotContactCatalog
	Snapshot            *DshbotSectionSnapshot
}
type DshbotMemoryTrack struct {
	Entries  []string `json:"entries"`
	Text     string   `json:"text"`
	Revision string   `json:"revision"`
}
type DshbotMemoryLimits struct {
	Bot  int `json:"bot"`
	User int `json:"user"`
}
type DshbotMemoryResult struct {
	BotID  string             `json:"botId"`
	Bot    DshbotMemoryTrack  `json:"bot"`
	User   DshbotMemoryTrack  `json:"user"`
	Limits DshbotMemoryLimits `json:"limits"`
}
type DshbotMemoryCommand struct {
	BotID, SessionID, Track, MemoryRevision, Text string
	Limit                                         int
}
type DshbotMemoryReceipt struct {
	BotID          string `json:"botId"`
	Track          string `json:"track"`
	MemoryRevision string `json:"memoryRevision"`
	DshbotMemoryTrack
	View DshbotSettingsView `json:"view"`
}
type DshbotMemoryReviewCommand struct {
	Expected DshbotCapabilityStatus
	Enabled  bool
}
type DshbotNotifyCommand struct {
	Expected DshbotCapabilityStatus
	Enabled  bool
}
type DshbotObjectiveBot struct {
	DshbotCatalogItem
	Objective          string `json:"objective"`
	ObjectiveMaxRounds int    `json:"objectiveMaxRounds"`
}
type DshbotObjectiveBlocker struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type DshbotObjectiveGoal struct {
	Phase         string                  `json:"phase"`
	Activation    string                  `json:"activation"`
	RoundsStarted int                     `json:"roundsStarted"`
	MaxGoalRounds int                     `json:"maxGoalRounds"`
	Blocker       *DshbotObjectiveBlocker `json:"blocker"`
}
type DshbotObjectiveStatus struct {
	Bot           DshbotObjectiveBot
	Revision      int
	Goal          *DshbotObjectiveGoal
	GoalKnown     bool
	ActivityError string
}
type DshbotObjectiveCommand struct {
	Action   string
	Expected DshbotObjectiveStatus
}
type DshbotObjectiveResult struct {
	Status    DshbotObjectiveStatus
	Warnings  []string
	Attempted bool
}
type DshbotObjectiveConfig struct {
	Objective string
	MaxRounds int
}
type DshbotObjectiveConfigDraft struct{ Objective, MaxRounds string }
type DshbotObjectiveConfigCommand struct {
	Expected DshbotCapabilityStatus
	Desired  DshbotObjectiveConfig
}
type DshbotRoomDraft struct {
	Name, Description, WorkspaceID, ScratchCwd string
	MemberBotIDs                               []string
	MaxRounds, MaxSpeaks                       int
}
type DshbotRoomItem struct {
	DshbotCatalogItem
	Description string `json:"description"`
	MaxRounds   int    `json:"maxRounds"`
	MaxSpeaks   int    `json:"maxSpeaks"`
}
type DshbotRoomCatalog struct {
	Revision int
	Items    []DshbotRoomItem
}
type DshbotRoomCreateCommand struct {
	ID, SessionID string
	Expected      DshbotRoomCatalog
	Draft         DshbotRoomDraft
}
type DshbotRoomCreateResult struct {
	Attempted, Rejected bool
	Catalog             DshbotRoomCatalog
	Item                DshbotRoomItem
}
type DshbotRoomEditStatus struct {
	Catalog    DshbotRoomCatalog
	Item       DshbotRoomItem
	Profile    map[string]json.RawMessage
	Sections   []string
	WriteError string
}
type DshbotRoomEditValues struct {
	Text                 *DshbotRoomTextValues // nil preserves the original member/limit-only command
	MemberBotIDs         []string
	MaxRounds, MaxSpeaks int
}
type DshbotRoomEditCommand struct {
	Expected DshbotRoomEditStatus
	Values   DshbotRoomEditValues
}
type DshbotRoomEditResult struct {
	Attempted bool
	Status    DshbotRoomEditStatus
	Warnings  []string
}
type DshbotRoomRuntimeMember struct {
	RoomSessionID   string          `json:"roomSessionId"`
	BotID           string          `json:"botId"`
	SessionID       string          `json:"sessionId"`
	Status          string          `json:"status"`
	LastError       json.RawMessage `json:"lastError"`
	Error           json.RawMessage `json:"error"`
	Pending         json.RawMessage `json:"pending"`
	UpdatedAt       json.RawMessage `json:"updatedAt"`
	Raw             json.RawMessage `json:"-"`
	Name, OpenError string          `json:"-"`
}
type DshbotRoomRuntime struct {
	Catalog DshbotRoomCatalog
	Room    DshbotRoomItem
	Members []DshbotRoomRuntimeMember
	Raw     json.RawMessage
}
type DshbotRouteModel struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
}
type DshbotRouteModelOption struct {
	Provider, Model, Label, DefaultEffort string
	Efforts                               []string
}
type DshbotRouteWorkspace struct{ ID, Path, Title string }
type DshbotRouteOptions struct {
	ModelsKnown, WorkspacesKnown, SessionKnown, WorkspaceLocked bool
	Default                                                     DshbotRouteModel
	Models                                                      []DshbotRouteModelOption
	Workspaces                                                  []DshbotRouteWorkspace
	ScratchCwd                                                  string
}
type DshbotRouteStatus struct {
	DshbotCapabilityStatus
	Options DshbotRouteOptions
}
type DshbotRouteValues struct {
	Model       DshbotRouteModel
	WorkspaceID string
}
type DshbotRouteCommand struct {
	Expected DshbotRouteStatus
	Values   DshbotRouteValues
}
type DshbotRoutine struct {
	ID              string             `json:"id"`
	BotID           string             `json:"botId"`
	Name            string             `json:"name"`
	Prompt          string             `json:"prompt"`
	Schedule        string             `json:"schedule"`
	Timezone        string             `json:"timezone"`
	IntervalMinutes int                `json:"intervalMinutes"`
	MaxRuns         int                `json:"maxRuns"`
	RunCount        int                `json:"runCount"`
	Enabled         bool               `json:"enabled"`
	NextRunAt       int64              `json:"nextRunAt"`
	LastRunAt       int64              `json:"lastRunAt"`
	LastOutcome     string             `json:"lastOutcome"`
	LastError       string             `json:"lastError"`
	LastOutput      string             `json:"lastOutput"`
	PendingRunID    string             `json:"pendingRunId"`
	RunSessionID    string             `json:"runSessionId"`
	RunTurn         int                `json:"runTurn"`
	FailureCount    int                `json:"failureCount"`
	ContextFrom     []string           `json:"contextFrom"`
	SilentAllowed   bool               `json:"silentAllowed"`
	Watch           json.RawMessage    `json:"watch"`
	RunHistory      []DshbotRoutineRun `json:"runHistory"`
	UpdatedAt       int64              `json:"updatedAt"`
}
type DshbotRoutineRun struct {
	RunID     string `json:"runId"`
	Status    string `json:"status"`
	Trigger   string `json:"trigger"`
	SessionID string `json:"sessionId"`
	Turn      int    `json:"turn"`
	Error     string `json:"error"`
	CreatedAt int64  `json:"createdAt"`
	StartedAt int64  `json:"startedAt"`
	EndedAt   int64  `json:"endedAt"`
}
type DshbotRoutineView struct {
	NS       string `json:"ns"`
	Revision int    `json:"revision"`
	Value    struct {
		Items    []DshbotCatalogItem `json:"items"`
		Routines []DshbotRoutine     `json:"routines"`
	} `json:"value"`
}
type DshbotRoutineEdit struct {
	Name, Prompt, Schedule, Timezone string
	MaxRuns                          int
	Enabled                          bool
}
type DshbotRoutineCommand struct {
	Action, ID, BotID string
	Revision          int
	EnabledBefore     bool
	Edit              DshbotRoutineEdit
	Advanced          DshbotRoutineAdvancedPatch
}
type DshbotSenderPolicyValues struct {
	Selected bool
	IDs      []string
}
type DshbotSenderPolicyStatus struct {
	DshbotCapabilityStatus
	CatalogItems      []json.RawMessage
	Peers             []DshbotCatalogItem
	SharedRoomPeerIDs []string
}
type DshbotSenderPolicyCommand struct {
	Expected DshbotSenderPolicyStatus
	Values   DshbotSenderPolicyValues
}
type DshbotTask struct {
	ID              string            `json:"id"`
	FromID          string            `json:"fromId"`
	FromName        string            `json:"fromName"`
	ToID            string            `json:"toId"`
	ToName          string            `json:"toName"`
	Task            string            `json:"task"`
	Constraints     []string          `json:"constraints"`
	SuccessCriteria string            `json:"successCriteria"`
	Status          string            `json:"status"`
	Attempts        int               `json:"attempts"`
	ResultSummary   string            `json:"resultSummary"`
	Error           string            `json:"error"`
	CreatedAt       int64             `json:"createdAt"`
	UpdatedAt       int64             `json:"updatedAt"`
	ParentTaskID    string            `json:"parentTaskId"`
	RetryOf         string            `json:"retryOf"`
	RetryRequestID  string            `json:"retryRequestId"`
	Events          []DshbotTaskEvent `json:"events"`
}
type DshbotTaskEvent struct {
	Type    string `json:"type"`
	ActorID string `json:"actorId"`
	Detail  string `json:"detail"`
	At      int64  `json:"at"`
}
type DshbotTaskView struct {
	NS       string `json:"ns"`
	Revision int    `json:"revision"`
	Value    struct {
		Items []DshbotCatalogItem `json:"items"`
		Tasks []DshbotTask        `json:"tasks"`
	} `json:"value"`
}
type DshbotTaskCommand struct {
	Action    string
	TaskID    string
	BotID     string
	Revision  int
	RequestID string
}
type DshbotTaskResult struct {
	View           *DshbotTaskView `json:"view"`
	TaskID         string          `json:"taskId"`
	OriginalTaskID string          `json:"originalTaskId"`
	WakeAccepted   bool            `json:"wakeAccepted"`
	WakeError      string          `json:"wakeError"`
	StopAccepted   bool            `json:"stopAccepted"`
	Created        bool            `json:"created"`
	Idempotent     bool            `json:"idempotent"`
}
type DshbotTextProfileValues struct{ Name, Title, Description string }
type DshbotTextProfileCommand struct {
	Expected DshbotCapabilityStatus
	Values   DshbotTextProfileValues
}
type DshbotVisibilityCommand struct {
	Expected      DshbotBotCatalog
	ID, SessionID string
	Hidden        bool
	UpdatedAt     int64
}
type DshbotVisibilityResult struct {
	Attempted, Rejected bool
	Catalog             DshbotBotCatalog
	Item                DshbotBotItem
}
type MemorySearchHit struct {
	Track string `json:"track,omitempty"`
	Text  string `json:"text"`
}
type WhalePreferences struct {
	ModelProvider        string       `json:"modelProvider"`
	ModelModel           string       `json:"modelModel"`
	ModelReasoningEffort string       `json:"modelReasoningEffort"`
	IMDefault            bool         `json:"imDefault"`
	Skills               []WhaleSkill `json:"skills"`
	HomeDir              string       `json:"homeDir"`
	SessionID            string       `json:"sessionId"`
}
type WhaleSkill struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}
type WhaleModelRoute struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
}
type WhaleSettings struct {
	Name        string `json:"name"`
	UserTitle   string `json:"userTitle"`
	PersonaText string `json:"personaText"`
	Memory      string `json:"memory"`
	SessionID   string `json:"sessionId"`
	HomeDir     string `json:"homeDir"`
}
type WhaleSettingsPatch struct {
	Name        *string `json:"name,omitempty"`
	UserTitle   *string `json:"userTitle,omitempty"`
	PersonaText *string `json:"personaText,omitempty"`
}
type WhaleTaskDraft struct {
	Goal     string   `json:"goal"`
	Files    []string `json:"files"`
	Criteria []string `json:"criteria,omitempty"`
}
type WhaleTaskInput struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Hash  string `json:"hash"`
	Bytes int64  `json:"bytes"`
}
type WhaleTaskResult struct {
	Summary         string   `json:"summary"`
	Evidence        []string `json:"evidence"`
	CoveredCriteria []string `json:"coveredCriteria"`
	Unmet           []string `json:"unmet"`
	Outcome         string   `json:"outcome"`
}
type WhaleTaskEffect struct {
	ID     string `json:"id"`
	Target string `json:"target"`
	State  string `json:"state"`
	Error  string `json:"error"`
}
type WhaleTask struct {
	ID         string           `json:"id"`
	Goal       string           `json:"goal"`
	State      string           `json:"state"`
	Error      string           `json:"error"`
	Revision   int              `json:"revision"`
	Generation int              `json:"generation"`
	Hold       bool             `json:"hold"`
	Criteria   []string         `json:"criteria"`
	Inputs     []WhaleTaskInput `json:"inputs"`
	Model      struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	} `json:"model"`
	Origin struct {
		Kind    string `json:"kind"`
		EventID string `json:"eventId"`
	} `json:"origin"`
	Execution *struct {
		SessionID string `json:"sessionId"`
		Requests  int    `json:"requests"`
		ReadBytes int64  `json:"readBytes"`
	} `json:"execution,omitempty"`
	Result  *WhaleTaskResult  `json:"result,omitempty"`
	Effects []WhaleTaskEffect `json:"effects"`
}
type WhaleTasks struct {
	Available bool        `json:"available"`
	Error     string      `json:"error"`
	Tasks     []WhaleTask `json:"tasks"`
}

type DshbotRoomTextValues struct{ Name, Description string }

type DshbotRoutineWatch struct {
	Kind      string `json:"kind"`
	Value     string `json:"value"`
	TimeoutMS int    `json:"timeoutMs"`
}

type DshbotRoutineAdvancedPatch struct {
	ContextSet, SilentSet, WatchSet bool
	ContextFrom                     []string
	SilentAllowed                   bool
	Watch                           *DshbotRoutineWatch
}
