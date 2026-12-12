package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func buildFoldMemoTestMessages() []session.Message {
	coords := func(turn, step int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"data":{"turn":%d,"step":%d}}`, turn, step))
	}
	toolRaw := func(turn, step int, callID, name string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(
			`{"data":{"turn":%d,"step":%d,"call_id":%q,"name":%q,"status":"completed","arguments":"{\"path\":\"a.go\"}","output":"ok"}}`,
			turn, step, callID, name,
		))
	}
	return []session.Message{
		// Turn 0 (prefix turn)
		{ID: "u0", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Turn zero question", Raw: coords(0, 0)},
		{ID: "p0", Seq: 2, Role: "thinking", Kind: session.MessageKindThinking, Body: "Prefix thinking process alpha", Raw: coords(0, 0)},
		{ID: "t0-1", Seq: 3, Role: "tool", Kind: session.MessageKindTool, Body: "read_file", Raw: toolRaw(0, 0, "call-0-1", "read_file")},
		{ID: "t0-2", Seq: 4, Role: "tool", Kind: session.MessageKindTool, Body: "grep_search", Raw: toolRaw(0, 0, "call-0-2", "grep_search")},
		{ID: "a0", SourceMessageID: "a0", Seq: 5, Role: "assistant", Kind: session.MessageKindText, Body: "Turn zero final answer", Raw: coords(0, 1)},
		{ID: "e0", Seq: 6, Role: "status", Kind: session.MessageKindText, EventType: "turn/end", Raw: coords(0, 1)},
		// Turn 1 (prefix turn)
		{ID: "u1", Seq: 7, Role: "user", Kind: session.MessageKindText, Body: "Turn one question", Raw: coords(1, 0)},
		{ID: "p1", Seq: 8, Role: "thinking", Kind: session.MessageKindThinking, Body: "Prefix thinking process beta", Raw: coords(1, 0)},
		{ID: "a1", SourceMessageID: "a1", Seq: 9, Role: "assistant", Kind: session.MessageKindText, Body: "Turn one final answer", Raw: coords(1, 1)},
		{ID: "e1", Seq: 10, Role: "status", Kind: session.MessageKindText, EventType: "turn/end", Raw: coords(1, 1)},
		// Turn 2 (active/tail turn with multiple tools + thinking + streaming reply)
		{ID: "u2", Seq: 11, Role: "user", Kind: session.MessageKindText, Body: "Tail turn question", Raw: coords(2, 0)},
		{ID: "p2", Seq: 12, Role: "thinking", Kind: session.MessageKindThinking, Body: "Tail reasoning summary\n\nTail unique thought marker", Raw: coords(2, 0)},
		{ID: "t2-1", Seq: 13, Role: "tool", Kind: session.MessageKindTool, Body: "read_file", Raw: toolRaw(2, 0, "call-2-1", "read_file")},
		{ID: "t2-2", Seq: 14, Role: "tool", Kind: session.MessageKindTool, Body: "read_file", Raw: toolRaw(2, 0, "call-2-2", "read_file")},
		{ID: "t2-3", Seq: 15, Role: "tool", Kind: session.MessageKindTool, Body: "read_file", Raw: toolRaw(2, 0, "call-2-3", "read_file")},
		{ID: "a2", SourceMessageID: "a2", Seq: 16, Role: "assistant", Kind: session.MessageKindText, Body: "Tail reply body", Streaming: true, Raw: coords(2, 1)},
	}
}

func TestTranscriptFoldDecoupledFromTurnPrefixMemo(t *testing.T) {
	snap := session.New().Snapshot()
	snap.SelectedID = "fold-memo-session"
	snap.PlanHistoryBinding = "fold-memo-host"
	snap.ClientReady = true
	snap.Messages = buildFoldMemoTestMessages()

	expanded := map[string]bool{}
	var viewMemo transcriptViewMemo
	m := Model{
		Snapshot:         snap,
		ThinkingExpanded: &expanded,
		Preferences: settings.ChatPreferences{
			TranscriptView: "standard",
			CollapseTiming: "never",
		},
	}

	msgs1, controls1, _, _ := viewMemo.resolve(m)
	if !viewMemo.turnPrefix.ready || len(viewMemo.turnPrefix.prefixMsgs) == 0 {
		t.Fatalf("expected turnPrefix memo to be active, got ready=%v prefixLen=%d", viewMemo.turnPrefix.ready, len(viewMemo.turnPrefix.prefixMsgs))
	}
	prefixPtr := &viewMemo.turnPrefix.prefixMsgs[0]
	msgsPtr := &msgs1[0]

	// 1. Toggling row-level thinking / tool / turn-end fold keys must hit the
	// projection cache cleanly without rebuilding turnPrefix.
	rowKeys := []string{
		"p0",
		"p2",
		"tool-args:call-0-1",
		"tool-result:call-2-1",
		"turn-end:0",
	}
	for _, k := range rowKeys {
		expanded[k] = true
		msgs2, _, _, _ := viewMemo.resolve(m)
		if &viewMemo.turnPrefix.prefixMsgs[0] != prefixPtr {
			t.Fatalf("toggling row fold key %q rebuilt turnPrefix", k)
		}
		if len(msgs2) == 0 || &msgs2[0] != msgsPtr {
			t.Fatalf("toggling row fold key %q missed whole-transcript memo cache", k)
		}
	}

	// 2. Find a prefix turn/group control and a tail control via turnPrefix metadata.
	var prefixCtrlKey, tailCtrlKey string
	if len(viewMemo.turnPrefix.prefixControlStates) > 0 {
		prefixCtrlKey = viewMemo.turnPrefix.prefixControlStates[0].key
	}
	for _, k := range viewMemo.turnPrefix.lastTailControlKeys {
		if strings.HasPrefix(k, "transcript-group:") || strings.HasPrefix(k, "transcript-turn:") {
			tailCtrlKey = k
			break
		}
	}

	if tailCtrlKey != "" {
		wasTailOpen := controls1[tailCtrlKey].open
		expanded[tailCtrlKey] = !wasTailOpen
		_, controlsAfterTail, _, _ := viewMemo.resolve(m)
		if &viewMemo.turnPrefix.prefixMsgs[0] != prefixPtr {
			t.Fatalf("toggling tail transcript control %q rebuilt turnPrefix", tailCtrlKey)
		}
		if controlsAfterTail[tailCtrlKey].open == wasTailOpen {
			t.Fatalf("tail transcript control %q did not update state", tailCtrlKey)
		}
	}

	if prefixCtrlKey == "" {
		t.Fatalf("expected at least one prefix transcript control in controls=%v", controls1)
	}
	wasPrefixOpen := controls1[prefixCtrlKey].open
	expanded[prefixCtrlKey] = !wasPrefixOpen
	_, controlsAfterPrefix, _, _ := viewMemo.resolve(m)
	if &viewMemo.turnPrefix.prefixMsgs[0] == prefixPtr {
		t.Fatalf("toggling prefix transcript control %q failed to rebuild turnPrefix", prefixCtrlKey)
	}
	if controlsAfterPrefix[prefixCtrlKey].open == wasPrefixOpen {
		t.Fatalf("prefix transcript control %q state did not flip", prefixCtrlKey)
	}
}

func TestTranscriptSingleThinkingCollapseUpdatesUIWithoutRebuildingPrefix(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale("zh") })

	snap := session.New().Snapshot()
	snap.SelectedID = "fold-ui-session"
	snap.PlanHistoryBinding = "fold-ui-host"
	snap.ClientReady = true
	snap.Messages = buildFoldMemoTestMessages()

	expanded := map[string]bool{}
	m := &Model{
		List:               &ui.ListState{FollowEnd: true},
		Scroll:             &ui.ScrollState{},
		Inspector:          &InspectorNavigation{SessionID: "fold-ui-session"},
		SuppressStatus:     true,
		FullColumnViewport: true,
		ContentWidth:       560,
		ThemeID:            theme.IDDeepseekLight,
		Snapshot:           snap,
		ThinkingExpanded:   &expanded,
		Preferences: settings.ChatPreferences{
			TranscriptView: "standard",
			CollapseTiming: "never",
		},
	}

	var viewMemo transcriptViewMemo
	viewMemo.resolve(*m)
	for _, k := range viewMemo.turnPrefix.lastTailControlKeys {
		if strings.HasPrefix(k, "transcript-group:") {
			expanded[k] = true
		}
	}
	viewMemo.resolve(*m)
	if !viewMemo.turnPrefix.ready || len(viewMemo.turnPrefix.prefixMsgs) == 0 {
		t.Fatalf("expected turnPrefix ready")
	}
	prefixPtr := &viewMemo.turnPrefix.prefixMsgs[0]

	now := time.Unix(12000, 0)
	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 760, 480)
	tt.SetTime(now)
	tt.Frame()

	header, ok := tt.Find(i18n.T(i18n.KeyChatThinking))
	if !ok {
		t.Fatalf("expected visible thinking toggle header; texts=%v", tt.Texts())
	}

	_, wasVisible := tt.Find("Tail unique thought marker")
	tt.ClickAt(header.X+header.W/2, header.Y+header.H/2)
	now = now.Add(time.Second)
	tt.SetTime(now)
	tt.Frame()
	_, nowVisible := tt.Find("Tail unique thought marker")
	if nowVisible == wasVisible {
		t.Fatalf("clicking thinking header did not toggle visible thinking body (was=%v now=%v)", wasVisible, nowVisible)
	}
	viewMemo.resolve(*m)
	if &viewMemo.turnPrefix.prefixMsgs[0] != prefixPtr {
		t.Fatal("toggling single thinking block in UI rebuilt turnPrefix")
	}

	header, ok = tt.Find(i18n.T(i18n.KeyChatThinking))
	if !ok {
		t.Fatalf("expected thinking header before second click; texts=%v", tt.Texts())
	}
	tt.ClickAt(header.X+header.W/2, header.Y+header.H/2)
	now = now.Add(time.Second)
	tt.SetTime(now)
	tt.Frame()
	_, backVisible := tt.Find("Tail unique thought marker")
	if backVisible != wasVisible {
		t.Fatalf("second click did not restore thinking visibility (want=%v got=%v)", wasVisible, backVisible)
	}
	viewMemo.resolve(*m)
	if &viewMemo.turnPrefix.prefixMsgs[0] != prefixPtr {
		t.Fatal("second thinking toggle in UI rebuilt turnPrefix")
	}
}

func assertTranscriptResolveMatchesFresh(t *testing.T, label string, m Model, gotMsgs []session.Message, gotControls map[string]transcriptControl, gotTargets map[int]assistantActionTarget, gotKeys []transcriptMessageKey) {
	t.Helper()
	visible := visibleProjectedMessages(m.Snapshot)
	wantMsgs, wantControls := projectTranscript(visible, m)
	wantTargets := assistantActionTargets(wantMsgs)
	wantKeys := transcriptMessageKeys(m, wantMsgs)

	if len(gotMsgs) != len(wantMsgs) {
		t.Fatalf("%s: len(msgs)=%d, want %d", label, len(gotMsgs), len(wantMsgs))
	}
	for i := range wantMsgs {
		if gotMsgs[i].ID != wantMsgs[i].ID ||
			gotMsgs[i].Kind != wantMsgs[i].Kind ||
			gotMsgs[i].Role != wantMsgs[i].Role ||
			gotMsgs[i].Body != wantMsgs[i].Body ||
			gotMsgs[i].Args != wantMsgs[i].Args ||
			gotMsgs[i].Streaming != wantMsgs[i].Streaming ||
			gotMsgs[i].Seq != wantMsgs[i].Seq {
			t.Fatalf("%s: msg[%d] mismatch:\n got: %+v\nwant: %+v", label, i, gotMsgs[i], wantMsgs[i])
		}
		if (gotMsgs[i].Tool == nil) != (wantMsgs[i].Tool == nil) {
			t.Fatalf("%s: msg[%d].Tool nil mismatch", label, i)
		}
		if gotMsgs[i].Tool != nil && (gotMsgs[i].Tool.Name != wantMsgs[i].Tool.Name ||
			gotMsgs[i].Tool.State != wantMsgs[i].Tool.State ||
			gotMsgs[i].Tool.Arguments != wantMsgs[i].Tool.Arguments) {
			t.Fatalf("%s: msg[%d].Tool mismatch:\n got: %+v\nwant: %+v", label, i, gotMsgs[i].Tool, wantMsgs[i].Tool)
		}
	}
	if len(gotControls) != len(wantControls) {
		t.Fatalf("%s: len(controls)=%d, want %d", label, len(gotControls), len(wantControls))
	}
	for k, wc := range wantControls {
		gc, ok := gotControls[k]
		if !ok {
			t.Fatalf("%s: missing control %q", label, k)
		}
		if gc.key != wc.key || gc.label != wc.label || gc.open != wc.open || gc.running != wc.running || len(gc.members) != len(wc.members) {
			t.Fatalf("%s: control %q mismatch:\n got: %+v\nwant: %+v", label, k, gc, wc)
		}
	}
	if len(gotTargets) != len(wantTargets) {
		t.Fatalf("%s: len(actionTargets)=%d, want %d", label, len(gotTargets), len(wantTargets))
	}
	for idx, wt := range wantTargets {
		gt, ok := gotTargets[idx]
		if !ok || gt.endSeq != wt.endSeq || gt.latest != wt.latest || gt.message.ID != wt.message.ID || gt.message.Body != wt.message.Body {
			t.Fatalf("%s: actionTarget[%d] mismatch:\n got: %+v\nwant: %+v", label, idx, gt, wt)
		}
	}
	if len(gotKeys) != len(wantKeys) {
		t.Fatalf("%s: len(messageKeys)=%d, want %d", label, len(gotKeys), len(wantKeys))
	}
	for i := range wantKeys {
		if gotKeys[i] != wantKeys[i] {
			t.Fatalf("%s: messageKeys[%d] = %+v, want %+v", label, i, gotKeys[i], wantKeys[i])
		}
	}
}

func TestTranscriptViewMemoStreamingProcessTailEquivalence(t *testing.T) {
	coords := func(turn, step int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"data":{"turn":%d,"step":%d}}`, turn, step))
	}
	basePrefix := func() []session.Message {
		return []session.Message{
			{ID: "u0", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Turn zero", Raw: coords(0, 0)},
			{ID: "a0", SourceMessageID: "a0", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "Done zero", Raw: coords(0, 1)},
			{ID: "e0", Seq: 3, Role: "status", Kind: session.MessageKindText, EventType: "turn/end", Raw: coords(0, 1)},
			{ID: "u1", Seq: 4, Role: "user", Kind: session.MessageKindText, Body: "Turn one", Raw: coords(1, 0)},
		}
	}

	modes := []struct {
		name     string
		mode     string
		openTail bool
	}{
		{name: "standard-collapsed", mode: "standard", openTail: false},
		{name: "standard-expanded", mode: "standard", openTail: true},
		{name: "detailed", mode: "detailed", openTail: false},
		{name: "verbose", mode: "verbose", openTail: false},
	}

	for _, mc := range modes {
		t.Run("thinking/"+mc.name, func(t *testing.T) {
			msgs := append(basePrefix(), session.Message{
				ID:        "live-think",
				TurnSeq:   4,
				Role:      "thinking",
				Kind:      session.MessageKindThinking,
				Body:      "Initial thought",
				Streaming: true,
			})
			expanded := map[string]bool{}
			if mc.openTail {
				expanded["transcript-group:host:sess-think-"+mc.name+":live-think:0"] = true
			}
			var memo transcriptViewMemo
			chunks := []string{
				"Initial thought",
				"Initial thought  with\tmore\nwords",
				strings.Repeat("reasoning ", 40),
			}
			var firstPrefixPtr *session.Message
			for i, body := range chunks {
				msgs[len(msgs)-1].Body = body
				snap := session.New().Snapshot()
				snap.SelectedID = "sess-think-" + mc.name
				snap.PlanHistoryBinding = "host"
				snap.Messages = append([]session.Message(nil), msgs...)
				m := Model{
					Snapshot:         snap,
					ThinkingExpanded: &expanded,
					Preferences: settings.ChatPreferences{
						TranscriptView: mc.mode,
						CollapseTiming: "never",
					},
				}
				_ = projectChatMessages(snap)
				gotMsgs, gotControls, gotTargets, gotKeys := memo.resolve(m)
				assertTranscriptResolveMatchesFresh(t, fmt.Sprintf("chunk-%d", i), m, gotMsgs, gotControls, gotTargets, gotKeys)
				if i == 0 && len(memo.turnPrefix.prefixMsgs) > 0 {
					firstPrefixPtr = &memo.turnPrefix.prefixMsgs[0]
				} else if firstPrefixPtr != nil && &memo.turnPrefix.prefixMsgs[0] != firstPrefixPtr {
					t.Fatalf("chunk %d unexpectedly rebuilt turnPrefix", i)
				}
			}
		})

		t.Run("tool/"+mc.name, func(t *testing.T) {
			msgs := append(basePrefix(), session.Message{
				ID:        "tool:live-1",
				TurnSeq:   4,
				Role:      "tool",
				Kind:      session.MessageKindTool,
				Body:      "read_file",
				Args:      `{"path":"internal/`,
				Streaming: true,
				Tool: &session.ToolCallView{
					CallID:    "live-1",
					Name:      "read_file",
					Arguments: `{"path":"internal/`,
					State:     "preparing",
				},
			})
			expanded := map[string]bool{}
			if mc.openTail {
				expanded["transcript-group:host:sess-tool-"+mc.name+":tool:live-1:0"] = true
			}
			var memo transcriptViewMemo
			argChunks := []string{
				`{"path":"internal/`,
				`{"path":"internal/ui/chat/`,
				`{"path":"internal/ui/chat/chat.go"}`,
				`null`,
			}
			for i, args := range argChunks {
				msgs[len(msgs)-1].Args = args
				msgs[len(msgs)-1].Tool = &session.ToolCallView{
					CallID:    "live-1",
					Name:      "read_file",
					Arguments: args,
					State:     "preparing",
				}
				snap := session.New().Snapshot()
				snap.SelectedID = "sess-tool-" + mc.name
				snap.PlanHistoryBinding = "host"
				snap.Messages = append([]session.Message(nil), msgs...)
				m := Model{
					Snapshot:         snap,
					ThinkingExpanded: &expanded,
					Preferences: settings.ChatPreferences{
						TranscriptView: mc.mode,
						CollapseTiming: "never",
					},
				}
				_ = projectChatMessages(snap)
				gotMsgs, gotControls, gotTargets, gotKeys := memo.resolve(m)
				assertTranscriptResolveMatchesFresh(t, fmt.Sprintf("chunk-%d", i), m, gotMsgs, gotControls, gotTargets, gotKeys)
			}
		})

		t.Run("thinking-after-running-tool/"+mc.name, func(t *testing.T) {
			msgs := append(basePrefix(),
				session.Message{
					ID:      "tool:earlier-run",
					Seq:     5,
					TurnSeq: 4,
					Role:    "tool",
					Kind:    session.MessageKindTool,
					Body:    "bash",
					Tool: &session.ToolCallView{
						CallID:    "earlier-run",
						Name:      "bash",
						Arguments: `{"command":"go test ./..."}`,
						State:     "running",
					},
				},
				session.Message{
					ID:        "live-think-after-tool",
					TurnSeq:   4,
					Role:      "thinking",
					Kind:      session.MessageKindThinking,
					Body:      "Waiting for test output",
					Streaming: true,
				},
			)
			expanded := map[string]bool{}
			ctrlKey := "transcript-group:host:sess-after-" + mc.name + ":live-think-after-tool:0"
			if mc.openTail {
				expanded[ctrlKey] = true
			}
			var memo transcriptViewMemo
			chunks := []string{
				"Waiting for test output",
				"Still analyzing test failures across packages",
			}
			for i, body := range chunks {
				msgs[len(msgs)-1].Body = body
				snap := session.New().Snapshot()
				snap.SelectedID = "sess-after-" + mc.name
				snap.PlanHistoryBinding = "host"
				snap.Messages = append([]session.Message(nil), msgs...)
				m := Model{
					Snapshot:         snap,
					ThinkingExpanded: &expanded,
					Preferences: settings.ChatPreferences{
						TranscriptView: mc.mode,
						CollapseTiming: "never",
					},
				}
				_ = projectChatMessages(snap)
				gotMsgs, gotControls, gotTargets, gotKeys := memo.resolve(m)
				assertTranscriptResolveMatchesFresh(t, fmt.Sprintf("chunk-%d", i), m, gotMsgs, gotControls, gotTargets, gotKeys)
				if mc.mode == "standard" {
					ctrl, ok := gotControls[ctrlKey]
					if !ok || !strings.Contains(ctrl.label, "go test ./...") {
						t.Fatalf("chunk %d: expected earlier running tool label preserved, got %+v", i, ctrl)
					}
				}
			}
		})
	}
}
