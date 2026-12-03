package sidebar

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestSidebarFlatModeVirtualizesAndScrolls(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() {
		i18n.SetLocale(i18n.DefaultLocale)
		sidebarVirtualRowHook = nil
	})

	const total = 120
	items := make([]session.Item, total)
	ids := make([]string, total)
	for i := range items {
		id := fmt.Sprintf("flat-%03d", i)
		ids[i] = id
		items[i] = session.Item{SessionID: id, Title: fmt.Sprintf("Flat Row %03d", i)}
	}
	m := Model{
		ThemeID:         "deepseek.light",
		ViewportW:       320,
		ViewportH:       360,
		ConnectionReady: true,
		Snapshot: session.ViewState{
			WorkspaceReady: true,
			Workspaces:     []session.WorkspaceRow{{WorkspaceID: "ws", Title: "Workspace", SessionIDs: ids}},
			Items:          items,
			WorkspaceLayout: session.WorkspaceLayoutState{
				GroupBy: "flat",
			},
		},
	}

	built := map[int]string{}
	sidebarVirtualRowHook = func(surface string, index int, id string) {
		if surface == "flat" {
			built[index] = id
		}
	}

	tt := ui.NewTester(func(c *ui.Context) {
		clear(built)
		View(c, m)
	}, 320, 360)
	clear(built)
	tt.Frame()

	if len(built) == 0 || len(built) >= 22 {
		t.Fatalf("flat viewport built %d rows on initial frame, want bounded subset (<22)", len(built))
	}
	if !tt.HasText("Flat Row 000") || tt.HasText("Flat Row 045") {
		t.Fatalf("flat viewport initial visibility wrong: has0=%v has45=%v built=%d", tt.HasText("Flat Row 000"), tt.HasText("Flat Row 045"), len(built))
	}

	firstRect, ok := tt.Find("Flat Row 000")
	if !ok {
		t.Fatal("missing first flat row before wheel scroll")
	}
	for range 8 {
		tt.Scroll(firstRect.X+10, firstRect.Y+10, 0, 240)
	}
	clear(built)
	tt.Frame()

	if len(built) == 0 || len(built) >= 24 {
		t.Fatalf("flat viewport built %d rows after scroll, want bounded subset (<24)", len(built))
	}
	if tt.HasText("Flat Row 000") {
		t.Fatal("top flat row stayed mounted after scrolling down")
	}
	scrolledTarget := false
	for idx := range built {
		if idx >= 15 {
			scrolledTarget = true
			break
		}
	}
	if !scrolledTarget {
		t.Fatalf("wheel scroll did not advance flat list rows: built=%v", built)
	}
}

func TestSidebarArchivedSectionVirtualizesAndScrolls(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() {
		i18n.SetLocale(i18n.DefaultLocale)
		sidebarVirtualRowHook = nil
	})

	const total = 120
	items := make([]session.Item, total+1)
	archivedIDs := make([]string, total)
	items[0] = session.Item{SessionID: "active-1", Title: "Active Session"}
	for i := 0; i < total; i++ {
		id := fmt.Sprintf("arch-%03d", i)
		archivedIDs[i] = id
		items[i+1] = session.Item{SessionID: id, Title: fmt.Sprintf("Archived Row %03d", i)}
	}
	m := Model{
		ThemeID:         "deepseek.light",
		ViewportW:       320,
		ViewportH:       360,
		ConnectionReady: true,
		Snapshot: session.ViewState{
			WorkspaceReady:     true,
			Workspaces:         []session.WorkspaceRow{{WorkspaceID: "ws", Title: "Workspace", SessionIDs: append([]string{"active-1"}, archivedIDs...)}},
			ArchivedSessionIDs: archivedIDs,
			Items:              items,
		},
	}

	built := map[int]string{}
	sidebarVirtualRowHook = func(surface string, index int, id string) {
		if surface == "archive" {
			built[index] = id
		}
	}

	tt := ui.NewTester(func(c *ui.Context) {
		clear(built)
		View(c, m)
	}, 320, 360)

	if err := tt.Click(i18n.T(i18n.KeySidebarArchivedSection)); err != nil {
		t.Fatalf("expand archived section failed: %v", err)
	}
	clear(built)
	tt.Frame()

	if len(built) == 0 || len(built) >= 20 {
		t.Fatalf("expanded archived list built %d rows, want bounded subset (<20)", len(built))
	}
	if !tt.HasText("Archived Row 000") || tt.HasText("Archived Row 025") {
		t.Fatalf("expanded archived visibility wrong: has0=%v has25=%v built=%d", tt.HasText("Archived Row 000"), tt.HasText("Archived Row 025"), len(built))
	}

	firstArch, ok := tt.Find("Archived Row 000")
	if !ok {
		t.Fatal("missing first archived row before wheel scroll")
	}
	for range 6 {
		tt.Scroll(firstArch.X+10, firstArch.Y+10, 0, 240)
	}
	clear(built)
	tt.Frame()

	if len(built) == 0 || len(built) >= 22 {
		t.Fatalf("archived list built %d rows after scroll, want bounded subset (<22)", len(built))
	}
	if tt.HasText("Archived Row 000") {
		t.Fatal("top archived row stayed mounted after scrolling down")
	}
}

