// Package errcopy turns a failure into the copy a person reads: one localized
// sentence naming the cause and the next step. The raw error text never leaves
// the caller; it belongs in the log.
package errcopy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/dsh"
	"whaleisle/internal/ui/i18n"
)

// Cause is a family of failures the shell can explain.
type Cause int

const (
	CauseUnknown Cause = iota
	CauseCancelled
	CauseRuntimeMissing
	CauseRuntimeMismatch
	CausePortInUse
	CauseTimeout
	CauseNetwork
	CauseDiskFull
	CauseReadOnly
	CausePermission
	CauseConflict
	CauseNotFound
	CauseExited
	CauseRuntimeExited
	CauseKilled
	CausePageStopped
	CauseRevertConflict
	CauseMissingCredential
	// CauseInterfaceInvalid and CauseInterfaceTooLarge are generated-interface
	// (OpenUI Lang) programs that cannot be shown.
	CauseInterfaceInvalid
	CauseInterfaceTooLarge
	// CausePluginUnavailable reports that a local Host plugin control-plane
	// endpoint is not mounted or enabled (for example pluginrpc HTTP 404/405).
	CausePluginUnavailable
	// Project Host failures below are stable RPC codes rather than transport
	// wording; each one owns the localized next step Wisle shows for it.
	CauseProjectPathNotFound
	CauseProjectPathRequired
	CauseProjectInvalidPath
	CauseProjectPathOutsideScope
	CauseDesktopBridgeUnavailable
	CauseProjectNotFound
	CauseProjectArchived
	CauseProjectTaskNotFound
	CauseProjectTaskAlreadyRunning
	CauseProjectTooManyTasks
	CauseProjectSessionUnavailable
	CauseProjectCoordinatorCreateFailed
	CauseProjectMemoryNotFound
	CauseProjectReferenceNotFound
	CauseProjectBodyTooLarge
	// Project directory/update failures are action-scoped Host refusals. Their
	// copy names the next step rather than exposing plugin command wording.
	CauseProjectDirectoryUpdateUnavailable
	CauseProjectDirectoryNotReady
	CauseProjectDirectoryMissing
	CauseProjectDirectoryNotDirectory
	CauseProjectDirectoryRefused
	CauseProjectDirectoryRoot
	CauseProjectDirectoryHome
	CauseProjectDirectorySystemData
	CauseProjectDirectoryAppData
	CauseProjectDirectoryInUse
	CauseProjectDirectoryBusy

	CauseUpdateHostMismatch
	CauseUpdateRuntimeRequired
	CauseUpdatePlatformUnsupported
	CauseUpdateAlreadyInstalled
	CauseUpdateDeltaBaseMissing
	CauseUpdateMirrorUnavailable
	CauseUpdateMetadataInvalid

	CauseWorkspaceFSInvalidPath
	CauseWorkspaceFSGitMetadata
	CauseWorkspaceFSRootTarget
	CauseWorkspaceFSRootChanged
	CauseWorkspaceFSAlreadyExists
	CauseWorkspaceFSSymlinkEscape
	CauseWorkspaceFSRenameIntoSelf

	CauseHostTerminalInputTooLarge
	CauseHostTerminalUnavailable
)

const (
	keySeparator         = "errcopy.separator"
	keyUnknown           = "errcopy.unknown"
	keyCancelled         = "errcopy.cancelled"
	keyTimeout           = "errcopy.timeout"
	keyNetwork           = "errcopy.network"
	keyDiskFull          = "errcopy.disk_full"
	keyReadOnly          = "errcopy.read_only"
	keyPermission        = "errcopy.permission"
	keyConflict          = "errcopy.conflict"
	keyNotFound          = "errcopy.not_found"
	keyExited            = "errcopy.exited"
	keyRuntimeExited     = "errcopy.runtime_exited"
	keyRuntimeExitCode   = "errcopy.runtime_exit_code"
	keyKilled            = "errcopy.killed"
	keyRuntimeMissing    = "errcopy.runtime_missing"
	keyRuntimeMismatch   = "errcopy.runtime_mismatch"
	keyPortInUse         = "errcopy.port_in_use"
	keyPageStopped       = "errcopy.page_stopped"
	keyRevertConflict    = "errcopy.revert_conflict"
	keyNoCredential      = "errcopy.no_credential"
	keyRejectedRequest   = "errcopy.rejected_request"
	keyRejectedAuth      = "errcopy.rejected_auth"
	keyRejectedRate      = "errcopy.rejected_rate"
	keyRejectedServer    = "errcopy.rejected_server"
	keyInterfaceBad      = "errcopy.interface_invalid"
	keyInterfaceBig      = "errcopy.interface_too_large"
	keyPluginUnavailable = "errcopy.plugin_unavailable"

	keyProjectPathNotFound          = "errcopy.project_path_not_found"
	keyProjectPathRequired          = "errcopy.project_path_required"
	keyProjectInvalidPath           = "errcopy.project_invalid_path"
	keyProjectPathOutsideScope      = "errcopy.project_path_outside_scope"
	keyDesktopBridgeUnavailable     = "errcopy.desktop_bridge_unavailable"
	keyProjectNotFound              = "errcopy.project_not_found"
	keyProjectArchived              = "errcopy.project_archived"
	keyProjectTaskNotFound          = "errcopy.project_task_not_found"
	keyProjectTaskAlreadyRunning    = "errcopy.project_task_already_running"
	keyProjectTooManyTasks          = "errcopy.project_too_many_tasks"
	keyProjectSessionUnavailable    = "errcopy.project_session_unavailable"
	keyProjectCoordinatorCreateFail = "errcopy.project_coordinator_create_failed"
	keyProjectMemoryNotFound        = "errcopy.project_memory_not_found"
	keyProjectReferenceNotFound     = "errcopy.project_reference_not_found"
	keyProjectBodyTooLarge          = "errcopy.project_body_too_large"

	keyProjectDirectoryUpdateUnavailable = "errcopy.project_directory_update_unavailable"
	keyProjectDirectoryNotReady          = "errcopy.project_directory_not_ready"
	keyProjectDirectoryMissing           = "errcopy.project_directory_missing"
	keyProjectDirectoryNotDirectory      = "errcopy.project_directory_not_directory"
	keyProjectDirectoryRefused           = "errcopy.project_directory_refused"
	keyProjectDirectoryRoot              = "errcopy.project_directory_root"
	keyProjectDirectoryHome              = "errcopy.project_directory_home"
	keyProjectDirectorySystemData        = "errcopy.project_directory_system_data"
	keyProjectDirectoryAppData           = "errcopy.project_directory_app_data"
	keyProjectDirectoryInUse             = "errcopy.project_directory_in_use"
	keyProjectDirectoryBusy              = "errcopy.project_directory_busy"

	keyUpdateHostMismatch        = "errcopy.update_host_mismatch"
	keyUpdateRuntimeRequired     = "errcopy.update_runtime_required"
	keyUpdatePlatformUnsupported = "errcopy.update_platform_unsupported"
	keyUpdateAlreadyInstalled    = "errcopy.update_already_installed"
	keyUpdateDeltaBaseMissing    = "errcopy.update_delta_base_missing"
	keyUpdateMirrorUnavailable   = "errcopy.update_mirror_unavailable"
	keyUpdateMetadataInvalid     = "errcopy.update_metadata_invalid"

	keyWorkspaceFSInvalidPath    = "errcopy.workspace_fs_invalid_path"
	keyWorkspaceFSGitMetadata    = "errcopy.workspace_fs_git_metadata"
	keyWorkspaceFSRootTarget     = "errcopy.workspace_fs_root_target"
	keyWorkspaceFSRootChanged    = "errcopy.workspace_fs_root_changed"
	keyWorkspaceFSAlreadyExists  = "errcopy.workspace_fs_already_exists"
	keyWorkspaceFSSymlinkEscape  = "errcopy.workspace_fs_symlink_escape"
	keyWorkspaceFSRenameIntoSelf = "errcopy.workspace_fs_rename_into_self"
	keyHostTerminalInputTooLarge = "errcopy.host_terminal_input_too_large"
	keyHostTerminalUnavailable   = "errcopy.host_terminal_unavailable"
)

