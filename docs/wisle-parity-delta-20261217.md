# Wisle → MyGo：增量对标台账（2026-12-17）

基线：Wisle `e06b372c7ecfbb69d0d2b15990ebff73658fb271`（三份既有台账的参考快照，2026-12-09）→ Wisle `origin/main` `8ddbc8951dc`（2026-12-17），首父链 **200 个 PR**（`git rev-list --first-parent`）。MyGo 目标：`main` `b998f565`。既有三份台账（[桌面](wisle-parity-desktop-checklist.md)、[Host](wisle-parity-host-checklist.md)、[发行](wisle-parity-release-checklist.md)）的行与状态不在此改写；本文只登记快照之后的增量，以及 MyGo 自台账提交 `39174273` 之后新落地、尚未回填的证据。

**原则。** 按 MyGo 自己的技术栈对齐用户结果：Go 原生桌面壳 + 固定的官方 dsh Host（`scripts/runtime-pin.json` = 0.2.2-rc.5）+ 随附自有插件制品。不移植 Electron 主进程、React/Web 客户端、preload/IPC、CSS 或其工程门禁；Web 客户端里的用户功能以原生方式实现，结果等价即可，界面不必相同。

**证据层级。** 全文为 `[static]`：只读两仓 git 历史与源码，未运行 Wisle 或 MyGo，未连接 Host。「MyGo 现状」中的「已有」指能追到原生入口文件，不等于已按既有台账规则验收；「未见」指在 `internal/`、`cmd/` 中按关键词与入口未找到，不排除以其他命名存在。

## 分类

| 类 | 含义 | 处理 |
| --- | --- | --- |
| A | Electron/Web 自身实现、视觉、无障碍原语、工程/CI/依赖/清理、Wisle 启动器 | 不计差距。MyGo 有自己的设计合同、守卫与发行台账 |
| B | Host 或插件侧能力 | 不写桌面代码；随运行时制品更新获得，再按需接原生入口。细分见下 |
| B+C | Host 侧能力 + 用户可见入口 | 先有 B，再在原生界面实现对应结果 |
| C | 用户可感知的桌面功能 | 真正需要 MyGo 原生实现的差距，登记为 `DX-*` |
| M | 移动端（Android / mobile web） | 独立伴侣产品，归 Host 台账 `REM-07`，不计入桌面 |

B 的来源不同，获得方式也不同：

- **B1 自有插件**：`dsh-im`、`dsh-remote`、`dsh-pad`、`dsh-usage-panel`、`dsh-acp`。MyGo 随附的是同名但更早的制品（如 `dsh-acp-agents@0.1.0` 对 Wisle `dsh-acp@0.5.0`；`dsh-pad@0.3.1` 对 `0.4.6`）。其中用户可感知的新能力按模块融合（规则在 Go、Host 只留薄桥）实现，重新出包只用于跟随插件自身的修复。**助手（Bots）不在此列**：MyGo 的助手跑在 `dshbot@0.2.0`（`/dshbot`，Go 侧约 224 个文件引用），随附的 `dsh-whale@0.1.0` 没有 `lib/bots/`；Wisle 的助手是 `dsh-whale/lib/bots/`（`/dsh-bots/rpc`，125 个方法），且已在启动时清除 dshbot 预置（`src/main/harness-startup-prep.js`），没有 dshbot 数据迁移。凡依赖 Wisle 助手的条目（DX-21～DX-26）都要先换后端，见「结构性变化」1。
- **B2 Wisle 对官方 harness 的 fork 改动**：Wisle `vendor/deepseek-harness` 是官方 `dsh-v0.2.3-alpha.2` 的 fork（`src/shared/harness-desktop-forks-files.js` 登记 417 个 fork 路径）；MyGo 用官方 0.2.2-rc.5。fork 内的 Host 侧改动不会随官方版本升级自动到达，需上游化，或由 MyGo 另定合同。
- **云**：`dsh-cloud` 与 Electron 主进程中的云隧道/设备/代理。MyGo 运行时图中没有 `dsh-cloud`，统一归 Host 台账 `CLD-01`～`CLD-07`，仍受服务合同阻断。

## 统计

| 类 | PR 数 | 备注 |
| --- | --- | --- |
| A | 122 | 视觉/布局、Web 无障碍原语、CI/工具链/依赖/清理、Electron 主进程与启动器；逐条去向见附录 |
| B | 34 | 云 16；B1 自有插件 15；Captain/项目编排 3（#734、#752、#854） |
| B+C | 6 | DX-01、DX-21、DX-22、DX-23、DX-25、DX-26 |
| B+M | 1 | #907 |
| C | 24 | 归并为 22 个 `DX-*`（#724 与 #884 同归 DX-16，#811 与 #863 同归 DX-29），含 3 条安全对照 |
| M | 13 | 归 `REM-07` |

去重后共 30 个 `DX-*`（另有 DX-20 来自 #923 的非视觉部分，DX-24 为纯 B）。已原生实现 4 个（DX-02、DX-12、DX-13、DX-28，受控夹具级）；MyGo 能追到原生入口的 5 个（DX-07、DX-08、DX-14、DX-16、DX-17）；部分具备的 5 个（DX-01、DX-04、DX-05、DX-06、DX-10）；需核对的 5 个（DX-11、DX-18、DX-20、DX-29、DX-30）；其余为未见或依赖 Host 侧。

## 结构性变化（先决策，再接入）

