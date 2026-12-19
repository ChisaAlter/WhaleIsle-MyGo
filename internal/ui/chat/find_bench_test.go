package chat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
)

var chatFindBenchSink []FindMatch

func buildChatFindBenchMessages(turns int) ([]session.Message, session.Message) {
	toolOutput := strings.Repeat("internal/ui/chat/find.go:128 scanning transcript row output payload with SessionSearchToken diagnostics\n", 12)
	durable := make([]session.Message, 0, turns*4)
	seq := 1
	for turn := 0; turn < turns; turn++ {
		durable = append(durable, session.Message{
			ID:        fmt.Sprintf("u-%d", turn),
			Seq:       float64(seq),
			TurnSeq:   float64(turn + 1),
			Kind:      session.MessageKindText,
			Role:      "user",
			EventType: "user/message",
			Body:      fmt.Sprintf("Investigate turn %d performance in chat find pipeline.", turn),
		})
		seq++

		resBody := toolOutput
		if turn%25 == 0 {
			resBody += fmt.Sprintf("\nEXACT_SNIPPET_MARKER_%d LocateCursor match target\n", turn)
		}
		durable = append(durable, session.Message{
			ID:        fmt.Sprintf("tool-%d", turn),
			Seq:       float64(seq),
			TurnSeq:   float64(turn + 1),
			Kind:      session.MessageKindTool,
			Role:      "tool",
			EventType: "tool/call",
			Tool: &session.ToolCallView{
				Name:      "grep_search",
				Arguments: fmt.Sprintf(`{"pattern":"NeedleTurn%d","path":"internal/ui/chat","context":5}`, turn),
				Call:      &session.Message{Body: "grep_search", Args: fmt.Sprintf("--turn=%d", turn)},
				Result:    &session.Message{Body: resBody},
				Events: []session.Message{
					{Body: fmt.Sprintf("scanned %d files in turn %d", 42+turn, turn)},
				},
			},
		})
		seq++

		durable = append(durable, session.Message{
			ID:        fmt.Sprintf("th-%d", turn),
			Seq:       float64(seq),
			TurnSeq:   float64(turn + 1),
			Kind:      session.MessageKindThinking,
			Role:      "assistant",
			EventType: "reasoning/delta",
			Body:      fmt.Sprintf("Checking turn %d reasoning trace for chat find.", turn),
		})
		seq++

		ansText := fmt.Sprintf("Summary for turn %d: reviewed tool results and verified indexing pipeline.", turn)
		if turn%20 == 0 {
			ansText += " LocateCursor appears in summary."
		}
		durable = append(durable, session.Message{
			ID:        fmt.Sprintf("a-%d", turn),
			Seq:       float64(seq),
			TurnSeq:   float64(turn + 1),
			Kind:      session.MessageKindText,
			Role:      "assistant",
			EventType: "assistant/message",
			Body:      ansText,
		})
		seq++
	}
	tail := session.Message{
		ID:        "live-stream-tail",
		Seq:       float64(seq),
		TurnSeq:   float64(turns + 1),
		Kind:      session.MessageKindText,
		Role:      "assistant",
		Streaming: true,
		Body:      "Streaming response start ",
	}
	return durable[:len(durable):len(durable)], tail
}

// newSplitFindBenchStore seeds a real session.Store in split-streaming mode
// with totalMsgs entries so Snapshot() produces genuine ProjectionKey(),
// HistoryProjectionKey(), and DurableHistoryProjectionKey() tokens matching
// MessageCount() == totalMsgs.
func newSplitFindBenchStore(totalMsgs int) *session.Store {
	s := session.New()
	s.SetStreamingSplitEnabled(true)
	s.Select("bench-session")
	for i := 0; i < totalMsgs; i++ {
		role := "user"
		if (totalMsgs-1-i)%2 == 0 {
			role = "assistant"
		}
		s.AppendStreamDelta(role, "seed")
	}
	_ = s.Snapshot()
	return s
}

func makeSplitFindSnap(base session.ViewState, durable []session.Message, tail []session.Message) session.ViewState {
	snap := base
	snap.Messages = nil
	snap.DurableMessages = durable
	snap.StreamingTail = tail
	return snap
}

func resolveBenchTranscript(snap session.ViewState, expanded *map[string]bool) (Model, []session.Message, []session.Message, map[string]transcriptControl) {
	m := Model{
		Snapshot:         snap,
		ThinkingExpanded: expanded,
		Preferences:      settings.ChatPreferences{TranscriptView: "compact"},
	}
	visible := visibleProjectedMessages(snap)
	var vm transcriptViewMemo
	msgs, controls, _, _ := vm.resolve(m)
	return m, visible, msgs, controls
}

