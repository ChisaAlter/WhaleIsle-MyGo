package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh/events"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func installTrajectoryMemoStats(t *testing.T) *trajectoryMemoStats {
	t.Helper()
	stats := &trajectoryMemoStats{}
	prev := trajectoryMemoStatsHook
	trajectoryMemoStatsHook = stats
	t.Cleanup(func() {
		trajectoryMemoStatsHook = prev
	})
	return stats
}

func makeTrajectoryCacheTestFixture() session.ViewState {
	turn1, step1 := 1.0, 1.0
	start, end := 1000.0, 1500.0
	resSeq := 5.0
	toolRead := events.RequestHeaderDataHeaderToolsItem{
		Name:        "read",
		Description: "read files",
		Parameters:  map[string]any{"type": "object"},
	}
	toolBash := events.RequestHeaderDataHeaderToolsItem{
		Name:        "bash",
		Description: "run shell",
		Parameters:  map[string]any{"type": "object"},
	}
	return session.ViewState{
		SelectedID:         "cache-session-1",
		PlanHistoryBinding: "cache-binding-1",
		Messages: []session.Message{
			{ID: "sp1", Seq: 1, Kind: session.MessageKindSystemPrompt, Body: "Policy v1"},
			{ID: "u1", Seq: 3, Role: "user", Kind: session.MessageKindText, Body: "Check build", ConversationTurn: &turn1, EventTime: start},
			{ID: "a1", Seq: 4, Role: "assistant", Kind: session.MessageKindText, Body: "Running check", ConversationTurn: &turn1, ConversationStep: &step1, TrajectoryTime: &session.TrajectoryTiming{OperationID: "assistant:1", StartedAt: &start, CompletedAt: &end, Closed: true}},
			{ID: "t1", Seq: 5, Role: "assistant", Kind: session.MessageKindTool, EventType: "tool/call", Body: "read", Args: `{"path":"a.go"}`, Raw: []byte(`{"type":"tool/call","data":{"callId":"c1","name":"read"}}`), ConversationTurn: &turn1, ConversationStep: &step1},
			{ID: "sp2", Seq: 6, Kind: session.MessageKindSystemPrompt, EventType: "system-prompt-update", Body: "Policy v2", ConversationTurn: &turn1},
			{ID: "t2", Seq: 8, Role: "assistant", Kind: session.MessageKindTool, EventType: "tool/call", Body: "bash", Args: `{"cmd":"go test"}`, Raw: []byte(`{"type":"tool/call","data":{"callId":"c2","parentCallId":"c1","name":"bash"}}`), ConversationTurn: &turn1, ConversationStep: &step1},
		},
		TrajectoryRequests: []session.TrajectoryRequest{
			{
				ID:          "req-1",
				Purpose:     "assistant",
				Status:      "completed",
				StartSeq:    4,
				ResultSeq:   &resSeq,
				Turn:        &turn1,
				Step:        &step1,
				StartedAt:   &start,
				CompletedAt: &end,
				Usage:       json.RawMessage(`{"inputTokens":50,"outputTokens":20}`),
				Events:      []json.RawMessage{json.RawMessage(`{"type":"assistant/attempt","seq":4,"data":{"note":"SEARCH_TOKEN_REQ"}}`)},
			},
		},
		TrajectoryRequestHeaders: []session.TrajectoryRequestHeader{
			{Seq: 7, Header: session.RequestInspectionHeader{Tools: []events.RequestHeaderDataHeaderToolsItem{toolRead, toolBash}}},
			{Seq: 2, Header: session.RequestInspectionHeader{Tools: []events.RequestHeaderDataHeaderToolsItem{toolRead}}},
		},
	}
}

