package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
)

func newSplitStreamingContextStore(tb testing.TB, turns int) (*session.Store, session.Message) {
	tb.Helper()
	var records []json.RawMessage
	seq := 1
	for turn := 1; turn <= turns; turn++ {
		userSeq := seq
		seq++
		records = append(records, json.RawMessage(fmt.Sprintf(
			`{"type":"event","event":{"type":"user/message","seq":%d,"data":{"id":"u-%d","source":{"kind":"user"},"content":[{"type":"text","text":"Check @Alpha-%d /review-%d"}]}}}`,
			userSeq, turn, turn, turn,
		)))
		if turn%5 == 0 {
			refSeq := seq
			seq++
			records = append(records, json.RawMessage(fmt.Sprintf(
				`{"type":"event","event":{"type":"user/message","seq":%d,"data":{"id":"ref-%d","source":{"kind":"session-reference","references":[{"label":"Alpha-%d"},{"label":"Beta-%d"}]},"content":[]}}}`,
				refSeq, turn, turn, turn,
			)))
		}
		if turn%4 == 0 {
			skillSeq := seq
			seq++
			records = append(records, json.RawMessage(fmt.Sprintf(
				`{"type":"event","event":{"type":"user/message","seq":%d,"data":{"id":"skill-%d","source":{"kind":"skill-invocation","name":"review-%d"},"content":[]}}}`,
				skillSeq, turn, turn,
			)))
		}
		asstSeq := seq
		seq++
		records = append(records, json.RawMessage(fmt.Sprintf(
			`{"type":"event","event":{"type":"assistant/message","seq":%d,"data":{"id":"a-%d","content":[{"type":"text","text":"Reply %d"}]}}}`,
			asstSeq, turn, turn,
		)))
	}
	snapshotPayload, err := json.Marshal(struct {
		Type    string            `json:"type"`
		Records []json.RawMessage `json:"records"`
		HasMore bool              `json:"hasMore"`
	}{
		Type:    "snapshot",
		Records: records,
		HasMore: false,
	})
	if err != nil {
		tb.Fatalf("marshal snapshot payload: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != dsh.MuxPath {
			var request struct {
				RPCID string `json:"rpcId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": request.RPCID, "result": map[string]any{"ok": true, "value": nil}})
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var frame dsh.ClientFrame
			if wsjson.Read(r.Context(), conn, &frame) != nil {
				return
			}
			if frame.Type == dsh.FrameOpen && frame.Endpoint == "session/follow" {
				if wsjson.Write(r.Context(), conn, dsh.ServerFrame{
					Type:     dsh.FrameItem,
					StreamID: frame.StreamID,
					Value:    snapshotPayload,
				}) != nil {
					return
				}
			}
		}
	}))
	tb.Cleanup(server.Close)

	store := session.New()
	store.SetStreamingSplitEnabled(true)
	store.Select("ctx-facts-split")
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: server.URL}}
	store.Attach(client, nil)
	mux := &dsh.Mux{Endpoint: client.Endpoint}
	tb.Cleanup(func() {
		store.Detach()
		mux.Close()
	})
	store.AttachMux(mux)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	store.FollowSelected(ctx)

	var snap session.ViewState
	for {
		snap = store.Snapshot()
		if snap.MessageCount() >= len(records) {
			break
		}
		select {
		case <-ctx.Done():
			tb.Fatalf("timed out waiting for follow snapshot: got %d messages, want >= %d", snap.MessageCount(), len(records))
		case <-time.After(time.Millisecond):
		}
	}

	// Start a volatile streaming tail row so subsequent AppendStreamDelta calls
	// mutate StreamingTail in-place without changing DurableHistoryProjectionKey.
	store.AppendStreamDelta("assistant", "Initial streaming reply ")
	snap = store.Snapshot()
	if len(snap.DurableMessages) == 0 || len(snap.StreamingTail) == 0 {
		tb.Fatalf("expected split streaming view, got durable=%d tail=%d", len(snap.DurableMessages), len(snap.StreamingTail))
	}

	// Pick the last user message that has both a session-reference (turn%5==0)
	// and a skill-invocation (turn%4==0), i.e. turn%20==0, or fall back to any
	// user message with Seq > 0.
	var target session.Message
	for i := snap.MessageCount() - 1; i >= 0; i-- {
		msg := snap.MessageAt(i)
		if msg.Role == "user" && msg.Kind == session.MessageKindText && msg.Seq > 0 {
			if strings.Contains(msg.Body, "Alpha-20") || target.Seq == 0 {
				target = msg
				if strings.Contains(msg.Body, "Alpha-20") {
					break
				}
			}
		}
	}
	if target.Seq <= 0 {
		tb.Fatal("failed to locate target user message")
	}
	return store, target
}

func TestUserMessageContextFactsSemanticParity(t *testing.T) {
	ctxMsg := func(seq float64, raw string) session.Message {
		return session.Message{Role: "context", Kind: session.MessageKindContext, Seq: seq, Raw: json.RawMessage(raw)}
	}
	userMsg := func(id string, seq float64, body string) session.Message {
		return session.Message{ID: id, Role: "user", Kind: session.MessageKindText, Seq: seq, Body: body}
	}
	asstMsg := func(seq float64) session.Message {
		return session.Message{Role: "assistant", Kind: session.MessageKindText, Seq: seq, Body: "reply"}
	}

	refAlpha := `{"type":"user/message","data":{"source":{"kind":"session-reference","references":[{"label":"Alpha"},{"label":"Alpha"},{"label":"Beta"},{"label":""}]}}}`
	refGamma := `{"type":"user/message","data":{"message":{"source":{"kind":"session-reference","references":[{"label":"Gamma"}]}}}}`
	refEmpty := `{"type":"user/message","data":{"source":{"kind":"session-reference","references":[]}}}`
	skillReview := `{"type":"user/message","data":{"source":{"kind":"skill-invocation","name":"review"}}}`
	skillBuild := `{"type":"user/message","data":{"source":{"kind":"skill-invocation","name":"ignored"},"message":{"source":{"kind":"skill-invocation","name":"build"}}}}`
	skillDeploy := `{"type":"user/message","data":{"source":{"kind":"skill-invocation","name":"deploy"}}}`
	malformed := `{"type":"user/message","data":`
	nonMatching := `{"type":"user/message","data":{"source":{"kind":"other","name":"noop"}}}`

	fixtures := []struct {
		name    string
		rows    []session.Message
		targets []session.Message
	}{
		{
			name: "multi_batch_and_references",
			rows: []session.Message{
				userMsg("u1", 1, "@Alpha /review"),
				ctxMsg(2, refAlpha),
				ctxMsg(3, skillReview),
				userMsg("u2", 4, "second in batch 1"),
				ctxMsg(5, skillBuild),
				asstMsg(6),
				userMsg("u3", 10, "@Gamma /deploy"),
				ctxMsg(11, refGamma),
				ctxMsg(12, skillDeploy),
				asstMsg(13),
				userMsg("u4", 20, "plain user message"),
				asstMsg(21),
			},
			targets: []session.Message{
				userMsg("u1", 1, ""),
				userMsg("u2", 4, ""),
				userMsg("u3", 10, ""),
				userMsg("u4", 20, ""),
				{Seq: 0},
				{Seq: 999},
			},
		},
		{
			name: "unsorted_seq_and_stable_order",
			rows: []session.Message{
				ctxMsg(12, skillDeploy),
				asstMsg(6),
				ctxMsg(3, skillBuild),
				ctxMsg(2, refAlpha),
				userMsg("u3", 10, ""),
				ctxMsg(3, skillReview),
				userMsg("u1", 1, ""),
				ctxMsg(11, refGamma),
				asstMsg(13),
			},
			targets: []session.Message{
				userMsg("u1", 1, ""),
				userMsg("u3", 10, ""),
			},
		},
		{
			name: "duplicate_user_seq_across_batches_first_has_skills",
			rows: []session.Message{
				userMsg("u1a", 10, "first batch"),
				ctxMsg(10, skillReview),
				asstMsg(10),
				userMsg("u1b", 10, "second batch"),
				ctxMsg(10, skillBuild),
				asstMsg(10),
			},
			targets: []session.Message{userMsg("u1a", 10, "")},
		},
		{
			name: "duplicate_user_seq_across_batches_first_empty",
			rows: []session.Message{
				userMsg("u1a", 10, "first batch no skill"),
				asstMsg(10),
				userMsg("u1b", 10, "second batch with skill"),
				ctxMsg(10, skillBuild),
				asstMsg(10),
			},
			targets: []session.Message{userMsg("u1a", 10, "")},
		},
		{
			name: "duplicate_session_reference_first_non_empty_wins",
			rows: []session.Message{
				userMsg("u1", 5, ""),
				ctxMsg(6, malformed),
				ctxMsg(6, nonMatching),
				ctxMsg(6, refAlpha),
				ctxMsg(6, refGamma),
				asstMsg(7),
			},
			targets: []session.Message{userMsg("u1", 5, "")},
		},
		{
			name: "duplicate_session_reference_first_empty_wins",
			rows: []session.Message{
				userMsg("u1", 5, ""),
				ctxMsg(6, refEmpty),
				ctxMsg(6, refGamma),
				asstMsg(7),
			},
			targets: []session.Message{userMsg("u1", 5, "")},
		},
		{
			name: "context_seq_zero_before_user_in_same_batch",
			rows: []session.Message{
				ctxMsg(0, skillReview),
				userMsg("u1", 1, ""),
				ctxMsg(2, refAlpha),
				asstMsg(3),
			},
			targets: []session.Message{userMsg("u1", 1, "")},
		},
		{
			name: "no_skills_only_references",
			rows: []session.Message{
				userMsg("u1", 1, ""),
				ctxMsg(2, refAlpha),
				asstMsg(3),
			},
			targets: []session.Message{userMsg("u1", 1, "")},
		},
	}

	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			// Mode 1: Hand-constructed zero-key flat ViewState.
			handFlat := session.ViewState{Messages: fixture.rows}

			// Mode 2: Hand-constructed zero-key split ViewState (DurableMessages + StreamingTail).
			handSplit := splitViewFromFlat(handFlat)

			// Mode 3: Store-keyed flat ViewState (valid HistoryProjectionKey).
			keyedFlat := session.New().Snapshot()
			keyedFlat.Messages = fixture.rows

			// Mode 4: Store-keyed split ViewState.
			keyedSplit := splitViewFromFlat(session.New().Snapshot())
			keyedSplit.Messages = nil
			if len(fixture.rows) >= 2 {
				keyedSplit.DurableMessages = append([]session.Message(nil), fixture.rows[:len(fixture.rows)-1]...)
				keyedSplit.StreamingTail = append([]session.Message(nil), fixture.rows[len(fixture.rows)-1:]...)
			} else {
				keyedSplit.DurableMessages = append([]session.Message(nil), fixture.rows...)
			}

			modes := []struct {
				label string
				snap  session.ViewState
			}{
				{"hand_flat", handFlat},
				{"hand_split", handSplit},
				{"keyed_flat", keyedFlat},
				{"keyed_split", keyedSplit},
			}

			for _, mode := range modes {
				for _, target := range fixture.targets {
					wantLabels := userMessageReferenceLabels(fixture.rows, target.Seq)
					wantSkills := userMessageSkillNames(fixture.rows, target)

					gotLabels, gotSkills := userMessageContextFacts(mode.snap, target)
					if !reflect.DeepEqual(gotLabels, wantLabels) {
						t.Fatalf("%s seq=%v labels=%#v, want=%#v", mode.label, target.Seq, gotLabels, wantLabels)
					}
					if !reflect.DeepEqual(gotSkills, wantSkills) {
						t.Fatalf("%s seq=%v skills=%#v, want=%#v", mode.label, target.Seq, gotSkills, wantSkills)
					}
				}
			}
		})
	}
}

func TestUserMessageContextFactsStreamingSplitZeroAlloc(t *testing.T) {
	store, target := newSplitStreamingContextStore(t, 60)

	snap0 := store.Snapshot()
	durableKey0 := snap0.DurableHistoryProjectionKey()
	historyKey0 := snap0.HistoryProjectionKey()
	if !durableKey0.Valid() {
		t.Fatal("expected valid DurableHistoryProjectionKey in split streaming mode")
	}

	// Warm the cache on snap0 and verify results match the direct oracles.
	flat0 := snap0.FlatMessages()
	wantLabels := userMessageReferenceLabels(flat0, target.Seq)
	wantSkills := userMessageSkillNames(flat0, target)
	if len(wantLabels) == 0 || len(wantSkills) == 0 {
		t.Fatalf("expected non-empty oracle labels=%v skills=%v for target seq=%v", wantLabels, wantSkills, target.Seq)
	}

	gotLabels, gotSkills := userMessageContextFacts(snap0, target)
	if !reflect.DeepEqual(gotLabels, wantLabels) || !reflect.DeepEqual(gotSkills, wantSkills) {
		t.Fatalf("warm mismatch: got=(%#v, %#v) want=(%#v, %#v)", gotLabels, gotSkills, wantLabels, wantSkills)
	}

	// Append a streaming chunk to the volatile tail row.
	store.AppendStreamDelta("assistant", "token-1 ")
	snap1 := store.Snapshot()
	if snap1.DurableHistoryProjectionKey() != durableKey0 {
		t.Fatal("expected DurableHistoryProjectionKey to remain stable across volatile tail streaming update")
	}
	if snap1.HistoryProjectionKey() == historyKey0 {
		t.Fatal("expected HistoryProjectionKey to advance across streaming update")
	}

	gotLabels, gotSkills = userMessageContextFacts(snap1, target)
	if !reflect.DeepEqual(gotLabels, wantLabels) || !reflect.DeepEqual(gotSkills, wantSkills) {
		t.Fatalf("post-chunk mismatch: got=(%#v, %#v) want=(%#v, %#v)", gotLabels, gotSkills, wantLabels, wantSkills)
	}

	// Pre-generate streaming snapshots so AllocsPerRun measures only
	// userMessageContextFacts across distinct streaming-chunk snapshots.
	const chunks = 32
	snaps := make([]session.ViewState, chunks)
	for i := range snaps {
		store.AppendStreamDelta("assistant", "delta ")
		snaps[i] = store.Snapshot()
		if snaps[i].DurableHistoryProjectionKey() != durableKey0 {
			t.Fatalf("chunk %d rotated DurableHistoryProjectionKey", i)
		}
	}

	idx := 0
	allocs := testing.AllocsPerRun(50, func() {
		l, s := userMessageContextFacts(snaps[idx%chunks], target)
		contextFactsLabelsSink = l
		contextFactsSkillsSink = s
		idx++
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on streaming chunk hit, got %.1f", allocs)
	}
}

var (
	contextFactsLabelsSink []string
	contextFactsSkillsSink []string
)

func BenchmarkUserMessageContextFacts(b *testing.B) {
	b.Run("streaming_split_200_turns", func(b *testing.B) {
		store, target := newSplitStreamingContextStore(b, 200)
		// Warm cache before timing streaming chunk hits.
		warm := store.Snapshot()
		contextFactsLabelsSink, contextFactsSkillsSink = userMessageContextFacts(warm, target)

		const pool = 64
		snaps := make([]session.ViewState, pool)
		for i := range snaps {
			store.AppendStreamDelta("assistant", "tok ")
			snaps[i] = store.Snapshot()
		}

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			contextFactsLabelsSink, contextFactsSkillsSink = userMessageContextFacts(snaps[i%pool], target)
		}
	})

	b.Run("cache_miss_rebuild_200_turns", func(b *testing.B) {
		store, target := newSplitStreamingContextStore(b, 200)
		baseSnap := store.Snapshot()
		flat := baseSnap.FlatMessages()

		// Build distinct keyed snapshots so every iteration triggers a cache miss.
		const pool = 16
		snaps := make([]session.ViewState, pool)
		for i := range snaps {
			s := session.New().Snapshot()
			s.Messages = nil
			s.DurableMessages = flat[:len(flat)-1]
			s.StreamingTail = flat[len(flat)-1:]
			snaps[i] = s
		}

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			contextFactsLabelsSink, contextFactsSkillsSink = userMessageContextFacts(snaps[i%pool], target)
		}
	})
}