1. **dsh-project 与 dshbot 都已在上游退役，助手与项目统一为 Captain。** Wisle #890（2026-12-12）清退 dsh-project，能力并入 `dsh-whale/lib/bots/`（代号 Captain，`bots.db` SQLite v6～v8，`/dsh-bots/rpc` 125 个方法）：工作项 `bots.items.*`（依赖图、两阶段发布审阅、单一写入口 `applyItemCommand` 与同事务日志）取代需求/任务；执行 `bots.work.*` 由 `execution-engine.js` 统一提交（请求幂等、双闸预算、本机/云/配对设备/SSH 四种载体、`worktree-runner.js` 独立工作树与验证命令、离线挂起、带 `lease_epoch` 的回执）；群组 `groups-plan-gate.js` 先计划后执行并可续跑；`brief-aggregator.js`（1500ms 汇总）与 `turn-stopping-gate.js`（阻塞决策 `needs_you` 必须先交给用户）；安全由 `fencing-guard.js`（单写入方）、`writable-dir.js`（可写目录不得位于 Git 仓库内）、`service-projects.js`（解析不了标记 `needs_rebind`，不退回 cwd）保证。MyGo 的 Project 原生入口建在 `dsh-project@0.1.0`，助手建在 `dshbot@0.2.0`，两者在上游都已不再演进；Host 台账 `PRJ-05`～`PRJ-13` 与「四项待接」的目标需改为 Captain 合同。采用分阶段接入：先验证 Wisle `dsh-whale` 能否在官方 0.2.2-rc.5 Host 上加载并响应 `/dsh-bots/rpc`；再只读接入；再写 dshbot → bots.db 迁移并切换写入；最后退役 dshbot。云与配对设备载体依赖 Wisle Electron 主进程的控制桥（`src/main/cloud/desktop-captain-routes.js`），先只做本机与 SSH；#920 的工作区授权需在 Go 侧另行实现。#752、#734、#789、#770 随 Captain 处理。
   **接入方式（2026-12-17 更正）**：Captain 作为 MyGo 原生模块融合，不随附 Wisle 的 JS 插件。沿用 `internal/desktop/proactive` 的既有模式：业务规则、持久化、审批在 Go（单写入方事件日志、同目录原子替换），Host 经桌面控制端点回调 Go 的 `Dispatch`，Host 侧只保留一层不含业务的内嵌桥注册 agent 工具与轮次钩子，界面直接对接 Go 模块。Wisle `dsh-whale/lib/bots/` 只作行为规格，移植规则与不变量，不运行、不照抄。工作项挂在 MyGo 现有助手的 bot ID 上，不另起 bot 体系。阶段：1 工作项（`internal/desktop/captain`，已实现：6 种状态、指派、依赖图、事件、链接，统一写入口 `Apply`，请求 ID 幂等、版本号防覆盖、拒绝循环依赖，事件日志 `<userData>/assistant/captain-items.ndjson`）；2 Host 薄桥（`bot_items_*` 工具，bot 身份由会话绑定推导）；3 执行（幂等派发、预算、本机与 SSH 载体、独立工作树、验证命令、离线挂起）；4 决策收件箱、进度汇总与轮次结束检查；5 群组先计划后执行；6 迁移现有助手（dshbot）与 Project（dsh-project@0.1.0）后退役两插件。工作项看板等新界面先出可交互原型再实现。此前“随附 Wisle dsh-whale 并发布材料”的第二步作废；插件加载验证只作参考（官方 rc.5 Host 上放宽 8 个对等依赖即可加载，`[rpc]`，隔离资料）。
2. **ACP 插件跨版本。** `dsh-acp` 0.1.0 → 0.5.0（#758），#728 增加 `bot_work_start` / `bot_delegate` 的 ACP worker 后端，#922 依赖其辅助补全。重新出包前需核对 MyGo `cmd/whaleisle/settings_acp.go` 的既有开关语义。
3. **fork 与官方 Host 的分叉在扩大。** 部分用户功能（如 DX-01 的 Host 侧逻辑）位于 Wisle fork 的 harness 包内；是否已上游化未核。MyGo 不应为获得这些能力而切换到 Wisle fork。

## C 清单：需原生实现或核对的差距

