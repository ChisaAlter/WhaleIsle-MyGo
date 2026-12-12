package chat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/theme"
)

func TestWorkflowExpandedReadOnlyOnCacheMiss(t *testing.T) {
	if got := workflowExpanded(nil, "k", false); got != false {
		t.Fatalf("workflowExpanded(nil, false) = %v, want false", got)
	}
	if got := workflowExpanded(nil, "k", true); got != true {
		t.Fatalf("workflowExpanded(nil, true) = %v, want true", got)
	}

	var nilMap map[string]bool
	if got := workflowExpanded(&nilMap, "missing-false", false); got != false {
		t.Fatalf("workflowExpanded(&nilMap, false) = %v, want false", got)
	}
	if nilMap != nil {
		t.Fatalf("workflowExpanded allocated *state on cache miss: %+v", nilMap)
	}
	if got := workflowExpanded(&nilMap, "missing-true", true); got != true {
		t.Fatalf("workflowExpanded(&nilMap, true) = %v, want true", got)
	}
	if nilMap != nil {
		t.Fatalf("workflowExpanded allocated *state on cache miss with initial=true: %+v", nilMap)
	}

	expanded := map[string]bool{}
	if got := workflowExpanded(&expanded, "transcript-turn:s:1", false); got != false {
		t.Fatalf("workflowExpanded(&expanded, false) = %v, want false", got)
	}
	if got := workflowExpanded(&expanded, "transcript-group:s:g1:2", true); got != true {
		t.Fatalf("workflowExpanded(&expanded, true) = %v, want true", got)
	}
	if len(expanded) != 0 {
		t.Fatalf("workflowExpanded mutated *state on cache miss: %+v", expanded)
	}

	expanded["explicit-true"] = true
	expanded["explicit-false"] = false
	if got := workflowExpanded(&expanded, "explicit-true", false); !got {
		t.Fatalf("workflowExpanded did not return stored true override")
	}
	if got := workflowExpanded(&expanded, "explicit-false", true); got {
		t.Fatalf("workflowExpanded did not return stored false override")
	}
}

func TestWorkflowToggleSparseOverrides(t *testing.T) {
	// Nil pointer is a safe no-op.
	workflowToggle(nil, "k", false)

	// Initial=false allocates only on write, sets true, then deletes on toggle back.
	var state map[string]bool
	workflowToggle(&state, "turn-1", false)
	if state == nil || !state["turn-1"] || len(state) != 1 {
		t.Fatalf("first toggle from false default = %+v, want map[turn-1:true]", state)
	}
	workflowToggle(&state, "turn-1", false)
	if len(state) != 0 {
		t.Fatalf("second toggle back to false default left lingering entry: %+v", state)
	}

	// Initial=true stores explicit false on first toggle so deferred controls stay collapsed.
	var deferred map[string]bool
	workflowToggle(&deferred, "group-1", true)
	v, ok := deferred["group-1"]
	if !ok || v {
		t.Fatalf("first toggle from true default = %+v, want explicit false entry", deferred)
	}
	workflowToggle(&deferred, "group-1", true)
	if !deferred["group-1"] {
		t.Fatalf("second toggle from explicit false = %+v, want true", deferred)
	}
}

func TestProjectTranscript2000MessagesLeavesThinkingExpandedEmpty(t *testing.T) {
	messages := buildStreamingChatMessages(2000)
	expanded := map[string]bool{}
	snap := session.New().Snapshot()
	snap.SelectedID = "sparse-2000"
	snap.PlanHistoryBinding = "sparse-binding"
	snap.Messages = messages

	var viewMemo transcriptViewMemo
	msgs, controls, _, _ := viewMemo.resolve(Model{
		Snapshot:         snap,
		ThinkingExpanded: &expanded,
	})
	if len(msgs) == 0 || len(controls) == 0 {
		t.Fatalf("expected projected messages and controls, got msgs=%d controls=%d", len(msgs), len(controls))
	}
	if len(expanded) != 0 {
		t.Fatalf("projecting 2000 messages without toggles populated ThinkingExpanded with %d entries", len(expanded))
	}
}

