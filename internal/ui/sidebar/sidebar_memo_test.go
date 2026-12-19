package sidebar

import (
	"bytes"
	"image"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/state"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestSidebarBrandMemoVersionInvalidatesOnAllInputs(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	baseModel := func() Model {
		return Model{
			ThemeID:            theme.DefaultID,
			SystemDark:         false,
			OnToggle:           func() {},
			OnCreate:           func() {},
			MenuShortcutLabels: map[string]string{"sidebar.toggle": "Ctrl+B"},
			NewSessionShortcut: "Ctrl+N",
		}
	}
	m := baseModel()
	base := sidebarBrandMemoVersion(&m)
	if again := sidebarBrandMemoVersion(&m); again != base {
		t.Fatalf("brand memo version not deterministic: %d != %d", again, base)
	}

	cases := []struct {
		name   string
		mutate func(*Model)
	}{
		{"ThemeID", func(m *Model) { m.ThemeID = "claude-dark" }},
		{"SystemDark", func(m *Model) { m.SystemDark = true }},
		{"OnToggle", func(m *Model) { m.OnToggle = nil }},
		{"OnCreate", func(m *Model) { m.OnCreate = nil }},
		{"ToggleShortcut", func(m *Model) { m.MenuShortcutLabels = map[string]string{"sidebar.toggle": "Ctrl+\\"} }},
		{"NewSessionShortcut", func(m *Model) { m.NewSessionShortcut = "Ctrl+Shift+N" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := baseModel()
			tc.mutate(&next)
			if got := sidebarBrandMemoVersion(&next); got == base {
				t.Fatalf("sidebarBrandMemoVersion did not invalidate on %s", tc.name)
			}
		})
	}

	i18n.SetLocale(i18n.LocaleZH)
	if got := sidebarBrandMemoVersion(&m); got == base {
		t.Fatal("sidebarBrandMemoVersion did not invalidate on locale change")
	}
}

func TestSidebarPanelsMemoVersionInvalidatesOnAllInputs(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	baseModel := func() Model {
		return Model{
			ThemeID:         theme.DefaultID,
			ActivePanel:     "chat",
			ConnectionReady: true,
			AssistantName:   "Whale",
			OnOpenMarket:    func() {},
			OnOpenSchedule:  func() {},
			OnOpenAssistant: func() {},
			OnOpenPlugin:    func(string) {},
			OnCreatePlugin:  func() {},
			PluginEntries: []PluginEntry{
				{ID: "p1", Label: "Plugin One", Order: 1},
			},
		}
	}
	m := baseModel()
	base := sidebarPanelsMemoVersion(&m)

	cases := []struct {
		name   string
		mutate func(*Model)
	}{
		{"ThemeID", func(m *Model) { m.ThemeID = "claude-dark" }},
		{"SystemDark", func(m *Model) { m.SystemDark = true }},
		{"ActivePanel", func(m *Model) { m.ActivePanel = "schedule" }},
		{"ConnectionReady", func(m *Model) { m.ConnectionReady = false }},
		{"AssistantName", func(m *Model) { m.AssistantName = "Other" }},
		{"OnOpenMarket", func(m *Model) { m.OnOpenMarket = nil }},
		{"OnOpenSchedule", func(m *Model) { m.OnOpenSchedule = nil }},
		{"OnOpenAssistant", func(m *Model) { m.OnOpenAssistant = nil }},
		{"OnOpenPlugin", func(m *Model) { m.OnOpenPlugin = nil }},
		{"OnCreatePlugin", func(m *Model) { m.OnCreatePlugin = nil }},
		{"PluginAdded", func(m *Model) {
			m.PluginEntries = append(m.PluginEntries, PluginEntry{ID: "p2", Label: "Two", Order: 2})
		}},
		{"PluginID", func(m *Model) { m.PluginEntries[0].ID = "p1-renamed" }},
		{"PluginLabel", func(m *Model) { m.PluginEntries[0].Label = "Renamed" }},
		{"PluginOrder", func(m *Model) { m.PluginEntries[0].Order = 9 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := baseModel()
			tc.mutate(&next)
			if got := sidebarPanelsMemoVersion(&next); got == base {
				t.Fatalf("sidebarPanelsMemoVersion did not invalidate on %s", tc.name)
			}
		})
	}
}