| ID | Wisle PR | 用户结果 | 类 | MyGo 现状（static） | 原生做法 / 门槛 |
| --- | --- | --- | --- | --- | --- |
| DX-01 | #922 | 下一句建议：可选专用模型、手动重新生成 | B2+C | 部分：已读取 Host `conversation.next-prompt` 并有设置项（`internal/dsh/next_prompt.go`、`internal/ui/composer/next_prompt.go`、`internal/ui/settings/conversation.go`）；无专用模型选择与重新生成 | Host 侧 `ui-conversation/src/next-prompt.ts` 在 Wisle fork 内（+707 行）；先确认官方 Host 是否提供，再在设置页加模型选择（排除 provider 托管与 `acp:` 模型）、在建议条加重新生成 |
| DX-02 | #738 | 终端 OSC 133 命令块（命令/输出/退出码分段）与只读 agent 读取 | C | 已实现（受控夹具 + 真实 shell 进程）：libghostty 行语义提示驱动的命令分隔线与非零退出标记、可配置的上一个/下一个命令（默认 `Mod+Up`/`Mod+Down`）、本地终端 Shell 集成（bash/zsh/PowerShell，默认开启，可在界面设置关闭，不改用户 rc 文件）；Host 终端在其 shell 自带 OSC 133 时同样显示 | agent 只读桥、命令块复制/重跑未做；实机键入未验；Git Bash 与 Windows PowerShell 已实跑，zsh/pwsh 未实跑 |
| DX-03 | #735、#892 | 从外部 IDE（VS Code/Cursor 等）导入设置；声明式工作区包导入导出 | C | 未见；现有导入仅 Wisle 数据迁移（发行台账 `REL-M08`/`REL-M09`）；`internal/desktop/editors` 只用于「在编辑器中打开」 | 原生导入预览 + 显式确认；包内路径做规范化边界、拒绝符号链接（#892 的安全要求） |
| DX-04 | #733 | SSH 远端工作区里的终端、Git、Diff、预览走同一受权连接 | C | 终端部分已实现（受控夹具 + 进程内 SSH 服务）：SSH 镜像工作区的终端 Shell 选择器出现「SSH：<机器>」，经 Host `resolve-mirror` 定位远端目录，按镜像绑定与 dsh-remote 机器登记取凭据，主机密钥策略与端口转发一致（已变更的密钥一律拒绝），在远端目录起交互 shell；连接中、失败可重试，关闭即断开（`internal/desktop/sshremote/{dial,shell,mirror}.go`、`internal/ui/terminal/remote.go`、`cmd/whaleisle/remote_shell.go`） | 远端 Git/Diff/预览仍为 `GT-08` 阻断；未连真实 SSH 主机，实机未验 |
| DX-05 | #739 | 工作台标签内的多窗口实时文件预览；OpenUI 卡片框架 | C | 部分：桌面台账 `FE-01` 已有面板/浮窗间转移 | 核对文件变更时浮窗是否实时刷新；不引入常驻 WebView2 |
| DX-06 | #904 | Whale UI 卡片流式渲染、`statePatch`、上下文/能力握手 | C | 部分：`internal/openui` 原生解析器含流式（`lang/runtime.go` 的 `Streaming`）；`statePatch` 与能力握手未见 | 以原生 openui 运行时实现状态补丁与能力声明；协议字段以 Host 实际下发为准 |
| DX-07 | #869 | 各窗口统一的右键菜单（文本剪切/复制/粘贴等） | C | 已有：MyGo 框架为文本输入默认提供剪切/复制/粘贴/全选（`third_party/mygo/ui/menu_test.go` 的 `TestTextInputContextMenu`），可选文本可经 `Menu.EditItems()` 并入（`textselection_test.go`） | 复核各页面可选文本是否都接了 `EditItems` |
| DX-08 | #762 | 审批弹窗键盘快捷键与键帽提示 | C | 已有：`internal/ui/interaction/approval_keys.go`（桌面台账 `AP-01`） | 仅需在 `AP-01` 复核时覆盖键帽提示 |
| DX-09 | #753 | 从菜单安装/卸载 `dsh` 命令行到 PATH，带回执 | C | 未见 | 原生菜单入口 + NSIS/macOS 安装器协作；卸载须可回退 |
| DX-10 | #820 | 按渠道（稳定/预发布）切换更新源 | C | 部分：`internal/ui/launcher/update_center.go` 区分预发布；无渠道选择 | 并入发行台账 `REL-U02`；渠道切换不得绕过签名校验 |
| DX-11 | #905 | 只提交已审阅路径不吞其他已暂存内容；外部改动与编辑草稿合并；收起会话栏保留导航 | C | 已有/待核：提交对话框有暂存清单（`internal/ui/diffsurface/commit_dialog.go`）；文件标签处理 `externalChanged`（`internal/ui/files/resource_observer.go`） | 归 `GT-05`、`FE-05` 复核 |
| DX-12 | #765 | Diff 视图快捷键与 hunk 间键盘焦点移动 | C | 已实现（受控夹具）：焦点在差异列表内时 `J`/`K` 跳上一/下一块、`]`/`[` 跳上一/下一文件，目标行显示焦点环，内容变化时重置（`internal/ui/diffsurface/patch_view.go`、`patch_keyboard_navigation_test.go`） | 实机键入未验；暂存仍走原有显式确认 |
| DX-13 | #827 | 键盘从终端逃逸焦点；可用键盘调整分隔条 | C | 部分已实现（受控夹具）：新增可配置命令 `terminal.focusLeave`（默认 `F6`，作用域 `terminal`），焦点移到该终端的标签/面板把手或清除，不向 PTY 写入（`internal/ui/frame/terminal_focus_leave.go`、`internal/ui/terminal`） | Wisle 用 Ctrl+Shift+M，但 MyGo 的 `Mod+Shift+M` 已是打开市场；分隔条键盘调整未做；实机键入未验 |
| DX-14 | #769 | 用量按费用排序 | C | 已有：`internal/ui/usage/ranking.go` 支持 `sortBy == "cost"` | 无 |
| DX-15 | #727 | 插件能力清单 SDK、作用域令牌、本地侧载 | C | 未见（`internal/ui/pluginmanager` 无本地包安装入口） | 侧载需签名/来源提示与显式确认；能力令牌按 Host 合同 |
| DX-16 | #724、#884 | 文件内容搜索、树内增删改、文件内查找替换、大目录虚拟化 | C | 已有：MyGo #365 行内 CRUD、#366 跨文件内容搜索、#368 查找替换/跳行/撤销、#335 搜索防抖缓存 | 归 `FE-02`、`FE-04` 复核 |
| DX-17 | #816 | 启动时主题与系统主题同步 | C | 已有：颜色模式含「跟随系统」（`internal/ui/settings/appearance.go`、`internal/ui/theme/theme.go` 的 `SchemeSystem`） | 有意不同：MyGo 主题由原生壳持有，不从 Host 反向同步 |
| DX-18 | #867 | OAuth 完成或协议唤起后主窗口前置 | C | 待核：`cmd/whaleisle/window_activation.go` 处理可激活性与显式唤起 | 归 `REL-S01` 复核 |
| DX-19 | #754 | macOS/Linux 启动时探测登录 shell 环境供 Host 与终端使用 | C | 未见 | 平台项，归 `WN-10`；仅 macOS/Linux |
| DX-20 | #923 | 会话面板活动指示 | C | 待核 | 40px 顶栏、对称等视觉部分为 A |
| DX-21 | #932 | 队友首条消息失败的状态机与错误卡片重试 | Captain+C | 原生助手面板（`internal/ui/assistant`）未见对应错误卡 | 先随 dsh-whale 新制品获得 `session-kickoff` 状态，再做原生错误卡与重试 |
| DX-22 | #759 | Webhook 连接器一次性显示密钥、加载错误可见、删除确认 | Captain+C | 未见连接器原生页 | 密钥只显示一次且不进日志 |
| DX-23 | #890、#752、#734、#728 | Captain：多 Bot 编排、写围栏、跨机执行，替代 dsh-project | Captain+C | 见「结构性变化」1 | 先定 Captain 合同与只读探测，再逐项开放原生动作 |
| DX-24 | #854 | 项目三阶段编排、群组 DAG、IM 强鉴权、统一脱敏 | Captain | Host 侧 | 随 DX-23 获得；IM 鉴权与 `IM-03`～`IM-06` 合并核对 |
| DX-25 | #725 | IM 群组房间统一路由、能力感知卡片、共享 `/task` | Captain+C | 原生多 Bot 房间（`internal/app/assistant/rooms.go`、`BOT-09`） | 随新制品核对卡片能力字段 |
| DX-26 | #710 | 大肥鱼模式 Orca P0+P1 | Captain+C | Host 侧为主 | 逐项拆分后再登记原生入口 |
| DX-27 | #920 | Bot 主目录与 worker 工作树纳入工作区授权 | C | 未见（依赖 DX-23） | MyGo 原文件授权需接受 Captain 登记的工作树，且绑定 Host 与身份 |
| DX-28 | #813 | Git 远端/引用名校验与 `--end-of-options` | C（安全） | 已实现（受控夹具）：共享校验 `internal/desktop/git/refsafe.go`，switch/diff/show/push/remote get-url/rev-parse/log/rev-list/stash apply·pop·drop 加 `--end-of-options`；`switch -c`、`check-ref-format --branch`、带路径的 `stash show` 仅靠校验 | 依赖 git ≥ 2.30（`rev-parse --end-of-options`）；本机 git 2.55 真仓夹具通过 |
| DX-29 | #811、#863 | 系统打开路径时拒绝可执行扩展与 macOS bundle | C（安全） | 待核：`internal/desktop/components/lifecycle.go` 经 `rundll32`/`open`/`xdg-open` 打开 | 核对所有系统打开入口是否只接受文档类目标 |
| DX-30 | #893 | 导入源拒绝符号链接 | C（安全） | 待核 | 核对 Wisle 数据导入与技能扫描是否跟随联接 |

## B 清单：随运行时制品获得