func TestSidebarSearchResultsVirtualizesAndScrolls(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() {
		i18n.SetLocale(i18n.DefaultLocale)
		sidebarVirtualRowHook = nil
	})

	const total = 80
	items := make([]session.Item, total)
	ids := make([]string, total)
	for i := range items {
		id := fmt.Sprintf("hit-%03d", i)
		ids[i] = id
		items[i] = session.Item{SessionID: id, Title: fmt.Sprintf("needle result %03d", i)}
	}
	query := "needle"
	m := Model{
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
	clear(built)
	tt.Frame()

	if len(built) == 0 || len(built) >= 16 {
		t.Fatalf("search results viewport built %d rows, want bounded subset (<16)", len(built))
	}
	if !tt.HasText("needle result 000") || tt.HasText("needle result 040") {
		t.Fatalf("search viewport initial visibility wrong: has0=%v has40=%v built=%d", tt.HasText("needle result 000"), tt.HasText("needle result 040"), len(built))
	}

	firstHit, ok := tt.Find("needle result 000")
	if !ok {
		t.Fatal("missing first search hit before wheel scroll")
	}
	for range 8 {
		tt.Scroll(firstHit.X+10, firstHit.Y+10, 0, 240)
	}
	clear(built)
	tt.Frame()

	if len(built) == 0 || len(built) >= 18 {
		t.Fatalf("search results built %d rows after scroll, want bounded subset (<18)", len(built))
	}
	if tt.HasText("needle result 000") {
		t.Fatal("top search result stayed mounted after scrolling down")
	}
	scrolledTarget := false
	for idx := range built {
		if idx >= 10 {
			scrolledTarget = true
			break
		}
	}
	if !scrolledTarget {
		t.Fatalf("wheel scroll did not advance search results: built=%v", built)
	}
}

