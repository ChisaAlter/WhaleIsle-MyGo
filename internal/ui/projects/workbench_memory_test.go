package projects

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/i18n"
)

func memorySearchFixture() WorkbenchState {
	return WorkbenchState{
		ProjectID: "project",
		Tab:       DrawerMemory,
		Files: []MemoryFile{
			{Name: "Launch checklist", Description: "Release evidence", Modified: "10", Size: 100},
			{Name: "Tea notes", Description: "Personal preference", Modified: "11", Size: 50},
		},
		Memory: MemorySearch{Query: "release"},
	}
}

func TestMemoryContentVersionEncoding(t *testing.T) {
	version := MemoryContentVersion([]MemoryFile{{Name: "a", Modified: "1", Size: 2}, {Name: "b", Modified: "3", Size: 4}})
	if version != "a\x001\x002\x01b\x003\x004" {
		t.Fatalf("version %q", version)
	}
}

func TestMemorySearchDebounceAndDedup(t *testing.T) {
	w := memorySearchFixture()
	start := time.Unix(1000, 0)
	if req, ok := w.SyncMemorySearch(start); ok || req.Seq != 0 {
		t.Fatalf("fired before debounce: %+v", req)
	}
	if !w.Memory.Searching || w.Memory.Seq != 1 {
		t.Fatalf("search did not start pending: %+v", w.Memory)
	}
	if _, ok := w.SyncMemorySearch(start.Add(MemorySearchDebounce - time.Millisecond)); ok {
		t.Fatal("fired before 160ms elapsed")
	}
	req, ok := w.SyncMemorySearch(start.Add(MemorySearchDebounce))
	if !ok || req.Seq != 1 || req.Query != "release" || req.Version != MemoryContentVersion(w.Files) {
		t.Fatalf("fire=%+v ok=%v", req, ok)
	}
	if w.Memory.Version != req.Version {
		t.Fatalf("fire-time version not recorded: %q != %q", w.Memory.Version, req.Version)
	}
	if _, ok := w.SyncMemorySearch(start.Add(MemorySearchDebounce + time.Second)); ok {
		t.Fatal("same query and version started a duplicate in-flight search")
	}
}

func TestMemorySearchIgnoresStaleAndFallsBackLocally(t *testing.T) {
	w := memorySearchFixture()
	start := time.Unix(1000, 0)
	w.SyncMemorySearch(start)
	first, ok := w.SyncMemorySearch(start.Add(MemorySearchDebounce))
	if !ok {
		t.Fatal("first search did not fire")
	}
	w.Memory.Query = "tea"
	w.SyncMemorySearch(start.Add(MemorySearchDebounce + time.Millisecond))
	if accepted := w.AcceptMemorySearch(first.Seq, []MemoryFile{{Name: "stale"}}, nil); accepted {
		t.Fatal("stale backend reply was accepted")
	}
	second, ok := w.SyncMemorySearch(start.Add(2*MemorySearchDebounce + time.Millisecond))
	if !ok || second.Seq <= first.Seq {
		t.Fatalf("replacement search did not fire: %+v", second)
	}
	if !w.AcceptMemorySearch(second.Seq, nil, errors.New("network is down")) {
		t.Fatal("current backend failure was not accepted")
	}
	if w.Memory.Error == "" || len(w.Memory.Results) != 1 || w.Memory.Results[0].Name != "Tea notes" {
		t.Fatalf("fallback error=%q results=%+v", w.Memory.Error, w.Memory.Results)
	}
}