// causes is ordered: an earlier family claims a message that a later pattern
// would also match, so the more specific explanation wins.
//
// The runtime-missing, port and process-exit entries cover the startup page's
// failures, which used to keep a table of their own and had drifted from this
// one. This table is the product's only classifier; the page prints these
// sentences.
//
// A runtime exit is its own family: the supervised desktop process dying is a
// different problem from a command that returned non-zero, and only the former
// earns "restart the app". The runtime's wrapper ("dsh web exited") is what
// tells them apart.
var causes = []struct {
	cause   Cause
	pattern *regexp.Regexp
}{
	// A generated interface reports its diagnostics with these fixed
	// prefixes (internal/ui/openui); they never reach another family.
	{CauseInterfaceTooLarge, regexp.MustCompile(`^whale ui program over budget`)},
	{CauseInterfaceInvalid, regexp.MustCompile(`^whale ui program invalid`)},
	// Local Host plugin control-plane 404/405 means the plugin or feature is not
	// mounted in this runtime; it must never be reported as an upstream LLM error.
	{CausePluginUnavailable, regexp.MustCompile(`(?i)\bpluginrpc:\s*HTTP\s+(?:404|405)\b`)},
	// Two programs name these failures, so each family covers both spellings:
	// Go's exec/syscall errors, and the platform's own message when it is the one
	// reporting (Windows winsock has no errno in the text).
	{CauseRuntimeMissing, regexp.MustCompile(`(?i)spawn\s+\S+\s+ENOENT|executable file not found|exec: "\S+": not found|vendored harness (?:not found|not built|missing)|Host runtime is missing|missing its bundled Node|Node\.js [0-9][0-9.+]* is required`)},
	// A runtime that is present but not the one this app was built against is a
	// different problem with a different next step: reinstalling, not repairing
	// a path. Both the provenance receipt and the session reader report it.
	{CauseRuntimeMismatch, regexp.MustCompile(`(?i)compatible Host runtime|Host session reader is |cannot verify the built Host session event registry|differs from the verified Host session runtime|not marked ignorable|requires a supported versioned catalog fact`)},
	{CausePortInUse, regexp.MustCompile(`(?i)EADDRINUSE|address already in use|only one usage of each socket address|no free port in `)},
	// A provider route without a credential is the one failure a person fixes in
	// Settings, so it claims its own family ahead of the generic ones: the Host
	// names it after the route ("no API key for provider route \"deepseek-official\"")
	// and the route, the provider and the environment variable are all noise to
	// the reader. The stable code carries the same cause without the wording.
	{CauseMissingCredential, regexp.MustCompile(`(?i)no api key|missing api key|api key is not (?:set|configured)|no api credential|credentials? (?:are )?not configured|missing_credential|missing_api_key|no_api_key|未配置\s*api\s*key|api\s*key\s*未配置`)},
	{CauseCancelled, regexp.MustCompile(`(?i)context canceled|operation was canceled|cancelled by the caller`)},
	{CauseTimeout, regexp.MustCompile(`(?i)deadline exceeded|timed out|timeout`)},
	{CauseNetwork, regexp.MustCompile(`(?i)connection refused|connection reset|no such host|network is unreachable|network is down|dial tcp|broken pipe|tls handshake|unexpected eof|actively refused|connection attempt failed|wsarecv|wsaconnect|remote host closed`)},
	{CauseDiskFull, regexp.MustCompile(`(?i)no space left|disk is full|not enough space`)},
	{CauseReadOnly, regexp.MustCompile(`(?i)read-only file system|read only file system|write-protected`)},
	{CausePermission, regexp.MustCompile(`(?i)access is denied|permission denied|access denied|operation not permitted|\beacces\b|\beperm\b`)},
	{CauseConflict, regexp.MustCompile(`(?i)file changed on disk`)},
	{CauseNotFound, regexp.MustCompile(`(?i)no such file|cannot find|not found|does not exist|\benoent\b`)},
	{CauseRevertConflict, regexp.MustCompile(`(?i)revert_conflict`)},
	{CausePageStopped, regexp.MustCompile(`(?i)render-process-gone|renderer (?:stopped|crashed)|page (?:crashed|stopped expecting)`)},
	{CauseKilled, regexp.MustCompile(`(?i)signal:\s*killed`)},
	// A runtime that is gone shows up as its own exit, and — while another layer
	// is the one reporting — as the carrier to it dying. The exit sentence is the
	// honest next step for both; only a live Host's network failure is different.
	{CauseRuntimeExited, regexp.MustCompile(`(?i)dsh web exited|dsh 进程结束|carrier lost|dsh mux: closed|dsh mux: not connected|host bootstrap (?:unavailable|could not be loaded)|invalid host boot document`)},
	{CauseExited, regexp.MustCompile(`(?i)exit status|exited with|process exited|signal:`)},
}

