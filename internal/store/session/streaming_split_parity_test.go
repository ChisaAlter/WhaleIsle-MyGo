package session

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestStreamingSplitParityInlinePendingAndEdit(t *testing.T) {
	setupStore := func(split bool) *Store {
		s := benchmarkStore(24)
		s.messages = append(s.messages, Message{
			ID:          "user-editable",
			Seq:         float64(len(s.messages) + 1),
			Role:        "user",
			Kind:        MessageKindText,
			TurnOpening: true,
			Body:        "edit me",
		})
		s.messages = append(s.messages, streamingRow())
		s.assistantStream.active = &assistantStreamAttempt{AttemptID: "split-parity", Turn: 1, Step: 1}
		s.SetStreamingSplitEnabled(split)
		return s
	}

	flatStore := setupStore(false)
	splitStore := setupStore(true)

	// 1. Add an inline pending submission and verify parity.
	addPending := func(s *Store) {
		s.mu.Lock()
		target := &ComposerTarget{
			SessionID:        s.selectedID,
			store:            s,
			client:           s.client,
			epoch:            s.composerHostGeneration,
			followGeneration: s.followGeneration,
		}
		if s.composerPending == nil {
			s.composerPending = make(map[string]*composerPending)
		}
		s.composerPending["req-inline-1"] = &composerPending{
			PendingSubmission: PendingSubmission{
				RequestID: "req-inline-1",
				SessionID: s.selectedID,
				Text:      "follow-up prompt",
				Placement: "transcript",
				Order:     1,
			},
			target: target,
		}
		s.invalidateViewLocked()
		s.mu.Unlock()
	}
	addPending(flatStore)
	addPending(splitStore)

	assertViewsEqual := func(label string, flat, split ViewState) {
		t.Helper()
		if len(split.DurableMessages) == 0 && len(split.StreamingTail) == 0 {
			t.Fatalf("%s: expected split view to populate DurableMessages/StreamingTail", label)
		}
		if split.MessageCount() != flat.MessageCount() {
			t.Fatalf("%s: MessageCount split=%d flat=%d", label, split.MessageCount(), flat.MessageCount())
		}
		for i := 0; i < flat.MessageCount(); i++ {
			fm, sm := flat.MessageAt(i), split.MessageAt(i)
			if sm.ID != fm.ID || sm.Kind != fm.Kind || sm.Role != fm.Role || sm.Body != fm.Body || sm.Seq != fm.Seq {
				t.Fatalf("%s: mismatch at %d: split=(%q,%q,%q,%q,%v) flat=(%q,%q,%q,%q,%v)",
					label, i, sm.ID, sm.Kind, sm.Role, sm.Body, sm.Seq, fm.ID, fm.Kind, fm.Role, fm.Body, fm.Seq)
			}
		}
		if split.HasConversationContent() != flat.HasConversationContent() {
			t.Fatalf("%s: HasConversationContent split=%v flat=%v", label, split.HasConversationContent(), flat.HasConversationContent())
		}
		flatEditSeq := LatestEditableMessageView(flat)
		splitEditSeq := LatestEditableMessageView(split)
		if splitEditSeq != flatEditSeq || flatEditSeq <= 0 {
			t.Fatalf("%s: LatestEditableMessageView split=%v flat=%v", label, splitEditSeq, flatEditSeq)
		}
		if CanEditMessage(split, splitEditSeq) != CanEditMessage(flat, flatEditSeq) {
			t.Fatalf("%s: CanEditMessage split=%v flat=%v", label, CanEditMessage(split, splitEditSeq), CanEditMessage(flat, flatEditSeq))
		}
		if !split.DurableHistoryProjectionKey().Valid() {
			t.Fatalf("%s: expected valid DurableHistoryProjectionKey in split mode", label)
		}
		var flatMemo, splitMemo HistoryDerivedMemo
		ft, fd, fs := flatMemo.RecordedPerformance(flat)
		st, sd, ss := splitMemo.RecordedPerformance(split)
		if st != ft || sd != fd || ss != fs {
			t.Fatalf("%s: RecordedPerformance split=(%v,%v,%d) flat=(%v,%v,%d)", label, st, sd, ss, ft, fd, fs)
		}
		fc := flatMemo.ScheduleCards(flat)
		sc := splitMemo.ScheduleCards(split)
		if len(sc) != len(fc) {
			t.Fatalf("%s: ScheduleCards len split=%d flat=%d", label, len(sc), len(fc))
		}
	}

	flat1 := flatStore.Snapshot()
	split1 := splitStore.Snapshot()
	assertViewsEqual("initial-inline-pending", flat1, split1)
	if last := split1.MessageAt(split1.MessageCount() - 1); last.ID != "pending:req-inline-1" {
		t.Fatalf("expected inline pending submission at end of split tail, got %q", last.ID)
	}

	// 2. Trigger a state-only (!msgProjChanged) revision and confirm pending
	// submission is neither duplicated nor lost.
	bumpState := func(s *Store) {
		s.mu.Lock()
		s.lastAction = "state-only-update"
		s.invalidateViewLocked()
		s.mu.Unlock()
	}
	bumpState(flatStore)
	bumpState(splitStore)
	assertViewsEqual("state-only-revision", flatStore.Snapshot(), splitStore.Snapshot())

	// 3. Clear the pending submission and confirm it disappears cleanly.
	clearPending := func(s *Store) {
		s.mu.Lock()
		s.composerPending = nil
		s.invalidateViewLocked()
		s.mu.Unlock()
	}
	clearPending(flatStore)
	clearPending(splitStore)
	assertViewsEqual("cleared-inline-pending", flatStore.Snapshot(), splitStore.Snapshot())
}

