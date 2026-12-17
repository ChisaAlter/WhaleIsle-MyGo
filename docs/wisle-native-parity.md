# Wisle → MyGo 原生功能对照与验收（草案）

> 当前状态与验收证据以三份台账为准：[桌面工作流](wisle-parity-desktop-checklist.md)、[Host 与设置](wisle-parity-host-checklist.md)、[发行与平台](wisle-parity-release-checklist.md)，快照之后的增量见 [增量对标台账](wisle-parity-delta-20261217.md)。以下保留为此前轮次记录。

仅记录已追到入口或有可重复证据的功能。参考：独立 Wisle 源码快照 `e06b372c7ecfbb69d0d2b15990ebff73658fb271`。目标：MyGo `e6ab1feb` 加 `codex/wisle-native-parity` 隔离工作树中的既有 WIP 和本轮改动。参考快照并非可运行的安装包。原生同等操作不要求照搬 Web 插件、布局或样式。

## 已落地的原生操作

下表是独立工作树里的实现与夹具证据，不是发布验收。Wisle 的源码、测试记录和已运行夹具应分开理解；其中 Web、桌面、移动端不是同一个宿主。

| 用户操作 | Wisle 证据 | MyGo 实现和验证边界 |
| --- | --- | --- |
| 会话搜索 | `vendor/deepseek-harness/packages/api/session-controller/tests/session-search.host.spec.ts:101–113` 核对 Host 内容搜索可见范围。 | `internal/ui/sidebar/session_search_match.go`：本地现有会话可按完整 ID、ID 片段和标题／工作区分词子序列查找。排序变化保留原会话焦点，不放宽归档、归属或既有 Host 结果过滤。两个搜索夹具覆盖排序和焦点，不代表跨页全文搜索。 |
| 普通会话标签 | Wisle `vendor/deepseek-harness/packages/client/ui-workspace/src/client/SessionTabBar.tsx` 与 `session-tab-bar.client.spec.tsx`。 | MyGo 在相同可验证 Host／工作区内保留、打开、切换、关闭和重开普通会话标签，关闭不归档；关最后一个不误选到别处。重启恢复标签列表，不自动打开会话；过期 Host、归属冲突与归档会话不获动作。`TestWorkspaceConversationTab*` 与 `TestWorkspaceTabPreferences*` 夹具通过：键盘、关闭回焦、700 DIP，及 240 DIP 中文紧凑菜单。未验系统 IME、普通桌面和平台矩阵。 |
| Project 需求线程筛选 | `vendor/dsh-project/client/client.js:3336–3361,6204–6238` 有可达的任务搜索和 Project 插槽。 | `internal/ui/projects/observer.go`、`request_filter.go`：仅按当前已加载需求的标题／目标筛选，界面说明范围，不发新请求，不改变翻页、阅读顺序或原滚动位置。`TestObserverFiltersLoadedRequirementsAndPreservesReadingContext` 双语通过；未对齐全项目跨页检索。 |
| Project 要求归档／恢复回执 | Wisle 的任务、资料与工作树直写属于另外的 Host 接口，见下方合同。 | 在 MyGo 已支持的要求卡操作中，仅接受当前要求 ID 及明确方向的 Host 回执。回执缺失、对象错配或方向相反时保留「未确认」，只重新读取列表，不重发写入。动作绑定渲染时的 Host／Project／导航世代；没有新增删除、成员写入或发送入口。 |
| Diff 引用进草稿 | `vendor/deepseek-harness/packages/client/ui-diff/src/client/draft.ts:25–40` 把差异批注追加进指定会话。 | `internal/ui/diffsurface/draft_reference.go`：统一／分栏视图可点 `+` 引用单行、Shift 选同片段同侧范围；区分旧／新路径与重命名，保留原草稿并不自动发送。真实临时 Git 仓库加原生视图夹具通过；引用不是暂存。 |
| Diff 单块暂存／取消暂存 | Wisle `vendor/deepseek-harness/packages/client/ui-diff/src/client/DiffPanel.tsx:63–68` 与 `hunk-patch.ts` 明确把逐块操作和引用分开。 | MyGo 仅在明确的 Staged / Unstaged 页，对同路径已追踪普通文本的一块提供原生核对／显式确认；不会编辑工作区文件。`TestReviewedHunk*` 在真实临时 Git 仓库验证一次暂存及逆操作、保持其它暂存／未暂存内容、拒绝过期索引或工作区；`TestHunkControlsRequireExactScopeAndExplicitConfirmation` 原生控件夹具通过。未操作用户仓库。 |
| 工具栏地址编辑 | `vendor/deepseek-harness/packages/client/ui-sidebar-browser/src/client/view/BrowserBody.tsx:40–118` 连接地址草稿与导航提交。 | `internal/ui/browserpreview/address_editor.go`：首次焦点全选；异步导航不吞正在编辑的地址；Esc 恢复当前地址不导航，Enter 只交付一次。`TestBrowserAddressFocusEscapeAndSubmitOwnership` 验证控件与调用，不代表 WebView2 实机焦点交接已通过。 |
| 浏览器页面开新标签 | Wisle `src/main/browser-guests.js:116` 接管来宾开窗。 | MyGo `internal/desktop/webview/host.go`、`browser_guest_policy.go`、`internal/ui/browserpreview/browser_guest.go` 只接受符合预览边界的地址，在原工作台容器中新开独立标签；不把来宾窗口切成系统外开，也不允许来宾页进入本机应用控制地址。Windows 真实 MyGo＋WebView2、私有 profile 和自建回环页验证 `/alpha` 发起 `window.open('/beta')` 后原标签仍在、新标签在同隔离容器加载；下载取消仅用合成事件，未实测表单 POST、非顶层资源行为或其它 OS。 |
| 终端中打开选中目标 | Wisle `vendor/deepseek-harness/packages/client/ui-user-terminal/src/client/links.ts:181–199` 区分本机预览与外链。 | MyGo `internal/ui/frame/workspace_terminal_preview.go`、`host_terminal.go`、`cmd/whaleisle/terminal_target.go` 将合规回环地址送到发起会话所属 Browser dock 的新标签，路径走原文件授权，外链仍走显式系统入口；过期 pane 或对话不会旁开到当前会话。`workspace_focus_regression_test.go`、`TestTerminalSelectionTarget` 验正／过期 dock 与分流；未开真实外链。 |
| 批量缩排与键盘 | Wisle `vendor/deepseek-harness/packages/client/ui-files/src/client/CodeEditorSurface.tsx:405–420` 接 Tab／Shift-Tab 和 Enter。 | MyGo `internal/ui/files/wrap.go`、`third_party/mygo/ui/code_indent.go` 用编辑器原生输入状态处理选择区、多行缩排／反缩排、继承 Enter 缩排和撤销，保留键盘离开途径。`source_buffer_test.go` 原生组件夹具覆盖中文与整组动作，未验物理 IME。 |
| 轨迹自动换行偏好 | 参考轨迹区从对话投影取请求及阶段（`vendor/deepseek-harness/packages/client/ui-conversation/src/client/contract/request-inspection.ts:75,178`）；不复制布局。 | MyGo `internal/ui/chat/trajectory_line_wrap.go`、`cmd/whaleisle/shell_parity_bindings.go` 在轨迹控件上切换、按原生偏好持久化。`trajectory_line_wrap_test.go` 点击控件并重新打开临时配置；不是在线保存或多客户端同步。 |
| 子会话历史恢复 | 普通会话与子会话归属分开，未把参考网页的当前打开状态直接反序列化。 | MyGo `internal/ui/frame/workspace_subagent_checkpoint.go` 与 `workspace_subagent_conversation.go` 只保留旧布局的生效命名空间和已核对的子会话地址，不恢复草稿、旧令牌或发送权限；重开必须用新鲜父子目录核验。已跑 `TestRestoredAgentReader*` 和现有子会话原生生命周期夹具；没有真实 Host 重启及历史流的端到端证明。 |
| 模型目录顺序 | `vendor/deepseek-harness/packages/client/ui-settings-models/tests/model-order.client.spec.tsx:74–128` 覆盖供应商内行身份、展开草稿、拖拽和键盘。 | `internal/ui/settings/model_catalog_order.go`：相同供应商的完整模型记录随行移动，展开内容和焦点保持；Save 提交有序数组，取消不写入，切换所有者不能迟写。`TestOrderedModelCatalog*` 覆盖原生控件和模拟保存；未访问真实供应商。 |
| 设置描述加载 | 本轮在既有 Host 设置文档入口上做原生行为补齐，未添加新的外部编辑器或服务。 | `internal/store/settings/document.go` 保证同一 Host 世代的并发打开共用一次请求；界面显示加载、内联本地化故障和重试，拒绝旧世代结果。`TestOpenSettingsDocument*`、`TestSettingsDocumentHeaderShowsPendingAndFailedOpens` 通过；私有真实 MyGo/D3D11 窗口使用合成 Host，验证待处理只发一次和失败后重试。 |
| 指定供应商模型连接诊断 | Wisle `models-settings-recovery.e2e.ts:58–79` 核实一个供应商失败不挡健康项；静态发现本身不能证明连通。 | MyGo `internal/desktop/providerdiscovery/connection.go` 与 `internal/ui/settings/model_connection.go` 单独的诊断只在显式点击后，用当前临时输入密钥请求 OpenAI、Anthropic 或 DeepSeek 的匹配官方 HTTPS 模型接口，显示耗时和返回，不接受任意网关、不使用代理且不追随跳转；不修改或保存模型编辑内容。`TestOfficialConnectionChecksOnlyExplicitHTTPSContract` 和 `TestModelListDiscoveryFetchTriggerAndCancel` 通过，只走合成传输，未验证真实账号或网络。 |
| 已安装插件详情的说明 | Wisle 的插件入口见 `vendor/deepseek-harness/packages/client/ui-plugin-manager/src/client/index.ts:98–111`。 | MyGo 原生详情显示当前 Host 已披露的本地多行元数据说明，只作为文字；不读路径、不打开链接、不请求远程详情、不获取 README。`TestInstalledPluginDescriptionUsesOnlyInertManifestMetadata`、`TestInstalledDescriptionBoundPreservesLinesAndUnicode` 通过。不是完整包 README 对齐。 |
| 本机已安装插件 README | 参考插件详情从注册的插件管理器进入，不能将联网详情当成本地文档。 | MyGo 本轮明确点击才读取已绑定的 Windows 本机 Host profile 中匹配插件名／版本的固定 README，作为惰性文字；本机卷、实际目录和文件均设有边界，不经 CDN 兜底，不给任意路径、外链或远程 Host 调用。扩充 `TestInstalledPluginDescriptionUsesOnlyInertManifestMetadata` 以临时 profile 走原生界面及缺包路径；PNPM 链接另有边界检查但未实测，随附包、远程包和其它 OS 未覆盖。 |
| 官方插件推荐审阅 | 随附 rc.5 `experimental/plugin-recommendations/lib/index.js:184–213`、`experimental/action-cards/lib/index.js:40,93–119` 发出持久提议及受限动作；`boot/plugin-manager/lib/index.js:23–44,2097–2115` 给出详情读取合同。 | MyGo `internal/store/session/plugin_recommendation.go`、`internal/ui/chat/plugin_recommendation.go` 仅接纳当前根对话已落盘的结构化提议，只有点开审阅才发一次详情读取；过期／不同归属不动作，卡片不启用或安装。`TestOfficialPluginRecommendationIsAnExplicitCurrentSessionRead` 合成夹具通过；未连接市场、真实 Host 或网络。 |
| 后台审批提醒 | Wisle `src/main/approval-monitor/state.js:187–200`、`wire.js:259–260`、`index.js:259–275` 维护后台状态和权限。 | MyGo General 有默认关闭的本机开关；后台仅对当前匹配的普通顶层会话的工具批准或结构化计划提醒，通知无正文或锁屏动作，点开仅回到已有应用内审批卡，不作答。 `cmd/whaleisle/approval_notifications.go`、`system_notifications_activation.go` 与 `internal/ui/frame/approval_review_navigation.go` 核验 Host／会话／交付，旧通知不跳当前默认会话。复用 `TestSystemToastPayloadStrictSchema` 的 native Tester 与合成 Presenter 验开关持久、去重、前台／未授权抑制、失效和点击零答复；未触真实 OS 通知或锁屏，不等同 Wisle 浮窗答复、托盘计数或权限提问。 |
| 自动化新建与推荐 | `vendor/deepseek-harness/packages/client/ui-schedule/src/client/index.ts:218–241`：新建和推荐预填会话。 | `internal/ui/schedule/recommendations.go` 和 `cmd/whaleisle/workspace_session_open.go`：真正空目录显示 8 个模板，搜索／筛选／离线不误显示；只预填当前归属的新会话草稿，不提交消息、创建任务或开始调度。见下方定向验收。 |
| 手工新建自动化、切换目标和立即运行 | 参考 `vendor/deepseek-harness/packages/client/ui-schedule/src/client` 区分规则、投递对象和运行记录。 | MyGo `internal/ui/schedule/operations.go`、`destination.go` 与 `internal/store/schedule/operations.go` 用已核验 Host 的创建、编辑、暂停／恢复和运行合同；本机新会话目标只接受同一 Host 已登记工作区，能换为已存在会话，记录链接还要匹配该 Host。立即运行默认取消，新鲜确认后读回投递，不把投递当作执行完成。唯一新增 `TestNativeManagedTaskLifecycle` 用合成 Host 走真正原生控件，覆盖上述操作、旧版快照拒写和运行记录链接；未触真实任务／消息。 |

