package chat

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/paths"
	"whaleisle/internal/state"
	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestChatFindMatcherCoversAllMessageKindsAndCaseSensitivity(t *testing.T) {
	visible := []session.Message{
		{ID: "u1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "Check SessionSearchValue in handler"},
		{ID: "t1", Seq: 2, Role: "assistant", Kind: session.MessageKindThinking, Body: "Let me inspect sessionsearchvalue binding"},
		{
			ID:   "tool1",
			Seq:  3,
			Role: "tool",
			Kind: session.MessageKindTool,
			Tool: &session.ToolCallView{
				Name:      "grep_search",
				Arguments: `{"pattern":"SessionSearchValue"}`,
				Result:    &session.Message{Body: "internal/session/search.go:12"},
			},
		},
		{ID: "a1", Seq: 4, Role: "assistant", Kind: session.MessageKindText, Body: "```go\nval := req.SessionSearchValue\n```"},
	}

	// Case-insensitive matches all 4 rows.
	ci := findTranscriptMatches(visible, visible, nil, "sessionsearchvalue", false)
	if len(ci) != 4 {
		t.Fatalf("case-insensitive match count = %d, want 4 (%+v)", len(ci), ci)
	}
	if ci[1].ThinkingMsgID != "t1" {
		t.Fatalf("expected ThinkingMsgID=t1 for thinking row, got %+v", ci[1])
	}

	// Case-sensitive skips lowercase thinking row t1.
	cs := findTranscriptMatches(visible, visible, nil, "SessionSearchValue", true)
	if len(cs) != 3 {
		t.Fatalf("case-sensitive match count = %d, want 3 (%+v)", len(cs), cs)
	}
	for _, m := range cs {
		if m.SourceMsgID == "t1" {
			t.Fatalf("case-sensitive match should not include lowercase thinking message t1")
		}
	}

	// Matches tool result output as well.
	toolOut := findTranscriptMatches(visible, visible, nil, "internal/session/search.go", false)
	if len(toolOut) != 1 || toolOut[0].SourceMsgID != "tool1" {
		t.Fatalf("tool result match = %+v, want [tool1]", toolOut)
	}
}

func TestChatFindBarKeyboardLifecycleAndNavigation(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale("zh") })

	find := &FindState{}
	msgs := []session.Message{
		{ID: "m1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "First SessionSearchValue mention"},
		{ID: "m2", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "Second sessionsearchvalue lowercase"},
		{ID: "m3", Seq: 3, Role: "assistant", Kind: session.MessageKindText, Body: "Third SessionSearchValue in code"},
	}
	m := &Model{
		List:               &ui.ListState{FollowEnd: true},
		Scroll:             &ui.ScrollState{},
		Find:               find,
		SuppressStatus:     true,
		FullColumnViewport: true,
		ContentWidth:       560,
		ThemeID:            theme.IDDeepseekLight,
		Preferences:        settings.ChatPreferences{TranscriptView: "verbose"},
		Snapshot: session.ViewState{
			SelectedID:         "s1",
			PlanHistoryBinding: "host-1",
			ClientReady:        true,
			HistoryReady:       true,
			Messages:           msgs,
		},
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 760, 420)
	tt.SetTime(time.Unix(10000, 0))
	tt.Frame()

	if find.Open {
		t.Fatal("find bar should start closed")
	}

	// Cmd/Ctrl+F opens and focuses the find input.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !find.Open {
		t.Fatal("Cmd/Ctrl+F did not open chat find bar")
	}

	// Type query into focused input.
	tt.Type("SessionSearchValue")
	tt.Frame()
	if len(find.Matches()) != 3 {
		t.Fatalf("matches = %d, want 3", len(find.Matches()))
	}
	if _, ok := tt.Find("1/3"); !ok {
		t.Fatalf("expected counter 1/3; texts=%v", tt.Texts())
	}
	if find.ActiveVisibleMessageID() != "m1" {
		t.Fatalf("active visible msg = %q, want m1", find.ActiveVisibleMessageID())
	}

	// Enter advances to 2/3.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if find.ActiveIndex != 1 || find.ActiveVisibleMessageID() != "m2" {
		t.Fatalf("after Enter: index=%d active=%q, want 1/m2", find.ActiveIndex, find.ActiveVisibleMessageID())
	}
	if _, ok := tt.Find("2/3"); !ok {
		t.Fatalf("expected counter 2/3; texts=%v", tt.Texts())
	}

	// Shift+Enter steps back to 1/3, and again wraps to 3/3.
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if find.ActiveIndex != 0 {
		t.Fatalf("after Shift+Enter: index=%d, want 0", find.ActiveIndex)
	}
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if find.ActiveIndex != 2 || find.ActiveVisibleMessageID() != "m3" {
		t.Fatalf("after wrap Shift+Enter: index=%d active=%q, want 2/m3", find.ActiveIndex, find.ActiveVisibleMessageID())
	}

	// Toggle Match Case ("Aa") -> drops lowercase m2, leaving 2 matches.
	aaBox, ok := tt.Find("Aa")
	if !ok {
		t.Fatalf("Aa match-case toggle not found; texts=%v", tt.Texts())
	}
	tt.ClickAt(aaBox.X+aaBox.W/2, aaBox.Y+aaBox.H/2)
	tt.Frame()
	if !find.CaseSensitive || len(find.Matches()) != 2 {
		t.Fatalf("after Aa toggle: CaseSensitive=%v matches=%d, want true/2", find.CaseSensitive, len(find.Matches()))
	}

	// Escape closes find bar and clears active highlight.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if find.Open {
		t.Fatal("Escape did not close find bar")
	}
	if find.ActiveVisibleMessageID() != "" {
		t.Fatalf("active highlight not cleared after close: %q", find.ActiveVisibleMessageID())
	}
}

