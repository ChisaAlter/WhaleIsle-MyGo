package remote

import (
	"github.com/egoist/mygo/ui"

	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/ui/theme"
)

func viewWorkspaceSource(c *ui.Context, m Model, border ui.Color) {
	var name, detail string
	switch m.WorkspaceSource {
	case remotestore.WorkspaceSourceNoSelection:
		name = label("未选择工作区", "No workspace selected")
	case remotestore.WorkspaceSourceLocal:
		name = label("已核实为本机 Host", "Verified local Host")
		detail = label("当前目录归这个本机 Host 的会话或已登记工作区所有。", "The current directory belongs to a session or registered workspace on this computer's Host.")
	case remotestore.WorkspaceSourceSSHMirror:
		name = label("SSH 镜像路径", "SSH mirror path")
		detail = label("路径在本机，但属于 SSH 工作区镜像；这里不判断远端是否在线。", "This path is on this computer but belongs to an SSH workspace mirror. This status does not check whether the remote machine is online.")
	case remotestore.WorkspaceSourceSSHForward:
		name = label("SSH 转发范围", "SSH forwarding scope")
		detail = label("当前 Host 使用 SSH 的本机转发端口；它不是已验证的本机 Host。", "The current Host uses a locally forwarded SSH port. It is not a verified local Host.")
	case remotestore.WorkspaceSourceUnverified:
		name = label("尚未核实工作区来源", "Workspace source not verified")
		detail = label("无法从当前连接和工作区确认来源；不会把它视为本机工作区。", "The current connection and workspace do not establish the source. It is not treated as a local workspace.")
	default:
		return
	}
	toolsCard(c, "remote-workspace-source", border, func() {
		cardTitle(c, label("当前工作区来源", "Current workspace source"), nil)
		ui.Text(c, name).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(13)).Bold().Role(ui.RoleStatus)
		muted := c.Theme().TextMuted
		if detail != "" {
			ui.Text(c, detail).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(12)).TextColor(muted)
		}
		ui.Text(c, label(
			"此版本不提供云工作台、云设备信任、凭据同步或会话迁移。SSH 连接和手机遗留记录不代表云账户。",
			"This build does not provide cloud workspaces, cloud device trust, credential sync, or session handoff. SSH connections and old phone records are not cloud accounts.",
		)).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(12)).TextColor(muted)
	})
}
