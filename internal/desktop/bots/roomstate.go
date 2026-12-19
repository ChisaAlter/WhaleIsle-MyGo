package bots

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// roomstate.go ports the event-sourced room state derivation (catalog.js):
// thread projection, member turn attempts, visible counting, round state and
// the dispatch decision the llm/stream interception emits. Input is the raw
// Harness event log the bridge forwards; every function is pure.
//
// Late-result carriers (group-late-results.js) are intentionally not
// projected in this port: nothing writes them yet — see the deferred-items
// note in the phase report. The projection shape leaves the seam in place.

type roomEvent = map[string]any

func eventType(event roomEvent) string {
	text, _ := event["type"].(string)
	return text
}

func eventData(event roomEvent) map[string]any {
	data, _ := event["data"].(map[string]any)
	return data
}

func eventSeq(event roomEvent) (float64, bool) {
	seq, ok := event["seq"].(float64)
	return seq, ok
}

func eventTime(event roomEvent) int64 {
	switch value := event["time"].(type) {
	case float64:
		return int64(value)
	case int64:
		return value
	case json.Number:
		parsed, _ := value.Int64()
		return parsed
	}
	return 0
}

func eventSource(event roomEvent) map[string]any {
	data := eventData(event)
	source, _ := data["source"].(map[string]any)
	return source
}

// isRoomInput: admitted room input is a user message or a dshbot relay post.
func isRoomInput(event roomEvent) bool {
	if eventType(event) != "user/message" {
		return false
	}
	source := eventSource(event)
	kind, _ := source["kind"].(string)
	if kind == "user" {
		return true
	}
	plugin, _ := source["plugin"].(string)
	form, _ := source["form"].(string)
	return kind == "plugin" && plugin == "dshbot" && form == "relay"
}

// isRoomHoldInput: holds are changed by admitted user text only (no relay).
func isRoomHoldInput(event roomEvent) bool {
	if eventType(event) != "user/message" {
		return false
	}
	source := eventSource(event)
	if source == nil {
		return true
	}
	kind, _ := source["kind"].(string)
	return kind == "user"
}

func contentBlocksText(content any) string {
	blocks, ok := content.([]any)
	if !ok {
		return ""
	}
	parts := []string{}
	for _, block := range blocks {
		object, _ := block.(map[string]any)
		if object == nil {
			continue
		}
		blockType, _ := object["type"].(string)
		if blockType == "text" {
			if text, ok := object["text"].(string); ok {
				parts = append(parts, text)
			}
			continue
		}
		if blockType == "tool-result" {
			if nested := contentBlocksText(object["content"]); nested != "" {
				parts = append(parts, nested)
			}
		}
	}
	return strings.Join(parts, "")
}

func roomEventText(content any) string {
	return contentBlocksText(content)
}

func hasErrorContent(content any) bool {
	blocks, ok := content.([]any)
	if !ok {
		return false
	}
	for _, block := range blocks {
		object, _ := block.(map[string]any)
		if object == nil {
			continue
		}
		if isErr, _ := object["isError"].(bool); isErr {
			return true
		}
		if object["type"] == "tool-result" {
			if isErr, _ := object["isError"].(bool); isErr {
				return true
			}
		}
	}
	return false
}

func contentTextsList(content any) []string {
	blocks, ok := content.([]any)
	if !ok {
		if text, ok := content.(string); ok && text != "" {
			return []string{text}
		}
		return nil
	}
	out := []string{}
	for _, block := range blocks {
		object, _ := block.(map[string]any)
		if object == nil {
			continue
		}
		if object["type"] == "text" {
			if text, ok := object["text"].(string); ok {
				out = append(out, text)
			}
			continue
		}
		if object["type"] == "tool-result" {
			if nested := contentBlocksText(object["content"]); nested != "" {
				out = append(out, nested)
			}
		}
	}
	return out
}

// declaredGroupThreadIdForUserEvent reads the reply envelope and declared
// thread fields of a user event.
func declaredGroupThreadIDForUserEvent(event roomEvent) string {
	data := eventData(event)
	text := roomEventText(data["content"])
	if replyThread, _ := ParseGroupThreadReply(text); replyThread != "" {
		return replyThread
	}
	for _, holder := range []map[string]any{event, data} {
		for _, key := range []string{"threadId", "thread", "groupThreadId", "owningThreadId"} {
			if value, ok := holder[key].(string); ok && IsValidGroupThreadID(value) {
				return value
			}
		}
	}
	return ""
}

// GroupThreadIDForUserEvent is the standalone identity rule: declared id or
// seq-derived fallback.
func GroupThreadIDForUserEvent(event roomEvent, index int) string {
	if declared := declaredGroupThreadIDForUserEvent(event); declared != "" {
		return declared
	}
	if seq, ok := eventSeq(event); ok && seq >= 0 && seq == float64(int64(seq)) {
		return "t" + strconv.FormatInt(int64(seq), 10)
	}
	if index < 0 {
		index = 0
	}
	return fmt.Sprintf("legacy-%d", index)
}