func TestTrajectorySteadyFrameCacheHitAndOnDemandPayloads(t *testing.T) {
	defer i18n.SetLocale(i18n.Locale())
	i18n.SetLocale(i18n.LocaleEN)

	stats := installTrajectoryMemoStats(t)
	snap := makeTrajectoryCacheTestFixture()
	selected := "t2"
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

	// Initial render builds base and ledger once, and shows Schema / Request header / History diff tabs
	// without eagerly marshaling schema, header, request, or computing history-diff.
	if stats.baseRebuilds != 1 || stats.ledgerRebuilds != 1 || stats.toolProjections != 1 || stats.headerSorts != 1 {
		t.Fatalf("unexpected initial rebuild counts: %+v", *stats)
	}
	if stats.schemaMarshals != 0 || stats.headerMarshals != 0 || stats.requestMarshals != 0 || stats.requestEventsMarshals != 0 || stats.historyDiffComputes != 0 || stats.lineDiffCalls != 0 {
		t.Fatalf("overview tab eagerly computed deferred payloads: %+v", *stats)
	}
	for _, wantTab := range []string{"Schema", "Request header", "History diff"} {
		if _, ok := tt.Find(wantTab); !ok {
			t.Fatalf("expected tab %q to be available on overview; texts=%v", wantTab, tt.Texts())
		}
	}
	// Parent tool link should resolve via toolIndex without ProjectToolMessages.
	if _, ok := tt.Find("Trajectory jump Parent tool"); !ok {
		t.Fatalf("expected Parent tool jump link via toolIndex")
	}

	// Steady frames on overview: 100% cache hit across all 3 layers.
	*stats = trajectoryMemoStats{}
	for range 8 {
		tt.Frame()
	}
	if *stats != (trajectoryMemoStats{}) {
		t.Fatalf("steady frames on overview triggered recomputation: %+v", *stats)
	}

	// Switch to Schema: marshals schema once, then hits cache on steady frames.
	if err := tt.Click("Schema"); err != nil {
		t.Fatal(err)
	}
	if stats.schemaMarshals != 1 || stats.headerMarshals != 0 || stats.baseRebuilds != 0 || stats.ledgerRebuilds != 0 {
		t.Fatalf("unexpected stats after switching to schema: %+v", *stats)
	}
	*stats = trajectoryMemoStats{}
	for range 5 {
		tt.Frame()
	}
	if *stats != (trajectoryMemoStats{}) {
		t.Fatalf("steady frames on schema triggered recomputation: %+v", *stats)
	}

	// Switch to Request header: marshals header once, then hits cache.
	if err := tt.Click("Request header"); err != nil {
		t.Fatal(err)
	}
	if stats.headerMarshals != 1 || stats.schemaMarshals != 0 || stats.baseRebuilds != 0 || stats.ledgerRebuilds != 0 {
		t.Fatalf("unexpected stats after switching to request-header: %+v", *stats)
	}
	// Switching back to Schema hits cached schema payload without re-marshaling.
	*stats = trajectoryMemoStats{}
	if err := tt.Click("Schema"); err != nil {
		t.Fatal(err)
	}
	if *stats != (trajectoryMemoStats{}) {
		t.Fatalf("switching back to cached schema re-marshaled: %+v", *stats)
	}

	// Switch to History diff: computes diff once using pre-sorted headers (0 sorts), then 0 recomputes on steady frames.
	*stats = trajectoryMemoStats{}
	tab = "history-diff"
	tt.Frame()
	if stats.historyDiffComputes != 1 || stats.lineDiffCalls == 0 || stats.headerSorts != 0 || stats.baseRebuilds != 0 || stats.ledgerRebuilds != 0 {
		t.Fatalf("unexpected stats after switching to history-diff: %+v", *stats)
	}
	*stats = trajectoryMemoStats{}
	for range 8 {
		tt.Frame()
	}
	if *stats != (trajectoryMemoStats{}) {
		t.Fatalf("steady frames on history-diff triggered recomputation: %+v", *stats)
	}

	// Select request row on overview: Request/Events/Usage tabs visible with 0 request marshals.
	*stats = trajectoryMemoStats{}
	selected = "request:req-1"
	tab = "overview"
	tt.Frame()
	if stats.baseRebuilds != 0 || stats.ledgerRebuilds != 0 || stats.requestMarshals != 0 || stats.requestEventsMarshals != 0 {
		t.Fatalf("selecting request row on overview eagerly marshaled request: %+v", *stats)
	}
	if _, ok := tt.Find("Events"); !ok {
		t.Fatalf("expected Events tab for request row")
	}
	if err := tt.Click("Events"); err != nil {
		t.Fatal(err)
	}
	if stats.requestEventsMarshals != 1 || stats.requestMarshals != 0 {
		t.Fatalf("unexpected stats on Events tab: %+v", *stats)
	}
	if err := tt.Click("Request"); err != nil {
		t.Fatal(err)
	}
	if stats.requestMarshals != 1 {
		t.Fatalf("unexpected stats on Request tab: %+v", *stats)
	}
	*stats = trajectoryMemoStats{}
	for range 5 {
		tt.Frame()
	}
	if *stats != (trajectoryMemoStats{}) {
		t.Fatalf("steady frames on Request tab triggered recomputation: %+v", *stats)
	}
}

