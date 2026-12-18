package bots

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrRevisionConflict reports an optimistic-concurrency mismatch: the caller's
// expectedRevision no longer matches the item's current Revision.
var ErrRevisionConflict = errors.New("bots: revision conflict")

// ErrNotFound reports a missing catalog entity.
var ErrNotFound = errors.New("bots: not found")

// sentinelDetail is a typed error pairing a static sentinel (for errors.Is)
// with formatted context that never embeds another failure's own text.
type sentinelDetail struct {
	sentinel error
	detail   string
}

func (e *sentinelDetail) Error() string { return e.detail }
func (e *sentinelDetail) Unwrap() error { return e.sentinel }

func wrapSentinel(sentinel error, format string, args ...any) error {
	return &sentinelDetail{sentinel: sentinel, detail: fmt.Sprintf(format, args...)}
}

func invalid(label string) error {
	return fmt.Errorf("invalid %s", label)
}

func clampString(value string, max int, label string, required bool) (string, error) {
	text := strings.TrimSpace(value)
	if (required && text == "") || len([]rune(text)) > max {
		return "", invalid(label)
	}
	return text, nil
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]), hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]), hex.EncodeToString(b[8:10]), hex.EncodeToString(b[10:16]))
}

// Accessors — all return deep copies so callers never share mutable state.

// Items lists catalog items in insertion order.
func (s *Service) Items() []Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Item, 0, len(s.itemOrder))
	for _, id := range s.itemOrder {
		if item, ok := s.items[id]; ok {
			out = append(out, cloneItem(item))
		}
	}
	return out
}

// Item returns one catalog item.
func (s *Service) Item(id string) (Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[id]
	if !ok {
		return Item{}, false
	}
	return cloneItem(item), true
}

// ItemBySession resolves a session id to its catalog item.
func (s *Service) ItemBySession(sessionID string) (Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.itemOrder {
		if item, ok := s.items[id]; ok && item.SessionID == sessionID {
			return cloneItem(item), true
		}
	}
	return Item{}, false
}

// Sections lists sections in insertion order.
func (s *Service) Sections() []Section {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Section, 0, len(s.sectionOrder))
	for _, id := range s.sectionOrder {
		if sec, ok := s.sections[id]; ok {
			out = append(out, *sec)
		}
	}
	return out
}

// Routines lists routines in insertion order.
func (s *Service) Routines() []Routine {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Routine, 0, len(s.routineOrder))
	for _, id := range s.routineOrder {
		if r, ok := s.routines[id]; ok {
			out = append(out, cloneRoutine(r))
		}
	}
	return out
}

// Tasks lists tasks in insertion order.
func (s *Service) Tasks() []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Task, 0, len(s.taskOrder))
	for _, id := range s.taskOrder {
		if t, ok := s.tasks[id]; ok {
			out = append(out, cloneTask(t))
		}
	}
	return out
}

// Audit returns the bounded audit log.
func (s *Service) Audit() []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AuditEntry(nil), s.audit...)
}

// CatalogMeta returns catalog-level scalars.
func (s *Service) CatalogMeta() Meta {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta
}

func cloneItem(item *Item) Item {
	cp := *item
	cp.AllowedSenderIDs = append([]string(nil), item.AllowedSenderIDs...)
	cp.MemberBotIDs = append([]string(nil), item.MemberBotIDs...)
	cp.Inbox = append([]InboxMail(nil), item.Inbox...)
	if item.Holds != nil {
		cp.Holds = map[string]GroupHoldStamp{}
		for k, v := range item.Holds {
			cp.Holds[k] = v
		}
	}
	cp.Capabilities.Tools.Names = append([]string(nil), item.Capabilities.Tools.Names...)
	cp.Capabilities.Skills.Names = append([]string(nil), item.Capabilities.Skills.Names...)
	cp.Capabilities.MCP.Names = append([]string(nil), item.Capabilities.MCP.Names...)
	return cp
}

func cloneRoutine(r *Routine) Routine {
	cp := *r
	cp.ContextFrom = append([]string(nil), r.ContextFrom...)
	cp.RunHistory = append([]RoutineRun(nil), r.RunHistory...)
	if r.Watch != nil {
		w := *r.Watch
		cp.Watch = &w
	}
	return cp
}

