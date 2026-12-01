package session

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

func TestNextPromptManagedPresentationListControlAndClear(t *testing.T) {
	s := New()
	s.selectedID = "a"
	managed := json.RawMessage(`{"sessionListMetadata":{"blank":false,"presentation":{"owner":"plugin","title":"Owned","composer":"managed"}}}`)
	ordinary := json.RawMessage(`{"sessionListMetadata":{"blank":false}}`)
	rows := []api.SessionListValueItemsItem{{SessionId: "a", AgentAvailable: true, Projections: &api.SessionListValueItemsItemProjections{Kind: "cached", AsOfSeq: 1, Values: projectionValues(t, string(managed))}}, {SessionId: "b", AgentAvailable: true}}
	s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://presentation.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/session/list" {
			return nil, fmt.Errorf("unexpected method %s", r.URL.Path)
		}
		return composerRegressionReply(r, api.SessionListValue{Items: rows})
	})}}
	refresh := func() {
		s.mu.Lock()
		client, generation := s.beginListRefreshLocked()
		s.mu.Unlock()
		s.runRefreshList(context.Background(), client, generation)
	}
	assertManaged := func(id string, want bool) {
		t.Helper()
		for _, item := range s.Snapshot().Items {
			if item.SessionID == id {
				got := item.Presentation != nil && item.Presentation.Composer == "managed"
				if got != want {
					t.Fatalf("%s managed=%v, want %v: %+v", id, got, want, item.Presentation)
				}
				return
			}
		}
		t.Fatalf("missing Session %s", id)
	}
	refresh()
	assertManaged("a", true)
	// This is the source's sessionListMetadata projection, not a guessed field
	// on session/list itself. Its ordinary value explicitly withdraws managed.
	s.applySessionPresentationControlLocked(json.RawMessage(`{"type":"projection","sessionId":"a","key":"sessionListMetadata","seq":5,"value":{"blank":false}}`))
	assertManaged("a", false)
	s.applySessionPresentationControlLocked(json.RawMessage(`{"type":"projection","sessionId":"b","key":"sessionListMetadata","seq":6,"value":{"presentation":{"owner":"plugin","title":"B","composer":"managed"}}}`))
	assertManaged("b", true)
	assertManaged("a", false)
	// A cached watermark is not comparable to the connected sequence. Even a
	// numerically larger cold hint cannot resurrect an already-cleared owner.
	rows[0].Projections.AsOfSeq = 9999
	refresh()
	assertManaged("a", false)
	// Availability-only added summaries must not withdraw known presentation.
	owner := s.BeginEvents(context.Background(), s.client)
	s.OnEmit(owner, dsh.EventsEmit{Type: dsh.EventEmit, Event: "api-session/added", Args: []json.RawMessage{json.RawMessage(`{"sessionId":"b","agentAvailable":true,"running":false,"blank":false,"updatedAt":7}`)}})
	assertManaged("b", true)
	s.applySessionPresentationControlLocked(json.RawMessage(`{"type":"baseline","value":{"projections":{"a":{"asOfSeq":8,"values":{"sessionListMetadata":{"presentation":{"owner":"plugin","title":"A","composer":"managed"}}}}}}}`))
	assertManaged("a", true)
	s.applySessionPresentationValuesLocked("a", "sequenced", 9, ordinary)
	assertManaged("a", false)
	s.applySessionPresentationValuesLocked("a", "sequenced", 8, managed)
	assertManaged("a", false)
	// The durable presentation event supports explicit clearing, independently
	// of list/control timing, just as the original presentation fold does.
	s.applyPersistenceEvent(json.RawMessage(`{"type":"session/presentation","seq":10,"data":{"owner":"plugin","title":"A","composer":"managed"}}`))
	assertManaged("a", true)
	s.applyPersistenceEvent(json.RawMessage(`{"type":"session/presentation","seq":11,"data":null}`))
	assertManaged("a", false)
	s.Attach(&dsh.Client{}, nil)
	assertManaged("b", false)
}