func TestCloneFramePassViewSharesDurableMessages(t *testing.T) {
	durable := make([]Message, 256, 512)
	for i := range durable {
		durable[i] = Message{ID: "m", Seq: float64(i + 1), Role: "user", Kind: MessageKindText, Body: "hello"}
	}
	tail := []Message{{ID: "live", Role: "assistant", Kind: MessageKindText, Streaming: true, Body: "partial"}}
	in := ViewState{
		DurableMessages:           durable,
		StreamingTail:             tail,
		DurableTrajectoryMessages: durable,
		StreamingTrajectoryTail:   tail,
	}

	out := cloneFramePassView(in)
	if &out.DurableMessages[0] != &in.DurableMessages[0] {
		t.Fatal("cloneFramePassView allocated a new backing array for DurableMessages")
	}
	if cap(out.DurableMessages) != len(out.DurableMessages) {
		t.Fatalf("DurableMessages capacity not capped: cap=%d len=%d", cap(out.DurableMessages), len(out.DurableMessages))
	}
	if &out.DurableTrajectoryMessages[0] != &in.DurableTrajectoryMessages[0] {
		t.Fatal("cloneFramePassView allocated a new backing array for DurableTrajectoryMessages")
	}
	if cap(out.DurableTrajectoryMessages) != len(out.DurableTrajectoryMessages) {
		t.Fatalf("DurableTrajectoryMessages capacity not capped: cap=%d len=%d", cap(out.DurableTrajectoryMessages), len(out.DurableTrajectoryMessages))
	}
	if &out.StreamingTail[0] == &in.StreamingTail[0] {
		t.Fatal("cloneFramePassView should still separate StreamingTail across handles")
	}

	// Verify two frame handles on the same split-mode store revision share
	// DurableMessages without allocating a backing copy.
	s := benchmarkStore(500)
	s.messages = append(s.messages, streamingRow())
	s.assistantStream.active = &assistantStreamAttempt{AttemptID: "frame-pass-share", Turn: 1, Step: 1}
	s.SetStreamingSplitEnabled(true)

	f1 := s.BeginFrame()
	defer f1.EndFrame()
	f2 := s.BeginFrame()
	defer f2.EndFrame()
	v1 := f1.Snapshot()
	v2 := f2.Snapshot()
	if len(v1.DurableMessages) == 0 || len(v2.DurableMessages) == 0 {
		t.Fatalf("expected non-empty DurableMessages, got %d and %d", len(v1.DurableMessages), len(v2.DurableMessages))
	}
	if &v1.DurableMessages[0] != &v2.DurableMessages[0] {
		t.Fatal("second frame handle copied DurableMessages instead of sharing the immutable prefix")
	}
	if cap(v2.DurableMessages) != len(v2.DurableMessages) {
		t.Fatalf("second frame handle DurableMessages not capacity-capped: cap=%d len=%d", cap(v2.DurableMessages), len(v2.DurableMessages))
	}
}