func TestTrajectoryFoldEquivalenceByteForByte(t *testing.T) {
	defer i18n.SetLocale(i18n.Locale())
	i18n.SetLocale(i18n.LocaleEN)

	turn1, step1, step2 := 1.0, 1.0, 2.0
	msgs := []session.Message{
		{ID: "u1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Build feature\nline 2", ConversationTurn: &turn1},
	}
	seq := 2.0
	for k := 1; k <= 25; k++ {
		st := step1
		if k > 12 {
			st = step2
		}
		if k == 1 || k == 13 {
			msgs = append(msgs, session.Message{
				ID:               fmt.Sprintf("th-%d", k),
				Seq:              seq,
				Role:             "assistant",
				Kind:             session.MessageKindThinking,
				Body:             fmt.Sprintf("thought-%d", k),
				ConversationTurn: &turn1,
				ConversationStep: &st,
			})
			seq++
			msgs = append(msgs, session.Message{
				ID:               fmt.Sprintf("a-%d", k),
				Seq:              seq,
				Role:             "assistant",
				Kind:             session.MessageKindText,
				Body:             fmt.Sprintf("assistant-%d", k),
				ConversationTurn: &turn1,
				ConversationStep: &st,
			})
			seq++
		}
		msgs = append(msgs, session.Message{
			ID:               fmt.Sprintf("tc-%d", k),
			Seq:              seq,
			Role:             "assistant",
			Kind:             session.MessageKindTool,
			EventType:        "tool/call",
			Body:             "bash",
			Args:             fmt.Sprintf(`{"cmd":"echo %d"}`, k),
			Raw:              json.RawMessage(fmt.Sprintf(`{"type":"tool/call","seq":%.0f,"data":{"callId":"c%d"}}`, seq, k)),
			ConversationTurn: &turn1,
			ConversationStep: &st,
		})
		seq++
	}

	all := trajectoryAllRows(msgs, "")

	// Reference turn-fold concatenation matching original appendTrajectoryContent.
	refJoin := func(a, b string) string {
		if a == "" {
			return b
		}
		if b == "" {
			return a
		}
		return a + "\n" + b
	}
	wantTurn := all[0].Full
	for _, child := range all[1:] {
		wantTurn.Input = refJoin(wantTurn.Input, child.Full.Input)
		wantTurn.Output = refJoin(wantTurn.Output, child.Full.Output)
		wantTurn.Think = refJoin(wantTurn.Think, child.Full.Think)
		wantTurn.Tools = refJoin(wantTurn.Tools, child.Full.Tools)
		wantTurn.Raw = refJoin(wantTurn.Raw, child.Full.Raw)
	}

	var state trajectoryFoldState
	foldedTurns := state.rows(all, "", true, false)
	if len(foldedTurns) != 1 {
		t.Fatalf("expected 1 folded turn row, got %d", len(foldedTurns))
	}
	if foldedTurns[0].Full != wantTurn {
		t.Fatalf("turn fold Full mismatch:\ngot:  %+v\nwant: %+v", foldedTurns[0].Full, wantTurn)
	}
	if foldedTurns[0].HiddenRecords != len(all)-1 || foldedTurns[0].HiddenSteps != 2 || foldedTurns[0].HiddenToolCalls != 25 || foldedTurns[0].TurnSummary != "2 steps · 25 tool calls" {
		t.Fatalf("turn fold metadata mismatch: records=%d steps=%d tools=%d summary=%q",
			foldedTurns[0].HiddenRecords, foldedTurns[0].HiddenSteps, foldedTurns[0].HiddenToolCalls, foldedTurns[0].TurnSummary)
	}

	// Verify deferred turn-fold materialization via TrajectoryInspectorMemo matches byte-for-byte.
	var base trajectoryBaseMemo
	base.ensure(session.ViewState{SelectedID: "fold-eq", Messages: msgs}, i18n.LocaleEN)
	var deferState trajectoryFoldState
	var ledger trajectoryLedgerMemo
	ledgerRows := ledger.ensure(&base, &deferState, "", true, false, i18n.LocaleEN, nil)
	if len(ledgerRows) != 1 {
		t.Fatalf("expected 1 deferred ledger row, got %d", len(ledgerRows))
	}
	var insp trajectoryInspectorMemo
	detail, _ := insp.ensureSelection(&base, session.ViewState{SelectedID: "fold-eq", Messages: msgs}, deferState.version, ledgerRows[0])
	if detail.Full != wantTurn {
		t.Fatalf("deferred turn fold Full mismatch:\ngot:  %+v\nwant: %+v", detail.Full, wantTurn)
	}

	// Reference call-fold concatenation matching original `+= part.Full.X + "\n"`.
	var callState trajectoryFoldState
	foldedCalls := callState.rows(all, "", false, true)
	if len(foldedCalls) < 3 {
		t.Fatalf("expected user + 2 folded step groups, got %d", len(foldedCalls))
	}
	var wantStep1 trajectoryContent
	for _, part := range all[1:] {
		if !sameTrajectoryStep(all[1].Source, part.Source) {
			break
		}
		wantStep1.Input += part.Full.Input + "\n"
		wantStep1.Output += part.Full.Output + "\n"
		wantStep1.Think += part.Full.Think + "\n"
		wantStep1.Tools += part.Full.Tools + "\n"
		wantStep1.Raw += part.Full.Raw + "\n"
	}
	if foldedCalls[1].Full != wantStep1 {
		t.Fatalf("call fold Full mismatch:\ngot:  %+v\nwant: %+v", foldedCalls[1].Full, wantStep1)
	}
}