## 保留 MyGo 的行为

- **原生壳与共享控件**：普通工作台不引入 Electron，不常驻 WebView2；兼容浏览器在明确打开后才存在，关闭销毁。COSS 原语及共享主题、语义色和焦点约定见 [原生界面一致性契约](native-ui-design-contract.md)，不为某个界面复制另一套主题。
- **工作台本机服务**：`internal/ui/browserpreview/local_servers.go` 保留用户显式入口、验证过的回环服务和当前工作区归属约束；不把外部主机，或已经切走的工作区结果，带入此入口。
- **Project / Host 归属**：`internal/ui/projects/workspace_scope.go`、`internal/app/project/flow.go`、`cmd/whaleisle/workspace_session_open.go` 和本地配置保存路径守住会话、根目录、Host 世代和未发送草稿，不复制其它宿主的全局快捷写入模式。
- **更新可信性**：`internal/desktop/update/native_catalog_signature.go` 验证固定公钥对应的目录签名；记录发布流程见 [更新目录验证](update-catalog-authentication.md)。本轮新增[发行制品与验收合同](../scripts/RELEASE-ACCEPTANCE.md)：候选和人工验收限同仓、同源码提交和构建尝试；Windows 干净安装与旧版升级分开留证，stage 归档保留相对链接；macOS 要求最终 Apple 已签 DMG 包内实际桌面程序离线报告公钥集合摘要、有效版本、干净提交和匹配构建编号。「设置 → 通用 → 更新偏好与卸载」可为更新器选系统／环境或保存无凭据的手工 HTTP 主机及端口；`WHALEISLE_UPDATE_PROXY` 优先，失败不回落直连，也不改变组件、浏览器或模型流量。原生入口到临时配置、离线路由优先级两条定向用例通过；未连接真实代理。无已核验默认 CNB 地址。合成公钥下实际编译桌面壳的离线入口核对与三个既有 Node、一个 Go 用例、脚本语法通过；CI、真实安装／升级、Apple 签发、目录签发和发布均未执行。