func cloneTask(t *Task) Task {
	cp := *t
	cp.Constraints = append([]string(nil), t.Constraints...)
	cp.Events = append([]TaskEvent(nil), t.Events...)
	return cp
}

// ProfileInput carries the writable profile fields, mirroring the input of
// normalizeBotDraft in vendor/dshbot/lib/profile-ops.js:59-138. Optional
// pointer fields distinguish "not provided" from "cleared" exactly where the
// plugin uses Object.hasOwn.
type ProfileInput struct {
	ID                 string
	Kind               string // "bot" or "room"; empty = bot for create
	Name               string
	Title              *string // nil keeps current on update
	Description        string
	Avatar             *Avatar
	WorkspaceID        string
	Model              Model
	Capabilities       Capabilities
	MemberBotIDs       []string // rooms only
	AllowedSenderIDs   []string // bots only
	MaxRounds          int      // rooms only
	MaxSpeaks          int      // rooms only
	Objective          *string
	ObjectiveMaxRounds int // 0 keeps current/default on update
	MemoryReview       *bool
	Notify             *bool
	SessionID          string // create only; empty generates one
	SectionID          string
}

// SaveProfile creates or updates one bot/room profile, porting the validation
// of normalizeBotDraft (profile-ops.js:59-138). create = no existing item with
// input.ID. Returns the saved item.
func (s *Service) SaveProfile(input ProfileInput, expectedRevision int) (Item, error) {
	var saved Item
	err := s.mutate(func(tx *tx) error {
		at := s.nowMs()
		var current *Item
		if input.ID != "" {
			if existing, ok := s.items[input.ID]; ok {
				cp := cloneItem(existing)
				current = &cp
			}
		}
		create := current == nil

		id := input.ID
		if create {
			trimmed, err := clampString(input.ID, MaxBotID, "bot id", false)
			if err != nil {
				return err
			}
			id = trimmed
			if id == "" {
				id = newID()
			}
		}
		kind := "bot"
		if !create {
			kind = current.Kind
		} else if input.Kind == "room" {
			kind = "room"
		}

		name, err := clampString(input.Name, MaxName, "name", true)
		if err != nil {
			return err
		}
		// profile-ops.js:63-66 — name unique per kind, case-insensitive.
		for _, otherID := range s.itemOrder {
			other := s.items[otherID]
			if other == nil || other.ID == id || other.Kind != kind {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(other.Name), name) {
				label := "Bot"
				if kind == "room" {
					label = "group"
				}
				return fmt.Errorf("a %s named %q already exists", label, name)
			}
		}

		sessionID := ""
		if create {
			trimmed, err := clampString(input.SessionID, MaxSessionID, "session id", false)
			if err != nil {
				return err
			}
			sessionID = trimmed
			if sessionID == "" {
				sessionID = "session-" + newID()
			}
			for _, otherID := range s.itemOrder {
				other := s.items[otherID]
				if other != nil && (other.ID == id || other.SessionID == sessionID) {
					return fmt.Errorf("bot identity already exists")
				}
			}
		} else {
			sessionID = current.SessionID
			// The workspace-move rewrite of the plugin's update flow
			// (profile-ops.js:667-670): the caller mints the replacement
			// identity and passes it explicitly; the rewrite is atomic with
			// the profile write and collision-checked like a creation.
			if trimmed := strings.TrimSpace(input.SessionID); trimmed != "" && trimmed != current.SessionID {
				if len(trimmed) > MaxSessionID {
					return fmt.Errorf("session id must be at most %d characters", MaxSessionID)
				}
				for _, otherID := range s.itemOrder {
					other := s.items[otherID]
					if other != nil && other.SessionID == trimmed {
						return fmt.Errorf("bot identity already exists")
					}
				}
				sessionID = trimmed
			}
		}

		botIDs := activeBotIDs(s)
		memberBotIDs := []string(nil)
		if kind == "room" {
			memberBotIDs = dedupeStrings(input.MemberBotIDs)
			if len(memberBotIDs) < GroupMinMembers || len(memberBotIDs) > GroupMaxMembers {
				return fmt.Errorf("group members must contain 2-6 available Bots")
			}
			for _, member := range memberBotIDs {
				if !botIDs[member] {
					return fmt.Errorf("group members must contain 2-6 available Bots")
				}
			}
		}
		allowedSenderIDs := []string(nil)
		if kind != "room" {
			allowedSenderIDs = dedupeStrings(input.AllowedSenderIDs)
			for _, sender := range allowedSenderIDs {
				if sender == id || !botIDs[sender] {
					return fmt.Errorf("message and task sources must be available peer Bots")
				}
			}
		}

		title := ""
		if kind != "room" {
			rawTitle := input.Title
			if !create && rawTitle == nil {
				currentTitle := current.Title
				rawTitle = &currentTitle
			}
			if rawTitle != nil {
				title, err = clampString(*rawTitle, MaxBotTitle, "title", false)
				if err != nil {
					return err
				}
			}
		}

		sectionID := input.SectionID
		if !create && sectionID == "" {
			sectionID = current.SectionID
		}
		sectionID, err = clampString(sectionID, MaxSectionID, "section id", false)
		if err != nil {
			return err
		}
		if sectionID != "" {
			if _, ok := s.sections[sectionID]; !ok {
				return fmt.Errorf("section is unavailable")
			}
		}

		maxRounds := DefaultMaxRounds
		maxSpeaks := DefaultMaxSpeaks
		if kind == "room" {
			maxRounds = input.MaxRounds
			maxSpeaks = input.MaxSpeaks
			if maxRounds < 1 || maxRounds > GroupMaxRounds || maxSpeaks < 1 || maxSpeaks > GroupMaxMemberTurns {
				return fmt.Errorf("group limits are invalid")
			}
		} else if !create {
			maxRounds = current.MaxRounds
			maxSpeaks = current.MaxSpeaks
		}

		objective := ""
		if kind != "room" {
			switch {
			case input.Objective != nil:
				objective, err = clampString(*input.Objective, MaxObjective, "objective", false)
				if err != nil {
					return err
				}
			case !create:
				objective = current.Objective
			}
		}
		objectiveMaxRounds := ObjectiveMaxRoundsDefault
		if kind != "room" {
			switch {
			case input.ObjectiveMaxRounds != 0:
				objectiveMaxRounds = input.ObjectiveMaxRounds
			case !create && current.ObjectiveMaxRounds != 0:
				objectiveMaxRounds = current.ObjectiveMaxRounds
			}
			if objectiveMaxRounds < ObjectiveMaxRoundsMin || objectiveMaxRounds > ObjectiveMaxRoundsMax {
				return fmt.Errorf("objective round cap is invalid")
			}
		}

		memoryReview := true
		notify := true
		if kind != "room" {
			if input.MemoryReview != nil {
				memoryReview = *input.MemoryReview
			} else if !create {
				memoryReview = current.MemoryReview
			}
			if input.Notify != nil {
				notify = *input.Notify
			} else if !create {
				notify = current.Notify
			}
		}

		model := Model{}
		if kind != "room" {
			model, err = normalizeModel(input.Model)
			if err != nil {
				return err
			}
		}

		description, err := clampString(input.Description, MaxDescription, "description", false)
		if err != nil {
			return err
		}
		workspaceID, err := clampString(input.WorkspaceID, MaxWorkspaceID, "workspace id", false)
		if err != nil {
			return err
		}

		capabilities := normalizeCapabilities(input.Capabilities)
		if kind == "room" && !create {
			capabilities = current.Capabilities
		}

		if !create && expectedRevision != current.Revision {
			return wrapSentinel(ErrRevisionConflict, "item %s is at revision %d, expected %d", id, current.Revision, expectedRevision)
		}

		next := Item{
			ID:                 id,
			Kind:               kind,
			SessionID:          sessionID,
			Name:               name,
			Title:              title,
			SectionID:          sectionID,
			Description:        description,
			Avatar:             NormalizeAvatar(input.Avatar, id),
			WorkspaceID:        workspaceID,
			Model:              model,
			AllowedSenderIDs:   allowedSenderIDs,
			MemberBotIDs:       memberBotIDs,
			Objective:          objective,
			ObjectiveMaxRounds: objectiveMaxRounds,
			MemoryReview:       memoryReview,
			Notify:             notify,
			Capabilities:       capabilities,
			MaxRounds:          maxRounds,
			MaxSpeaks:          maxSpeaks,
			CreatedAt:          at,
			UpdatedAt:          at,
			ReadInitialized:    true,
		}
		if !create {
			next.Pinned = current.Pinned
			next.Hidden = current.Hidden
			next.PinOrder = current.PinOrder
			next.Holds = current.Holds
			next.HoldCheckpoint = current.HoldCheckpoint
			next.Inbox = current.Inbox
			next.ReadInitialized = current.ReadInitialized
			next.LastSeenSeq = current.LastSeenSeq
			next.CreatedAt = current.CreatedAt
			next.Revision = current.Revision + 1
		} else {
			next.Revision = 1
		}
		tx.putItem(next)
		saved = next
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return saved, nil
}

func normalizeModel(value Model) (Model, error) {
	provider, err := clampString(value.Provider, 200, "model provider", false)
	if err != nil {
		return Model{}, err
	}
	model, err := clampString(value.Model, 500, "model", false)
	if err != nil {
		return Model{}, err
	}
	if (provider == "") != (model == "") {
		return Model{}, fmt.Errorf("model provider and model must be selected together")
	}
	effort, err := clampString(value.ReasoningEffort, 100, "reasoning effort", false)
	if err != nil {
		return Model{}, err
	}
	if provider == "" && effort != "" {
		return Model{}, fmt.Errorf("reasoning effort requires a selected model")
	}
	return Model{Provider: provider, Model: model, ReasoningEffort: effort}, nil
}

func normalizeCapabilities(value Capabilities) Capabilities {
	group := func(raw CapabilityGroup) CapabilityGroup {
		mode := "all"
		if raw.Mode == "selected" {
			mode = "selected"
		}
		var names []string
		seen := map[string]bool{}
		for _, name := range raw.Names {
			trimmed, err := clampString(name, 300, "capability name", false)
			if err != nil || trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			names = append(names, trimmed)
		}
		return CapabilityGroup{Mode: mode, Names: names}
	}
	return Capabilities{Tools: group(value.Tools), Skills: group(value.Skills), MCP: group(value.MCP)}
}

func activeBotIDs(s *Service) map[string]bool {
	out := map[string]bool{}
	for _, id := range s.itemOrder {
		if item := s.items[id]; item != nil && item.Kind != "room" {
			out[item.ID] = true
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// DuplicateBot clones a bot/room under a free derived name, porting
// duplicateName (profile-ops.js:143-152): suffix -2..-99, case-insensitive
// uniqueness within the kind.
func (s *Service) DuplicateBot(sourceID, name string) (Item, error) {
	var saved Item
	err := s.mutate(func(tx *tx) error {
		source, ok := s.items[sourceID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", sourceID)
		}
		src := cloneItem(source)
		at := s.nowMs()

		name = strings.TrimSpace(name)
		if name == "" {
			name = src.Name
		}
		names := map[string]bool{}
		for _, id := range s.itemOrder {
			if other := s.items[id]; other != nil && other.Kind == src.Kind {
				names[strings.ToLower(strings.TrimSpace(other.Name))] = true
			}
		}
		free := ""
		base := name
		for number := 2; number < 100; number++ {
			suffix := fmt.Sprintf("-%d", number)
			runes := []rune(base)
			if len(runes) > MaxName-len([]rune(suffix)) {
				runes = runes[:MaxName-len([]rune(suffix))]
			}
			candidate := string(runes) + suffix
			if !names[strings.ToLower(candidate)] {
				free = candidate
				break
			}
		}
		if free == "" {
			return fmt.Errorf("no free name is available for the duplicate")
		}

		next := src
		next.ID = newID()
		next.SessionID = "session-" + newID()
		next.Name = free
		next.CreatedAt = at
		next.UpdatedAt = at
		next.Revision = 1
		next.Pinned = false
		next.PinOrder = 0
		next.Inbox = nil
		next.Holds = nil
		next.HoldCheckpoint = GroupHoldCheckpoint{Version: 1, ProcessedThroughSeq: -1}
		next.ReadInitialized = true
		next.LastSeenSeq = 0
		tx.putItem(next)
		saved = next
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return saved, nil
}

// DeletePreview lists what deleting one item cascades onto, porting
// dependencies() (profile-ops.js:332-339): rooms holding the bot, its
// routines, non-terminal tasks touching it, and bots listing it as a sender.
type DeletePreview struct {
	Groups   []string `json:"groups"`
	Routines []string `json:"routines"`
	Tasks    []string `json:"tasks"`
	Sources  []string `json:"sources"`
}

// PreviewDelete computes the cascade impact without mutating anything.
func (s *Service) PreviewDelete(id string) (DeletePreview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[id]; !ok {
		return DeletePreview{}, wrapSentinel(ErrNotFound, "bot %s", id)
	}
	out := DeletePreview{}
	for _, itemID := range s.itemOrder {
		candidate := s.items[itemID]
		if candidate == nil {
			continue
		}
		if candidate.Kind == "room" && containsString(candidate.MemberBotIDs, id) {
			out.Groups = append(out.Groups, candidate.ID)
		}
		if candidate.Kind != "room" && containsString(candidate.AllowedSenderIDs, id) {
			out.Sources = append(out.Sources, candidate.ID)
		}
	}
	for _, routineID := range s.routineOrder {
		if r := s.routines[routineID]; r != nil && r.BotID == id {
			out.Routines = append(out.Routines, r.ID)
		}
	}
	for _, taskID := range s.taskOrder {
		if t := s.tasks[taskID]; t != nil && !TerminalTaskStatuses[t.Status] && (t.FromID == id || t.ToID == id) {
			out.Tasks = append(out.Tasks, t.ID)
		}
	}
	sort.Strings(out.Groups)
	sort.Strings(out.Routines)
	sort.Strings(out.Tasks)
	sort.Strings(out.Sources)
	return out, nil
}

// DeleteBot removes one item with the full cascade of cascadeDelete
// (profile-ops.js:340-380): rooms losing a member below the 2-member floor are
// removed, memberships and sender references are scrubbed, related non-terminal
// tasks are cancelled with an event, the bot's routines are removed, inbox mail
// bound to cancelled tasks/removed routines is filtered everywhere, and one
// audit row is appended (ring of 200).
func (s *Service) DeleteBot(id string) error {
	return s.mutate(func(tx *tx) error {
		target, ok := s.items[id]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", id)
		}
		at := s.nowMs()
		removedRoutineIDs := map[string]bool{}
		for _, routineID := range s.routineOrder {
			if r := s.routines[routineID]; r != nil && r.BotID == id {
				removedRoutineIDs[r.ID] = true
			}
		}
		cancelledTaskIDs := map[string]bool{}
		for _, taskID := range s.taskOrder {
			if t := s.tasks[taskID]; t != nil && !TerminalTaskStatuses[t.Status] && (t.FromID == id || t.ToID == id) {
				cancelledTaskIDs[t.ID] = true
			}
		}

		tx.deleteItem(id)
		filterInbox := func(inbox []InboxMail) []InboxMail {
			out := make([]InboxMail, 0, len(inbox))
			for _, mail := range inbox {
				if cancelledTaskIDs[mail.TaskID] || removedRoutineIDs[mail.RoutineID] {
					continue
				}
				out = append(out, mail)
			}
			return out
		}
		for _, itemID := range s.itemOrder {
			candidate := s.items[itemID]
			if candidate == nil || candidate.ID == id {
				continue
			}
			cp := cloneItem(candidate)
			changed := false
			if candidate.Kind == "room" && containsString(candidate.MemberBotIDs, id) {
				members := make([]string, 0, len(candidate.MemberBotIDs))
				for _, member := range candidate.MemberBotIDs {
					if member != id {
						members = append(members, member)
					}
				}
				if len(members) < GroupMinMembers {
					tx.deleteItem(candidate.ID)
					continue
				}
				cp.MemberBotIDs = members
				changed = true
			}
			if candidate.Kind != "room" && containsString(candidate.AllowedSenderIDs, id) {
				senders := make([]string, 0, len(candidate.AllowedSenderIDs))
				for _, sender := range candidate.AllowedSenderIDs {
					if sender != id {
						senders = append(senders, sender)
					}
				}
				cp.AllowedSenderIDs = senders
				changed = true
			}
			filtered := filterInbox(cp.Inbox)
			if len(filtered) != len(cp.Inbox) {
				cp.Inbox = filtered
				changed = true
			}
			if changed {
				cp.UpdatedAt = at
				cp.Revision++
				tx.putItem(cp)
			}
		}
		for _, taskID := range s.taskOrder {
			t := s.tasks[taskID]
			if t == nil || TerminalTaskStatuses[t.Status] || (t.FromID != id && t.ToID != id) {
				continue
			}
			cp := cloneTask(t)
			cp.Status = "cancelled"
			cp.Error = "Bot profile was removed."
			cp.UpdatedAt = at
			cp.Events = append(cp.Events, TaskEvent{Type: "cancelled", ActorID: "user", Detail: "Bot profile removed", At: at})
			tx.putTask(cp)
		}
		for routineID := range removedRoutineIDs {
			tx.deleteRoutine(routineID)
		}
		tx.appendAudit(AuditEntry{
			ID:     newID(),
			Type:   "bot.deleted",
			FromID: "user",
			ToID:   id,
			Detail: fmt.Sprintf("Removed %s; preserved Session history.", BotDisplayName(target, "Bot")),
			At:     at,
		})
		return nil
	})
}

// Section ops (control-plane.js section/* endpoints, profile-ops.js
// sectionSnapshot semantics).

func (s *Service) sectionNameAvailable(name string, exceptID string) error {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, id := range s.sectionOrder {
		sec := s.sections[id]
		if sec != nil && sec.ID != exceptID && strings.ToLower(strings.TrimSpace(sec.Name)) == key {
			return fmt.Errorf("a section named %q already exists", strings.TrimSpace(sec.Name))
		}
	}
	return nil
}

// CreateSection adds one section; names are unique case-insensitively.
func (s *Service) CreateSection(name string) (Section, error) {
	var created Section
	err := s.mutate(func(tx *tx) error {
		trimmed, err := clampString(name, MaxName, "name", true)
		if err != nil {
			return err
		}
		if err := s.sectionNameAvailable(trimmed, ""); err != nil {
			return err
		}
		at := s.nowMs()
		sec := Section{ID: newID(), Name: trimmed, CreatedAt: at, UpdatedAt: at}
		tx.putSection(sec)
		created = sec
		return nil
	})
	if err != nil {
		return Section{}, err
	}
	return created, nil
}

// RenameSection renames one section with the same uniqueness rule.
func (s *Service) RenameSection(id, name string) error {
	return s.mutate(func(tx *tx) error {
		sec, ok := s.sections[id]
		if !ok {
			return wrapSentinel(ErrNotFound, "section %s", id)
		}
		trimmed, err := clampString(name, MaxName, "name", true)
		if err != nil {
			return err
		}
		if err := s.sectionNameAvailable(trimmed, id); err != nil {
			return err
		}
		next := *sec
		next.Name = trimmed
		next.UpdatedAt = s.nowMs()
		tx.putSection(next)
		return nil
	})
}

// MoveSection reorders sections; index is clamped into range.
func (s *Service) MoveSection(id string, index int) error {
	return s.mutate(func(tx *tx) error {
		if _, ok := s.sections[id]; !ok {
			return wrapSentinel(ErrNotFound, "section %s", id)
		}
		order := append([]string(nil), s.sectionOrder...)
		order = removeString(order, id)
		if index < 0 {
			index = 0
		}
		if index > len(order) {
			index = len(order)
		}
		order = append(order[:index], append([]string{id}, order[index:]...)...)
		tx.records = append(tx.records, record{Type: "sections.order", SectionOrder: order})
		return nil
	})
}

// AssignSection moves items into (or out of, empty id) a section.
func (s *Service) AssignSection(sectionID string, itemIDs []string) error {
	return s.mutate(func(tx *tx) error {
		if sectionID != "" {
			if _, ok := s.sections[sectionID]; !ok {
				return fmt.Errorf("section is unavailable")
			}
		}
		at := s.nowMs()
		for _, itemID := range dedupeStrings(itemIDs) {
			item := s.items[itemID]
			if item == nil {
				return wrapSentinel(ErrNotFound, "bot %s", itemID)
			}
			if item.SectionID == sectionID {
				continue
			}
			cp := cloneItem(item)
			cp.SectionID = sectionID
			cp.UpdatedAt = at
			cp.Revision++
			tx.putItem(cp)
		}
		return nil
	})
}

// SectionSnapshot captures a deleted section plus its members for restore
// (profile-ops.js sectionSnapshot).
type SectionSnapshot struct {
	Section   Section  `json:"section"`
	Index     int      `json:"index"`
	MemberIDs []string `json:"memberIds"`
}

// DeleteSection removes one section, unassigning its members, and returns the
// snapshot RestoreSection consumes.
func (s *Service) DeleteSection(id string) (SectionSnapshot, error) {
	var snap SectionSnapshot
	err := s.mutate(func(tx *tx) error {
		sec, ok := s.sections[id]
		if !ok {
			return wrapSentinel(ErrNotFound, "section %s", id)
		}
		index := 0
		for i, secID := range s.sectionOrder {
			if secID == id {
				index = i
				break
			}
		}
		snap = SectionSnapshot{Section: *sec, Index: index}
		at := s.nowMs()
		for _, itemID := range s.itemOrder {
			item := s.items[itemID]
			if item == nil || item.SectionID != id {
				continue
			}
			snap.MemberIDs = append(snap.MemberIDs, item.ID)
			cp := cloneItem(item)
			cp.SectionID = ""
			cp.UpdatedAt = at
			cp.Revision++
			tx.putItem(cp)
		}
		tx.deleteSection(id)
		return nil
	})
	if err != nil {
		return SectionSnapshot{}, err
	}
	return snap, nil
}

// RestoreSection re-inserts a deleted section at its snapshot index and
// reassigns the members that still exist and are unassigned.
func (s *Service) RestoreSection(snap SectionSnapshot) error {
	return s.mutate(func(tx *tx) error {
		if _, exists := s.sections[snap.Section.ID]; exists {
			return fmt.Errorf("section already exists")
		}
		if err := s.sectionNameAvailable(snap.Section.Name, snap.Section.ID); err != nil {
			return err
		}
		tx.putSection(snap.Section)
		at := s.nowMs()
		for _, itemID := range snap.MemberIDs {
			item := s.items[itemID]
			if item == nil || item.SectionID != "" {
				continue
			}
			cp := cloneItem(item)
			cp.SectionID = snap.Section.ID
			cp.UpdatedAt = at
			cp.Revision++
			tx.putItem(cp)
		}
		return nil
	})
}

// VisibilityPatch is one item's visibility state (the catalog/items batch of
// the plugin, minus the wire CAS).
type VisibilityPatch struct {
	ID       string
	Hidden   bool
	Pinned   bool
	PinOrder float64
}

// SetVisibility applies hidden/pin/pinOrder in one transaction.
func (s *Service) SetVisibility(patches []VisibilityPatch) error {
	return s.mutate(func(tx *tx) error {
		at := s.nowMs()
		for _, patch := range patches {
			item := s.items[patch.ID]
			if item == nil {
				return wrapSentinel(ErrNotFound, "bot %s", patch.ID)
			}
			cp := cloneItem(item)
			cp.Hidden = patch.Hidden
			cp.Pinned = patch.Pinned
			cp.PinOrder = patch.PinOrder
			cp.UpdatedAt = at
			cp.Revision++
			tx.putItem(cp)
		}
		return nil
	})
}

// MarkRead confirms read markers exactly like bot/mark-read
// (pluginrpc/dshbot_read.go): items must end with LastSeenSeq >= throughSeq.
func (s *Service) MarkRead(marks []ReadMark) error {
	if len(marks) == 0 || len(marks) > 200 {
		return fmt.Errorf("invalid read markers")
	}
	for _, m := range marks {
		if strings.TrimSpace(m.ID) == "" || m.ThroughSeq < 0 {
			return fmt.Errorf("invalid read marker")
		}
	}
	return s.mutate(func(tx *tx) error {
		at := s.nowMs()
		for _, m := range marks {
			item := s.items[m.ID]
			if item == nil {
				return wrapSentinel(ErrNotFound, "bot %s", m.ID)
			}
			if item.LastSeenSeq >= m.ThroughSeq && item.ReadInitialized {
				continue
			}
			cp := cloneItem(item)
			cp.ReadInitialized = true
			if m.ThroughSeq > cp.LastSeenSeq {
				cp.LastSeenSeq = m.ThroughSeq
			}
			cp.UpdatedAt = at
			cp.Revision++
			tx.putItem(cp)
		}
		return nil
	})
}

// ReadMark is one mark-read entry (monotonic seq protocol).
type ReadMark struct {
	ID         string `json:"id"`
	ThroughSeq int    `json:"throughSeq"`
}

// ObtainTriggerToken returns the catalog webhook token, generating and
// persisting one on first use (control-plane.js:651-657).
func (s *Service) ObtainTriggerToken() (string, error) {
	if token := s.CatalogMeta().TriggerToken; token != "" {
		return token, nil
	}
	token := newID()
	err := s.mutate(func(tx *tx) error {
		meta := s.meta
		if meta.TriggerToken == "" {
			meta.TriggerToken = token
		}
		tx.putMeta(meta)
		return nil
	})
	if err != nil {
		return "", err
	}
	return s.CatalogMeta().TriggerToken, nil
}

// PutRoutine validates and stores one routine row. Phase 6a keeps routines as
// data only: no schedule normalization or execution (phase 6c). The invariant
// from index.js:220-222 holds: Watch is user-RPC data, never model-facing.
func (s *Service) PutRoutine(r Routine) error {
	return s.mutate(func(tx *tx) error {
		if strings.TrimSpace(r.ID) == "" {
			r.ID = newID()
		}
		if _, exists := s.routines[r.ID]; !exists && len(s.routines) >= MaxRoutines {
			return fmt.Errorf("routine limit reached")
		}
		if _, ok := s.items[r.BotID]; !ok {
			return wrapSentinel(ErrNotFound, "bot %s", r.BotID)
		}
		if len(r.ContextFrom) > 3 {
			return fmt.Errorf("routine context is limited to 3 sources")
		}
		if existing, ok := s.routines[r.ID]; ok && r.CreatedAt == 0 {
			r.CreatedAt = existing.CreatedAt
		}
		at := s.nowMs()
		if r.CreatedAt == 0 {
			r.CreatedAt = at
		}
		r.UpdatedAt = at
		tx.putRoutine(r)
		return nil
	})
}

// DeleteRoutine removes one routine row.
func (s *Service) DeleteRoutine(id string) error {
	return s.mutate(func(tx *tx) error {
		if _, ok := s.routines[id]; !ok {
			return wrapSentinel(ErrNotFound, "routine %s", id)
		}
		tx.deleteRoutine(id)
		return nil
	})
}

// PutTask stores one task row (data only; the A2A runtime is phase 6b).
func (s *Service) PutTask(t Task) error {
	return s.mutate(func(tx *tx) error {
		if strings.TrimSpace(t.ID) == "" {
			return fmt.Errorf("invalid task id")
		}
		tx.putTask(t)
		return nil
	})
}

// AppendAudit adds one audit entry to the bounded ring.
func (s *Service) AppendAudit(entry AuditEntry) error {
	return s.mutate(func(tx *tx) error {
		if entry.ID == "" {
			entry.ID = newID()
		}
		if entry.At == 0 {
			entry.At = s.nowMs()
		}
		tx.appendAudit(entry)
		return nil
	})
}

// CreateSectionWithID preserves the caller-chosen identity the contacts wire
// contract uses to correlate outcomes; the same uniqueness rules apply.
func (s *Service) CreateSectionWithID(id, name string) error {
	return s.mutate(func(tx *tx) error {
		trimmed, err := clampString(name, MaxName, "name", true)
		if err != nil {
			return err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return fmt.Errorf("section id must not be empty")
		}
		if err := s.sectionNameAvailable(trimmed, ""); err != nil {
			return err
		}
		if _, exists := s.sections[id]; exists {
			return fmt.Errorf("section identity already exists")
		}
		at := s.nowMs()
		tx.putSection(Section{ID: id, Name: trimmed, CreatedAt: at, UpdatedAt: at})
		return nil
	})
}
