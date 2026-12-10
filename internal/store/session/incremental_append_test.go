package session

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func assertViewStateParity(t *testing.T, label string, inc, cold ViewState) {
	t.Helper()
	if !reflect.DeepEqual(inc.Messages, cold.Messages) {
		t.Fatalf("%s: Messages mismatch:\ninc  len=%d %#v\ncold len=%d %#v", label, len(inc.Messages), inc.Messages, len(cold.Messages), cold.Messages)
	}
	if !reflect.DeepEqual(inc.TurnUsage, cold.TurnUsage) {
		t.Fatalf("%s: TurnUsage mismatch:\ninc  = %#v\ncold = %#v", label, inc.TurnUsage, cold.TurnUsage)
	}
	if !reflect.DeepEqual(inc.WorkflowRuns, cold.WorkflowRuns) {
		t.Fatalf("%s: WorkflowRuns mismatch:\ninc  = %#v\ncold = %#v", label, inc.WorkflowRuns, cold.WorkflowRuns)
	}
	if !reflect.DeepEqual(inc.TrajectoryMessages, cold.TrajectoryMessages) {
		t.Fatalf("%s: TrajectoryMessages mismatch:\ninc  len=%d\ncold len=%d", label, len(inc.TrajectoryMessages), len(cold.TrajectoryMessages))
	}
	if !reflect.DeepEqual(inc.TrajectoryRequests, cold.TrajectoryRequests) {
		t.Fatalf("%s: TrajectoryRequests mismatch:\ninc  = %#v\ncold = %#v", label, inc.TrajectoryRequests, cold.TrajectoryRequests)
	}
	if !reflect.DeepEqual(inc.TrajectoryRequestHeaders, cold.TrajectoryRequestHeaders) {
		t.Fatalf("%s: TrajectoryRequestHeaders mismatch:\ninc  = %#v\ncold = %#v", label, inc.TrajectoryRequestHeaders, cold.TrajectoryRequestHeaders)
	}
}

func coldRebuildFromStore(src *Store) ViewState {
	src.mu.Lock()
	cold := &Store{
		selectedID:           src.selectedID,
		messages:             cloneMessages(src.messages),
		trajectoryBoundaries: cloneRawBoundaryMap(src.trajectoryBoundaries),
		workflowBoundaries:   cloneRawBoundaryMap(src.workflowBoundaries),
		systemPromptAnchors:  cloneFloatMap(src.systemPromptAnchors),
		editTurnSeq:          src.editTurnSeq,
		editTurnOpening:      src.editTurnOpening,
		turnStartMs:          src.turnStartMs,
	}
	src.mu.Unlock()
	return cold.Snapshot()
}

func TestIncrementalAppendPathActive(t *testing.T) {
	s := benchmarkStore(500)
	_ = s.Published()
	seq := float64(501)
	turn := float64(50)
	step := float64(1)
	events := []string{
		fmt.Sprintf(`{"type":"turn/start","seq":%.0f,"time":%.0f,"data":{"turn":%.0f}}`, seq, 1000+seq, turn),
		fmt.Sprintf(`{"type":"step/start","seq":%.0f,"time":%.0f,"data":{"turn":%.0f,"step":%.0f}}`, seq+1, 1001+seq, turn, step),
		fmt.Sprintf(`{"type":"assistant/message","seq":%.0f,"time":%.0f,"data":{"turn":%.0f,"step":%.0f,"text":"chunk 1","usage":{"inputTokens":100,"outputTokens":20,"totalTokens":120}}}`, seq+2, 1002+seq, turn, step),
		fmt.Sprintf(`{"type":"step/end","seq":%.0f,"time":%.0f,"data":{"turn":%.0f,"step":%.0f}}`, seq+3, 1003+seq, turn, step),
		fmt.Sprintf(`{"type":"turn/end","seq":%.0f,"time":%.0f,"data":{"turn":%.0f}}`, seq+4, 1004+seq, turn),
	}
	for i, raw := range events {
		s.mu.Lock()
		resetBefore := s.historyResetRev
		s.applyPersistenceEventLocked(json.RawMessage(raw))
		resetAfter := s.historyResetRev
		_, _, incOK := s.detectIncrementalAppendLocked()
		s.mu.Unlock()
		if resetAfter != resetBefore {
			t.Fatalf("event %d (%s) bumped historyResetRev from %d to %d", i, raw, resetBefore, resetAfter)
		}
		if !incOK {
			t.Fatalf("event %d (%s) did not take incremental append path (foldedHighSeq=%v, boundaryLen=%d, cachedBoundaryLen=%d, pending=%v)",
				i, raw, s.foldedHighSeq, len(s.trajectoryBoundaries), s.cachedBoundaryLen, s.pendingBoundarySeqs)
		}
		inc := s.Snapshot()
		cold := coldRebuildFromStore(s)
		assertViewStateParity(t, fmt.Sprintf("event_%d", i), inc, cold)
	}
}

