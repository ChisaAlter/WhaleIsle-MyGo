package config

import "testing"

func TestWorkspaceTabPreferencesMergeSeparatelyFromOtherWorkspaceViews(t *testing.T) {
	s, dir, base := workspaceMergeStore(t)
	external, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	remote := cloneWorkspaceMergeFixture(t, base)
	remote.GroupBy = "flat"
	remote.SessionTabs = map[string]WorkspaceSessionTabPreferences{
		"remote-workspace": {Open: []string{"other"}},
	}
	if err := external.SaveWorkspaceNavigationPreferences("host-a", remote); err != nil {
		t.Fatal(err)
	}
	local := cloneWorkspaceMergeFixture(t, base)
	local.SessionTabs = map[string]WorkspaceSessionTabPreferences{
		"local-workspace": {Open: []string{"current"}, Closed: []string{"prior"}},
	}
	merged, err := s.MergeWorkspaceNavigationPreferences("host-a", base, local)
	if err != nil {
		t.Fatal(err)
	}
	if merged.GroupBy != "flat" || len(merged.SessionTabs) != 2 {
		t.Fatalf("concurrent view edits were overwritten: %+v", merged)
	}
	value := merged.SessionTabs["local-workspace"]
	if len(value.Open) != 1 || value.Open[0] != "current" || len(value.Closed) != 1 || value.Closed[0] != "prior" {
		t.Fatalf("open/closed tab preferences were not round-tripped: %+v", value)
	}
}
