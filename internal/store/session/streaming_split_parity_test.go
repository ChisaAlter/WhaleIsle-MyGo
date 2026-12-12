package session

import (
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
