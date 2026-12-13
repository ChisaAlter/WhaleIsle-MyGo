package sidebar

import (
	"bytes"
	"image"
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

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