func BenchmarkChatFind(b *testing.B) {
	const benchTurns = 200
	durable, baseTail := buildChatFindBenchMessages(benchTurns)
	totalMsgs := len(durable) + 1

	b.Run("UnrelatedStoreMutation", func(b *testing.B) {
		// Idle store (no active stream) so unrelated SetLastAction advances
		// ProjectionKey() while preserving HistoryProjectionKey().
		s := session.New()
		s.SetStreamingSplitEnabled(true)
		s.Select("bench-session")
		expanded := map[string]bool{}
		snap0 := makeSplitFindSnap(s.Snapshot(), durable, nil)
		if len(snap0.Messages) != 0 || snap0.MessageCount() != len(durable) {
			b.Fatalf("expected split-streaming snapshot with %d msgs, got Messages=%d MessageCount=%d", len(durable), len(snap0.Messages), snap0.MessageCount())
		}
		m, visible, msgs, controls := resolveBenchTranscript(snap0, &expanded)
		f := &FindState{Open: true, Query: "LocateCursor"}
		_ = f.ensureMatches(m, visible, msgs, controls)

		// Pre-generate two snapshots with different ProjectionKey() but identical HistoryProjectionKey().
		s.SetLastAction("status-tick-1")
		snapA := makeSplitFindSnap(s.Snapshot(), durable, nil)
		s.SetLastAction("status-tick-2")
		snapB := makeSplitFindSnap(s.Snapshot(), durable, nil)
		if snapA.ProjectionKey() == snapB.ProjectionKey() {
			b.Fatal("expected SetLastAction to advance ProjectionKey")
		}
		if !snapA.HistoryProjectionKey().Valid() || snapA.HistoryProjectionKey() != snapB.HistoryProjectionKey() {
			b.Fatal("expected SetLastAction to preserve valid HistoryProjectionKey")
		}
		mA := m
		mA.Snapshot = snapA
		mB := m
		mB.Snapshot = snapB

		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			if i&1 == 0 {
				chatFindBenchSink = f.ensureMatches(mA, visible, msgs, controls)
			} else {
				chatFindBenchSink = f.ensureMatches(mB, visible, msgs, controls)
			}
		}
	})

	b.Run("PerKeystrokeQueryChange", func(b *testing.B) {
		s := newSplitFindBenchStore(totalMsgs)
		expanded := map[string]bool{}
		snap := makeSplitFindSnap(s.Snapshot(), durable, []session.Message{baseTail})
		if !snap.DurableHistoryProjectionKey().Valid() {
			b.Fatal("expected valid DurableHistoryProjectionKey")
		}
		m, visible, msgs, controls := resolveBenchTranscript(snap, &expanded)
		f := &FindState{Open: true, Query: "L"}
		_ = f.ensureMatches(m, visible, msgs, controls)

		queries := []string{"L", "Lo", "Loc", "Loca", "Locat", "Locate", "LocateC", "LocateCu", "LocateCur", "LocateCurs", "LocateCurso", "LocateCursor"}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			f.Query = queries[i%len(queries)]
			f.memoReady = false
			chatFindBenchSink = f.ensureMatches(m, visible, msgs, controls)
		}
	})

	b.Run("SplitStreamingTailDelta", func(b *testing.B) {
		s := newSplitFindBenchStore(totalMsgs)
		expanded := map[string]bool{}

		// Pre-generate two streaming snapshots sharing the same DurableHistoryProjectionKey().
		s.AppendStreamDelta("assistant", "chunkA ")
		tailA := baseTail
		tailA.Body = "Streaming response start chunkA "
		snapA := makeSplitFindSnap(s.Snapshot(), durable, []session.Message{tailA})

		s.AppendStreamDelta("assistant", "chunkB LocateCursor ")
		tailB := baseTail
		tailB.Body = "Streaming response start chunkA chunkB LocateCursor "
		snapB := makeSplitFindSnap(s.Snapshot(), durable, []session.Message{tailB})

		if !snapA.DurableHistoryProjectionKey().Valid() || snapA.DurableHistoryProjectionKey() != snapB.DurableHistoryProjectionKey() {
			b.Fatalf("expected valid stable DurableHistoryProjectionKey across streaming chunks")
		}
		if snapA.HistoryProjectionKey() == snapB.HistoryProjectionKey() {
			b.Fatalf("expected HistoryProjectionKey to change across streaming chunks")
		}
		mA, visA, msgsA, ctrlA := resolveBenchTranscript(snapA, &expanded)
		mB, visB, msgsB, ctrlB := resolveBenchTranscript(snapB, &expanded)

		f := &FindState{Open: true, Query: "LocateCursor"}
		_ = f.ensureMatches(mA, visA, msgsA, ctrlA)

		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			if i&1 == 0 {
				chatFindBenchSink = f.ensureMatches(mA, visA, msgsA, ctrlA)
			} else {
				chatFindBenchSink = f.ensureMatches(mB, visB, msgsB, ctrlB)
			}
		}
	})

	b.Run("PendingHandoffSnippetAndQuery", func(b *testing.B) {
		s := newSplitFindBenchStore(totalMsgs)
		expanded := map[string]bool{}
		snap := makeSplitFindSnap(s.Snapshot(), durable, []session.Message{baseTail})
		m, visible, msgs, controls := resolveBenchTranscript(snap, &expanded)
		list := &ui.ListState{}
		var uiCtx *ui.Context
		tt := ui.NewTester(func(c *ui.Context) { uiCtx = c }, 640, 360)
		tt.Frame()

		f := &FindState{}
		handoff := SearchHandoff{
			Query:   "LocateCursor",
			Snippet: "...EXACT_SNIPPET_MARKER_100 LocateCursor match target...",
		}

		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			f.pendingHandoff = &SearchHandoff{Query: handoff.Query, Snippet: handoff.Snippet}
			f.applyPendingHandoff(uiCtx, m, visible, msgs, controls, list)
			chatFindBenchSink = f.matches
		}
	})
}