func TestNextPromptReopenedSameIDRejectsOldSuggestion(t *testing.T) {
	s := New()
	s.selectedID = "a"
	s.historyReady = true
	s.items = []Item{{SessionID: "a"}, {SessionID: "b"}}
	published := make(chan struct{}, 4)
	s.notify = func() { published <- struct{}{} }
	var calls atomic.Int32
	s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/conversation.next-prompt" {
			return nil, fmt.Errorf("unexpected method %s", r.URL.Path)
		}
		n := calls.Add(1)
		return composerRegressionReply(r, map[string]any{"turn": 1, "seq": n, "text": fmt.Sprintf("next-%d", n)})
	})}}
	fetch := func() NextPromptSuggestion {
		t.Helper()
		s.SyncNextPrompt(context.Background(), true)
		select {
		case <-published:
		case <-time.After(time.Second):
			t.Fatal("completed suggestion was not published")
		}
		return s.SyncNextPrompt(context.Background(), true)
	}
	first := fetch()
	if first.Text != "next-1" {
		t.Fatalf("first suggestion %+v", first)
	}
	s.mu.Lock()
	s.selectSessionLocked("b")
	s.selectSessionLocked("a")
	s.historyReady, s.historyLoading = true, false
	s.mu.Unlock()
	if got := s.AcceptNextPrompt(first); got != "" {
		t.Fatalf("old open generation supplied the reopened composer: %q", got)
	}
	second := fetch()
	if second.Text != "next-2" || calls.Load() != 2 {
		t.Fatalf("same ID reused old generation: %+v, requests=%d", second, calls.Load())
	}
	s.applySessionPresentationControlLocked(json.RawMessage(`{"type":"projection","sessionId":"a","key":"sessionListMetadata","seq":20,"value":{"presentation":{"owner":"plugin","title":"A","composer":"managed"}}}`))
	if got := s.AcceptNextPrompt(second); got != "" {
		t.Fatal("managed transition accepted a retained ordinary suggestion")
	}
	if got := s.SyncNextPrompt(context.Background(), true); got.Text != "" || calls.Load() != 2 {
		t.Fatal("managed composer fetched or displayed a suggestion")
	}
	s.applySessionPresentationControlLocked(json.RawMessage(`{"type":"projection","sessionId":"a","key":"sessionListMetadata","seq":21,"value":{"presentation":null}}`))
	third := fetch()
	if third.Text != "next-3" || s.AcceptNextPrompt(third) != "next-3" || s.AcceptNextPrompt(third) != "" {
		t.Fatal("cleared managed owner did not get a fresh, single-use suggestion")
	}
}