func TestSidebarWorkspaceGroupModeVirtualizesAndScrolls(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() {
		i18n.SetLocale(i18n.DefaultLocale)
		sidebarVirtualRowHook = nil
	})

	const numWorkspaces = 40
	const sessionsPerWorkspace = 3
	workspaces := make([]session.WorkspaceRow, numWorkspaces)
	items := make([]session.Item, 0, numWorkspaces*sessionsPerWorkspace)
	collapsed := make(map[string]bool, numWorkspaces)
	for w := 0; w < numWorkspaces; w++ {
		wsID := fmt.Sprintf("ws-%02d", w)
		collapsed[wsID] = false
		sids := make([]string, sessionsPerWorkspace)
		for s := 0; s < sessionsPerWorkspace; s++ {
			id := fmt.Sprintf("ws-%02d-s-%02d", w, s)
			sids[s] = id
			items = append(items, session.Item{SessionID: id, Title: fmt.Sprintf("Group %02d Session %02d", w, s)})
		}
		workspaces[w] = session.WorkspaceRow{
			WorkspaceID: wsID,
			Title:       fmt.Sprintf("Workspace %02d", w),
			Path:        fmt.Sprintf("/repo/ws-%02d", w),
			SessionIDs:  sids,
		}
	}
	m := Model{
		ThemeID:         "deepseek.light",
		ViewportW:       320,
		ViewportH:       360,
		ConnectionReady: true,
		Snapshot: session.ViewState{
			WorkspaceReady: true,
			Workspaces:     workspaces,
			Items:          items,
			WorkspaceLayout: session.WorkspaceLayoutState{
				GroupBy:        "workspace",
				HostGeneration: 1,
				Collapsed:      collapsed,
			},
		},
	}

	built := map[int]string{}
	sidebarVirtualRowHook = func(surface string, index int, id string) {
		if surface == "workspace" {
			built[index] = id
		}
	}

	tt := ui.NewTester(func(c *ui.Context) {
		clear(built)
		View(c, m)
	}, 320, 360)
	clear(built)
	tt.Frame()

	// Total flattened rows = 40 * (1 header + 3 sessions) = 160; virtualized
	// viewport must build only a small bounded window around the visible rows.
	if len(built) == 0 || len(built) >= 28 {
		t.Fatalf("workspace group viewport built %d rows on initial frame, want bounded subset (<28)", len(built))
	}
	if !tt.HasText("Workspace 00") || tt.HasText("Workspace 30") {
		t.Fatalf("workspace group initial visibility wrong: has0=%v has30=%v built=%d", tt.HasText("Workspace 00"), tt.HasText("Workspace 30"), len(built))
	}

	firstRect, ok := tt.Find("Workspace 00")
	if !ok {
		t.Fatal("missing first workspace header before wheel scroll")
	}
	for range 10 {
		tt.Scroll(firstRect.X+10, firstRect.Y+10, 0, 240)
	}
	clear(built)
	tt.Frame()

	if len(built) == 0 || len(built) >= 28 {
		t.Fatalf("workspace group viewport built %d rows after scroll, want bounded subset (<28)", len(built))
	}
	if tt.HasText("Workspace 00") {
		t.Fatal("top workspace header stayed mounted after scrolling down")
	}
}

