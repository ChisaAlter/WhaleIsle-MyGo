package session

import (
	"testing"

	"whaleisle/internal/dsh"
)

func workspaceReturnFixture() *Store {
	s := New()
	s.client = &dsh.Client{}
	s.workspaceReady = true
	s.selectedID = "lead"
	s.scratchCwd = "/scratch"
	s.workspaceMemberships = map[string]workspaceMembership{
		"work":  {WorkspaceID: "work", Path: "/repo", Title: "Repo", SessionIDs: []string{"origin", "recent", "lead", "member", "remote", "archived", "other-lead"}},
		"other": {WorkspaceID: "other", Path: "/other", SessionIDs: []string{"other"}},
	}
	s.items = []Item{
		{SessionID: "origin", Cwd: "/repo", UpdatedAt: 1},
		{SessionID: "recent", Cwd: "/repo", UpdatedAt: 2},
		{SessionID: "lead", Cwd: "/private/lead", UpdatedAt: 3},
		{SessionID: "member", ParentID: "lead", Cwd: "/repo", UpdatedAt: 4},
		{SessionID: "remote", Cwd: "/other", UpdatedAt: 5},
		{SessionID: "archived", Cwd: "/repo", UpdatedAt: 6},
		{SessionID: "other-lead", Cwd: "/repo", UpdatedAt: 7},
		{SessionID: "other", Cwd: "/other", UpdatedAt: 8},
	}
	s.archivedSessionIDs = []string{"archived"}
	return s
}

func TestWorkspaceReturnUsesOnlyEligibleRegisteredConversations(t *testing.T) {
	s := workspaceReturnFixture()
	exclude := []string{"lead", "other-lead"}
	if got := s.CaptureWorkspaceReturn("lead", "/repo/", "origin", exclude); got == nil || got.destination != "origin" || got.workspace != "work" || got.Title() != "Repo" {
		t.Fatalf("the remembered original conversation was lost: %+v", got)
	}
	for _, preferred := range []string{"member", "remote", "archived", "lead", "other-lead", "other", ""} {
		if got := s.CaptureWorkspaceReturn("lead", "/repo", preferred, exclude); got == nil || got.destination != "recent" {
			t.Fatalf("preferred=%q picked an ineligible conversation: %+v", preferred, got)
		}
	}
	for _, folder := range []string{"", "/scratch", "/repo/child", "/private/lead", "/Repo"} {
		if x := s.CaptureWorkspaceReturn("lead", folder, "origin", exclude); x != nil {
			t.Fatalf("unregistered folder %q offered a return: %+v", folder, x)
		}
	}
	s.workspaceMemberships["duplicate"] = workspaceMembership{Path: "/repo", SessionIDs: []string{"recent"}}
	if got := s.CaptureWorkspaceReturn("lead", "/repo", "origin", exclude); got != nil {
		t.Fatal("an ambiguous workspace must not offer a return")
	}
}

func TestWorkspaceReturnAllowsOnlyRememberedUnlistedOrigin(t *testing.T) {
	s := workspaceReturnFixture()
	row := s.workspaceMemberships["work"]
	row.SessionIDs = nil
	s.workspaceMemberships["work"] = row
	exclude := []string{"lead", "other-lead"}
	if got := s.CaptureWorkspaceReturn("lead", "/repo", "", exclude); got != nil {
		t.Fatal("unlisted conversations cannot become the automatic fallback")
	}
	if got := s.CaptureWorkspaceReturn("lead", "/repo", "origin", exclude); got == nil || got.destination != "origin" || !got.allowUnlistedOrigin {
		t.Fatalf("the exact initial conversation was lost: %+v", got)
	}
	if got := s.CaptureWorkspaceReturn("lead", "/repo", "other", exclude); got != nil {
		t.Fatal("even the remembered entry cannot cross a workspace boundary")
	}
}

func TestWorkspaceReturnRechecksSourceAndDestination(t *testing.T) {
	for _, change := range []struct {
		name   string
		mutate func(*Store)
	}{
		{"new host", func(s *Store) { s.eventsGeneration++ }},
		{"different source", func(s *Store) { s.selectedID = "something else" }},
		{"away and back", func(s *Store) { s.followGeneration++ }},
		{"unregistered", func(s *Store) { delete(s.workspaceMemberships, "work") }},
		{"removed membership", func(s *Store) {
			row := s.workspaceMemberships["work"]
			row.SessionIDs = []string{"recent"}
			s.workspaceMemberships["work"] = row
		}},
		{"archived target", func(s *Store) { s.archivedSessionIDs = append(s.archivedSessionIDs, "origin") }},
	} {
		t.Run(change.name, func(t *testing.T) {
			s := workspaceReturnFixture()
			target := s.CaptureWorkspaceReturn("lead", "/repo", "origin", []string{"lead", "other-lead"})
			if target == nil {
				t.Fatal("expected registered return target")
			}
			change.mutate(s)
			selected := s.selectedID
			if target.Select() || s.selectedID != selected {
				t.Fatalf("stale navigation changed selection: %q", s.selectedID)
			}
		})
	}
}