func TestIncrementalAppendDifferentialParityRichLifecycle(t *testing.T) {
	s := &Store{selectedID: "parity-session"}
	// Prime an initial baseline with a completed turn.
	seedEvents := []string{
		`{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}`,
		`{"type":"user/message","seq":2,"time":1001,"data":{"content":[{"type":"text","text":"hello"}]}}`,
		`{"type":"step/start","seq":3,"time":1002,"data":{"turn":1,"step":1}}`,
		`{"type":"assistant/message","seq":4,"time":1050,"data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"hi there"}],"source":{"provider":"anthropic","model":"claude-3"}},"usage":{"inputTokens":50,"outputTokens":10,"cacheReadTokens":5,"cacheWriteTokens":2,"totalTokens":67}}}`,
		`{"type":"step/end","seq":5,"time":1060,"data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","seq":6,"time":1070,"data":{"turn":1}}`,
	}
	for _, raw := range seedEvents {
		s.mu.Lock()
		s.applyPersistenceEventLocked(json.RawMessage(raw))
		s.mu.Unlock()
	}
	assertViewStateParity(t, "seed", s.Snapshot(), coldRebuildFromStore(s))

	// Now stream a rich sequence of incremental appends: retries, tool calls/results,
	// request headers, system prompt, compaction + session/end-seed, and workflow events.
	incrementalEvents := []string{
		`{"type":"turn/start","seq":7,"time":2000,"data":{"turn":2}}`,
		`{"type":"user/message","seq":8,"time":2001,"data":{"content":[{"type":"text","text":"run tool"}]}}`,
		`{"type":"request/header","seq":9,"time":2002,"data":{"reason":"initial","header":{"config":{"provider":"openai","model":"gpt-5"},"tools":[{"name":"read","parameters":{"type":"object"}}]}}}`,
		`{"type":"step/start","seq":10,"time":2005,"data":{"turn":2,"step":1}}`,
		`{"type":"llm/retry","seq":11,"time":2010,"data":{"retryId":"r1","turn":2,"step":1,"retry":1,"maxRetries":3,"mode":"backoff","delayMs":500}}`,
		`{"type":"llm/retry-started","seq":12,"time":2020,"data":{"retryId":"r1","turn":2,"step":1,"retry":1}}`,
		`{"type":"assistant/attempt","seq":13,"time":2030,"data":{"turn":2,"step":1,"usage":{"inputTokens":80,"outputTokens":5,"cacheReadTokens":0,"cacheWriteTokens":0,"totalTokens":85}}}`,
		`{"type":"llm/retry","seq":14,"time":2035,"data":{"retryId":"r1","turn":2,"step":1,"retry":2,"maxRetries":3,"mode":"backoff","delayMs":1000}}`,
		`{"type":"llm/retry-started","seq":15,"time":2040,"data":{"retryId":"r1","turn":2,"step":1,"retry":2}}`,
		`{"type":"assistant/message","seq":16,"time":2100,"data":{"turn":2,"step":1,"message":{"content":[{"type":"text","text":"calling tool"}],"source":{"provider":"openai","model":"gpt-5"}},"usage":{"inputTokens":90,"outputTokens":15,"cacheReadTokens":10,"cacheWriteTokens":0,"totalTokens":115}}}`,
		`{"type":"tool/call","seq":17,"time":2110,"data":{"turn":2,"step":1,"callId":"call-1","name":"read","arguments":{"path":"a.go"}}}`,
		`{"type":"tool/result","seq":18,"time":2150,"data":{"message":{"source":{"callId":"call-1"},"content":[{"type":"text","text":"ok"}]}}}`,
		`{"type":"step/end","seq":19,"time":2160,"data":{"turn":2,"step":1}}`,
		`{"type":"turn/end","seq":20,"time":2170,"data":{"turn":2}}`,
		`{"type":"compaction/start","seq":21,"time":3000,"data":{"compactionId":"cmp-1"}}`,
		`{"type":"compaction/summary","seq":22,"time":3050,"data":{"compactionId":"cmp-1","provider":"openai","model":"gpt-5","summary":[{"type":"text","text":"summary"}]}}`,
		`{"type":"compaction/end","seq":23,"time":3060,"data":{"compactionId":"cmp-1"}}`,
		`{"type":"compaction/start","seq":24,"time":3100,"data":{"compactionId":"cmp-2"}}`,
		`{"type":"session/end-seed","seq":25,"time":3150,"data":{}}`,
		`{"type":"turn/start","seq":26,"time":4000,"data":{"turn":3}}`,
		`{"type":"tool-workflow/start","seq":27,"time":4005,"data":{"workflowId":"wf-1","name":"deploy"}}`,
		`{"type":"tool-workflow/end","seq":28,"time":4050,"data":{"workflowId":"wf-1","status":"completed"}}`,
		`{"type":"turn/end","seq":29,"time":4060,"data":{"turn":3}}`,
	}

	for i, raw := range incrementalEvents {
		s.mu.Lock()
		s.applyPersistenceEventLocked(json.RawMessage(raw))
		s.mu.Unlock()
		inc := s.Snapshot()
		cold := coldRebuildFromStore(s)
		assertViewStateParity(t, fmt.Sprintf("step_%d_%s", i, raw), inc, cold)
	}
}