// exitCode is the code the desktop runtime reported when it exited. It is
// quoted inside a written sentence, so a person reads why startup stopped
// without reading the transport's "exit status N" line. Only a runtime exit
// names the code: any other command's status belongs in the log.
var exitCode = regexp.MustCompile(`(?i)exit status\s+(\d+)`)

func init() {
	i18n.Register(keySeparator, "：", ": ")
	i18n.Register(keyUnknown,
		"操作没有完成。请重试；若仍然失败，请查看日志。",
		"The operation did not finish. Try again; if it keeps failing, check the log.")
	i18n.Register(keyCancelled,
		"操作已取消，需要时可以重试。",
		"The operation was cancelled. Try again when you are ready.")
	i18n.Register(keyTimeout,
		"操作超时，网络或服务没有及时响应。请重试；详情见日志。",
		"The operation timed out; the network or the service did not answer in time. Try again, and check the log for details.")
	i18n.Register(keyNetwork,
		"网络连接不可用。请检查网络后重试；详情见日志。",
		"The network is unavailable. Check your connection and try again; the log has the details.")
	i18n.Register(keyDiskFull,
		"磁盘空间不足。请清理空间后重试；详情见日志。",
		"There is not enough disk space. Free some space and try again; the log has the details.")
	i18n.Register(keyReadOnly,
		"该位置不可写入。请换一个位置，或调整权限后重试；详情见日志。",
		"That location cannot be written. Choose another one or fix its permissions, then try again; the log has the details.")
	i18n.Register(keyPermission,
		"没有权限访问所需资源，请检查安全软件拦截或系统权限后重试；详情见日志。",
		"Access to a required resource was denied. Check security software or system permissions, then try again; the log has the details.")
	i18n.Register(keyConflict,
		"文件已在磁盘上改变，草稿已保留。请再次保存以覆盖当前文件；详情见日志。",
		"The file changed on disk; your draft was kept. Save again to overwrite the current file; the log has the details.")
	i18n.Register(keyNotFound,
		"找不到需要的文件或位置。请确认它仍然存在后重试；详情见日志。",
		"The file or location is missing. Confirm it still exists and try again; the log has the details.")
	i18n.Register(keyExited,
		"有一步操作没有完成就退出了，请重试；若仍然失败，请查看日志。",
		"A step exited before it finished. Retry, or check the log if it keeps failing.")
	i18n.Register(keyRuntimeExited,
		"桌面运行时已退出，可重试或到日志里查看原因。",
		"The desktop runtime exited; retry, or check the log for the cause.")
	i18n.Register(keyRuntimeExitCode,
		"桌面运行时已退出（退出码 %s），可重试或到日志里查看原因。",
		"The desktop runtime exited (code %s); retry, or check the log for the cause.")
	i18n.Register(keyKilled,
		"桌面运行时被系统结束，可重试或到日志里查看原因。",
		"The desktop runtime was stopped by the system; retry, or check the log for the cause.")
	i18n.Register(keyRuntimeMissing,
		"桌面运行时文件缺失，请重新安装桌面端后重试；详情见日志。",
		"A desktop runtime file is missing. Reinstall the desktop app, then try again; the log has the details.")
	i18n.Register(keyRuntimeMismatch,
		"桌面运行时与当前版本不匹配，请重新安装桌面端后重试；详情见日志。",
		"The desktop runtime does not match this app version. Reinstall the desktop app, then try again; the log has the details.")
	i18n.Register(keyRevertConflict,
		"这项改动在读取后又发生了变化，请刷新后再试。",
		"This change moved again after it was read. Refresh, then try again.")
	i18n.Register(keyPageStopped,
		"页面渲染进程已停止，请重新载入页面；详情见日志。",
		"The page's renderer stopped. Reload the page; the log has the details.")
	i18n.Register(keyPortInUse,
		"启动所需端口被其他程序占用，请关闭占用程序后重试。",
		"Another program holds the port this start needs; close it and retry.")
	i18n.Register(keyInterfaceBad,
		"这段交互界面无法显示：内容不完整或格式有误。可以让助手重新生成，或在兼容工作台中打开。",
		"This interface cannot be shown: its content is incomplete or malformed. Ask the assistant to regenerate it, or open it in the compatibility workbench.")
	i18n.Register(keyInterfaceBig,
		"这段交互界面超出了安全限制，无法显示。可以让助手生成更精简的版本。",
		"This interface exceeds the safety limits and cannot be shown. Ask the assistant for a smaller version.")
	i18n.Register(keyPluginUnavailable,
		"当前运行时未启用此插件或功能。",
		"This plugin or feature is not enabled in the current runtime.")
	// Project Host stable codes use the same product sentences as the Wisle
	// project client; the code itself stays in diagnostics, never on screen.
	i18n.Register(keyProjectPathNotFound,
		"找不到目标路径或已被移动。",
		"Target path was not found or has been moved.")
	i18n.Register(keyProjectPathRequired,
		"未指定需要打开的路径。",
		"No path was specified.")
	i18n.Register(keyProjectInvalidPath,
		"路径格式无效。",
		"Invalid path.")
	i18n.Register(keyProjectPathOutsideScope,
		"该路径不在当前项目允许访问的目录范围内。",
		"Path is outside the allowed project scope.")
	i18n.Register(keyDesktopBridgeUnavailable,
		"当前环境不支持打开本地目录。",
		"Local folder bridge is unavailable.")
	i18n.Register(keyProjectNotFound,
		"该项目已不存在或已被删除。",
		"Project no longer exists.")
	i18n.Register(keyProjectArchived,
		"项目已归档，请先恢复后再操作。",
		"Project is archived. Restore it first.")
	i18n.Register(keyProjectTaskNotFound,
		"该任务已不存在。",
		"Task no longer exists.")
	i18n.Register(keyProjectTaskAlreadyRunning,
		"该任务正在执行中。",
		"Task is already running.")
	i18n.Register(keyProjectTooManyTasks,
		"项目任务数量已达上限。",
		"Maximum task limit reached for this project.")
	i18n.Register(keyProjectSessionUnavailable,
		"会话服务当前不可用，请稍后重试。",
		"Session service is temporarily unavailable.")
	i18n.Register(keyProjectCoordinatorCreateFail,
		"未能创建协调者会话，请稍后重试。",
		"Could not create coordinator session.")
	i18n.Register(keyProjectMemoryNotFound,
		"找不到该共享记忆主题。",
		"Shared memory topic not found.")
	i18n.Register(keyProjectReferenceNotFound,
		"找不到该参考资料记录。",
		"Reference entry not found.")
	i18n.Register(keyProjectBodyTooLarge,
		"提交内容超出大小限制。",
		"Request payload exceeds size limit.")
	i18n.Register(keyProjectDirectoryUpdateUnavailable,
		"当前 Host 还不能改写项目目录。",
		"This Host cannot update a Project directory yet.")
	i18n.Register(keyProjectDirectoryNotReady,
		"请等待 Project 就绪后再更改目录。",
		"Wait until this Project is ready before changing its directory.")
	i18n.Register(keyProjectDirectoryMissing,
		"找不到这个目录。请选择存在的项目文件夹。",
		"This folder cannot be found. Choose an existing project folder.")
	i18n.Register(keyProjectDirectoryNotDirectory,
		"这个路径不是文件夹。请选择项目文件夹。",
		"This path is not a folder. Choose a project folder.")
	i18n.Register(keyProjectDirectoryRefused,
		"此目录不能作为 Project 目录。请选择另一个文件夹。",
		"This directory cannot host a Project. Choose another folder.")
	i18n.Register(keyProjectDirectoryRoot,
		"磁盘根目录不能作为 Project 目录，请选择具体的项目文件夹。",
		"A drive root cannot be a Project folder. Choose a specific project folder.")
	i18n.Register(keyProjectDirectoryHome,
		"用户主目录不能作为 Project 目录，请选择其中具体的项目文件夹。",
		"Your home folder cannot be a Project folder. Choose a specific project folder inside it.")
	i18n.Register(keyProjectDirectorySystemData,
		"系统配置目录（如 AppData、.config、.ssh）不能作为 Project 目录，请选择你的项目文件夹。",
		"System configuration folders cannot be Project folders. Choose your project folder.")
	i18n.Register(keyProjectDirectoryAppData,
		"这是 鲸屿 MyGo 自己的数据目录，不能作为 Project 目录，请选择你的项目文件夹。",
		"This is Whale Isle MyGo’s own data folder and cannot be a Project folder. Choose your project folder.")
	i18n.Register(keyProjectDirectoryInUse,
		"另一个 Project 已使用这个目录。请选择其他文件夹。",
		"Another Project already uses this directory. Choose a different folder.")
	i18n.Register(keyProjectDirectoryBusy,
		"请先停止后台任务，再更改这个 Project 目录。",
		"Stop background work before changing this Project directory.")
	i18n.Register(keyNoCredential,
		"未配置模型凭据。请在 设置 → 模型 里填写 API Key 后重试。",
		"No model credentials are set. Add an API key in Settings → Models, then try again.")
	// A rejection is the service answering, not the network failing: the status
	// is the one fact a person needs, and it is quoted inside the sentence so the
	// row never shows a bare HTTP_404 chip. A credential rejection, a rate limit
	// and a service fault each need a different next step.
	i18n.Register(keyRejectedRequest,
		"模型服务拒绝了这次请求（%s）。请检查模型名称与地址，或重试；连续失败可查看日志。",
		"The model service rejected this request (%s). Check the model name and address, or retry; if it keeps failing, check the log.")
	i18n.Register(keyRejectedAuth,
		"模型服务拒绝了这次请求（%s）：凭据无效或没有权限。请在 设置 → 模型 里检查 API Key 后重试。",
		"The model service rejected this request (%s): the credential is invalid or lacks permission. Check the API key in Settings → Models, then try again.")
	i18n.Register(keyRejectedRate,
		"模型服务拒绝了这次请求（%s）：请求太多，已被限流。请稍后重试；连续失败可查看日志。",
		"The model service rejected this request (%s): too many requests, so it was rate limited. Try again later; check the log if it keeps failing.")
	i18n.Register(keyRejectedServer,
		"模型服务这次出错了（%s）。请稍后重试；连续失败可查看日志。",
		"The model service failed this request (%s). Try again later; check the log if it keeps failing.")
	i18n.Register(keyUpdateHostMismatch,
		"新版本包含不兼容的 Host 内核版本或签名，当前客户端无法自动安装，请前往发布页手动下载安装包。",
		"This release bundles an incompatible Host runtime version or signature. Open the Releases page to download and install manually.")
	i18n.Register(keyUpdateRuntimeRequired,
		"当前环境尚未安装完整运行时，无法使用轻量更新包。请选择包含运行时的完整安装包，或前往发布页下载。",
		"The Host runtime is not installed yet, so a shell-only package cannot be used. Choose the full installer with runtime or download from Releases.")
	i18n.Register(keyUpdatePlatformUnsupported,
		"该安装包不适用于当前系统或处理器架构，请前往发布页选择对应平台的安装包。",
		"This installer does not match your OS or architecture. Open the Releases page to download a matching package.")
	i18n.Register(keyUpdateAlreadyInstalled,
		"该版本早于当前已安装版本，不允许自动降级安装。",
		"This release is older than the currently installed version and cannot be downgraded automatically.")
	i18n.Register(keyUpdateDeltaBaseMissing,
		"缺少本地基准安装包或文件不匹配，无法进行差量重建。请改为下载完整安装包。",
		"No matching local base installer is cached for delta reconstruction. Download the full installer instead.")
	i18n.Register(keyUpdateMirrorUnavailable,
		"当前选择的下载路线不包含该安装包的镜像地址，请切换到其他可用下载路线后重试。",
		"The selected download route does not carry a mirror for this package. Switch to another download route and try again.")
	i18n.Register(keyUpdateMetadataInvalid,
		"该版本的发布清单信息不完整或校验失败，当前无法自动安装，请前往发布页查看或手动下载。",
		"The release metadata or checksum verification is invalid for automatic installation. Open the Releases page to download manually.")
	i18n.Register(keyWorkspaceFSInvalidPath,
		"名称或路径格式无效，请勿包含路径穿越、非法字符或末尾点号与空格。",
		"Invalid name or path. Avoid parent traversal, illegal characters, or trailing dots and spaces.")
	i18n.Register(keyWorkspaceFSGitMetadata,
		"不允许修改、重命名或删除 .git 目录及其内容。",
		"Creating, renaming, or deleting .git metadata is not allowed.")
	i18n.Register(keyWorkspaceFSRootTarget,
		"不能重命名或删除工作区根目录本身。",
		"The workspace root directory cannot be renamed or deleted.")
	i18n.Register(keyWorkspaceFSRootChanged,
		"工作区目录已发生变化，请刷新文件树后重试。",
		"The workspace directory changed on disk. Refresh the file tree and try again.")
	i18n.Register(keyWorkspaceFSAlreadyExists,
		"目标位置已存在同名文件或文件夹，请更换名称。",
		"A file or folder with that name already exists. Choose a different name.")
	i18n.Register(keyWorkspaceFSSymlinkEscape,
		"目标路径跨越了符号链接或超出工作区边界，操作已拒绝。",
		"The target crosses a symlink or leaves the workspace boundary, so the operation was refused.")
	i18n.Register(keyWorkspaceFSRenameIntoSelf,
		"不能将文件夹重命名或移动到其自身内部。",
		"A folder cannot be renamed or moved into itself.")
	i18n.Register(keyHostTerminalInputTooLarge,
		"代码片段超出 Host 终端单次输入大小上限，已取消发送。",
		"This code snippet exceeds the Host terminal input size limit, so it was not sent.")
	i18n.Register(keyHostTerminalUnavailable,
		"Host 终端尚未就绪或连接已断开，请打开终端后重试。",
		"The Host terminal is not ready or disconnected. Open the terminal and try again.")
}

