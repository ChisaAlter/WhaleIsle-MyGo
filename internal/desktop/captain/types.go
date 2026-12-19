// Package captain owns the desktop's durable Captain work items: the native Go
// port of Wisle's dsh-whale Bots work-items domain (vendor/dsh-whale
// lib/bots/items-*.js, used as the behavior spec only). One Service is the
// single writer; every mutation goes through Apply.
package captain

import "time"

// Statuses, mirroring BOT_ITEM_STATUSES in src/shared/bot-items.js.
const (
	StatusPlanned  = "planned"
	StatusWorking  = "working"
	StatusNeedsYou = "needs_you"
	StatusWaiting  = "waiting"
	StatusDone     = "done"
	StatusCanceled = "canceled"
)

// Assignee kinds, mirroring BOT_ITEM_ASSIGNEE_KINDS.
const (
	AssigneeBot   = "bot"
	AssigneeOwner = "owner"
)

// Link kinds, mirroring BOT_ITEM_LINK_KINDS.
const (
	LinkDispatch = "dispatch"
	LinkPR       = "pr"
	LinkURL      = "url"
	LinkFile     = "file"
	// LinkPlan attaches the item to a room execution plan (Captain Phase 5):
	// ref "plan:<planId>" on the owner approval item, "plan:<planId>/<stepId>"
	// on step items.
	LinkPlan = "plan"
	// LinkLegacyProject marks an item imported from a dsh-project 0.1.0
	// legacy request: ref "legacy-project:<projectId>/<requestId>@<revision>".
	LinkLegacyProject = "legacy-project"
	// LinkSupersedes points from a newer imported revision at the item of the
	// revision it replaces: ref is the superseded item UID.
	LinkSupersedes = "supersedes"
)

// Event kinds, mirroring BOT_ITEM_EVENT_KINDS plus the lib-level 'reassigned'
// kind items-validation.js appends for reassignments.
const (
	EventMade       = "made"
	EventEdited     = "edited"
	EventStatus     = "status"
	EventCommented  = "commented"
	EventLinked     = "linked"
	EventSnoozed    = "snoozed"
	EventUnsnoozed  = "unsnoozed"
	EventReassigned = "reassigned"
)

// Error codes, mirroring BOT_ITEM_ERROR_CODES and the lib-level codes the
// ported rules produce.
const (
	ErrCodeNotFound            = "not_found"
	ErrCodeItemClosed          = "item_closed"
	ErrCodeNotOwner            = "not_owner"
	ErrCodeItemsReadOnly       = "items_read_only"
	ErrCodeItemsUnavailable    = "items_unavailable"
	ErrCodeItemChanged         = "item_changed"
	ErrCodeQuestionClosed      = "question_closed"
	ErrCodeInvalidArgument     = "invalid_argument"
	ErrCodeIdempotencyConflict = "idempotency_conflict"
	ErrCodeDependencyCycle     = "dependency_cycle"
	ErrCodeDependencyBlocked   = "dependency_blocked"
	ErrCodeOpenWorkBlocking    = "open_work_blocking"
	ErrCodeReviewRequired      = "review_required"
)

// Field limits, mirroring BOT_ITEM_LIMITS / ITEM_LIMITS.
const (
	LimitTitle       = 200
	LimitDescription = 20000
	LimitDoneMeans   = 2000
	LimitText        = 8000
	LimitNote        = 8000
	LimitLinks       = 1000
	LimitListPage    = 50
	LimitListPageMax = 100
	LimitEventsPage  = 50
	LimitRequestID   = 128
)

// Ask structured-question limits, mirroring BOT_ITEM_ASK_LIMITS.
const (
	LimitAskQuestions    = 5
	LimitAskOptions      = 8
	LimitAskPrompt       = 500
	LimitAskOptionLabel  = 150
	LimitAskOptionDetail = 500
)

// Snooze and wait constants, mirroring bot-items.js.
const (
	MaxSnooze           = 366 * 24 * time.Hour
	WaitDefault         = 7 * 24 * time.Hour
	WaitingCheckBackMax = 3 * 24 * time.Hour
)