## 已追踪的附属功能

| 区域 | Wisle 入口／证据 | MyGo 入口与目前结论 |
| --- | --- | --- |
| 自动化 | `vendor/deepseek-harness/packages/client/ui-schedule/src/client/index.ts:218–241`、`ScheduleRecommendations.tsx`：新建与推荐打开会话并预填。 | `internal/ui/schedule/presentation.go`、`recommendations.go` → `cmd/whaleisle/schedule_navigation.go`、`workspace_session_open.go`。已有目录、筛选、编辑和记录；本轮补充原生推荐和预填。 |
| 已有自动化规则／派发边界 | 随附 Host `schedule/edit` 原子核对保存版本。 | 立即运行的实际 Host 接口仅接受任务 ID；`internal/store/schedule/operations.go:268–289` 在客户端按保存的规则／目标做最新预检，不宣称 Host 接收旧显示版本或具有服务端 CAS。没有所属会话的 `new` 任务不开放单项删除；完整月度和进阶 RRULE 编辑另列。 |
| 已结束自动化 | Wisle `ui-schedule/src/client/index.ts:166–167,232–235` 打开全 Host 范围的清除确认；`packages/schedule/schedule/src/index.ts:505–528` 由 Host 判定终态。 | MyGo 随附 0.2.2-rc.5 实际 `packages/schedule/schedule/lib/typert.host.js:1942–1955` 注册无参 `schedule/deleteInactive`；`lib/index.js:2360–2379,2608–2626` 串行选择 `ended`，做一笔 `deleteMany`。用户明确授权只实现、未授权清理。隔离树的原生入口仅对已核验随附实现和当前完整 Host 目录中的结束任务开放；确认说明覆盖当前 Host 的全部工作区／会话、不受筛选限制、任务与运行记录不可撤销，默认取消。确认后复核所有者和目录世代，仅发一次；没有逐条回退或自动重试，失败或未知只读回目录。未运行真实清理。 |
| 助手与桌面伴侣 | `vendor/dsh-whale/src/client/components/SidebarBotsSection.tsx:213–216`、`BotImportDialog.tsx:99,193–216,247`、`BotShareDialog.tsx:730–791`：现有助手／共享包的发现、审阅及导入；`src/main/app-ready.js:320–343`：伴侣打开持久会话。 | `cmd/whaleisle/main.go` 原生助手、`pet_quickchat.go` 已有新建、复制、记忆及伴侣会话。随附 `dshbot@0.2.0`、`dsh-whale@0.1.0` 没有所需的新版导入 RPC。原生新建不等于导入；未读或迁移实际配置。 |
| IM | `vendor/dsh-im/plugin-src/client/index.js:254–258,293–323`：九个普通渠道和 AI Office；`plugin-src/host/channels/shared/single-owner-rpc.mjs:8–15,84–102` 的普通渠道单一所有者管理支持待批准、拒绝和撤销。 | `internal/ui/im/settings.go:34–104` 核实原生渠道配置和 AI Office；随附 `dsh-im@3.0.1` 未找到对应所有者 RPC，普通平台扫码接入不是这套授权。未连接账户、授权或发送消息。 |
| 用量 | `vendor/dsh-usage-panel/src/client/index.tsx:50–68`、`StatsSection.tsx:32–48`：用量、计费、来源。 | `internal/ui/usage/embedded.go`、`usage.go`：原生显示用量、计费、导出；网关路径按需展开。所核对主路径无缺项，未读取个人用量。 |
| 市场 | `src/main/window.js:820–827` 与 `marketplace-jump.test.js`：从主窗口进入设置市场。 | `cmd/whaleisle/market_ui.go`、`internal/ui/market/market.go`：原生目录、详情、安装状态及更新；能力分类不把网页专用能力标成原生。未安装插件。 |
| 语音 | `vendor/deepseek-harness/packages/experimental/client-ui-voice-input/src/client/mount.ts:45–60`：会话听写；`src/main/desktop-live2d.js:167–173`：可选宠物语音桥。 | `cmd/whaleisle/composer_voice.go`、`internal/desktop/voiceinput/controller.go`：原生录音后只写草稿。宠物语音无部署实测或已注入适配器证据，不记为已确认缺项或同等。 |
| 扩展发现 | `vendor/deepseek-harness/packages/client/ui-plugin-market/src/client/index.ts:35–57`：在 Plugins 注册 Discover。 | `internal/ui/pluginmanager/view.go:129–142,269–274`、`discover.go`：核实原生「发现」、来源、筛选和详情。没有验证任意第三方网页插件。 |