func TestChatFindBarFoldedGroupExpandsAndLocates(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale("zh") })

	turnRaw := func(typ string, turn, step float64) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":%q,"data":{"turn":%.0f,"step":%.0f}}`, typ, turn, step))
	}

	expanded := map[string]bool{}
	find := &FindState{}
	msgs := []session.Message{
		{ID: "u1", Seq: 1, TurnSeq: 1, Role: "user", Kind: session.MessageKindText, Body: "Investigate search bug", Raw: turnRaw("user/input", 1, 0)},
		{ID: "th1", Seq: 2, TurnSeq: 1, Role: "assistant", Kind: session.MessageKindThinking, Body: "Found HiddenTokenInsideFold in reasoning", Raw: turnRaw("reasoning/delta", 1, 1)},
		{ID: "a1", Seq: 3, TurnSeq: 1, Role: "assistant", Kind: session.MessageKindText, Body: "All fixed.", Raw: turnRaw("message/delta", 1, 2)},
		{ID: "te1", Seq: 4, TurnSeq: 1, Role: "status", EventType: "turn/end", Body: "1000", Raw: turnRaw("turn/end", 1, 2)},
	}
	m := &Model{
		List:               &ui.ListState{FollowEnd: true},
		Scroll:             &ui.ScrollState{},
		Find:               find,
		ThinkingExpanded:   &expanded,
		SuppressStatus:     true,
		FullColumnViewport: true,
		ContentWidth:       560,
		ThemeID:            theme.IDDeepseekLight,
		Preferences:        settings.ChatPreferences{TranscriptView: "compact"},
		Snapshot: session.ViewState{
			SelectedID:         "s-fold",
			PlanHistoryBinding: "host-1",
			ClientReady:        true,
			HistoryReady:       true,
			Messages:           msgs,
		},
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 760, 420)
	tt.SetTime(time.Unix(10100, 0))
	tt.Frame()

	find.QueueHandoff("host-1", "s-fold", SearchHandoff{Query: "HiddenTokenInsideFold"})
	tt.Frame()
	tt.Frame()

	if len(find.Matches()) != 1 {
		t.Fatalf("matches = %d, want 1", len(find.Matches()))
	}
	if !expanded["th1"] {
		t.Fatalf("expected thinking block th1 to be expanded on jump, expanded=%v", expanded)
	}
	if find.ActiveVisibleMessageID() != "th1" {
		t.Fatalf("active visible msg = %q, want th1 after expanding folded group", find.ActiveVisibleMessageID())
	}
}