func TestNextInputDeferredGroupCollapsesOnFirstClickAndUntouchedTurnsCollapseOnNextInput(t *testing.T) {
	raw := func(turn int) json.RawMessage {
		return json.RawMessage(`{"data":{"turn":` + string(rune('0'+turn)) + `,"step":1,"reason":{"kind":"completed"}}}`)
	}
	baseMsgs := []session.Message{
		{ID: "u1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Turn 1 prompt", Raw: raw(1)},
		{ID: "think1", Seq: 2, Role: "assistant", Kind: session.MessageKindThinking, Body: "Turn 1 thought", Raw: raw(1)},
		{ID: "answer1", Seq: 3, Role: "assistant", Kind: session.MessageKindText, Body: "Turn 1 answer", Raw: raw(1)},
		{ID: "end1", Seq: 4, Role: "status", Kind: session.MessageKindText, EventType: "turn/end", Raw: raw(1)},
	}
	expanded := map[string]bool{}
	snap := session.New().Snapshot()
	snap.SelectedID = "next-input-session"
	snap.PlanHistoryBinding = "next-input-binding"
	snap.ClientReady = true
	snap.Messages = append([]session.Message(nil), baseMsgs...)

	m := &Model{
		List:               &ui.ListState{FollowEnd: true},
		Scroll:             &ui.ScrollState{},
		SuppressStatus:     true,
		FullColumnViewport: true,
		ContentWidth:       560,
		ThemeID:            theme.IDDeepseekLight,
		Snapshot:           snap,
		ThinkingExpanded:   &expanded,
		Preferences: settings.ChatPreferences{
			TranscriptView: "standard",
			CollapseTiming: "next-input",
		},
	}

	// Before any click, the deferred process group is open and ThinkingExpanded stays empty.
	_, controls := projectTranscript(m.Snapshot.Messages, *m)
	var groupKey, groupLabel string
	for k, ctrl := range controls {
		if strings.HasPrefix(k, "transcript-group:") {
			groupKey, groupLabel = k, ctrl.label
			if !ctrl.open {
				t.Fatalf("deferred process group %q started collapsed under next-input", k)
			}
		}
	}
	if groupKey == "" {
		t.Fatalf("expected a deferred transcript-group control, got %+v", controls)
	}
	if len(expanded) != 0 {
		t.Fatalf("projection mutated ThinkingExpanded before click: %+v", expanded)
	}

	// Render and click the deferred process group once; it must collapse on the first click.
	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 760, 480)
	tt.Frame()
	if err := tt.Click(groupLabel); err != nil {
		t.Fatalf("click deferred process group %q: %v", groupLabel, err)
	}
	tt.Frame()

	v, ok := expanded[groupKey]
	if !ok || v {
		t.Fatalf("first click on deferred group %q did not store false override: %+v", groupKey, expanded)
	}
	_, controlsAfterClick := projectTranscript(m.Snapshot.Messages, *m)
	if controlsAfterClick[groupKey].open {
		t.Fatalf("deferred process group %q remained open after first click", groupKey)
	}

	// A second untouched completed turn under next-input stays open until subsequent user input,
	// then collapses automatically once the next user message arrives.
	untouchedMsgs := []session.Message{
		{ID: "u2", Seq: 10, Role: "user", Kind: session.MessageKindText, Body: "Turn 2 prompt", Raw: raw(2)},
		{ID: "think2", Seq: 11, Role: "assistant", Kind: session.MessageKindThinking, Body: "Turn 2 thought", Raw: raw(2)},
		{ID: "answer2", Seq: 12, Role: "assistant", Kind: session.MessageKindText, Body: "Turn 2 answer", Raw: raw(2)},
		{ID: "end2", Seq: 13, Role: "status", Kind: session.MessageKindText, EventType: "turn/end", Raw: raw(2)},
	}
	untouchedExpanded := map[string]bool{}
	untouchedModel := *m
	untouchedModel.ThinkingExpanded = &untouchedExpanded
	rowsBeforeInput, _ := projectTranscript(untouchedMsgs, untouchedModel)
	hasID := func(rows []session.Message, id string) bool {
		for _, r := range rows {
			if r.ID == id {
				return true
			}
		}
		return false
	}
	if !hasID(rowsBeforeInput, "think2") {
		t.Fatal("untouched turn folded before subsequent user input")
	}
	if len(untouchedExpanded) != 0 {
		t.Fatalf("untouched projection mutated ThinkingExpanded: %+v", untouchedExpanded)
	}

	untouchedMsgs = append(untouchedMsgs, session.Message{
		ID: "u3", Seq: 14, Role: "user", Kind: session.MessageKindText, Body: "Follow-up prompt", Raw: raw(3),
	})
	rowsAfterInput, _ := projectTranscript(untouchedMsgs, untouchedModel)
	if hasID(rowsAfterInput, "think2") {
		t.Fatal("subsequent user input did not collapse untouched completed turn")
	}
	if len(untouchedExpanded) != 0 {
		t.Fatalf("subsequent projection mutated ThinkingExpanded: %+v", untouchedExpanded)
	}
}

