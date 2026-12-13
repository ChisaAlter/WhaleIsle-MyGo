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

func TestWorkbenchEnsurePreservesCallbacks(t *testing.T) {
	lib, mem, proj, closed := 0, 0, 0, 0
	w := &WorkbenchState{
		Pref:            DrawerOpen,
		DrawerWidth:     360,
		OnLibraryReload: func() { lib++ },
		OnMemoryReload:  func() { mem++ },
		OnProjectReload: func() { proj++ },
		OnClose:         func() { closed++ },
	}
	w.EnsureProject("p1")
	if w.ProjectID != "p1" || w.Pref != DrawerOpen || w.DrawerWidth != 360 {
		t.Fatalf("ensure did not initialize project state: %+v", w)
	}
	if w.OnLibraryReload == nil || w.OnMemoryReload == nil || w.OnProjectReload == nil || w.OnClose == nil {
		t.Fatal("ensure cleared workbench callbacks on first project assignment")
	}
	w.EnsureProject("p2")
	if w.ProjectID != "p2" || w.OnLibraryReload == nil || w.OnMemoryReload == nil || w.OnProjectReload == nil || w.OnClose == nil {
		t.Fatal("ensure cleared workbench callbacks on project switch")
	}
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "library.updated", ProjectID: "p2"})
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "memory.updated", ProjectID: "p2"})
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "project.updated", ProjectID: "p2"})
	w.ApplyLiveEvent(ProjectLiveEvent{Type: "project.deleted", ProjectID: "p2"})
	if lib != 1 || mem != 1 || proj != 1 || closed != 1 {
		t.Fatalf("callbacks not invoked after ensure: lib=%d mem=%d proj=%d closed=%d", lib, mem, proj, closed)
	}
}

func TestObserverDetachReadsClearsWorkbenchCallbacks(t *testing.T) {
	o := &ObserverState{
		ProjectID: "p1",
		Workbench: WorkbenchState{
			ProjectID:       "p1",
			OnLibraryReload: func() {},
			OnMemoryReload:  func() {},
			OnProjectReload: func() {},
			OnClose:         func() {},
		},
	}
	o.DetachReads()
	if o.Workbench.OnLibraryReload != nil || o.Workbench.OnMemoryReload != nil || o.Workbench.OnProjectReload != nil || o.Workbench.OnClose != nil {
		t.Fatal("DetachReads left stale workbench callbacks attached")
	}
}