func TestSidebarFooterMemoVersionInvalidatesOnAllInputs(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	baseModel := func() Model {
		return Model{
			ThemeID: theme.DefaultID,
			Account: Account{
				Name:       "Alice",
				Detail:     "alice@example.com",
				SignedIn:   true,
				OnOpen:     func() {},
				OnSignOut:  func() {},
				OnSignIn:   func() {},
				OnContact:  func() {},
				OnMenuOpen: func() {},
			},
			OnOpenSettings:      func() {},
			DesktopUpdatePhase:  "ready",
			DesktopUpdateDetail: "1.2.3",
			OnOpenDesktopUpdate: func() {},
		}
	}

	var base uint64
	runWithContext := func(m *Model) uint64 {
		var ver uint64
		tt := ui.NewTester(func(c *ui.Context) {
			ver = sidebarFooterMemoVersion(c, m)
		}, 280, 200)
		tt.Frame()
		return ver
	}
	m := baseModel()
	base = runWithContext(&m)

	cases := []struct {
		name   string
		mutate func(*Model)
	}{
		{"Collapsed", func(m *Model) { m.Collapsed = true }},
		{"AccountName", func(m *Model) { m.Account.Name = "Bob" }},
		{"AccountDetail", func(m *Model) { m.Account.Detail = "bob@example.com" }},
		{"AccountSignedIn", func(m *Model) { m.Account.SignedIn = false }},
		{"AccountBusy", func(m *Model) { m.Account.Busy = true }},
		{"OnOpenSettings", func(m *Model) { m.OnOpenSettings = nil }},
		{"AccountOnOpen", func(m *Model) { m.Account.OnOpen = nil }},
		{"AccountOnSignOut", func(m *Model) { m.Account.OnSignOut = nil }},
		{"AccountOnSignIn", func(m *Model) { m.Account.OnSignIn = nil }},
		{"AccountOnContact", func(m *Model) { m.Account.OnContact = nil }},
		{"AccountOnMenuOpen", func(m *Model) { m.Account.OnMenuOpen = nil }},
		{"DesktopUpdatePhase", func(m *Model) { m.DesktopUpdatePhase = "downloading" }},
		{"DesktopUpdateInstalling", func(m *Model) { m.DesktopUpdateInstalling = true }},
		{"DesktopUpdateDetail", func(m *Model) { m.DesktopUpdateDetail = "2.0.0" }},
		{"OnOpenDesktopUpdate", func(m *Model) { m.OnOpenDesktopUpdate = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := baseModel()
			tc.mutate(&next)
			if got := runWithContext(&next); got == base {
				t.Fatalf("sidebarFooterMemoVersion did not invalidate on %s", tc.name)
			}
		})
	}
}

func TestSidebarWorkspaceHeadingMemoVersionInvalidatesOnAllInputs(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	query := ""
	baseModel := func() Model {
		m := Model{
			ThemeID:           theme.DefaultID,
			SearchQuery:       &query,
			OnBatchEdit:       func(string, []session.SessionBatchTarget) {},
			OnBrowseWorkspace: func() {},
		}
		m.Snapshot.WorkspaceLayout.GroupBy = "workspace"
		return m
	}
	m := baseModel()
	base := sidebarWorkspaceHeadingMemoVersion(&m)

	cases := []struct {
		name   string
		mutate func(*Model)
	}{
		{"GroupByFlat", func(m *Model) { m.Snapshot.WorkspaceLayout.GroupBy = "flat" }},
		{"SearchQueryNil", func(m *Model) { m.SearchQuery = nil }},
		{"OnBatchEditNil", func(m *Model) { m.OnBatchEdit = nil }},
		{"BatchEnabled", func(m *Model) { m.Batch.Enabled = true }},
		{"BatchBusy", func(m *Model) { m.Batch.Busy = true }},
		{"BatchConfirming", func(m *Model) { m.Batch.Confirming = true }},
		{"OnBrowseWorkspaceNil", func(m *Model) { m.OnBrowseWorkspace = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := baseModel()
			tc.mutate(&next)
			if got := sidebarWorkspaceHeadingMemoVersion(&next); got == base {
				t.Fatalf("sidebarWorkspaceHeadingMemoVersion did not invalidate on %s", tc.name)
			}
		})
	}
}