func TestNextPromptCompletedSeqMemoInvalidatesOnSessionSwitchTailChangeAndClear(t *testing.T) {
	s := New()
	s.selectedID = "a"
	s.historyReady = true
	s.items = []Item{{SessionID: "a"}, {SessionID: "b"}}
	s.messages = []Message{
		{ID: "m1", EventType: "user/message", Seq: 1},
		{ID: "m2", EventType: "turn/end", Seq: 2},
	}
	published := make(chan struct{}, 8)
	s.notify = func() { published <- struct{}{} }
	var calls atomic.Int32
	s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-memo.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		return composerRegressionReply(r, map[string]any{"turn": 1, "seq": n, "text": fmt.Sprintf("memo-%d", n)})
	})}}
	fetch := func() NextPromptSuggestion {
		t.Helper()
		s.SyncNextPrompt(context.Background(), true)
		select {
		case <-published:
		case <-time.After(time.Second):
			t.Fatal("completed suggestion was not published")
		}
		return s.SyncNextPrompt(context.Background(), true)
	}

	first := fetch()
	if first.Text != "memo-1" || calls.Load() != 1 {
		t.Fatalf("first fetch = %+v calls=%d", first, calls.Load())
	}
	s.mu.Lock()
	if !s.nextPrompt.completedSeqMemoValid || s.nextPrompt.completedSeqMemo != 2 {
		s.mu.Unlock()
		t.Fatalf("memo not populated: valid=%v seq=%v", s.nextPrompt.completedSeqMemoValid, s.nextPrompt.completedSeqMemo)
	}
	s.mu.Unlock()

	// Repeated steady-frame calls reuse the memo without starting another RPC.
	if again := s.SyncNextPrompt(context.Background(), true); again != first || calls.Load() != 1 {
		t.Fatalf("steady frame refetched: got=%+v calls=%d", again, calls.Load())
	}

	// Updating the tail message in place (same len and ID, newer Seq) must miss the memo.
	s.mu.Lock()
	s.messages[1].Seq = 5
	s.mu.Unlock()
	second := fetch()
	if second.Text != "memo-2" || calls.Load() != 2 {
		t.Fatalf("tail seq update did not refresh suggestion: got=%+v calls=%d", second, calls.Load())
	}
	s.mu.Lock()
	if s.nextPrompt.completedSeqMemo != 5 {
		s.mu.Unlock()
		t.Fatalf("memo seq=%v, want 5", s.nextPrompt.completedSeqMemo)
	}
	// Mutating the tail EventType in place (same len, ID, Seq) must also miss the memo.
	s.messages[1].EventType = "assistant/message"
	s.mu.Unlock()
	third := fetch()
	if third.Text != "memo-3" || calls.Load() != 3 {
		t.Fatalf("tail event type update did not refresh suggestion: got=%+v calls=%d", third, calls.Load())
	}
	s.mu.Lock()
	if s.nextPrompt.completedSeqMemo != 0 {
		s.mu.Unlock()
		t.Fatalf("memo seq=%v, want 0 after non-turn/end tail", s.nextPrompt.completedSeqMemo)
	}

	// Switching sessions with identical len and tail ID must miss the memo on selectedID.
	s.selectedID = "b"
	s.messages = []Message{
		{ID: "m1", EventType: "turn/end", Seq: 9},
		{ID: "m2", EventType: "assistant/message", Seq: 5},
	}
	s.mu.Unlock()
	fourth := fetch()
	if fourth.Text != "memo-4" || calls.Load() != 4 {
		t.Fatalf("session switch with identical tail did not refresh: got=%+v calls=%d", fourth, calls.Load())
	}
	s.mu.Lock()
	if s.nextPrompt.completedSeqMemo != 9 || s.nextPrompt.completedSeqMemoKey.sessionID != "b" {
		s.mu.Unlock()
		t.Fatalf("session switch memo mismatch: seq=%v key=%+v", s.nextPrompt.completedSeqMemo, s.nextPrompt.completedSeqMemoKey)
	}

	// Advancing historyRev invalidates the memo even when tail fields are unchanged.
	s.messages[0].Seq = 12
	s.historyRev++
	s.mu.Unlock()
	fifth := fetch()
	if fifth.Text != "memo-5" || calls.Load() != 5 {
		t.Fatalf("historyRev advance did not refresh: got=%+v calls=%d", fifth, calls.Load())
	}
	s.mu.Lock()
	if s.nextPrompt.completedSeqMemo != 12 {
		s.mu.Unlock()
		t.Fatalf("historyRev memo seq=%v, want 12", s.nextPrompt.completedSeqMemo)
	}

	// clearNextPromptLocked explicitly invalidates the memo even when called with no active request.
	s.clearNextPromptLocked()
	if s.nextPrompt.completedSeqMemoValid {
		s.mu.Unlock()
		t.Fatal("clearNextPromptLocked left completedSeqMemoValid=true")
	}
	s.nextPrompt.completedSeqMemoValid = true
	s.clearNextPromptLocked()
	if s.nextPrompt.completedSeqMemoValid {
		s.mu.Unlock()
		t.Fatal("clearNextPromptLocked with nil request left completedSeqMemoValid=true")
	}
	s.mu.Unlock()
}

