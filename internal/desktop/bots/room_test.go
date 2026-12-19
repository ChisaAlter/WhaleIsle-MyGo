package bots

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// room_test.go pins the ported group protocol: thread projection, mentions,
// responder resolution, round state, dispatch, admission, member-turn
// completion and the journaled runtime transitions.

func userEvent(seq int, at int64, text string) roomEvent {
	return roomEvent{
		"type": "user/message",
		"seq":  float64(seq),
		"time": float64(at),
		"data": map[string]any{
			"source":  map[string]any{"kind": "user"},
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	}
}

func askCall(seq int, callID, botID, threadID string, protocol map[string]any) roomEvent {
	args := map[string]any{"botId": botID, "instruction": "x"}
	if threadID != "" {
		args["threadId"] = threadID
	}
	if protocol != nil {
		args["groupProtocol"] = protocol
	}
	return roomEvent{
		"type": "tool/call",
		"seq":  float64(seq),
		"time": float64(seq * 1000),
		"data": map[string]any{
			"name":      "ask_participant",
			"callId":    callID,
			"arguments": args,
		},
	}
}

func askResult(seq int, callID, text string) roomEvent {
	var blocks []any
	for _, part := range strings.Split(text, "\n\n") {
		blocks = append(blocks, map[string]any{"type": "text", "text": part})
	}
	return roomEvent{
		"type": "tool/result",
		"seq":  float64(seq),
		"time": float64(seq * 1000),
		"data": map[string]any{
			"callId":  callID,
			"content": blocks,
			"message": map[string]any{"content": blocks, "source": map[string]any{"callId": callID}},
		},
	}
}

func askResultError(seq int, callID, message string) roomEvent {
	return roomEvent{
		"type": "tool/result",
		"seq":  float64(seq),
		"time": float64(seq * 1000),
		"data": map[string]any{
			"callId":  callID,
			"error":   map[string]any{"message": message},
			"content": []any{map[string]any{"type": "text", "text": message, "isError": true}},
		},
	}
}

func roomFixture(t *testing.T, s *Service, memberNames ...string) Item {
	t.Helper()
	ids := []string{}
	for _, name := range memberNames {
		ids = append(ids, mustCreateBot(t, s, name).ID)
	}
	room, err := s.SaveProfile(ProfileInput{
		Kind:         "room",
		Name:         "Test room",
		SessionID:    "session-room-test",
		MemberBotIDs: ids,
		MaxRounds:    3,
		MaxSpeaks:    10,
	}, 0)
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	return room
}

func roomItems(s *Service) []Item {
	return s.Items()
}

func TestAssignLegacyThreads(t *testing.T) {
	log := []GroupMessage{
		{At: 1000, SpeakerKind: "user", Content: "first"},
		{At: 2000, SpeakerKind: "member", Content: "reply", SpeakerID: "a"},
		// 16 minutes later — a real lull: new thread.
		{At: 2000 + GroupThreadGapMs + 60_000, SpeakerKind: "user", Content: "second"},
		{At: 2000 + GroupThreadGapMs + 61_000, SpeakerKind: "member", Content: "reply2", SpeakerID: "a"},
		// Close follow-up user message: same thread (no lull).
		{At: 2000 + GroupThreadGapMs + 62_000, SpeakerKind: "user", Content: "third"},
	}
	assigned := AssignLegacyThreads(log)
	if assigned[0].Thread != "legacy-0" {
		t.Fatalf("first thread = %q", assigned[0].Thread)
	}
	if assigned[1].Thread != "legacy-0" {
		t.Fatalf("member follows thread = %q", assigned[1].Thread)
	}
	if assigned[2].Thread != "legacy-1" {
		t.Fatalf("lull starts new thread = %q", assigned[2].Thread)
	}
	if assigned[4].Thread != "legacy-1" {
		t.Fatalf("no-lull user stays = %q", assigned[4].Thread)
	}
	// Explicit thread ids are preserved and reset the legacy tracker.
	withExplicit := append(append([]GroupMessage(nil), log...), GroupMessage{
		At: assigned[4].At + 1000, SpeakerKind: "user", Content: "x", Thread: "t42",
	})
	assigned2 := AssignLegacyThreads(withExplicit)
	if assigned2[5].Thread != "t42" {
		t.Fatalf("explicit preserved = %q", assigned2[5].Thread)
	}
}

func TestParseGroupMentions(t *testing.T) {
	members := []GroupMemberRef{
		{ID: "a", Name: "Alpha Prime"},
		{ID: "b", Name: "Beta"},
	}
	mentions := ParseGroupMentions("hey @Alpha Prime and @beta", members)
	if len(mentions.MemberIDs) != 2 {
		t.Fatalf("ids = %v", mentions.MemberIDs)
	}
	if mentions.IsEveryone {
		t.Fatal("no everyone")
	}
	first := ParseGroupMentions("@alpha ping", members)
	if len(first.MemberIDs) != 1 || first.MemberIDs[0] != "a" {
		t.Fatalf("first-word handle = %v", first.MemberIDs)
	}
	// Word boundary: @alphabet must not match alpha.
	noMatch := ParseGroupMentions("@alphabet", members)
	if len(noMatch.MemberIDs) != 0 {
		t.Fatalf("word boundary violated = %v", noMatch.MemberIDs)
	}
	everyone := ParseGroupMentions("@everyone listen", members)
	if !everyone.IsEveryone {
		t.Fatal("everyone missed")
	}
}

func TestResolveResponders(t *testing.T) {
	members := []GroupMemberRef{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}}
	history := []GroupMessage{
		{SpeakerKind: "user", Content: "hello all"},
	}
	if got := ResolveResponders(members, history); len(got) != 2 {
		t.Fatalf("no mention = all, got %v", got)
	}
	history = []GroupMessage{
		{SpeakerKind: "user", Content: "@alpha only you"},
	}
	got := ResolveResponders(members, history)
	if len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("mention narrows = %v", got)
	}
}

