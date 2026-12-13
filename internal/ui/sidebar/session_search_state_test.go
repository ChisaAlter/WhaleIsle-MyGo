package sidebar

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestSessionSearchDismissalKeepsTypingEmptyAndNonemptyOutside(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale("en")
	defer i18n.SetLocale(previous)
	query := ""
	state := sessionSearchState{}
	menu := false
	focus := false
	m := Model{SearchQuery: &query, SearchFocus: &focus, searchState: &state}
	colors := theme.Resolve("deepseek.light").Light
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			workspaceHeading(c, m, &menu, chrome.Color(colors.FG), chrome.Color(colors.Muted))
			ui.Button(c, "Outside search").Height(40)
		})
	}, 340, 180)
	open := func() {
		t.Helper()
		if err := tt.Click(i18n.T(i18n.KeySidebarSearch)); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !state.Expanded {
			t.Fatal("opening search did not survive own press")
		}
	}
	open()
	if err := tt.Click("Outside search"); err != nil {
		t.Fatal(err)
	}
	if state.Expanded {
		t.Fatal("empty search did not collapse on outside click")
	}
	open()
	tt.Type("x")
	tt.Key(0, ui.KeyBackspace)
	if query != "" || !state.Expanded {
		t.Fatalf("backspace collapsed expanded input: %q %+v", query, state)
	}
	tt.Type("needle")
	if err := tt.Click("Outside search"); err != nil {
		t.Fatal(err)
	}
	if query != "needle" || !state.Expanded {
		t.Fatal("outside click discarded a nonempty search")
	}
	if err := tt.Click("Clear search"); err != nil {
		t.Fatal(err)
	}
	if query != "" || state.Expanded {
		t.Fatal("clear did not reset and collapse search")
	}
	focus = true
	tt.Frame()
	if !state.Expanded || focus {
		t.Fatal("external focus request did not expand and consume once")
	}
	tt.Key(0, ui.KeyEscape)
	if state.Expanded {
		t.Fatal("Escape did not collapse search")
	}
	m.Snapshot.WorkspaceLayout.GroupBy = "flat"
	tt.Frame()
	if !tt.HasText("Sessions") {
		t.Fatal("flat grouping retained the workspace heading")
	}
}

func TestSessionSearchResultHasTwoRowsAndReturnsToExistingTree(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale("en")
	defer i18n.SetLocale(previous)
	query := "needle"
	state := sessionSearchState{Expanded: true}
	opened := ""
	snap := session.ViewState{WorkspaceReady: true, ScratchCwd: "/scratch", SelectedID: "old", SearchRPCQuery: query, Workspaces: []session.WorkspaceRow{{WorkspaceID: "w", Title: "A long workspace label for clipping", SessionIDs: []string{"hit"}}}, Items: []session.Item{{SessionID: "hit", Title: "needle title", Running: true}}, SearchResults: []api.SessionSearchValueItemsItem{{SessionId: "hit", Snippet: "needle in long content"}}}
	snap.WorkspaceLayout.GroupBy = "flat"
	m := Model{SearchQuery: &query, searchState: &state, Snapshot: snap, OnSelect: func(id string) { opened = id }}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(280).Children(func() { sessionSearchResultsView(c, m, ui.RGB(0, 0, 0), ui.RGB(100, 100, 100)) })
	}, 280, 180)
	row, ok := tt.Find(workspaceText("打开搜索结果 ", "Open search result ") + "hit")
	if !ok || row.H < 48 {
		t.Fatalf("search result has no48px seat: %+v", row)
	}
	title, _ := tt.Find("needle title")
	workspace, _ := tt.Find("A long workspace label for clipping")
	snippet, _ := tt.Find("needle in long content")
	meta, _ := tt.Find(workspaceText("搜索结果上下文 ", "Search result context ") + "hit")
	if title.Y >= workspace.Y || workspace.Y != snippet.Y || workspace.X >= snippet.X || workspace.W > meta.W*.4+1 || meta.X < row.X+20 {
		t.Fatalf("source two-row context violated row=%+v title=%+v ws=%+v snippet=%+v meta=%+v", row, title, workspace, snippet, meta)
	}
	if tt.HasText("● needle title") {
		t.Fatal("status leaked into the title instead of the status slot")
	}
	if err := tt.Click(workspaceText("打开搜索结果 ", "Open search result ") + "hit"); err != nil {
		t.Fatal(err)
	}
	if opened != "hit" || query != "" || state.Expanded || state.Reveal != "hit" || state.RevealSerial == 0 {
		t.Fatalf("result did not close search and retain exact tree reveal: open=%q q=%q state=%+v", opened, query, state)
	}
}

