package bots

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// roomruntime.go ports the journaled half of the room runtime: per-room turn
// epochs (group-chat-host.js), the single in-flight member turn
// (ask-participant.js inFlightByRoom), member runtime states
// (group-member-runtime.js runtimeStates), and the dispatch decision the
// bridge's llm/stream interception renders into stream chunks
// (catalog.js roomDispatchChunks). What the plugin kept in memory becomes
// durable here — crash recovery gains, semantics unchanged.

// MemberError is one journaled member failure.
type MemberError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// RoomMemberState is the durable member runtime row (runtimeStates in
// group-member-runtime.js — process-local in the plugin).
type RoomMemberState struct {
	BotID     string       `json:"botId"`
	Status    string       `json:"status"` // starting|pending|running|replied|passed|failed|timed-out|stopped|stale
	SessionID string       `json:"sessionId,omitempty"`
	ThreadID  string       `json:"threadId,omitempty"`
	LastError *MemberError `json:"lastError,omitempty"`
	UpdatedAt int64        `json:"updatedAt"`
}

// RoomInFlight is the single in-flight member turn per room
// (ask-participant.js inFlightByRoom). Crash recovery: a stale in-flight
// older than the member timeout is reclaimed by the reconcile.
type RoomInFlight struct {
	BotID           string `json:"botId"`
	ThreadID        string `json:"threadId"`
	MemberSessionID string `json:"memberSessionId"`
	Epoch           int    `json:"epoch"`
	StartedAt       int64  `json:"startedAt"`
}

// RoomRuntime is the journaled room runtime state (record type
// "roomRuntime").
type RoomRuntime struct {
	RoomID    string                      `json:"roomId"`
	Epoch     int                         `json:"epoch"`
	InFlight  *RoomInFlight               `json:"inFlight,omitempty"`
	Members   map[string]*RoomMemberState `json:"members,omitempty"`
	UpdatedAt int64                       `json:"updatedAt"`
}

func (r *RoomRuntime) clone() *RoomRuntime {
	if r == nil {
		return nil
	}
	out := *r
	if r.InFlight != nil {
		inf := *r.InFlight
		out.InFlight = &inf
	}
	out.Members = map[string]*RoomMemberState{}
	for key, state := range r.Members {
		cp := *state
		if state.LastError != nil {
			err := *state.LastError
			cp.LastError = &err
		}
		out.Members[key] = &cp
	}
	return &out
}

// roomRuntimeLocked reads (never nil) the runtime row for one room.
func (s *Service) roomRuntimeLocked(roomID string) *RoomRuntime {
	if rt, ok := s.roomRuntimes[roomID]; ok {
		return rt.clone()
	}
	return &RoomRuntime{RoomID: roomID, Members: map[string]*RoomMemberState{}}
}

// RoomRuntimeState is the read accessor for the seam runtime view.
func (s *Service) RoomRuntimeState(roomID string) *RoomRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.roomRuntimeLocked(roomID)
}

// RoomEpoch reads the current turn epoch (group-chat-host.js
// currentTurnEpoch — process-local in the plugin; journaling it only adds
// crash durability since a stale in-memory epoch can never match a
// re-dispatched turn anyway).
func (s *Service) RoomEpoch(roomID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.roomRuntimeLocked(roomID).Epoch
}

// SetMemberState journals one member runtime transition
// (group-member-runtime.js setState).
func (s *Service) SetMemberState(roomID, botID, status, sessionID, threadID string, lastErr *MemberError) error {
	return s.mutate(func(tx *tx) error {
		rt := s.roomRuntimeLocked(roomID)
		member := rt.Members[botID]
		if member == nil {
			member = &RoomMemberState{BotID: botID}
			rt.Members[botID] = member
		}
		member.Status = status
		if sessionID != "" {
			member.SessionID = sessionID
		}
		if threadID != "" {
			member.ThreadID = threadID
		} else if status != "pending" {
			member.ThreadID = ""
		}
		member.LastError = lastErr
		member.UpdatedAt = s.nowMs()
		rt.UpdatedAt = s.nowMs()
		tx.putRoomRuntime(*rt)
		return nil
	})
}

