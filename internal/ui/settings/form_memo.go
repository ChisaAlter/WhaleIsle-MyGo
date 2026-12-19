package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/store/settings"
	usagestore "whaleisle/internal/store/usage"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func bodySettingsAccessMemo(k *memoKey, a *BodySettingsAccess) {
	if a == nil {
		k.b(false)
		return
	}
	s := a.Snapshot
	k.b(true, a.OnChange != nil, a.OnPatch != nil,
		s.ClientReady, s.HasDocument, s.Described, s.Loading, s.Saving, s.Writable, s.Dirty).
		u(a.Owner).s(s.Err, s.LastAction, s.SelectedNS).
		u(uint64(len(s.Namespaces))).u(uint64(len(s.PreferencePending))).u(uint64(len(s.PreferenceErrors)))
	for _, ns := range s.Namespaces {
		k.s(ns.NS, string(ns.Value)).f(ns.Revision).u(uint64(len(ns.Fields)))
	}
	var pendingXor uint64
	for fieldKey, pending := range s.PreferencePending {
		if pending {
			pendingXor ^= newMemoKey(1).s(fieldKey).sum()
		}
	}
	k.u(pendingXor)
	var errXor uint64
	for fieldKey, errText := range s.PreferenceErrors {
		errXor ^= newMemoKey(2).s(fieldKey, errText, s.PreferenceErrorDetails[fieldKey]).sum()
	}
	k.u(errXor)
	k.b(s.PermissionDefaults.Loaded).s(s.PermissionDefaults.DefaultPreset, s.PermissionDefaults.Err).u(uint64(len(s.PermissionDefaults.Options)))
	for _, opt := range s.PermissionDefaults.Options {
		k.s(opt.Value, opt.Name, opt.Description)
	}
}

func projectPreferenceMemo(k *memoKey, a *ProjectPreferenceAccess) {
	if a == nil {
		k.b(false)
		return
	}
	k.b(true, a.OnSet != nil, a.State.Enabled, a.State.Busy, a.State.RestartCancelled).s(a.State.Error)
}

func boolPtrMemo(k *memoKey, p *bool) {
	if p == nil {
		k.b(false)
		return
	}
	k.b(true, *p)
}

func strPtrMemo(k *memoKey, p *string) {
	if p == nil {
		k.b(false)
		return
	}
	k.b(true).s(*p)
}

func dataLocationMemo(k *memoKey, d *DataLocationAccess) {
	if d == nil {
		k.b(false)
		return
	}
	k.b(true, d.RecordBroken, d.ReadOnly, d.ImportAvailable, d.ImportChecking,
		d.OnChange != nil, d.OnOpen != nil, d.OnReset != nil, d.OnImport != nil, d.OnImportPrevious != nil,
		d.OnReviewPlugins != nil, d.OnDismissPluginHandoff != nil).
		s(d.Current, d.Default, d.Recorded, d.ReadOnlyReason, d.Err, d.LastAction, d.PreviousPath, d.PendingPluginNotice)
}

func wallpaperPrefsMemo(k *memoKey, p renderpolicy.WallpaperPreferences) {
	k.s(p.Original, p.Effect, p.Preset, p.Variant, p.CursorEffect, p.CursorPreset).
		f(p.Glass).f(p.Terminal).f(p.Blur).f(p.Pixelate).f(p.Speed).f(p.CursorSpeed).f(p.CursorSize).
		u(uint64(p.Count)).
		b(p.Transparent, p.HideSidebarMask, p.SkinWallpaperEnabled, p.MetallicButtons, p.EffectExplicit, p.CursorEnabled)
	for i := range p.Colors {
		k.s(p.Colors[i])
	}
	for i := range p.CursorColors {
		k.s(p.CursorColors[i])
	}
}

func themeFontPrefMemo(k *memoKey, f theme.FontPreference) {
	k.s(f.Family).f(float64(f.Size))
}