func TestChatFindBarEarlierHistoryControlledLoadAndErrCopy(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale("zh") })

	find := &FindState{}
	loadCalls := 0
	m := &Model{
		List:               &ui.ListState{FollowEnd: true},
		Scroll:             &ui.ScrollState{},
		Find:               find,
		SuppressStatus:     true,
		FullColumnViewport: true,
		ContentWidth:       560,
		ThemeID:            theme.IDDeepseekLight,
		Preferences:        settings.ChatPreferences{TranscriptView: "verbose"},
		Snapshot: session.ViewState{
			SelectedID:         "s-hist",
			PlanHistoryBinding: "host-1",
			ClientReady:        true,
			HistoryReady:       true,
			HistoryHasMore:     true,
			Messages: []session.Message{
				{ID: "recent-1", Seq: 10, Role: "assistant", Kind: session.MessageKindText, Body: "Recent reply without keyword"},
			},
		},
	}
	m.OnLoadEarlier = func() {
		loadCalls++
		m.Snapshot.HistoryPageBusy = true
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 760, 420)
	tt.SetTime(time.Unix(10200, 0))
	tt.Frame()

	find.QueueHandoff("host-1", "s-hist", SearchHandoff{Query: "OlderTargetToken"})
	tt.Frame()

	// Should NOT auto-fetch in background.
	if loadCalls != 0 {
		t.Fatalf("OnLoadEarlier called %d times automatically, want 0", loadCalls)
	}
	if _, ok := tt.Find("No matches in loaded history"); !ok {
		t.Fatalf("expected no-matches hint; texts=%v", tt.Texts())
	}
	btnBox, ok := tt.Find("Load earlier history to search")
	if !ok {
		t.Fatalf("expected load earlier button; texts=%v", tt.Texts())
	}

	// Click triggers single controlled load.
	tt.ClickAt(btnBox.X+btnBox.W/2, btnBox.Y+btnBox.H/2)
	tt.Frame()
	if loadCalls != 1 {
		t.Fatalf("OnLoadEarlier calls = %d, want 1", loadCalls)
	}

	// Simulate older page landing with the matching message.
	m.Snapshot.HistoryPageBusy = false
	m.Snapshot.HistoryHasMore = false
	m.Snapshot.Messages = append([]session.Message{
		{ID: "older-1", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "Found OlderTargetToken in earlier page"},
	}, m.Snapshot.Messages...)
	tt.Frame()

	if len(find.Matches()) != 1 || find.ActiveVisibleMessageID() != "older-1" {
		t.Fatalf("after earlier page loaded: matches=%d active=%q, want 1/older-1", len(find.Matches()), find.ActiveVisibleMessageID())
	}

	// Simulate history page error -> displays friendly errcopy sentence without raw error text.
	m.Snapshot.HistoryHasMore = true
	m.Snapshot.HistoryPageErr = state.FaultText("Earlier page is unavailable")
	tt.Frame()
	if !tt.HasText(m.Snapshot.HistoryPageErr.SentenceText()) {
		t.Fatalf("expected friendly history error text %q; texts=%v", m.Snapshot.HistoryPageErr.SentenceText(), tt.Texts())
	}
	joined := strings.Join(tt.Texts(), " | ")
	if strings.Contains(joined, "raw_socket_timeout") {
		t.Fatalf("raw error text leaked into find bar: %s", joined)
	}
}