func assertFullSplitParity(t *testing.T, label string, flat, split ViewState) {
	t.Helper()
	if split.MessageCount() != flat.MessageCount() {
		t.Fatalf("%s: MessageCount split=%d flat=%d", label, split.MessageCount(), flat.MessageCount())
	}
	flatAll := flat.FlatMessages()
	splitAll := split.FlatMessages()
	if len(splitAll) != len(flatAll) {
		t.Fatalf("%s: FlatMessages len split=%d flat=%d", label, len(splitAll), len(flatAll))
	}
	for i := 0; i < flat.MessageCount(); i++ {
		fm, sm := flat.MessageAt(i), split.MessageAt(i)
		if !reflect.DeepEqual(sm, fm) {
			t.Fatalf("%s: MessageAt(%d) mismatch\nsplit=%+v\nflat =%+v", label, i, sm, fm)
		}
		if !reflect.DeepEqual(splitAll[i], flatAll[i]) {
			t.Fatalf("%s: FlatMessages[%d] mismatch\nsplit=%+v\nflat =%+v", label, i, splitAll[i], flatAll[i])
		}
	}
	if split.TrajectoryMessageCount() != flat.TrajectoryMessageCount() {
		t.Fatalf("%s: TrajectoryMessageCount split=%d flat=%d", label, split.TrajectoryMessageCount(), flat.TrajectoryMessageCount())
	}
	for i := 0; i < flat.TrajectoryMessageCount(); i++ {
		ft, st := flat.TrajectoryMessageAt(i), split.TrajectoryMessageAt(i)
		if !reflect.DeepEqual(st, ft) {
			t.Fatalf("%s: TrajectoryMessageAt(%d) mismatch\nsplit=%+v\nflat =%+v", label, i, st, ft)
		}
	}
	var flatMemo, splitMemo HistoryDerivedMemo
	ft, fd, fs := flatMemo.RecordedPerformance(flat)
	st, sd, ss := splitMemo.RecordedPerformance(split)
	if st != ft || sd != fd || ss != fs {
		t.Fatalf("%s: RecordedPerformance split=(%v,%v,%d) flat=(%v,%v,%d)", label, st, sd, ss, ft, fd, fs)
	}
	fc := flatMemo.ScheduleCards(flat)
	sc := splitMemo.ScheduleCards(split)
	if !reflect.DeepEqual(sc, fc) {
		t.Fatalf("%s: ScheduleCards mismatch\nsplit=%+v\nflat =%+v", label, sc, fc)
	}
}

func TestStreamingSplitParitySystemPromptAndRequestHeader(t *testing.T) {
	build := func(split bool) *Store {
		s := benchmarkStore(30)
		// Prefix system prompt + request header (within durable seq range)
		s.trajectoryBoundaries[2.5] = json.RawMessage(`{"type":"system/message","seq":2.5,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"Prefix system rules"}]}}}`)
		s.trajectoryBoundaries[3.5] = json.RawMessage(`{"type":"request/header","seq":3.5,"data":{"turn":1,"step":1,"reason":"initial"}}`)
		// Tail system prompt (beyond max durable seq=30)
		s.trajectoryBoundaries[50] = json.RawMessage(`{"type":"system/message","seq":50,"surfaceOp":"append","data":{"turn":4,"step":1,"message":{"content":[{"type":"text","text":"Tail system update"}]}}}`)
		s.messages = append(s.messages, streamingRow())
		s.assistantStream.active = &assistantStreamAttempt{AttemptID: "sp-parity", Turn: 4, Step: 1, StartedAfterSeq: 30}
		s.SetStreamingSplitEnabled(split)
		return s
	}
	flatStore := build(false)
	splitStore := build(true)

	assertFullSplitParity(t, "system-prompt-prefix-and-tail-initial", flatStore.Snapshot(), splitStore.Snapshot())

	streamTick(flatStore)
	streamTick(splitStore)
	assertFullSplitParity(t, "system-prompt-prefix-and-tail-tick", flatStore.Snapshot(), splitStore.Snapshot())

	// Also verify prefix-only system prompt enables trajMatchesChat sharing.
	prefixOnly := func(split bool) *Store {
		s := benchmarkStore(30)
		s.trajectoryBoundaries[2.5] = json.RawMessage(`{"type":"system/message","seq":2.5,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"Prefix only"}]}}}`)
		s.trajectoryBoundaries[3.5] = json.RawMessage(`{"type":"request/header","seq":3.5,"data":{"turn":1,"step":1,"reason":"initial"}}`)
		s.messages = append(s.messages, streamingRow())
		s.assistantStream.active = &assistantStreamAttempt{AttemptID: "sp-prefix", Turn: 4, Step: 1, StartedAfterSeq: 30}
		s.SetStreamingSplitEnabled(split)
		return s
	}
	fOnly := prefixOnly(false)
	sOnly := prefixOnly(true)
	fSnap := fOnly.Snapshot()
	sSnap := sOnly.Snapshot()
	assertFullSplitParity(t, "system-prompt-prefix-only", fSnap, sSnap)

	frame := sOnly.BeginFrame()
	defer frame.EndFrame()
	v1 := frame.Snapshot()
	if len(v1.DurableMessages) == 0 || len(v1.DurableTrajectoryMessages) == 0 {
		t.Fatalf("expected non-empty durable slices, got chat=%d traj=%d", len(v1.DurableMessages), len(v1.DurableTrajectoryMessages))
	}
	if &v1.DurableMessages[0] != &v1.DurableTrajectoryMessages[0] {
		t.Fatal("expected trajMatchesChat to share DurableMessages with DurableTrajectoryMessages when only prefix system prompt exists")
	}
}