func TestMemoKeyAndControlStatesDetectToggleOpenAndDeleteBackToDefault(t *testing.T) {
	snap := session.New().Snapshot()
	snap.SelectedID = "memo-sparse"
	snap.PlanHistoryBinding = "memo-binding"
	snap.ClientReady = true
	snap.Messages = buildFoldMemoTestMessages()

	expanded := map[string]bool{}
	m := Model{
		Snapshot:         snap,
		ThinkingExpanded: &expanded,
		Preferences: settings.ChatPreferences{
			TranscriptView: "standard",
		},
	}

	var viewMemo transcriptViewMemo
	_, controls1, _, _ := viewMemo.resolve(m)
	if len(expanded) != 0 {
		t.Fatalf("initial resolve mutated ThinkingExpanded: %+v", expanded)
	}
	keyInitial, ok := makeTranscriptViewMemoKey(m)
	if !ok || keyInitial.expandedLen != 0 {
		t.Fatalf("expected valid initial memo key with expandedLen=0, got ok=%v len=%d", ok, keyInitial.expandedLen)
	}

	var turnKey string
	for k := range controls1 {
		if strings.HasPrefix(k, "transcript-turn:") {
			turnKey = k
			break
		}
	}
	if turnKey == "" {
		t.Fatalf("expected transcript-turn control, got %+v", controls1)
	}

	// Toggle open: memo key changes and control becomes open.
	workflowToggle(&expanded, turnKey, false)
	keyOpen, _ := makeTranscriptViewMemoKey(m)
	if keyOpen == keyInitial || keyOpen.expandedLen != 1 {
		t.Fatalf("memo key did not detect open toggle: before=%+v after=%+v", keyInitial, keyOpen)
	}
	_, controlsOpen, _, _ := viewMemo.resolve(m)
	if !controlsOpen[turnKey].open {
		t.Fatalf("control %q did not open after toggle", turnKey)
	}

	// Toggle back to false default: entry is deleted, memo key reverts, and control closes.
	workflowToggle(&expanded, turnKey, false)
	if len(expanded) != 0 {
		t.Fatalf("toggle back to default did not delete entry: %+v", expanded)
	}
	keyClosed, _ := makeTranscriptViewMemoKey(m)
	if keyClosed != keyInitial {
		t.Fatalf("memo key did not revert after closing control: got=%+v want=%+v", keyClosed, keyInitial)
	}
	_, controlsClosed, _, _ := viewMemo.resolve(m)
	if controlsClosed[turnKey].open {
		t.Fatalf("control %q did not close after second toggle", turnKey)
	}
}
