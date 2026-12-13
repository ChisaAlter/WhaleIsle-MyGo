package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh/events"
	"whaleisle/internal/store/session"
)

func buildLongTrajectoryBenchSnapshot(turns, toolsPerTurn, reqCount int) session.ViewState {
	msgs := make([]session.Message, 0, 2+turns*(2+toolsPerTurn*2))
	headers := make([]session.TrajectoryRequestHeader, 0, reqCount)
	reqs := make([]session.TrajectoryRequest, 0, reqCount)

	seq := 1.0
	msgs = append(msgs, session.Message{
		ID:        "sp-1",
		Seq:       seq,
		Kind:      session.MessageKindSystemPrompt,
		Role:      "system",
		EventType: "system-prompt",
		Body:      "Initial system prompt.\n" + strings.Repeat("Rule line for policy.\n", 20),
	})
	seq++

	baseTools := []events.RequestHeaderDataHeaderToolsItem{
		{Name: "read", Description: "Read file contents", Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}},
		{Name: "bash", Description: "Execute shell command", Parameters: map[string]any{"type": "object", "properties": map[string]any{"cmd": map[string]any{"type": "string"}}}},
		{Name: "edit", Description: "Edit file in place", Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "diff": map[string]any{"type": "string"}}}},
	}
	headers = append(headers, session.TrajectoryRequestHeader{
		Seq:    seq,
		Header: session.RequestInspectionHeader{Tools: baseTools},
	})
	seq++

	payloadChunk := strings.Repeat("benchmark-payload-segment-", 80) // ~2 KB
	reqIdx := 0
	for t := 1; t <= turns; t++ {
		turnVal := float64(t)
		stepVal := 1.0
		tStart := 1000.0 * seq
		tEnd := tStart + 500.0
		msgs = append(msgs, session.Message{
			ID:               fmt.Sprintf("u-%d", t),
			Seq:              seq,
			Role:             "user",
			Kind:             session.MessageKindText,
			Body:             fmt.Sprintf("Turn %d user prompt requesting investigation", t),
			ConversationTurn: &turnVal,
			EventTime:        tStart,
		})
		seq++

		if reqIdx < reqCount {
			reqStartSeq := seq
			if reqIdx == reqCount-1 {
				// Second system prompt + expanded toolset near the end for history-diff.
				msgs = append(msgs, session.Message{
					ID:        "sp-2",
					Seq:       seq,
					Kind:      session.MessageKindSystemPrompt,
					Role:      "system",
					EventType: "system-prompt-update",
					Body:      "Updated system prompt.\n" + strings.Repeat("Rule line for policy.\n", 20) + "Extra rule.\n",
				})
				seq++
				expandedTools := append(append([]events.RequestHeaderDataHeaderToolsItem(nil), baseTools...),
					events.RequestHeaderDataHeaderToolsItem{Name: "search", Description: "Search workspace", Parameters: map[string]any{"type": "object"}},
				)
				headers = append(headers, session.TrajectoryRequestHeader{
					Seq:    seq,
					Header: session.RequestInspectionHeader{Tools: expandedTools},
				})
				seq++
				reqStartSeq = seq
			} else if reqIdx > 0 {
				headers = append(headers, session.TrajectoryRequestHeader{
					Seq:    seq,
					Header: session.RequestInspectionHeader{Tools: baseTools},
				})
				seq++
				reqStartSeq = seq
			}
			resSeq := seq + 1
			reqs = append(reqs, session.TrajectoryRequest{
				ID:          fmt.Sprintf("req-%d", reqIdx+1),
				Purpose:     "assistant",
				Status:      "completed",
				StartSeq:    reqStartSeq,
				ResultSeq:   &resSeq,
				Turn:        &turnVal,
				Step:        &stepVal,
				StartedAt:   &tStart,
				CompletedAt: &tEnd,
				Usage:       json.RawMessage(`{"inputTokens":1200,"outputTokens":450,"reasoningTokens":100,"totalTokens":1750}`),
				Events: []json.RawMessage{
					json.RawMessage(fmt.Sprintf(`{"type":"assistant/attempt","seq":%.0f,"data":{"payload":%q}}`, reqStartSeq, payloadChunk)),
					json.RawMessage(fmt.Sprintf(`{"type":"assistant/complete","seq":%.0f,"data":{"payload":%q}}`, resSeq, payloadChunk)),
				},
			})
			reqIdx++
		}

		msgs = append(msgs, session.Message{
			ID:               fmt.Sprintf("a-%d", t),
			Seq:              seq,
			Role:             "assistant",
			Kind:             session.MessageKindText,
			Body:             fmt.Sprintf("Assistant response for turn %d", t),
			ConversationTurn: &turnVal,
			ConversationStep: &stepVal,
			TrajectoryTime:   &session.TrajectoryTiming{OperationID: fmt.Sprintf("assistant:%d", t), StartedAt: &tStart, CompletedAt: &tEnd, Closed: true},
		})
		seq++

		for k := 1; k <= toolsPerTurn; k++ {
			callID := fmt.Sprintf("call-%d-%d", t, k)
			rawCall := json.RawMessage(fmt.Sprintf(`{"type":"tool/call","data":{"callId":%q,"name":"bash","args":{"cmd":"echo %d","pad":%q}}}`, callID, k, payloadChunk))
			rawRes := json.RawMessage(fmt.Sprintf(`{"type":"tool/result","data":{"message":{"toolCallId":%q},"output":%q}}`, callID, payloadChunk))
			msgs = append(msgs, session.Message{
				ID:               fmt.Sprintf("tc-%d-%d", t, k),
				Seq:              seq,
				Role:             "assistant",
				Kind:             session.MessageKindTool,
				EventType:        "tool/call",
				Body:             "bash",
				Args:             fmt.Sprintf(`{"cmd":"echo %d"}`, k),
				Raw:              rawCall,
				ConversationTurn: &turnVal,
				ConversationStep: &stepVal,
				TrajectoryTime:   &session.TrajectoryTiming{OperationID: "tool:" + callID, StartedAt: &tStart, CompletedAt: &tEnd, Closed: true},
			})
			seq++
			msgs = append(msgs, session.Message{
				ID:               fmt.Sprintf("tr-%d-%d", t, k),
				Seq:              seq,
				Role:             "tool",
				Kind:             session.MessageKindTool,
				EventType:        "tool/result",
				Body:             fmt.Sprintf("ok %d", k),
				Raw:              rawRes,
				ConversationTurn: &turnVal,
				ConversationStep: &stepVal,
			})
			seq++
		}
	}

	return session.ViewState{
		SelectedID:               "bench-session",
		PlanHistoryBinding:       "bench-binding",
		Messages:                 msgs,
		TrajectoryRequests:       reqs,
		TrajectoryRequestHeaders: headers,
	}
}