func TestStreamingSplitParityAllBoundariesPreparingAndPending(t *testing.T) {
	build := func(split bool) *Store {
		s := benchmarkStore(30)
		// Prefix & tail system prompt
		s.trajectoryBoundaries[2.5] = json.RawMessage(`{"type":"system/message","seq":2.5,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"Prefix prompt"}]}}}`)
		s.trajectoryBoundaries[55] = json.RawMessage(`{"type":"system/message","seq":55,"surfaceOp":"append","data":{"turn":4,"step":1,"message":{"content":[{"type":"text","text":"Tail prompt"}]}}}`)
		// Prefix & tail retry
		s.trajectoryBoundaries[10.5] = json.RawMessage(`{"type":"llm/retry","seq":10.5,"data":{"turn":1,"step":2,"retryId":"r-pre","retry":1,"maxRetries":3,"mode":"backoff","delayMs":500}}`)
		s.trajectoryBoundaries[52] = json.RawMessage(`{"type":"llm/retry","seq":52,"data":{"turn":4,"step":1,"retryId":"r-tail","retry":1,"maxRetries":3,"mode":"backoff","delayMs":500}}`)
		// Unmapped compaction
		s.trajectoryBoundaries[40] = json.RawMessage(`{"type":"compaction/start","seq":40,"time":4000,"data":{"compactionId":"cmp-unmapped-1"}}`)
		s.trajectoryBoundaries[41] = json.RawMessage(`{"type":"compaction/end","seq":41,"time":4100,"data":{"compactionId":"cmp-unmapped-1"}}`)
		// Streaming row + preparing tool
		s.messages = append(s.messages, streamingRow())
		a := &assistantStreamAttempt{AttemptID: "all-bounds", Turn: 4, Step: 1, StartedAfterSeq: 30}
		foldToolPreparingChunk(&a.tools, json.RawMessage(`{"type":"tool-call-delta","index":0,"id":"prep-1","name":"read","argumentsDelta":"{\"path\":\"a.go\"}"}`), 4200)
		s.assistantStream.active = a
		// Inline pending composer submission
		s.composerPending = map[string]*composerPending{
			"req-all-1": {
				PendingSubmission: PendingSubmission{
					RequestID: "req-all-1",
					SessionID: s.selectedID,
					Text:      "queued inline",
					Placement: "transcript",
					Order:     1,
				},
				target: &ComposerTarget{
					SessionID:        s.selectedID,
					store:            s,
					client:           s.client,
					epoch:            s.composerHostGeneration,
					followGeneration: s.followGeneration,
				},
			},
		}
		s.SetStreamingSplitEnabled(split)
		return s
	}
	flatStore := build(false)
	splitStore := build(true)

	assertFullSplitParity(t, "all-boundaries-initial", flatStore.Snapshot(), splitStore.Snapshot())

	// Verify split trajectory output (with retry rows, trajMatchesChat is false,
	// yet DurableTrajectoryMessages should still be populated and zero-copy shared).
	frame := splitStore.BeginFrame()
	defer frame.EndFrame()
	v1 := frame.Snapshot()
	if len(v1.DurableMessages) == 0 || len(v1.DurableTrajectoryMessages) == 0 {
		t.Fatalf("expected split durable slices, got chat=%d traj=%d", len(v1.DurableMessages), len(v1.DurableTrajectoryMessages))
	}
	if cap(v1.DurableMessages) != len(v1.DurableMessages) || cap(v1.DurableTrajectoryMessages) != len(v1.DurableTrajectoryMessages) {
		t.Fatalf("durable slices not capacity-capped: chat=(%d/%d) traj=(%d/%d)",
			len(v1.DurableMessages), cap(v1.DurableMessages),
			len(v1.DurableTrajectoryMessages), cap(v1.DurableTrajectoryMessages))
	}

	streamTick(flatStore)
	streamTick(splitStore)
	v2 := frame.Snapshot()
	assertFullSplitParity(t, "all-boundaries-after-tick", flatStore.Snapshot(), splitStore.Snapshot())
	if &v1.DurableMessages[0] != &v2.DurableMessages[0] {
		t.Fatal("DurableMessages backing array changed across streaming ticks with boundaries")
	}
	if &v1.DurableTrajectoryMessages[0] != &v2.DurableTrajectoryMessages[0] {
		t.Fatal("DurableTrajectoryMessages backing array changed across streaming ticks with retry boundary")
	}
}

