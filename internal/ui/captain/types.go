// Package captain paints the native Captain work-items pane: one dshbot
// teammate's work items exactly as the approved Wisle-structure prototype,
// on the MyGo native kit. Everything here is a pure view over a snapshot the
// app layer builds from internal/desktop/captain; this package imports no
// desktop or store packages, does no I/O and starts no goroutines.
package captain

// Statuses mirrored from the domain for grouping and filtering only; the
// package never compares them to decide permissions (the service does).
const (
	StatusPlanned  = "planned"
	StatusWorking  = "working"
	StatusNeedsYou = "needs_you"
	StatusWaiting  = "waiting"
	StatusDone     = "done"
	StatusCanceled = "canceled"
)

// Bot is one roster teammate as the pane needs it.
type Bot struct {
	ID        string
	Name      string
	Title     string
	SessionID string
	Detail    string
	NeedsYou  int
}

// Link is one external artifact reference of an item.
type Link struct {
	Kind string
	Ref  string
}

// AskOption is one choice of a structured question.
type AskOption struct {
	Label  string
	Detail string
}

// Ask is the item's unresolved structured owner question.
type Ask struct {
	Prompt  string
	Options []AskOption
}

// Item is the view projection of one work item.
type Item struct {
	UID           string
	Number        int
	Title         string
	Description   string
	DoneMeans     string
	Status        string
	OwnerBotID    string
	AssigneeKind  string
	WaitNote      string
	CloseNote     string
	WaitUntil     int64
	SnoozedUntil  int64
	Revision      int
	CreatedAt     int64
	UpdatedAt     int64
	ClosedAt      int64
	Links         []Link
	Prerequisites []string
	Ask           *Ask
	// OpenPrerequisites lists still-open prerequisite items as "#<n> <title>"
	// display strings, precomputed by the app layer; the accept action stays
	// disabled while it is non-empty.
	OpenPrerequisites []string
}

// Event is one timeline row of the detail view; Text is the app-flattened
// summary (already localized at the domain layer's vocabulary level: item
// titles and free text pass through verbatim).
type Event struct {
	Kind  string
	Actor string // "owner" or "bot"
	Text  string
	At    int64
}

// Detail is the open item plus its event timeline.
type Detail struct {
	Item   Item
	Events []Event
}

// Snapshot is everything the pane paints for one frame, rebuilt by the app
// layer whenever the service or the selection changes.
type Snapshot struct {
	Loaded    bool
	LoadError string
	Bots      []Bot
	Bot       *Bot
	Items     []Item
	Detail    *Detail
}

// State is the pane's persistent interaction state, owned by the shell (one
// instance for the singleton pane) and handed in every frame.
type State struct {
	Tab           string // "" (overview) or "items"
	OpenUID       string
	Filter        string // status filter of the items tab, "" = all open
	Collapsed     map[string]bool
	SnoozeMenu    bool
	ReassignMenu  bool
	CancelOpen    bool
	CancelReason  string
	CommentDraft  string
	CounterFilter string // "" or one of the counter filters: active/auto/needs
}

// Model wires one frame of the pane.
type Model struct {
	Snapshot   Snapshot
	State      *State
	Now        int64 // unix milliseconds, for relative times and snooze presets
	ThemeID    string
	SystemDark bool
	// WriteBusy disables mutation buttons while one owner write is in flight;
	// WriteError is the last write's classified inline error sentence.
	WriteBusy  bool
	WriteError string
	// RevisionConflict marks WriteError as an item_changed outcome so the
	// view can add the refresh-and-retry explanation.
	RevisionConflict bool
	OnClose          func()
	OnAccept         func(uid string, revision int)
	OnSnooze         func(uid string, revision int, until int64)
	OnReassign       func(uid string, revision int, toBotID string)
	OnCancel         func(uid string, revision int, reason string)
	OnComment        func(uid string, revision int, text string)
}
