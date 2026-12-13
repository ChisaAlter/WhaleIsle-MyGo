package sidebar

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/theme"
)

func TestLocalSessionSearchRanksRelatedTitlesAndOpaqueIDs(t *testing.T) {
	snap := session.ViewState{
		WorkspaceReady: true, SearchUseLocal: true, ScratchCwd: "/scratch",
		Workspaces: []session.WorkspaceRow{
			{WorkspaceID: "w", Title: "中文工作区", SessionIDs: []string{"focus", "inside", "similar"}},
		},
		ArchivedSessionIDs: []string{"needle-archive"},
		Items: []session.Item{
			{SessionID: "similar", Title: "New evidence ledger", UpdatedAt: 40},
			{SessionID: "inside", Title: "Review needle results", UpdatedAt: 30},
			{SessionID: "focus", Title: "Néedle goal", UpdatedAt: 10},
			{SessionID: "needle-copy-id", Title: "Stored conversation", Cwd: "/scratch", UpdatedAt: 50},
			{SessionID: "needle-archive", Title: "Archived", Cwd: "/scratch"},
			{SessionID: "needle-blank", Title: "Blank", Cwd: "/scratch", Blank: true},
			{SessionID: "needle-subagent", Title: "Child", Cwd: "/scratch", Origin: "subagent"},
			{SessionID: "needle-orphan", Title: "Orphan", Cwd: "/orphan"},
			{SessionID: "needle-other-owner", Title: "Owned", Cwd: "/scratch", Presentation: &session.SessionPresentation{Owner: "project"}},
		},
	}
	check := func(query string, want ...string) {
		t.Helper()
		rows, _ := deriveSessionSearchResults(snap, query)
		var got []string
		for _, row := range rows {
			got = append(got, row.Item.SessionID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("query %q produced %v, want %v", query, got, want)
		}
	}
	check("ＮＥＥＤＬＥ", "focus", "inside", "similar")
	check("needle", "focus", "inside", "similar", "needle-copy-id")
	check("  NEEDLE-COPY-ID  ", "needle-copy-id")
	check("copy-id", "needle-copy-id")
	check("ndlcpyd")
	check("中文 ndlgo", "focus")
	check("中文 unavailable")
}

func TestRankedSessionSearchRetainsFocusedRowWhenMetadataChanges(t *testing.T) {
	query, menu, opened := "", false, ""
	state := sessionSearchState{Focus: true}
	m := Model{
		SearchQuery: &query, searchState: &state, OnSelect: func(id string) { opened = id },
		Snapshot: session.ViewState{
			WorkspaceReady: true, ScratchCwd: "/scratch", SearchUseLocal: true,
			WorkspaceLayout: session.WorkspaceLayoutState{HostGeneration: 4},
			Items: []session.Item{
				{SessionID: "was-first", Title: "New draft list", Cwd: "/scratch", UpdatedAt: 2},
				{SessionID: "was-second", Title: "New detail log", Cwd: "/scratch", UpdatedAt: 1},
			},
		},
	}
	colors := theme.Resolve("system").Active(false)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			workspaceHeading(c, m, &menu, chrome.Color(colors.FG), chrome.Color(colors.Muted))
			sessionSearchResultsView(c, m, chrome.Color(colors.FG), chrome.Color(colors.Muted))
		})
	}, 390, 320)
	tt.Type("ndl")
	tt.Key(0, ui.KeyDown)
	if !tt.Focused(workspaceText("打开搜索结果 ", "Open search result ") + "was-first") {
		t.Fatal("search did not focus its first ranked result")
	}
	m.Snapshot.Items[1].Title = "NDL current"
	tt.Frame()
	if !tt.Focused(workspaceText("打开搜索结果 ", "Open search result ") + "was-first") {
		t.Fatal("a ranking change moved focus to another session")
	}
	tt.Key(0, ui.KeyEnter)
	if opened != "was-first" || query != "" {
		t.Fatalf("opened %q and left search %q", opened, query)
	}
}