## 本轮自动化验收

1. Host 确认全局目录为空且无筛选时，显示推荐。非空、搜索无结果、状态筛选、目录失败和离线均不伪装成可用的全局空态。
2. 「新建」或推荐使用正常的新会话／工作区归属。已有独立草稿不移不改；本地无目录草稿只追加，支持撤销，不打断 IME。过时的会话结果不能替换当前草稿。
3. 只到未发送的会话草稿为止；不发送会话、不创建／触发任务、不联网取推荐。本轮验证使用本地模拟传输，不访问个人工作区资料。
4. Windows 隔离夹具已通过：`TestScheduleRecommendations*` 验证 392 DIP 下两处「新建」和推荐的点击、筛选／错误／离线状态及零任务写入；`TestScheduleDraftPrefill*` 验证归属、草稿保留、单次撤销和 IME；既有 Host 工作区目标测试通过。完整 `internal/ui/schedule` 及六个守卫包通过。未开真实用户窗口、未连现场 Host，不将夹具当作实机验收。

## 未宣称对齐的功能和产品边界

| 项目 | 可复核的差异或待验收项 |
| --- | --- |
| 手工标记已读／未读 | Wisle `vendor/deepseek-harness/apps/web/tests/session-reading.e2e.ts:51–63` 要求跨客户端同步、重载保持、再次进入才确认。本地随附 Host 0.2.2-rc.5 未提供 `sessionStatus/follow/mark`；不以本地标志假冒 Host 同步，未验实际远端标记。 |
| 标签作用范围 | 不把同 Host、同工作区的普通会话标签扩大为所有工作区、团队房间／其它专门会话、Host 同步或物理平台均已等价。 |
| Diff 其他差异形态 | 逐块暂存仅覆盖上表范围。综合视图、比较、二进制、重命名及新增／删除不显示此操作，不用整文件暂存冒充逐块。 |
| 任意模型端点诊断 | 上表只实现三类精确一方端点的显式连接诊断，并与静态目录发现区分。未经核验的自定义网关、模型端点和实际网络连通未对齐；不能以发现、排序或合成计时代替。 |
| 其它来源的已安装插件 README | Windows 本机匹配已安装包的明确读取已落地；未确认任意远程、随附包、其它 OS 或 CDN 的文本文档读取及授权，不把清单摘要或合成 fixture 当完整包支持。 |
| 批量清除已结束任务的兼容范围 | 只实现已核验随附版本的入口；自定义、旧版或其他未获核验的启动器不显示入口。未测试其它 Host 的原子语义，也未删除真实记录。 |
| Project 直写、IM 单一所有者、手机配对、助手导入 | 各自需要下表列明的组件、权限、只读能力探测和验收证据。本轮未开放缺失能力。 |
| Launcher（独立产品） | Wisle `src/main-launcher/index.js:3–6` 与 `electron-builder.launcher.yml` 是独立安装／更新启动器。MyGo 的 `internal/ui/launcher/maintenance.go:20–35` 等原生维护入口覆盖组件、导入、诊断及偏好，不照搬另一进程。本轮未验独立包、版本切换、下载、签名、更新或安装生命周期。 |

