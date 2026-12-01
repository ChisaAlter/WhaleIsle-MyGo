package assistant

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/state"
	"whaleisle/internal/store/storelocale"
)

// WhaleSettingsEditor holds only this native editor's in-memory drafts. It
// never reads local MEMORY.md, persists drafts, or starts model/session work.
// Host binding, in-flight requests and serialized mutations each own a lease;
// tickets compare the lease token itself, so a rebound host or completed
// mutation can never be matched by a stale ticket.
type WhaleSettingsEditor struct {
	Preferences                 WhalePreferencesEditor
	mu                          sync.Mutex
	host                        string
	revision                    uint64
	scope                       state.LeaseOwner
	scopeL                      state.Lease
	op                          state.LeaseOwner
	opL                         state.Lease
	mut                         state.LeaseOwner
	mutL                        state.Lease
	loaded, seen, busy, confirm bool
	server                      pluginrpc.WhaleSettings
	draft                       pluginrpc.WhaleSettings
	memoryQuery                 string
	memoryResults               []pluginrpc.MemorySearchHit
	memorySearchSource          string
	memorySearchSequence        uint64
	notice                      string
	lastErr                     *state.Fault
	completedAction             string
	completedSerial             uint64
	pub                         state.Published[WhaleSettingsSnapshot]
}
type WhaleSettingsSnapshot struct {
	HostKey                              string
	Loaded, Busy, ConfirmClear           bool
	Name, UserTitle, PersonaText, Memory string
	Server                               pluginrpc.WhaleSettings
	Notice                               string
	Error                                *state.Fault
	Revision                             uint64
	MemoryQuery                          string
	MemoryResults                        []pluginrpc.MemorySearchHit
	MemorySearchSource                   string
	CompletedAction                      string
	CompletedSerial                      uint64
}
type WhaleSettingsTicket struct {
	host        string
	scopeL, opL state.Lease
	revision    uint64
}
type WhaleMemorySearchTicket struct {
	host     string
	scopeL   state.Lease
	sequence uint64
	query    string
}
type WhaleSettingsCommand struct {
	Action      string
	Base, Value pluginrpc.WhaleSettings
}

func (s *WhaleSettingsEditor) publishLocked() {
	s.pub.Publish(WhaleSettingsSnapshot{HostKey: s.host, Loaded: s.loaded, Busy: s.busy || s.mutL.Valid(), ConfirmClear: s.confirm, Name: s.draft.Name, UserTitle: s.draft.UserTitle, PersonaText: s.draft.PersonaText, Memory: s.draft.Memory, Server: s.server, MemoryQuery: s.memoryQuery, MemoryResults: pluginrpc.CloneMemorySearchHits(s.memoryResults), MemorySearchSource: s.memorySearchSource, Notice: s.notice, Error: s.lastErr, Revision: s.revision, CompletedAction: s.completedAction, CompletedSerial: s.completedSerial})
}

func (s *WhaleSettingsEditor) Bind(host string) {
	s.Preferences.Bind(host)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host == host {
		return
	}
	s.scopeL = s.scope.Renew(context.Background())
	s.op.Retire()
	s.mut.Retire()
	s.host = host
	s.loaded = false
	s.seen = false
	s.busy = false
	s.confirm = false
	s.server = pluginrpc.WhaleSettings{}
	s.draft = pluginrpc.WhaleSettings{}
	s.memoryQuery = ""
	s.memoryResults = nil
	s.memorySearchSource = ""
	s.memorySearchSequence++
	s.notice = ""
	s.lastErr = nil
	s.completedAction, s.completedSerial = "", 0
	s.revision++
	s.publishLocked()
}
func (s *WhaleSettingsEditor) Suspend() {
	s.Preferences.Suspend()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scopeL = s.scope.Renew(context.Background())
	s.op.Retire()
	s.mut.Retire()
	if s.busy {
		s.loaded = false
		s.notice = storelocale.T(storelocale.KeyStoreAssistantInterruptedRefreshToVerify)
	}
	s.busy = false
	s.confirm = false
	s.publishLocked()
}
func (s *WhaleSettingsEditor) Snapshot() *state.Version[WhaleSettingsSnapshot] {
	if v := s.pub.Load(); v != nil {
		return v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pub.Load() == nil {
		s.publishLocked()
	}
	return s.pub.Load()
}

// BeginMutation serializes the identity/memory and model/skill writers for the
// same Host. Rebinding revokes only the old ticket, not a newer Host's writer.
func (s *WhaleSettingsEditor) BeginMutation(host string) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == "" || host != s.host || s.busy || s.mutL.Valid() {
		return nil, false
	}
	s.mutL = s.mut.Renew(context.Background())
	scopeL, mutL := s.scopeL, s.mutL
	s.publishLocked()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.host == host && s.scopeL == scopeL && s.mutL == mutL {
			s.mut.Retire()
			s.publishLocked()
		}
	}, true
}
func (s *WhaleSettingsEditor) refilterMemorySearchLocked() {
	if strings.TrimSpace(s.memoryQuery) == "" {
		s.memoryResults = nil
		s.memorySearchSource = ""
		return
	}
	s.memoryResults = pluginrpc.FilterLoadedMemory(s.memoryQuery, pluginrpc.MemoryDocumentEntries(s.draft.Memory))
	s.memorySearchSource = pluginrpc.MemorySearchSourceLocal
}