func TestTrajectoryCacheInvalidationPaths(t *testing.T) {
	defer i18n.SetLocale(i18n.Locale())
	i18n.SetLocale(i18n.LocaleEN)

	stats := installTrajectoryMemoStats(t)
	snap := makeTrajectoryCacheTestFixture()
	selected := ""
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

	// 1. Search query change: invalidates ledger only, base stays cached.
	*stats = trajectoryMemoStats{}
	query = "Check build"
	tt.Frame()
	if stats.baseRebuilds != 0 || stats.ledgerRebuilds != 1 {
		t.Fatalf("search query change expected base=0 ledger=1, got %+v", *stats)
	}
	if !tt.HasText("Check build") {
		t.Fatalf("search query did not render matching row")
	}
	query = ""
	tt.Frame()

	// 2. Global fold switch: invalidates ledger only.
	*stats = trajectoryMemoStats{}
	turnsFold = true
	tt.Frame()
	if stats.baseRebuilds != 0 || stats.ledgerRebuilds != 1 {
		t.Fatalf("global turnsFold change expected base=0 ledger=1, got %+v", *stats)
	}
	if _, ok := tt.Find("Trajectory row a1"); ok {
		t.Fatalf("expected child row a1 hidden when turnsFold=true")
	}

	// 3. Single-row fold toggle: invalidates ledger only.
	*stats = trajectoryMemoStats{}
	if err := tt.Click("Fold trajectory u1"); err != nil {
		t.Fatal(err)
	}
	if stats.baseRebuilds != 0 || stats.ledgerRebuilds != 1 {
		t.Fatalf("single-row fold toggle expected base=0 ledger=1, got %+v", *stats)
	}
	if _, ok := tt.Find("Trajectory row a1"); !ok {
		t.Fatalf("expected child row a1 visible after clicking fold toggle")
	}

	// 4. Re-fold turn, then semantic reveal via selecting hidden child row t2.
	if err := tt.Click("Fold trajectory u1"); err != nil {
		t.Fatal(err)
	}
	*stats = trajectoryMemoStats{}
	selected = "t2"
	tt.Frame()
	if stats.baseRebuilds != 0 || stats.ledgerRebuilds != 1 {
		t.Fatalf("reveal expected base=0 ledger=1, got %+v", *stats)
	}
	if _, ok := tt.Find("Trajectory row t2"); !ok {
		t.Fatalf("reveal did not restore hidden row t2")
	}

	// 5. Snapshot update (append new durable message): invalidates base and ledger.
	*stats = trajectoryMemoStats{}
	turn2 := 2.0
	snap.Messages = append(append([]session.Message(nil), snap.Messages...), session.Message{
		ID:               "u2",
		Seq:              9,
		Role:             "user",
		Kind:             session.MessageKindText,
		Body:             "Follow-up turn",
		ConversationTurn: &turn2,
	})
	tt.Frame()
	if stats.baseRebuilds != 1 || stats.ledgerRebuilds != 1 {
		t.Fatalf("snapshot message append expected base=1 ledger=1, got %+v", *stats)
	}
	if !tt.HasText("Follow-up turn") {
		t.Fatalf("new message missing after snapshot update")
	}

	// 6. Streaming tail append (DurableTrajectoryMessages + StreamingTrajectoryTail): invalidates base and ledger.
	*stats = trajectoryMemoStats{}
	snap.DurableTrajectoryMessages = snap.Messages
	snap.StreamingTrajectoryTail = []session.Message{
		{ID: "stream-1", Seq: 10, Role: "assistant", Kind: session.MessageKindText, Body: "Streaming chunk 1", Streaming: true, ConversationTurn: &turn2},
	}
	tt.Frame()
	if stats.baseRebuilds != 1 || stats.ledgerRebuilds != 1 {
		t.Fatalf("streaming tail add expected base=1 ledger=1, got %+v", *stats)
	}
	*stats = trajectoryMemoStats{}
	snap.StreamingTrajectoryTail = []session.Message{
		{ID: "stream-1", Seq: 10, Role: "assistant", Kind: session.MessageKindText, Body: "Streaming chunk 1 + delta 2", Streaming: true, ConversationTurn: &turn2},
	}
	tt.Frame()
	if stats.baseRebuilds != 1 || stats.ledgerRebuilds != 1 {
		t.Fatalf("streaming tail delta expected base=1 ledger=1, got %+v", *stats)
	}

	// 7. Late TrajectoryPublished() injection (as in conversation_pane.go:L307-L313):
	// HistoryProjectionKey is unchanged, but TrajectoryMessages / Requests / Headers become non-nil.
	snap = session.ViewState{
		SelectedID:         "late-inject",
		PlanHistoryBinding: "late-binding",
		Messages:           []session.Message{{ID: "m1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Base msg"}},
	}
	selected = ""
	turnsFold = false
	tt.Frame()
	*stats = trajectoryMemoStats{}
	snap.TrajectoryMessages = []session.Message{
		{ID: "m1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Base msg"},
		{ID: "m2", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "Injected published reply"},
	}
	tt.Frame()
	if stats.baseRebuilds != 1 || stats.ledgerRebuilds != 1 {
		t.Fatalf("TrajectoryPublished late injection expected base=1 ledger=1, got %+v", *stats)
	}
	if !tt.HasText("Injected published reply") {
		t.Fatalf("late-injected TrajectoryMessages not rendered")
	}

	// 8. Locale switch invalidates base and ledger so localized labels update.
	*stats = trajectoryMemoStats{}
	i18n.SetLocale(i18n.LocaleZH)
	tt.Frame()
	if stats.baseRebuilds != 1 || stats.ledgerRebuilds != 1 {
		t.Fatalf("locale switch expected base=1 ledger=1, got %+v", *stats)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "时长") {
		t.Fatalf("locale switch did not update trajectory labels")
	}

	// 9. Session switch isolates ui.Local root and rebuilds cleanly with no stale rows.
	*stats = trajectoryMemoStats{}
	snap = session.ViewState{
		SelectedID:         "other-session",
		PlanHistoryBinding: "other-binding",
		Messages:           []session.Message{{ID: "other-u1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Brand new session prompt"}},
	}
	tt.Frame()
	if stats.baseRebuilds != 1 || stats.ledgerRebuilds != 1 {
		t.Fatalf("session switch expected base=1 ledger=1, got %+v", *stats)
	}
	if !tt.HasText("Brand new session prompt") || tt.HasText("Injected published reply") {
		t.Fatalf("session switch left stale content or missed new session: %v", tt.Texts())
	}
}
