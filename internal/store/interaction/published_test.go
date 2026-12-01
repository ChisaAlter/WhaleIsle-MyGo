package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/errcopy"
)

func publishedFixture() *Store {
	s := New()
	s.mu.Lock()
	s.pending = []Pending{
		{AgentID: "A", EventID: "approval", Event: EventApproval},
		{AgentID: "A", EventID: "question", Event: EventUserQuestions},
	}
	s.waiters["approval"] = make(chan dsh.EventResultOutcome, 1)
	s.unlockPublish()
	return s
}

func TestInteractionSnapshotSharedUntilWrite(t *testing.T) {
	s := publishedFixture()
	first := s.Snapshot()
	if first != s.Snapshot() {
		t.Fatal("unchanged state must hand out the same *Version")
	}
	if got := testing.AllocsPerRun(100, func() { s.Snapshot() }); got != 0 {
		t.Fatalf("Snapshot allocates %g per run", got)
	}
	// Questions outrank approvals; the order is computed once per publish.
	if p := first.Value.Pending; len(p) != 2 || p[0].EventID != "question" {
		t.Fatalf("published order: %+v", p)
	}
	// Read-only sections and the live draft channel publish nothing.
	s.QuestionsCanSubmit("question")
	s.QuestionCards()
	s.SnapshotForAgent("A")
	if s.Snapshot() != first {
		t.Fatal("a section that changed nothing published a new version")
	}
}

func TestInteractionWritePublishesAndSignals(t *testing.T) {
	s := publishedFixture()
	before := s.Snapshot()
	changed := s.Changed()
	s.SetAutoAllow(true)
	after := s.Snapshot()
	if after == before || after.Rev != before.Rev+1 || !after.Value.AutoAllow {
		t.Fatalf("SetAutoAllow did not publish Rev+1: %d -> %d", before.Rev, after.Rev)
	}
	select {
	case <-changed:
	default:
		t.Fatal("Changed channel did not close on publish")
	}
}

// Pending entries are edited in place through findPending; a version a
// reader holds keeps its values.
func TestInteractionPendingEditLeavesHeldVersion(t *testing.T) {
	s := publishedFixture()
	held := s.Snapshot()
	s.ResolveAllow("approval")
	for _, p := range held.Value.Pending {
		if p.Sending {
			t.Fatal("in-place pending edit reached a published version")
		}
	}
	sending := false
	for _, p := range s.Snapshot().Value.Pending {
		sending = sending || (p.EventID == "approval" && p.Sending)
	}
	if !sending {
		t.Fatal("pending edit was not published")
	}
}

func TestInteractionDeliveryFaultMapping(t *testing.T) {
	s := publishedFixture()
	s.ResolveAllow("approval")
	s.OnResult(dsh.EventResult{EventID: "approval"}, errors.New("dial tcp 127.0.0.1:1: connectex: connection refused"))
	var f = s.Snapshot().Value.Pending
	for _, p := range f {
		if p.EventID == "approval" {
			if p.Error == nil || p.Error.Cause != errcopy.CauseNetwork || p.Error.SentenceText() == "" {
				t.Fatalf("delivery failure not classified: %+v", p.Error)
			}
			return
		}
	}
	t.Fatal("failed delivery dropped the card")
}