func TestChatFindSnippetFirstHandoffAndQueryFallback(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale("zh") })

	find := &FindState{}
	m := &Model{
		List:               &ui.ListState{FollowEnd: true},
		Scroll:             &ui.ScrollState{},
		Find:               find,
		SuppressStatus:     true,
		FullColumnViewport: true,
		ContentWidth:       560,
		ThemeID:            theme.IDDeepseekLight,
		Preferences:        settings.ChatPreferences{TranscriptView: "verbose"},
		Snapshot: session.ViewState{
			SelectedID:         "s-handoff",
			PlanHistoryBinding: "host-1",
			ClientReady:        true,
			HistoryReady:       true,
			Messages: []session.Message{
				{ID: "m1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "General mention of LocateCursor"},
				{ID: "m2", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "Exact snippet: ParseSearchQuery populates LocateCursor here"},
			},
		},
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 760, 420)
	tt.SetTime(time.Unix(10300, 0))
	tt.Frame()

	// Snippet matches m2 specifically; query matches both m1 and m2, so find
	// bar keeps Query ("LocateCursor") and lands directly on match #2 (m2).
	find.QueueHandoff("host-1", "s-handoff", SearchHandoff{
		Query:   "LocateCursor",
		Snippet: "...ParseSearchQuery populates LocateCursor...",
	})
	tt.Frame()
	if find.Query != "LocateCursor" {
		t.Fatalf("Query = %q, want LocateCursor", find.Query)
	}
	if find.ActiveVisibleMessageID() != "m2" || find.ActiveIndex != 1 {
		t.Fatalf("expected snippet-first landing on m2 (index 1), got %q (index %d)", find.ActiveVisibleMessageID(), find.ActiveIndex)
	}

	// If snippet doesn't match any loaded message, fall back to Query and land on first match (m1).
	find.QueueHandoff("host-1", "s-handoff", SearchHandoff{
		Query:   "LocateCursor",
		Snippet: "...truncated snippet not present verbatim...",
	})
	tt.Frame()
	if find.Query != "LocateCursor" {
		t.Fatalf("fallback Query = %q, want LocateCursor", find.Query)
	}
	if find.ActiveVisibleMessageID() != "m1" || find.ActiveIndex != 0 {
		t.Fatalf("expected fallback landing on m1 (index 0), got %q (index %d)", find.ActiveVisibleMessageID(), find.ActiveIndex)
	}
}

func TestChatFindBarSoftwareSnapshot(t *testing.T) {
	outPath := os.Getenv("CHAT_FIND_SNAPSHOT_PATH")
	if outPath == "" {
		t.Skip("set CHAT_FIND_SNAPSHOT_PATH to export find bar software render")
	}
	t.Setenv(paths.EnvUserData, t.TempDir())
	i18n.SetLocale("zh")
	find := &FindState{}
	m := &Model{
		List:               &ui.ListState{FollowEnd: true},
		Scroll:             &ui.ScrollState{},
		Find:               find,
		SuppressStatus:     true,
		FullColumnViewport: true,
		ContentWidth:       680,
		ThemeID:            theme.IDDeepseekLight,
		Preferences:        settings.ChatPreferences{TranscriptView: "verbose"},
		OnLoadEarlier:      func() {},
		Snapshot: session.ViewState{
			SelectedID:         "s-snap",
			PlanHistoryBinding: "host-1",
			ClientReady:        true,
			HistoryReady:       true,
			HistoryHasMore:     true,
			Messages: []session.Message{
				{ID: "u1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "目前在 `session/search` 链路中，前端传入的查询参数没有正确绑定到后端的 `SessionSearchValue` 结构体字段，帮我看下 `LocateSessionMatch` 的上下文传递。"},
				{ID: "a1", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "问题出在 `ParseSearchQuery` 解析完成后，没有将归一化的 `SessionSearchValue` 写入定位上下文，建议在构建 `LocateCursor` 前显式透传该值：\n\n```go\nfunc LocateSessionMatch(ctx context.Context, req *SearchRequest) (*LocateCursor, error) {\n\tval := strings.TrimSpace(req.SessionSearchValue)\n\tif val == \"\" {\n\t\treturn nil, ErrEmptySearchQuery\n\t}\n\treturn resolveOffsetChain(ctx, &LocateCursor{SessionID: req.SessionID, SessionSearchValue: val})\n}\n```"},
				{ID: "u2", Seq: 3, Role: "user", Kind: session.MessageKindText, Body: "明白，另外在 `resolveOffsetChain` 里跨页加载更早历史时，需要保留当前的 `SessionSearchValue` 吗？"},
			},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 920, 600)
	tt.SetTime(time.Unix(10400, 0))
	tt.Frame()
	find.QueueHandoff("host-1", "s-snap", SearchHandoff{
		Query:   "SessionSearchValue",
		Snippet: "解析完成后，没有将归一化的 `SessionSearchValue`",
	})
	tt.Frame()
	tt.Frame()

	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func assertFindMatchesEqual(t *testing.T, label string, got, want []FindMatch) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: match count = %d, want %d\ngot:  %+v\nwant: %+v", label, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: match[%d] = %+v, want %+v", label, i, got[i], want[i])
		}
	}
}

