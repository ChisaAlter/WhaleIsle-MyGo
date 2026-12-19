package sidebar

import (
	"github.com/egoist/mygo/ui"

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
	h = sidebarHashBool(h, m.OnCreateTeammate != nil)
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