func TestIncrementalAppendTrajectoryDisabledThenLazyRead(t *testing.T) {
	s := benchmarkStore(100)
	s.SetTrajectoryEnabled(false)
	_ = s.Published()

	for i := 0; i < 6; i++ {
		seq := float64(101 + i)
		var raw string
		if i%2 == 0 {
			raw = fmt.Sprintf(`{"type":"step/start","seq":%.0f,"time":%.0f,"data":{"turn":50,"step":%d}}`, seq, 1000+seq, i/2+1)
		} else {
			raw = fmt.Sprintf(`{"type":"assistant/message","seq":%.0f,"time":%.0f,"data":{"turn":50,"step":%d,"text":"lazy %d"}}`, seq, 1000+seq, i/2+1, i)
		}
		s.mu.Lock()
		s.applyPersistenceEventLocked(json.RawMessage(raw))
		s.mu.Unlock()
		_ = s.Published()
	}

	tv := s.TrajectorySnapshot()
	cold := coldRebuildFromStore(s)
	if !reflect.DeepEqual(tv.Requests, cold.TrajectoryRequests) {
		t.Fatalf("lazy TrajectoryRequests mismatch:\ngot  len=%d\nwant len=%d", len(tv.Requests), len(cold.TrajectoryRequests))
	}
	if !reflect.DeepEqual(tv.Messages, cold.TrajectoryMessages) {
		t.Fatalf("lazy TrajectoryMessages mismatch:\ngot  len=%d\nwant len=%d", len(tv.Messages), len(cold.TrajectoryMessages))
	}
}

