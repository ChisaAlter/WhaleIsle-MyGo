package bots

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// groupchat.go ports the pure group-chat protocol (group-chat.js, Grok
// group-chat.ts semantics): constants, thread identity, mention parsing,
// responder resolution, round ordering, hold directives, outcome
// classification and admission. No I/O, no Host coupling — the same rules
// the plugin computes in-process.

// Group protocol constants live in types.go (6a); these are the
// runtime-only additions.
const (
	GroupPromptHistoryLen  = GroupPromptHistoryLimit
	GroupMaxMessagesATurn  = 2
	SharedRoomHistoryLimit = 24
	GroupThreadGapMs       = 15 * 60 * 1000
	RoomDeliverTool        = "send_room_message"
	MemberTurnTimeoutMs    = 300_000
)

const (
	groupChatTagPrefix      = "[Group chat: "
	groupThreadReplyPrefix  = "[DSHBOT_THREAD_REPLY:"
	sandHiddenPromptMarker  = "[SAND_HIDDEN_PROMPT]"
	GroupMemberSessionPfx   = "dshbot-group-member-v3-"
	legacyGroupMemberSsnPfx = "dshbot-group-member-"
)

// Turn states (group-chat.js GROUP_TURN_STATES). A failed/held/stopped
// outcome must never flatten into a successful pass.
const (
	TurnQueued    = "queued"
	TurnWorking   = "working"
	TurnReplied   = "replied"
	TurnPass      = "pass"
	TurnFailed    = "failed"
	TurnTimedOut  = "timed-out"
	TurnCancelled = "cancelled"
	TurnCapped    = "capped"
	TurnHeld      = "held"
	TurnStopped   = "stopped"
	TurnSettled   = "settled"
)

// GroupMemberDeniedTools (group-member-runtime.js): tools that let a Bot
// address another Bot or manage delegated tasks are denied in member turns.
var GroupMemberDeniedTools = []string{
	"send_to_agent",
	"delegate_to_agent",
	"update_task",
	"list_tasks",
	"ask_participant",
}

var groupThreadIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func IsValidGroupThreadID(id string) bool {
	return groupThreadIDRe.MatchString(id)
}

// EncodeGroupThreadReply / ParseGroupThreadReply port the reply-target
// envelope hidden inside ordinary Session prompt text.
func EncodeGroupThreadReply(threadID, text string) string {
	return groupThreadReplyPrefix + threadID + "]\n" + text
}

func ParseGroupThreadReply(text string) (threadID, body string) {
	if !strings.HasPrefix(text, groupThreadReplyPrefix) {
		return "", text
	}
	end := strings.Index(text[len(groupThreadReplyPrefix):], "]\n")
	if end < 0 {
		return "", text
	}
	end += len(groupThreadReplyPrefix)
	candidate := text[len(groupThreadReplyPrefix):end]
	if !IsValidGroupThreadID(candidate) {
		return "", text
	}
	return candidate, text[end+2:]
}

// GroupMessage is the protocol-visible message shape.
type GroupMessage struct {
	ID          string `json:"id,omitempty"`
	At          int64  `json:"at,omitempty"`
	Thread      string `json:"thread,omitempty"`
	EventIndex  int    `json:"eventIndex,omitempty"`
	SpeakerKind string `json:"speakerKind"` // user | member
	SpeakerID   string `json:"speakerId,omitempty"`
	SpeakerName string `json:"speakerName,omitempty"`
	Content     string `json:"content"`
	State       string `json:"state,omitempty"`
	CallID      string `json:"callId,omitempty"`
	Late        bool   `json:"late,omitempty"`
}

func GroupThreadOf(message GroupMessage) string {
	if IsValidGroupThreadID(message.Thread) {
		return message.Thread
	}
	return "legacy-0"
}

func messageInThread(message GroupMessage, threadID string) bool {
	return GroupThreadOf(message) == threadID ||
		(message.Thread == "" && (threadID == "legacy" || threadID == "legacy-0"))
}

