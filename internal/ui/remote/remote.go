// Package remote provides native remote workspace and SSH controls.
package remote

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/dsh"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// Model carries remote workspace and desktop connection state.
type Model struct {
	FileWorkspace          *FileWorkspaceState
	FileClient             *dsh.Client
	FileSessionID, FileCwd string
	FileCurrent            func() bool
	OnInvalidate           func()
	// Embedded renders only the feature-owned settings body in the shared shell.
	Embedded      bool
	SettingsPage  string
	Files         *remotestore.Files
	FileEditor    *FileEditor
	Machines      *remotestore.Store
	MachineEditor *MachineEditor
	PhoneDevices  PhoneDevicesModel
	PhoneEditor   *PhoneDeviceEditor
	ThemeID       string
	SystemDark    bool

	WorkspaceSource        remotestore.WorkspaceSource
	RemoteWorkspaceEnabled bool
	WorkspaceToggleBusy    bool
	WorkspaceToggleError   string
	HarnessRemoteOverlay   bool
	MuxConnected           bool
	HarnessReady           bool

	OnUseWorkspaceMirror func(localMirror string)
	OnUseWorkspaceChoice func(remotestore.DirectoryChoice)
	OnClose              func()
	OnToggleWorkspace    func(enabled bool)
}

// View paints the remote workspace panel.
func View(c *ui.Context, m Model) {
	if m.Embedded || m.SettingsPage != "" {
		settingsView(c, m)
		return
	}
	th := theme.Resolve(m.ThemeID)
	colors := th.ActiveFor(c, m.SystemDark)
	border := chrome.Color(colors.Border)
	fg := chrome.Color(colors.FG)
	muted := chrome.Color(colors.Muted)
	field := chrome.Color(colors.Field)

	ui.Column(c).Grow(1).MinHeight(0).Background(ui.Transparent).Children(func() {
		leftPad, rightPad := chrome.TitleBarSafeHorizontalPadding(c.TitleBar(), design.Sp(3))
		ui.Row(c.Key("remote-header")).FillWidth().MinWidth(0).Shrink(0).Padding(design.Sp(2), rightPad, design.Sp(2), leftPad).Gap(design.Sp(2)).AlignItems(ui.Center).DragWindow().Children(func() {
			ui.Text(c, i18n.T(i18n.KeyRemoteTitle)).FontSize(theme.InterfaceSize(15)).Bold().TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if m.OnClose != nil && coss.Button(c, i18n.T(i18n.KeyRemoteBack), coss.ButtonOptions{Variant: coss.ButtonSecondary, Size: coss.ButtonSM, Key: "remote-back"}).Shrink(0).Clicked() {
				m.OnClose()
			}
		})
		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(border)

		ui.Scroll(c).FillWidth().Grow(1).MinWidth(0).MinHeight(0).Padding(design.Sp(3), design.Sp(4), design.Sp(3), design.Sp(4)).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2.5)).Children(func() {
				viewWorkspaceSource(c, m, border)
				viewConnectionSecurityCard(c, m, border)
				if m.MachineEditor != nil {
					ensureToolsLoaded(c, m)
					viewActiveCard(c, m, border)
				}
				viewMachines(c, m)
				if m.MachineEditor != nil {
					viewSSHConfigCard(c, m, m.MachineEditor, border)
					viewForwardsCard(c, m, m.MachineEditor, border)
					viewAuditCard(c, m, m.MachineEditor, border)
				}
				viewDirectory(c, m)
				viewSessionFiles(c, m)

				chrome.FrostSurface(ui.Column(c).FillWidth().MinWidth(0).Border(1, border).Padding(design.Sp(2.5), design.Sp(3), design.Sp(2.5), design.Sp(3)).Gap(design.Sp(2)), colors, m.SystemDark, field, design.RadiusMD).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(3)).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T(i18n.KeyRemoteWorkspaceToggle)).FontSize(theme.InterfaceSize(12)).TextColor(muted).Width(160)
						workspaceStatus, workspaceColor := onOff(m.RemoteWorkspaceEnabled), fg
						if m.WorkspaceToggleError != "" {
							workspaceStatus, workspaceColor = m.WorkspaceToggleError, chrome.Color(colors.Accent)
						}
						ui.Text(c, workspaceStatus).FontSize(theme.InterfaceSize(12)).TextColor(workspaceColor).Grow(1)
						if m.OnToggleWorkspace != nil {
							label := i18n.T(i18n.KeyRemoteToggleOn)
							if m.RemoteWorkspaceEnabled {
								label = i18n.T(i18n.KeyRemoteToggleOff)
							}
							if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: m.WorkspaceToggleBusy}).Clicked() && !m.WorkspaceToggleBusy {
								m.OnToggleWorkspace(!m.RemoteWorkspaceEnabled)
							}
						}
					})
					ui.Row(c).Gap(design.Sp(3)).Children(func() {
						ui.Text(c, i18n.T(i18n.KeyRemoteHarnessOverlay)).FontSize(theme.InterfaceSize(12)).TextColor(muted).Width(160)
						ui.Text(c, onOff(m.HarnessRemoteOverlay)).FontSize(theme.InterfaceSize(12)).TextColor(fg).Grow(1)
					})
					ui.Row(c).Gap(design.Sp(3)).Children(func() {
						ui.Text(c, i18n.T(i18n.KeyRemoteMux)).FontSize(theme.InterfaceSize(12)).TextColor(muted).Width(160)
						ui.Text(c, muxLabel(m.HarnessReady, m.MuxConnected)).FontSize(theme.InterfaceSize(12)).TextColor(fg).Grow(1)
					})
				})

				if !m.RemoteWorkspaceEnabled {
					ui.Text(c, i18n.T(i18n.KeyRemoteWorkspaceOff)).FontSize(theme.InterfaceSize(12)).TextColor(chrome.Color(colors.Accent))
				}
			})
		})
	})
}

func onOff(v bool) string {
	if v {
		return i18n.T(i18n.KeyRemoteOn)
	}
	return i18n.T(i18n.KeyRemoteOff)
}

func muxLabel(ready, connected bool) string {
	if !ready {
		return i18n.T(i18n.KeyRemoteMuxWaiting)
	}
	if connected {
		return i18n.T(i18n.KeyRemoteMuxConnected)
	}
	return i18n.T(i18n.KeyRemoteMuxDisconnected)
}