// codeCauses maps the Host's stable failure codes onto causes, so one cause does
// not depend on which provider route happens to be configured: the code is the
// Host's own classification, and the message beside it is written per route.
var codeCauses = map[string]Cause{
	"MISSING_CREDENTIAL": CauseMissingCredential,
	"MISSING_API_KEY":    CauseMissingCredential,
	"NO_API_KEY":         CauseMissingCredential,
	"NO_CREDENTIAL":      CauseMissingCredential,
	"REVERT_CONFLICT":    CauseRevertConflict,

	"PATH_NOT_FOUND":                    CauseProjectPathNotFound,
	"PATH_REQUIRED":                     CauseProjectPathRequired,
	"INVALID_PATH":                      CauseProjectInvalidPath,
	"PATH_OUTSIDE_PROJECT_SCOPE":        CauseProjectPathOutsideScope,
	"DESKTOP_BRIDGE_UNAVAILABLE":        CauseDesktopBridgeUnavailable,
	"PROJECT_NOT_FOUND":                 CauseProjectNotFound,
	"PROJECT_ARCHIVED":                  CauseProjectArchived,
	"TASK_NOT_FOUND":                    CauseProjectTaskNotFound,
	"TASK_ALREADY_RUNNING":              CauseProjectTaskAlreadyRunning,
	"TOO_MANY_TASKS":                    CauseProjectTooManyTasks,
	"WORKSPACE_REGISTRY_UNAVAILABLE":    CauseProjectSessionUnavailable,
	"SESSION_CONTROLLER_UNAVAILABLE":    CauseProjectSessionUnavailable,
	"COORDINATOR_SESSION_CREATE_FAILED": CauseProjectCoordinatorCreateFailed,
	"MEMORY_FILE_NOT_FOUND":             CauseProjectMemoryNotFound,
	"MEMORY_INDEX_NOT_FOUND":            CauseProjectMemoryNotFound,
	"REFERENCE_NOT_FOUND":               CauseProjectReferenceNotFound,
	"BODY_TOO_LARGE":                    CauseProjectBodyTooLarge,
	// These stable envelopes carry no more specific cause, but still must become
	// the ordinary localized failure sentence instead of surviving as codes.
	"PROJECT_UNREADABLE": CauseUnknown,
	"INVALID_JSON":       CauseUnknown,
	"METHOD_NOT_ALLOWED": CauseUnknown,
	"NOT_FOUND":          CauseUnknown,

	"PROJECT_DIRECTORY_UPDATE_UNAVAILABLE": CauseProjectDirectoryUpdateUnavailable,
	"PROJECT_DIRECTORY_NOT_READY":          CauseProjectDirectoryNotReady,
	"DIRECTORY_NOT_DIRECTORY":              CauseProjectDirectoryNotDirectory,
	"DIRECTORY_REFUSED":                    CauseProjectDirectoryRefused,
	"DIRECTORY_ROOT":                       CauseProjectDirectoryRoot,
	"DIRECTORY_HOME":                       CauseProjectDirectoryHome,
	"DIRECTORY_SYSTEM_DATA":                CauseProjectDirectorySystemData,
	"DIRECTORY_APP_DATA":                   CauseProjectDirectoryAppData,
	"DIRECTORY_IN_USE":                     CauseProjectDirectoryInUse,
	"DIRECTORY_BUSY":                       CauseProjectDirectoryBusy,
	"DIRECTORY_MISSING":                    CauseProjectDirectoryMissing,

	"UPDATE_HOST_MISMATCH":        CauseUpdateHostMismatch,
	"UPDATE_RUNTIME_REQUIRED":     CauseUpdateRuntimeRequired,
	"UPDATE_PLATFORM_UNSUPPORTED": CauseUpdatePlatformUnsupported,
	"UPDATE_ALREADY_INSTALLED":    CauseUpdateAlreadyInstalled,
	"UPDATE_DELTA_BASE_MISSING":   CauseUpdateDeltaBaseMissing,
	"UPDATE_MIRROR_UNAVAILABLE":   CauseUpdateMirrorUnavailable,
	"UPDATE_METADATA_INVALID":     CauseUpdateMetadataInvalid,

	"WORKSPACE_FS_INVALID_PATH":     CauseWorkspaceFSInvalidPath,
	"WORKSPACE_FS_GIT_METADATA":     CauseWorkspaceFSGitMetadata,
	"WORKSPACE_FS_ROOT_TARGET":      CauseWorkspaceFSRootTarget,
	"WORKSPACE_FS_ROOT_CHANGED":     CauseWorkspaceFSRootChanged,
	"WORKSPACE_FS_ALREADY_EXISTS":   CauseWorkspaceFSAlreadyExists,
	"WORKSPACE_FS_NOT_FOUND":        CauseNotFound,
	"WORKSPACE_FS_SYMLINK_ESCAPE":   CauseWorkspaceFSSymlinkEscape,
	"WORKSPACE_FS_RENAME_INTO_SELF": CauseWorkspaceFSRenameIntoSelf,
	"WORKSPACE_FS_PERMISSION":       CausePermission,
	"HOST_TERMINAL_INPUT_TOO_LARGE": CauseHostTerminalInputTooLarge,
	"HOST_TERMINAL_UNAVAILABLE":     CauseHostTerminalUnavailable,
}