## 运行时能力合同：待对齐的四项

这里的「随附」指只读核对的本机 `runtime-0.2.2-rc5/vendor` 候选图，不等于隔离树已打包或某个运行中的 Host 已启用。MyGo `scripts/runtime-pin.json` 固定 Host 0.2.2-rc.5；`scripts/package.ps1:110–142` 按 stage 验证运行时、事件与组成。`scripts/build-harness.ps1` 和 `scripts/build-current-host.ps1` 有受控产物路径，但需要指定兼容来源和完整依赖；它们不会凭 Host 版本自动换入较新的桌面插件。后续须拿到固定来源、锁文件、受控构建记录及每个运行时组件的路径和摘要，再用 `scripts/session-runtime.mjs verify <vendorDir>`、`scripts/session-runtime-composition.mjs verify <runtimeRoot>` 核验新鲜阶段；对自定义 Host 需另有受信的协议能力声明，不能只认包名或版本字符串。以下只读探测和写入验收是**接入门槛**，不是已执行的线上探测。

| 能力 | 目前可核验证据 | 新组件／能力探测与数据权限 | 最小验收和可开放入口 |
| --- | --- | --- | --- |
| Project 直写 | Wisle `dsh-project@0.2.0` 的 `vendor/dsh-project/lib/http.js:144–220,234–280,373–389` 支持任务状态、记忆、资料引用与工作树操作，写入有 Owner 准入。实际 MyGo 随附 `dsh-project@0.1.0` 的 `lib/transport.js:3–23` 登记独立 POST 控制面；`lib/service.js:1397–1439` 仅有已有的项目、要求队列／归档、允许清单资料等命令，未知命令拒绝；`lib/requirements.js:48–64` 区分确实来自协调者工具的权限。两版对象与路由不能替换。 | 下一步需要明确声明直写操作及协议版本的可重建 Project 插件，不能只换成参考中的 0.2.0。启动后先只读读取同一 Host 上匹配的 Project／工作区、当前要求／任务版本和当前操作者可用操作；支持读不代表支持写。写入须由 Host 在同一事务验证 Owner、规范工作区／项目、当前版本和允许动作，返回与目标、方向、版本一致的持久回执；团队／工作树操作不能拼成假 Agent 事件。 | 在空白权限夹具中先证实 Owner 对选中记录单条提交，同版本重复只读回执；过期版本、非 Owner、切换工作区全拒绝，超时只读核对。之后才按已证实动作逐项启用原生确认，不放开全局 PATCH、合并或目录写入。 |
| 普通 IM 渠道单一所有者 | 参考和随附均标为 `@xmanrui/dsh-im@3.0.1`，构件不同。参考 `vendor/dsh-im/plugin-src/host/channels/shared/single-owner-rpc.mjs:8–15,61–112,123–191` 定义 `/dsh-im` 下 `access/status`、`access/approve`、`access/reject`、`access/revoke` 和受权登记；随附 `dsh-im/lib` 未见这些注册。MyGo 的连接设置／扫码和 AI Office 不是 Owner 状态机。 | 需要带真实 Gate 与登记的 IM 构件及其协议版本。先由已认证、被授权的本机 Owner 对当前有资格的 channel 与 bot 读取脱敏状态；不靠扫平台账号或调用写来试能力。审批／拒绝／撤销要绑定当前待处理请求或匿名 Owner 标识、核对状态版本、明确确认。未经确认、跨 bot／渠道、原始平台用户 ID／手机号／验证码不能进入普通视图、日志或其它 Owner。 | 合成状态验证仅一位 Owner、已失效挑战及旁路 Owner 不写、重复确认不追加，未知回执刷新状态。先开状态，只在对应动作、授权和回执都通过时显示审批／撤销；不连接渠道、不发测试消息。 |
| 手机配对 | 参考 `vendor/chisacode-remote@1.0.3` 源快照与 `src/main/dshd-remote.js:212–244,321–324,823–847` 显示 `chisacode-v2` 的显式开关、时效和解绑回执；`src/main/ipc.js:532–608` 与 `mobile/web/pair/scan.js:1–25` 有桌面和手机端链路。MyGo Host 随附的是 `dsh-remote@0.8.21`，不等于 daemon。现有 `internal/store/phonedevices/store.go:29–50,145–147` 只有清理本机遗留记录；SSH/SFTP 也不是配对。 | 需要兼容版本的受信 ChisaCode 服务、匹配 Node ABI 与 companion，及原生桌面生命周期／控制桥。`scripts/build-mobile-runtime.ps1`、`scripts/mobile-runtime.mjs:1–32` 与 `scripts/installed-mobile-runtime.mjs` 仅是锁定 build/stage；目前没证明制品已经接进 MyGo 或具备可用监听。先静态校验 stage 器件与 ABI（`scripts/mobile-runtime-probe.cjs:1–2` 不启动 daemon）；真正接入后只读探测本机协议、当前身份与支持的动作，未授权时不启用、不监听、不生成邀请。凭证、邀请和在线状态不与遗留记录互用。 | 独立临时身份及伴侣夹具验证用户启用、有效／过期单次邀请、设备列表、撤销本机及匹配对端确认；取消不留配对，断线或旧客户端不报已解绑。通过后才开放原生二维码／设备管理；不默认开远程、启用中继或外露地址。真实设备与端到端验收仍另行安排。 |
| 助手导入 | 参考 `dsh-whale@0.1.0` 的 `vendor/dsh-whale/lib/bots/rpc-router.js:711–717` 登记 `bots.import.sources`、`bots.import.execute`、`bots.share.review` 和 `bots.share.import`；`share-import-service.js:490–563` 区分分享包审阅、受控来源、记忆及禁用自动化。随附 `dsh-whale@0.1.0` 与兼容 `dshbot@0.2.0` 未见该组注册；`dshbot/lib/control-plane.js:671–673` 是已支持的新建与复制，不是导入。 | 需要能重建、可判定版本的助手导入插件与包格式。先以合成单包或用户选定的授权目录验证只读审阅，绑定 Host、目标工作区、选择范围、来源摘要、版本和短时审阅凭据。提交侧重新检查相同输入和权限，拒绝明文凭证、外部路径和未经选择的隐私内容；导入自动化保持关闭、不开始对话或发送信息。审阅、来源扫描和写入须分开，不能以两步新建和复制冒充原子提交。 | 合成数据一次成功导入并读回精确结果；篡改、越权、恶意原文或取消零持久副作用；重复请求不增加助手，失败无半成品。只有满足兼容、审阅、硬阻断和回执时才开放原生导入按钮；当前不扫描个人目录、不导入。 |