// BeginInFlight claims the room's single-flight slot for one member turn.
// epoch is the dispatch epoch; an in-flight belonging to a stale epoch or
// aged past the member timeout is reclaimed, matching the plugin's
// overwrite-on-new-dispatch semantics with added crash durability.
func (s *Service) BeginInFlight(roomID string, flight RoomInFlight) error {
	return s.mutate(func(tx *tx) error {
		rt := s.roomRuntimeLocked(roomID)
		if rt.InFlight != nil && rt.InFlight.Epoch == flight.Epoch {
			age := s.nowMs() - rt.InFlight.StartedAt
			if age < MemberTurnTimeoutMs {
				return fmt.Errorf("room %s already has an in-flight member turn for %s", roomID, rt.InFlight.BotID)
			}
		}
		cp := flight
		if cp.StartedAt == 0 {
			cp.StartedAt = s.nowMs()
		}
		rt.InFlight = &cp
		rt.UpdatedAt = s.nowMs()
		tx.putRoomRuntime(*rt)
		return nil
	})
}

// EndInFlight releases the single-flight slot when it still belongs to this
// member turn (ask-participant.js finally block).
func (s *Service) EndInFlight(roomID, botID string, epoch int) error {
	return s.mutate(func(tx *tx) error {
		rt := s.roomRuntimeLocked(roomID)
		if rt.InFlight != nil && rt.InFlight.BotID == botID && rt.InFlight.Epoch == epoch {
			rt.InFlight = nil
			rt.UpdatedAt = s.nowMs()
			tx.putRoomRuntime(*rt)
		}
		return nil
	})
}