func BenchmarkSidebarWorkspaceGroupsViewport(b *testing.B) {
	i18n.SetLocale("en")
	b.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	const numWorkspaces = 50
	const sessionsPerWorkspace = 4
	workspaces := make([]session.WorkspaceRow, numWorkspaces)
	items := make([]session.Item, 0, numWorkspaces*sessionsPerWorkspace)
	collapsed := make(map[string]bool, numWorkspaces)
	for w := 0; w < numWorkspaces; w++ {
		wsID := fmt.Sprintf("ws-%02d", w)
		collapsed[wsID] = false
		sids := make([]string, sessionsPerWorkspace)
		for s := 0; s < sessionsPerWorkspace; s++ {
			id := fmt.Sprintf("ws-%02d-s-%02d", w, s)
			sids[s] = id
			items = append(items, session.Item{SessionID: id, Title: fmt.Sprintf("Group %02d Session %02d", w, s)})
		}
		workspaces[w] = session.WorkspaceRow{
			WorkspaceID: wsID,
			Title:       fmt.Sprintf("Workspace %02d", w),
			Path:        fmt.Sprintf("/repo/ws-%02d", w),
			SessionIDs:  sids,
		}
	}
	m := Model{
		ThemeID:         "deepseek.light",
		ViewportW:       300,
		ViewportH:       720,
		ConnectionReady: true,
		Snapshot: session.ViewState{
			WorkspaceReady: true,
			SelectedID:     "ws-00-s-00",
			Workspaces:     workspaces,
			Items:          items,
			WorkspaceLayout: session.WorkspaceLayoutState{
				GroupBy:        "workspace",
				HostGeneration: 1,
				Collapsed:      collapsed,
			},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 300, 720)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func TestSidebarUnkeyedProjectionDetectsMiddleItemAndScheduleEdits(t *testing.T) {
	const totalItems = 100
	items := make([]session.Item, totalItems)
	sids := make([]string, totalItems)
	pinned := make([]string, totalItems)
	schedRows := make([]schedstore.Entry, totalItems)
	for i := 0; i < totalItems; i++ {
		id := fmt.Sprintf("sess-%03d", i)
		sids[i] = id
		pinned[i] = id
		items[i] = session.Item{SessionID: id, Title: fmt.Sprintf("Title %03d", i)}
		schedRows[i] = schedstore.Entry{
			ID:        fmt.Sprintf("job-%03d", i),
			SessionID: id,
			Origin:    "desktop",
			Status:    "paused",
			Title:     fmt.Sprintf("Job %03d", i),
		}
	}
	workspaces := make([]session.WorkspaceRow, 40)
	workspaces[0] = session.WorkspaceRow{
		WorkspaceID: "ws-0",
		Title:       "Workspace 0",
		Path:        "/repo/ws-0",
		SessionIDs:  sids,
	}
	for w := 1; w < len(workspaces); w++ {
		workspaces[w] = session.WorkspaceRow{
			WorkspaceID: fmt.Sprintf("ws-%d", w),
			Title:       fmt.Sprintf("Workspace %d", w),
			Path:        fmt.Sprintf("/repo/ws-%d", w),
		}
	}
	schedView := schedstore.ViewState{
		Origin:         "desktop",
		ClientReady:    true,
		CatalogSettled: true,
		Rows:           schedRows,
	}
	m := Model{
		ThemeID:         "deepseek.light",
		ViewportW:       300,
		ViewportH:       3600,
		ConnectionReady: true,
		Schedules:       schedView,
		Snapshot: session.ViewState{
			WorkspaceReady:   true,
			SelectedID:       "sess-000",
			Workspaces:       workspaces,
			Items:            items,
			PinnedSessionIDs: pinned,
			WorkspaceLayout: session.WorkspaceLayoutState{
				GroupBy:        "workspace",
				HostGeneration: 1,
			},
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		m.schedulesBySession = buildActiveScheduleMap(m.Schedules)
		ui.Column(c.Key("host")).Fill().Children(func() {
			workspaceRowsViewPtr(c, &m, m.Snapshot.Items, c.Theme().Text, c.Theme().TextMuted, c.Theme().Border)
		})
	}, 300, 3600)
	tt.Frame()

	if len(m.schedulesBySession) != 0 {
		t.Fatalf("expected 0 active schedules initially, got %d", len(m.schedulesBySession))
	}
	if !tt.HasText("Title 047") {
		t.Fatal("initial group projection missing Title 047")
	}

	// Mutate interior item and interior schedule row in place (>64 elements).
	m.Snapshot.Items[47].Title = "Updated Middle Session"
	m.Snapshot.Items[47].Running = true
	m.Schedules.Rows[47].Status = "active"
	tt.Frame()

	if !tt.HasText("Updated Middle Session") {
		t.Fatal("sidebar unkeyed projection missed interior item mutation")
	}
	if len(m.schedulesBySession["sess-047"]) != 1 {
		t.Fatalf("schedule memo missed interior active status change: %+v", m.schedulesBySession)
	}

	// Mutate interior WorkspaceRow.SessionIDs (>64), Workspaces (>32), and PinnedSessionIDs (>64).
	sigBefore := captureSidebarSnapshotSig(m.Snapshot, false)
	m.Snapshot.Workspaces[0].SessionIDs[47] = "sess-048"
	if sigBefore.matches(m.Snapshot) {
		t.Fatal("sidebar snapshot sig missed interior SessionIDs change past 64 items")
	}
	m.Snapshot.Workspaces[0].SessionIDs[47] = "sess-047"

	sigBefore = captureSidebarSnapshotSig(m.Snapshot, false)
	m.Snapshot.Workspaces[20].Title = "Mutated Workspace 20"
	if sigBefore.matches(m.Snapshot) {
		t.Fatal("sidebar snapshot sig missed interior WorkspaceRow change past 32 workspaces")
	}

	sigBefore = captureSidebarSnapshotSig(m.Snapshot, false)
	m.Snapshot.PinnedSessionIDs[47] = "sess-048"
	if sigBefore.matches(m.Snapshot) {
		t.Fatal("sidebar snapshot sig missed interior PinnedSessionIDs change past 64 IDs")
	}
}
