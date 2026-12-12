package remote

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

func settingsView(c *ui.Context, m Model) {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	fg, muted := chrome.Color(colors.FG), chrome.Color(colors.Muted)
	border := chrome.Color(colors.Border)
	content := func() {
		ui.Column(c.Key("remote-settings-body")).FillWidth().MinWidth(0).Gap(0).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2.5)).Children(func() {
				ui.Text(c, label("远程工作区", "Remote workspace")).FontSize(theme.InterfaceSize(16)).Bold().TextColor(fg)
				description, descriptionColor := label("把 SSH 机器变成工作区：本地镜像目录 + SFTP 同步 + 远程文件与命令。", "Turn SSH machines into workspaces: local mirror directories with SFTP sync, remote files and commands."), muted
				if m.WorkspaceToggleError != "" {
					description, descriptionColor = m.WorkspaceToggleError, chrome.Color(colors.Accent)
				}
				ui.Text(c, description).FontSize(theme.InterfaceSize(14)).TextColor(descriptionColor)
				viewWorkspaceSource(c, m, border)
				viewConnectionSecurityCard(c, m, border)
				if !m.HarnessReady {
					ui.Text(c, label("连接 Host 后即可管理远程机器。", "Connect to a Host to manage remote machines.")).TextColor(muted)
					return
				}
				if !m.RemoteWorkspaceEnabled {
					ui.Text(c, label("远程工作区尚未启用。", "Remote workspace is disabled.")).TextColor(muted)
					if m.OnToggleWorkspace != nil && coss.Button(c, label("启用远程工作区", "Enable remote workspace"), coss.ButtonOptions{
						Variant:  coss.ButtonDefault,
						Size:     coss.ButtonSM,
						Disabled: m.WorkspaceToggleBusy,
						Loading:  m.WorkspaceToggleBusy,
					}).AlignSelf(ui.Start).Clicked() && !m.WorkspaceToggleBusy {
						m.OnToggleWorkspace(true)
					}
					return
				}
				ensureToolsLoaded(c, m)
				viewActiveCard(c, m, border)
				viewMachines(c, m)
				viewSSHConfigCard(c, m, m.MachineEditor, border)
				viewForwardsCard(c, m, m.MachineEditor, border)
				viewAuditCard(c, m, m.MachineEditor, border)
			})
		})
	}
	if m.Embedded {
		content()
		return
	}
	ui.Scroll(c).Grow(1).MinHeight(0).Padding(design.Sp(5)).Children(content)
}