func TestSidebarViewPtrMemoParityWithMemoOff(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	render := func(memoOff bool) ([]string, *image.RGBA, int) {
		if memoOff {
			t.Setenv("MYGO_MEMO", "off")
		} else {
			t.Setenv("MYGO_MEMO", "")
		}
		created := 0
		search := ""
		m := Model{
			ThemeID:            theme.DefaultID,
			ActivePanel:        "chat",
			ConnectionReady:    true,
			AssistantName:      "Whale",
			SearchQuery:        &search,
			NewSessionShortcut: "Ctrl+N",
			OnToggle:           func() {},
			OnCreate:           func() { created++ },
			OnOpenMarket:       func() {},
			OnOpenSchedule:     func() {},
			OnOpenAssistant:    func() {},
			OnOpenSettings:     func() {},
			Account:            Account{Name: "Tester", SignedIn: true, OnOpen: func() {}},
			Snapshot: session.ViewState{
				ClientReady:    true,
				WorkspaceReady: true,
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ViewPtr(c, &m)
		}, 280, 640)
		tt.Frame()
		tt.Frame()
		texts := append([]string(nil), tt.Texts()...)
		img := tt.Image()
		if err := tt.Click(i18n.T(i18n.KeySidebarNewSessionFallback)); err != nil {
			t.Fatalf("click new session (memoOff=%v): %v", memoOff, err)
		}
		return texts, img, created
	}

	memoTexts, memoImg, memoCreated := render(false)
	offTexts, offImg, offCreated := render(true)

	if !reflect.DeepEqual(memoTexts, offTexts) {
		t.Fatalf("sidebar texts differ between Memo and MYGO_MEMO=off:\nmemo=%v\noff =%v", memoTexts, offTexts)
	}
	if memoImg.Bounds() != offImg.Bounds() || !bytes.Equal(memoImg.Pix, offImg.Pix) {
		t.Fatal("sidebar rendered pixels differ between Memo and MYGO_MEMO=off")
	}
	if memoCreated != 1 || offCreated != 1 {
		t.Fatalf("new-session click callback mismatch: memo=%d off=%d", memoCreated, offCreated)
	}
}