func TestStreamingSplitParityLivePatchAndMemoStability(t *testing.T) {
	build := func(split bool) (*Store, *assistantStreamAttempt) {
		s := benchmarkStore(36)
		// Add system prompt + retry so durableDisplayStepIndices remapping is exercised.
		s.trajectoryBoundaries[2.5] = json.RawMessage(`{"type":"system/message","seq":2.5,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"Live patch prompt"}]}}}`)
		s.trajectoryBoundaries[5.5] = json.RawMessage(`{"type":"llm/retry","seq":5.5,"data":{"turn":1,"step":2,"retryId":"r-lp","retry":1,"maxRetries":2,"mode":"backoff","delayMs":100}}`)
		// Active attempt hits an existing durable step (turn=1, step=2 in benchmarkStore).
		live := streamingRow()
		s.messages = append(s.messages, live)
		a := &assistantStreamAttempt{
			AttemptID:       "live-patch",
			Turn:            1,
			Step:            2,
			StartedAfterSeq: 36,
			rows:            map[int]string{0: live.ID},
		}
		s.assistantStream.active = a
		s.SetStreamingSplitEnabled(split)
		return s, a
	}
	flatStore, flatAttempt := build(false)
	splitStore, splitAttempt := build(true)

	// Phase 1: before first token arrives (FirstTokenAt == nil).
	assertFullSplitParity(t, "live-patch-before-first-token", flatStore.Snapshot(), splitStore.Snapshot())

	frame := splitStore.BeginFrame()
	defer frame.EndFrame()
	vBefore := frame.Snapshot()
	keyBefore := vBefore.DurableHistoryProjectionKey()

	// Phase 2: first token sets FirstTokenAt -> live patch triggers once.
	ft := float64(98765)
	flatStore.mu.Lock()
	flatAttempt.trajectoryFirstToken = &ft
	flatStore.messages[len(flatStore.messages)-1].Body += "a"
	flatStore.invalidateViewLocked()
	flatStore.mu.Unlock()

	splitStore.mu.Lock()
	splitAttempt.trajectoryFirstToken = &ft
	splitStore.messages[len(splitStore.messages)-1].Body += "a"
	splitStore.invalidateViewLocked()
	splitStore.mu.Unlock()

	vFirst := frame.Snapshot()
	assertFullSplitParity(t, "live-patch-first-token", flatStore.Snapshot(), splitStore.Snapshot())
	keyFirst := vFirst.DurableHistoryProjectionKey()
	if keyFirst == keyBefore {
		t.Fatal("expected DurableHistoryProjectionKey to change when FirstTokenAt first patched durable rows")
	}
	if cap(vFirst.DurableMessages) != len(vFirst.DurableMessages) {
		t.Fatalf("patched DurableMessages not capacity-capped: cap=%d len=%d", cap(vFirst.DurableMessages), len(vFirst.DurableMessages))
	}

	// Phase 3: subsequent streaming tokens with unchanged FirstTokenAt -> zero-copy reuse & memo hit.
	streamTick(flatStore)
	streamTick(splitStore)
	vNext := frame.Snapshot()
	assertFullSplitParity(t, "live-patch-steady-tick", flatStore.Snapshot(), splitStore.Snapshot())
	if &vFirst.DurableMessages[0] != &vNext.DurableMessages[0] {
		t.Fatal("steady-state live patch reallocated DurableMessages instead of sharing cached patched prefix")
	}
	if vFirst.DurableHistoryProjectionKey() != vNext.DurableHistoryProjectionKey() {
		t.Fatal("steady-state live patch invalidated DurableHistoryProjectionKey / HistoryDerivedMemo")
	}
	if &vFirst.DurableTrajectoryMessages[0] != &vNext.DurableTrajectoryMessages[0] {
		t.Fatal("steady-state live patch reallocated DurableTrajectoryMessages")
	}

	// Phase 4: active attempt clears without durable rebuild -> switches back cleanly.
	flatStore.mu.Lock()
	flatStore.assistantStream.active = nil
	flatStore.invalidateViewLocked()
	flatStore.mu.Unlock()

	splitStore.mu.Lock()
	splitStore.assistantStream.active = nil
	splitStore.invalidateViewLocked()
	splitStore.mu.Unlock()

	vCleared := frame.Snapshot()
	assertFullSplitParity(t, "live-patch-cleared", flatStore.Snapshot(), splitStore.Snapshot())
	if vCleared.DurableHistoryProjectionKey() == keyFirst {
		t.Fatal("expected DurableHistoryProjectionKey to change when live patch reverted to base durable prefix")
	}
}

