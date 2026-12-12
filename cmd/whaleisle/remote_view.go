package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/config"
	"whaleisle/internal/harness"
	remoteui "whaleisle/internal/ui/remote"
	"whaleisle/internal/ui/settings"
)

// renderRemoteView paints the SSH remote workspace panel, or its embedded
// settings body when the settings shell hosts the feature.
func (s *mainState) renderRemoteView(c *ui.Context, embeddedSection settings.SectionID) {
	remoteui.View(c, s.remoteModel(embeddedSection))
}

// remoteModel snapshots the existing in-memory owners. It does not load a
// profile or credentials.
func (s *mainState) remoteModel(embeddedSection settings.SectionID) remoteui.Model {
	state := s
	state.mu.Lock()
	win, sessions := state.win, state.sessions
	themeID, st := state.themeID, state.bootStatus
	cfgStore := state.cfgStore
	muxReady := state.dshMuxReady
	remoteMachines := state.remoteMachines
	remotePhoneDevices := state.remotePhoneDevices
	state.mu.Unlock()
	cfg := config.Config{}
	if cfgStore != nil {
		cfg = state.effectiveConfigFor(cfgStore)
	}
	root := cfg.Workspace
	if sessions != nil {
		if cwd := sessions.SelectionSummary().SelectedCwd; cwd != "" {
			root = cwd
		}
	}
	cfgRemoteWorkspace := cfg.RemoteWorkspaceEnabled
	workspaceSource := state.workspaceSource(root, sessions, cfgRemoteWorkspace, false)
	workspacePreference := state.featurePreferenceAccess(remoteWorkspaceFeature)
	workspaceToggleBusy, workspaceToggleError := false, ""
	if workspacePreference != nil {
		workspaceToggleBusy = workspacePreference.State.Busy
		workspaceToggleError = workspacePreference.State.Error
	}
	phoneDevices := remoteui.PhoneDevicesModel{}
	if remotePhoneDevices != nil {
		snapshot := remotePhoneDevices.Snapshot()
		phoneDevices.Loaded = snapshot.Loaded
		phoneDevices.Status = snapshot.Status
		phoneDevices.Error = snapshot.Error
		if snapshot.ForgottenID != "" {
			phoneDevices.Notice = remoteui.PhoneForgetLocalNotice()
			phoneDevices.NoticeKey = snapshot.ForgottenID
		}
		store := remotePhoneDevices
		phoneDevices.OnForgetLocal = func(id string) { state.forgetPhoneRecordLocally(store, id) }
	}
	return remoteui.Model{
		WorkspaceSource:        workspaceSource,
		WorkspaceToggleBusy:    workspaceToggleBusy,
		WorkspaceToggleError:   workspaceToggleError,
		Embedded:               embeddedSection != "",
		SettingsPage:           map[settings.SectionID]string{settings.SectionRemoteWorkspace: "workspace"}[embeddedSection],
		OnUseWorkspaceChoice:   state.remoteWorkspaceChoiceHandler(win, sessions, remoteMachines),
		Machines:               remoteMachines,
		Files:                  state.remoteSessionFiles(win, sessions),
		FileEditor:             &state.remoteFileEditor,
		MachineEditor:          &state.remoteMachineEditor,
		PhoneDevices:           phoneDevices,
		PhoneEditor:            &state.remotePhoneEditor,
		ThemeID:                themeID,
		SystemDark:             mygo.App.IsReady() && mygo.Theme.IsDark(),
		RemoteWorkspaceEnabled: cfgRemoteWorkspace,
		HarnessRemoteOverlay:   cfgRemoteWorkspace,
		MuxConnected:           muxReady,
		HarnessReady:           st.State == harness.Ready,
		OnClose: func() {
			state.mu.Lock()
			if state.currentRoute().IsRemote() {
				state.setMainRouteLocked(routeConversation)
			}
			state.mu.Unlock()
			state.syncMainRouteResources()
		},
		OnToggleWorkspace: state.setRemoteWorkspacePreference,
	}
}
