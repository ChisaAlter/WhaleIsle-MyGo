package session

import (
	"fmt"
	"reflect"
	"testing"
)

func TestBuildWorkspaceGroupsReusesStoreRevision(t *testing.T) {
	s := New()
	s.mu.Lock()
	s.items = []Item{{SessionID: "a", Title: "A", UpdatedAt: 2}, {SessionID: "b", Title: "B", UpdatedAt: 1}, {SessionID: "c", Title: "C", UpdatedAt: 3}}
	s.workspaceMemberships = map[string]workspaceMembership{"w": {WorkspaceID: "w", SessionIDs: []string{"a", "b"}}, "v": {WorkspaceID: "v", SessionIDs: []string{"c"}}}
	s.invalidateViewLocked()
	s.mu.Unlock()
	snap := s.Snapshot()
	first := BuildWorkspaceGroups(snap, snap.Items)
	if len(first) == 0 {
		t.Fatal("no groups")
	}
	if again := BuildWorkspaceGroups(snap, snap.Items); &again[0] != &first[0] {
		t.Fatal("the same revision and items regrouped")
	}
	subset := BuildWorkspaceGroups(snap, snap.Items[:1])
	if reflect.DeepEqual(subset, first) {
		t.Fatal("a different item set reused the full grouping")
	}
	if !reflect.DeepEqual(subset, buildWorkspaceGroups(snap, snap.Items[:1])) {
		t.Fatal("memoized subset differs from a direct build")
	}
	if again := BuildWorkspaceGroups(snap, snap.Items); &again[0] != &first[0] {
		t.Fatal("the full grouping was evicted by one other item set")
	}
	s.SetLastAction("changed")
	next := s.Snapshot()
	rebuilt := BuildWorkspaceGroups(next, next.Items)
	if &rebuilt[0] == &first[0] || !reflect.DeepEqual(rebuilt, first) {
		t.Fatal("a new revision did not regroup to the same result")
	}
	hand := ViewState{Items: snap.Items, Workspaces: snap.Workspaces}
	if a, b := BuildWorkspaceGroups(hand, hand.Items), BuildWorkspaceGroups(hand, hand.Items); len(a) == 0 || &a[0] == &b[0] {
		t.Fatal("a hand-built view was memoized")
	}
}

func makeWorkspaceGroupingBenchData(numWorkspaces, numItems int) (ViewState, []string) {
	items := make([]Item, numItems)
	workspaces := make([]WorkspaceRow, numWorkspaces)
	for w := range workspaces {
		dir := fmt.Sprintf(`C:\Projects\Org%d\Repo%d`, w/3, w)
		if w%3 != 0 {
			dir = fmt.Sprintf(`C:\Projects\Org%d\Repo%d\Sub%d`, w/3, (w/3)*3, w)
		}
		workspaces[w] = WorkspaceRow{
			WorkspaceID: fmt.Sprintf("ws-%02d", w),
			Path:        dir,
		}
	}
	var manual []string
	var pinned []string
	var archived []string
	for i := range items {
		id := fmt.Sprintf("sess-%04d", i)
		parent := ""
		if i > numWorkspaces && i%7 == 0 {
			parent = fmt.Sprintf("sess-%04d", i-numWorkspaces)
		}
		wsIdx := i % numWorkspaces
		items[i] = Item{
			SessionID: id,
			Title:     id,
			UpdatedAt: float64(10000 - i),
			ParentID:  parent,
			Cwd:       workspaces[wsIdx].Path,
		}
		if i%11 != 0 {
			workspaces[wsIdx].SessionIDs = append(workspaces[wsIdx].SessionIDs, id)
		}
		if i < 10 {
			pinned = append(pinned, id)
		}
		if i%12 == 0 {
			archived = append(archived, id)
		}
		if i%2 == 0 {
			manual = append(manual, id)
		}
	}
	snap := ViewState{
		Items:              items,
		SelectedID:         "sess-0000",
		Workspaces:         workspaces,
		PinnedSessionIDs:   pinned,
		ArchivedSessionIDs: archived,
		WorkspaceLayout: WorkspaceLayoutState{
			GroupBy:       "workspace",
			OrderBy:       "updated",
			SessionOrders: map[string][]string{"ws-00": manual},
		},
	}
	return snap, manual
}

func BenchmarkBuildWorkspaceGroupsDirect(b *testing.B) {
	snap, _ := makeWorkspaceGroupingBenchData(15, 500)
	b.Run("workspace_500", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = buildWorkspaceGroupsForSidebar(snap, snap.Items, false)
		}
	})
	treeSnap := snap
	treeSnap.WorkspaceLayout.GroupBy = "workspace-tree"
	b.Run("workspace_tree_500", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = buildWorkspaceGroupsForSidebar(treeSnap, treeSnap.Items, false)
		}
	})
	manualSnap := snap
	manualSnap.WorkspaceLayout.GroupBy = "workspace-tree"
	manualSnap.WorkspaceLayout.OrderBy = "manual"
	b.Run("sidebar_hoist_manual_500", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = buildWorkspaceGroupsForSidebar(manualSnap, manualSnap.Items, true)
		}
	})
}

func BenchmarkOrderedWorkspaceSessionRows(b *testing.B) {
	snap, manual := makeWorkspaceGroupingBenchData(4, 200)
	b.Run("recent_200", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = OrderedWorkspaceSessionRows(snap.Items, nil, snap.PinnedSessionIDs, "updated", false)
		}
	})
	b.Run("manual_200", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = OrderedWorkspaceSessionRows(snap.Items, manual, snap.PinnedSessionIDs, "manual", false)
		}
	})
}

func BenchmarkWorkspaceSessionOwners(b *testing.B) {
	snap, _ := makeWorkspaceGroupingBenchData(15, 500)
	b.ReportAllocs()
	for b.Loop() {
		_ = WorkspaceSessionOwners(snap.Workspaces, snap.Items)
	}
}

func BenchmarkSortItemsSidebar(b *testing.B) {
	snap, _ := makeWorkspaceGroupingBenchData(4, 500)
	buf := make([]Item, len(snap.Items))
	b.ReportAllocs()
	for b.Loop() {
		copy(buf, snap.Items)
		SortItemsSidebar(buf, snap.PinnedSessionIDs)
	}
}