func TestMemorySearchVersionRetriggerAndCancel(t *testing.T) {
	w := memorySearchFixture()
	start := time.Unix(1000, 0)
	w.SyncMemorySearch(start)
	first, _ := w.SyncMemorySearch(start.Add(MemorySearchDebounce))
	if !w.AcceptMemorySearch(first.Seq, w.Files[:1], nil) {
		t.Fatal("first result not accepted")
	}
	w.Files[0].Modified = "12"
	w.SyncMemorySearch(start.Add(MemorySearchDebounce + time.Millisecond))
	second, ok := w.SyncMemorySearch(start.Add(2*MemorySearchDebounce + time.Millisecond))
	if !ok || second.Seq <= first.Seq || second.Version == first.Version {
		t.Fatalf("version change did not retrigger: first=%+v second=%+v", first, second)
	}
	w.Tab = DrawerThreads
	w.SyncMemorySearch(start.Add(2*MemorySearchDebounce + time.Millisecond))
	if w.Memory.Searching || w.Memory.Results != nil {
		t.Fatalf("leaving memory tab did not cancel search: %+v", w.Memory)
	}
	if accepted := w.AcceptMemorySearch(second.Seq, w.Files, nil); accepted {
		t.Fatal("cancelled search reply was accepted")
	}
}

func TestMemorySearchEmptyQueryDoesNotCallBackend(t *testing.T) {
	w := memorySearchFixture()
	w.Memory.Query = "  "
	now := time.Unix(1000, 0)
	w.SyncMemorySearch(now)
	if req, ok := w.SyncMemorySearch(now.Add(10 * MemorySearchDebounce)); ok || req.Seq != 0 {
		t.Fatalf("empty query fired: %+v", req)
	}
	if w.Memory.Searching || w.Memory.Results != nil {
		t.Fatalf("empty query state=%+v", w.Memory)
	}
}

func TestPaintedMemorySearchFieldAndHonestEmptyState(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 900
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerOpen, Tab: DrawerMemory, DrawerWidth: WorkbenchDrawerDefaultWidth}
	m.OnMaterial = func(id, path string) {
		m.Material = &projectflow.MaterialDraft{ProjectID: id, Path: path, Draft: "Rules body", Saved: "Rules body", Loaded: true}
		m.MaterialMutable = true
	}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	tt.Frame()
	if !tt.HasText("This Project has no shared memory files listed yet.") {
		t.Fatalf("honest empty memory state missing: %q", tt.Texts())
	}
	if err := tt.SetValue("Search project memory", "release"); err != nil {
		t.Fatal(err)
	}
	if o.Workbench.Memory.Query != "release" {
		t.Fatalf("search input is not bound to workbench state: %q", o.Workbench.Memory.Query)
	}
	if !o.Workbench.Memory.Searching {
		t.Fatal("non-empty memory query did not enter the debounced searching state")
	}
	if tt.HasText("Search completed") {
		t.Fatal("memory search painted a fake success")
	}
	if !tt.HasText("Project rules") {
		t.Fatal("project rules are missing from the memory tab")
	}
}

func TestPaintedMemorySearchUsesFrameClockDebounce(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 900
	o.Workbench = WorkbenchState{
		ProjectID:   "project-fixture",
		Pref:        DrawerOpen,
		Tab:         DrawerMemory,
		DrawerWidth: WorkbenchDrawerDefaultWidth,
		Files:       []MemoryFile{{Name: "Launch checklist", Description: "Release evidence", Modified: "10", Size: 100}},
	}
	var calls int
	m.SearchMemory = func(req MemorySearchRequest, files []MemoryFile) ([]MemoryFile, error) {
		calls++
		return files, nil
	}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	start := time.Unix(2000, 0)
	tt.SetTime(start)
	if err := tt.SetValue("Search project memory", "release"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || !o.Workbench.Memory.Searching {
		t.Fatalf("search fired prematurely: calls=%d searching=%v", calls, o.Workbench.Memory.Searching)
	}
	tt.SetTime(start.Add(MemorySearchDebounce - time.Millisecond))
	if calls != 0 {
		t.Fatalf("search fired before debounce elapsed: calls=%d", calls)
	}
	tt.SetTime(start.Add(MemorySearchDebounce))
	if calls != 1 || o.Workbench.Memory.Searching {
		t.Fatalf("search did not fire on frame clock after debounce: calls=%d searching=%v", calls, o.Workbench.Memory.Searching)
	}
}