func TestStreamingSplitParityIncrementalAppendAndSessionSwitch(t *testing.T) {
	splitStore := benchmarkStore(40)
	splitStore.trajectoryBoundaries[2.5] = json.RawMessage(`{"type":"system/message","seq":2.5,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"Initial rules"}]}}}`)
	splitStore.SetStreamingSplitEnabled(true)

	flatSnapshotOf := func(src *Store) ViewState {
		src.mu.Lock()
		msgs := cloneMessages(src.messages)
		bounds := cloneRawBoundaryMap(src.trajectoryBoundaries)
		selected := src.selectedID
		src.mu.Unlock()
		flat := &Store{
			selectedID:           selected,
			messages:             msgs,
			trajectoryBoundaries: bounds,
		}
		flat.SetStreamingSplitEnabled(false)
		return flat.Snapshot()
	}

	assertFullSplitParity(t, "inc-initial", flatSnapshotOf(splitStore), splitStore.Snapshot())

	events := []string{
		`{"type":"turn/start","seq":41,"time":5000,"data":{"turn":10}}`,
		`{"type":"step/start","seq":42,"time":5005,"data":{"turn":10,"step":1}}`,
		`{"type":"tool/call","seq":43,"time":5010,"data":{"turn":10,"step":1,"callId":"c-inc-1","name":"read"}}`,
		`{"type":"llm/retry","seq":44,"time":5020,"data":{"turn":10,"step":1,"retryId":"r-inc-1","retry":1,"maxRetries":2,"mode":"backoff","delayMs":200}}`,
		`{"type":"tool/result","seq":45,"time":5050,"data":{"message":{"source":{"callId":"c-inc-1"},"content":[{"type":"text","text":"ok"}]}}}`,
		`{"type":"system/message","seq":46,"surfaceOp":"append","data":{"turn":10,"step":1,"message":{"content":[{"type":"text","text":"Appended system prompt"}]}}}`,
		`{"type":"assistant/message","seq":47,"time":5080,"data":{"turn":10,"step":1,"message":{"content":[{"type":"text","text":"done"}]}}}`,
		`{"type":"step/end","seq":48,"time":5090,"data":{"turn":10,"step":1}}`,
		`{"type":"turn/end","seq":49,"time":5100,"data":{"turn":10}}`,
	}
	for i, raw := range events {
		splitStore.applyPersistenceEvent(json.RawMessage(raw))
		assertFullSplitParity(t, fmt.Sprintf("inc-event-%d", i), flatSnapshotOf(splitStore), splitStore.Snapshot())
	}

	// Session switch clears all caches cleanly.
	splitStore.Select("other-session")
	assertFullSplitParity(t, "after-session-switch", flatSnapshotOf(splitStore), splitStore.Snapshot())
}
