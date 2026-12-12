package session

import (
	"encoding/json"
	"slices"
	"testing"

	"whaleisle/internal/config"
)

func workspaceSessionTabsFixture(t *testing.T, prefs *fixtureWorkspacePreferences, authority, selected string) *Store {
	t.Helper()
	host := newWorkspaceCreationHost(t)
	s := host.store
	s.applyWorkspaceBaseline(json.RawMessage(`{"type":"baseline","value":{"scratchCwd":"/scratch","items":[{"workspaceId":"one","path":"/one","sessionIds":["alpha","bravo","archived","member","project","misplaced","ambiguous"]},{"workspaceId":"two","path":"/two","sessionIds":["charlie","ambiguous"]}],"pinnedSessionIds":[],"archivedSessionIds":["archived"]}}`))
	s.BindWorkspacePreferences(host.client, authority, prefs)
	s.mu.Lock()
	s.items = []Item{
		{SessionID: "alpha", Cwd: "/one", Title: "Alpha"},
		{SessionID: "bravo", Cwd: "/one", Title: "Bravo"},
		{SessionID: "charlie", Cwd: "/two", Title: "Charlie"},
		{SessionID: "archived", Cwd: "/one"},
		{SessionID: "member", Cwd: "/one", ParentID: "alpha"},
		{SessionID: "project", Cwd: "/one", Presentation: &SessionPresentation{Owner: "project"}},
		{SessionID: "misplaced", Cwd: "/two"},
		{SessionID: "ambiguous", Cwd: "/one"},
		{SessionID: "scratch", Cwd: "/scratch"},
		{SessionID: "unregistered", Cwd: "/one"},
	}
	s.selectedID = selected
	s.invalidateViewLocked()
	s.mu.Unlock()
	t.Cleanup(func() { s.Attach(nil, nil) })
	return s
}

func captureFixtureWorkspaceSessionTabs(t *testing.T, s *Store, wantSelected string) *WorkspaceSessionTabs {
	t.Helper()
	v := s.CaptureWorkspaceSessionTabs(wantSelected, s.WorkspaceHostGeneration())
	if v == nil {
		t.Fatalf("no tab receipt for selected session %q, actual %q", wantSelected, s.SelectedSessionID())
	}
	return v
}