func TestChatFindUnrelatedStoreMutationHitsCache(t *testing.T) {
	durable, _ := buildChatFindBenchMessages(8)
	s := session.New()
	s.SetStreamingSplitEnabled(true)
	s.Select("s-unrelated")

	snap0 := makeSplitFindSnap(s.Snapshot(), durable, nil)
	expanded := map[string]bool{}
	m, visible, msgs, controls := resolveBenchTranscript(snap0, &expanded)

	f := &FindState{Open: true, Query: "LocateCursor"}
	first := f.ensureMatches(m, visible, msgs, controls)
	if len(first) == 0 {
		t.Fatal("expected non-empty matches for LocateCursor")
	}
	want := findTranscriptMatches(visible, msgs, controls, "LocateCursor", false)
	assertFindMatchesEqual(t, "initial split matches", first, want)

	// Unrelated store mutation advances ProjectionKey() while preserving HistoryProjectionKey().
	s.SetLastAction("sidebar-status-update")
	snap1 := makeSplitFindSnap(s.Snapshot(), durable, nil)
	if snap1.ProjectionKey() == snap0.ProjectionKey() {
		t.Fatal("expected SetLastAction to advance ProjectionKey")
	}
	if snap1.HistoryProjectionKey() != snap0.HistoryProjectionKey() {
		t.Fatal("expected SetLastAction to preserve HistoryProjectionKey")
	}
	m1 := m
	m1.Snapshot = snap1
	second := f.ensureMatches(m1, visible, msgs, controls)
	if len(second) != len(first) || &second[0] != &first[0] {
		t.Fatalf("expected O(1) cache hit reusing match slice across unrelated store mutation")
	}
}