func themeSeedMemo(k *memoKey, s theme.Seed) {
	k.s(s.Background, s.Foreground, s.Accent).u(uint64(len(s.Overrides)))
	if s.Contrast != nil {
		k.b(true).f(*s.Contrast)
	} else {
		k.b(false)
	}
	var ovXor uint64
	for key, val := range s.Overrides {
		ovXor ^= newMemoKey(7).s(key, val).sum()
	}
	k.u(ovXor)
}

func themePrefsMemo(k *memoKey, p theme.Preferences) {
	k.s(p.Light, p.Dark).u(uint64(len(p.Custom)))
	themeFontPrefMemo(k, p.Interface)
	themeFontPrefMemo(k, p.Chat)
	themeFontPrefMemo(k, p.Code)
	themeFontPrefMemo(k, p.Composer)
	themeFontPrefMemo(k, p.Terminal)
	for _, f := range p.Custom {
		k.s(f.ID, f.Name, f.Skin, f.Wallpaper)
		themeSeedMemo(k, f.Light)
		themeSeedMemo(k, f.Dark)
	}
}

func themeEditorMemo(k *memoKey, e *theme.Editor) {
	if e == nil {
		k.b(false)
		return
	}
	k.b(true, e.OnSave != nil, e.OnImport != nil).s(e.Status, e.StatusDetail, e.Selected)
	themePrefsMemo(k, e.Draft)
	themePrefsMemo(k, e.Saved)
}

func colorMemo(k *memoKey, col ui.Color) {
	k.u(uint64(col.R)).u(uint64(col.G)).u(uint64(col.B)).u(uint64(col.A))
}