- **B1 自有插件（15）**：dsh-whale 加固与性能 #912、#779、#790、#768（随 Captain 接入获得）；dsh-im #838、#805（懒加载）；dsh-remote #868、#911（传输路径边界）；dsh-usage-panel #835；dsh-pad #809（发行台账 `REL-P02`）；dsh-acp #758、#728；Host 插件扫描/MCP 懒加载 #909、#807；dsh-project 过渡 #789（已清退）。
- **云（16）**：#894、#876、#861、#818、#862、#859、#858、#787、#786、#785、#748、#819、#817、#783、#780、#808。全部归 `CLD-*`，不因 Wisle 侧加固而改变 MyGo 的阻断状态。
- **B+C / B+M**：见 C 清单 DX-01、DX-21～DX-26；#907 的队友恢复/云派发为 B，移动端部分为 M。

## MyGo 回填：台账提交 `39174273` 之后的 114 个 PR

以下为新增证据入口，**台账状态不变**；按既有规则，只有补齐可重放入口、结果和范围后才升级。

| 既有 ID | MyGo PR | 内容 |
| --- | --- | --- |
| `FE-01`、`FE-05` | #365 | 基于 BoundWorkspaceFS 的行内 CRUD 与标签同步 |
| `FE-02` | #366、#335、#333 | 原生跨文件内容搜索；搜索防抖与缓存；查找结果缓存 |
| `FE-04` | #368 | 查找替换、统一跳行、原子可撤销批量替换 |
| `GT-03`、`GT-07` | #367 | 单块丢弃与行号跳转 |
| `GT-05` | #363 | Stash、Commit Amend、提交历史 |
| `GT-06` | #302 | Git 进度失败详情回填远端与准备流程 |
| `GT-01` | #266、#303、#354、#237、#352 | 批量状态探测；补丁视图虚拟化；差异视图宽度/行高/字体度量 |
| `TR-01` | #304、#305、#328 | Shell 选择器、标签重命名、清屏；终端搜索与查找栏 |
| `TR-02` | #343、#341、#256、#369 | 退出保护与会话封存；Unix 进程组回收；Windows Job Object 有界关闭 |
| `CS-01`、`CS-02` | #364 | 对话内查找栏与跨会话搜索交接 |
| `CS-11` | #293 | 轨迹轮次折叠摘要与合并历史 Diff |
| `CS-14` | #342、#345、#257 | 退出时排空恢复检查点；恢复发送序号比较；检查点退避重试 |
| `BR-01` | #371 | BR-01 焦点交回、零 WebView2 清理竞态 |
| `BR-03`、`BR-05` | #240、#265、#326 | 退役自动内联预览；严格 Web 宿主销毁 |
| `WN-07` | #239、#281、#322、#350、#351 | 快捷键录制与冲突、平台默认、macOS/Linux 键位 |
| `PRJ-12` | #362 | 项目工作台记忆搜索、实时刷新、研究站点白名单（只读检索，不是记忆写入） |
| `REL-M08`、`REL-M09` | #298、#254、#348、#308 | 显示被忽略插件并交接启动器；目录扫描部分迁移；设置导入互斥；MCP 导入弹窗 |
| `REL-U03`～`REL-U09` | #234、#244、#243、#252、#346 | Authenticode 路径传递、暂存文件名净化、分块范围、WPAD 回退、暂存回收 |
| `REL-A02`、`REL-A05` | #314、#316、#320、#321、#311 | Windows 原生验收工作流；可复现 NSIS；回滚链接保护 |
| `REL-M07` | #319 | WhaleBridge Ed25519 清单与 Authenticode 校验 |

其余为守卫/CI、性能、主题与无障碍、平台修复（如 #373、#372、#370、#330、#264、#299、#301、#361 等），不对应既有对标行。

## 建议顺序

1. **Captain 原生模块**（DX-23）：阶段 1 工作项（#438）、阶段 2 Host 薄桥（#439，`bot_items_*` 工具，身份由会话推导）、原生界面（右侧「大肥鱼」面板 + 侧栏「大肥鱼队友」）已实现，界面为 ui.Tester 级验证、实机窗口未验；阶段 3a 执行已实现（`bot_work_*` 工具、本机独立工作树、Host 工作者会话、无 shell 的白名单验证命令、结果回写条目、重启标记中断；仅测试替身 Host 验证），3b 执行的 owner 界面与操作已实现（工作者列表、执行详情、打开工作者会话、按 CAS 合并 --no-ff 并在允许时自动验收、丢弃、停止；变更暂以 diffstat 内联展示），3c SSH 载体与离线挂起已实现（远端工作树、按 dsh-remote 镜像格式登记的工作者会话、远端验证/合并/丢弃、传输类错误挂起与 30 分钟期限；镜像路由未在真实 Host 上验证），阶段 4 决策账本与轮末门禁已实现（needs_you 阻塞决策未呈现时经 agent/turn-stopping 拦截并 steer 回引导，按 (session,turn) 3 次/15 秒预算与冻结义务集；所有者答复/验收/取消/合并/丢弃与 worker 结算决策随动作同事务入账，bot 经 bot_decisions_read 只读；监听未在真实 Host 上端到端验证），下一步收窄工作者权限、群组编排；据此改写 Host 台账 `PRJ-*` 与「四项待接」的门槛。
2. **本机可直接做的原生项**：DX-12、DX-13、DX-28、DX-02、DX-04（终端部分）已完成（受控夹具）；随后视需要 DX-03。DX-09、DX-15、DX-10、DX-01 暂缓。
3. **随 Captain 模块推进**：DX-21、DX-22、DX-25、DX-26、DX-27 同样按“规则在 Go、Host 只留薄桥”实现；dsh-im、dsh-acp 的新能力也按模块融合评估，不以重新出包代替。
4. **复核即可升级的**：DX-07、DX-08、DX-11、DX-14、DX-16、DX-18 对应的既有 ID，按既有台账规则补可重放证据。

## 附录：200 个 PR 分类全表

去向列中的 `DX-*` 指上表；`CLD` 指 Host 台账云工作台各行。

