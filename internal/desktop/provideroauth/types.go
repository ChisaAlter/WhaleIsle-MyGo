// Package provideroauth owns interactive provider authorization attempts.
// It relays Host authorization events, opens only Host-supplied http(s) URLs in
// the system browser, and never reads browser cookies or credential payloads.
package provideroauth

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Key is a Host credential record key, e.g. "llm-pi-ai/openai-codex".
type Key string

// CredentialKey is the llm-pi-ai credential-record key for one provider route.
func CredentialKey(provider string) Key {
	return Key("llm-pi-ai/" + strings.TrimSpace(provider))
}

// ProviderFromKey extracts the provider route from a llm-pi-ai credential key.
func ProviderFromKey(key Key) (string, bool) {
	provider, ok := strings.CutPrefix(string(key), "llm-pi-ai/")
	return provider, ok && provider != "" && !strings.Contains(provider, "/")
}

type Method struct {
	ID    string
	Label string
}

type Flow struct {
	Key      Key
	Label    string
	Methods  []Method
	InFlight bool
}

type Record struct {
	Configured bool
	Writable   bool
}

// Phase is the authorization attempt state for one key.
type Phase int

const (
	PhaseIdle Phase = iota
	PhaseStarting
	PhaseAwaitingBrowser
	PhaseAwaitingPrompt
	PhaseCancelled
	PhaseFailed
	PhaseUnavailable
)

func (p Phase) String() string {
	switch p {
	case PhaseIdle:
		return "idle"
	case PhaseStarting:
		return "starting"
	case PhaseAwaitingBrowser:
		return "awaiting-browser"
	case PhaseAwaitingPrompt:
		return "awaiting-prompt"
	case PhaseCancelled:
		return "cancelled"
	case PhaseFailed:
		return "failed"
	case PhaseUnavailable:
		return "unavailable"
	default:
		return fmt.Sprintf("phase-%d", int(p))
	}
}

// Status values from authorization.start terminal events.
const (
	StatusAuthorized = "authorized"
	StatusCancelled  = "cancelled"
)

type Notice struct {
	Message string
	URL     *string
	Code    *string
}

type PromptOption struct {
	ID          string
	Label       string
	Description string
}

// Prompt is one interactive Host prompt. Secret answers pass only through
// RespondPrompt; they are never stored in the controller snapshot.
type Prompt struct {
	ID          string
	Kind        string
	Message     string
	Placeholder string
	Options     []PromptOption
}

const (
	EventNotice          = "notice"
	EventPrompt          = "prompt"
	EventPromptWithdrawn = "prompt-withdrawn"
	EventDone            = "done"
	EventError           = "error"
)

type Event struct {
	Kind     string
	Notice   *Notice
	Prompt   *Prompt
	PromptID string
	Status   string
	Code     string
	Message  string
}

// Host is the authorization and credential-record seam of one Host generation.
type Host interface {
	List(ctx context.Context) ([]Flow, error)
	Start(ctx context.Context, key Key, method string, emit func(Event)) error
	Cancel(ctx context.Context, key Key) error
	RespondPrompt(ctx context.Context, promptID string, answer *string) error
	DescribeRecords(ctx context.Context, keys []Key) (map[Key]Record, error)
	DeleteRecord(ctx context.Context, key Key) error
}

// Browser opens an http(s) authorization URL in the system browser.
type Browser interface {
	Open(url string) (Session, error)
}

// Session observes the opened system-browser authorization when the platform
// makes that possible. OpenExternal normally cannot observe an existing
// browser, so Done may never fire; Host settlement and Cancel remain authoritative.
type Session interface {
	Done() <-chan struct{}
}

// ErrorKind classifies failures the settings surface renders differently.
type ErrorKind int

const (
	ErrorHost ErrorKind = iota
	ErrorUnavailable
	ErrorBrowserOpen
	ErrorInvalidWire
)

// Failure is the typed, wire-safe part of one operation failure.
type Failure struct {
	Kind    ErrorKind
	Code    string
	Message string
}

// ErrAuthorizationUnavailable marks a missing authorization or credential-record
// capability: unmounted wire method, absent service, or an explicit Host refusal
// that says the capability is not mounted.
var ErrAuthorizationUnavailable = errors.New("provideroauth: authorization service unavailable")

// Error is a typed seam failure. Message is diagnostic detail, not localized UI copy.
type Error struct {
	Kind    ErrorKind
	Op      string
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	if e.Op != "" {
		return e.Op + " failed"
	}
	return "provider oauth operation failed"
}

func (e *Error) Unwrap() error { return e.Err }

func (e *Error) Is(target error) bool {
	return target == ErrAuthorizationUnavailable && e != nil && e.Kind == ErrorUnavailable
}

func unavailableError(op string, err error) error {
	return &Error{Kind: ErrorUnavailable, Op: op, Message: "authorization capability is unavailable", Err: err}
}

func hostError(op, code, message string, err error) error {
	return &Error{Kind: ErrorHost, Op: op, Code: code, Message: message, Err: err}
}