// formPaneMemoKey returns a complete content-addressed memo version for
// settings sections whose full view state is enumerable. Sections backed by
// arbitrary callbacks, live meters, or async background state return ok=false.
func formPaneMemoKey(c *ui.Context, m Model, snap settings.ViewState, active SectionID, query string) (uint64, bool) {
	trimmedQuery := strings.TrimSpace(query)
	if trimmedQuery != "" {
		t := tk(c)
		k := newMemoKey(searchIndexMemoKey(m, snap)).
			u(design.Revision()).u(theme.Revision()).
			s(trimmedQuery, i18n.Locale(), m.ThemeID).
			b(t.Glass, t.IsDark(), chrome.BackdropActive(), c.Theme().Dark, m.SystemDark).
			u(uint64(*settingsPaneWidthHintState(c) * 10))
		colorMemo(k, t.Foreground)
		colorMemo(k, t.MutedForeground)
		colorMemo(k, t.Accent)
		return k.sum(), true
	}
	if m.SectionContent != nil && m.ActiveSection != "" {
		return 0, false
	}
	jump := settingsSearchJumpState(c)
	if jump.Pending || jump.FilterQuery != "" || c.Now().Before(jump.HighlightUntil) {
		return 0, false
	}
	t := tk(c)
	notices := preferenceErrorNotices(c)
	k := newMemoKey(m.rev()).u(design.Revision()).u(theme.Revision()).
		s(string(active), i18n.Locale(), query, jump.FilterQuery, jump.Target, string(jump.Section), string(jump.Active), m.ThemeID).
		b(t.Glass, t.IsDark(), chrome.BackdropActive(), c.Theme().Dark, m.SystemDark, notices.closed).
		u(uint64(len(jump.Revealed))).u(uint64(len(notices.rows))).
		u(uint64(*settingsPaneWidthHintState(c) * 10))

	switch {
	case active == SectionGeneral && !m.CredentialsActive && m.Desktop != nil && !m.AccountActive:
		d := m.Desktop
		if d.Shortcuts != nil && (d.Shortcuts.ReferenceOpen || d.Shortcuts.Recording != "" || d.Shortcuts.ResetPending) {
			return 0, false
		}
		if m.FilterPtr != nil && *m.FilterPtr != "" {
			return 0, false
		}
		bodySettingsAccessMemo(k, d.Host)
		k.b(d.Shortcuts != nil, d.UpdateBusy,
			d.OnSave != nil, d.OnSetLocale != nil, d.OnSetCloseToTray != nil, d.OnSetAutoStartDesktop != nil,
			d.OnSetRestartPreference != nil, d.OnDetectElectron != nil, d.OnCheckUpdates != nil,
			d.OnBrowseWorkspace != nil, d.OnOpenComponents != nil, d.OnOpenImport != nil,
			d.OnOpenHostDiagnostics != nil, d.OnOpenUpdatePreferences != nil).
			s(d.Version, d.LastAction, d.Err, d.PreferenceSaveErr).
			b(d.PreferencesPending, d.OnRetryPreferences != nil)
		boolPtrMemo(k, d.AutoStartDesktop)
		boolPtrMemo(k, d.ApprovalNotifications)
		k.b(d.OnSetApprovalNotifications != nil)
		boolPtrMemo(k, d.Fields.CloseToTray)
		boolPtrMemo(k, d.Fields.HarnessAutoRestart)
		boolPtrMemo(k, d.Fields.OpenAtLogin)
		strPtrMemo(k, d.Fields.Locale)
		strPtrMemo(k, d.Fields.Workspace)
		strPtrMemo(k, d.Fields.Port)
		strPtrMemo(k, d.Fields.Theme)
		strPtrMemo(k, d.Fields.WallpaperPath)
		strPtrMemo(k, d.Fields.HarnessRestartMaxAttempts)
		strPtrMemo(k, d.Fields.HarnessRestartBaseDelayMs)
		if d.RestartPolicy != nil {
			k.b(true, d.RestartPolicy.AutoRestart).u(uint64(d.RestartPolicy.MaxAttempts)).u(uint64(d.RestartPolicy.BaseDelayMs))
		} else {
			k.b(false)
		}
		dataLocationMemo(k, d.DataLocation)
		themeEditorMemo(k, d.Preferences)
		localeFailure := ui.Local(c.Root(), "desktop-locale-failure", func() settingsRefusal { return settingsRefusal{} })
		accountSignIn := m.Account != nil && !usagestore.AccountStatusSignedIn(m.Account.Status) && (m.OnSignIn != nil || m.OnSelectAccount != nil)
		k.b(accountSignIn, m.OnSignIn != nil, m.OnSelectAccount != nil, m.OnSelectDesktop != nil,
			m.OnSelectNamespace != nil, m.Credentials != nil && m.OnSelectCredentials != nil,
			m.About == nil && hasDesktopDiagnostics(d), m.Store != nil, m.FilterPtr != nil, localeFailure.failed()).
			s(snap.SelectedNS, localeFailure.sentence, localeFailure.detail).u(uint64(len(snap.Namespaces)))
		for _, ns := range snap.Namespaces {
			k.s(ns.NS)
		}
		return k.sum(), true

	case active == SectionAppearance && m.Appearance != nil:
		a := m.Appearance
		if a.Preferences != nil && a.Preferences.Selected != "" {
			return 0, false
		}
		if a.Background != nil {
			g := a.Background
			pending := g.Pending != nil && g.Pending()
			if g.galleryOpen || g.sourcesOpen || g.sourceEditOpen || g.cropOpen || g.Busy || g.filterKey != "" || g.Status != "" || g.previewPending || g.failure != "" {
				return 0, false
			}
			prefs := g.currentPreferences()
			wallpaperPrefsMemo(k, prefs)
			wallpaperPrefsMemo(k, g.Prefs)
			k.b(true, g.LowPowerGPU, g.Save != nil, g.Apply != nil, g.Run != nil, pending).
				s(g.explicitWallpaper(), g.hostFailure).u(uint64(len(g.Items))).u(uint64(len(g.Thumbs)))
		} else {
			k.b(false)
		}
		bodySettingsAccessMemo(k, a.Host)
		k.b(renderpolicy.Minimal(), a.LowPowerGPU, a.OnBrowseWallpaper != nil, a.OnSetTheme != nil, a.OnSave != nil).
			s(a.LastAction, a.Err).u(uint64(len(a.WallpaperChoices)))
		for _, choice := range a.WallpaperChoices {
			k.s(choice)
		}
		strPtrMemo(k, a.Theme)
		strPtrMemo(k, a.WallpaperPath)
		if a.Minimal != nil {
			k.b(true, a.Minimal.OnToggle != nil, a.Minimal.OnToggleSuggestions != nil)
			boolPtrMemo(k, a.Minimal.Enabled)
			boolPtrMemo(k, a.Minimal.Suggestions)
		} else {
			k.b(false)
		}
		if a.Glass != nil {
			k.b(true, a.Glass.OnToggle != nil)
			boolPtrMemo(k, a.Glass.Enabled)
		} else {
			k.b(false)
		}
		themeEditorMemo(k, a.Preferences)
		return k.sum(), true

	case active == SectionPlugins && m.Plugins != nil && len(m.Plugins.Tabs) == 0:
		a := m.Plugins
		k.b(a.HasListRPC, a.ClientReady, a.Loading, a.Busy, a.CanRestart,
			a.Activation.Pending, a.Activation.Failed, a.Activation.Restarting,
			a.OnRestart != nil, a.OnRefresh != nil, a.OnOpenMarket != nil, a.OnOpenManager != nil,
			a.OnSetDisabled != nil, a.OnInspect != nil, a.OnOpenView != nil).
			s(a.Err, a.LastAction, a.OperationMessage).
			u(uint64(len(a.Rows))).
			u(pluginInventoryMemoKey(c, a.Inventory, *settingsPaneWidthHintState(c)))
		for _, row := range a.Rows {
			k.s(row.Name, row.Status, row.ReadOnlyReason, row.Error).b(row.Disabled, row.CanToggle)
		}
		return k.sum(), true

	case active == SectionConversation && m.Conversation != nil:
		bodySettingsAccessMemo(k, m.Conversation.Host)
		return k.sum(), true

	case active == SectionInterface && m.Interface != nil:
		a := m.Interface
		failure := ui.Local(c.Root(), "interface-write-failure", func() settingsRefusal { return settingsRefusal{} })
		bodySettingsAccessMemo(k, a.Host)
		boolPtrMemo(k, a.ShowArchivedList)
		boolPtrMemo(k, a.ShowViewTabs)
		boolPtrMemo(k, a.AutoAllowTools)
		boolPtrMemo(k, a.ShellIntegration)
		projectPreferenceMemo(k, a.Project)
		k.b(a.OnSetShowArchivedList != nil, a.OnSetViewTabs != nil, a.OnSetAutoAllowTools != nil, a.OnSetShellIntegration != nil, failure.failed()).
			s(failure.sentence, failure.detail)
		return k.sum(), true

	case active == SectionFeatures && m.Features != nil:
		a := m.Features
		boolPtrMemo(k, a.AssistantEnabled)
		boolPtrMemo(k, a.RemoteWorkspaceEnabled)
		projectPreferenceMemo(k, a.Project)
		projectPreferenceMemo(k, a.Assistant)
		projectPreferenceMemo(k, a.RemoteWorkspace)
		k.b(a.OnSetAssistant != nil, a.OnSetRemoteWorkspace != nil, m.Interface != nil)
		if m.Interface != nil {
			boolPtrMemo(k, m.Interface.DshbotEnabled)
			k.b(m.Interface.OnSetDshbot != nil)
		}
		return k.sum(), true

	case active != SectionGeneral && active != SectionAccount && active != SectionAppearance &&
		active != SectionModels && active != SectionPlugins && active != SectionSkills &&
		active != SectionAgentPresets && active != SectionMCP && active != SectionAbout &&
		snap.SelectedNS != "pet" && snap.SelectedNS != "live2d" &&
		m.Store != nil && m.ReferencedCredentials == nil:
		k.s(snap.SelectedNS, snap.Err, snap.LastAction).
			b(snap.Writable, snap.Dirty, snap.Loading, snap.Saving, m.DraftPtr != nil, m.BoolPtr != nil, m.OnDraft != nil).
			u(uint64(len(snap.Drafts))).u(uint64(len(snap.Resets)))
		boolPtrMemo(k, m.RevealSecrets)
		return k.sum(), true
	}
	return 0, false
}