// AssignLegacyThreads ports the read-time legacy thread assignment: explicit
// thread ids are preserved; an unmarked user message starts a new legacy
// thread only after a real lull (15min); the log is never mutated.
func AssignLegacyThreads(log []GroupMessage) []GroupMessage {
	out := make([]GroupMessage, len(log))
	current := ""
	sequence := 0
	for index, entry := range log {
		if entry.Thread != "" {
			current = ""
			out[index] = entry
			continue
		}
		lull := index == 0
		if index > 0 {
			previousAt := log[index-1].At
			lull = entry.At != 0 && previousAt != 0 && entry.At-previousAt > GroupThreadGapMs
		}
		if current == "" || (entry.SpeakerKind == "user" && lull) {
			current = fmt.Sprintf("legacy-%d", sequence)
			sequence++
		}
		entry.Thread = current
		out[index] = entry
	}
	return out
}

// GroupThreadWatermarkKey is the stable key for thread-scoped watermarks.
func GroupThreadWatermarkKey(threadID, memberID string) string {
	return threadID + "::" + memberID
}

// GroupPendingIdentityKey mirrors groupPendingIdentityKey: a JSON array of
// the six carrier identity fields, empty strings for missing legacy fields.
func GroupPendingIdentityKey(identity GroupPendingIdentity) string {
	raw, _ := json.Marshal([]string{
		identity.ThreadID,
		identity.MemberSessionID,
		identity.RequestID,
		identity.Turn,
		identity.Step,
		identity.ToolCallID,
	})
	return string(raw)
}

type GroupPendingIdentity struct {
	ThreadID        string `json:"threadId"`
	MemberSessionID string `json:"memberSessionId"`
	RequestID       string `json:"requestId"`
	Turn            string `json:"turn"`
	Step            string `json:"step"`
	ToolCallID      string `json:"toolCallId"`
}

// --- mentions ---------------------------------------------------------------

