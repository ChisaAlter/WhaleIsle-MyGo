package projects

import "testing"

func TestApplyLiveEventIgnoresOtherProjects(t *testing.T) {
	w := &WorkbenchState{ProjectID: "project", Pref: DrawerOpen}
	calls := 0
	w.OnLibraryReload = func() { calls++ }
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "library.updated", ProjectID: "other"})
	if w.LiveGeneration != 0 || calls != 0 || w.ProjectDeleted {
		t.Fatalf("other project changed workbench: %+v calls=%d", w, calls)
	}
}

func TestApplyLiveEventReloadsLibraryProjectAndMemory(t *testing.T) {
	w := &WorkbenchState{ProjectID: "project", Pref: DrawerOpen}
	library, project, memory := 0, 0, 0
	w.OnLibraryReload = func() { library++ }
	w.OnProjectReload = func() { project++ }
	w.OnMemoryReload = func() { memory++ }
	w.Memory.Version = "old-version"

	w.ApplyLiveEvent(ProjectLiveEvent{Type: "library.updated", ProjectID: "project"})
	if library != 1 || project != 0 || memory != 0 || w.LiveGeneration != 1 {
		t.Fatalf("library update: gen=%d calls=%d/%d/%d", w.LiveGeneration, library, project, memory)
	}
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "project.updated", ProjectID: "project"})
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "coordinator.notified", ProjectID: "project"})
	if project != 2 || w.LiveGeneration != 3 {
		t.Fatalf("project updates: gen=%d project=%d", w.LiveGeneration, project)
	}
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "memory.updated", ProjectID: "project"})
	if memory != 1 || w.Memory.Version != "" || w.LiveGeneration != 4 {
		t.Fatalf("memory update: gen=%d memory=%d version=%q", w.LiveGeneration, memory, w.Memory.Version)
	}
}

func TestApplyLiveEventProjectDeletedClosesWorkbench(t *testing.T) {
	w := &WorkbenchState{ProjectID: "project", Pref: DrawerOpen}
	closed := 0
	w.OnClose = func() { closed++ }
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "project.deleted", ProjectID: "project"})
	if !w.ProjectDeleted || w.Pref != DrawerClosed || closed != 1 {
		t.Fatalf("deleted project did not close honestly: %+v closed=%d", w, closed)
	}
}