func TestOrderRoundSpeakersRotation(t *testing.T) {
	ids := []string{"a", "b", "c"}
	if got := OrderRoundSpeakers(ids, 0); got[0] != "a" {
		t.Fatalf("round 0 = %v", got)
	}
	if got := OrderRoundSpeakers(ids, 1); got[0] != "b" || len(got) != 3 {
		t.Fatalf("round 1 = %v", got)
	}
	if got := OrderRoundSpeakers(ids, 3); got[0] != "a" {
		t.Fatalf("round 3 wraps = %v", got)
	}
}

func TestMemberTurnAttemptsBasics(t *testing.T) {
	events := []roomEvent{
		userEvent(0, 1000, "hello"),
		askCall(1, "c1", "a", "legacy-0", map[string]any{"phase": "normal", "round": float64(0)}),
		askResult(2, "c1", "alpha says hi"),
		askCall(3, "c2", "b", "legacy-0", map[string]any{"phase": "normal", "round": float64(0)}),
		askResult(4, "c2", "(pass)"),
	}
	attempts := MemberTurnAttempts(events, "legacy-0")
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d", len(attempts))
	}
	if attempts[0].Status != TurnReplied || !attempts[0].Completed {
		t.Fatalf("first = %+v", attempts[0])
	}
	if attempts[1].Status != TurnPass {
		t.Fatalf("pass classified = %+v", attempts[1])
	}
	// A dangling call neither completes nor consumes.
	dangling := append(append([]roomEvent(nil), events...), askCall(5, "c3", "a", "legacy-0", nil))
	attempts = MemberTurnAttempts(dangling, "legacy-0")
	if len(attempts) != 3 || attempts[2].Completed {
		t.Fatalf("dangling = %+v", attempts)
	}
}

func TestGroupThreadRoundStateProgression(t *testing.T) {
	// Two members, first round: a replied, b pending → next is b.
	events := []roomEvent{
		userEvent(0, 1000, "hello"),
		askCall(1, "c1", "a", "legacy-0", map[string]any{"phase": "normal", "round": float64(0), "responders": []any{"a", "b"}}),
		askResult(2, "c1", "hi from a"),
	}
	state := GroupThreadRoundState(events, []string{"a", "b"}, "legacy-0", 10, 3, map[string]bool{}, 1)
	if state.NextBotID != "b" {
		t.Fatalf("next = %q state %+v", state.NextBotID, state)
	}
	if state.Status != TurnQueued && state.Status != TurnWorking {
		t.Fatalf("status = %q", state.Status)
	}
	// b passes → quiet round settles.
	events = append(events,
		askCall(3, "c2", "b", "legacy-0", map[string]any{"phase": "normal", "round": float64(0), "responders": []any{"a", "b"}}),
		askResult(4, "c2", "(pass)"),
	)
	state = GroupThreadRoundState(events, []string{"a", "b"}, "legacy-0", 10, 3, map[string]bool{}, 1)
	// One reply in the round → rounds completed = 1, round 1 starts fresh.
	if state.RoundsCompleted < 1 {
		t.Fatalf("rounds completed = %d state %+v", state.RoundsCompleted, state)
	}
}

