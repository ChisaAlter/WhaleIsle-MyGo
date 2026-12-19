package sidebar

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectlegacy"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/projects"
)

// TestSidebarSearchGeometryUnchangedByUnmatchedLegacy pins the CI regression
// fix: legacy data that does not match the search query must not alter the
// search body's mounted virtual rows or text in any way — the section
// renders nothing, so the list geometry is byte-identical to the no-legacy
// case (the Linux -race runner has different font metrics than Windows and
// any always-present rows shift the virtualization window).
func TestSidebarSearchGeometryUnchangedByUnmatchedLegacy(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() {
		i18n.SetLocale(i18n.DefaultLocale)
		sidebarVirtualRowHook = nil
	})

	const total = 40
	items := make([]session.Item, total)
	ids := make([]string, total)
	for i := range items {
		id := fmt.Sprintf("hit-%03d", i)
		ids[i] = id
		items[i] = session.Item{SessionID: id, Title: fmt.Sprintf("needle result %03d", i)}
	}
	query := "needle"
	base := Model{
		ThemeID:         "deepseek.light",
		ViewportW:       320,
		ViewportH:       320,
		ConnectionReady: true,
		SearchQuery:     &query,
		Snapshot: session.ViewState{
			WorkspaceReady: true,
			Workspaces:     []session.WorkspaceRow{{WorkspaceID: "ws", Title: "Workspace", SessionIDs: ids}},
			Items:          items,
		},
	}

	render := func(m Model) (map[int]string, []string) {
		built := map[int]string{}
		sidebarVirtualRowHook = func(surface string, index int, id string) {
			if surface == "search" {
				built[index] = id
			}
		}
		tt := ui.NewTester(func(c *ui.Context) {
			clear(built)
			View(c, m)
		}, 320, 320)
		texts := tt.Texts()
		sidebarVirtualRowHook = nil
		return built, texts
	}

	withoutLegacyRows, withoutLegacyTexts := render(base)

	withLegacy := base
	withLegacy.Legacy = projects.LegacyModel{
		Loaded:   true,
		Expanded: true,
		ThemeID:  "deepseek.light",
		Projects: []projects.LegacyProject{
			{
				Project: projectlegacy.Project{ID: "p-legacy", Title: "unrelated legacy project", Lifecycle: "ready"},
				Requests: []projectlegacy.Request{
					{
						ID: "r-legacy", ProjectID: "p-legacy", Title: "unrelated request", Revision: 1,
						Versions: []projectlegacy.RequestVersion{{Revision: 1, Goal: "nothing matching the query"}},
						Queue:    &projectlegacy.RequestQueue{State: "active"},
					},
				},
				Imported: map[string]int{},
			},
		},
	}
	withLegacyRows, withLegacyTexts := render(withLegacy)

	if !reflect.DeepEqual(withoutLegacyRows, withLegacyRows) {
		t.Fatalf("virtual rows differ:\nwithout: %v\nwith:    %v", withoutLegacyRows, withLegacyRows)
	}
	if !reflect.DeepEqual(withoutLegacyTexts, withLegacyTexts) {
		t.Fatalf("texts differ:\nwithout: %v\nwith:    %v", withoutLegacyTexts, withLegacyTexts)
	}
	for _, text := range withLegacyTexts {
		if text == "unrelated legacy project" || text == "unrelated request" {
			t.Fatalf("unmatched legacy content leaked into the search body")
		}
	}
}

// TestSidebarSearchShowsMatchingLegacy is the positive control: a matching
// legacy request does appear in search mode.
func TestSidebarSearchShowsMatchingLegacy(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	query := "needle"
	m := Model{
		ThemeID:         "deepseek.light",
		ViewportW:       320,
		ViewportH:       480,
		ConnectionReady: true,
		SearchQuery:     &query,
		Snapshot: session.ViewState{
			WorkspaceReady: true,
			Workspaces:     []session.WorkspaceRow{{WorkspaceID: "ws", Title: "Workspace"}},
		},
		Legacy: projects.LegacyModel{
			Loaded:   true,
			Expanded: true,
			ThemeID:  "deepseek.light",
			Projects: []projects.LegacyProject{
				{
					Project: projectlegacy.Project{ID: "p-legacy", Title: "legacy project", Lifecycle: "ready"},
					Requests: []projectlegacy.Request{
						{
							ID: "r-legacy", ProjectID: "p-legacy", Title: "needle in legacy", Revision: 1,
							Versions: []projectlegacy.RequestVersion{{Revision: 1, Goal: "goal"}},
							Queue:    &projectlegacy.RequestQueue{State: "active"},
						},
					},
					Imported: map[string]int{},
				},
			},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 320, 480)
	if !tt.HasText("needle in legacy") {
		t.Fatalf("matching legacy request missing from search body:\n%v", tt.Texts())
	}
}
