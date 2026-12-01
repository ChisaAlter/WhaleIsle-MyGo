package remote

// TransportExplanation is immutable, probed-from-nothing copy describing the
// native remote channel. It is deliberately not a daemon or connection status.
type TransportExplanation struct {
	Title           string
	SSHChannel      string
	PairingBoundary string
	SSHDeletion     string
}

// NativeTransportExplanation returns the bilingual facts of the SSH/SFTP
// channel this desktop actually provides.
func NativeTransportExplanation() TransportExplanation {
	return TransportExplanation{
		Title: label("连接与加密", "Connection and encryption"),
		SSHChannel: label(
			"这台桌面的远程工作区走你配置的 SSH 机器：本地镜像目录、SFTP 同步、远程文件与命令。传输安全取决于这次 SSH 会话；主机密钥校验按该机器的设置（可为校验或关闭），密码可选择存入系统钥匙串。",
			"Remote workspaces on this desktop use the SSH machines you configure: local mirror directories, SFTP sync, remote files and commands. Transport security depends on that SSH session; host-key verification follows the machine's setting (verify or off), and passwords can optionally be stored in the system keychain."),
		PairingBoundary: label(
			"这里不是 WebRTC P2P，也不是局域网端到端加密的手机配对通道。本应用不运行手机配对服务，因此这里没有可查看或吊销的在线配对设备。",
			"This is not WebRTC P2P, and it is not a LAN end-to-end-encrypted phone-pairing channel. This app does not run a phone pairing service, so there are no live paired phone devices to inspect or revoke here."),
		SSHDeletion: label(
			"已保存的 SSH 机器可在下方列表中查看和删除。删除只移除本机保存的机器与凭据。",
			"Saved SSH machines can be viewed and deleted in the list below. Deletion only removes the machine and credentials saved on this computer."),
	}
}