func TestIncrementalAppendFallbacks(t *testing.T) {
	newSeeded := func() *Store {
		s := &Store{selectedID: "fb"}
		for _, raw := range []string{
			`{"type":"turn/start","seq":10,"time":1000,"data":{"turn":1}}`,
			`{"type":"user/message","seq":11,"time":1001,"data":{"content":[{"type":"text","text":"original prompt"}]}}`,
			`{"type":"step/start","seq":12,"time":1002,"data":{"turn":1,"step":1}}`,
			`{"type":"assistant/message","seq":13,"time":1020,"data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"answer"}]},"usage":{"inputTokens":10,"outputTokens":5,"totalTokens":15}}}`,
			`{"type":"step/end","seq":14,"time":1030,"data":{"turn":1,"step":1}}`,
			`{"type":"turn/end","seq":15,"time":1040,"data":{"turn":1}}`,
		} {
			s.mu.Lock()
			s.applyPersistenceEventLocked(json.RawMessage(raw))
			s.mu.Unlock()
		}
		_ = s.Published()
		return s
	}

	t.Run("out_of_order_insert", func(t *testing.T) {
		s := newSeeded()
		s.mu.Lock()
		resetBefore := s.historyResetRev
		s.applyPersistenceEventLocked(json.RawMessage(`{"type":"step/start","seq":5,"time":500,"data":{"turn":0,"step":1}}`))
		resetAfter := s.historyResetRev
		s.mu.Unlock()
		if resetAfter == resetBefore {
			t.Fatal("expected out-of-order boundary insert to bump historyResetRev")
		}
		assertViewStateParity(t, "out_of_order", s.Snapshot(), coldRebuildFromStore(s))
	})

	t.Run("prompt_edit_in_place", func(t *testing.T) {
		s := newSeeded()
		s.mu.Lock()
		for i := range s.messages {
			if s.messages[i].Seq == 11 && s.messages[i].Role == "user" {
				s.messages[i].Body = "edited prompt"
				s.markHistoryDirtyLocked()
				break
			}
		}
		s.mu.Unlock()
		inc := s.Snapshot()
		cold := coldRebuildFromStore(s)
		assertViewStateParity(t, "prompt_edit", inc, cold)
		found := false
		for _, m := range inc.Messages {
			if m.Seq == 11 && m.Body == "edited prompt" {
				found = true
			}
		}
		if !found {
			t.Fatal("edited prompt body not reflected after fallback rebuild")
		}
	})

	t.Run("page_prepend", func(t *testing.T) {
		s := newSeeded()
		s.mu.Lock()
		older := Message{
			ID:        "old-1",
			Kind:      MessageKindText,
			Role:      "user",
			Seq:       2,
			EventType: "user/message",
			Body:      "older page msg",
			Raw:       json.RawMessage(`{"type":"user/message","seq":2,"time":200,"data":{"content":[{"type":"text","text":"older page msg"}]}}`),
		}
		s.messages = append([]Message{older}, s.messages...)
		s.markHistoryDirtyLocked()
		s.mu.Unlock()
		assertViewStateParity(t, "page_prepend", s.Snapshot(), coldRebuildFromStore(s))
	})

	t.Run("attempt_retirement", func(t *testing.T) {
		s := newSeeded()
		s.mu.Lock()
		att := &assistantStreamAttempt{rows: map[int]string{0: "volatile-1"}}
		s.messages = append(s.messages, Message{ID: "volatile-1", Role: "assistant", Body: "partial", Streaming: true})
		s.retireAssistantAttemptLocked(att)
		s.mu.Unlock()
		assertViewStateParity(t, "attempt_retirement", s.Snapshot(), coldRebuildFromStore(s))
	})

	t.Run("whitebox_s_messages_edit", func(t *testing.T) {
		s := newSeeded()
		s.mu.Lock()
		// Mutate s.messages directly without calling markHistoryDirtyLocked.
		s.messages[0].Body = "whitebox-mutated"
		s.invalidateViewLocked()
		s.mu.Unlock()
		inc := s.Snapshot()
		cold := coldRebuildFromStore(s)
		assertViewStateParity(t, "whitebox_edit", inc, cold)
		if inc.Messages[0].Body != "whitebox-mutated" {
			t.Fatalf("whitebox edit not detected: got %q", inc.Messages[0].Body)
		}
	})
}