// CodedError is implemented by typed domain errors that expose a stable
// machine failure code for errcopy and state.FaultOf without coupling packages.
type CodedError interface {
	ErrCopyCode() string
}

// failureCodeShape is the machine-code shape Hosts use for stable failures
// (`path_not_found`, `MISSING_CREDENTIAL`). It deliberately requires a
// separator so ordinary one-word status text such as "stopped" is not treated
// as a code.
var failureCodeShape = regexp.MustCompile(`^[A-Za-z0-9]+(?:[_-][A-Za-z0-9]+)+$`)

// FailureCode returns the normalized stable failure code when text is exactly
// a machine code, or "" when it is prose. Project surfaces use this to keep an
// already-authored human sentence intact while still localizing bare codes.
func FailureCode(text string) string {
	text = strings.TrimSpace(text)
	if !failureCodeShape.MatchString(text) {
		return ""
	}
	return strings.ToUpper(text)
}

// ClassifyCode reports which family a failure belongs to, preferring the Host's
// stable code and falling back to the message for carriers that keep only text.
func ClassifyCode(code, raw string) Cause {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		code = FailureCode(raw)
	}
	if cause, ok := codeCauses[code]; ok {
		return cause
	}
	return classifyText(raw)
}

// providerEnvelope is the shape of a provider route's own failure text, the
// string the Host builds for its logs: `llm-<route>: …`. It is never copy, so a
// surface that paints a string it did not compose can ask before showing it.
var providerEnvelope = regexp.MustCompile(`(?i)^\s*llm-[a-z0-9._-]+\s*:`)