func BenchmarkTrajectoryViewSteadyFrame(b *testing.B) {
	for _, tc := range []struct {
		name         string
		turns        int
		toolsPerTurn int
		reqs         int
	}{
		{"msgs_300_reqs_20", 30, 4, 20},
		{"msgs_1000_reqs_40", 100, 4, 40},
	} {
		b.Run(tc.name, func(b *testing.B) {
			snap := buildLongTrajectoryBenchSnapshot(tc.turns, tc.toolsPerTurn, tc.reqs)
			selected := fmt.Sprintf("tc-%d-1", tc.turns)
			tab := "overview"
			query := ""
			turnsFold := false
			callsFold := false
			var list ui.ListState

			tt := ui.NewTester(func(c *ui.Context) {
				TrajectoryView(c, TrajectoryModel{
					Snapshot:       snap,
					PaneWidth:      1100,
					SelectedID:     &selected,
					DetailTab:      &tab,
					SearchQuery:    &query,
					TurnsCollapsed: &turnsFold,
					CallsCollapsed: &callsFold,
					List:           &list,
				})
			}, 1100, 720)

			// Warm up initial frame.
			tt.Frame()

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				tt.Frame()
			}
		})
	}
}

func BenchmarkTrajectoryFoldLargeTurn(b *testing.B) {
	rawPad := strings.Repeat("x", 4096)
	for _, kCount := range []int{20, 60, 120} {
		b.Run(fmt.Sprintf("tools_%d", kCount), func(b *testing.B) {
			turn1, step1 := 1.0, 1.0
			msgs := make([]session.Message, 0, 2+kCount)
			msgs = append(msgs, session.Message{
				ID:               "u1",
				Seq:              1,
				Role:             "user",
				Kind:             session.MessageKindText,
				Body:             "Run large turn",
				ConversationTurn: &turn1,
			})
			for k := 1; k <= kCount; k++ {
				msgs = append(msgs, session.Message{
					ID:               fmt.Sprintf("tc-%d", k),
					Seq:              float64(k + 1),
					Role:             "assistant",
					Kind:             session.MessageKindTool,
					EventType:        "tool/call",
					Body:             "bash",
					Args:             fmt.Sprintf(`{"cmd":"step %d"}`, k),
					Raw:              json.RawMessage(fmt.Sprintf(`{"type":"tool/call","data":{"callId":"c%d","payload":%q}}`, k, rawPad)),
					ConversationTurn: &turn1,
					ConversationStep: &step1,
				})
			}
			all := trajectoryAllRows(msgs, "")

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var state trajectoryFoldState
				_ = state.rows(all, "", true, false)
			}
		})
	}
}

func BenchmarkTrajectoryHistoryDiffSteadyFrame(b *testing.B) {
	snap := buildLongTrajectoryBenchSnapshot(60, 4, 30)
	selected := "tc-60-1"
	tab := "history-diff"
	query := ""
	turnsFold := false
	callsFold := false
	var list ui.ListState

	tt := ui.NewTester(func(c *ui.Context) {
		TrajectoryView(c, TrajectoryModel{
			Snapshot:       snap,
			PaneWidth:      1100,
			SelectedID:     &selected,
			DetailTab:      &tab,
			SearchQuery:    &query,
			TurnsCollapsed: &turnsFold,
			CallsCollapsed: &callsFold,
			List:           &list,
		})
	}, 1100, 720)

	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		tt.Frame()
	}
}