func TestSearchKeyboardFocusAndReopenUsesExistingSession(t *testing.T) {
	for _, tc := range []struct {
		locale string
		width  int
		dark   bool
	}{{i18n.LocaleZH, 360, true}, {i18n.LocaleEN, 768, false}} {
		t.Run(tc.locale, func(t *testing.T) {
			previous := i18n.Locale()
			i18n.SetLocale(tc.locale)
			defer i18n.SetLocale(previous)
			query, menu, opened := "", false, ""
			state := sessionSearchState{Focus: true}
			snap := session.ViewState{
				WorkspaceReady: true, ClientReady: true, ScratchCwd: "/scratch", SearchRPCQuery: "needle",
				ArchivedSessionIDs: []string{"old"},
				WorkspaceLayout:    session.WorkspaceLayoutState{ArchivedFilter: "show"},
				Items: []session.Item{
					{SessionID: "old", Title: "Needle archived", Cwd: "/scratch", UpdatedAt: 2},
					{SessionID: "active", Title: "Needle existing session", Cwd: "/scratch", UpdatedAt: 1},
				},
			}
			m := Model{SearchQuery: &query, searchState: &state, Snapshot: snap, SystemDark: tc.dark,
				OnSelect: func(id string) { opened = id }}
			colors := theme.Resolve("system").Active(tc.dark)
			search := i18n.T(i18n.KeySidebarSearch)
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					workspaceHeading(c, m, &menu, chrome.Color(colors.FG), chrome.Color(colors.Muted))
					sessionSearchResultsView(c, m, chrome.Color(colors.FG), chrome.Color(colors.Muted))
				})
			}, tc.width, 300)
			pressDown := func() {
				t.Helper()
				tt.Type("needle")
				tt.Key(0, ui.KeyDown)
				if !tt.Focused(workspaceText("打开搜索结果 ", "Open search result ")+"active") || opened != "" {
					t.Fatalf("down arrow did not focus the existing, openable session: %v", tt.Texts())
				}
			}
			pressDown()
			tt.Key(0, ui.KeyEscape)
			if !tt.Focused(search) || state.Expanded || query != "" || opened != "" {
				t.Fatalf("cancelling search did not restore trigger focus: q=%q state=%+v", query, state)
			}
			tt.Key(0, ui.KeyEnter)
			pressDown()
			tt.Key(0, ui.KeyEnter)
			if opened != "active" || state.Expanded || state.Reveal != "active" || query != "" {
				t.Fatalf("keyboard reopen lost exact ID or normal tree: opened=%q state=%+v", opened, state)
			}
		})
	}
}

func TestSearchFeedbackDistinguishesWaitingPartialAndEmpty(t *testing.T) {
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		t.Run(locale, func(t *testing.T) {
			previous := i18n.Locale()
			i18n.SetLocale(locale)
			defer i18n.SetLocale(previous)
			query := "new query"
			m := Model{SearchQuery: &query, Snapshot: session.ViewState{ClientReady: true}}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Width(360).Children(func() {
					sessionSearchResultsView(c, m, ui.RGB(0, 0, 0), ui.RGB(80, 80, 80))
				})
			}, 360, 180)
			waiting := workspaceText("正在加载会话…", "Loading sessions…")
			searching := workspaceText("正在搜索会话正文…", "Searching conversation content…")
			partial := workspaceText("没有匹配的标题、工作区或会话 ID。", "No matching titles, workspaces, or session IDs.")
			empty := i18n.T(i18n.KeyWSSearchNoMatches)
			require := func(want string) {
				t.Helper()
				tt.Frame()
				for _, label := range []string{waiting, searching, partial, empty} {
					if tt.HasText(label) != (label == want) {
						t.Fatalf("want %q only; got %v", want, tt.Texts())
					}
				}
			}
			require(waiting)
			m.Snapshot.WorkspaceReady = true
			m.Snapshot.SearchRPCQuery = "previous query"
			require(searching)
			m.Snapshot.SearchRPCQuery = query
			m.Snapshot.SearchLoading = true
			require(searching)
			m.Snapshot.SearchLoading = false
			m.Snapshot.SearchUseLocal = true
			require(partial)
			m.Snapshot.SearchUseLocal = false
			require(empty)
		})
	}
}

func TestSessionSearchRevealConsumptionPreservesMarkAndAllowsFoldReset(t *testing.T) {
	state := sessionSearchState{Reveal: "hit-55", RevealSerial: 1}
	marks := workspaceWatermarkState{Marks: map[string]int{}}
	group := session.WorkspaceGroup{Key: "w", Kind: "workspace"}
	for i := 1; i <= 55; i++ {
		group.Items = append(group.Items, session.Item{SessionID: fmt.Sprintf("hit-%d", i), UpdatedAt: float64(56 - i)})
	}
	m := Model{searchState: &state, workspaceWatermarks: &marks}
	m.Snapshot.WorkspaceLayout.OrderBy = "updated"
	ui.NewTester(func(c *ui.Context) {
		visible := visibleWorkspaceSessionRows(m, group)
		retainWorkspaceWatermark(m, group.Key, visible.Watermark)
		row := ui.Box(c.Key("revealed-tree-row")).Height(32)
		revealSessionSearchRow(row, m, "hit-55")
	}, 300, 100)
	if state.Reveal != "" || state.RevealSerial != 1 || marks.Marks[group.Key] != 55 {
		t.Fatalf("reveal was not consumed after retaining its unlimited mark: state=%+v marks=%v", state, marks.Marks)
	}
	if got := visibleWorkspaceSessionRows(m, group).Watermark; got != 55 {
		t.Fatalf("consumed reveal lost its retained mark: %d", got)
	}
	resetWorkspaceWatermark(m, group.Key, []session.WorkspaceGroup{group})
	if got := visibleWorkspaceSessionRows(m, group).Watermark; got != workspaceWatermarkBase {
		t.Fatalf("stale search reveal defeated fold reset: %d", got)
	}
}