func askParticipantArguments(event roomEvent) map[string]any {
	data := eventData(event)
	raw := data["arguments"]
	if object, ok := raw.(map[string]any); ok {
		return object
	}
	if text, ok := raw.(string); ok {
		parsed := map[string]any{}
		if err := json.Unmarshal([]byte(text), &parsed); err == nil {
			return parsed
		}
	}
	return map[string]any{}
}

func askParticipantBotID(event roomEvent) string {
	id, _ := askParticipantArguments(event)["botId"].(string)
	return id
}

func askParticipantThreadID(event roomEvent, fallback string) string {
	args := askParticipantArguments(event)
	data := eventData(event)
	for _, value := range []any{
		args["threadId"], args["thread"], args["groupThreadId"], args["owningThreadId"],
		data["threadId"], data["thread"], data["groupThreadId"], data["owningThreadId"],
		event["threadId"], event["thread"],
	} {
		if text, ok := value.(string); ok && IsValidGroupThreadID(text) {
			return text
		}
	}
	return fallback
}

func toolCallIDFromCall(event roomEvent) string {
	data := eventData(event)
	for _, key := range []string{"callId", "toolCallId", "id"} {
		if value, ok := data[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func toolCallIDFromResult(event roomEvent) string {
	data := eventData(event)
	message, _ := data["message"].(map[string]any)
	source, _ := message["source"].(map[string]any)
	for _, holder := range []map[string]any{source, message, data} {
		if holder == nil {
			continue
		}
		for _, key := range []string{"callId", "toolCallId"} {
			if value, ok := holder[key].(string); ok && value != "" {
				return value
			}
		}
	}
	return ""
}

func classifyEventOutcome(event roomEvent) string {
	return ClassifyGroupTurnOutcome(event)
}

// roomProjection mirrors projectRoomEventThreads: read-only thread
// assignment over the raw log without mutating it.
type roomProjection struct {
	list          []roomEvent
	threadByIndex map[int]string
	callThreads   map[string]string
}

func projectRoomEventThreads(events []roomEvent) roomProjection {
	list := events
	declaredCallThreads := map[string]string{}
	for _, event := range list {
		if eventType(event) != "tool/call" || eventData(event)["name"] != "ask_participant" {
			continue
		}
		callID := toolCallIDFromCall(event)
		threadID := askParticipantThreadID(event, "")
		if callID != "" && threadID != "" {
			declaredCallThreads[callID] = threadID
		}
	}

	type timelineEntry struct {
		message GroupMessage
		index   int
	}
	timeline := []timelineEntry{}
	timelineIndexes := []int{}
	for index, event := range list {
		if isRoomInput(event) {
			thread := declaredGroupThreadIDForUserEvent(event)
			timeline = append(timeline, timelineEntry{
				message: GroupMessage{
					At:          eventTime(event),
					SpeakerKind: "user",
					Content:     roomEventText(eventData(event)["content"]),
					Thread:      thread,
				},
				index: index,
			})
			timelineIndexes = append(timelineIndexes, index)
			continue
		}
		if eventType(event) != "tool/result" || classifyEventOutcome(event) != TurnReplied {
			continue
		}
		callID := toolCallIDFromResult(event)
		if callID == "" {
			continue
		}
		data := eventData(event)
		message, _ := data["message"].(map[string]any)
		content := data["content"]
		if message != nil {
			content = message["content"]
		}
		text := MemberVisibleText(contentBlocksText(content))
		if text == "" {
			continue
		}
		thread := GroupResultThreadID(event)
		if thread == "" {
			thread = declaredCallThreads[callID]
		}
		timeline = append(timeline, timelineEntry{
			message: GroupMessage{
				At:          eventTime(event),
				SpeakerKind: "member",
				Content:     text,
				Thread:      thread,
			},
			index: index,
		})
		timelineIndexes = append(timelineIndexes, index)
	}

	rawLog := make([]GroupMessage, len(timeline))
	for i, entry := range timeline {
		rawLog[i] = entry.message
	}
	assigned := AssignLegacyThreads(rawLog)
	threadByIndex := map[int]string{}
	for i := range assigned {
		threadByIndex[timelineIndexes[i]] = GroupThreadOf(assigned[i])
	}

	callThreads := map[string]string{}
	currentThread := ""
	for index, event := range list {
		if isRoomInput(event) {
			currentThread = threadByIndex[index]
			continue
		}
		if eventType(event) == "tool/call" && eventData(event)["name"] == "ask_participant" {
			callID := toolCallIDFromCall(event)
			thread := askParticipantThreadID(event, "")
			if thread == "" {
				thread = currentThread
			}
			if callID != "" && thread != "" {
				callThreads[callID] = thread
			}
			if thread != "" {
				threadByIndex[index] = thread
			}
			continue
		}
		if eventType(event) != "tool/result" {
			continue
		}
		callID := toolCallIDFromResult(event)
		thread := GroupResultThreadID(event)
		if thread == "" {
			thread = callThreads[callID]
		}
		if thread == "" {
			thread = threadByIndex[index]
		}
		if thread != "" {
			threadByIndex[index] = thread
		}
	}

	return roomProjection{list: list, threadByIndex: threadByIndex, callThreads: callThreads}
}

// ActiveRoomThreadID is the latest room thread addressed by an admitted user
// message.
func ActiveRoomThreadID(events []roomEvent) string {
	projection := projectRoomEventThreads(events)
	for index := len(projection.list) - 1; index >= 0; index-- {
		if !isRoomInput(projection.list[index]) {
			continue
		}
		return projection.threadByIndex[index]
	}
	return ""
}

func lastUserMessageIndex(events []roomEvent, threadID string, projection roomProjection) int {
	for i := len(projection.list) - 1; i >= 0; i-- {
		event := projection.list[i]
		if !isRoomInput(event) {
			continue
		}
		if projection.threadByIndex[i] != threadID {
			continue
		}
		if roomEventText(eventData(event)["content"]) != "" {
			return i
		}
	}
	return -1
}

// LatestRoomInputIdentity is the stable identity of the latest admitted room
// input in one projected thread.
func LatestRoomInputIdentity(events []roomEvent, threadID string) string {
	projection := projectRoomEventThreads(events)
	index := lastUserMessageIndex(events, threadID, projection)
	if index < 0 {
		return ""
	}
	event := projection.list[index]
	if seq, ok := eventSeq(event); ok {
		return "seq:" + strconv.FormatInt(int64(seq), 10)
	}
	data := eventData(event)
	if id, ok := data["id"]; ok {
		return "id:" + fmt.Sprint(id)
	}
	return fmt.Sprintf("index:%d", index)
}

// TurnAttempt is one ask_participant attempt after the latest user message.
type TurnAttempt struct {
	BotID                string   `json:"botId"`
	CallID               string   `json:"callId"`
	ThreadID             string   `json:"threadId"`
	Text                 string   `json:"text"`
	Completed            bool     `json:"completed"`
	Failed               bool     `json:"failed"`
	Status               string   `json:"status"`
	VisibleCount         int      `json:"visibleCount"`
	Late                 bool     `json:"late"`
	DispatchPhase        string   `json:"dispatchPhase"` // normal | continuation
	DispatchRound        int      `json:"dispatchRound"`
	HasDispatchRound     bool     `json:"hasDispatchRound"`
	ContinuationDecision int      `json:"continuationDecision"`
	HasContinuation      bool     `json:"hasContinuationDecision"`
	ContinuationTargets  []string `json:"continuationTargets"`
	DispatchResponders   []string `json:"dispatchResponders"`
	MemberSessionID      string   `json:"memberSessionId,omitempty"`
	StartIndex           int      `json:"startIndex"`
	EndIndex             int      `json:"endIndex"`
	HasEndIndex          bool     `json:"hasEndIndex"`
}

func numberField(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), typed == float64(int(typed))
	case int:
		return typed, true
	case json.Number:
		parsed, err := strconv.Atoi(string(typed))
		return parsed, err == nil
	}
	return 0, false
}

func stringsList(value any) []string {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, entry := range list {
		if text, ok := entry.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// MemberTurnAttempts ports memberTurnAttempts: attempts after the latest
// user message in the thread; a dangling call neither consumes the cap nor
// advances the queue.
func MemberTurnAttempts(events []roomEvent, threadID string) []TurnAttempt {
	projection := projectRoomEventThreads(events)
	start := lastUserMessageIndex(events, threadID, projection)
	if start < 0 {
		return nil
	}
	turnByCall := map[string]*TurnAttempt{}
	turns := []*TurnAttempt{}
	for i := start + 1; i < len(projection.list); i++ {
		event := projection.list[i]
		if isRoomInput(event) {
			continue
		}
		if eventType(event) == "tool/call" && eventData(event)["name"] == "ask_participant" {
			botID := askParticipantBotID(event)
			callID := toolCallIDFromCall(event)
			callThread := projection.threadByIndex[i]
			if callThread == "" {
				callThread = askParticipantThreadID(event, "")
			}
			if callThread != threadID {
				continue
			}
			if botID == "" || callID == "" {
				continue
			}
			if _, exists := turnByCall[callID]; exists {
				continue
			}
			args := askParticipantArguments(event)
			turn := &TurnAttempt{
				BotID:      botID,
				CallID:     callID,
				ThreadID:   callThread,
				Status:     TurnWorking,
				StartIndex: i,
			}
			if protocol, ok := args["groupProtocol"].(map[string]any); ok {
				phase, _ := protocol["phase"].(string)
				if phase == "continuation" {
					turn.DispatchPhase = "continuation"
				} else {
					turn.DispatchPhase = "normal"
				}
				if round, ok := numberField(protocol["round"]); ok {
					turn.DispatchRound = round
					turn.HasDispatchRound = true
				}
				if continuation, ok := numberField(protocol["continuation"]); ok {
					turn.ContinuationDecision = continuation
					turn.HasContinuation = true
				}
				turn.ContinuationTargets = stringsList(protocol["targets"])
				turn.DispatchResponders = stringsList(protocol["responders"])
			} else {
				turn.DispatchPhase = "normal"
			}
			turnByCall[callID] = turn
			turns = append(turns, turn)
			continue
		}
		if eventType(event) != "tool/result" {
			continue
		}
		callID := toolCallIDFromResult(event)
		turn, exists := turnByCall[callID]
		if !exists || turn.Completed {
			continue
		}
		resultThread := projection.threadByIndex[i]
		if resultThread == "" {
			resultThread = GroupResultThreadID(event)
		}
		if resultThread != "" && resultThread != turn.ThreadID {
			continue
		}
		data := eventData(event)
		message, _ := data["message"].(map[string]any)
		content := data["content"]
		if message != nil {
			content = message["content"]
		}
		turn.Text = contentBlocksText(content)
		outcome := classifyEventOutcome(event)
		visibleTexts := 0
		if outcome == TurnReplied {
			for _, raw := range contentTextsList(content) {
				if MemberVisibleText(raw) != "" {
					visibleTexts++
				}
			}
		}
		_, hasError := data["error"]
		turn.Failed = outcome == TurnFailed || hasError || hasErrorContent(content)
		turn.Completed = outcome != TurnQueued && outcome != TurnWorking
		turn.Status = outcome
		turn.VisibleCount = visibleTexts
		turn.EndIndex = i
		turn.HasEndIndex = true
		if late, _ := data["late"].(bool); late {
			turn.Late = true
		}
		if message != nil {
			if late, _ := message["late"].(bool); late {
				turn.Late = true
			}
		}
	}
	out := make([]TurnAttempt, len(turns))
	for i, turn := range turns {
		out[i] = *turn
	}
	return out
}

// EventsToGroupHistory ports eventsToGroupHistory: Grok-shaped visible
// history with per-delivery member entries.
func EventsToGroupHistory(events []roomEvent, items []Item) []GroupMessage {
	messages := []GroupMessage{}
	type callAuthor struct {
		id        string
		name      string
		thread    string
		callIndex int
	}
	namesByCall := map[string]callAuthor{}
	projection := projectRoomEventThreads(events)
	for eventIndex, event := range projection.list {
		if isRoomInput(event) {
			currentThread := projection.threadByIndex[eventIndex]
			text := roomEventText(eventData(event)["content"])
			if text == "" {
				continue
			}
			id := fmt.Sprintf("e%d", eventIndex)
			if seq, ok := eventSeq(event); ok {
				id = "e" + strconv.FormatInt(int64(seq), 10)
			}
			messages = append(messages, GroupMessage{
				ID:          id,
				EventIndex:  eventIndex,
				At:          eventTime(event),
				Thread:      currentThread,
				SpeakerKind: "user",
				Content:     text,
				State:       TurnQueued,
			})
			continue
		}
		if eventType(event) == "tool/call" && eventData(event)["name"] == "ask_participant" {
			botID := askParticipantBotID(event)
			callID := toolCallIDFromCall(event)
			thread := projection.threadByIndex[eventIndex]
			if thread == "" {
				thread = askParticipantThreadID(event, "")
			}
			namesByCall[callID] = callAuthor{
				id:        botID,
				name:      MemberDisplayName(items, botID),
				thread:    thread,
				callIndex: eventIndex,
			}
			continue
		}
		if eventType(event) != "tool/result" {
			continue
		}
		callID := toolCallIDFromResult(event)
		author, exists := namesByCall[callID]
		if !exists || author.id == "" {
			continue
		}
		resultThread := projection.threadByIndex[eventIndex]
		if resultThread == "" {
			resultThread = GroupResultThreadID(event)
		}
		if resultThread != "" && resultThread != author.thread {
			continue
		}
		if classifyEventOutcome(event) != TurnReplied {
			continue
		}
		data := eventData(event)
		message, _ := data["message"].(map[string]any)
		content := data["content"]
		if message != nil {
			content = message["content"]
		}
		deliveryIndex := 0
		for _, raw := range contentTextsList(content) {
			text := MemberVisibleText(raw)
			if text == "" {
				continue
			}
			id := fmt.Sprintf("e%d:%d", eventIndex, deliveryIndex)
			if seq, ok := eventSeq(event); ok {
				id = fmt.Sprintf("e%s:%d", strconv.FormatInt(int64(seq), 10), deliveryIndex)
			}
			messages = append(messages, GroupMessage{
				ID:          id,
				EventIndex:  eventIndex,
				At:          eventTime(event),
				Thread:      author.thread,
				SpeakerKind: "member",
				SpeakerID:   author.id,
				SpeakerName: author.name,
				Content:     text,
				State:       TurnReplied,
				CallID:      callID,
			})
			deliveryIndex++
		}
	}
	return messages
}

// VisibleMemberMessageCount: member-visible messages since the latest user
// message — this is what the maxSpeaks cap consumes.
func VisibleMemberMessageCount(events []roomEvent, items []Item, threadID string) int {
	history := EventsToGroupHistory(events, items)
	count := 0
	for i := len(history) - 1; i >= 0; i-- {
		message := history[i]
		if GroupThreadOf(message) != threadID {
			continue
		}
		if message.SpeakerKind == "user" {
			break
		}
		if message.SpeakerKind == "member" {
			count++
		}
	}
	return count
}

// ResolveGroupProtocolLimits clamps speak/round limits (catalog.js:118).
func ResolveGroupProtocolLimits(maxSpeaks, maxRounds int) (int, int) {
	clamp := func(value, fallback, maximum int) int {
		if value <= 0 {
			return fallback
		}
		if value > maximum {
			return maximum
		}
		return value
	}
	return clamp(maxSpeaks, GroupMaxMemberTurns, GroupMaxMemberTurns),
		clamp(maxRounds, GroupMaxRounds, GroupMaxRounds)
}

// RoundState is the output of groupThreadRoundState.
type RoundState struct {
	ThreadID        string   `json:"threadId"`
	Round           int      `json:"round"`
	RoundsCompleted int      `json:"roundsCompleted"`
	MaxSpeaks       int      `json:"maxSpeaks"`
	MaxRounds       int      `json:"maxRounds"`
	VisibleCount    int      `json:"visibleCount"`
	Queue           []string `json:"queue"`
	NextBotID       string   `json:"nextBotId,omitempty"`
	Status          string   `json:"status"`
	LastOutcome     string   `json:"lastOutcome"`
	Responders      []string `json:"responders"`
	HeldIDs         []string `json:"heldIds"`
	Quiet           bool     `json:"quiet"`
}

// GroupThreadRoundState ports the round queue and terminal reason reducer.
// A failed attempt consumes its queue slot but does not count as visible
// activity for consensus or the delivery cap.
func GroupThreadRoundState(events []roomEvent, responderIDs []string, threadID string, maxSpeaks, maxRounds int, heldIDs map[string]bool, visibleCount int) RoundState {
	ids := dedupeStrings(responderIDs)
	eligible := []string{}
	for _, id := range ids {
		if !heldIDs[id] {
			eligible = append(eligible, id)
		}
	}
	maxSpeaks, maxRounds = ResolveGroupProtocolLimits(maxSpeaks, maxRounds)
	turns := MemberTurnAttempts(events, threadID)
	round := 0
	roundsCompleted := 0
	queue := OrderRoundSpeakers(eligible, 0)
	activeCount := 0
	quiet := false
	working := false
	lastOutcome := ""
	if len(turns) > 0 {
		lastOutcome = turns[len(turns)-1].Status
	}
	consumedNormal := map[int]bool{}

	for roundIndex := 0; roundIndex < maxRounds; roundIndex++ {
		round = roundIndex
		var recordedResponders []string
		for _, turn := range turns {
			if turn.DispatchPhase != "continuation" && turn.HasDispatchRound && turn.DispatchRound == roundIndex && len(turn.DispatchResponders) > 0 {
				recordedResponders = turn.DispatchResponders
				break
			}
		}
		roundResponders := eligible
		if recordedResponders != nil {
			filtered := []string{}
			for _, id := range recordedResponders {
				for _, eligibleID := range eligible {
					if id == eligibleID {
						filtered = append(filtered, id)
						break
					}
				}
			}
			roundResponders = filtered
		}
		queue = OrderRoundSpeakers(roundResponders, roundIndex)
		activeCount = 0
		working = false

		for turnIndex, turn := range turns {
			if consumedNormal[turnIndex] {
				continue
			}
			if turn.DispatchPhase == "continuation" {
				continue
			}
			if turn.HasDispatchRound && turn.DispatchRound != roundIndex {
				continue
			}
			queueIndex := -1
			for qi, id := range queue {
				if id == turn.BotID {
					queueIndex = qi
					break
				}
			}
			if queueIndex < 0 {
				continue
			}
			consumedNormal[turnIndex] = true
			if !turn.Completed || !IsTerminalGroupState(turn.Status) {
				working = true
				continue
			}
			queue = append(queue[:queueIndex], queue[queueIndex+1:]...)
			lastOutcome = turn.Status
			if turn.Status == TurnReplied {
				activeCount++
			}
		}

		if len(queue) > 0 {
			break
		}
		roundsCompleted = roundIndex + 1
		if activeCount > 0 {
			if roundsCompleted >= maxRounds {
				break
			}
			continue
		}

		continuationTurns := []TurnAttempt{}
		for _, turn := range turns {
			if turn.DispatchPhase == "continuation" && turn.HasDispatchRound && turn.DispatchRound == roundIndex {
				continuationTurns = append(continuationTurns, turn)
			}
		}
		var currentDecision int
		hasDecision := false
		if len(continuationTurns) > 0 && continuationTurns[len(continuationTurns)-1].HasContinuation {
			currentDecision = continuationTurns[len(continuationTurns)-1].ContinuationDecision
			hasDecision = true
		}
		decisionTurns := continuationTurns
		if hasDecision {
			decisionTurns = []TurnAttempt{}
			for _, turn := range continuationTurns {
				if turn.HasContinuation && turn.ContinuationDecision == currentDecision {
					decisionTurns = append(decisionTurns, turn)
				}
			}
		}
		for _, turn := range decisionTurns {
			if !turn.Completed {
				working = true
				break
			}
		}
		if working {
			break
		}
		var continuationTargets []string
		for _, turn := range decisionTurns {
			if len(turn.ContinuationTargets) > 0 {
				continuationTargets = turn.ContinuationTargets
				break
			}
		}
		targetMissing := false
		for _, id := range continuationTargets {
			found := false
			for _, turn := range decisionTurns {
				if turn.BotID == id {
					found = true
					break
				}
			}
			if !found {
				targetMissing = true
				break
			}
		}
		if targetMissing {
			quiet = true
			break
		}
		continuationReplies := []TurnAttempt{}
		for _, turn := range decisionTurns {
			if turn.Completed && turn.Status == TurnReplied {
				continuationReplies = append(continuationReplies, turn)
			}
		}
		if len(continuationReplies) > 0 {
			activeCount = 0
			for _, turn := range continuationReplies {
				if turn.VisibleCount > 1 {
					activeCount += turn.VisibleCount
				} else {
					activeCount++
				}
			}
			lastOutcome = continuationReplies[len(continuationReplies)-1].Status
			if roundsCompleted >= maxRounds {
				break
			}
			continue
		}
		if len(continuationTurns) > 0 {
			lastOutcome = continuationTurns[len(continuationTurns)-1].Status
		}
		quiet = true
		break
	}

	status := TurnQueued
	failureStates := map[string]bool{
		TurnFailed: true, TurnTimedOut: true, TurnCancelled: true,
		TurnHeld: true, TurnStopped: true,
	}
	switch {
	case visibleCount >= maxSpeaks:
		status = TurnCapped
	case len(eligible) == 0 && len(ids) > 0:
		status = TurnHeld
	case working:
		status = TurnWorking
	case quiet:
		if failureStates[lastOutcome] {
			status = lastOutcome
		} else {
			status = TurnSettled
		}
	case roundsCompleted >= maxRounds && activeCount > 0:
		status = TurnCapped
	case lastOutcome != "" && failureStates[lastOutcome] && len(queue) > 0:
		status = lastOutcome
	}

	nextBotID := ""
	if len(queue) > 0 {
		nextBotID = queue[0]
	}
	return RoundState{
		ThreadID:        threadID,
		Round:           round,
		RoundsCompleted: roundsCompleted,
		MaxSpeaks:       maxSpeaks,
		MaxRounds:       maxRounds,
		VisibleCount:    visibleCount,
		Queue:           queue,
		NextBotID:       nextBotID,
		Status:          status,
		LastOutcome:     lastOutcome,
		Responders:      ids,
		HeldIDs:         keysOfBoolMap(heldIDs),
		Quiet:           quiet,
	}
}

func keysOfBoolMap(in map[string]bool) []string {
	out := []string{}
	for key, value := range in {
		if value {
			out = append(out, key)
		}
	}
	return out
}

// RoomMembersFromCatalog projects member refs in catalog order.
func RoomMembersFromCatalog(items []Item, room Item) []GroupMemberRef {
	members := []GroupMemberRef{}
	for _, id := range room.MemberBotIDs {
		for _, item := range items {
			if item.ID == id && item.Kind != "room" {
				members = append(members, GroupMemberRef{
					ID:          item.ID,
					Name:        DirectoryBotLabel(&item),
					Description: item.Description,
				})
				break
			}
		}
	}
	return members
}

func stableMemberRefs(items []Item, members []GroupMemberRef) []GroupMemberRef {
	out := make([]GroupMemberRef, len(members))
	for i, member := range members {
		out[i] = member
		for _, item := range items {
			if item.ID == member.ID && item.Kind != "room" {
				out[i].Name = StableBotName(&item)
				break
			}
		}
	}
	return out
}

// GroupHoldsFromEvents reduces user/relay hold directives into the
// room-scoped hold map.
func GroupHoldsFromEvents(events []roomEvent, items []Item, memberBotIDs []string, initial map[string]GroupHoldStamp) map[string]GroupHoldStamp {
	members := RoomMembersFromCatalog(items, Item{MemberBotIDs: memberBotIDs})
	stable := stableMemberRefs(items, members)
	projection := projectRoomEventThreads(events)
	holds := map[string]GroupHoldStamp{}
	for key, value := range initial {
		holds[key] = value
	}
	for index, event := range projection.list {
		if !isRoomHoldInput(event) {
			continue
		}
		text := roomEventText(eventData(event)["content"])
		if text == "" {
			continue
		}
		parsed := ParseGroupMentions(text, stable)
		at := eventTime(event)
		if at == 0 {
			at = int64(index)
		}
		messageID := fmt.Sprintf("index:%d", index)
		if seq, ok := eventSeq(event); ok {
			messageID = "seq:" + strconv.FormatInt(int64(seq), 10)
		}
		holds = ApplyGroupHoldDirective(holds, parsed, text, GroupHoldStamp{
			At:          at,
			ByMessageID: messageID,
			Thread:      projection.threadByIndex[index],
		}, memberBotIDs)
	}
	return holds
}

// RoomDispatch is the deterministic next-speaker decision the llm/stream
// interception turns into synthetic stream chunks.
type RoomDispatch struct {
	BotID       string         `json:"botId"`
	Instruction string         `json:"instruction"`
	Protocol    *GroupProtocol `json:"groupProtocol,omitempty"`
}

type GroupProtocol struct {
	Phase        string   `json:"phase"` // normal | continuation
	Round        int      `json:"round"`
	Responders   []string `json:"responders"`
	Continuation *int     `json:"continuation,omitempty"`
	Targets      []string `json:"targets,omitempty"`
}

// NextRoomDispatch ports nextRoomDispatch: round-robin over responder
// resolution, holds, caps and continuation handoffs.
func NextRoomDispatch(items []Item, room Item, events []roomEvent, maxSpeaks, maxRounds int, threadID string) *RoomDispatch {
	history := EventsToGroupHistory(events, items)
	threadHistory := []GroupMessage{}
	for _, message := range history {
		if GroupThreadOf(message) == threadID {
			threadHistory = append(threadHistory, message)
		}
	}
	hasUser := false
	for _, message := range threadHistory {
		if message.SpeakerKind == "user" {
			hasUser = true
			break
		}
	}
	if !hasUser {
		return nil
	}
	maxSpeaks, _ = ResolveGroupProtocolLimits(maxSpeaks, maxRounds)
	members := RoomMembersFromCatalog(items, room)
	if len(members) == 0 {
		return nil
	}
	// Speaker labels are display-only; mention parsing uses stable names.
	routingHistory := make([]GroupMessage, len(threadHistory))
	for i, message := range threadHistory {
		routingHistory[i] = message
		if message.SpeakerKind != "member" {
			continue
		}
		for _, item := range items {
			if item.ID == message.SpeakerID && item.Kind != "room" {
				routingHistory[i].SpeakerName = StableBotName(&item)
				break
			}
		}
	}
	routingMembers := stableMemberRefs(items, members)
	responderRefs := ResolveResponders(routingMembers, routingHistory)
	responders := make([]string, len(responderRefs))
	for i, ref := range responderRefs {
		responders[i] = ref.ID
	}
	if len(responders) == 0 {
		return nil
	}
	var holds map[string]GroupHoldStamp
	if room.HoldCheckpoint.Version != 0 {
		holds = room.HoldCheckpoint.Holds
	} else {
		holds = GroupHoldsFromEvents(events, items, room.MemberBotIDs, room.Holds)
	}
	heldIDs := map[string]bool{}
	for id := range holds {
		heldIDs[id] = true
	}
	eligible := []string{}
	for _, id := range responders {
		if !heldIDs[id] {
			eligible = append(eligible, id)
		}
	}
	if len(eligible) == 0 {
		return nil
	}
	visibleCount := VisibleMemberMessageCount(events, items, threadID)
	if visibleCount >= maxSpeaks {
		return nil
	}
	round := GroupThreadRoundState(events, eligible, threadID, maxSpeaks, maxRounds, heldIDs, visibleCount)
	if round.NextBotID != "" {
		return &RoomDispatch{
			BotID: round.NextBotID,
			Protocol: &GroupProtocol{
				Phase:      "normal",
				Round:      round.Round,
				Responders: round.Responders,
			},
		}
	}
	// Continuation pass: member-to-member handoffs when the round went quiet.
	if round.Status != TurnSettled && round.Status != TurnCapped {
		return nil
	}
	if round.Status == TurnCapped {
		return nil
	}
	handoffs := UnaddressedGroupMentions(routingHistory, routingMembers, threadID)
	handoffEligible := []string{}
	for _, id := range handoffs {
		if !heldIDs[id] {
			handoffEligible = append(handoffEligible, id)
		}
	}
	if len(handoffEligible) == 0 {
		return nil
	}
	continuationAttempts := 0
	decisions := map[int]bool{}
	legacyCount := 0
	for _, turn := range MemberTurnAttempts(events, threadID) {
		if turn.DispatchPhase != "continuation" {
			continue
		}
		if turn.HasContinuation {
			decisions[turn.ContinuationDecision] = true
		} else {
			legacyCount++
		}
	}
	continuationAttempts = len(decisions) + legacyCount
	if continuationAttempts >= GroupMaxContinuations {
		return nil
	}
	target := handoffEligible[0]
	return &RoomDispatch{
		BotID: target,
		Protocol: &GroupProtocol{
			Phase:        "continuation",
			Round:        round.Round,
			Responders:   round.Responders,
			Continuation: intPtr(continuationAttempts),
			Targets:      handoffEligible,
		},
	}
}

func intPtr(value int) *int { return &value }

// MemberDisplayName resolves a member's display name from the catalog.
func MemberDisplayName(items []Item, botID string) string {
	for _, item := range items {
		if item.ID == botID && item.Kind != "room" {
			return DirectoryBotLabel(&item)
		}
	}
	return botID
}

// RoomTurnPromptForSpeaker ports roomTurnPromptForSpeaker: the full shared
// history turn prompt (spawned member turns have no retained conversation).
func RoomTurnPromptForSpeaker(items []Item, room Item, events []roomEvent, speakerID, threadID string) string {
	members := RoomMembersFromCatalog(items, room)
	var member *GroupMemberRef
	for i := range members {
		if members[i].ID == speakerID {
			member = &members[i]
			break
		}
	}
	if member == nil {
		return ""
	}
	peers := []GroupMemberRef{}
	for _, entry := range members {
		if entry.ID != speakerID {
			peers = append(peers, entry)
		}
	}
	history := []GroupMessage{}
	for _, message := range EventsToGroupHistory(events, items) {
		if GroupThreadOf(message) == threadID {
			history = append(history, message)
		}
	}
	return BuildGroupTurnPrompt(*member, room.Name, peers, history, true)
}

// IsRoomMemberTurnComplete ports isRoomMemberTurnComplete: a successful pass
// or the delivery cap closes a member turn before another model call.
func IsRoomMemberTurnComplete(events []roomEvent) bool {
	delivered := 0
	for _, body := range successfulRoomMessages(events) {
		if IsPassContent(body) {
			return true
		}
		if MemberVisibleText(body) != "" {
			delivered++
			if delivered >= GroupMaxMessagesATurn {
				return true
			}
		}
	}
	return false
}

// successfulRoomMessages yields successful send_room_message deliveries of
// the current turn (ask-participant.js).
func successfulRoomMessages(events []roomEvent) []string {
	start := -1
	for i := len(events) - 1; i >= 0; i-- {
		if eventType(events[i]) == "turn/start" {
			start = i
			break
		}
	}
	list := events
	if start >= 0 {
		list = events[start:]
	}
	pending := map[string]bool{}
	out := []string{}
	for _, event := range list {
		if eventType(event) == "tool/call" && eventData(event)["name"] == "send_room_message" {
			if callID := toolCallIDFromCall(event); callID != "" {
				pending[callID] = true
			}
			continue
		}
		if eventType(event) != "tool/result" {
			continue
		}
		callID := toolCallIDFromResult(event)
		if callID == "" || !pending[callID] {
			continue
		}
		delete(pending, callID)
		data := eventData(event)
		if _, hasError := data["error"]; hasError {
			continue
		}
		message, _ := data["message"].(map[string]any)
		content := data["content"]
		if message != nil {
			content = message["content"]
		}
		if hasErrorContent(content) {
			continue
		}
		raw := contentBlocksText(content)
		body := raw
		var parsed struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil && parsed.Content != "" {
			body = parsed.Content
		}
		out = append(out, body)
	}
	return out
}

// ExtractSendRoomDeliveries ports extractSendRoomDeliveries: visible
// deliveries capped at GROUP_MAX_MESSAGES_PER_TURN.
func ExtractSendRoomDeliveries(events []roomEvent) []string {
	deliveries := []string{}
	for _, body := range successfulRoomMessages(events) {
		if visible := MemberVisibleText(body); visible != "" {
			deliveries = append(deliveries, visible)
		}
		if len(deliveries) >= GroupMaxMessagesATurn {
			break
		}
	}
	return deliveries
}