// ProviderEnvelope reports whether raw is a provider route's failure text
// rather than something written for a person.
func ProviderEnvelope(raw string) bool {
	return providerEnvelope.MatchString(raw)
}

// Classify reports which family err belongs to. Typed carriers from
// internal/dsh answer first; the message text is only the fallback for
// errors that carry no structure.
func Classify(err error) Cause {
	if err == nil {
		return CauseUnknown
	}
	switch {
	case errors.Is(err, context.Canceled):
		return CauseCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return CauseTimeout
	}
	var transport *dsh.TransportError
	if errors.As(err, &transport) {
		var ne net.Error
		if errors.As(transport.Err, &ne) && ne.Timeout() {
			return CauseTimeout
		}
		return CauseNetwork
	}
	if errors.Is(err, dsh.ErrEndpointNotReady) {
		// The Host answered that a lazy service is still activating; the
		// honest next step is the retry the timeout sentence offers.
		return CauseTimeout
	}
	var pluginHTTP *pluginrpc.HTTPError
	if errors.As(err, &pluginHTTP) {
		if pluginHTTP.StatusCode == 404 || pluginHTTP.StatusCode == 405 {
			return CausePluginUnavailable
		}
		return CauseUnknown
	}
	var pluginRPC *pluginrpc.RPCError
	if errors.As(err, &pluginRPC) {
		if cause, ok := codeCauses[strings.ToUpper(strings.TrimSpace(pluginRPC.Code))]; ok {
			return cause
		}
	}
	var rpcErr *dsh.Error
	if errors.As(err, &rpcErr) {
		if cause, ok := codeCauses[strings.ToUpper(strings.TrimSpace(rpcErr.Code))]; ok {
			return cause
		}
	}
	var coded CodedError
	if errors.As(err, &coded) {
		if cause, ok := codeCauses[strings.ToUpper(strings.TrimSpace(coded.ErrCopyCode()))]; ok {
			return cause
		}
	}
	if cause, ok := codeCauses[FailureCode(err.Error())]; ok {
		return cause
	}
	return classifyText(err.Error())
}