func (s *WhaleSettingsEditor) SetMemoryQuery(host, query string) (WhaleMemorySearchTicket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == "" || host != s.host {
		return WhaleMemorySearchTicket{}, false
	}
	s.memorySearchSequence++
	s.memoryQuery = query
	s.refilterMemorySearchLocked()
	s.publishLocked()
	ticket := WhaleMemorySearchTicket{host: host, scopeL: s.scopeL, sequence: s.memorySearchSequence, query: strings.TrimSpace(query)}
	return ticket, ticket.query != "" && s.loaded && s.draft.Memory == s.server.Memory
}

func (s *WhaleSettingsEditor) FinishMemorySearch(t WhaleMemorySearchTicket, hits []pluginrpc.MemorySearchHit, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.host == "" || t.host != s.host || t.scopeL != s.scopeL || t.sequence != s.memorySearchSequence || t.query == "" || strings.TrimSpace(s.memoryQuery) != t.query {
		return false
	}
	s.memorySearchSequence++
	if err == nil {
		s.memoryResults = pluginrpc.CloneMemorySearchHits(hits)
		s.memorySearchSource = pluginrpc.MemorySearchSourceHost
	} else {
		s.refilterMemorySearchLocked()
	}
	s.publishLocked()
	return true
}

func (s *WhaleSettingsEditor) Edit(host, field, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == "" || s.host != host {
		return
	}
	switch field {
	case "memory":
		s.draft.Memory = value
		s.memorySearchSequence++
		s.refilterMemorySearchLocked()
	case "persona":
		s.draft.PersonaText = value
	case "name":
		s.draft.Name = value
	case "title":
		s.draft.UserTitle = value
	default:
		return
	}
	s.revision++
	s.confirm = false
	s.notice = ""
	s.publishLocked()
}
func (s *WhaleSettingsEditor) Restore(host, field string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host != s.host || s.busy || !s.loaded {
		return
	}
	switch field {
	case "memory":
		s.draft.Memory = s.server.Memory
		s.memorySearchSequence++
		s.refilterMemorySearchLocked()
	case "persona":
		s.draft.PersonaText = s.server.PersonaText
	case "identity":
		s.draft.Name = s.server.Name
		s.draft.UserTitle = s.server.UserTitle
	default:
		return
	}
	s.revision++
	s.confirm = false
	s.lastErr = nil
	s.notice = storelocale.T(storelocale.KeyStoreAssistantDraftRestoredFromHost)
	s.publishLocked()
}
func (s *WhaleSettingsEditor) ticket() WhaleSettingsTicket {
	s.opL = s.op.Renew(context.Background())
	s.busy = true
	s.confirm = false
	s.lastErr = nil
	s.notice = ""
	return WhaleSettingsTicket{s.host, s.scopeL, s.opL, s.revision}
}
func (s *WhaleSettingsEditor) matches(q WhaleSettingsTicket) bool {
	return q.host == s.host && q.scopeL == s.scopeL && q.opL == s.opL && s.opL.Valid() && s.busy
}
func (s *WhaleSettingsEditor) BeginLoad(host string) (WhaleSettingsTicket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == "" || host != s.host || s.busy {
		return WhaleSettingsTicket{}, false
	}
	t := s.ticket()
	s.memorySearchSequence++
	s.publishLocked()
	return t, true
}
func (s *WhaleSettingsEditor) mergeRead(v pluginrpc.WhaleSettings) {
	if !s.seen || !s.server.SameIdentity(v) {
		s.draft = v
		s.revision++
		if s.seen {
			s.notice = storelocale.T(storelocale.KeyStoreAssistantWhaleIdentityChanged)
		}
	} else {
		if s.draft.Memory == s.server.Memory {
			s.draft.Memory = v.Memory
		}
		if s.draft.Name == s.server.Name {
			s.draft.Name = v.Name
		}
		if s.draft.UserTitle == s.server.UserTitle {
			s.draft.UserTitle = v.UserTitle
		}
		if s.draft.PersonaText == s.server.PersonaText {
			s.draft.PersonaText = v.PersonaText
		}
	}
	s.server = v
	s.loaded = true
	s.seen = true
	s.memorySearchSequence++
	s.refilterMemorySearchLocked()
}
func (s *WhaleSettingsEditor) FinishLoad(q WhaleSettingsTicket, v pluginrpc.WhaleSettings, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.matches(q) {
		return false
	}
	s.busy = false
	if err != nil {
		s.loaded = false
		s.lastErr = state.FaultOf(err)
		s.publishLocked()
		return true
	}
	s.mergeRead(v)
	if s.notice == "" {
		s.notice = storelocale.T(storelocale.KeyStoreAssistantLoadedUnsavedDraftsPreserved)
	}
	s.publishLocked()
	return true
}
func (s *WhaleSettingsEditor) ReviewClear(host string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == s.host && s.loaded && !s.busy {
		s.confirm = true
		s.notice = ""
		s.publishLocked()
	}
}
func (s *WhaleSettingsEditor) CancelClear(host string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == s.host && !s.busy {
		s.confirm = false
		s.publishLocked()
	}
}
func (s *WhaleSettingsEditor) BeginWrite(host, action string) (WhaleSettingsTicket, WhaleSettingsCommand, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == "" || host != s.host || s.busy || !s.loaded {
		return WhaleSettingsTicket{}, WhaleSettingsCommand{}, false
	}
	cmd := WhaleSettingsCommand{action, s.server, s.draft}
	if action == "clear" {
		if !s.confirm {
			return WhaleSettingsTicket{}, WhaleSettingsCommand{}, false
		}
	} else {
		fault, validAction := validateWhaleWrite(action, cmd.Value)
		if !validAction {
			return WhaleSettingsTicket{}, WhaleSettingsCommand{}, false
		}
		if fault != nil {
			s.lastErr = fault
			s.publishLocked()
			return WhaleSettingsTicket{}, WhaleSettingsCommand{}, false
		}
	}
	t := s.ticket()
	if action == "memory" || action == "clear" {
		s.memorySearchSequence++
	}
	s.publishLocked()
	return t, cmd, true
}