func TestIncrementalAppendCopyOnWriteAndConcurrency(t *testing.T) {
	s := benchmarkStore(200)
	// Seed a tool/call so a subsequent tool/result triggers COW on s.durableTimedCache.
	s.mu.Lock()
	s.applyPersistenceEventLocked(json.RawMessage(`{"type":"turn/start","seq":201,"time":5000,"data":{"turn":30}}`))
	s.applyPersistenceEventLocked(json.RawMessage(`{"type":"step/start","seq":202,"time":5005,"data":{"turn":30,"step":1}}`))
	s.applyPersistenceEventLocked(json.RawMessage(`{"type":"tool/call","seq":203,"time":5010,"data":{"turn":30,"step":1,"callId":"cow-tool","name":"read"}}`))
	s.mu.Unlock()

	pubBefore := s.Published()
	frame := s.BeginFrame()
	defer frame.EndFrame()
	frameBefore := frame.Snapshot()

	origMsgLen := len(pubBefore.Value.Messages)
	origReqLen := len(pubBefore.Value.TrajectoryRequests)
	origLastReqStatus := pubBefore.Value.TrajectoryRequests[origReqLen-1].Status
	origLastReqEvents := len(pubBefore.Value.TrajectoryRequests[origReqLen-1].Events)
	origToolClosed := pubBefore.Value.Messages[origMsgLen-1].TrajectoryTime.Closed

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					// Read previously published ViewState and FrameSnapshot concurrently
					// while the writer appends new durable events.
					if len(pubBefore.Value.Messages) != origMsgLen {
						t.Errorf("published Messages length mutated")
						return
					}
					if pubBefore.Value.Messages[origMsgLen-1].TrajectoryTime.Closed != origToolClosed {
						t.Errorf("published tool TrajectoryTime mutated in place")
						return
					}
					if len(pubBefore.Value.TrajectoryRequests) != origReqLen {
						t.Errorf("published TrajectoryRequests length mutated")
						return
					}
					last := pubBefore.Value.TrajectoryRequests[origReqLen-1]
					if last.Status != origLastReqStatus || len(last.Events) != origLastReqEvents {
						t.Errorf("published TrajectoryRequest mutated in place")
						return
					}
					if len(frameBefore.Messages) != origMsgLen {
						t.Errorf("frame Messages length mutated")
						return
					}
					_ = s.Published()
				}
			}
		}()
	}

	// Perform incremental appends including tool/result (COW on durableTimedCache)
	// and assistant/message + step/end (COW on trajRequestsCache).
	appends := []string{
		`{"type":"tool/result","seq":204,"time":5050,"data":{"message":{"source":{"callId":"cow-tool"},"content":[{"type":"text","text":"done"}]}}}`,
		`{"type":"assistant/message","seq":205,"time":5080,"data":{"turn":30,"step":1,"message":{"content":[{"type":"text","text":"all done"}]},"usage":{"inputTokens":20,"outputTokens":10,"totalTokens":30}}}`,
		`{"type":"step/end","seq":206,"time":5090,"data":{"turn":30,"step":1}}`,
		`{"type":"turn/end","seq":207,"time":5100,"data":{"turn":30}}`,
	}
	for _, raw := range appends {
		s.mu.Lock()
		s.applyPersistenceEventLocked(json.RawMessage(raw))
		s.mu.Unlock()
		_ = s.Published()
	}
	close(stop)
	wg.Wait()

	after := s.Snapshot()
	cold := coldRebuildFromStore(s)
	assertViewStateParity(t, "after_cow_concurrent", after, cold)
	if !after.Messages[origMsgLen-1].TrajectoryTime.Closed {
		t.Fatal("expected tool/call row in new snapshot to reflect closed TrajectoryTime from tool/result")
	}
	if pubBefore.Value.Messages[origMsgLen-1].TrajectoryTime.Closed != origToolClosed {
		t.Fatal("previously published tool/call TrajectoryTime was mutated")
	}
}