// Error is the domain error type; Code is one of the ErrCode constants.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

func fail(code, message string) *Error { return &Error{Code: code, Message: message} }

// NewError builds a coded domain error for callers outside the package whose
// rejection is part of the same contract (the session-bridge boundary).
func NewError(code, message string) *Error { return fail(code, message) }

// Link is one attachment of the item to an external artifact.
type Link struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// AskOption is one choice of a structured question.
type AskOption struct {
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// AskQuestion is one structured question inside an ask payload.
type AskQuestion struct {
	Prompt  string      `json:"prompt"`
	Options []AskOption `json:"options,omitempty"`
}

// Ask is a structured owner question attached to a needs_you transition.
type Ask struct {
	Questions []AskQuestion `json:"questions"`
}

// Item is the durable work-item state.
type Item struct {
	UID           string `json:"uid"`
	Number        int    `json:"number"`
	OwnerBotID    string `json:"ownerBotId"`
	Title         string `json:"title"`
	Description   string `json:"description,omitempty"`
	DoneMeans     string `json:"doneMeans,omitempty"`
	Status        string `json:"status"`
	AssigneeKind  string `json:"assigneeKind"`
	MadeByBotID   string `json:"madeByBotId,omitempty"`
	QuestionEvent int    `json:"questionEvent,omitempty"`
	CloseNote     string `json:"closeNote,omitempty"`
	WaitNote      string `json:"waitNote,omitempty"`
	WaitUntil     int64  `json:"waitUntil,omitempty"`
	SnoozedUntil  int64  `json:"snoozedUntil,omitempty"`
	Revision      int    `json:"revision"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
	ClosedAt      int64  `json:"closedAt,omitempty"`

	Links         []Link   `json:"links,omitempty"`
	Prerequisites []string `json:"prerequisites,omitempty"`
}

// Closed reports whether the item reached a terminal status.
func (it *Item) Closed() bool { return IsClosedStatus(it.Status) }

// IsClosedStatus mirrors isClosedStatus in items-validation.js.
func IsClosedStatus(status string) bool { return status == StatusDone || status == StatusCanceled }

// IsOpenStatus mirrors BOT_ITEM_OPEN_STATUSES membership.
func IsOpenStatus(status string) bool {
	switch status {
	case StatusPlanned, StatusWorking, StatusNeedsYou, StatusWaiting:
		return true
	}
	return false
}

func validStatus(status string) bool {
	switch status {
	case StatusPlanned, StatusWorking, StatusNeedsYou, StatusWaiting, StatusDone, StatusCanceled:
		return true
	}
	return false
}

// Event is one journal entry in an item's history. IDs are per-item sequences,
// formatted as "e<N>" in the wire vocabulary.
type Event struct {
	ID        int            `json:"id"`
	ItemUID   string         `json:"itemUid"`
	Kind      string         `json:"kind"`
	Actor     Principal      `json:"actor"`
	Data      map[string]any `json:"data,omitempty"`
	CreatedAt int64          `json:"createdAt"`
}

// Principal is the authenticated actor. Bot principals are MyGo assistant bot
// IDs (internal/store/dshbot); the owner principal is the native user.
type Principal struct {
	Kind  string `json:"kind"` // "owner" or "bot"
	BotID string `json:"botId,omitempty"`
}

// OwnerPrincipal returns the owner actor.
func OwnerPrincipal() Principal { return Principal{Kind: "owner"} }

// BotPrincipal returns a bot actor for one MyGo assistant bot ID.
func BotPrincipal(botID string) Principal { return Principal{Kind: "bot", BotID: botID} }

func (p Principal) owner() bool { return p.Kind == "owner" }

func (p Principal) key() string {
	if p.owner() {
		return "owner"
	}
	return "bot:" + p.BotID
}

func (p Principal) valid() bool {
	if p.owner() {
		return true
	}
	return p.Kind == "bot" && p.BotID != ""
}