func TestSidebarTreeBodyMemoVersionInvalidatesOnAllInputs(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	storeA := session.New()
	snapA := storeA.Snapshot()
	storeB := session.New()
	storeB.SetWorkspaceCwd("/other-workspace")
	snapB := storeB.Snapshot()

	baseModel := func() (Model, string, int, int, bool) {
		expanded := false
		snap := snapA
		snap.SelectedID = "s1"
		snap.ClientReady = true
		snap.WorkspaceReady = true
		snap.WorkspaceLayout.HostGeneration = 1
		snap.WorkspaceLayout.GroupBy = "workspace"
		snap.WorkspaceLayout.OrderBy = "manual"
		snap.WorkspaceLayout.ArchivedFilter = "default"
		snap.WorkspaceLayout.Collapsed = map[string]bool{"w1": false}
		snap.Workspaces = []session.WorkspaceRow{{WorkspaceID: "w1", Title: "WS"}}
		snap.Items = []session.Item{{SessionID: "s1", Title: "One"}}
		snap.ArchivedSessionIDs = []string{"a1"}
		snap.PinnedSessionIDs = []string{"s1"}
		snap.SidebarSubagentActivity = map[string]session.SidebarSubagentActivity{"s1": {Count: 1, Known: true}}
		m := Model{
			ThemeID:           theme.DefaultID,
			ActivePanel:       "chat",
			scrollbarsVisible: false,
			ViewportW:         1280,
			ViewportH:         800,
			Snapshot:          snap,
			HideArchivedList:  false,
			archiveExpanded:   &expanded,
			workspaceWatermarks: &workspaceWatermarkState{
				HostGeneration: 1,
				Version:        1,
				Marks:          map[string]int{"w1": 5},
			},
			PendingStatuses: map[string]string{"s1": "running"},
			Schedules: schedstore.ViewState{
				ConnectionEpoch: 1,
				CatalogRevision: 1,
				CatalogReady:    true,
				CatalogSettled:  true,
				Rows: []schedstore.Entry{
					{ID: "job-1", SessionID: "s1", Status: "active", ScheduledAt: "2026-01-01T00:00:00Z"},
				},
			},
			HostNote:                     "ready",
			ConnectionReady:              true,
			ConnectionEpoch:              1,
			WorkspaceLabel:               "/ws",
			OnSelect:                     func(string) {},
			OnRefresh:                    func() {},
			OnRetryWorkspacePreferences:  func() {},
			OnArchivedFilter:             func(string) {},
			OnToggleWorkspaceGroup:       func(string) {},
			OnDropWorkspaceBefore:        func(uint64, string, string) {},
			OnMoveWorkspaceSessionBefore: func(string, string, string) {},
			OnMoveLocalSessionBefore:     func(uint64, string, string, string) {},
			OnCreateWorkspaceSession:     func(uint64, string) {},
			OnArchive:                    func(string) {},
			OnUnarchive:                  func(string) {},
			OnDelete:                     func(string) {},
			OnPin:                        func(string) {},
			OnUnpin:                      func(string) {},
			OnBeginRename:                func(string, string) {},
			OnFork:                       func(string) {},
			OpenInSessionTab:             func(string) func() { return nil },
		}
		return m, "default", 1, 1, true
	}

	m, filter, itemsLen, archivedLen, showArchived := baseModel()
	memoState := &sidebarTreeBodyMemoState{}
	base := sidebarTreeBodyMemoVersion(nil, &m, memoState, filter, itemsLen, archivedLen, showArchived)
	if again := sidebarTreeBodyMemoVersion(nil, &m, memoState, filter, itemsLen, archivedLen, showArchived); again != base {
		t.Fatalf("tree body memo version not deterministic: %d != %d", again, base)
	}

	cases := []struct {
		name   string
		mutate func(*Model, *string, *int, *int, *bool)
	}{
		{"ThemeID", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ThemeID = "claude-dark" }},
		{"SystemDark", func(m *Model, _ *string, _, _ *int, _ *bool) { m.SystemDark = true }},
		{"ActivePanel", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ActivePanel = "schedule" }},
		{"Collapsed", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Collapsed = true }},
		{"ScrollbarsVisible", func(m *Model, _ *string, _, _ *int, _ *bool) { m.scrollbarsVisible = true }},
		{"ViewportW", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ViewportW = 1440 }},
		{"ViewportH", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ViewportH = 900 }},
		{"RosterProjectionKey", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot = snapB }},
		{"SelectedID", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.SelectedID = "s2" }},
		{"ClientReady", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.ClientReady = false }},
		{"WorkspaceReady", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceReady = false }},
		{"ListLoading", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.ListLoading = true }},
		{"ListErr", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.ListErr = &state.Fault{Text: "failed"} }},
		{"HostGeneration", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceLayout.HostGeneration = 2 }},
		{"GroupBy", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceLayout.GroupBy = "flat" }},
		{"OrderBy", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceLayout.OrderBy = "updated" }},
		{"ArchivedFilter", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceLayout.ArchivedFilter = "show" }},
		{"Reordering", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceLayout.Reordering = true }},
		{"PreferenceError", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceLayout.PreferenceError = "pref err" }},
		{"LayoutError", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.WorkspaceLayout.Error = "layout err" }},
		{"LayoutCollapsed", func(m *Model, _ *string, _, _ *int, _ *bool) {
			m.Snapshot.WorkspaceLayout.Collapsed = map[string]bool{"w1": true}
		}},
		{"WorkspacesLen", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.Workspaces = nil }},
		{"ItemsLenSnapshot", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.Items = nil }},
		{"ArchivedSessionIDs", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.ArchivedSessionIDs = nil }},
		{"PinnedSessionIDs", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Snapshot.PinnedSessionIDs = nil }},
		{"FilterArg", func(_ *Model, f *string, _, _ *int, _ *bool) { *f = "only" }},
		{"VisibleItemsLen", func(_ *Model, _ *string, il, _ *int, _ *bool) { *il = 2 }},
		{"ArchivedItemsLen", func(_ *Model, _ *string, _, al *int, _ *bool) { *al = 2 }},
		{"ShowArchived", func(_ *Model, _ *string, _, _ *int, sa *bool) { *sa = false }},
		{"HideArchivedList", func(m *Model, _ *string, _, _ *int, _ *bool) { m.HideArchivedList = true }},
		{"ArchiveExpanded", func(m *Model, _ *string, _, _ *int, _ *bool) { *m.archiveExpanded = true }},
		{"WatermarkVersion", func(m *Model, _ *string, _, _ *int, _ *bool) { m.workspaceWatermarks.Version = 2 }},
		{"PendingStatuses", func(m *Model, _ *string, _, _ *int, _ *bool) { m.PendingStatuses = map[string]string{"s1": "waiting"} }},
		{"SubagentActivity", func(m *Model, _ *string, _, _ *int, _ *bool) {
			m.Snapshot.SidebarSubagentActivity = map[string]session.SidebarSubagentActivity{"s1": {Count: 2, Known: true}}
		}},
		{"SchedulesRevision", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Schedules.CatalogRevision = 2 }},
		{"SchedulesRowStatus", func(m *Model, _ *string, _, _ *int, _ *bool) { m.Schedules.Rows[0].Status = "paused" }},
		{"HostNote", func(m *Model, _ *string, _, _ *int, _ *bool) { m.HostNote = "offline" }},
		{"ConnectionReady", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ConnectionReady = false }},
		{"ConnectionConnecting", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ConnectionConnecting = true }},
		{"ConnectionEpoch", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ConnectionEpoch = 2 }},
		{"ConnectionError", func(m *Model, _ *string, _, _ *int, _ *bool) { m.ConnectionError = "lost" }},
		{"WorkspaceLabel", func(m *Model, _ *string, _, _ *int, _ *bool) { m.WorkspaceLabel = "/ws2" }},
		{"OnSelect", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnSelect = nil }},
		{"OnRefresh", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnRefresh = nil }},
		{"OnRetryWorkspacePreferences", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnRetryWorkspacePreferences = nil }},
		{"OnArchivedFilter", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnArchivedFilter = nil }},
		{"OnToggleWorkspaceGroup", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnToggleWorkspaceGroup = nil }},
		{"OnDropWorkspaceBefore", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnDropWorkspaceBefore = nil }},
		{"OnMoveWorkspaceSessionBefore", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnMoveWorkspaceSessionBefore = nil }},
		{"OnMoveLocalSessionBefore", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnMoveLocalSessionBefore = nil }},
		{"OnCreateWorkspaceSession", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnCreateWorkspaceSession = nil }},
		{"OnArchive", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnArchive = nil }},
		{"OnUnarchive", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnUnarchive = nil }},
		{"OnDelete", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnDelete = nil }},
		{"OnPin", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnPin = nil }},
		{"OnUnpin", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnUnpin = nil }},
		{"OnBeginRename", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnBeginRename = nil }},
		{"OnFork", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OnFork = nil }},
		{"OpenInSessionTab", func(m *Model, _ *string, _, _ *int, _ *bool) { m.OpenInSessionTab = nil }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next, f, il, al, sa := baseModel()
			tc.mutate(&next, &f, &il, &al, &sa)
			st := &sidebarTreeBodyMemoState{rosterKey: snapA.RosterProjectionKey(), rosterEpoch: 1}
			if got := sidebarTreeBodyMemoVersion(nil, &next, st, f, il, al, sa); got == base {
				t.Fatalf("sidebarTreeBodyMemoVersion did not invalidate on %s", tc.name)
			}
		})
	}

	i18n.SetLocale(i18n.LocaleZH)
	if got := sidebarTreeBodyMemoVersion(nil, &m, memoState, filter, itemsLen, archivedLen, showArchived); got == base {
		t.Fatal("sidebarTreeBodyMemoVersion did not invalidate on locale change")
	}

	// Verify bypass conditions on interactive/animation states.
	t.Run("CanMemoBypassConditions", func(t *testing.T) {
		steady, _, _, _, _ := baseModel()
		if !sidebarTreeBodyCanMemo(nil, &steady, false) {
			t.Fatal("expected steady model to allow memo")
		}
		if sidebarTreeBodyCanMemo(nil, &steady, true) {
			t.Fatal("searchActive must bypass memo")
		}
		invalidKey := steady
		invalidKey.Snapshot = steady.Snapshot.WithoutProjectionKeys()
		if sidebarTreeBodyCanMemo(nil, &invalidKey, false) {
			t.Fatal("invalid RosterProjectionKey must bypass memo")
		}
		batch := steady
		batch.Batch.Enabled = true
		if sidebarTreeBodyCanMemo(nil, &batch, false) {
			t.Fatal("batch mode must bypass memo")
		}
		renaming := steady
		renaming.RenameSessionID = "s1"
		if sidebarTreeBodyCanMemo(nil, &renaming, false) {
			t.Fatal("rename mode must bypass memo")
		}
		dragging := steady
		dragging.sidebarDrag = &sidebarDragState{Session: &sessionDropMarker{}}
		if sidebarTreeBodyCanMemo(nil, &dragging, false) {
			t.Fatal("drag marker must bypass memo")
		}
		hovering := steady
		hovering.sessionHover = &sessionHoverState{candidate: "s1"}
		if sidebarTreeBodyCanMemo(nil, &hovering, false) {
			t.Fatal("hover candidate must bypass memo")
		}
		var glideCanMemo bool
		tt := ui.NewTester(func(c *ui.Context) {
			gliding := steady
			gliding.archiveMotion = &workspaceListMotionState{GlideUntil: c.Now().Add(time.Second)}
			glideCanMemo = sidebarTreeBodyCanMemo(c, &gliding, false)
		}, 280, 200)
		tt.Frame()
		if glideCanMemo {
			t.Fatal("active archive motion glide window must bypass memo")
		}
	})
}
