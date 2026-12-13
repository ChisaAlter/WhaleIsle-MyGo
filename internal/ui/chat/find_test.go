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