func TestNextPromptEventDrivenLoopDecouplesDrawPathFromRPC(t *testing.T) {
	s := New()
	s.selectedID = "a"
	s.historyReady = true
	s.items = []Item{{SessionID: "a"}, {SessionID: "b"}}
	s.messages = []Message{
		{ID: "m1", EventType: "user/message", Seq: 1},
		{ID: "m2", EventType: "turn/end", Seq: 2},
	}
	var calls atomic.Int32
	s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-loop.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		return composerRegressionReply(r, map[string]any{"turn": 1, "seq": n, "text": fmt.Sprintf("loop-%d", n)})
	})}}

	// Draw-path reads (NextPromptSnapshot) allocate nothing and never launch RPCs.
	if got := s.NextPromptSnapshot(); got.Text != "" || calls.Load() != 0 {
		t.Fatalf("unexpected initial snapshot=%+v calls=%d", got, calls.Load())
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = s.NextPromptSnapshot() }); allocs != 0 {
		t.Fatalf("NextPromptSnapshot allocated %g per run, want 0", allocs)
	}

	ctx, cancel := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		s.RunNextPromptLoop(ctx)
	}()

	awaitSuggestion := func(want string) NextPromptSuggestion {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if got := s.NextPromptSnapshot(); got.Text == want {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("NextPromptSnapshot did not reach %q (got=%+v calls=%d)", want, s.NextPromptSnapshot(), calls.Load())
			}
			time.Sleep(2 * time.Millisecond)
		}
	}

	// Steady eligibility edges trigger exactly one RPC from the background loop.
	for range 50 {
		s.SetNextPromptEligible(true)
	}
	first := awaitSuggestion("loop-1")
	if first.SessionID != "a" || calls.Load() != 1 {
		t.Fatalf("first loop suggestion=%+v calls=%d", first, calls.Load())
	}
	for range 50 {
		s.SetNextPromptEligible(true)
		if got := s.NextPromptSnapshot(); got != first {
			t.Fatalf("steady frame snapshot drifted: got=%+v want=%+v", got, first)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("steady-frame eligibility checks launched extra RPCs: calls=%d", calls.Load())
	}

	// Becoming ineligible clears the published snapshot immediately.
	s.SetNextPromptEligible(false)
	if got := s.NextPromptSnapshot(); got.Text != "" {
		t.Fatalf("ineligible surface kept stale snapshot: %+v", got)
	}
	deadline := time.Now().Add(time.Second)
	for s.nextPrompt.hasRequest.Load() {
		if time.Now().After(deadline) {
			t.Fatal("RunNextPromptLoop did not cancel in-flight request after SetNextPromptEligible(false)")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Re-enabling fetches a fresh suggestion; subsequent store-side transcript
	// updates wake the loop via Changed() without another UI eligibility edge.
	s.SetNextPromptEligible(true)
	_ = awaitSuggestion("loop-2")
	s.mu.Lock()
	s.messages = append(s.messages, Message{ID: "m3", EventType: "turn/end", Seq: 7})
	s.markHistoryDirtyLocked()
	s.mu.Unlock()
	_ = awaitSuggestion("loop-3")
	if calls.Load() != 3 {
		t.Fatalf("expected 3 total RPCs, got %d", calls.Load())
	}

	cancel()
	select {
	case <-loopDone:
	case <-time.After(time.Second):
		t.Fatal("RunNextPromptLoop did not exit on context cancellation")
	}
	if s.nextPrompt.hasRequest.Load() || s.NextPromptSnapshot().Text != "" {
		t.Fatalf("RunNextPromptLoop left request active after exit: hasReq=%v snap=%+v", s.nextPrompt.hasRequest.Load(), s.NextPromptSnapshot())
	}
}

type nextPromptTestGenKey struct{}

func TestNextPromptLoopGenerationIsolationAndIneligibleRace(t *testing.T) {
	// 1. Cross-generation reconnect on the same *Store: cancelling ctx1 and
	// immediately starting ctx2 must not let ctx1's deferred cleanup cancel or
	// clear ctx2's active request or published suggestion.
	s := New()
	s.selectedID = "a"
	s.historyReady = true
	s.items = []Item{{SessionID: "a"}}
	s.messages = []Message{{ID: "m1", EventType: "turn/end", Seq: 1}}

	var gen2Calls atomic.Int32
	gen2Started := make(chan struct{})
	var gen2StartedOnce sync.Once
	gen2Release := make(chan struct{})
	s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-gen.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		gen, _ := r.Context().Value(nextPromptTestGenKey{}).(int)
		if gen == 2 {
			n := gen2Calls.Add(1)
			gen2StartedOnce.Do(func() { close(gen2Started) })
			select {
			case <-gen2Release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			return composerRegressionReply(r, map[string]any{"turn": 1, "seq": n + 1, "text": "gen-2"})
		}
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return composerRegressionReply(r, map[string]any{"turn": 1, "seq": 1, "text": "gen-1"})
	})}}

	ctx1, cancel1 := context.WithCancel(context.WithValue(context.Background(), nextPromptTestGenKey{}, 1))
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		s.RunNextPromptLoop(ctx1)
	}()

	s.SetNextPromptEligible(true)
	deadline := time.Now().Add(2 * time.Second)
	for s.NextPromptSnapshot().Text != "gen-1" {
		if time.Now().After(deadline) {
			t.Fatalf("gen-1 suggestion did not arrive: %+v", s.NextPromptSnapshot())
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Simulate syncDialogue Host replacement: attach new client (reusing same
	// *Store), cancel ctx1, and immediately start ctx2.
	newClient := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-gen2.invalid"}, HTTP: s.client.HTTP}
	s.mu.Lock()
	s.client = newClient
	s.clearNextPromptLocked()
	s.mu.Unlock()

	cancel1()
	ctx2, cancel2 := context.WithCancel(context.WithValue(context.Background(), nextPromptTestGenKey{}, 2))
	defer cancel2()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		s.RunNextPromptLoop(ctx2)
	}()

	select {
	case <-gen2Started:
	case <-time.After(2 * time.Second):
		t.Fatal("gen-2 request did not start")
	}
	// Wait for gen-1 loop (including its defer) to finish completely while gen-2
	// is still in flight; gen-1 must NOT cancel gen-2's request.
	select {
	case <-done1:
	case <-time.After(2 * time.Second):
		t.Fatal("gen-1 loop did not exit")
	}
	close(gen2Release)

	deadline = time.Now().Add(2 * time.Second)
	for s.NextPromptSnapshot().Text != "gen-2" {
		if time.Now().After(deadline) {
			t.Fatalf("gen-2 suggestion lost after gen-1 exit: snap=%+v hasReq=%v gen2Calls=%d",
				s.NextPromptSnapshot(), s.nextPrompt.hasRequest.Load(), gen2Calls.Load())
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := gen2Calls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 gen-2 RPC, got %d", got)
	}
	cancel2()
	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("gen-2 loop did not exit")
	}

	// 2. Async RPC completion after SetNextPromptEligible(false) must never
	// re-publish a stale suggestion into NextPromptSnapshot().
	s2 := &Store{} // Also exercises zero-value Store (lazy wakeOnce, race-free).
	s2.selectedID = "a"
	s2.historyReady = true
	s2.items = []Item{{SessionID: "a"}}
	s2.messages = []Message{{ID: "m1", EventType: "turn/end", Seq: 1}}
	rpcInFlight := make(chan struct{})
	var rpcInFlightOnce sync.Once
	rpcRelease := make(chan struct{})
	rpcDone := make(chan struct{})
	var rpcDoneOnce sync.Once
	s2.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-ineligible.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		rpcInFlightOnce.Do(func() { close(rpcInFlight) })
		select {
		case <-rpcRelease:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		defer rpcDoneOnce.Do(func() { close(rpcDone) })
		return composerRegressionReply(r, map[string]any{"turn": 1, "seq": 1, "text": "stale-after-ineligible"})
	})}}
	// Start direct SyncNextPrompt (no background loop consuming wake yet) so the
	// RPC finishes after SetNextPromptEligible(false) without ctx cancellation.
	s2.SyncNextPrompt(context.Background(), true)
	select {
	case <-rpcInFlight:
	case <-time.After(2 * time.Second):
		t.Fatal("RPC did not enter transport")
	}
	s2.SetNextPromptEligible(false)
	close(rpcRelease)
	<-rpcDone
	// Give the RPC goroutine time to acquire s2.mu and check eligible.
	time.Sleep(20 * time.Millisecond)
	if got := s2.NextPromptSnapshot(); got.Text != "" {
		t.Fatalf("late RPC completion re-published after SetNextPromptEligible(false): %+v", got)
	}
	// Verify a fresh zero-value Store runs RunNextPromptLoop race-freely with
	// concurrent SetNextPromptEligible toggles and cancellation.
	s3 := &Store{}
	s3.selectedID = "a"
	s3.historyReady = true
	s3.items = []Item{{SessionID: "a"}}
	s3.messages = []Message{{ID: "m1", EventType: "turn/end", Seq: 1}}
	s3.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-zero.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return composerRegressionReply(r, map[string]any{"turn": 1, "seq": 1, "text": "zero-store"})
	})}}
	zCtx, zCancel := context.WithCancel(context.Background())
	zDone := make(chan struct{})
	go func() {
		defer close(zDone)
		s3.RunNextPromptLoop(zCtx)
	}()
	for range 10 {
		s3.SetNextPromptEligible(true)
		s3.SetNextPromptEligible(false)
	}
	zCancel()
	<-zDone
}

