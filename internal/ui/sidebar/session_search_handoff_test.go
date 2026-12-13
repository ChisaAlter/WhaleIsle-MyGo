package sidebar

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/theme"
)

func TestSessionSearchClickHandsOffQueryAndSnippet(t *testing.T) {
	query := "  SessionSearchValue   "
	snap := session.ViewState{
		WorkspaceReady: true,
		SelectedID:     "s1",
		Items: []session.Item{
			{SessionID: "s1", Title: "Current session"},
			{SessionID: "s2", Title: "Fix session/search handoff"},
		},
		Workspaces: []session.WorkspaceRow{
			{WorkspaceID: "ws-1", Title: "WhaleIsle", SessionIDs: []string{"s1", "s2"}},
		},
		SearchRPCQuery: "SessionSearchValue",
		SearchResults: []api.SessionSearchValueItemsItem{
			{SessionId: "s2", Snippet: "...LocateSessionMatch binds SessionSearchValue..."},
		},
	}

	var got SearchResultSelection
	var selectedCalls int
	var legacyCalls int
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, Model{
			Snapshot:    snap,
			ThemeID:     theme.IDDeepseekLight,
			SearchQuery: &query,
			OnSelect: func(string) {
				legacyCalls++
			},
			OnSelectSearchResult: func(sel SearchResultSelection) {
				selectedCalls++
				got = sel
			},
		})
	}, 320, 640)

	box, ok := tt.Find("Fix session/search handoff")
	if !ok {
		t.Fatalf("search result row not rendered; texts=%v", tt.Texts())
	}
	tt.ClickAt(box.X+box.W/2, box.Y+box.H/2)
	tt.Frame()

	if selectedCalls != 1 {
		t.Fatalf("OnSelectSearchResult calls = %d, want 1", selectedCalls)
	}
	if legacyCalls != 0 {
		t.Fatalf("OnSelect legacy callback called %d times when OnSelectSearchResult is set", legacyCalls)
	}
	if got.SessionID != "s2" {
		t.Fatalf("SessionID = %q, want %q", got.SessionID, "s2")
	}
	if got.Query != "SessionSearchValue" {
		t.Fatalf("Query = %q, want %q", got.Query, "SessionSearchValue")
	}
	if got.Snippet != "...LocateSessionMatch binds SessionSearchValue..." {
		t.Fatalf("Snippet = %q, want snippet preserved", got.Snippet)
	}
	if query != "" {
		t.Fatalf("SearchQuery = %q, want cleared after click", query)
	}
}

func TestSessionSearchClickPreservesLegacyOnSelectFallback(t *testing.T) {
	query := "LocateSessionMatch"
	snap := session.ViewState{
		WorkspaceReady: true,
		SelectedID:     "s1",
		Items: []session.Item{
			{SessionID: "s1", Title: "Current session"},
			{SessionID: "s2", Title: "Target session"},
		},
		Workspaces: []session.WorkspaceRow{
			{WorkspaceID: "ws-1", Title: "WhaleIsle", SessionIDs: []string{"s1", "s2"}},
		},
		SearchRPCQuery: "LocateSessionMatch",
		SearchResults: []api.SessionSearchValueItemsItem{
			{SessionId: "s2", Snippet: "LocateSessionMatch cursor"},
		},
	}

	var gotID string
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, Model{
			Snapshot:    snap,
			ThemeID:     theme.IDDeepseekLight,
			SearchQuery: &query,
			OnSelect: func(id string) {
				gotID = id
			},
		})
	}, 320, 640)

	box, ok := tt.Find("Target session")
	if !ok {
		t.Fatalf("search result row not rendered; texts=%v", tt.Texts())
	}
	tt.ClickAt(box.X+box.W/2, box.Y+box.H/2)
	tt.Frame()

	if gotID != "s2" {
		t.Fatalf("OnSelect got %q, want %q", gotID, "s2")
	}
}