func TestInteractionDraftMutationsPublishVersionAndNotify(t *testing.T) {
	s := New()
	var notified atomic.Int32
	s.Attach(func() { notified.Add(1) })
	s.mu.Lock()
	s.pending = []Pending{{AgentID: "A", EventID: "q1", CallID: "call-1", Event: EventUserQuestions}}
	s.waiters["q1"] = make(chan dsh.EventResultOutcome, 1)
	s.questionDrafts["q1"] = newDraftSession(userQuestionsRequest{
		CallID: "call-1",
		Questions: []userQuestionItem{
			{ID: "first", Question: "Pick", Options: []userQuestionOption{{Label: "A"}, {Label: "B"}}},
			{ID: "multi", Question: "Multi", MultiSelect: true, Options: []userQuestionOption{{Label: "X"}, {Label: "Y"}}},
		},
	})
	s.bumpDraftRevLocked()
	s.unlockPublish()

	assertAdvances := func(name string, mutate func()) {
		t.Helper()
		before := s.Snapshot()
		beforeDraft := s.DraftRevision()
		beforeNotify := notified.Load()
		changed := s.Changed()
		mutate()
		after := s.Snapshot()
		if after == before || after.Rev != before.Rev+1 {
			t.Fatalf("%s did not advance published Rev: %d -> %d", name, before.Rev, after.Rev)
		}
		if s.DraftRevision() != beforeDraft+1 {
			t.Fatalf("%s did not advance DraftRevision: %d -> %d", name, beforeDraft, s.DraftRevision())
		}
		select {
		case <-changed:
		default:
			t.Fatalf("%s did not close Changed()", name)
		}
		if notified.Load() <= beforeNotify {
			t.Fatalf("%s did not invoke notify callback", name)
		}
	}

	assertAdvances("SetQuestionSingleSelect", func() { s.SetQuestionSingleSelect("q1", "first", "B") })
	assertAdvances("SetQuestionCustom", func() { s.SetQuestionCustom("q1", "first", "custom text") })
	assertAdvances("SetQuestionOptionChecked", func() { s.SetQuestionOptionChecked("q1", "multi", "X", true) })
	assertAdvances("SetQuestionSkipped", func() { s.SetQuestionSkipped("q1", "first", true) })
	assertAdvances("NavigateQuestion", func() {
		if !s.NavigateQuestion("A", "q1", 1) {
			t.Fatal("NavigateQuestion returned false")
		}
	})
	assertAdvances("HideQuestion", func() { s.HideQuestion("q1") })
	assertAdvances("ReopenQuestion", func() { s.ReopenQuestion("q1") })

	// Pure reads and steady-frame no-op syncs must never publish a new version.
	stable := s.Snapshot()
	stableDraft := s.DraftRevision()
	_ = s.SnapshotForAgent("A")
	_ = s.PendingStatuses()
	_ = s.QuestionsCanSubmit("q1")
	_ = s.HasQuestionDrafts("A")
	_ = s.MatchesClient(nil)
	_ = s.ExportQuestionDrafts("owner")
	_ = s.ProjectedSidebarStatus("A", nil, nil)
	s.SyncQuestionHistory("A", nil, nil, nil, 0, 0)
	s.SyncQuestionHistory("A", nil, nil, nil, 0, 0)
	if s.Snapshot() != stable || s.DraftRevision() != stableDraft {
		t.Fatalf("read-only or no-op sync advanced version: rev %d->%d draft %d->%d",
			stable.Rev, s.Snapshot().Rev, stableDraft, s.DraftRevision())
	}

	// Changing question history publishes once; repeating the identical history does not.
	historyCall := json.RawMessage(`{"type":"tool/call","data":{"callId":"call-h","name":"ask_user_question","arguments":"{\"questions\":[{\"id\":\"q\",\"question\":\"Pick\",\"options\":[{\"label\":\"A\"}]}]}"}}`)
	historyResult := json.RawMessage(`{"type":"tool/result","data":{"message":{"toolCallId":"call-h","content":[{"type":"text","text":"{\"answers\":[{\"id\":\"q\",\"selected\":[\"A\"]}]}"}]}}}`)
	beforeHist := s.Snapshot()
	s.SyncQuestionHistory("A", []json.RawMessage{historyCall, historyResult}, nil, nil, 0, 0)
	afterHist := s.Snapshot()
	if afterHist == beforeHist || afterHist.Rev != beforeHist.Rev+1 {
		t.Fatalf("SyncQuestionHistory did not publish on entry change: %d -> %d", beforeHist.Rev, afterHist.Rev)
	}
	s.SyncQuestionHistory("A", []json.RawMessage{historyCall, historyResult}, nil, nil, 0, 0)
	if s.Snapshot() != afterHist {
		t.Fatal("steady-frame identical SyncQuestionHistory published a redundant version")
	}
}