func TestChatFindSplitStreamingTailIncrementalRescan(t *testing.T) {
	durable, baseTail := buildChatFindBenchMessages(6)
	totalMsgs := len(durable) + 1
	s := newSplitFindBenchStore(totalMsgs)
	expanded := map[string]bool{}

	// Tick 1: streaming tail does not contain query.
	s.AppendStreamDelta("assistant", "chunk-1 ")
	tail1 := baseTail
	tail1.Body = "Streaming response start chunk-1 "
	snap1 := makeSplitFindSnap(s.Snapshot(), durable, []session.Message{tail1})
	m1, vis1, msgs1, ctrl1 := resolveBenchTranscript(snap1, &expanded)

	f := &FindState{Open: true, Query: "LocateCursor"}
	got1 := f.ensureMatches(m1, vis1, msgs1, ctrl1)
	want1 := findTranscriptMatches(vis1, msgs1, ctrl1, "LocateCursor", false)
	assertFindMatchesEqual(t, "stream tick 1", got1, want1)
	if !f.textIndex.ready || !f.durableMatches.ready {
		t.Fatalf("expected durable text index and durable matches caches to be warm")
	}
	// Mark a sentinel on a durable entry's raw text to prove the durable prefix
	// is NOT re-extracted on the next streaming delta.
	durableLen := durableVisiblePrefixLen(snap1, vis1)
	if durableLen == 0 {
		t.Fatal("expected non-empty durable visible prefix")
	}
	origEntry0 := f.textIndex.entries[0]

	// Tick 2: streaming tail now contains LocateCursor while DurableHistoryProjectionKey stays stable.
	s.AppendStreamDelta("assistant", "LocateCursor ")
	tail2 := baseTail
	tail2.Body = "Streaming response start chunk-1 LocateCursor "
	snap2 := makeSplitFindSnap(s.Snapshot(), durable, []session.Message{tail2})
	if snap2.DurableHistoryProjectionKey() != snap1.DurableHistoryProjectionKey() {
		t.Fatal("expected DurableHistoryProjectionKey to stay stable across streaming delta")
	}
	m2, vis2, msgs2, ctrl2 := resolveBenchTranscript(snap2, &expanded)
	got2 := f.ensureMatches(m2, vis2, msgs2, ctrl2)
	want2 := findTranscriptMatches(vis2, msgs2, ctrl2, "LocateCursor", false)
	assertFindMatchesEqual(t, "stream tick 2 (tail gained match)", got2, want2)
	if len(got2) != len(got1)+1 {
		t.Fatalf("expected +1 tail match, got %d -> %d", len(got1), len(got2))
	}
	if f.textIndex.entries[0] != origEntry0 {
		t.Fatal("expected durable prefix text index entry to be reused without rebuild")
	}

	// Tick 3: streaming tail drops match again -> returns durable prefix matches directly.
	s.AppendStreamDelta("assistant", "done")
	tail3 := baseTail
	tail3.Body = "Streaming response start done"
	snap3 := makeSplitFindSnap(s.Snapshot(), durable, []session.Message{tail3})
	m3, vis3, msgs3, ctrl3 := resolveBenchTranscript(snap3, &expanded)
	got3 := f.ensureMatches(m3, vis3, msgs3, ctrl3)
	want3 := findTranscriptMatches(vis3, msgs3, ctrl3, "LocateCursor", false)
	assertFindMatchesEqual(t, "stream tick 3 (tail lost match)", got3, want3)
	if len(got3) > 0 && &got3[0] != &f.durableMatches.matches[0] {
		t.Fatal("expected tail-miss to reuse cached durable matches slice directly")
	}

	// Tick 4: settled message archived into DurableMessages (new DurableHistoryProjectionKey).
	settled := tail2
	settled.ID = "a-settled"
	settled.Streaming = false
	durableAfter := append(append([]session.Message(nil), durable...), settled)
	s2 := newSplitFindBenchStore(len(durableAfter))
	snap4 := makeSplitFindSnap(s2.Snapshot(), durableAfter, nil)
	if snap4.DurableHistoryProjectionKey() == snap1.DurableHistoryProjectionKey() {
		t.Fatal("expected new DurableHistoryProjectionKey after archiving durable message")
	}
	m4, vis4, msgs4, ctrl4 := resolveBenchTranscript(snap4, &expanded)
	got4 := f.ensureMatches(m4, vis4, msgs4, ctrl4)
	want4 := findTranscriptMatches(vis4, msgs4, ctrl4, "LocateCursor", false)
	assertFindMatchesEqual(t, "settled durable rebuild", got4, want4)
}