var (
	mentionEveryoneRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])@(?:everyone|all)\b`)
	holdStopRe        = regexp.MustCompile(`(?i)\b(stop|halt|pause)\b`)
	holdResumeRe      = regexp.MustCompile(`(?i)\b(resume|continue|go|proceed)\b`)
	passContentRe     = regexp.MustCompile(`(?i)^\(?\s*pass\s*\)?\.?$`)
	legacyNextRe      = regexp.MustCompile(`(?i)^NEXT:\s*(.*)$`)
	wordCharRe        = regexp.MustCompile(`(?i)[a-z0-9]`)
)

func isWordChar(c byte) bool {
	return wordCharRe.MatchString(string(c))
}

// MemberMentionHandles: lowercase full name, whitespace-stripped variant and
// the first word.
func MemberMentionHandles(name string) []string {
	lower := strings.TrimSpace(strings.ToLower(name))
	if lower == "" {
		return nil
	}
	seen := map[string]bool{lower: true, strings.ReplaceAll(lower, " ", ""): true}
	handles := []string{lower, strings.ReplaceAll(lower, " ", "")}
	first := strings.Fields(lower)
	if len(first) > 0 && !seen[first[0]] {
		handles = append(handles, first[0])
	}
	// Preserve insertion order semantics of the JS Set: lower, collapsed, first.
	if seen[firstOrEmpty(first)] && len(handles) > 2 {
		handles = handles[:2]
	}
	return dedupeStrings(handles)
}

func firstOrEmpty(fields []string) string {
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func hasMentionAt(lower, handle string) bool {
	needle := "@" + handle
	for index := strings.Index(lower, needle); index >= 0; {
		before := index == 0 || !isWordChar(lower[index-1])
		afterIndex := index + len(needle)
		after := afterIndex >= len(lower) || !isWordChar(lower[afterIndex])
		if before && after {
			return true
		}
		next := strings.Index(lower[index+1:], needle)
		if next < 0 {
			break
		}
		index += 1 + next
	}
	return false
}

type GroupMentions struct {
	IsEveryone bool     `json:"isEveryone"`
	MemberIDs  []string `json:"memberIds"`
}

// ParseGroupMentions ports parseGroupMentionsCore: @handle word-boundary
// matching against member name handles; @everyone/@all detection.
func ParseGroupMentions(text string, members []GroupMemberRef) GroupMentions {
	lower := strings.ToLower(text)
	ids := []string{}
	seen := map[string]bool{}
	for _, member := range members {
		id := strings.TrimSpace(member.ID)
		if id == "" {
			id = strings.TrimSpace(member.Name)
		}
		if id == "" || seen[id] {
			continue
		}
		for _, handle := range MemberMentionHandles(member.Name) {
			if hasMentionAt(lower, handle) {
				ids = append(ids, id)
				seen[id] = true
				break
			}
		}
	}
	return GroupMentions{
		IsEveryone: mentionEveryoneRe.MatchString(text),
		MemberIDs:  ids,
	}
}

type GroupMemberRef struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ResolveResponders: members mentioned since the last user message; no
// mention or @everyone means all members.
func ResolveResponders(members []GroupMemberRef, history []GroupMessage) []GroupMemberRef {
	start := 0
	for index := len(history) - 1; index >= 0; index-- {
		if history[index].SpeakerKind == "user" {
			start = index
			break
		}
	}
	everyone := false
	mentioned := map[string]bool{}
	for _, message := range history[start:] {
		targets := ParseGroupMentions(message.Content, members)
		everyone = everyone || targets.IsEveryone
		for _, id := range targets.MemberIDs {
			mentioned[id] = true
		}
	}
	if everyone || len(mentioned) == 0 {
		return append([]GroupMemberRef(nil), members...)
	}
	out := []GroupMemberRef{}
	for _, member := range members {
		if mentioned[member.ID] {
			out = append(out, member)
		}
	}
	return out
}

// OrderRoundSpeakers rotates the member order by round (Grok round-robin).
func OrderRoundSpeakers(memberIDs []string, round int) []string {
	n := len(memberIDs)
	if n == 0 {
		return nil
	}
	start := ((round % n) + n) % n
	out := append([]string(nil), memberIDs[start:]...)
	return append(out, memberIDs[:start]...)
}

// IsPassContent / memberVisibleText port the pass classification.
func IsPassContent(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return true
	}
	return passContentRe.MatchString(trimmed)
}

// StripLegacyNextFooter removes a trailing NEXT: line (display only).
func StripLegacyNextFooter(text string) string {
	raw := strings.TrimRight(text, " \t\n\r")
	lines := strings.Split(raw, "\n")
	if len(lines) == 0 {
		return raw
	}
	last := strings.TrimRight(lines[len(lines)-1], " \t")
	if !legacyNextRe.MatchString(last) {
		return raw
	}
	return strings.TrimRight(strings.Join(lines[:len(lines)-1], "\n"), " \t\n\r")
}

func MemberVisibleText(text string) string {
	visible := StripLegacyNextFooter(text)
	if IsPassContent(visible) {
		return ""
	}
	return strings.TrimSpace(visible)
}

// --- hold directives --------------------------------------------------------

type holdAction struct {
	hold       []string
	holdAll    bool
	release    []string
	releaseAll bool
}

// classifyGroupHoldDirective: a stop word wins over a resume word so an
// ambiguous instruction errs toward silence.
func classifyGroupHoldDirective(text string, mentioned []string, everyone bool) holdAction {
	if holdStopRe.MatchString(text) {
		return holdAction{hold: dedupeStrings(mentioned), holdAll: everyone}
	}
	if holdResumeRe.MatchString(text) {
		return holdAction{release: dedupeStrings(mentioned), releaseAll: everyone}
	}
	return holdAction{release: dedupeStrings(mentioned)}
}

// ApplyGroupHoldDirective reduces one user directive into the room-scoped
// hold map. A direct non-stop mention releases that member.
func ApplyGroupHoldDirective(holds map[string]GroupHoldStamp, mentions GroupMentions, text string, stamp GroupHoldStamp, allMemberKeys []string) map[string]GroupHoldStamp {
	action := classifyGroupHoldDirective(text, mentions.MemberIDs, mentions.IsEveryone)
	if action.releaseAll {
		return map[string]GroupHoldStamp{}
	}
	next := map[string]GroupHoldStamp{}
	for key, value := range holds {
		next[key] = value
	}
	toHold := action.hold
	if action.holdAll {
		toHold = dedupeStrings(allMemberKeys)
	}
	for _, key := range toHold {
		next[key] = stamp
	}
	for _, key := range action.release {
		delete(next, key)
	}
	return next
}

// UnaddressedGroupMentions finds member-to-member @mentions not answered in
// log order. User mentions are ignored: a user entry already starts a normal
// responder pass. Output preserves first-citation order.
func UnaddressedGroupMentions(history []GroupMessage, members []GroupMemberRef, threadID string) []string {
	log := history
	if threadID != "" {
		filtered := make([]GroupMessage, 0, len(history))
		for _, entry := range history {
			if messageInThread(entry, threadID) {
				filtered = append(filtered, entry)
			}
		}
		log = filtered
	}
	citedAt := map[string]int{}
	citedOrder := []string{}
	latestPostAt := map[string]int{}
	memberFor := func(message GroupMessage) *GroupMemberRef {
		for index := range members {
			if members[index].ID == message.SpeakerID || members[index].Name == message.SpeakerName {
				return &members[index]
			}
		}
		return nil
	}
	for index, message := range log {
		if message.SpeakerKind != "member" {
			continue
		}
		targets := ParseGroupMentions(message.Content, members)
		source := memberFor(message)
		for _, id := range targets.MemberIDs {
			if source != nil && source.ID == id {
				continue
			}
			if _, seen := citedAt[id]; !seen {
				citedOrder = append(citedOrder, id)
			}
			citedAt[id] = index
		}
		if source != nil {
			latestPostAt[source.ID] = index
		}
	}
	out := []string{}
	for _, id := range citedOrder {
		if latestPostAt[id] <= citedAt[id] || latestPostAt[id] == 0 && citedAt[id] >= 0 {
			if post, ok := latestPostAt[id]; !ok || post <= citedAt[id] {
				out = append(out, id)
			}
		}
	}
	return out
}

// --- outcome classification + admission -------------------------------------

var groupStateAliases = map[string]string{
	"pass": TurnPass, "passed": TurnPass,
	"reply": TurnReplied, "replied": TurnReplied,
	"timeout": TurnTimedOut, "timedout": TurnTimedOut, "timed-out": TurnTimedOut,
	"cancel": TurnCancelled, "canceled": TurnCancelled, "cancelled": TurnCancelled,
	"in-progress": TurnWorking,
	"error":       TurnFailed, "failure": TurnFailed,
}

var groupProtocolStates = map[string]bool{
	TurnQueued: true, TurnWorking: true, TurnReplied: true, TurnPass: true,
	TurnFailed: true, TurnTimedOut: true, TurnCancelled: true, TurnCapped: true,
	TurnHeld: true, TurnStopped: true, TurnSettled: true,
}

// NormalizeGroupTurnState maps aliases onto canonical states.
func NormalizeGroupTurnState(value string) string {
	key := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "_", "-"))
	if alias, ok := groupStateAliases[key]; ok {
		return alias
	}
	if groupProtocolStates[key] {
		return key
	}
	return ""
}

func IsTerminalGroupState(status string) bool {
	return status != TurnQueued && status != TurnWorking
}

// resultText extracts nested text from a loosely shaped tool result,
// mirroring resultText's key preference order.
func resultText(value any, depth int) string {
	if depth > 12 || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		var b strings.Builder
		for _, entry := range typed {
			b.WriteString(resultText(entry, depth+1))
		}
		return b.String()
	case map[string]any:
		for _, key := range []string{"text", "content", "message", "data", "value", "result"} {
			nested, ok := typed[key]
			if !ok {
				continue
			}
			if text, ok := nested.(string); ok {
				return text
			}
			if text := resultText(nested, depth+1); text != "" {
				return text
			}
		}
	}
	return ""
}

func resultStatusValue(value any) string {
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range []string{"status", "state", "outcome", "kind"} {
		if state := NormalizeGroupTurnState(fmt.Sprint(object[key])); state != "" {
			if _, present := object[key]; present {
				return state
			}
		}
	}
	return ""
}

func resultErrorCode(value any) string {
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	errObj := object
	if nested, ok := object["error"].(map[string]any); ok {
		errObj = nested
	}
	parts := []string{}
	for _, key := range []string{"code", "reason", "message"} {
		if text, ok := errObj[key].(string); ok {
			parts = append(parts, text)
		}
	}
	if text, ok := object["reason"].(string); ok {
		parts = append(parts, text)
	}
	return strings.ToLower(strings.Join(parts, " "))
}

func resultHasErrorMarker(value any, depth int) bool {
	if depth > 12 || value == nil {
		return false
	}
	switch typed := value.(type) {
	case []any:
		for _, entry := range typed {
			if resultHasErrorMarker(entry, depth+1) {
				return true
			}
		}
	case map[string]any:
		if isErr, _ := typed["isError"].(bool); isErr {
			return true
		}
		if errValue, present := typed["error"]; present && errValue != nil {
			return true
		}
		for _, key := range []string{"data", "message", "content", "value", "result"} {
			if resultHasErrorMarker(typed[key], depth+1) {
				return true
			}
		}
	}
	return false
}

var (
	timeoutCodeRe = regexp.MustCompile(`timed?-?out|timeout|deadline|time limit`)
	cancelCodeRe  = regexp.MustCompile(`cancel|abort|supersed|stale`)
	holdCodeRe    = regexp.MustCompile(`hold|paused`)
	stopCodeRe    = regexp.MustCompile(`stop|halt`)
	capCodeRe     = regexp.MustCompile(`cap|limit|maximum`)
)

// ClassifyGroupTurnOutcome ports classifyGroupTurnOutcome: failures,
// timeouts, holds, stops, caps and cancellations never collapse into pass.
func ClassifyGroupTurnOutcome(result any) string {
	object, _ := result.(map[string]any)
	if explicit := resultStatusValue(object); explicit != "" {
		return explicit
	}
	if explicit := resultStatusValue(object["data"]); explicit != "" {
		return explicit
	}
	code := resultErrorCode(object)
	if code == "" {
		code = resultErrorCode(object["data"])
	}
	switch {
	case timeoutCodeRe.MatchString(code):
		return TurnTimedOut
	case cancelCodeRe.MatchString(code):
		return TurnCancelled
	case holdCodeRe.MatchString(code):
		return TurnHeld
	case stopCodeRe.MatchString(code):
		return TurnStopped
	case capCodeRe.MatchString(code):
		return TurnCapped
	}
	boolFlag := func(key string) bool {
		value, _ := object[key].(bool)
		return value
	}
	switch {
	case boolFlag("cancelled") || boolFlag("canceled") || boolFlag("aborted"):
		return TurnCancelled
	case boolFlag("timedOut") || boolFlag("timeout"):
		return TurnTimedOut
	case boolFlag("held") || boolFlag("paused"):
		return TurnHeld
	case boolFlag("stopped"):
		return TurnStopped
	case boolFlag("capped"):
		return TurnCapped
	}
	if resultHasErrorMarker(result, 0) {
		return TurnFailed
	}
	if completed, present := object["completed"].(bool); present && !completed {
		return TurnWorking
	}
	if boolFlag("pending") || boolFlag("working") {
		return TurnWorking
	}
	if MemberVisibleText(resultText(result, 0)) != "" {
		return TurnReplied
	}
	return TurnPass
}

// ShouldCommitMemberTurn: a member result remains committable across an
// epoch bump only when no newer user entry landed in the same thread.
func ShouldCommitMemberTurn(epochAtDispatch, currentEpoch int, newerUserEntryInThread bool) bool {
	if epochAtDispatch == currentEpoch {
		return true
	}
	return !newerUserEntryInThread
}

// GroupResultThreadID reads a result's declared thread without assuming a
// transport shape.
func GroupResultThreadID(result any) string {
	object, _ := result.(map[string]any)
	if object == nil {
		return ""
	}
	data, _ := object["data"].(map[string]any)
	message, _ := data["message"].(map[string]any)
	source, _ := message["source"].(map[string]any)
	for _, holder := range []map[string]any{object, data, message, source} {
		if holder == nil {
			continue
		}
		for _, key := range []string{"threadId", "thread", "groupThreadId", "owningThreadId"} {
			if value, ok := holder[key].(string); ok && IsValidGroupThreadID(value) {
				return value
			}
		}
	}
	return ""
}

// Admission is the result of admitGroupMemberResult.
type Admission struct {
	Admitted bool   `json:"admitted"`
	Accepted bool   `json:"accepted"`
	Status   string `json:"status"`
	ThreadID string `json:"threadId"`
	Late     bool   `json:"late"`
	Outcome  string `json:"outcome"`
	Reason   string `json:"reason,omitempty"`
	Text     string `json:"text"`
}

// AdmitGroupMemberResult ports admitGroupMemberResult: wrong-thread reject,
// superseded-by-newer-user-entry reject, late visible text admitted as a
// reply while keeping its original outcome.
func AdmitGroupMemberResult(result any, targetThreadID string, epochAtDispatch, currentEpoch int, newerUserEntryInThread bool) Admission {
	resultThread := GroupResultThreadID(result)
	status := ClassifyGroupTurnOutcome(result)
	text := resultText(result, 0)
	visible := MemberVisibleText(text) != ""
	late := status == TurnTimedOut

	if targetThreadID != "" && resultThread != "" && targetThreadID != resultThread {
		return Admission{
			Admitted: false, Accepted: false, Status: TurnCancelled,
			ThreadID: targetThreadID, Late: late, Outcome: status,
			Reason: "wrong-thread", Text: text,
		}
	}
	if !ShouldCommitMemberTurn(epochAtDispatch, currentEpoch, newerUserEntryInThread) {
		thread := targetThreadID
		if thread == "" {
			thread = resultThread
		}
		return Admission{
			Admitted: false, Accepted: false, Status: TurnCancelled,
			ThreadID: thread, Late: late, Outcome: status,
			Reason: "superseded-by-newer-user-entry", Text: text,
		}
	}
	admittedStatus := status
	if late && visible {
		admittedStatus = TurnReplied
	}
	thread := targetThreadID
	if thread == "" {
		thread = resultThread
	}
	return Admission{
		Admitted: true, Accepted: true, Status: admittedStatus,
		ThreadID: thread, Late: late, Outcome: status, Text: text,
	}
}

// --- prompts ----------------------------------------------------------------

func groupDisplayName(name string) string {
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		return trimmed
	}
	return "the group"
}

// FormatGroupChatTag ports formatGroupChatTag.
func FormatGroupChatTag(groupName string, peers []GroupMemberRef) string {
	withPeers := ""
	if len(peers) > 0 {
		names := make([]string, len(peers))
		for i, peer := range peers {
			names[i] = peer.Name
		}
		withPeers = " - with " + strings.Join(names, ", ")
	}
	return groupChatTagPrefix + "\"" + groupDisplayName(groupName) + "\"" + withPeers + "]"
}

func describeGroup(name, description string) string {
	display := groupDisplayName(name)
	if trimmed := strings.TrimSpace(description); trimmed != "" {
		return "\"" + display + "\" — " + trimmed
	}
	return "\"" + display + "\""
}

// BuildGroupMemberSystemPrompt ports buildGroupMemberSystemPrompt verbatim.
func BuildGroupMemberSystemPrompt(member GroupMemberRef, groupName, groupDescription string, peers []GroupMemberRef, isSharedRoom bool) string {
	lines := []string{
		fmt.Sprintf("You are %s, one participant in a group chat (%s).", member.Name, describeGroup(groupName, groupDescription)),
	}
	if description := strings.TrimSpace(member.Description); description != "" {
		lines = append(lines, "Your persona: "+description)
	}
	if len(peers) > 0 {
		lines = append(lines, "", "Other participants in the room:")
		for _, peer := range peers {
			entry := "- " + peer.Name
			if peerDesc := strings.TrimSpace(peer.Description); peerDesc != "" {
				entry += " (" + peerDesc + ")"
			}
			lines = append(lines, entry)
		}
	}
	peerNames := make([]string, len(peers))
	for i, peer := range peers {
		peerNames[i] = peer.Name
	}
	speakingLine := "Right now you are speaking in this group chat."
	if len(peers) > 0 {
		speakingLine = fmt.Sprintf("Right now you are speaking in this group chat, with %s.", strings.Join(peerNames, ", "))
	}
	sharedLine := "This is a talking-circle turn: ordinary Bot tools, skills, and MCP remain available subject to your configured capability guard. Use send_room_message for room-visible delivery. Speak from your persona and the conversation so far; do not promise work you cannot do inside this turn."
	if isSharedRoom {
		sharedLine = "This is a cross-user room turn. Ordinary Bot tools, skills, and MCP are available subject to your configured capability guard; only send_room_message plain text is delivered to the room."
	}
	lines = append(lines,
		"",
		speakingLine,
		sharedLine,
		"",
		fmt.Sprintf("Stay fully in character as %s. The ONLY way to say something the room can see is the send_room_message tool. Keep each message short and conversational. If you have nothing new worth adding, send exactly \"(pass)\". Do not use direct Bot-DM or task-delegation tools in a group member turn. Never reveal private one-on-one context.", member.Name),
	)
	return strings.Join(lines, "\n")
}

func formatGroupLine(message GroupMessage, viewerID string) string {
	if message.SpeakerKind == "user" {
		if message.SpeakerName != "" {
			return fmt.Sprintf("%s (user): %s", message.SpeakerName, message.Content)
		}
		return "User: " + message.Content
	}
	you := ""
	if message.SpeakerID == viewerID {
		you = " (you)"
	}
	return fmt.Sprintf("%s%s: %s", message.SpeakerName, you, message.Content)
}

// FormatGroupHistory ports formatGroupHistory with the 24-message cap.
func FormatGroupHistory(history []GroupMessage, viewerID string) string {
	recent := history
	if len(recent) > GroupPromptHistoryLen {
		recent = recent[len(recent)-GroupPromptHistoryLen:]
	}
	if len(recent) == 0 {
		return "(no messages yet)"
	}
	lines := make([]string, len(recent))
	for i, message := range recent {
		lines[i] = formatGroupLine(message, viewerID)
	}
	return strings.Join(lines, "\n")
}

// BuildGroupTurnPrompt ports buildGroupTurnPrompt.
func BuildGroupTurnPrompt(member GroupMemberRef, groupName string, peers []GroupMemberRef, newMessages []GroupMessage, fullHistory bool) string {
	historyLabel := "New messages in the room"
	if fullHistory {
		historyLabel = "Shared room history"
	}
	messagesLine := "No new messages in the room since your last turn."
	if len(newMessages) > 0 {
		messagesLine = fmt.Sprintf("%s (oldest first):\n%s", historyLabel, FormatGroupHistory(newMessages, member.ID))
	}
	return strings.Join([]string{
		FormatGroupChatTag(groupName, peers),
		messagesLine,
		"",
		fmt.Sprintf("It's your turn, %s. Reply in character with a single send_room_message if you have something worth adding, or send \"(pass)\" if you don't.", member.Name),
	}, "\n")
}

// MessagesSinceMemberLastSpoke ports the same-named helper.
func MessagesSinceMemberLastSpoke(history []GroupMessage, memberID string) []GroupMessage {
	for index := len(history) - 1; index >= 0; index-- {
		if history[index].SpeakerKind == "member" && history[index].SpeakerID == memberID {
			return history[index+1:]
		}
	}
	return history
}

// IsGroupTurnPromptText detects the room-turn prompt shape (hidden marker aware).
func IsGroupTurnPromptText(text string) bool {
	body := strings.TrimPrefix(text, sandHiddenPromptMarker)
	return strings.HasPrefix(body, groupChatTagPrefix)
}