| PR | 合入 | 标题 | 类 | 去向 |
| --- | --- | --- | --- | --- |
| #932 | 2026-12-17 | fix(bots): 修复队友首条消息失败状态机与错误卡片重试体验 | B+C | DX-21 |
| #929 | 2026-12-17 | 修复侧边栏跨模式布局漂移、全主题联动与回归门禁 | A | 视觉/侧栏布局 |
| #930 | 2026-12-17 | fix(ui): 按平台分流工作区圆角并统一激活标签与工作区背景色 | A | 视觉 |
| #928 | 2026-12-17 | fix(ui): 移除输入框次级控件静息态描边并修复 + 菜单二次点击收回 | A | 视觉 |
| #926 | 2026-12-16 | feat(mobile): integrate session panels, turn navigation and result notifications | M | 移动端 |
| #925 | 2026-12-16 | chore(i18n): cross-surface bilingual localization and copywriting polish | A | 文案/i18n |
| #923 | 2026-12-16 | feat(ui): unify 40px desktop top-tabs chrome, session panel activity, solid-backdrop pol… | A | 视觉；会话面板活动见 DX-20 |
| #922 | 2026-12-16 | feat(next-prompt): cross-stack next-prompt suggestions, dedicated model & regeneration | B+C | DX-01 |
| #924 | 2026-12-16 | fix(ui-sidebar): fix missing MainPanelId in sidebar-root.client.spec.tsx | A | 测试 |
| #919 | 2026-12-16 | feat(stitch): add Stitch skill bundle, sync CLI, and scheduled workflow | A | 工具链 |
| #921 | 2026-12-16 | feat(macos): add HIG-padded app icon, Retina tray sizing, and dev dock icon | A | macOS 图标/托盘资产 |
| #920 | 2026-12-16 | feat(security): authorize verified bot homes and worker worktrees in workspace authority | C | DX-27 |
| #914 | 2026-12-16 | fix(ui): 修复 macOS 持久导航栏收起态布局与焦点、移动端终端流式渲染及通知无障碍控制 | A | 视觉/移动端 |
| #917 | 2026-12-16 | fix(sidebar): remove persistent left rail and restore bottom-left dock | A | 侧栏布局 |
| #913 | 2026-12-16 | fix(runtime): 加固打包依赖、凭据落盘顺序、CNB 预发布查询与预览生命周期 | A | 打包/启动器 |
| #918 | 2026-12-16 | fix(ui): eliminate trigger click jumps and sync modal backdrops with dynamic backgrounds | A | 视觉 |
| #912 | 2026-12-16 | fix(bots,editors): 加固 dsh-whale Git 子进程、评审异步冻结、记忆增量 FTS 与编辑器进程内探测 | B | dsh-whale 加固 |
| #911 | 2026-12-16 | fix(security): 加固云端 HTTP SSRF/重定向守卫、Captain RPC 命令前缀校验与 dsh-remote 传输路径边界 | B | 云/dsh-remote 加固 |
| #910 | 2026-12-16 | ci: 补齐路径路由、Android、启动器、SDK 与工作流签名门禁 | A | CI |
| #916 | 2026-12-16 | fix(ui): restrain focus states, floating composer elevation, and shadow hygiene | A | 视觉 |
| #915 | 2026-12-16 | feat(sidebar): restore expanded New Session button above teammates | A | 侧栏布局 |
| #909 | 2026-12-15 | perf(desktop): optimize host plugin scanning, chat virtualization and session switch lat… | B | Host 插件扫描性能（客户端虚拟化部分为 A） |
| #907 | 2026-12-14 | Integrate Wisle worktree changes for teammate recovery, cloud dispatch and mobile workfl… | B+M | 队友恢复、云派发、移动端 |
| #905 | 2026-12-14 | Merge pending Wisle work into main | C | DX-11 |
| #906 | 2026-12-14 | Preserve historical PR screenshots on main | A | 资产 |
| #904 | 2026-12-14 | feat(whale-ui): integrate streaming cards and session-scoped state across desktop and mo… | C | DX-06 |
| #899 | 2026-12-12 | fix(plugins): align capability IPC contracts and share detail state | A | Electron IPC |
| #898 | 2026-12-12 | fix(harness-sync): auto-align desktop package versions and clean up on failure | A | 工具链 |
| #897 | 2026-12-12 | feat(ui-files): roving tabindex virtual tree, Tab escape toggle, and persistent status l… | A | Web 无障碍 |
| #893 | 2026-12-12 | fix(import): reject source-tree symlinks in journaled copy and skill scanning | C | DX-30 |
| #891 | 2026-12-12 | ci: isolate Windows SignPath test-signing to manual dispatch | A | CI/签名 |
| #896 | 2026-12-12 | feat(mobile-web): unify focus primitives and semantic lightbox image button in ui/surfac… | M | 移动端 |
| #895 | 2026-12-12 | a11y(dsh-whale): 复用 Primitives 无障碍原语改造 BotChatsTab 与 BotRightPanel | A | Web 无障碍 |
| #894 | 2026-12-12 | fix(cloud): unify tunnel RPC parameter resolution and policy validation contract | B | 云 CLD |
| #892 | 2026-12-12 | fix(security): enforce canonical path boundaries and reject symlinks in workspace bundles | A | 依赖 DX-03 工作区包 |
| #890 | 2026-12-12 | feat(bots): 四刀重构清退 dsh-project、落地五分流/写围栏/零信任状态机、云多机编排与 Harness 协议下沉 | B+C | DX-23 |
| #883 | 2026-12-12 | chore: remove orphaned main-process modules and add production Knip gate | A | 清理 |
| #884 | 2026-12-12 | feat(ui-files): virtualize file tree & code editor and add bounded shell:search-files IPC | C | DX-16 |
| #880 | 2026-12-12 | perf(startup): add O(1) staging fingerprint stamp and parallelize built-in prep | A | 启动 |
| #889 | 2026-12-12 | fix(test): 根治 focus-rings.test.js Windows CDP 管道死锁与无超时挂起 | A | 测试 |
| #874 | 2026-12-12 | build: harden harness setup checks and vendor provenance gate | A | 工具链 |
| #867 | 2026-12-12 | fix(main): refocus main window on OAuth terminal states and dsh://open | C | DX-18 |
| #869 | 2026-12-12 | feat(main): add shared native context menu across desktop windows and views | C | DX-07 |
| #888 | 2026-12-12 | fix(ci): 修复部分构建遗漏 host-typert 门禁与客户端阶段产物归属导致的 host 凭证失效 | A | CI |
| #863 | 2026-12-12 | security(main): enforce shared openPath allowlist and macOS bundle policy | C | DX-29 |
| #866 | 2026-12-11 | feat(dsh-project): adopt shared accessible UI primitives for project workbench | A | Web 无障碍 |
| #879 | 2026-12-11 | chore: remove dead dual-anchor wrappers, helpers, and unused imports | A | 清理 |
| #876 | 2026-12-11 | perf(cloud): offload portable session bundle pack/restore and JSON serialization to work… | B | 云 CLD |
| #878 | 2026-12-11 | chore: retire dead welcome window surface and configs | A | 清理 |
| #885 | 2026-12-11 | refactor(main): unify DSH host transport adapter and decompose startup | A | Electron Host 传输 |
| #873 | 2026-12-11 | perf(main): index gitignore matcher rules and eliminate redundant listDir syscalls | A | Electron 性能 |
| #870 | 2026-12-11 | Align macOS Close/Edit menus, shortcut menu-key suppression, and preload keyboard bridge… | A | Electron 菜单（WN-06 有意不同） |
| #865 | 2026-12-11 | fix(ui-chat): replace OpenUiFrame hibernation placeholder with semantic wake Button | A | Web |
| #868 | 2026-12-11 | perf(dsh-remote): reuse SFTP readdir attrs and batch pushTree metadata | B | dsh-remote 性能 |
| #871 | 2026-12-11 | fix(cli): adapt packaged CLI shims to Electron node mode and dual-anchor resolution | A | Electron CLI shim |
| #877 | 2026-12-11 | Remove dead Electron gpu-process-crashed listener from registerAppEvents | A | 清理 |
| #850 | 2026-12-11 | chore: delete orphaned scripts and narrow knip entry globs | A | 清理 |
| #848 | 2026-12-11 | chore: remove dead exports, @eslint/js, and broad Knip suppressions | A | 清理 |
| #766 | 2026-12-11 | chore(ci): enforce git-diff fork coverage gate and colocate vendor sync runbook | A | 工具链 |
| #727 | 2026-12-11 | feat: add capability-manifest SDK with scoped tokens and local sideloading | C | DX-15 |
| #843 | 2026-12-11 | ci: dynamic harness dependency graph with decoupled freshness gate | A | CI |
| #733 | 2026-12-11 | feat: add unified SSH bridge for remote Terminal, Git, Diff, and Preview | C | DX-04 |
| #849 | 2026-12-11 | Generate token mirrors from design-platform.css via rebuild check | A | 工具链 |
| #735 | 2026-12-11 | feat: add external IDE importers and declarative workspace bundles | C | DX-03 |
| #839 | 2026-12-11 | ci: harden workflows and add zizmor and actionlint CI | A | CI |
| #887 | 2026-12-11 | refactor(guards): extract CSS outline scanner to keep check-regression-guards under 800 … | A | 工具链 |
| #799 | 2026-12-11 | refactor(qa): extract source-only desktop QA harnesses into tools/desktop-qa | A | QA 工具 |
| #771 | 2026-12-11 | feat(renderer): add shared IPC resilience helper and unified fallback UI | A | Electron 渲染器 |
| #782 | 2026-12-11 | perf(git): parallelize git status probes and batch remote URL lookups | A | Electron Git 性能 |
| #794 | 2026-12-11 | Enable ESLint on vendor/dsh-cloud and split monolith modules | A | 云代码规范 |
| #860 | 2026-12-11 | fix(triage): inject git identity, quiet dry-run, and Link pagination | A | 工具链 |
| #774 | 2026-12-11 | perf(live2d): eliminate WebGPU readbacks, gate sleep/hidden loops, batch chat layout, an… | A | 桌宠渲染性能 |
| #792 | 2026-12-11 | Standardize IPC error modes, typed validators, and unauthorized rejections | A | Electron IPC |
| #824 | 2026-12-11 | fix(a11y): unify shared focus-ring tokens across shells and add CI guard | A | Web 焦点环 |
| #827 | 2026-12-11 | Add keyboard accessibility primitives and terminal focus escape | C | DX-13 |
| #721 | 2026-12-11 | ci: wire bundled plugin tests into root test scripts and CI scope | A | CI |
| #851 | 2026-12-11 | Migrate remaining BrowserView usages to WebContentsView | A | Electron |
| #761 | 2026-12-11 | feat(i18n): add shared renderer i18n runtime and live shell:locale IPC | A | Electron i18n |
| #798 | 2026-12-11 | feat(a11y): roving tablist navigation and desktop chrome focus restoration | A | Web 无障碍 |
| #788 | 2026-12-11 | refactor(main): add shared desktop plugin installer helper and factory | A | Electron 插件安装 |
| #861 | 2026-12-11 | fix(cloud): enforce main-process dshHome for session export and import | B | 云 CLD |
| #818 | 2026-12-11 | Harden tunnel dispatch shell checks and control-port forwarding | B | 云 CLD |
| #840 | 2026-12-11 | ci: wire Whale UI typecheck and vendor/dsh-cloud static checks | A | CI |
| #820 | 2026-12-11 | feat(updates): expose DSH channel bridge with channel-aware feeds | C | DX-10 |
| #886 | 2026-12-11 | fix(lint): prune stale cloud-validation entries from layer-boundary-baseline | A | 工具链 |
| #833 | 2026-12-11 | perf(project-environment): batch ignore checks and parallelize git probes | A | Electron Git 性能 |
| #829 | 2026-12-11 | a11y: extend shared Wisle UI primitives with semantic labels and ARIA widgets | A | Web 无障碍 |
| #793 | 2026-12-11 | Expand fs-safe with shared file lock and runtime ESLint gate | A | Electron |
| #822 | 2026-12-11 | fix(a11y): remediate shared semantic tokens and split interactive control borders | A | Web token |
| #736 | 2026-12-11 | fix: add bounded crash recovery and overlay IPC guards | A | Electron |
| #823 | 2026-12-11 | a11y: add shared target-size tokens and ::before hit-area expansion | A | Web 无障碍 |
| #862 | 2026-12-11 | fix(cloud): enforce build-tool allowlist, env scrubbing, and native confirmation for han… | B | 云 CLD |
| #831 | 2026-12-11 | ci(android): split release-android.yml into build, sign, and publish jobs | A | CI |
| #795 | 2026-12-11 | refactor(mobile/web): layered acyclic app architecture, event bus & cycle gate | M | 移动端 |
| #859 | 2026-12-11 | security(cloud): enforce HTTPS for public cloud server origins | B | 云 CLD |
| #722 | 2026-12-11 | ci(remote): add targeted Vitest gate, post-prune werift probe, and LAN E2EE contract test | M | 移动端/远程 CI |
| #858 | 2026-12-11 | fix(cloud): enforce space and partition ownership on subprocess.kill | B | 云 CLD |
| #742 | 2026-12-11 | Centralize window geometry guards in shared module | A | Electron 窗口 |
| #746 | 2026-12-11 | fix(main): queue pre-ready activations until IPC and startup gate complete | A | Electron 启动 |
| #855 | 2026-12-11 | perf(stage4): 合入 Wave B/C 渲染动效降耗、工作台长会话封顶、Live2D 管线优化与打包/E2E 加固 | A | 渲染性能 |
| #852 | 2026-12-11 | feat: add upstream preload bridges, sidebar browser overlay, and keyboard parity | A | Electron preload |
| #787 | 2026-12-11 | dsh-cloud: flatten Open folder menu item, unify SessionTransferModal, and fix SSH enviro… | B | 云 CLD |
| #786 | 2026-12-11 | perf(cloud): add stat-validated caching and single-read device list evaluation | B | 云 CLD |
| #828 | 2026-12-11 | feat(dsh-whale): add shared accessible primitives for rows, menus, modals, and tabs | A | Web 无障碍 |
| #838 | 2026-12-11 | perf(dsh-im): pause idle channel supervisors and wake on save | B | dsh-im 性能 |
| #785 | 2026-12-11 | refactor(cloud): share one ESM validation module across desktop and mobile | B | 云 CLD |
| #836 | 2026-12-11 | fix(guards): read upstream npm key in verifyVendorForks and add tests | A | 工具链 |
| #734 | 2026-12-11 | feat(dsh-project): add bounded worker handoff context, projects_artifacts tool, and non-… | B | 并入 DX-23 |
| #796 | 2026-12-11 | Enforce full-layer boundary policy with ratchet and break updater cycle | A | 工具链 |
| #728 | 2026-12-11 | feat(bots,acp): add ACP worker backend for bot_work_start and bot_delegate MCP bridge | B | ACP worker 后端（DX-23 相关） |
| #718 | 2026-12-11 | test(dsh-remote): add pure-Node host unit tests and client UI interaction tests | A | 测试 |
| #739 | 2026-12-11 | feat: add Whale UI workbench tabs, workspace actions, and multi-window live file previews | C | DX-05 |
| #812 | 2026-12-11 | feat: expose dshDesktop.deviceInfo via harness-only IPC | A | Electron IPC |
| #842 | 2026-12-11 | ci(release): add SLSA provenance attestation and phased OS code signing | A | CI/签名 |
| #816 | 2026-12-11 | Sync Host ui-theme to nativeTheme on startup | C | DX-17 |
| #826 | 2026-12-11 | feat(a11y): add shared live-region announcer and semantic status helpers across surfaces | A | Web 无障碍 |
| #844 | 2026-12-11 | chore: remove obsolete AbortSignal feature guards and fallback polyfill | A | 清理 |
| #714 | 2026-12-11 | test: add unit tests for mobile reconnect, ICE editor, and host RPC validators | M | 移动端 |
| #835 | 2026-12-11 | perf(usage-panel): serve SQLite cache with SWR and parallelize incremental scans | B | dsh-usage-panel 缓存 |
| #789 | 2026-12-11 | perf(dsh-project): serve cached project listings and guard settleWorker fallback | B | dsh-project（已清退，见 DX-23） |
| #755 | 2026-12-11 | fix(harness-sync): clean up sync artifacts and check desktop forks | A | 工具链 |
| #832 | 2026-12-11 | ci: tighten path rules in scripts/ci-scope.mjs | A | CI |
| #815 | 2026-12-11 | fix(whale-ui): validate HTML5 DOM and decode CSS escapes in assertSafeSvg | A | Electron whale-ui 安全 |
| #775 | 2026-12-11 | feat(mobile-web): add accessible UI primitives, 44px touch tokens, and permission recovery | M | 移动端 |
| #725 | 2026-12-11 | feat(im): unified Group Room routing, capability-aware cards, and shared /task adapter | B+C | DX-25 |
| #779 | 2026-12-11 | perf(dsh-whale): pre-filter session events and index chatSessionId lookup | B | dsh-whale 性能 |
| #732 | 2026-12-11 | fix(launcher): preserve startTime in registry and use atomic writes | A | 启动器 |
| #802 | 2026-12-11 | chore(deps-dev): bump electron-builder from 26.17.0 to 26.18.0 | A | 依赖 |
| #738 | 2026-12-11 | feat(terminal): add OSC 133 command blocks and read-only agent bridge | C | DX-02 |
| #748 | 2026-12-11 | fix(cloud): track port-forward sockets on teardown and evict finished dev loops | B | 云 CLD |
| #724 | 2026-12-11 | feat(files): add workspace content search, inline tree CRUD, and in-file Find & Replace | C | DX-16 |
| #719 | 2026-12-11 | test: add targeted unit suites for dsh-whale, HTTP handlers, and shared dsh-im | A | 测试 |
| #763 | 2026-12-11 | feat: sync __DSH_LOCALE__ with live native shell localization | A | Electron i18n |
| #756 | 2026-12-11 | fix: enforce vendor fork guard npm pin, non-empty markers, and harness-sync CI scope | A | 工具链 |
| #741 | 2026-12-11 | fix(main): add fatal startup handler and pre-UI exit guard | A | Electron 启动 |
| #731 | 2026-12-11 | Migrate legacy macOS Keychain secrets and add recovery flows for Wisle upgrade | A | Wisle 旧版钥匙串迁移 |
| #800 | 2026-12-11 | chore(deps): bump koffi from 3.3.3 to 3.3.7 | A | 依赖 |
| #819 | 2026-12-11 | security(cloud-proxy): enforce proxy auth, Host validation, and guest origin blocking | B | 云 CLD |
| #737 | 2026-12-11 | feat(mobile): add interactive workspace terminal and automation panes | M | 移动端 |
| #773 | 2026-12-11 | perf(mobile/web): stream live assistant chunks with in-place patching and viewport virtu… | M | 移动端 |
| #752 | 2026-12-11 | feat(project): add integration branch workflow, conflict matrix, verification gate, and … | B | 并入 DX-23 |
| #813 | 2026-12-11 | security(git): validate remote/ref names and add --end-of-options | C | DX-28 |
| #723 | 2026-12-11 | Extract shared single-instance bootstrap with pre-ready gating and unit tests | A | Electron 启动 |
| #853 | 2026-12-11 | Sign Windows installer with SignPath test-signing in CI | A | CI/签名 |
| #769 | 2026-12-11 | fix(usage-panel): wire host cost sort, colocate tooltips, and add chart a11y | C | DX-14 |
| #803 | 2026-12-11 | chore(deps-dev): bump pnpm from 12.17.0 to 12.19.0 | A | 依赖 |
| #834 | 2026-12-11 | perf(git-diff): make untracked diff reads async and budgeted | A | Electron Git 性能 |
| #720 | 2026-12-11 | Add launcher, Update Center, and delta recovery guards and tests | A | 启动器 |
| #830 | 2026-12-11 | feat(a11y): add shared focus and inertness module across Wisle surfaces | A | Web 无障碍 |
| #846 | 2026-12-11 | chore(pet): remove unreferenced pet-live2d assets and obsolete exclusions | A | 桌宠资产 |
| #821 | 2026-12-11 | fix(mobile): make focus trap visit summaries and fix Git diff disclosures | M | 移动端 |
| #790 | 2026-12-11 | perf(dsh-whale): coalesce SSE snapshot broadcasts and pre-index gateway events | B | dsh-whale 性能 |
| #770 | 2026-12-11 | fix(dsh-project): add load/refresh error states, SSE status banner, and render memoization | A | dsh-project 客户端（已清退） |
| #765 | 2026-12-11 | feat(ui-diff): register diff shortcuts and roving hunk focus | C | DX-12 |
| #759 | 2026-12-11 | fix(whale): reveal one-time webhook secrets, surface load errors, and confirm deletes | B+C | DX-22 |
| #856 | 2026-12-11 | 修复主干 ESLint 复杂度与行数预算超限 | A | 工具链 |
| #845 | 2026-12-11 | refactor: migrate callers and delete four deprecated aliases | A | 清理 |
| #847 | 2026-12-11 | Remove orphaned IPC channels and dead Live2D stubs | A | 清理 |
| #841 | 2026-12-11 | Harden release and CNB mirror integrity checks | A | 发行工具 |
| #837 | 2026-12-11 | chore: add zero-dependency .githooks, npm run check, and AGENTS.md CI parity | A | 工具链 |
| #825 | 2026-12-11 | a11y: add shared status primitives, semantic shell fixes, and contract tests | A | Web 无障碍 |
| #768 | 2026-12-11 | perf(whale): scope useBotsState snapshots to selected slices | B | dsh-whale 性能 |
| #743 | 2026-12-11 | feat(star-prompt): add permanent opt-out, Escape dismissal, and browser-open dismissal | A | 推广提示 |
| #729 | 2026-12-11 | fix(launcher): prefer executable version and sync registry after delta | A | 启动器 |
| #817 | 2026-12-11 | Harden handoff packPath validation and deviceTrust scoping | B | 云 CLD |
| #814 | 2026-12-11 | fix(mobile-web-server): validate local Host and Origin on /ws upgrades | M | 移动端 Web 服务 |
| #811 | 2026-12-11 | fix(project): block executable extensions and bundles in openPath | C | DX-29 |
| #810 | 2026-12-11 | fix(runtime-links): enforce parent realpath containment in removeRuntimeLinks | A | 工具链 |
| #801 | 2026-12-11 | chore(deps-dev): bump knip from 6.43.0 to 6.44.2 | A | 依赖 |
| #791 | 2026-12-11 | refactor(main): extract leaf window registry, theme bus, and circular-dependency lint gu… | A | Electron 重构 |
| #767 | 2026-12-11 | Sync ECharts colors and Carto basemaps on live theme switches | A | whale-ui 图表主题 |
| #762 | 2026-12-11 | feat(approval-popup): add keyboard shortcuts and inline keycap hints | C | DX-08 |
| #760 | 2026-12-11 | fix(mobile): replace dead reconnect with re-pair action and persistent connect errors | M | 移动端 |
| #758 | 2026-12-11 | chore(dsh-acp): sync bundled dsh-acp to upstream 0.5.0 | B | dsh-acp 0.5.0 |
| #757 | 2026-12-11 | feat: add localized failure page and custom-scheme recovery actions | A | Electron 失败页 |
| #754 | 2026-12-11 | feat: probe POSIX login shell at startup and cache environment | C | DX-19 |
| #753 | 2026-12-11 | feat(desktop): port receipt-backed CLI command manager to macOS and Windows menus | C | DX-09 |
| #726 | 2026-12-11 | feat(mobile): add cross-session approval inbox and OS notifications | M | 移动端 |
| #784 | 2026-12-11 | perf(main): add stat-validated root snapshot cache with single-pass scan | A | Electron 性能 |
| #783 | 2026-12-11 | perf(cloud): add short-TTL catalog cache and singleflight coalescing | B | 云 CLD |
| #780 | 2026-12-11 | perf(cloud-proxy): stream upstream HTTP responses directly with backpressure | B | 云 CLD |
| #777 | 2026-12-11 | feat: add scheduled upstream DSH dry-run conflict triage monitor | A | 工具链 |
| #715 | 2026-12-11 | Harden mutation gate scoping and security guard tests | A | 工具链 |
| #713 | 2026-12-11 | fix(delta): handle 0-byte entries in zip extraction | A | 启动器 |
| #716 | 2026-12-11 | security(ipc): unify window frame guards and add subsystem IPC tests | A | Electron IPC |
| #749 | 2026-12-11 | feat(launcher): honest slim preview, desktop tab handoff, and inert gating | A | 启动器 |
| #751 | 2026-12-11 | refactor(mobile): split connection details into focused settings panes with plain copy | M | 移动端 |
| #747 | 2026-12-11 | fix(dsh-whale): scope bot settings image paste to root profile view | A | Web |
| #745 | 2026-12-11 | fix(update-center): stream live progress, map command errors, and show inline proxy vali… | A | 启动器/更新中心 |
| #744 | 2026-12-11 | Harden delta journal writes, recovery, and installer renames | A | 启动器 |
| #854 | 2026-12-11 | 架构与安全演进（B1-1~B1-7）：统一脱敏底座、策略插件、3 阶段项目编排、群组 DAG、IM 强鉴权与多分区云隧道加固 | B | DX-24 |
| #809 | 2026-12-10 | 自定义面板优化：悬浮覆盖、光学毛玻璃主题、暗色 iframe 对齐与 dsh-pad 沙箱导航守卫 | B | dsh-pad（REL-P02） |
| #808 | 2026-12-10 | 阶段 3 网络与连接稳定：云端隧道重连看门狗、Harness 网关心跳与启动器重连 UX | B | 云 CLD + Host 网关心跳 |
| #807 | 2026-12-10 | 阶段 3 Wave A：主进程空转与多视图生命周期、前端流畅度及内置插件/MCP 懒加载 | B | 内置插件/MCP 懒加载（Electron 部分为 A） |
| #806 | 2026-12-10 | 阶段 2：官方 Host 协议薄包装、插件事务加固与实包 E2E 验收 | A | Electron Host 薄包装 |
| #805 | 2026-12-10 | 阶段 1：配置存储解毒、冷启动加速、dsh-im 懒加载与前端显存/流式渲染优化 | B | dsh-im 懒加载（Electron 部分为 A） |
| #778 | 2026-12-10 | fix(ui): 统一全页面与全主题表面配色及光学半透材质 | A | 视觉 |
| #712 | 2026-12-09 | feat: 光学毛玻璃与窗口材质升级、云端设备修复及底部环境弹窗重构 | A | 视觉；云设备修复归 CLD |
| #711 | 2026-12-09 | fix(composer-beam): 还原单束极光炫光美学与核显外晕支持 | A | 视觉 |
| #710 | 2026-12-09 | feat(whale): 借鉴 Orca 升级大肥鱼模式 P0+P1 核心能力 | B+C | DX-26 |