func TestRoundStateCapAndFailures(t *testing.T) {
	events := []roomEvent{userEvent(0, 1000, "hello")}
	// Visible cap reached → capped regardless of queue.
	state := GroupThreadRoundState(events, []string{"a"}, "legacy-0", 2, 3, map[string]bool{}, 2)
	if state.Status != TurnCapped {
		t.Fatalf("cap = %q", state.Status)
	}
	// All held → held.
	state = GroupThreadRoundState(events, []string{"a"}, "legacy-0", 10, 3, map[string]bool{"a": true}, 0)
	if state.Status != TurnHeld {
		t.Fatalf("held = %q", state.Status)
	}
	// Failure consumes the queue slot without counting as visible.
	withFail := append(events,
		askCall(1, "c1", "a", "legacy-0", nil),
		askResultError(2, "c1", "boom"),
	)
	state = GroupThreadRoundState(withFail, []string{"a"}, "legacy-0", 10, 3, map[string]bool{}, 0)
	if state.LastOutcome != TurnFailed {
		t.Fatalf("failure outcome = %q", state.LastOutcome)
	}
}

func TestNextRoomDispatchEndToEnd(t *testing.T) {
	s := openTest(t)
	room := roomFixture(t, s, "Alpha", "Beta")
	items := roomItems(s)
	events := []roomEvent{userEvent(0, 1000, "hello room")}
	dispatch := NextRoomDispatch(items, room, events, 10, 3, "legacy-0")
	if dispatch == nil {
		t.Fatal("no dispatch for fresh input")
	}
	if dispatch.Protocol == nil || dispatch.Protocol.Phase != "normal" || dispatch.Protocol.Round != 0 {
		t.Fatalf("protocol = %+v", dispatch.Protocol)
	}
	first := dispatch.BotID
	// Complete the first speaker's turn → dispatch advances to the peer.
	callEvents := append(events,
		askCall(1, "c1", first, "legacy-0", map[string]any{"phase": "normal", "round": float64(0)}),
		askResult(2, "c1", "visible reply"),
	)
	next := NextRoomDispatch(items, room, callEvents, 10, 3, "legacy-0")
	if next == nil {
		t.Fatal("no second dispatch")
	}
	if next.BotID == first {
		t.Fatalf("same speaker twice: %q", next.BotID)
	}
}

func TestNextRoomDispatchHoldExclusion(t *testing.T) {
	s := openTest(t)
	room := roomFixture(t, s, "Alpha", "Beta")
	items := roomItems(s)
	alphaID := room.MemberBotIDs[0]
	events := []roomEvent{
		userEvent(0, 1000, fmt.Sprintf("@%s stop talking", items[0].Name)),
	}
	// The directive mentions alpha with a stop word — alpha is held; the
	// dispatch (if any) must never pick them. The room still has user input.
	holds := GroupHoldsFromEvents(events, items, room.MemberBotIDs, nil)
	if _, held := holds[alphaID]; !held {
		t.Fatalf("alpha not held: %+v", holds)
	}
	dispatch := NextRoomDispatch(items, room, events, 10, 3, "legacy-0")
	if dispatch != nil && dispatch.BotID == alphaID {
		t.Fatalf("held member dispatched: %+v", dispatch)
	}
	// Resume releases.
	resume := append(events, userEvent(1, 2000, fmt.Sprintf("@%s resume", items[0].Name)))
	holds = GroupHoldsFromEvents(resume, items, room.MemberBotIDs, nil)
	if _, held := holds[alphaID]; held {
		t.Fatalf("alpha still held after resume: %+v", holds)
	}
}

