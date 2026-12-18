package captain

// Execution domain: the native Go port of Wisle's dsh-whale worker execution
// engine (vendor/dsh-whale lib/bots/execution-engine.js, worktree-runner.js,
// execution-admission.js, work-store-executions.js — behavior spec only).
// Executions live in the same Service journal as items so settlement writes
// (execution receipt + item comment/link) commit atomically.

// Execution states, mirroring execution-engine.js EXECUTION_STATES.
const (
	WorkQueued      = "queued"
	WorkRunning     = "running"
	WorkVerifying   = "verifying"
	WorkSucceeded   = "succeeded"
	WorkFailed      = "failed"
	WorkCanceled    = "canceled"
	WorkInterrupted = "interrupted"
)

// Isolation modes, mirroring bot-tools-work.js `into`.
const (
	IntoNewWorktree = "new-worktree"
	IntoSameFolder  = "same-folder"
)

// CarrierLocal is the only worker carrier phase 3a supports.
const CarrierLocal = "local"

// Work admission, mirroring BOT_WORKER_MAX_CONCURRENCY in
// src/shared/bot-types.js:180. Executions over the cap stay queued and start
// FIFO when a slot frees; the global cap bounds total simultaneous workers
// across bots (Wisle bounds only per bot; the desktop adds a machine-wide
// backstop).
const (
	WorkMaxPerBot = 3
	WorkMaxGlobal = 12
)

// Spec is the immutable execution request submitted by the bot.
type Spec struct {
	Title      string   `json:"title"`
	Prompt     string   `json:"prompt"`
	Cwd        string   `json:"cwd"`
	Into       string   `json:"into"`
	BaseRef    string   `json:"baseRef,omitempty"`
	BranchName string   `json:"branchName,omitempty"`
	DoneMeans  string   `json:"doneMeans,omitempty"`
	VerifyArgv []string `json:"verifyArgv,omitempty"`
	Carrier    string   `json:"carrier"`
}

// WorktreeReceipt mirrors worktree-runner.js's retained-worktree evidence.
type WorktreeReceipt struct {
	Path     string `json:"path"`
	Branch   string `json:"branch"`
	BaseRef  string `json:"baseRef,omitempty"`
	BaseSHA  string `json:"baseSha,omitempty"`
	Head     string `json:"head,omitempty"`
	DiffStat string `json:"diffStat,omitempty"`
	Ahead    int    `json:"ahead,omitempty"`
	Retained bool   `json:"retained"`
}

// Receipt is the settled outcome evidence, mirroring settleExecution's
// persisted payload plus evaluateTurnOutcome's verdict fields.
type Receipt struct {
	Passed       bool             `json:"passed"`
	ExitCode     int              `json:"exitCode"`
	VerifyStatus string           `json:"verifyStatus,omitempty"` // not_requested|passed|failed|error
	VerifyTail   string           `json:"verifyTail,omitempty"`
	Worktree     *WorktreeReceipt `json:"worktree,omitempty"`
	Summary      string           `json:"summary,omitempty"`
	TreeDigest   string           `json:"treeDigest,omitempty"`
	Error        string           `json:"error,omitempty"`
	SettledAt    int64            `json:"settledAt"`
}

// Execution is the durable worker-dispatch state.
type Execution struct {
	DispatchID      string   `json:"dispatchId"`
	BotID           string   `json:"botId"`
	ItemUID         string   `json:"itemUid,omitempty"`
	RequestID       string   `json:"requestId,omitempty"`
	SpecDigest      string   `json:"specDigest"`
	Spec            Spec     `json:"spec"`
	State           string   `json:"state"`
	AttemptEpoch    int      `json:"attemptEpoch"`
	WorkerSessionID string   `json:"workerSessionId,omitempty"`
	Receipt         *Receipt `json:"receipt,omitempty"`
	CreatedAt       int64    `json:"createdAt"`
	UpdatedAt       int64    `json:"updatedAt"`

	// Worktree setup facts, journaled with the running transition so a
	// restart can retry cleanup without consulting the filesystem.
	RepoRoot     string `json:"repoRoot,omitempty"`
	WorktreePath string `json:"worktreePath,omitempty"`

	// Owner-action facts: Merged journals the accepted merge; Discarded
	// marks the owner-discarded outcome. Both are terminal annotations on
	// an already-settled execution, written by the owner actions only.
	Merged    *MergedInfo `json:"merged,omitempty"`
	Discarded bool        `json:"discarded,omitempty"`
}

// Terminal reports whether the execution reached a final state.
func (x *Execution) Terminal() bool {
	switch x.State {
	case WorkSucceeded, WorkFailed, WorkCanceled, WorkInterrupted:
		return true
	}
	return false
}

// Active counts against the concurrency caps, mirroring activeCount in
// work-store-executions.js.
func (x *Execution) Active() bool { return x.State == WorkRunning || x.State == WorkVerifying }

// WorktreeCleanup is a pending removal journaled before the delete so a
// crash mid-cleanup is retried on the next open instead of leaking.
type WorktreeCleanup struct {
	DispatchID string `json:"dispatchId"`
	RepoRoot   string `json:"repoRoot"`
	Path       string `json:"path"`
	Branch     string `json:"branch,omitempty"`
	Done       bool   `json:"done,omitempty"`
}