func classifyText(raw string) Cause {
	for _, entry := range causes {
		if entry.pattern.MatchString(raw) {
			return entry.cause
		}
	}
	return CauseUnknown
}

// Sentence returns the localized sentence for err, or "" when err is nil or
// carries no text.
func Sentence(err error) string {
	if err == nil {
		return ""
	}
	var pluginRPC *pluginrpc.RPCError
	if errors.As(err, &pluginRPC) {
		if cause, ok := codeCauses[strings.ToUpper(strings.TrimSpace(pluginRPC.Code))]; ok {
			return sentenceFor(cause, err.Error())
		}
	}
	var rpcErr *dsh.Error
	if errors.As(err, &rpcErr) {
		if cause, ok := codeCauses[strings.ToUpper(strings.TrimSpace(rpcErr.Code))]; ok {
			return sentenceFor(cause, err.Error())
		}
		if status, ok := HTTPStatus(rpcErr.Code, ""); ok {
			return rejectedSentence(status)
		}
	}
	if cause := Classify(err); cause != CauseUnknown {
		return sentenceFor(cause, err.Error())
	}
	var httpErr *dsh.HTTPError
	if errors.As(err, &httpErr) && httpErr.Status >= 400 && httpErr.Status < 600 {
		return rejectedSentence(fmt.Sprintf("%d", httpErr.Status))
	}
	if status, ok := HTTPStatus("", err.Error()); ok {
		return rejectedSentence(status)
	}
	return SentenceText(err.Error())
}

// SentenceText is Sentence for a carrier that only kept the message.
func SentenceText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if cause, ok := codeCauses[FailureCode(raw)]; ok {
		return sentenceFor(cause, raw)
	}
	return sentenceFor(classifyText(raw), raw)
}

// SentenceFor is SentenceText for a carrier that also kept the Host's stable
// code, which names the cause even when the message is written per route or left
// out entirely.
func SentenceFor(code, raw string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		code = FailureCode(raw)
	}
	if cause, ok := codeCauses[code]; ok {
		return sentenceFor(cause, raw)
	}
	if status, ok := HTTPStatus(code, raw); ok {
		return rejectedSentence(status)
	}
	if strings.TrimSpace(raw) == "" {
		if code != "" {
			return i18n.T(keyUnknown)
		}
		return ""
	}
	return sentenceFor(classifyText(raw), raw)
}

// CauseSentenceIn renders the sentence for an already-classified failure in
// the given locale ("" uses the active catalog). The stable code still wins
// over the cause, matching SentenceFor's order: a carrier that kept only the
// classification reproduces the same sentence.
func CauseSentenceIn(locale string, cause Cause, code string) string {
	if c, ok := codeCauses[strings.ToUpper(strings.TrimSpace(code))]; ok {
		cause = c
	}
	if status, ok := HTTPStatus(code, ""); ok {
		return rejectedSentenceIn(locale, status)
	}
	return lookupT(locale, keyFor(cause))
}

func lookupT(locale, key string) string {
	if locale == "" {
		return i18n.T(key)
	}
	return i18n.Lookup(locale, key)
}

func sentenceFor(cause Cause, raw string) string {
	if cause == CauseRuntimeExited {
		if match := exitCode.FindStringSubmatch(raw); match != nil {
			return fmt.Sprintf(i18n.T(keyRuntimeExitCode), match[1])
		}
	}
	return i18n.T(keyFor(cause))
}

// httpStatus is the status a Host writes into a failure code or message:
// HTTP_404, HTTP 429. It is a code, not a sentence, so a surface that shows the
// status quotes it inside one.
var httpStatus = regexp.MustCompile(`(?i)\bHTTP[_ ](\d{3})\b`)

// pluginRPCHTTP identifies local Host plugin control-plane HTTP errors so they
// are never misclassified as upstream LLM model-service HTTP rejections.
var pluginRPCHTTP = regexp.MustCompile(`(?i)\bpluginrpc:\s*HTTP\s+(\d{3})\b`)

// HTTPStatus reports the status a failure carries, preferring the stable code
// over the message, so a caller can tell a rejection from a transport failure.
func HTTPStatus(code, raw string) (string, bool) {
	if match := httpStatus.FindStringSubmatch(code); match != nil {
		return match[1], true
	}
	if pluginRPCHTTP.MatchString(raw) {
		return "", false
	}
	if match := httpStatus.FindStringSubmatch(raw); match != nil {
		return match[1], true
	}
	return "", false
}

// rejectedSentence picks the next step the status calls for.
func rejectedSentence(status string) string {
	return rejectedSentenceIn("", status)
}

func rejectedSentenceIn(locale, status string) string {
	switch {
	case status == "401" || status == "403":
		return fmt.Sprintf(lookupT(locale, keyRejectedAuth), status)
	case status == "429":
		return fmt.Sprintf(lookupT(locale, keyRejectedRate), status)
	case strings.HasPrefix(status, "5"):
		return fmt.Sprintf(lookupT(locale, keyRejectedServer), status)
	default:
		return fmt.Sprintf(lookupT(locale, keyRejectedRequest), status)
	}
}

func hasKnownCause(err error) bool {
	if err == nil {
		return false
	}
	if Classify(err) != CauseUnknown {
		return true
	}
	var httpErr *dsh.HTTPError
	if errors.As(err, &httpErr) && httpErr.Status >= 400 && httpErr.Status < 600 {
		return true
	}
	var rpcErr *dsh.Error
	if errors.As(err, &rpcErr) {
		if _, ok := HTTPStatus(rpcErr.Code, ""); ok {
			return true
		}
	}
	_, ok := HTTPStatus("", err.Error())
	return ok
}