func TestChatFindKeystrokeAndCaseToggleParity(t *testing.T) {
	durable := []session.Message{
		{ID: "m1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "检查 SessionSearchValue 与中文索引解析完成"},
		{ID: "m2", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "sessionsearchvalue lowercase and 中文索引"},
		{
			ID: "m3", Seq: 3, Role: "tool", Kind: session.MessageKindTool,
			Tool: &session.ToolCallView{
				Name:      "grep",
				Arguments: `{"q":"SessionSearchValue"}`,
				Result:    &session.Message{Body: "解析完成: internal/ui/chat/find.go"},
			},
		},
	}
	s := newSplitFindBenchStore(len(durable))
	snap := makeSplitFindSnap(s.Snapshot(), durable, nil)
	expanded := map[string]bool{}
	m, visible, msgs, controls := resolveBenchTranscript(snap, &expanded)

	// Start case-sensitive: lower cache must stay lazy (not computed yet).
	f := &FindState{Open: true, Query: "SessionSearchValue", CaseSensitive: true}
	gotCS := f.ensureMatches(m, visible, msgs, controls)
	wantCS := findTranscriptMatches(visible, msgs, controls, "SessionSearchValue", true)
	assertFindMatchesEqual(t, "case-sensitive initial", gotCS, wantCS)
	for i, e := range f.textIndex.entries {
		if e.lowerReady {
			t.Fatalf("entry[%d].lowerReady = true during case-sensitive search, want lazy false", i)
		}
	}

	// Step through keystrokes and case toggles including multi-byte Unicode.
	steps := []struct {
		query string
		cs    bool
	}{
		{"s", false},
		{"se", false},
		{"sessionsearchvalue", false},
		{"SessionSearchValue", true},
		{"中文索引", false},
		{"解析完成", true},
		{"解析完成", false},
	}
	for _, st := range steps {
		f.Query = st.query
		f.CaseSensitive = st.cs
		f.memoReady = false
		got := f.ensureMatches(m, visible, msgs, controls)
		want := findTranscriptMatches(visible, msgs, controls, st.query, st.cs)
		assertFindMatchesEqual(t, fmt.Sprintf("query=%q cs=%v", st.query, st.cs), got, want)
	}
}

func TestChatFindCloseAndResetForSessionClearCaches(t *testing.T) {
	durable, _ := buildChatFindBenchMessages(4)
	s := newSplitFindBenchStore(len(durable))
	snap := makeSplitFindSnap(s.Snapshot(), durable, nil)
	expanded := map[string]bool{}
	m, visible, msgs, controls := resolveBenchTranscript(snap, &expanded)

	f := &FindState{Open: true, Query: "LocateCursor"}
	_ = f.ensureMatches(m, visible, msgs, controls)
	if !f.textIndex.ready || len(f.textIndex.entries) == 0 || !f.rowMap.durableReady || !f.durableMatches.ready {
		t.Fatal("expected caches to be populated before Close")
	}

	f.Close()
	if f.memoReady || f.textIndex.ready || len(f.textIndex.entries) != 0 || f.rowMap.ready || f.rowMap.durableReady || len(f.rowMap.visibleIndexByID) != 0 || f.durableMatches.ready || len(f.matches) != 0 {
		t.Fatalf("Close() did not clear search caches: textReady=%v entries=%d rowReady=%v durableRow=%v dmReady=%v matches=%d",
			f.textIndex.ready, len(f.textIndex.entries), f.rowMap.ready, f.rowMap.durableReady, f.durableMatches.ready, len(f.matches))
	}

	// Re-warm and verify ResetForSession clears caches on session switch.
	f.Open = true
	f.sessionBinding = "host-1"
	f.sessionID = "s1"
	_ = f.ensureMatches(m, visible, msgs, controls)
	if !f.textIndex.ready || len(f.textIndex.entries) == 0 {
		t.Fatal("expected caches to be populated before ResetForSession")
	}

	f.ResetForSession("host-1", "s2")
	if f.memoReady || f.textIndex.ready || len(f.textIndex.entries) != 0 || f.rowMap.ready || f.rowMap.durableReady || f.durableMatches.ready || len(f.matches) != 0 {
		t.Fatalf("ResetForSession() did not clear search caches")
	}
}

func TestChatFindPendingHandoffSinglePassSnippetAndQuery(t *testing.T) {
	durable := []session.Message{
		{ID: "m1", Seq: 1, Role: "user", Kind: session.MessageKindText, Body: "First LocateCursor mention"},
		{ID: "m2", Seq: 2, Role: "assistant", Kind: session.MessageKindText, Body: "Exact snippet: ParseSearchQuery populates LocateCursor here"},
		{ID: "m3", Seq: 3, Role: "assistant", Kind: session.MessageKindText, Body: "OnlySnippetMatch without the query term"},
	}
	s := newSplitFindBenchStore(len(durable))
	snap := makeSplitFindSnap(s.Snapshot(), durable, nil)
	expanded := map[string]bool{}
	m, visible, msgs, controls := resolveBenchTranscript(snap, &expanded)
	list := &ui.ListState{}
	var uiCtx *ui.Context
	tt := ui.NewTester(func(c *ui.Context) { uiCtx = c }, 640, 360)
	tt.Frame()

	f := &FindState{}

	// Case 1: both snippet and query match m2 -> keeps Query and jumps to m2 (index 1).
	f.QueueHandoff(snap.PlanHistoryBinding, snap.SelectedID, SearchHandoff{
		Query:   "LocateCursor",
		Snippet: "...ParseSearchQuery populates LocateCursor...",
	})
	f.applyPendingHandoff(uiCtx, m, visible, msgs, controls, list)
	if f.Query != "LocateCursor" || f.ActiveIndex != 1 || f.ActiveVisibleMessageID() != "m2" || len(f.Matches()) != 2 {
		t.Fatalf("case 1 got query=%q idx=%d active=%q len=%d, want LocateCursor/1/m2/2", f.Query, f.ActiveIndex, f.ActiveVisibleMessageID(), len(f.Matches()))
	}

	// Case 2: snippet matches m3, query does NOT match m3 -> keeps cleaned snippet and jumps to m3 (index 0).
	f.QueueHandoff(snap.PlanHistoryBinding, snap.SelectedID, SearchHandoff{
		Query:   "LocateCursor",
		Snippet: "...OnlySnippetMatch...",
	})
	f.applyPendingHandoff(uiCtx, m, visible, msgs, controls, list)
	if f.Query != "OnlySnippetMatch" || f.ActiveIndex != 0 || f.ActiveVisibleMessageID() != "m3" || len(f.Matches()) != 1 {
		t.Fatalf("case 2 got query=%q idx=%d active=%q len=%d, want OnlySnippetMatch/0/m3/1", f.Query, f.ActiveIndex, f.ActiveVisibleMessageID(), len(f.Matches()))
	}

	// Case 3: snippet matches nothing -> falls back to query and lands on m1 (index 0).
	f.QueueHandoff(snap.PlanHistoryBinding, snap.SelectedID, SearchHandoff{
		Query:   "LocateCursor",
		Snippet: "...missing snippet text...",
	})
	f.applyPendingHandoff(uiCtx, m, visible, msgs, controls, list)
	if f.Query != "LocateCursor" || f.ActiveIndex != 0 || f.ActiveVisibleMessageID() != "m1" || len(f.Matches()) != 2 {
		t.Fatalf("case 3 got query=%q idx=%d active=%q len=%d, want LocateCursor/0/m1/2", f.Query, f.ActiveIndex, f.ActiveVisibleMessageID(), len(f.Matches()))
	}
}

func TestChatFindHandConstructedSnapshotBypassesStaleCache(t *testing.T) {
	msgs := []session.Message{
		{ID: "m1", Seq: 1, Role: "assistant", Kind: session.MessageKindText, Body: "initial text"},
	}
	m := Model{
		Preferences: settings.ChatPreferences{TranscriptView: "verbose"},
		Snapshot: session.ViewState{
			SelectedID:         "hand-session",
			PlanHistoryBinding: "hand-host",
			Messages:           msgs,
		},
	}
	if m.Snapshot.HistoryProjectionKey().Valid() || m.Snapshot.DurableHistoryProjectionKey().Valid() {
		t.Fatal("hand-constructed ViewState must have invalid projection keys")
	}

	f := &FindState{Open: true, Query: "Needle"}
	if got := f.ensureMatches(m, msgs, msgs, nil); len(got) != 0 {
		t.Fatalf("expected 0 matches before edit, got %d", len(got))
	}

	// Mutate body in place with identical slice length and message ID.
	msgs[0].Body = "updated with Needle"
	if got := f.ensureMatches(m, msgs, msgs, nil); len(got) != 1 || got[0].SourceMsgID != "m1" {
		t.Fatalf("hand-constructed snapshot reused stale cache after in-place mutation: got %+v", got)
	}
}