// ReconcileRoomRuntimes is the startup recovery pass: in-flight rows are
// process-bound (the bridge executor died with the app), so any in-flight
// becomes a failed member state, mirroring what the plugin's fresh in-memory
// maps mean at boot — a stranded turn is never resumed as if it were live.
func (s *Service) ReconcileRoomRuntimes() error {
	s.mu.Lock()
	roomIDs := []string{}
	for id, rt := range s.roomRuntimes {
		if rt.InFlight != nil {
			roomIDs = append(roomIDs, id)
		}
	}
	s.mu.Unlock()
	for _, roomID := range roomIDs {
		err := s.mutate(func(tx *tx) error {
			rt := s.roomRuntimeLocked(roomID)
			if rt.InFlight == nil {
				return nil
			}
			botID := rt.InFlight.BotID
			member := rt.Members[botID]
			if member == nil {
				member = &RoomMemberState{BotID: botID}
				rt.Members[botID] = member
			}
			if member.Status == "running" || member.Status == "starting" || member.Status == "pending" {
				member.Status = "failed"
				member.LastError = &MemberError{Code: "MEMBER_TURN_INTERRUPTED", Message: "Group member turn was interrupted by an application restart."}
				member.UpdatedAt = s.nowMs()
			}
			rt.InFlight = nil
			rt.UpdatedAt = s.nowMs()
			tx.putRoomRuntime(*rt)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// --- dispatch decision ------------------------------------------------------

// RoomDispatchRequest is the bridge's llm/stream interception input.
type RoomDispatchRequest struct {
	SessionID string           `json:"sessionId"`
	Events    []map[string]any `json:"events"`
}

// RoomDispatchReply is the decision the bridge renders into stream chunks.
// kind "dispatch" carries the ask_participant arguments verbatim; kind
// "stop" renders emptyStopChunks; kind "pass" means the interception does
// not apply (not a room conversation request — bridge calls next()).
type RoomDispatchReply struct {
	Kind        string         `json:"kind"` // dispatch | stop | pass
	BotID       string         `json:"botId,omitempty"`
	Instruction string         `json:"instruction,omitempty"`
	ThreadID    string         `json:"threadId,omitempty"`
	Protocol    *GroupProtocol `json:"groupProtocol,omitempty"`
	Epoch       int            `json:"epoch"`
	RoomID      string         `json:"roomId,omitempty"`
}

// RoomDispatch computes the deterministic next-speaker decision for one
// room conversation request (catalog.js roomDispatchChunks + the epoch bump
// rule at lib/index.js:509-548). Holds reconciliation is folded in: user
// hold directives in the forwarded events update the journaled checkpoint.
func (s *Service) RoomDispatch(sessionID string, events []map[string]any) (RoomDispatchReply, error) {
	s.mu.Lock()
	var room *Item
	for _, id := range s.itemOrder {
		item := s.items[id]
		if item.Kind == "room" && item.SessionID == sessionID {
			room = item
			break
		}
	}
	if room == nil {
		s.mu.Unlock()
		return RoomDispatchReply{Kind: "pass"}, nil
	}
	roomCopy := *room
	items := make([]Item, 0, len(s.itemOrder))
	for _, id := range s.itemOrder {
		items = append(items, *s.items[id])
	}
	s.mu.Unlock()

	typed := make([]roomEvent, len(events))
	for i, event := range events {
		typed[i] = roomEvent(event)
	}

	threadID := ActiveRoomThreadID(typed)
	if threadID == "" {
		return RoomDispatchReply{Kind: "stop", RoomID: roomCopy.ID}, nil
	}

	// Epoch bump (lib/index.js:520-523): a fresh thread — no member attempts
	// yet — starts a new epoch so older turns stop matching isCurrent().
	epoch := s.RoomEpoch(roomCopy.ID)
	if len(MemberTurnAttempts(typed, threadID)) == 0 {
		epoch = epoch + 1
		if err := s.mutate(func(tx *tx) error {
			rt := s.roomRuntimeLocked(roomCopy.ID)
			rt.Epoch = epoch
			rt.UpdatedAt = s.nowMs()
			tx.putRoomRuntime(*rt)
			return nil
		}); err != nil {
			return RoomDispatchReply{}, err
		}
	}

	// Hold reconciliation (group-room-state.js reconcileGroupRoomHolds):
	// reduce user directives into the journaled checkpoint so later
	// dispatches read it instead of re-deriving the whole log.
	if err := s.ReconcileRoomHolds(roomCopy.ID, typed); err != nil {
		return RoomDispatchReply{}, err
	}
	if fresh, ok := s.Item(roomCopy.ID); ok {
		roomCopy = fresh
	}

	maxSpeaks, maxRounds := ResolveGroupProtocolLimits(roomCopy.MaxSpeaks, roomCopy.MaxRounds)
	dispatch := NextRoomDispatch(items, roomCopy, typed, maxSpeaks, maxRounds, threadID)
	if dispatch == nil {
		return RoomDispatchReply{Kind: "stop", RoomID: roomCopy.ID, Epoch: epoch, ThreadID: threadID}, nil
	}
	instruction := RoomTurnPromptForSpeaker(items, roomCopy, typed, dispatch.BotID, threadID)
	return RoomDispatchReply{
		Kind:        "dispatch",
		BotID:       dispatch.BotID,
		Instruction: instruction,
		ThreadID:    threadID,
		Protocol:    dispatch.Protocol,
		Epoch:       epoch,
		RoomID:      roomCopy.ID,
	}, nil
}

// ReconcileRoomHolds reduces hold directives from room events into the
// room's journaled hold checkpoint (group-room-state.js). The checkpoint's
// processedEventIds cursor makes re-processing idempotent.
func (s *Service) ReconcileRoomHolds(roomID string, events []roomEvent) error {
	s.mu.Lock()
	item, ok := s.items[roomID]
	if !ok || item.Kind != "room" {
		s.mu.Unlock()
		return nil
	}
	room := *item
	items := make([]Item, 0, len(s.itemOrder))
	for _, id := range s.itemOrder {
		items = append(items, *s.items[id])
	}
	s.mu.Unlock()

	checkpoint := room.HoldCheckpoint
	processed := map[string]bool{}
	for _, id := range checkpoint.ProcessedEventIDs {
		processed[id] = true
	}
	holds := map[string]GroupHoldStamp{}
	for key, stamp := range checkpoint.Holds {
		holds[key] = stamp
	}
	members := stableMemberRefs(items, RoomMembersFromCatalog(items, room))
	projection := projectRoomEventThreads(events)
	changed := false
	maxSeq := checkpoint.ProcessedThroughSeq
	newIDs := []string{}
	for index, event := range projection.list {
		if !isRoomHoldInput(event) {
			continue
		}
		eventID := roomEventIdentity(event, index)
		if processed[eventID] {
			continue
		}
		processed[eventID] = true
		newIDs = append(newIDs, eventID)
		if seq, ok := eventSeq(event); ok && int(seq) > maxSeq {
			maxSeq = int(seq)
		}
		text := roomEventText(eventData(event)["content"])
		if text == "" {
			continue
		}
		parsed := ParseGroupMentions(text, members)
		at := eventTime(event)
		if at == 0 {
			at = int64(index)
		}
		holds = ApplyGroupHoldDirective(holds, parsed, text, GroupHoldStamp{
			At:          at,
			ByMessageID: eventID,
			Thread:      projection.threadByIndex[index],
		}, room.MemberBotIDs)
		changed = true
	}
	if len(newIDs) == 0 && !changed {
		return nil
	}
	allIDs := append(append([]string(nil), checkpoint.ProcessedEventIDs...), newIDs...)
	if len(allIDs) > 256 {
		allIDs = allIDs[len(allIDs)-256:]
	}
	return s.mutate(func(tx *tx) error {
		current, ok := s.items[roomID]
		if !ok {
			return nil
		}
		cp := *current
		cp.HoldCheckpoint = GroupHoldCheckpoint{
			Version:             1,
			Holds:               holds,
			ProcessedEventIDs:   allIDs,
			ProcessedThroughSeq: maxSeq,
		}
		cp.Holds = holds
		cp.UpdatedAt = s.nowMs()
		tx.putItem(cp)
		return nil
	})
}

func roomEventIdentity(event roomEvent, index int) string {
	if seq, ok := eventSeq(event); ok {
		return "seq:" + fmt.Sprint(int64(seq))
	}
	data := eventData(event)
	if id, ok := data["id"].(string); ok && id != "" {
		return "id:" + id
	}
	return fmt.Sprintf("index:%d", index)
}

// --- member turn preparation ------------------------------------------------

// RoomMemberTurnPrepare is Go's answer to the bridge's ask_participant
// execution: target resolution, instruction/prompt composition, identity and
// the epoch — everything except the Host-facing execution itself.
type RoomMemberTurnPrepare struct {
	OK              bool           `json:"ok"`
	Error           string         `json:"error,omitempty"`
	BotID           string         `json:"botId,omitempty"`
	Name            string         `json:"name,omitempty"`
	StableName      string         `json:"stableName,omitempty"`
	RoomID          string         `json:"roomId,omitempty"`
	ThreadID        string         `json:"threadId,omitempty"`
	Epoch           int            `json:"epoch"`
	MemberSessionID string         `json:"memberSessionId,omitempty"`
	Prompt          string         `json:"prompt,omitempty"`
	SystemPrompt    string         `json:"systemPrompt,omitempty"`
	Cwd             string         `json:"cwd,omitempty"`
	WorkspaceID     string         `json:"workspaceId,omitempty"`
	Model           Model          `json:"model,omitempty"`
	Protocol        *GroupProtocol `json:"groupProtocol,omitempty"`
	DeniedTools     []string       `json:"deniedTools,omitempty"`
	TimeoutMs       int            `json:"timeoutMs"`
}

// GroupMemberSessionID derives the deterministic member session identity
// (group-member-runtime.js groupMemberSessionId — v3 prefix).
func GroupMemberSessionID(roomSessionID, botID string) string {
	raw, _ := json.Marshal([]string{roomSessionID, botID})
	return GroupMemberSessionPfx + base64.RawURLEncoding.EncodeToString(raw)
}

// GroupMemberSessionIdentity decodes the ownership pair
// (group-member-runtime.js decodeMemberIdentity): a fresh runtime recovers
// ownership without a process registry.
func GroupMemberSessionIdentity(sessionID string) (roomSessionID, botID string, ok bool) {
	if !strings.HasPrefix(sessionID, GroupMemberSessionPfx) {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(sessionID, GroupMemberSessionPfx))
	if err != nil {
		return "", "", false
	}
	var pair []string
	if err := json.Unmarshal(raw, &pair); err != nil || len(pair) != 2 {
		return "", "", false
	}
	if strings.TrimSpace(pair[0]) == "" || strings.TrimSpace(pair[1]) == "" {
		return "", "", false
	}
	return pair[0], pair[1], true
}

// IsGroupMemberSession reports the v3/legacy session prefix membership.
func IsGroupMemberSession(sessionID string) bool {
	return strings.HasPrefix(sessionID, GroupMemberSessionPfx) ||
		strings.HasPrefix(sessionID, legacyGroupMemberSsnPfx)
}

// PrepareMemberTurn validates the ask_participant call and composes the
// member turn inputs. memberCwd is the bot's canonical home-session cwd —
// Host state only the caller can inspect (group-member-runtime.js
// resolveGroupMemberCwd); Go validates it is present, never invents it.
func (s *Service) PrepareMemberTurn(roomSessionID, requestedBotID, instruction, threadID string, protocol *GroupProtocol, memberCwd string, events []map[string]any) RoomMemberTurnPrepare {
	s.mu.Lock()
	var room *Item
	for _, id := range s.itemOrder {
		item := s.items[id]
		if item.Kind == "room" && item.SessionID == roomSessionID {
			room = item
			break
		}
	}
	if room == nil {
		s.mu.Unlock()
		return RoomMemberTurnPrepare{Error: "ask_participant is only available in a room session"}
	}
	roomCopy := *room
	var bot *Item
	for _, memberID := range roomCopy.MemberBotIDs {
		candidate, ok := s.items[memberID]
		if !ok {
			continue
		}
		if memberID == requestedBotID || candidate.Name == requestedBotID {
			cp := *candidate
			bot = &cp
			break
		}
	}
	if bot == nil {
		s.mu.Unlock()
		return RoomMemberTurnPrepare{Error: fmt.Sprintf("%s is not a member of this room", requestedBotID)}
	}
	botCopy := *bot
	items := make([]Item, 0, len(s.itemOrder))
	for _, id := range s.itemOrder {
		items = append(items, *s.items[id])
	}
	s.mu.Unlock()

	cwd := strings.TrimSpace(memberCwd)

	members := RoomMembersFromCatalog(items, roomCopy)
	var memberRef *GroupMemberRef
	peers := []GroupMemberRef{}
	for i := range members {
		if members[i].ID == botCopy.ID {
			cp := members[i]
			memberRef = &cp
		} else {
			peers = append(peers, members[i])
		}
	}
	if memberRef == nil {
		return RoomMemberTurnPrepare{Error: fmt.Sprintf("%s is not a member of this room", requestedBotID)}
	}

	epoch := s.RoomEpoch(roomCopy.ID)
	memberSessionID := GroupMemberSessionID(roomSessionID, botCopy.ID)
	systemPrompt := BuildGroupMemberSystemPrompt(*memberRef, roomCopy.Name, roomCopy.Description, peers, false)
	// threadId fallback (ask-participant.js:513): the active thread of the
	// room transcript; instruction fallback composes the shared-history turn
	// prompt when the caller leaves it empty.
	if threadID == "" && len(events) > 0 {
		typed := make([]roomEvent, len(events))
		for i, event := range events {
			typed[i] = roomEvent(event)
		}
		threadID = ActiveRoomThreadID(typed)
		if strings.TrimSpace(instruction) == "" && threadID != "" {
			instruction = RoomTurnPromptForSpeaker(items, roomCopy, typed, botCopy.ID, threadID)
		}
	}
	if threadID == "" {
		return RoomMemberTurnPrepare{Error: "ask_participant requires a room thread"}
	}
	return RoomMemberTurnPrepare{
		OK:              true,
		BotID:           botCopy.ID,
		Name:            DirectoryBotLabel(&botCopy),
		StableName:      StableBotName(&botCopy),
		RoomID:          roomCopy.ID,
		ThreadID:        threadID,
		Epoch:           epoch,
		MemberSessionID: memberSessionID,
		Prompt:          instruction,
		SystemPrompt:    systemPrompt,
		Cwd:             cwd,
		WorkspaceID:     botCopy.WorkspaceID,
		Model:           botCopy.Model,
		Protocol:        protocol,
		DeniedTools:     append([]string(nil), GroupMemberDeniedTools...),
		TimeoutMs:       MemberTurnTimeoutMs,
	}
}

// MemberTurnSettle is the bridge's completion report: status classification
// plus the deliveries, journaled into the member state row.
type MemberTurnSettle struct {
	RoomID          string       `json:"roomId"`
	RoomSessionID   string       `json:"roomSessionId"`
	BotID           string       `json:"botId"`
	ThreadID        string       `json:"threadId"`
	MemberSessionID string       `json:"memberSessionId"`
	Epoch           int          `json:"epoch"`
	Status          string       `json:"status"` // replied|passed|failed|timed-out|stopped|stale
	Error           *MemberError `json:"error,omitempty"`
}

// SettleMemberTurn journals the completion and releases the in-flight slot.
func (s *Service) SettleMemberTurn(settle MemberTurnSettle) error {
	status := settle.Status
	if status == "" {
		status = "failed"
	}
	var lastErr *MemberError
	if settle.Error != nil {
		cp := *settle.Error
		lastErr = &cp
	}
	roomID := settle.RoomID
	if roomID == "" {
		s.mu.Lock()
		for _, id := range s.itemOrder {
			item := s.items[id]
			if item.Kind == "room" && item.SessionID == settle.RoomSessionID {
				roomID = item.ID
				break
			}
		}
		s.mu.Unlock()
	}
	if roomID == "" {
		return fmt.Errorf("room not found for session %s", settle.RoomSessionID)
	}
	if err := s.SetMemberState(roomID, settle.BotID, status, settle.MemberSessionID, settle.ThreadID, lastErr); err != nil {
		return err
	}
	return s.EndInFlight(roomID, settle.BotID, settle.Epoch)
}