已支持的 Project 卡片归档与上述直写不是一回事：随附 `dsh-project/lib/requirements.js:583–605` 在 Host 串行写入前校验已完成交付、活跃成员／任务及 Project 生命周期，并返回 `{requestId, archivedAt}`（正整数时间戳为归档，显式 `null` 为恢复）。MyGo 验证 RPC 回应身份和回执方向，异常用同一 Host 只读重载；这条老合约不返回要求版本，也不接受前端指定版本，不宣称是按渲染版本执行的 CAS。另有 `lib/queue.js:40–80` 的现成队列操作会在 Host 提交时核对 `requestRevision`。两个操作都没有创造新的写权限。

## 验证范围

- **冻结后离线联验**：Windows amd64、Go 1.27.4、`CGO_ENABLED=0`、`-p 4 -mod=readonly -count=1`。14 包定向通过：`cmd/whaleisle`、`config`、`desktop/git`、`store/{session,settings}`、`ui/{sidebar,projects,diffsurface,frame,browserpreview,settings,pluginmanager,market,schedule}`（`cmd` 以外均在 `internal/`）。六个完整守卫 `archguard`、`cicoverage`、`errcopy`、`uipurity`、`ui/designguard`、`ui/i18n` 全过。两组均退出 0；前后 169 个变动或新增 Go 路径的 SHA-256 一致。
- **第 6 波只读与夹具**：静态比对随附 Host 和 Schedule 包的 0.2.2-rc.5 注册、终态选择与单笔域事务，未启动或调用 Host。离线定向运行 `internal/store/schedule`、`internal/ui/schedule`、`cmd/whaleisle` 的现有目录、终态展示和草稿用例，共 7 个顶层通过。这些是接入前的基线，不是实际删除验收。
- **授权后的批量清理实现**：Windows 离线检验涵盖版本不符／疑似终态隐藏，原生对话框的默认取消、初始 Enter 和 Esc 零写，确认后／派发前的 Host 更换，筛选外两个合成会话按 mock Host 返回计数，单次确认、成功／零／失败／未知收据和只读回目录。新增定向 fixture 重复 10 次通过，`internal/store/schedule`、`internal/ui/schedule` 两包回归、`internal/harness` 和 `cmd/whaleisle` 定向及六守卫通过。所有写入桩都在进程内；未开真实应用或 Host，未读取或删除真实任务。
- **自动化生命周期续波**：`TestNativeManagedTaskLifecycle`、相关 Schedule Store/UI 包及六个守卫通过。仅有选择及原生控件到合成传输的证据，无真实任务创建、调度或发送。已授权的清除工作与本轮单项操作分开。
- **Project 原子归档回执（只读角色与合成写入检查）**：固定阶段的注册与写入顺序只做静态比对；`TestRequestCardsAndArchiveAuthority` 验证合法归档／恢复、尚未交付拒绝与错误对象／方向／字段缺失的「未确认」，每次显式操作至多一笔合成写入；既有 `TestQueueSubmissionKeepsRenderedHostAndRoute` 及文案守卫通过。未打开真实 Host、未归档或恢复真实要求。四个缺项只核对源码及制品登记，没有实测或新增 RPC。
- **参考侧离线证据**：Wisle 4 条市场导航脚本夹具、2 条宠物语音控制器夹具通过。参考包不带 Electron，另一个 Electron 窗口测试因依赖缺失不能运行；不影响源码路径存在性，但不是 Wisle 实机证据。
- **本轮真实应用窗口，合成后端**：`TestOwnedNativeSettingsAndPluginDescription` 用非输入 Windows 私有桌面及真实 MyGo/D3D11 窗口；设置 RPC 由进程内夹具提供，未触及真实 Host 资料或系统编辑器。此证据不覆盖系统 IME 和普通桌面人工点击。
- **先前真实运行，非本轮新改验收**：隔离 Windows WebView2 环境两个本机页面的加载、脚本、前后导航、存储隔离和关闭有证据。另在私有桌面检验 150% DPI 来宾预留几何；该桌面的 WebView2 控制器初始化失败。两项不能证明新地址框和 WebView2 的真实焦点交接、系统 IME、跨屏 DPI 或其它操作系统。
- **未运行**：完整 Wisle 安装版、真实账户／手机／模型、插件安装、发布安装器、签名包及 macOS 实机。本轮不将静态 source 核对、交叉编译、模拟传输、合成 IME 或原生控件夹具当作这些验收的替代。