func TestAdmitGroupMemberResultOutcomes(t *testing.T) {
	// Wrong thread rejects.
	result := map[string]any{"data": map[string]any{"threadId": "tX"}, "text": "hello"}
	admission := AdmitGroupMemberResult(result, "legacy-0", 1, 1, false)
	if admission.Admitted || admission.Reason != "wrong-thread" {
		t.Fatalf("wrong thread = %+v", admission)
	}
	// Epoch bump without newer user input still commits.
	admission = AdmitGroupMemberResult(map[string]any{"text": "hello"}, "legacy-0", 1, 2, false)
	if !admission.Admitted {
		t.Fatalf("epoch bump without newer input = %+v", admission)
	}
	// Newer user input supersedes.
	admission = AdmitGroupMemberResult(map[string]any{"text": "hello"}, "legacy-0", 1, 2, true)
	if admission.Admitted || admission.Reason != "superseded-by-newer-user-entry" {
		t.Fatalf("superseded = %+v", admission)
	}
	// Late visible text is admitted as a reply but keeps the late flag.
	late := map[string]any{
		"data":   map[string]any{"status": "timed-out"},
		"text":   "late words",
		"thread": "legacy-0",
	}
	admission = AdmitGroupMemberResult(late, "legacy-0", 1, 1, false)
	if !admission.Admitted || admission.Status != TurnReplied || !admission.Late || admission.Outcome != TurnTimedOut {
		t.Fatalf("late = %+v", admission)
	}
}

func TestClassifyGroupTurnOutcome(t *testing.T) {
	if got := ClassifyGroupTurnOutcome(map[string]any{"error": map[string]any{"code": "MEMBER_TURN_TIMEOUT", "message": "timed out"}}); got != TurnTimedOut {
		t.Fatalf("timeout = %q", got)
	}
	if got := ClassifyGroupTurnOutcome(map[string]any{"text": "(pass)"}); got != TurnPass {
		t.Fatalf("pass = %q", got)
	}
	if got := ClassifyGroupTurnOutcome(map[string]any{"text": "real content"}); got != TurnReplied {
		t.Fatalf("replied = %q", got)
	}
	if got := ClassifyGroupTurnOutcome(map[string]any{"error": map[string]any{"message": "cancelled by user"}}); got != TurnCancelled {
		t.Fatalf("cancelled = %q", got)
	}
	// Explicit status wins even over visible text.
	if got := ClassifyGroupTurnOutcome(map[string]any{"status": "failed", "text": "some content"}); got != TurnFailed {
		t.Fatalf("explicit = %q", got)
	}
}

func roomMessageEvents(texts ...string) []roomEvent {
	events := []roomEvent{{"type": "turn/start", "seq": float64(0), "data": map[string]any{}}}
	seq := 1
	for _, text := range texts {
		callID := fmt.Sprintf("m%d", seq)
		events = append(events, roomEvent{
			"type": "tool/call", "seq": float64(seq),
			"data": map[string]any{"name": "send_room_message", "callId": callID, "arguments": map[string]any{"content": text}},
		})
		seq++
		payload, _ := json.Marshal(map[string]any{"content": text})
		events = append(events, roomEvent{
			"type": "tool/result", "seq": float64(seq),
			"data": map[string]any{
				"callId":  callID,
				"content": []any{map[string]any{"type": "text", "text": string(payload)}},
				"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": string(payload)}}, "source": map[string]any{"callId": callID}},
			},
		})
		seq++
	}
	return events
}

func TestIsRoomMemberTurnComplete(t *testing.T) {
	if IsRoomMemberTurnComplete(roomMessageEvents("pass-draft")) {
		t.Fatal("single visible message is not complete")
	}
	if !IsRoomMemberTurnComplete(roomMessageEvents("(pass)")) {
		t.Fatal("pass completes the turn")
	}
	if !IsRoomMemberTurnComplete(roomMessageEvents("one", "two")) {
		t.Fatal("delivery cap completes the turn")
	}
	deliveries := ExtractSendRoomDeliveries(roomMessageEvents("one", "two", "three"))
	if len(deliveries) != GroupMaxMessagesATurn {
		t.Fatalf("deliveries capped = %v", deliveries)
	}
}

