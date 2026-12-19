package sidebar

import (
	"math"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

const (
	sidebarFNVOffset64 uint64 = 14695981039346656037
	sidebarFNVPrime64  uint64 = 1099511628211
)

func sidebarHashU64(h, v uint64) uint64 {
	for i := 0; i < 8; i++ {
		h ^= uint64(byte(v))
		h *= sidebarFNVPrime64
		v >>= 8
	}
	return h
}

func sidebarHashStr(h uint64, s string) uint64 {
	h = sidebarHashU64(h, uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= sidebarFNVPrime64
	}
	return h
}

func sidebarHashBool(h uint64, b bool) uint64 {
	if b {
		h ^= 1
	}
	return h * sidebarFNVPrime64
}

func sidebarHashThemeAndChrome(h uint64, m *Model) uint64 {
	h = sidebarHashStr(h, m.ThemeID)
	h = sidebarHashBool(h, m.SystemDark)
	h = sidebarHashStr(h, string(i18n.Locale()))
	h = sidebarHashU64(h, theme.Revision())
	h = sidebarHashU64(h, design.Revision())
	h = sidebarHashBool(h, chrome.BackdropActive())
	return h
}

func sidebarBrandMemoVersion(m *Model) uint64 {
	h := sidebarHashThemeAndChrome(sidebarFNVOffset64, m)
	h = sidebarHashStr(h, theme.RenderPreferences().Interface.Family)
	h = sidebarHashBool(h, m.OnToggle != nil)
	h = sidebarHashBool(h, m.OnCreate != nil)
	h = sidebarHashStr(h, m.MenuShortcutLabels["sidebar.toggle"])
	h = sidebarHashStr(h, m.NewSessionShortcut)
	return h
}

func sidebarPanelsMemoVersion(m *Model) uint64 {
	h := sidebarHashThemeAndChrome(sidebarFNVOffset64, m)
	h = sidebarHashStr(h, m.ActivePanel)
	h = sidebarHashBool(h, m.ConnectionReady)
	h = sidebarHashStr(h, m.AssistantName)
	h = sidebarHashBool(h, m.OnOpenMarket != nil)
	h = sidebarHashBool(h, m.OnOpenSchedule != nil)
	h = sidebarHashBool(h, m.OnOpenAssistant != nil)
	h = sidebarHashBool(h, m.OnOpenPlugin != nil)
	h = sidebarHashBool(h, m.OnCreatePlugin != nil)
	h = sidebarHashU64(h, uint64(len(m.PluginEntries)))
	for i := range m.PluginEntries {
		p := &m.PluginEntries[i]
		h = sidebarHashStr(h, p.ID)
		h = sidebarHashStr(h, p.Label)
		h = sidebarHashU64(h, uint64(p.Order))
	}
	return h
}

func sidebarTeammatesMemoVersion(m *Model) uint64 {
	h := sidebarHashThemeAndChrome(sidebarFNVOffset64, m)
	h = sidebarHashBool(h, m.OnOpenTeammate != nil)
	h = sidebarHashU64(h, uint64(len(m.Teammates)))
	for i := range m.Teammates {
		tm := &m.Teammates[i]
		h = sidebarHashStr(h, tm.BotID)
		h = sidebarHashStr(h, tm.SessionID)
		h = sidebarHashStr(h, tm.Name)
		h = sidebarHashU64(h, uint64(tm.NeedsYou))
	}
	return h
}

func sidebarFooterMemoVersion(c *ui.Context, m *Model) uint64 {
	h := sidebarHashThemeAndChrome(sidebarFNVOffset64, m)
	h = sidebarHashBool(h, m.Collapsed)
	a := &m.Account
	h = sidebarHashStr(h, a.Name)
	h = sidebarHashStr(h, a.Detail)
	h = sidebarHashStr(h, a.AvatarURL)
	h = sidebarHashBool(h, a.SignedIn)
	h = sidebarHashBool(h, a.Busy)
	h = sidebarHashBool(h, m.OnOpenSettings != nil)
	h = sidebarHashBool(h, a.OnOpen != nil)
	h = sidebarHashBool(h, a.OnSignOut != nil)
	h = sidebarHashBool(h, a.OnSignIn != nil)
	h = sidebarHashBool(h, a.OnContact != nil)
	h = sidebarHashBool(h, a.OnMenuOpen != nil)
	h = sidebarHashBool(h, accountAvatarBitmap(c, a.AvatarURL) != nil)
	h = sidebarHashStr(h, sidebarUpdatePhase(*m))
	h = sidebarHashStr(h, m.DesktopUpdateDetail)
	h = sidebarHashBool(h, m.OnOpenDesktopUpdate != nil)
	return h
}

func sidebarWorkspaceHeadingMemoVersion(m *Model) uint64 {
	h := sidebarHashThemeAndChrome(sidebarFNVOffset64, m)
	h = sidebarHashBool(h, m.Snapshot.WorkspaceLayout.GroupBy == "flat")
	h = sidebarHashBool(h, m.SearchQuery != nil)
	h = sidebarHashBool(h, m.OnBatchEdit != nil)
	h = sidebarHashBool(h, m.Batch.Enabled)
	h = sidebarHashBool(h, m.Batch.Busy)
	h = sidebarHashBool(h, m.Batch.Confirming)
	h = sidebarHashBool(h, m.OnBrowseWorkspace != nil)
	return h
}

type sidebarTreeBodyMemoState struct {
	rosterKey   session.ProjectionKey
	rosterEpoch uint64
}

func (s *sidebarTreeBodyMemoState) epoch(key session.ProjectionKey) uint64 {
	if s == nil {
		return 0
	}
	if key != s.rosterKey {
		s.rosterKey = key
		s.rosterEpoch++
	}
	return s.rosterEpoch
}

func sidebarHashMapStrStr(h uint64, m map[string]string) uint64 {
	h = sidebarHashU64(h, uint64(len(m)))
	var mix uint64
	for k, v := range m {
		eh := sidebarHashStr(sidebarFNVOffset64, k)
		eh = sidebarHashStr(eh, v)
		mix ^= eh
	}
	return sidebarHashU64(h, mix)
}

func sidebarHashMapStrBool(h uint64, m map[string]bool) uint64 {
	h = sidebarHashU64(h, uint64(len(m)))
	var mix uint64
	for k, v := range m {
		eh := sidebarHashStr(sidebarFNVOffset64, k)
		eh = sidebarHashBool(eh, v)
		mix ^= eh
	}
	return sidebarHashU64(h, mix)
}

func sidebarHashSubagentActivity(h uint64, m map[string]session.SidebarSubagentActivity) uint64 {
	h = sidebarHashU64(h, uint64(len(m)))
	var mix uint64
	for k, v := range m {
		eh := sidebarHashStr(sidebarFNVOffset64, k)
		eh = sidebarHashU64(eh, uint64(v.Count))
		eh = sidebarHashBool(eh, v.Known)
		mix ^= eh
	}
	return sidebarHashU64(h, mix)
}

func sidebarTreeBodyCanMemo(c *ui.Context, m *Model, searchActive bool) bool {
	if searchActive || !m.Snapshot.RosterProjectionKey().Valid() || sidebarVirtualRowHook != nil {
		return false
	}
	if m.Batch.Enabled || m.Batch.Confirming || m.Batch.Busy || len(m.Batch.Results) > 0 {
		return false
	}
	if m.RenameSessionID != "" || m.RenameBusy || m.RenameError != "" {
		return false
	}
	if m.Snapshot.WorkspaceLayout.Reordering {
		return false
	}
	if m.sidebarDrag != nil && (m.sidebarDrag.Workspace != nil || m.sidebarDrag.Session != nil) {
		return false
	}
	if m.sessionHover != nil && (m.sessionHover.dragging ||
		m.sessionHover.candidate != "" || m.sessionHover.shown != "" ||
		m.sessionHover.workspace.candidate != "" || m.sessionHover.workspace.shown != "") {
		return false
	}
	if m.searchState != nil && (m.searchState.Expanded || m.searchState.Reveal != "") {
		return false
	}
	if m.archiveMotion != nil && !m.archiveMotion.GlideUntil.IsZero() && c != nil && c.Now().Before(m.archiveMotion.GlideUntil) {
		return false
	}
	return true
}

func sidebarTreeBodyMemoVersion(c *ui.Context, m *Model, state *sidebarTreeBodyMemoState, filter string, itemsLen, archivedLen int, showArchived bool) uint64 {
	h := sidebarHashThemeAndChrome(sidebarFNVOffset64, m)
	if c != nil {
		h = sidebarHashBool(h, c.Preferences().ReduceMotion)
	}
	h = sidebarHashStr(h, m.ActivePanel)
	h = sidebarHashBool(h, m.Collapsed)
	h = sidebarHashBool(h, m.scrollbarsVisible)
	h = sidebarHashU64(h, uint64(math.Float32bits(m.ViewportW)))
	h = sidebarHashU64(h, uint64(math.Float32bits(m.ViewportH)))

	h = sidebarHashU64(h, state.epoch(m.Snapshot.RosterProjectionKey()))
	h = sidebarHashStr(h, m.Snapshot.SelectedID)
	h = sidebarHashBool(h, m.Snapshot.ClientReady)
	h = sidebarHashBool(h, m.Snapshot.WorkspaceReady)
	h = sidebarHashBool(h, m.Snapshot.ListLoading)
	h = sidebarHashBool(h, m.Snapshot.ListErr != nil)
	if m.Snapshot.ListErr != nil {
		h = sidebarHashStr(h, m.Snapshot.ListErr.SentenceText())
	}

	layout := &m.Snapshot.WorkspaceLayout
	h = sidebarHashU64(h, layout.HostGeneration)
	h = sidebarHashStr(h, layout.GroupBy)
	h = sidebarHashStr(h, layout.OrderBy)
	h = sidebarHashStr(h, layout.ArchivedFilter)
	h = sidebarHashBool(h, layout.Reordering)
	h = sidebarHashStr(h, layout.PreferenceError)
	h = sidebarHashStr(h, layout.Error)
	h = sidebarHashMapStrBool(h, layout.Collapsed)

	h = sidebarHashU64(h, uint64(len(m.Snapshot.Workspaces)))
	h = sidebarHashU64(h, uint64(len(m.Snapshot.Items)))
	h = sidebarHashU64(h, uint64(len(m.Snapshot.ArchivedSessionIDs)))
	h = sidebarHashU64(h, uint64(len(m.Snapshot.PinnedSessionIDs)))
	h = sidebarHashStr(h, filter)
	h = sidebarHashU64(h, uint64(itemsLen))
	h = sidebarHashU64(h, uint64(archivedLen))
	h = sidebarHashBool(h, showArchived)
	h = sidebarHashBool(h, m.HideArchivedList)
	h = sidebarHashBool(h, m.archiveExpanded != nil && *m.archiveExpanded)

	if m.workspaceWatermarks != nil {
		h = sidebarHashU64(h, m.workspaceWatermarks.HostGeneration)
		h = sidebarHashU64(h, m.workspaceWatermarks.Version)
		h = sidebarHashU64(h, uint64(len(m.workspaceWatermarks.Marks)))
	} else {
		h = sidebarHashU64(h, 0)
	}

	h = sidebarHashMapStrStr(h, m.PendingStatuses)
	h = sidebarHashSubagentActivity(h, m.Snapshot.SidebarSubagentActivity)

	h = sidebarHashU64(h, m.Schedules.ConnectionEpoch)
	h = sidebarHashU64(h, m.Schedules.CatalogRevision)
	h = sidebarHashBool(h, m.Schedules.CatalogReady)
	h = sidebarHashBool(h, m.Schedules.CatalogSettled)
	h = sidebarHashU64(h, uint64(len(m.Schedules.Rows)))
	for i := range m.Schedules.Rows {
		r := &m.Schedules.Rows[i]
		h = sidebarHashStr(h, r.ID)
		h = sidebarHashStr(h, r.SessionID)
		h = sidebarHashStr(h, r.Status)
		h = sidebarHashStr(h, r.ScheduledAt)
	}

	h = sidebarHashStr(h, m.HostNote)
	h = sidebarHashBool(h, m.ConnectionReady)
	h = sidebarHashBool(h, m.ConnectionConnecting)
	h = sidebarHashU64(h, m.ConnectionEpoch)
	h = sidebarHashStr(h, m.ConnectionError)
	h = sidebarHashStr(h, m.WorkspaceLabel)

	h = sidebarHashBool(h, m.OnSelect != nil)
	h = sidebarHashBool(h, m.OnRefresh != nil)
	h = sidebarHashBool(h, m.OnRetryWorkspacePreferences != nil)
	h = sidebarHashBool(h, canSetArchiveFilter(*m))
	h = sidebarHashBool(h, m.OnToggleWorkspaceGroup != nil)
	h = sidebarHashBool(h, m.OnDropWorkspaceBefore != nil)
	h = sidebarHashBool(h, m.OnMoveWorkspaceSessionBefore != nil)
	h = sidebarHashBool(h, m.OnMoveLocalSessionBefore != nil)
	h = sidebarHashBool(h, m.OnCreateWorkspaceSession != nil)
	h = sidebarHashBool(h, m.OnArchive != nil)
	h = sidebarHashBool(h, m.OnUnarchive != nil)
	h = sidebarHashBool(h, m.OnDelete != nil)
	h = sidebarHashBool(h, m.OnPin != nil)
	h = sidebarHashBool(h, m.OnUnpin != nil)
	h = sidebarHashBool(h, m.OnBeginRename != nil)
	h = sidebarHashBool(h, m.OnFork != nil)
	h = sidebarHashBool(h, m.OpenInSessionTab != nil)
	return h
}