func validateWhaleWrite(action string, value pluginrpc.WhaleSettings) (*state.Fault, bool) {
	var patch pluginrpc.WhaleSettingsPatch
	switch action {
	case "memory":
		if pluginrpc.WhaleTextLength(value.Memory) > 40000 {
			return state.FaultText(storelocale.T(storelocale.KeyStoreAssistantMemoryExceeds40000Utf16Units)), true
		}
		return nil, true
	case "identity":
		if pluginrpc.WhaleTextLength(value.Name) > 64 {
			return state.FaultText(storelocale.Pick("名称不能超过 64 个字符。", "Name cannot exceed 64 UTF-16 units.")), true
		}
		if pluginrpc.WhaleTextLength(value.UserTitle) > 64 {
			return state.FaultText(storelocale.Pick("称呼不能超过 64 个字符。", "User title cannot exceed 64 UTF-16 units.")), true
		}
		patch = pluginrpc.WhaleSettingsPatch{Name: &value.Name, UserTitle: &value.UserTitle}
	case "name":
		if pluginrpc.WhaleTextLength(value.Name) > 64 {
			return state.FaultText(storelocale.Pick("名称不能超过 64 个字符。", "Name cannot exceed 64 UTF-16 units.")), true
		}
		patch = pluginrpc.WhaleSettingsPatch{Name: &value.Name}
	case "title":
		if pluginrpc.WhaleTextLength(value.UserTitle) > 64 {
			return state.FaultText(storelocale.Pick("称呼不能超过 64 个字符。", "User title cannot exceed 64 UTF-16 units.")), true
		}
		patch = pluginrpc.WhaleSettingsPatch{UserTitle: &value.UserTitle}
	case "persona":
		if pluginrpc.WhaleTextLength(value.PersonaText) > 4000 {
			return state.FaultText(storelocale.Pick("人设说明不能超过 4000 个字符。", "Persona text cannot exceed 4000 UTF-16 units.")), true
		}
		patch = pluginrpc.WhaleSettingsPatch{PersonaText: &value.PersonaText}
	default:
		return nil, false
	}
	if err := pluginrpc.ValidateWhaleSettingsPatch(patch); err != nil {
		log.Printf("[assistant] whale_settings.validate %s: %v", action, err)
		return state.FaultOf(err), true
	}
	return nil, true
}