func TestNextPromptLoopDoesNotReusePreviousGenerationInFlightRequest(t *testing.T) {
	// Deterministically reproduce the Host reconnect race where dying gen-1
	// wakes after s.client is swapped to newClient (before cancel1 runs) and
	// hangs a request bound to ctx1 on newClient. gen-2 must never reuse that
	// gen-1 request whether cancel1 happens before or after gen-2 starts.
	for _, tc := range []struct {
		name               string
		cancelBeforeGenTwo bool
	}{
		{name: "cancel1_before_gen2_start", cancelBeforeGenTwo: true},
		{name: "gen2_supersedes_before_cancel1", cancelBeforeGenTwo: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New()
			s.selectedID = "a"
			s.historyReady = true
			s.items = []Item{{SessionID: "a"}}
			s.messages = []Message{{ID: "m1", EventType: "turn/end", Seq: 1}}

			gen1NewInFlight := make(chan struct{})
			var gen1NewInFlightOnce sync.Once
			gen1NewCanceled := make(chan struct{})
			var gen1NewCanceledOnce sync.Once
			gen2InFlight := make(chan struct{})
			var gen2InFlightOnce sync.Once
			gen2Release := make(chan struct{})
			var gen2Calls atomic.Int32

			s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-old.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
				if err := r.Context().Err(); err != nil {
					return nil, err
				}
				return composerRegressionReply(r, map[string]any{"turn": 1, "seq": 1, "text": "gen-1-initial"})
			})}}

			newClient := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-new.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
				gen, _ := r.Context().Value(nextPromptTestGenKey{}).(int)
				switch gen {
				case 1:
					gen1NewInFlightOnce.Do(func() { close(gen1NewInFlight) })
					<-r.Context().Done()
					gen1NewCanceledOnce.Do(func() { close(gen1NewCanceled) })
					return nil, r.Context().Err()
				case 2:
					gen2Calls.Add(1)
					gen2InFlightOnce.Do(func() { close(gen2InFlight) })
					select {
					case <-gen2Release:
					case <-r.Context().Done():
						return nil, r.Context().Err()
					}
					return composerRegressionReply(r, map[string]any{"turn": 1, "seq": 2, "text": "gen-2-fresh"})
				default:
					return nil, fmt.Errorf("unexpected loop generation %d", gen)
				}
			})}}

			ctx1, cancel1 := context.WithCancel(context.WithValue(context.Background(), nextPromptTestGenKey{}, 1))
			defer cancel1()
			done1 := make(chan struct{})
			go func() {
				defer close(done1)
				s.RunNextPromptLoop(ctx1)
			}()

			s.SetNextPromptEligible(true)
			deadline := time.Now().Add(2 * time.Second)
			for s.NextPromptSnapshot().Text != "gen-1-initial" {
				if time.Now().After(deadline) {
					t.Fatalf("gen-1 initial suggestion did not arrive: %+v", s.NextPromptSnapshot())
				}
				time.Sleep(2 * time.Millisecond)
			}

			// Swap client and clear active request while ctx1 is still live so
			// gen-1 deterministically wakes and installs a request bound to ctx1
			// on newClient before gen-2 takes over.
			s.mu.Lock()
			s.client = newClient
			s.clearNextPromptLocked()
			s.mu.Unlock()

			select {
			case <-gen1NewInFlight:
			case <-time.After(2 * time.Second):
				t.Fatal("gen-1 did not start in-flight request on newClient")
			}

			if tc.cancelBeforeGenTwo {
				cancel1()
				select {
				case <-gen1NewCanceled:
				case <-time.After(2 * time.Second):
					t.Fatal("gen-1 in-flight request was not canceled by cancel1")
				}
			}

			ctx2, cancel2 := context.WithCancel(context.WithValue(context.Background(), nextPromptTestGenKey{}, 2))
			defer cancel2()
			done2 := make(chan struct{})
			go func() {
				defer close(done2)
				s.RunNextPromptLoop(ctx2)
			}()

			// gen-2 must supersede gen-1's request (canceling it even before
			// cancel1 runs) and start its own request bound to ctx2.
			select {
			case <-gen1NewCanceled:
			case <-time.After(2 * time.Second):
				t.Fatal("gen-2 failed to cancel previous generation's in-flight request")
			}
			select {
			case <-gen2InFlight:
			case <-time.After(2 * time.Second):
				t.Fatal("gen-2 reused previous generation's request instead of starting its own")
			}

			if !tc.cancelBeforeGenTwo {
				cancel1()
			}
			select {
			case <-done1:
			case <-time.After(2 * time.Second):
				t.Fatal("gen-1 loop did not exit")
			}

			close(gen2Release)
			deadline = time.Now().Add(2 * time.Second)
			for s.NextPromptSnapshot().Text != "gen-2-fresh" {
				if time.Now().After(deadline) {
					t.Fatalf("gen-2 suggestion not published: snap=%+v hasReq=%v gen2Calls=%d",
						s.NextPromptSnapshot(), s.nextPrompt.hasRequest.Load(), gen2Calls.Load())
				}
				time.Sleep(2 * time.Millisecond)
			}
			if got := gen2Calls.Load(); got != 1 {
				t.Fatalf("expected exactly 1 gen-2 RPC, got %d", got)
			}
			if accepted := s.AcceptNextPrompt(s.NextPromptSnapshot()); accepted != "gen-2-fresh" {
				t.Fatalf("AcceptNextPrompt = %q, want %q", accepted, "gen-2-fresh")
			}

			cancel2()
			select {
			case <-done2:
			case <-time.After(2 * time.Second):
				t.Fatal("gen-2 loop did not exit")
			}
		})
	}
}