func TestGroupMemberSessionIDRoundTrip(t *testing.T) {
	id := GroupMemberSessionID("session-room-abc", "bot-1")
	if !IsGroupMemberSession(id) {
		t.Fatalf("not recognized: %q", id)
	}
	room, bot, ok := GroupMemberSessionIdentity(id)
	if !ok || room != "session-room-abc" || bot != "bot-1" {
		t.Fatalf("decode = %q %q %v", room, bot, ok)
	}
	if _, _, ok := GroupMemberSessionIdentity("session-other"); ok {
		t.Fatal("foreign session decoded")
	}
}

func TestRoomRuntimeJournaledTransitions(t *testing.T) {
	s := openTest(t)
	room := roomFixture(t, s, "Alpha", "Beta")
	// Epoch starts at zero; in-flight claims journal atomically.
	if got := s.RoomEpoch(room.ID); got != 0 {
		t.Fatalf("epoch = %d", got)
	}
	flight := RoomInFlight{BotID: room.MemberBotIDs[0], ThreadID: "legacy-0", Epoch: 1}
	if err := s.BeginInFlight(room.ID, flight); err != nil {
		t.Fatalf("begin: %v", err)
	}
	// Same epoch double-claim refuses.
	if err := s.BeginInFlight(room.ID, flight); err == nil {
		t.Fatal("double claim accepted")
	}
	if err := s.SetMemberState(room.ID, room.MemberBotIDs[0], "running", "member-session", "legacy-0", nil); err != nil {
		t.Fatalf("set state: %v", err)
	}
	if err := s.EndInFlight(room.ID, room.MemberBotIDs[0], 1); err != nil {
		t.Fatalf("end: %v", err)
	}
	rt := s.RoomRuntimeState(room.ID)
	if rt.InFlight != nil {
		t.Fatalf("in-flight not released: %+v", rt.InFlight)
	}
	if rt.Members[room.MemberBotIDs[0]].Status != "running" {
		t.Fatalf("member state = %+v", rt.Members[room.MemberBotIDs[0]])
	}
	// Restart recovery: stranded in-flight becomes a failed member.
	if err := s.BeginInFlight(room.ID, flight); err != nil {
		t.Fatalf("begin 2: %v", err)
	}
	if err := s.ReconcileRoomRuntimes(); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	rt = s.RoomRuntimeState(room.ID)
	if rt.InFlight != nil {
		t.Fatal("in-flight survived reconcile")
	}
	if rt.Members[room.MemberBotIDs[0]].Status != "failed" {
		t.Fatalf("stranded member = %q", rt.Members[room.MemberBotIDs[0]].Status)
	}
}

func TestRoomDispatchService(t *testing.T) {
	s := openTest(t)
	room := roomFixture(t, s, "Alpha", "Beta")
	events := []map[string]any{userEvent(0, 1000, "hello")}
	reply, err := s.RoomDispatch(room.SessionID, events)
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if reply.Kind != "dispatch" || reply.BotID == "" {
		t.Fatalf("reply = %+v", reply)
	}
	if reply.Epoch != 1 {
		t.Fatalf("fresh thread epoch = %d", reply.Epoch)
	}
	if reply.Instruction == "" || !strings.Contains(reply.Instruction, "[Group chat:") {
		t.Fatalf("instruction = %q", reply.Instruction)
	}
	// A second dispatch on the same events keeps the epoch (attempts exist
	// only after a call lands — still no attempts here, so the bump repeats
	// exactly like the plugin: the epoch counter is monotonic).
	reply2, err := s.RoomDispatch(room.SessionID, events)
	if err != nil {
		t.Fatalf("dispatch 2: %v", err)
	}
	if reply2.Epoch < reply.Epoch {
		t.Fatalf("epoch regressed: %d < %d", reply2.Epoch, reply.Epoch)
	}
	// Non-room session passes through.
	pass, err := s.RoomDispatch("session-unrelated", events)
	if err != nil || pass.Kind != "pass" {
		t.Fatalf("pass = %+v %v", pass, err)
	}
}