// Check compares only the edited field, plus the canonical Whale identity.
// The upstream API has no CAS; this preflight detects known changes, not races.
func (cmd WhaleSettingsCommand) Check(current pluginrpc.WhaleSettings) error {
	if !cmd.Base.SameIdentity(current) {
		return errors.New(storelocale.T(storelocale.KeyStoreAssistantWhaleIdentityChangedRefresh))
	}
	same := false
	switch cmd.Action {
	case "memory", "clear":
		same = cmd.Base.Memory == current.Memory
	case "identity":
		same = cmd.Base.Name == current.Name && cmd.Base.UserTitle == current.UserTitle
	case "name":
		same = cmd.Base.Name == current.Name
	case "title":
		same = cmd.Base.UserTitle == current.UserTitle
	case "persona":
		same = cmd.Base.PersonaText == current.PersonaText
	}
	if !same {
		return errors.New(storelocale.T(storelocale.KeyStoreAssistantHostContentChangedRefreshAndCompare))
	}
	return nil
}
func (s *WhaleSettingsEditor) FinishWrite(q WhaleSettingsTicket, cmd WhaleSettingsCommand, actual *pluginrpc.WhaleSettings, accepted bool, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.matches(q) {
		return false
	}
	s.busy = false
	s.confirm = false
	if err != nil || actual == nil || !accepted {
		s.loaded = false
		if accepted {
			s.notice = storelocale.T(storelocale.KeyStoreAssistantHostConfirmedTheOperationRefreshTo)
		} else {
			s.notice = storelocale.T(storelocale.KeyStoreAssistantNotConfirmedDraftRetainedRefreshBef)
		}
		if err != nil {
			s.lastErr = state.FaultOf(err)
		}
		s.publishLocked()
		return true
	}
	if !cmd.Base.SameIdentity(*actual) {
		s.loaded = false
		s.lastErr = state.FaultText(storelocale.T(storelocale.KeyStoreAssistantWhaleIdentityChangedAfterSubmission))
		s.publishLocked()
		return true
	}
	matches := true
	switch cmd.Action {
	case "memory":
		matches = actual.Memory == cmd.Value.Memory
	case "persona":
		matches = actual.PersonaText == cmd.Value.PersonaText
	case "identity", "name", "title":
		name := strings.TrimSpace(cmd.Value.Name)
		if name == "" {
			name = storelocale.T(storelocale.KeyStoreAssistantWhale)
		}
		matches = (cmd.Action == "title" || actual.Name == name) && (cmd.Action == "name" || actual.UserTitle == strings.TrimSpace(cmd.Value.UserTitle))
	}
	if !matches {
		s.mergeWriteRead(*actual, cmd.Action, true)
		s.lastErr = state.FaultText(storelocale.T(storelocale.KeyStoreAssistantHostAcceptedTheWriteButReadBackDi))
		s.publishLocked()
		return true
	}
	if q.revision == s.revision {
		switch cmd.Action {
		case "memory", "clear":
			s.draft.Memory = actual.Memory
		case "identity":
			s.draft.Name = actual.Name
			s.draft.UserTitle = actual.UserTitle
		case "name":
			s.draft.Name = actual.Name
		case "title":
			s.draft.UserTitle = actual.UserTitle
		case "persona":
			s.draft.PersonaText = actual.PersonaText
		}
	}
	s.mergeWriteRead(*actual, cmd.Action, q.revision != s.revision)
	s.lastErr = nil
	s.notice = storelocale.T(storelocale.KeyStoreAssistantSavedAndReadBackFromHost)
	s.completedAction = cmd.Action
	s.completedSerial++
	if cmd.Action == "clear" {
		s.notice = storelocale.T(storelocale.KeyStoreAssistantClearConfirmedByHostCurrentContents)
	}
	s.publishLocked()
	return true
}

// Current invalidates a captured write when the editor closes or owner changes.
func (s *WhaleSettingsEditor) Current(q WhaleSettingsTicket) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.matches(q)
}

// A newer edit can intentionally equal the previous server value. Do not let
// the usual clean-field refresh heuristic consume that edit after a write.
func (s *WhaleSettingsEditor) mergeWriteRead(actual pluginrpc.WhaleSettings, action string, preserve bool) {
	draft := s.draft
	s.mergeRead(actual)
	if !preserve {
		return
	}
	switch action {
	case "memory", "clear":
		s.draft.Memory = draft.Memory
		s.refilterMemorySearchLocked()
	case "persona":
		s.draft.PersonaText = draft.PersonaText
	case "identity":
		s.draft.Name = draft.Name
		s.draft.UserTitle = draft.UserTitle
	case "name":
		s.draft.Name = draft.Name
	case "title":
		s.draft.UserTitle = draft.UserTitle
	}
}