func browserOpenError(url string, err error) error {
	message := "the system browser could not open the authorization page"
	if err != nil && err.Error() != "" {
		message = err.Error()
	}
	return &Error{Kind: ErrorBrowserOpen, Op: "browser/open", Message: message, Err: err}
}

func invalidWireError(op, message string) error {
	return &Error{Kind: ErrorInvalidWire, Op: op, Message: message}
}

func failureOf(err error) Failure {
	if err == nil {
		return Failure{}
	}
	var typed *Error
	if errors.As(err, &typed) {
		return Failure{Kind: typed.Kind, Code: typed.Code, Message: typed.Error()}
	}
	return Failure{Kind: ErrorHost, Message: err.Error()}
}

// AttemptState is the read model of one authorization attempt. Its fields are
// private so a consumer cannot represent combinations the phase machine does
// not allow; the zero value is a valid idle state.
type AttemptState struct {
	phase   Phase
	notice  *Notice
	prompt  *Prompt
	failure *Failure
	problem *Failure
}

func (s AttemptState) Phase() Phase { return s.phase }

func (s AttemptState) Active() bool {
	return s.phase == PhaseStarting || s.phase == PhaseAwaitingBrowser || s.phase == PhaseAwaitingPrompt
}

func (s AttemptState) Notice() (Notice, bool) {
	if s.notice == nil {
		return Notice{}, false
	}
	return cloneNotice(*s.notice), true
}

func (s AttemptState) Prompt() (Prompt, bool) {
	if s.prompt == nil {
		return Prompt{}, false
	}
	return clonePrompt(*s.prompt), true
}

// Failure is the terminal failure of PhaseFailed.
func (s AttemptState) Failure() (Failure, bool) {
	if s.failure == nil {
		return Failure{}, false
	}
	return *s.failure, true
}

// Problem is a non-terminal operational problem while the attempt remains active,
// such as a browser-open refusal or a rejected prompt response.
func (s AttemptState) Problem() (Failure, bool) {
	if s.problem == nil {
		return Failure{}, false
	}
	return *s.problem, true
}

func idleAttempt() AttemptState { return AttemptState{phase: PhaseIdle} }

func startingAttempt(notice *Notice) AttemptState {
	return AttemptState{phase: PhaseStarting, notice: cloneNoticePtr(notice)}
}

func awaitingBrowserAttempt(notice *Notice, problem *Failure) AttemptState {
	return AttemptState{phase: PhaseAwaitingBrowser, notice: cloneNoticePtr(notice), problem: cloneFailurePtr(problem)}
}

func awaitingPromptAttempt(prompt Prompt, notice *Notice, problem *Failure) AttemptState {
	p := clonePrompt(prompt)
	return AttemptState{phase: PhaseAwaitingPrompt, notice: cloneNoticePtr(notice), prompt: &p, problem: cloneFailurePtr(problem)}
}

func cancelledAttempt() AttemptState { return AttemptState{phase: PhaseCancelled} }

func unavailableAttempt() AttemptState { return AttemptState{phase: PhaseUnavailable} }

func failedAttempt(f Failure) AttemptState {
	return AttemptState{phase: PhaseFailed, failure: &f}
}

func withAttemptProblem(s AttemptState, problem *Failure) AttemptState {
	if !s.Active() {
		return s
	}
	s.problem = cloneFailurePtr(problem)
	return s
}

func cloneNotice(n Notice) Notice {
	if n.URL != nil {
		v := *n.URL
		n.URL = &v
	}
	if n.Code != nil {
		v := *n.Code
		n.Code = &v
	}
	return n
}

func cloneNoticePtr(n *Notice) *Notice {
	if n == nil {
		return nil
	}
	v := cloneNotice(*n)
	return &v
}

func clonePrompt(p Prompt) Prompt {
	p.Options = append([]PromptOption(nil), p.Options...)
	return p
}

func cloneFailurePtr(f *Failure) *Failure {
	if f == nil {
		return nil
	}
	v := *f
	return &v
}

// ProviderSpec is the configurable-provider fact the Models page owns. The
// controller combines it with Host flows so OAuth availability has one owner.
type ProviderSpec struct {
	ID          string
	Label       string
	NativeOAuth bool
}

// ProviderSnapshot is the controller's complete read model for one provider row.
type ProviderSnapshot struct {
	Provider         string
	Key              Key
	Label            string
	Method           Method
	Offered          bool
	HostFlow         bool
	NativeOAuth      bool
	InFlight         bool
	Record           Record
	RecordKnown      bool
	RecordsAvailable bool
	Attempt          AttemptState
	SignOutBusy      bool
	SignOutFailure   *Failure
}

type Snapshot struct {
	Connected        bool
	Ready            bool
	Unavailable      bool
	Err              string
	RecordErr        string
	RecordsAvailable bool
	Providers        map[string]ProviderSnapshot
}

// Provider returns the read model for one configurable provider route.
func (s Snapshot) Provider(id string) (ProviderSnapshot, bool) {
	p, ok := s.Providers[id]
	return p, ok
}