func TestPrepareMemberTurnValidation(t *testing.T) {
	s := openTest(t)
	room := roomFixture(t, s, "Alpha", "Beta")
	events := []map[string]any{userEvent(0, 1000, "hello")}
	prepare := s.PrepareMemberTurn(room.SessionID, room.MemberBotIDs[0], "", "", nil, "/tmp/member", events)
	if !prepare.OK {
		t.Fatalf("prepare = %+v", prepare)
	}
	if prepare.MemberSessionID == "" || !IsGroupMemberSession(prepare.MemberSessionID) {
		t.Fatalf("member session = %q", prepare.MemberSessionID)
	}
	if prepare.Prompt == "" || !strings.Contains(prepare.Prompt, "[Group chat:") {
		t.Fatalf("fallback instruction missing: %q", prepare.Prompt)
	}
	if !strings.Contains(prepare.SystemPrompt, "send_room_message") {
		t.Fatalf("system prompt missing delivery rule: %q", prepare.SystemPrompt)
	}
	if len(prepare.DeniedTools) != len(GroupMemberDeniedTools) {
		t.Fatalf("denied = %v", prepare.DeniedTools)
	}
	// Non-member refuses.
	stranger := mustCreateBot(t, s, "Stranger")
	if got := s.PrepareMemberTurn(room.SessionID, stranger.ID, "", "", nil, "/tmp/x", events); got.OK {
		t.Fatalf("stranger admitted: %+v", got)
	}
	// 1:1 bot session refuses.
	bot := mustCreateBot(t, s, "Solo")
	if got := s.PrepareMemberTurn(bot.SessionID, room.MemberBotIDs[0], "", "", nil, "/tmp/x", events); got.OK {
		t.Fatalf("non-room admitted: %+v", got)
	}
}

func TestSettleMemberTurnReleasesInFlight(t *testing.T) {
	s := openTest(t)
	room := roomFixture(t, s, "Alpha", "Beta")
	botID := room.MemberBotIDs[0]
	if err := s.BeginInFlight(room.ID, RoomInFlight{BotID: botID, ThreadID: "legacy-0", Epoch: 2}); err != nil {
		t.Fatalf("begin: %v", err)
	}
	err := s.SettleMemberTurn(MemberTurnSettle{
		RoomID: room.ID, BotID: botID, ThreadID: "legacy-0", Epoch: 2, Status: "replied",
		MemberSessionID: GroupMemberSessionID(room.SessionID, botID),
	})
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	rt := s.RoomRuntimeState(room.ID)
	if rt.InFlight != nil {
		t.Fatal("in-flight not released by settle")
	}
	if rt.Members[botID].Status != "replied" {
		t.Fatalf("status = %q", rt.Members[botID].Status)
	}
}

func TestReconcileRoomHoldsCheckpoint(t *testing.T) {
	s := openTest(t)
	room := roomFixture(t, s, "Alpha", "Beta")
	items := s.Items()
	events := []roomEvent{userEvent(0, 1000, fmt.Sprintf("@%s stop", items[0].Name))}
	if err := s.ReconcileRoomHolds(room.ID, events); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	fresh, _ := s.Item(room.ID)
	if fresh.HoldCheckpoint.Version != 1 {
		t.Fatalf("checkpoint = %+v", fresh.HoldCheckpoint)
	}
	if _, held := fresh.HoldCheckpoint.Holds[room.MemberBotIDs[0]]; !held {
		t.Fatalf("holds = %+v", fresh.HoldCheckpoint.Holds)
	}
	// Idempotent: reprocessing the same events does not error or duplicate.
	if err := s.ReconcileRoomHolds(room.ID, events); err != nil {
		t.Fatalf("reconcile 2: %v", err)
	}
	fresh2, _ := s.Item(room.ID)
	if len(fresh2.HoldCheckpoint.ProcessedEventIDs) != len(fresh.HoldCheckpoint.ProcessedEventIDs) {
		t.Fatalf("processed ids grew: %+v", fresh2.HoldCheckpoint.ProcessedEventIDs)
	}
	// Resume clears.
	resume := append(events, userEvent(1, 2000, fmt.Sprintf("@%s resume", items[0].Name)))
	if err := s.ReconcileRoomHolds(room.ID, resume); err != nil {
		t.Fatalf("reconcile 3: %v", err)
	}
	fresh3, _ := s.Item(room.ID)
	if _, held := fresh3.HoldCheckpoint.Holds[room.MemberBotIDs[0]]; held {
		t.Fatalf("hold survived resume: %+v", fresh3.HoldCheckpoint.Holds)
	}
}