func TestSnapshotForAgentCachesPerRevisionAndOverlaysLiveWait(t *testing.T) {
	s := New()
	s.mu.Lock()
	s.pending = []Pending{{AgentID: "A", EventID: "q1", CallID: "call-1", Event: EventUserQuestions}}
	s.waiters["q1"] = make(chan dsh.EventResultOutcome, 1)
	s.questionDrafts["q1"] = newDraftSession(userQuestionsRequest{
		CallID: "call-1",
		Questions: []userQuestionItem{
			{
				ID:       "first",
				Question: "Pick an option",
				Options: []userQuestionOption{
					{Label: "Alpha (Recommended)", Description: "Default choice"},
					{Label: "Beta", Description: "Other choice"},
				},
			},
		},
	})
	s.bumpDraftRevLocked()
	s.unlockPublish()

	// PendingStatuses comes from the published snapshot with zero allocations.
	if got := s.PendingStatuses(); got["A"] != "question" {
		t.Fatalf("PendingStatuses = %v, want A=question", got)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = s.PendingStatuses() }); allocs != 0 {
		t.Fatalf("PendingStatuses allocated %g per run, want 0", allocs)
	}

	// First SnapshotForAgent materializes the projection once; steady-frame
	// reads hit the per-revision cache without rebuilding.
	first := s.SnapshotForAgent("A")
	if builds := s.AgentProjectionBuilds(); builds != 1 {
		t.Fatalf("initial builds = %d, want 1", builds)
	}
	card := first.QuestionCards["q1"]
	if len(card.Rows) != 1 || len(card.Rows[0].Recommended) != 2 || !card.Rows[0].Recommended[0] || card.Rows[0].Recommended[1] {
		t.Fatalf("precomputed static rows mismatch: %+v", card.Rows)
	}
	for range 10 {
		again := s.SnapshotForAgent("A")
		if again.QuestionCards["q1"].Rows[0].Selected[0] != "Alpha (Recommended)" {
			t.Fatalf("cached selection mismatch: %+v", again.QuestionCards["q1"].Rows[0])
		}
	}
	if builds := s.AgentProjectionBuilds(); builds != 1 {
		t.Fatalf("steady-frame SnapshotForAgent rebuilt projection: builds=%d, want 1", builds)
	}

	// Mutating draft state advances the revision and rebuilds exactly once.
	s.SetQuestionSingleSelect("q1", "first", "Beta")
	updated := s.SnapshotForAgent("A")
	if updated.QuestionCards["q1"].Rows[0].Selected[0] != "Beta" {
		t.Fatalf("updated selection = %+v, want Beta", updated.QuestionCards["q1"].Rows[0].Selected)
	}
	for range 10 {
		_ = s.SnapshotForAgent("A")
	}
	if builds := s.AgentProjectionBuilds(); builds != 2 {
		t.Fatalf("post-mutation builds = %d, want 2", builds)
	}

	// An active countdown on an unedited card overlays only live wait time while
	// still hitting the cached per-revision projection (no extra rebuilds).
	s.mu.Lock()
	s.pending = append(s.pending, Pending{AgentID: "A", EventID: "q2", CallID: "call-2", Event: EventUserQuestions})
	s.waiters["q2"] = make(chan dsh.EventResultOutcome, 1)
	s.questionDrafts["q2"] = newDraftSession(userQuestionsRequest{
		CallID:    "call-2",
		Questions: []userQuestionItem{{ID: "second", Question: "Timed", Options: []userQuestionOption{{Label: "Yes"}}}},
	})
	s.bumpDraftRevLocked()
	s.unlockPublish()

	waitCtx, cancelWait := context.WithCancel(context.Background())
	defer cancelWait()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runQuestionWait(waitCtx, "A", "call-2", "q2", 3*time.Second)
	}()
	awaitQuestionFixture(t, func() bool {
		w := s.SnapshotForAgent("A").QuestionCards["q2"].Wait
		return w != nil && w.Running
	})
	buildsWithWait := s.AgentProjectionBuilds()
	w1 := s.SnapshotForAgent("A").QuestionCards["q2"].Wait
	time.Sleep(25 * time.Millisecond)
	w2 := s.SnapshotForAgent("A").QuestionCards["q2"].Wait
	if w1 == nil || w2 == nil || w2.RemainingMs >= w1.RemainingMs {
		t.Fatalf("live wait clock did not advance across cached reads: w1=%+v w2=%+v", w1, w2)
	}
	if got := s.AgentProjectionBuilds(); got != buildsWithWait {
		t.Fatalf("live wait overlay caused full projection rebuild: %d -> %d", buildsWithWait, got)
	}
	cancelWait()
	<-done
}

func TestSyncProjectedQuestionsDeduplicatesSteadyFrameParses(t *testing.T) {
	s := New()
	s.SyncProjectedQuestions("A", continuedFixture, emptyInboxFixture, 10, 10)
	if parses := s.ProjectedQuestionParses(); parses != 2 {
		t.Fatalf("initial parses = %d, want 2", parses)
	}
	stableVer := s.Snapshot()
	for range 20 {
		s.SyncProjectedQuestions("A", continuedFixture, emptyInboxFixture, 10, 10)
	}
	if parses := s.ProjectedQuestionParses(); parses != 2 {
		t.Fatalf("steady-frame identical sync re-parsed JSON: parses=%d, want 2", parses)
	}
	if s.Snapshot() != stableVer {
		t.Fatal("steady-frame identical SyncProjectedQuestions published a new version")
	}

	// Identical payload at a strictly newer sequence must advance the watermark
	// and reconcile (unblocking discarded submissions) without re-parsing JSON.
	s.mu.Lock()
	s.questionAgentLocked("A").submitted["call-1"] = submittedQuestion{asOfSeq: 10}
	s.reconcileProjectedQuestionsLocked("A")
	s.unlockPublish()
	if len(s.SnapshotForAgent("A").Pending) != 0 {
		t.Fatal("submitted fence did not suppress card before reconnect")
	}
	s.SyncProjectedQuestions("A", continuedFixture, emptyInboxFixture, 20, 20)
	if parses := s.ProjectedQuestionParses(); parses != 2 {
		t.Fatalf("identical payload at newer seq re-parsed JSON: parses=%d, want 2", parses)
	}
	if len(s.SnapshotForAgent("A").Pending) != 1 {
		t.Fatal("newer seq with identical payload did not reconcile discarded submission")
	}

	// Changing only questions parses only questions (not unchanged inbox).
	settled := json.RawMessage(`{"active":[],"settled":[{"callId":"call-1"}]}`)
	s.SyncProjectedQuestions("A", settled, emptyInboxFixture, 21, 21)
	if parses := s.ProjectedQuestionParses(); parses != 3 {
		t.Fatalf("changed questions with unchanged inbox parsed %d times, want 3", parses)
	}
	if len(s.SnapshotForAgent("A").Pending) != 0 {
		t.Fatal("settled projection did not remove card")
	}
}