## 后续顺序：本地可继续或外部输入

- **本机可直接收口**：先做自动化「每 N 个月某日；没有该日则当月末」。现有按月 Cron 支持固定日期集合，不是 Wisle `ui-schedule/src/client/editor-timing.ts:88,169–170` 的两行 `DTSTART`＋`RRULE` 原语；实际随附 scheduler 的 `lib/index.js:949–973,1690–1713,1799–1802` 已解析／更新 RRULE，MyGo `internal/store/schedule/edit.go:33–36` 可保存原规则版本。不需替换 Host 便可做原生编辑器，需用现有夹具核对闰年／短月、间隔、保存读回和取消，桌面不替 Host 计算或派发。随后用隔离资料补一遍真实 WebView2 地址焦点交接、系统 IME 和重开后子会话读取；这些是实机验收，不是再做一批单元测试。
- **先等兼容组件／权限**：Project 直写、IM Owner、手机配对和助手导入按上面的来源／接口门槛；跨客户端已读标记先需要 Host 的受权标记与同步回执。未有相配组件时保留原生现有行为，不用标志、草稿发送、目录扫描或手动编辑数据模拟后端完成。
- **先等发行材料**：可信同版本阶段、旧版 Windows 制品与摘要、独立构建记录、目标 Mac 架构与 Apple Team、目录公钥集合／授权签发路径，依 [发行验收合同](../scripts/RELEASE-ACCEPTANCE.md) 走候选、验收与发布三步。候选或合成离线入口通过并不授权签发、安装、升级或推送。