// Under puts the caller's own description of what stopped in front of the
// cause, so a person sees which action failed as well as why.
func Under(lead string, err error) string {
	lead = strings.TrimRight(strings.TrimSpace(lead), ":：")
	if err == nil {
		return lead
	}
	// An unclassified failure has nothing to name, so the caller's action is the
	// subject of the sentence rather than a prefix on "an operation failed".
	if !hasKnownCause(err) {
		return underUnknown(lead, err)
	}
	sentence := Sentence(err)
	switch {
	case lead == "":
		return sentence
	case sentence == "":
		return lead
	default:
		return lead + i18n.T(keySeparator) + sentence
	}
}

// UnderText is Under for a carrier that only kept the message.
func UnderText(lead, raw string) string {
	if strings.TrimSpace(raw) == "" {
		return strings.TrimRight(strings.TrimSpace(lead), ":：")
	}
	return Under(lead, errors.New(raw))
}

func underUnknown(lead string, err error) string {
	if lead == "" {
		return Sentence(err)
	}
	return i18n.Pick(lead+"没有完成。请重试；若仍然失败，请查看日志。",
		lead+" did not finish. Try again; if it keeps failing, check the log.")
}

func keyFor(cause Cause) string {
	switch cause {
	case CauseInterfaceInvalid:
		return keyInterfaceBad
	case CauseInterfaceTooLarge:
		return keyInterfaceBig
	case CauseCancelled:
		return keyCancelled
	case CauseTimeout:
		return keyTimeout
	case CauseNetwork:
		return keyNetwork
	case CauseDiskFull:
		return keyDiskFull
	case CauseReadOnly:
		return keyReadOnly
	case CausePermission:
		return keyPermission
	case CauseConflict:
		return keyConflict
	case CauseNotFound:
		return keyNotFound
	case CauseExited:
		return keyExited
	case CauseRuntimeExited:
		return keyRuntimeExited
	case CauseKilled:
		return keyKilled
	case CauseRuntimeMissing:
		return keyRuntimeMissing
	case CauseRuntimeMismatch:
		return keyRuntimeMismatch
	case CausePortInUse:
		return keyPortInUse
	case CausePageStopped:
		return keyPageStopped
	case CauseRevertConflict:
		return keyRevertConflict
	case CauseMissingCredential:
		return keyNoCredential
	case CausePluginUnavailable:
		return keyPluginUnavailable
	case CauseProjectPathNotFound:
		return keyProjectPathNotFound
	case CauseProjectPathRequired:
		return keyProjectPathRequired
	case CauseProjectInvalidPath:
		return keyProjectInvalidPath
	case CauseProjectPathOutsideScope:
		return keyProjectPathOutsideScope
	case CauseDesktopBridgeUnavailable:
		return keyDesktopBridgeUnavailable
	case CauseProjectNotFound:
		return keyProjectNotFound
	case CauseProjectArchived:
		return keyProjectArchived
	case CauseProjectTaskNotFound:
		return keyProjectTaskNotFound
	case CauseProjectTaskAlreadyRunning:
		return keyProjectTaskAlreadyRunning
	case CauseProjectTooManyTasks:
		return keyProjectTooManyTasks
	case CauseProjectSessionUnavailable:
		return keyProjectSessionUnavailable
	case CauseProjectCoordinatorCreateFailed:
		return keyProjectCoordinatorCreateFail
	case CauseProjectMemoryNotFound:
		return keyProjectMemoryNotFound
	case CauseProjectReferenceNotFound:
		return keyProjectReferenceNotFound
	case CauseProjectBodyTooLarge:
		return keyProjectBodyTooLarge
	case CauseProjectDirectoryUpdateUnavailable:
		return keyProjectDirectoryUpdateUnavailable
	case CauseProjectDirectoryNotReady:
		return keyProjectDirectoryNotReady
	case CauseProjectDirectoryMissing:
		return keyProjectDirectoryMissing
	case CauseProjectDirectoryNotDirectory:
		return keyProjectDirectoryNotDirectory
	case CauseProjectDirectoryRefused:
		return keyProjectDirectoryRefused
	case CauseProjectDirectoryRoot:
		return keyProjectDirectoryRoot
	case CauseProjectDirectoryHome:
		return keyProjectDirectoryHome
	case CauseProjectDirectorySystemData:
		return keyProjectDirectorySystemData
	case CauseProjectDirectoryAppData:
		return keyProjectDirectoryAppData
	case CauseProjectDirectoryInUse:
		return keyProjectDirectoryInUse
	case CauseProjectDirectoryBusy:
		return keyProjectDirectoryBusy
	case CauseUpdateHostMismatch:
		return keyUpdateHostMismatch
	case CauseUpdateRuntimeRequired:
		return keyUpdateRuntimeRequired
	case CauseUpdatePlatformUnsupported:
		return keyUpdatePlatformUnsupported
	case CauseUpdateAlreadyInstalled:
		return keyUpdateAlreadyInstalled
	case CauseUpdateDeltaBaseMissing:
		return keyUpdateDeltaBaseMissing
	case CauseUpdateMirrorUnavailable:
		return keyUpdateMirrorUnavailable
	case CauseUpdateMetadataInvalid:
		return keyUpdateMetadataInvalid
	case CauseWorkspaceFSInvalidPath:
		return keyWorkspaceFSInvalidPath
	case CauseWorkspaceFSGitMetadata:
		return keyWorkspaceFSGitMetadata
	case CauseWorkspaceFSRootTarget:
		return keyWorkspaceFSRootTarget
	case CauseWorkspaceFSRootChanged:
		return keyWorkspaceFSRootChanged
	case CauseWorkspaceFSAlreadyExists:
		return keyWorkspaceFSAlreadyExists
	case CauseWorkspaceFSSymlinkEscape:
		return keyWorkspaceFSSymlinkEscape
	case CauseWorkspaceFSRenameIntoSelf:
		return keyWorkspaceFSRenameIntoSelf
	case CauseHostTerminalInputTooLarge:
		return keyHostTerminalInputTooLarge
	case CauseHostTerminalUnavailable:
		return keyHostTerminalUnavailable
	default:
		return keyUnknown
	}
}
