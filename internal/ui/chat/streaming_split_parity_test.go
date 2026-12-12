package chat

import (
	"fmt"
	"strings"
	"testing"

	"whaleisle/internal/store/session"
)

func splitViewFromFlat(flat session.ViewState) session.ViewState {
	split := flat
	n := len(flat.Messages)
	if n >= 2 {
		durable := make([]session.Message, n-1)
		copy(durable, flat.Messages[:n-1])
		tail := []session.Message{flat.Messages[n-1]}
		split.Messages = nil
		split.DurableMessages = durable[:len(durable):len(durable)]
		split.StreamingTail = tail[:len(tail):len(tail)]
	}
	return split
}

func TestChatRenderMemoSplitParity(t *testing.T) {
	messages := buildStreamingChatMessages(80)

	flatSnap := session.New().Snapshot()
	flatSnap.SelectedID = "parity-session-flat"
	flatSnap.PlanHistoryBinding = "parity-binding"
	flatSnap.Messages = messages
	flatSnap.Items = []session.Item{{SessionID: flatSnap.SelectedID, Running: true}}

	splitSnap := splitViewFromFlat(flatSnap)
	splitSnap.SelectedID = "parity-session-split"
	splitSnap.Items = []session.Item{{SessionID: splitSnap.SelectedID, Running: true}}

	flatProj := projectChatMessages(flatSnap)
	splitProj := projectChatMessages(splitSnap)
	if len(splitProj) != len(flatProj) {
		t.Fatalf("projectChatMessages len split=%d flat=%d", len(splitProj), len(flatProj))
	}
	for i := range flatProj {
		if splitProj[i].ID != flatProj[i].ID || splitProj[i].Body != flatProj[i].Body || splitProj[i].Kind != flatProj[i].Kind {
			t.Fatalf("projectChatMessages mismatch at %d: split=(%q,%q,%q) flat=(%q,%q,%q)",
				i, splitProj[i].ID, splitProj[i].Kind, splitProj[i].Body, flatProj[i].ID, flatProj[i].Kind, flatProj[i].Body)
		}
	}

	flatVis := visibleProjectedMessages(flatSnap)
	splitVis := visibleProjectedMessages(splitSnap)
	if len(splitVis) != len(flatVis) {
		t.Fatalf("visibleProjectedMessages len split=%d flat=%d", len(splitVis), len(flatVis))
	}

	flatEditSeq, flatTextOnly := projectedLatestEditable(flatSnap)
	splitEditSeq, splitTextOnly := projectedLatestEditable(splitSnap)
	if splitEditSeq != flatEditSeq || splitTextOnly != flatTextOnly {
		t.Fatalf("projectedLatestEditable split=(%v,%v) flat=(%v,%v)", splitEditSeq, splitTextOnly, flatEditSeq, flatTextOnly)
	}

	flatAnchors := turnAnchorsFromSnapshot(flatSnap)
	splitAnchors := turnAnchorsFromSnapshot(splitSnap)
	if len(splitAnchors) != len(flatAnchors) {
		t.Fatalf("turnAnchorsFromSnapshot len split=%d flat=%d", len(splitAnchors), len(flatAnchors))
	}

	flatStatus := deriveRunningTurnStatus(flatSnap, "")
	splitStatus := deriveRunningTurnStatus(splitSnap, "")
	if splitStatus != flatStatus {
		t.Fatalf("deriveRunningTurnStatus split=%+v flat=%+v", splitStatus, flatStatus)
	}

	flatTodo := projectedTodoBaselines(flatSnap)
	splitTodo := projectedTodoBaselines(splitSnap)
	if len(splitTodo) != len(flatTodo) {
		t.Fatalf("projectedTodoBaselines len split=%d flat=%d", len(splitTodo), len(flatTodo))
	}

	// Simulate a second streaming tick updating only StreamingTail and verify
	// split projection still matches flat projection.
	messages2 := append([]session.Message(nil), messages...)
	messages2[len(messages2)-1].Body += " more tokens"
	flatSnap2 := session.New().Snapshot()
	flatSnap2.SelectedID = flatSnap.SelectedID
	flatSnap2.PlanHistoryBinding = flatSnap.PlanHistoryBinding
	flatSnap2.Messages = messages2
	splitSnap2 := splitViewFromFlat(flatSnap2)
	splitSnap2.SelectedID = splitSnap.SelectedID

	flatProj2 := projectChatMessages(flatSnap2)
	splitProj2 := projectChatMessages(splitSnap2)
	if len(splitProj2) != len(flatProj2) || splitProj2[len(splitProj2)-1].Body != flatProj2[len(flatProj2)-1].Body {
		t.Fatalf("streaming tick parity failed: splitLen=%d flatLen=%d", len(splitProj2), len(flatProj2))
	}
}

func BenchmarkChatStreamingFrameSplit(b *testing.B) {
	for _, count := range []int{2000, 8000} {
		b.Run(fmt.Sprintf("messages_%d_split", count), func(b *testing.B) {
			messages := buildStreamingChatMessages(count)
			durable := make([]session.Message, len(messages)-1)
			copy(durable, messages[:len(messages)-1])
			durable = durable[:len(durable):len(durable)]
			tailMsg := messages[len(messages)-1]

			var viewMemo transcriptViewMemo
			expanded := map[string]bool{}
			var sb strings.Builder
			sb.WriteString("Streaming reply: ")

			warmSnap := session.New().Snapshot()
			warmSnap.SelectedID = fmt.Sprintf("bench-split-session-%d", count)
			warmSnap.PlanHistoryBinding = "bench-binding"
			warmSnap.Messages = nil
			warmSnap.DurableMessages = durable
			warmSnap.StreamingTail = []session.Message{tailMsg}
			_ = projectChatMessages(warmSnap)
			_, _, _, _ = viewMemo.resolve(Model{Snapshot: warmSnap, ThinkingExpanded: &expanded})
			_ = projectedTodoBaselines(warmSnap)

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				sb.WriteString("chunk ")
				tailMsg.Body = sb.String()
				snap := session.New().Snapshot()
				snap.SelectedID = warmSnap.SelectedID
				snap.PlanHistoryBinding = "bench-binding"
				snap.Messages = nil
				snap.DurableMessages = durable
				snap.StreamingTail = []session.Message{tailMsg}
				m := Model{
					Snapshot:         snap,
					ThinkingExpanded: &expanded,
				}
				_ = projectChatMessages(snap)
				msgs, _, _, _ := viewMemo.resolve(m)
				_ = projectedTodoBaselines(snap)
				if len(msgs) == 0 {
					b.Fatal("empty messages")
				}
			}
		})
	}
}