func TestSyncNextPromptDoesNotReuseCanceledContextRequest(t *testing.T) {
	s := New()
	s.selectedID = "a"
	s.historyReady = true
	s.items = []Item{{SessionID: "a"}}
	s.messages = []Message{{ID: "m1", EventType: "turn/end", Seq: 1}}

	published := make(chan struct{}, 4)
	s.notify = func() { published <- struct{}{} }
	firstInFlight := make(chan struct{})
	firstCanceled := make(chan struct{})
	var calls atomic.Int32
	s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://next-prompt-canceled.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		if n == 1 {
			close(firstInFlight)
			<-r.Context().Done()
			close(firstCanceled)
			return nil, r.Context().Err()
		}
		return composerRegressionReply(r, map[string]any{"turn": 1, "seq": n, "text": "fresh-after-cancel"})
	})}}

	ctx1, cancel1 := context.WithCancel(context.Background())
	s.SyncNextPrompt(ctx1, true)
	select {
	case <-firstInFlight:
	case <-time.After(2 * time.Second):
		t.Fatal("first SyncNextPrompt did not enter transport")
	}
	cancel1()
	select {
	case <-firstCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("first SyncNextPrompt did not observe context cancellation")
	}

	s.SyncNextPrompt(context.Background(), true)
	select {
	case <-published:
	case <-time.After(2 * time.Second):
		t.Fatalf("second SyncNextPrompt reused canceled request instead of fetching fresh suggestion: calls=%d", calls.Load())
	}
	if got := s.NextPromptSnapshot(); got.Text != "fresh-after-cancel" || calls.Load() != 2 {
		t.Fatalf("got=%+v calls=%d, want text=fresh-after-cancel calls=2", got, calls.Load())
	}
}