func TestWorkspaceConversationTabsCloseAndReopenPersistWithoutRestoringSelection(t *testing.T) {
	prefs := &fixtureWorkspacePreferences{values: map[string]config.WorkspaceNavigationPreferences{}}
	s := workspaceSessionTabsFixture(t, prefs, "host-a", "alpha")
	v := captureFixtureWorkspaceSessionTabs(t, s, "alpha")
	if len(v.Items) != 0 || prefs.writes != 0 {
		t.Fatal("viewing the strip should not create a tab or persist anything")
	}
	target, ok := v.CreationTarget()
	if !ok || target.WorkspaceID != "one" || target.SourceSessionID != "alpha" || target.HostGeneration != s.WorkspaceHostGeneration() {
		t.Fatalf("create tab gesture was not bound to its exact owner: %+v", target)
	}
	for _, id := range []string{"charlie", "archived", "member", "project", "misplaced", "ambiguous", "scratch", "unregistered"} {
		if v.CanOpenInTab(id) || v.OpenInTab(id) {
			t.Fatalf("admitted inappropriate or wrong-workspace session %q", id)
		}
	}
	if !v.OpenInTab("bravo") {
		t.Fatal("could not open an eligible ordinary conversation")
	}
	view := captureFixtureWorkspaceSessionTabs(t, s, "bravo")
	if len(view.Items) != 2 || view.Items[0].ID != "alpha" || view.Items[1].ID != "bravo" {
		t.Fatalf("adding a tab did not retain the source: %+v", view.Items)
	}
	if _, ok := v.Close("alpha"); ok {
		t.Fatal("stale pre-selection tab callback changed the new view")
	}
	if _, ok := v.CreationTarget(); ok {
		t.Fatal("stale tab creation reused the old conversation after selection changed")
	}
	tabRevision := s.WorkspaceSessionTabsRevision()
	if !view.Reorder("alpha", "bravo", true) || s.SelectedSessionID() != "bravo" || s.WorkspaceSessionTabsRevision() <= tabRevision {
		t.Fatal("same-workspace reorder failed or selected a different conversation")
	}
	writes := prefs.writes
	if view.Reorder("bravo", "alpha", false) || view.Reorder("alpha", "charlie", true) || prefs.writes != writes {
		t.Fatal("stale order or another workspace changed the persisted strip")
	}
	roundTrip := workspaceSessionTabsFixture(t, prefs, "host-a", "bravo")
	restoredOrder := captureFixtureWorkspaceSessionTabs(t, roundTrip, "bravo").Items
	if len(restoredOrder) != 2 || restoredOrder[0].ID != "bravo" || restoredOrder[1].ID != "alpha" {
		t.Fatalf("tab order didn't round-trip: %+v", restoredOrder)
	}
	view = captureFixtureWorkspaceSessionTabs(t, s, "bravo")
	if next, ok := view.Close("bravo"); !ok || next != "alpha" || s.SelectedSessionID() != "alpha" {
		t.Fatal("closing the active tab did not select its in-workspace neighbor")
	}
	view = captureFixtureWorkspaceSessionTabs(t, s, "alpha")
	if next, ok := view.Close("alpha"); !ok || next != "" || s.SelectedSessionID() != "alpha" {
		t.Fatal("last close must leave the visible conversation and not select another workspace")
	}
	snap := s.Snapshot()
	if len(snap.Items) != 10 || !slices.Equal(snap.ArchivedSessionIDs, []string{"archived"}) {
		t.Fatal("tab close changed durable conversations or archived anything")
	}
	other := workspaceSessionTabsFixture(t, prefs, "host-a", "charlie")
	if view = captureFixtureWorkspaceSessionTabs(t, other, "charlie"); len(view.Items) != 0 || view.CanReopen() {
		t.Fatal("workspace did not isolate closed tabs")
	}
	newHost := workspaceSessionTabsFixture(t, prefs, "host-b", "bravo")
	if view = captureFixtureWorkspaceSessionTabs(t, newHost, "bravo"); view.CanReopen() {
		t.Fatal("another Host with the same IDs saw old tabs")
	}
	restarted := workspaceSessionTabsFixture(t, prefs, "host-a", "bravo")
	view = captureFixtureWorkspaceSessionTabs(t, restarted, "bravo")
	if len(view.Items) != 0 || !view.CanReopen() || view.RecentlyClosed.ID != "alpha" || restarted.SelectedSessionID() != "bravo" {
		t.Fatal("restart failed to restore tab history without selecting a saved conversation")
	}
	if !view.Reopen() || restarted.SelectedSessionID() != "alpha" {
		t.Fatal("explicit reopening did not select the exact saved conversation")
	}
	view = captureFixtureWorkspaceSessionTabs(t, restarted, "alpha")
	if len(view.Items) != 1 || view.Items[0].ID != "alpha" || view.RecentlyClosed.ID != "bravo" {
		t.Fatal("reopen did not consume exactly one gallery entry")
	}
}

func TestWorkspaceConversationTabActionsRevalidateHostAndMembership(t *testing.T) {
	mutations := map[string]func(*Store){
		"host":          func(s *Store) { s.eventsGeneration++ },
		"away and back": func(s *Store) { s.followGeneration++ },
		"source":        func(s *Store) { s.selectedID = "charlie" },
		"archive":       func(s *Store) { s.archivedSessionIDs = append(s.archivedSessionIDs, "bravo") },
		"same id reused in workspace": func(s *Store) {
			r := s.workspaceMemberships["one"]
			r.CreatedAt = "replacement"
			s.workspaceMemberships["one"] = r
		},
		"move membership": func(s *Store) {
			r := s.workspaceMemberships["one"]
			r.SessionIDs = []string{"alpha"}
			s.workspaceMemberships["one"] = r
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			prefs := &fixtureWorkspacePreferences{values: map[string]config.WorkspaceNavigationPreferences{}}
			s := workspaceSessionTabsFixture(t, prefs, "host-a", "alpha")
			v := captureFixtureWorkspaceSessionTabs(t, s, "alpha")
			s.mu.Lock()
			mutate(s)
			before := s.selectedID
			s.mu.Unlock()
			if v.OpenInTab("bravo") || s.SelectedSessionID() != before || prefs.writes != 0 {
				t.Fatal("a stale tab gesture had a side effect")
			}
		})
	}
}
