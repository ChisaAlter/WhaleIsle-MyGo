# 鲸屿 MyGo 核心架构与技术路线

更新：2026-12-02（对账基线：`origin/main@d0264ffc`）。状态：路线 A 与 A2+2A+3A 持续生效；默认 Host Pin 已统一至 `0.2.2-rc.5`（单一来源 `scripts/runtime-pin.json`），`internal/app/*` 已收口为 10 个深模块、三大架构守卫历史欠债清零，PR #223/#224 启动关键路径根治与 [系统优化方案](docs/route-a-system-optimization-20261117.md) M6 实机四门禁已全量通过。以下合同是现行架构与交付基线，完整实测记录见该方案阶段记录。

## 1. 产品决定：路线 A（零浏览器纯粹原生极速编码客户端）

鲸屿 MyGo 是 `Deepseek-Harness-Desktop`（鲸屿本体）的原生极速版，定位为与 Electron 鲸屿本体互补共存（各自使用独立用户数据目录，原版数据可按需一次性复制过来）的纯原生高性能编码利器。它严格做到：

1. **日常编码零浏览器常驻（铁律）。** 日常启动、对话、文件浏览、Diff 对比、原生终端、原生 Project/鲸鱼娘/用量统计/设置与更新，全程严格保持 **0 个常驻 WebView2 进程**。彻底退役 `pluginui` 隐藏双运行时、33 个 `mirror*` 镜像与 22 处 JS 字符串注入。
2. **第一等保留 DSH Host 后端能力。** 100% 承接 DSH 的模型、工具、MCP、Skill、权限与后台任务；原生客户端直接通过 Mux RPC 与 SSE 与 DSH Host 交互，不设浏览器中转。
3. **三项拍板决策（A2 + 2A + 3A）：**
   - **决策 1（方案 A2 - 显式单窗按需兼容工作台）**：退役全仓后台隐藏 WebView2 双运行时；保留极简加固的 `pluginslots.Gateway`，仅提供显式单窗口兼容工作台按需打开，窗口关闭时立即调用 `closeWebViewHost()` 彻底销毁 WebView 进程，禁止隐身常驻。
   - **决策 2（选项 2A - 插件能力画像与纯原生分流）**：探测插件 `package.json` 真实能力画像（`pure-host` / `hybrid` / `web-ui-only` / `mcp` / `skill`），解除 MCP/Skill 一刀切拒装；市场与插件列表默认开启「纯原生可用」过滤，全量切换时清晰标注 `web-ui-only` 兼容徽章与提示，绝不触发隐藏浏览器。
   - **决策 3（选项 3A - 静态资产外置与 Pad 卡片墙退役）**：桌宠取消 `assets/anime4k.js` 默认 `//go:embed` 内嵌（保留源码文件不删），打包脚本默认不强绑 `pet-render-assets`；随 `pluginui` 同步彻底退役 `internal/pad/` 与 `internal/ui/pad/` 卡片墙，安装包大幅瘦身。
4. **生产构建与发布打包基线（`-tags release` 与 `--slim` 裁剪）：**
   - **生产发行构建剥离测试面**：生产发行二进制（`scripts/package.ps1` 与 CI 构建）统一采用 **`-tags release`** 与 `-trimpath`，彻底剥离 `third_party/mygo` 中的全部测试钩子、`WindowDriver` 与 `Tester` 驱动注入面（`go tool nm` 实测 0 匹配），消除生产环境外部注入隐患；日常本地 `go test` 默认无 tag 保持全兼容。按2026-11-17用户决定，主 EXE 不设置体积硬门限；构建只记录最终字节数，继续保留 release 配置与测试符号剥离检查。
   - **生产发布安装包动态裁剪**：打包脚本 `scripts/package.ps1` 与 `scripts/nsis/whaleisle.nsi` 默认遵循 3A 外置 `pet-render-assets` 与 `--slim` 运行时裁剪。裁剪只剔除能力用不到的那一半：`office-to-pdf` 保留加载器 `@deepseek-ai/libreoffice-kit`（3.85 MB）与其通用 WASM 引擎 `@deepseek-ai/libreoffice-kit-wasm`（`dsoffice.wasm` 127.8 MB），只剔除可选的原生引擎 `@deepseek-ai/libreoffice-kit-win32-x64`（原生包缺失时 kit 按文档回退 WASM）；`speech-to-text-sensevoice` 保留 `sherpa-onnx-node` 与平台包 `sherpa-onnx-win-x64`（23.45 MB），两者缺一即不可运行。图像核心 `@img/sharp-win32-x64` 继续保留。`scripts/session-runtime.mjs capabilities` 在打包时校验每一对加载器/引擎，缺任何一半就抛错拒绝出包；`internal/harness/extra_overlay.go` 不再按目录内容禁用插件，避免把安装包自身的能力静默关掉。相对原先「保留 127.8 MB 引擎却剥掉 3.85 MB 加载器」的包，恢复成本约 27.4 MB。

**MyGo 不设启动器，保留原生加载页（2026-11-18）。** 自动启动本地 Host 时，主窗口先显示原海面加载页，工作区及会话列表就绪后在同一窗口进入工作台。启动失败可在加载页重试或查看诊断；关闭自动启动时直接进入工作台，由用户手动启动 Host。首次账户引导、登录后台、托盘和导入保护沿用原有合同。组件、导入、启动诊断和更新按需打开。旧 `quitAfterStart` 只保留读取兼容。鲸屿本体不受此决定影响。

本文件确立路线 A 的架构基线。历史验收记录继续描述其当时版本，领域用语见 [GLOSSARY.md](GLOSSARY.md)。

## 2. 已核对的基线与版本差异

### 2.1 设计依据，不自动升级现有运行时

| 对象 | 2026-11-13 核对结果 | 对设计的影响 |
| --- | --- | --- |
| MyGo 源码 | `main`，`da4b7d14`，存在未提交改动 | 渐进迁移，保留现有工作 |
| 本体本地源码 | `43b9c0a61b6ed6fb1e4ed9579efac6263b27e350`；内置 DSH 源码包版本 `0.2.1-rc.4` | 是当前接线的重要参考，不等于上游最新 |
| DSH 上游 `master` | 查询时为 `e8f7b93a344964de3dca1ace9e72b6e4d6de87cb`，包版本 `0.2.2-rc.2`，Node 要求 `>=24.9.0` | 新扩展契约需单独接入，不能复用旧版兼容结论 |

上游原始考察提交固定在上述记录，见第 12 节。源码版本、实际选中的 Host、安装包与运行实例分别记录。本文不授权改动本体仓库，也不静默升级用户插件。

#### 2026-12-02 现行基线与四版本支持矩阵（`origin/main@d0264ffc`）

- **单一 Pin 来源**：`scripts/runtime-pin.json` 锁定当前默认产品 Host 版本 **`0.2.2-rc.5`**（`stageDirNames: ["runtime-0.2.2-rc5", "runtime-0.2.2-rc2"]`），由 `scripts/package.ps1`、`scripts/perf-interaction.ps1`、`scripts/qa-gate-zero-webview.ps1` 与 `ui-compare/run.mjs` 统一消费。
- **四版本受支持 Host 矩阵**（与 `scripts/session-runtime.mjs`、`internal/harness/session_runtime.go` 同步）：
  - `0.2.1-rc.2`（`687f282e8625c6b8d11ff58211a90524be2e4317`）
  - `0.2.1-rc.4`（`504a01a9578abc2c6f1fb896b1dc322c9fe24f66`）
  - `0.2.2-rc.2`（`ddac96760b6edf8fa0fe17cbdcf0b512f4c12b2c`）
  - `0.2.2-rc.5`（`9c2670d3bce5275e0d1610272958121af87787bb`，当前默认 Pin）
- **可复现 Fork 装配管线**：`scripts/harness-fork/`（`pin.json`、`fork.mjs`、`stage.mjs`、`resolution/dsh-v0.2.2-rc.5.patch`）锁定上游 tag tree hash、本体 23 个 carry 包清单与 `packages/bundle/base/cordis.patch.yml` 组合契约（SHA-256 `3876227e1c1d0fb55610977e2504f2a459dd334a5ce8ee59c78f4b37005173bb`），任何缺失或补丁漂移在打包前直接失败。
- **Windows 渲染与历史工程闭环**：PR #201 已合入原生 DXGI `EnumAdapterByGpuPreference(HIGH_PERFORMANCE)` 选卡，完成双显卡热/冷路径收敛；Issue #7 已关闭，PR #181 已按三段拆合并完成闭环。

### 2.2 “左侧自定义空间”不是文件工作区

产品上称为**扩展空间**：用户在左侧打开插件提供的独立功能区域。它不要求绑定本地目录，也不天然属于某个会话。

上游最新实现中，新增左侧入口的主要组合是：

- `sidebar.panellist`：注册左侧导航入口，声明 `id`、标签、排序和图标内容。
- `main`：注册同一标识对应的主内容面板；通过 `ctx.layout.selectPanel(id)` 导航。
- `sidebar.panellist.actions`：左侧“更多”区域的扩展动作。
- `ui-entry-customization`：提供“浏览更多插件”“创建你的插件”；还覆盖会话 View 和右侧栏的创建入口。

`main` 中保留键 `conversation` 承载会话；其他键默认不注入 Session 绑定。插件需要会话上下文时，必须通过其实际声明的服务和作用域取得，不能由 MyGo 悄悄绑到当前会话。

本地 rc.4 中另有 `sidebar.nav.tab` + `sidebar.page`：它们切换的是左栏内部浏览区域，并非上述主面板入口。这两个旧插槽已不在本次核对的最新侧栏契约中。它们只由对应旧版本 Adapter 处理，不作为新架构的统一协议。

新版还存在 slot factory、`hoc` 等组合机制。插件可能包裹或替换宿主内容，不能把全部扩展理解成“增加一个按钮或表单”。

## 3. 总体结构：一个 Host，两类呈现，一个操作归属

```text
Go 应用装配与生命周期
  ├─ 原生工作台（日常编码 0 常驻浏览器）：聊天 / 草稿 / 文件 / Diff / 终端 / 窗口
  │     └─ 业务投影与命令 → DSH 会话连接（Mux RPC & SSE 直连）
  ├─ 方案 A2 显式按需兼容入口（仅显式单窗触发，关窗即 closeWebViewHost() 销毁进程）
  │     └─ pluginslots.Gateway → 显式兼容工作台按需呈现
  └─ 桌面能力：Git / 文件 / 系统集成 / 更新 / 数据兼容
                         ↓
                选定版本的 DSH Host（pin 单一来源 scripts/runtime-pin.json，当前 0.2.2-rc.5）
                模型 / 工具 / 插件 / MCP / Skill / 权限 / 持久会话
```

- **Host 是业务权威。** 会话、模型调用、工具、权限、插件状态使用 Host 的既有合同；Go 不另建一套执行引擎。
- **Client Runtime 是前端扩展权威。** 有效插槽、组件、依赖注入、作用域、优先级和卸载由 DSH 前端运行时解释；Go 不直接执行插件脚本。
- **原生工作台是核心呈现权威（零常驻 WebView2 铁律）。** 已支持的核心数据直接从 Host 投影成原生界面，不依赖隐藏网页逐节点供图，日常启动与长程编码保持 0 个常驻浏览器进程。
- **同一用户动作只有一个执行归属。** 同一发送、停止、审批或工具交互，不得由原生与浏览器两套界面同时接管。

两类呈现共享 Host 不代表可以直接共享任意客户端私有状态。跨呈现导航、草稿交接、审批归属都需要明确 Interface。

## 4. 模块职责与 Interface

沿现有包逐步形成以下深模块；表内是职责归属，不要求立即创建同名目录或统一重命名。

| Module | Interface 对调用方提供什么 | 内部负责什么；现有落点 |
| --- | --- | --- |
| 应用生命周期 | 启动、切换 Host、退出；发布连接代次 | 进程、窗口、任务保护、恢复；`internal/harness` 与主程序装配 |
| DSH 会话连接 | 当前能力、查询、命令、事件订阅 | RPC、Mux、鉴权、断线恢复与版本 Adapter；`internal/dsh` |
| 会话工作流 | 会话视图快照、草稿操作、提交/停止、交互应答 | 消息投影、归属、恢复与结果关联；`internal/store/session`、`interaction`、`composer` |
| 扩展协调 | 插件能力画像、按需打开显式兼容窗口、释放归属 | 能力画像探测、版本映射、按需 `pluginslots.Gateway` 仲裁；彻底退役 `pluginui` 隐藏双运行时 |
| 桌面能力 | 显式目标上的文件、Git、终端、窗口操作 | 平台实现与权限核验；`internal/desktop` |
| 原生呈现 | 消费快照，产生带目标的用户意图 | 排版、焦点、选择、滚动和反馈；`internal/ui` |

每个 Interface 同时明确输入、生命周期、失败结果、取消语义与资源归属。连接代次、会话标识和页面租约由负责模块统一维护，不让每个按钮重新实现一遍。

视图、观察订阅、业务操作和持久数据具有不同寿命。离开页面释放绘制资源及页面读取；已受理任务继续由会话、Project或仓库模块跟踪。操作回调先按自身身份释放占用，再判断当前视图是否接受结果，不能因视图失效跳过收尾。各模块锁不跨网络、磁盘或其他模块回调持有。

主程序逐步只保留装配、平台入口和模块连接。业务状态机不再持续扩充进 `mainState`；按完整工作流迁出，而不是把一个大状态机机械拆到多个文件。

**2026-12-02 模块拆包与三大架构守卫终态（`origin/main@d0264ffc`）：**

- **`internal/app/*` 已收口为 10 个深模块**：`assistant`、`dirpicker`、`gitwork`（取代旧 `gitpr`）、`launcher`、`market`、`project`、`skills`、`startup`、`updater`、`workbench`（S1–S4 迁出完整工作流并移除全部 10 个遗留路由派生 `*Open` 投影字段）。`cmd/whaleisle/main.go` 现为 **6,265 行**，`mainState` 经 Go AST 实测收敛至 **327 个字段**，`cmd/whaleisle/*.go` 共 **361 个文件（199 个非测试文件）**。
- **三大架构守卫历史欠债清零**：
  - `errcopy`（`internal/errcopy/testdata/carriers_baseline.txt`）：**0 行 / 0 违规 / 0 字节**；
  - `uipurity`（`internal/uipurity/testdata/baseline.txt`）：运行期 UI **0 条**，全仓仅余 CLI 代码生成器 `internal/ui/design/gen/main.go` 1 条；
  - `designguard`（`internal/ui/designguard/testdata/baseline.json`）：`metrics` **0 条**，全库仅余 `theme/*` 官方 8 个调色板文件共 **444 处**颜色定义。

UI 绘制与输入回调只读稳定快照、提交意图。网络、磁盘遍历、插件加载和重型解析移出 UI 线程；保存或命令失败以原始工作流可恢复的方式返回界面。

## 5. DSH 插件分流与方案 A2 显式按需兼容

### 5.1 按贡献与能力画像分流（选项 2A）

通过读取插件 `package.json` 中的 `dsh`、`contributes`、`engines` 等字段探测其真实能力画像，不按插件名称写死特判：

| 能力画像 | 定义与典型特征 | 执行与呈现策略 |
| --- | --- | --- |
| `pure-host` | 仅贡献后端工具、MCP、LLM、后台任务或 Cordis 服务 | 100% 在 DSH Host 中原生执行，原生客户端直接调用，零浏览器介入 |
| `mcp` / `skill` | MCP Server 或独立 Skill 集合 | 解除一刀切拒装，直接挂载至 DSH Host，原生工作台完全支持 |
| `hybrid` | 兼具 Host 工具能力与扩展设置/状态面板 | 后端能力原生直接调用；前端扩展面板按需通过 A2 显式单窗打开 |
| `web-ui-only` | 深度依赖 DOM/React/网页重度自绘的前端插件 | 市场默认「纯原生可用」过滤屏蔽；切换全量视图时标注警告徽章，用户显式打开时进入 A2 窗口 |
| 桌面专属服务插件 | 依赖 Electron 内部私有 API 的旧版插件 | 接入支持的桌面 Adapter；缺失的专属服务显式提示不兼容，不虚构实现 |

### 5.2 方案 A2：显式单窗按需兼容工作台

在路线 A 下，彻底废弃后置常驻的隐藏 `pluginui` 双运行时（89 文件）、33 个 `mirror*` 镜像与 22 处字符串注入补丁。
针对低频必须使用的 Web UI 插件，采用 **方案 A2**：
1. **显式触发**：仅在用户显式点击特定插件的“打开独立面板/工作台”动作时，通过 `pluginslots.Gateway` 创建独立的单窗口。
2. **生命周期绑定**：窗口离开、关闭或切换其他设置标签时，立即调用 `closeWebViewHost()` 彻底终止 `msedgewebview2.exe` 进程，绝不隐身驻留。
3. **零常驻保证**：主程序启动、日常聊天、文件查看与 Diff 期间，进程树中 `msedgewebview2.exe` 计数恒等于 0。

### 5.3 静态入口、Host 能力和动态贡献分别确认

安装清单只能说明包存在，不能证明前端已启动、具有权限或赢得某个插槽。前端模块图也不能代替实际注册结果。

默认原生目录使用包的静态声明和当前 Host inventory。静态声明只证明有可打开入口；已启用后端能力由 Host 确认。任意动态 Slot、factory、HOC 与遮蔽关系只在用户显式打开 A2 后由真实 Client Runtime 确认，不运行隐藏浏览器预先发现。

兼容窗口中的扩展协调通过当前 Client Runtime 观察：

- 已选中的有效注册项及其 owner、registrant、稳定标识、排序和解析后的标签；
- Slot 作用域、目标会话、内容修订与加载/失败状态；
- 可以通过公开服务调用的导航，以及由原 owner 签发的动作句柄。

这是 **MyGo 内部 Interface**，不是假设上游已有一个统一“空间列表 RPC”。仅跨进程传递数据、身份与有限动作，不传递 React 组件、闭包或任意待执行脚本。

兼容窗口存活期间，注册项更新、语言变化、禁用、卸载和 HMR 后重新发布动态目录；关闭后撤销动作资格，仅保留稳定导航身份。Go 不重复实现 SlotRegistry 的优先级、遮蔽、factory 或 `hoc` 算法。静态原生入口不冒充动态贡献已生效。

### 5.4 版本 Adapter 的职责

每个支持的 Host 发行输入绑定源码提交、构建产物、协议与前端契约。升级时核对实际变更，并在 Adapter 内处理旧、新契约，避免 UI 到处判断版本号。

- 现有 `0.2.1-rc.2` / `0.2.1-rc.4` 使用路径按其原合同保留，并与 `0.2.2-rc.2` / `0.2.2-rc.5` 共同受四版本矩阵约束；新版扩展能力不能成为旧路径启动的前置条件。
- rc.4 的侧栏区域导航和新版主面板导航分别映射，不能简单改名互换。
- 新版本改变或撤销的接口明确标记；未知贡献保留在 DSH 原始组合中，不凭字段相似度强行原生渲染。
- 只有完成该版本对应的真实插件与核心工作流验收，才扩大“受支持版本”范围。上游包版本号不是兼容性证明。

## 6. 扩展空间的完整使用流程

### 6.1 左侧导航

会话/工作区浏览与扩展空间是不同导航对象。扩展空间至少有稳定身份、当前标签、排序、有效状态和其原始导航目标；主面板 ID 按上游语义保留。

原生导航可承载明确的数据与普通动作。插件图标或导航项若包含不可序列化的交互、包裹或自定义渲染，使用其兼容表面，不把任意组件转成截图按钮或文本替代品。

原生静态入口沿其声明排序；A2 内有效贡献沿当前真实注册结果排序。固定行为沿用对应上游版本的保留范围：本次核对的最新版 Pin 是区域内存状态，插件重载后恢复默认；不擅自新增永久 Pin 存储。

### 6.2 创建自己的空间

左侧“更多 → 创建你的插件”承接 DSH 的真实 Creator 流程：

1. 通过对应版本的工作区/会话流程定位创建目标，使用 `cordis` 预设准备新会话或可复用空会话。
2. 把“创建一个带左侧栏入口的 DSH 插件。”作为可审阅草稿加入；保留已有文字、引用和附件，按上游规则追加。
3. 由用户审阅并发送。仅打开入口或准备草稿不调用计费模型、不自动安装、不授予额外权限。
4. 插件开发、安装、启用与重载继续使用 DSH 的插件机制；声明性入口由安装目录更新，动态贡献在显式兼容工作台中确认并呈现。

工作区或预设不可用时显示真实原因并保留草稿，不创建一个 MyGo 私有的“伪空间”代替。会话 View、右栏工具的创建入口遵循各自区域的上游合同。

### 6.3 打开、切换与恢复

- 打开空间时保留核心会话草稿、滚动锚点、选区和文件编辑状态。空间导航本身不创建、切换或发送会话，除非插件自己的有效动作明确如此定义。
- `main` 面板用原 owner 和 `layout` 导航服务打开；旧左栏区域只在对应旧版本 owner 内呈现，保留 `wide`、展开与作用域等输入。
- 应用自己的路由引用只保存稳定标识和 Host/profile 身份。原插件状态仍由 DSH store、Host 或插件管理；临时句柄、Cookie 和随机代理地址不持久化。
- 重新打开时重新解析当前注册项。禁用或卸载后撤销页面动作；不存在的空间显示“该扩展已不可用”，允许返回会话，不覆盖已有草稿。

现有 `custompanel` 是 Bot 作用域的声明式面板库，继续保留其数据和入口；它不等于 DSH 扩展空间，也不作为 DSH 插件兼容实现。

## 7. 原生与 Web 的交接、资源及安全

### 7.1 兼容容器复用上游，不复制一个浏览器

复用现有 `pluginslots` 网关、WebView/helper、DSH 模块加载与 Cordis 组合。优先走公开导航服务；旧版缺服务时的 DOM 定位只能留在受版本限制的 Adapter 中，不扩展成主协议。

**不再把通用 DOM → Go 控件镜像作为扩展路线。** 任意 React/CSS、富文本编辑器、弹层与 `hoc` 由显式兼容工作台呈现；已经退役的 `pluginui/mirror_*` 不恢复为后台发现或截图投影路径。

**生成式 UI（OpenUI Lang）一律原生渲染（2026-11-23）。** 日常路径中只有 HtmlView、YouTube 与已发表的可视化回复 HTML 使用 Web 引擎，且仅在用户点击之后于显式 A2 兼容工作台中打开；会话内联位置显示静态快照或占位，不因绘制自动启动浏览器。SVG 与其余一切媒体在日常路径中原生呈现，绝不启动浏览器进程。

### 7.2 资源成本如实计入

默认编码路径不启动 Client Runtime；已安装前端插件也不会隐式改变这一条件。需要执行动态前端的功能由用户显式打开，成本计入对应兼容场景。

- A2 保持一个有效兼容窗口，关闭、导航离开或 Host 换代立即撤销资格并销毁其资源，不隐藏驻留。
- 前端持续能力以兼容窗口存活为条件；关闭前端不停止 Host 已受理的后台任务。
- Project交付HTML、聊天交互附件、网页/文件预览与浏览器缩略图同样遵守显式启动。默认原生视图可显示已有静态预览，不因绘制自动启动脚本或浏览器。
- 用户启用的桌宠、动态壁纸、语音和远程继续保留偏好，单独报告资源成本；不能静默关闭功能以满足默认配置指标。
- 容器崩溃或重建不重发 prompt、不重放副作用。暂不可确认的提交显示待确认，通过既有 Host 查询恢复。

### 7.3 单一交互归属

原生视图与完整兼容工作台分别有呈现租约。本桌面同一会话的用户提交与交互应答通道，同一时刻只允许一个有效 owner；这不限制 Host 后台任务、其他会话或其他获准客户端的正常执行：

- 原生模式由会话工作流处理提交、停止与交互；扩展容器只处理其已授予的扩展表面动作。
- 进入完整兼容工作台后，原生对应控件停用并退出该会话的交互应答归属；只读观察可继续。
- 交接使用公开服务或明确的版本 Adapter。待处理的审批、提问和提交先在原 owner 收束或保持原位；无法安全交接时提示完成当前交互后切换，不自动回答或取消。
- 草稿和附件按明确的导入/导出合同交接，不从 DOM 文字重建。合同未具备时保留原草稿并明确提示，不猜测同步。

新的操作在受理时携带当前连接代次、目标身份、视图/贡献修订和动作归属。Host 重启、页面重载或注册撤销后旧动作失效。保持现有在途操作的完成合同，不因为 UI 更新而取消已被 Host 接受的任务。

### 7.4 信任与能力

- DSH Host Cookie 留在 Go/受控传输内，插件页面经精确 Host 的临时网关访问；不放入 URL、日志或浏览器脚本。
- 普通扩展页面不开启通用 MyGo native binding。文件、命令、终端和系统操作走 DSH 权限或明确授权的桌面能力；同名工具不获得额外信任。
- 后端插件仍有其 Host 执行权限；WebView 隔离不等于把已安装的 Host 插件全部沙箱化。
- 切换 Host、退出 profile 与关闭租约时撤销相应连接和动作。插件缺少平台服务时定位到具体服务，保留卸载、禁用和返回核心工作台的可用路径。

## 8. 核心体验的实现约束

### 8.1 草稿、提交与恢复

草稿以工作区/会话及编辑版本明确归属。发送以用户本次提交快照为单位；受理后只清理匹配稿，不清掉用户后续输入。失败、断线与取消保留用户内容；结果未知时先查真实状态，不盲目重发。

会话工作流区分准备、请求发出、Host已受理、持久消息确认与结果待确认。发出前原子保留最小请求身份和草稿/附件归属；确认接管后退休记录。切会话仅结束完整历史呈现，不结束未确认提交的轻量观察；已受理操作不以页面超时转回普通失败重试。

审批、提问、工具动作与实际请求关联，显示真实目标和风险；重新连接不能重复批准一次性操作。输入法组合期间的 Enter、Esc、快捷键与停止行为要按真实系统输入验证。

### 8.2 呈现性能与一致性

长对话按可见区域呈现，Markdown/代码按内容修订缓存，仅增量更新受影响内容；翻页、流输出和折叠维持用户滚动锚点。输入框、工具过程、设置和文件视图使用统一状态反馈与设计原语。

Store 分开冻结持久历史与流式尾部：复用历史投影不改变 Trajectory 的完整 journal 语义，不把聊天的替换规则用于轨迹。公开 `Snapshot()` 保持独立可变的深复制；只读 `FrameSnapshot` 可共享不可变的嵌套数据，但重叠 handle 的消息顶层数组独立，旧修订不被新写入修改。同长度旧记录或 boundary 的内容变化也必须失效。平铺数组发布仍有历史规模成本，视口化不等于流式全链路 O(1)。

虚拟化只裁剪绘制，逻辑文本是选区与复制权威。未进入视口的中间行仍必须完整复制；Diff选区明确左右栏和段落范围。文件Stat、MIME读取、网络盘与重型解析进入有归属的后台准备流程，UI输入和绘制只使用快照。业务事件不能丢弃，重绘通知可以合并。

Windows Project 新建托管 worktree 使用 `compact-v1` 物理布局：`%USERPROFILE%/.whaleisle/worktrees/<profile-key>/w-<workspace-key>`。目录键只负责稳定映射，Project/workstream ID、分支、基线和创建回执不缩短；不同 DSH home 分桶隔离。路径生成、所有权验证、执行目录授权和清理共用同一布局实现，不接受回执中任意目录为授权。旧回执按原布局读取，不在在途任务使用时自动移动；用户选择的目录始终留在原位。该目录存放真实工作树，不是可随构建回收的临时目录，卸载与磁盘清理不得按缓存删除。

启动分别记录原生首帧、Host Ready、工作区 Ready。默认桌面让当前工作区优先完成初始化（以 `sessions.WorkbenchBaseline()` 为严格门控放行 `marketCoordinator().WorkspaceReady(client)` 与 `modelCatalog` 重试，并将 `settings.describe`、`refreshReferencedCredentials`、`refreshProviderDiscovery` 等非首屏读取错峰至 Tier B），再由同一库存 owner 加载非关键插件库存；用户显式打开管理页、设置或 A2 时可立即读取，不以工作区成功为前置。Host 换代撤销旧释放资格，库存延后不代表必要工作被消除。同时 MyGo 已移除启动期并发扫盘预热 `warmup.go`，并为子进程默认注入隔离的 Node v24 `NODE_COMPILE_CACHE`，消除磁盘/Defender 争抢与重复模块编译成本。

默认路径优先让用户完成任务。装饰动画、玻璃和桌宠不进入核心动作的必经链路；保留用户已有外观设置，必要时提供可逆的低效果模式。

视觉基准（2026-11-23）：产品的视觉标准是 **coss ui**（coss.com/ui，MIT，`cosscom/ui`）——以它的 tokens、组件解剖与动效为准，取代与 Electron 原版的视觉对齐；原版仅保留为功能与信息内容的对照参考。主色跟随 DSH Host 主题 accent（`--dsw-alias-state-business-primary`，即 `theme.Accent`）。壁纸与毛玻璃效果改为可选外观主题，默认关闭。

按用户 2026-11-23 的决定：壁纸与毛玻璃是一套可选外观主题，默认关闭；存量 profile 仅当其配置里已有本地壁纸路径时迁移为开启，其余保持默认。外观设置提供一个开关即可恢复整套主题，不拆散为逐项配置。

## 9. 数据、安装与升级

保持 MyGo 独立安装身份：`ai.deepseek.harness.gui.mygo`、独立安装目录与更新通道，以及独立的用户数据目录，不覆盖 Electron 安装，也不与本体共写同一份 profile。

用户数据目录按优先级解析：`WHALEISLE_USER_DATA`（测试与隔离运行）> `%APPDATA%\WhaleIsle-MyGo\data-location.json` 记录的位置 > 本版本默认的 `%APPDATA%\WhaleIsle-MyGo\data`（macOS 为 `~/Library/Application Support/WhaleIsle-MyGo/data`）。记录必须留在数据目录之外——放在数据目录里的记录无法说明数据目录在哪；因此 MyGo 的配置根 `%APPDATA%\WhaleIsle-MyGo` 只保存记录，默认数据目录是它下面的 `data` 子目录。记录读取一次即缓存（`UserDataDir` 在热路径上），写入走同目录临时文件加 rename 原子替换；记录损坏或缺失字段、以及记录指向的目录不存在时，都回退默认、写日志，并在窗口首次绘制前用原生对话框说明记录内容与当前默认路径，给「退出并修复路径」与「以默认位置继续」两个出口，避免在用户未确认前就向默认目录写入；设置行的同一提示让回退可见。修改位置由设置中的「数据位置」应用：原生目录选择器、非空/绝对路径/不得与当前目录互相包含/不得位于安装目录内/不得包含记录本身/写入探针必须成功这些校验失败时明确说明原因与相关路径，不回退；通过后写入记录并走既有任务保护的重启（`withTaskProtection` 的 `restart`），正在运行的任务仍被拦截，重启用 `mygo.App.Relaunch()` 完成，使新进程按记录打开目录。重启后生效、不删除原目录，新位置从空开始。`WHALEISLE_USER_DATA` 或隔离模式指定的目录优先级高于记录，这两种运行下该栏只读并说明原因，避免写入一条重启后会被忽略的记录。首次运行计划与记录读取都在进程内缓存一次、在导入或位置变更后失效，不在渲染帧里遍历原版目录。

首次在空数据目录启动且检测到原版 `%APPDATA%\Deepseek-Harness-Desktop` 有数据时，提供一次性导入：复制不移动、不删除、可跳过、可重入。导入复用 `internal/desktop/importer` 的目录扫描与事务（`dsh-home` 下的会话、技能、MCP、设置、预设、附件），`config.json` 按原字节原子发布，`credentials.json` 经 `internal/credentials` 读取后写入目标 profile——写入权规则由该包决定，不直接复制密文信封，目标 profile 用自己的密钥重新封装；凭据写入失败只记录并继续，不阻断其余迁移。结果写入目标目录的 `first-run-import.json`：完成的导入写 `done`，中断的写 `partial` 并在下次启动继续补完，只有用户明确跳过才写 `skipped`，对话框无法显示不算回答。插件不在首次导入中重装，由插件页负责；需要时可在设置里再次运行同一次迁移。

保留账号、凭据、会话、草稿、文件、插件配置、未知配置字段和既有入口。使用原 owner 的配置写入与冲突处理；不能用第二份插件状态库覆盖 Host 的权威状态。

应用可以共存安装；共存不等于任意共享文件支持无锁并发写。默认的数据目录已经分开，只有用户显式把 MyGo 的记录指向原版目录（或反过来）时才回到共享写场景；那时按真实锁与冲突合同处理，未覆盖的跨进程写入不得承诺安全。

凭据保存使用读取基线与已编辑字段，加载失败不能提交空草稿；macOS cgo与非cgo路径都保持受支持原版可读格式。仅MyGo遵守的锁不能证明Electron并发写安全；共同写入机制缺失时，保存路径保留草稿并要求明确写入权，不扩大为聊天启动限制。

桌面共享凭据调用显式的 `OpenSharedProfile` / `SaveSharedProfile` / `UpdateSharedProfileNamespace` 入口，私有 Store 保留原有读写合同。当前 Windows 共享保存取得 Chromium profile 锁；非 Windows 尚无双方认可的仲裁机制，拒绝共享保存并保留编辑，读取继续可用。SSH 的共享 profile 读取也不在缺写入权时自动迁移旧明文配置。恢复非 Windows 共享编辑，需要先落实共同写入权并完成对应平台验收。

远程配对码只做一次性交换，业务请求沿正式设备认证。网关设置由同一工作流应用：配置已保存和运行态已关闭分开，关闭后撤销准入及旧授权并释放监听和自有进程。

发行构建与CI消费统一参数，记录最终生产EXE体积但不设大小硬门限。安装准入只认可MyGo身份。按2026-11-17用户决定，Windows发行默认不做平台签名；正常打包与默认更新保持一致，对最终安装包字节生成并校验checksum、blockmap、大小和版本，保留受信下载来源及安装身份约束。文件散列证明完整性，不代表已验证平台发布者。调用方明确要求签名或指定发布者时继续严格校验；有签名步骤时必须先签名再生成元数据。更新完整持久化安装包身份及ready后才公布可安装，失败与回退保留用户数据。

运行时升级采用候选验证、显式选择与可恢复交接，记录 Node、Host 与插件输入。运行任务的升级/退出继续受现有任务保护；失败保留可用版本，不通过清空 profile 恢复。

Windows完整安装在新目录就位后、写入新注册及退休旧载荷之前，由安装器内嵌的 `whaleisle-integration --check-installation` 检查新候选。检查使用新建合成profile及候选自带Node/vendor，必须取得原生窗口、Host、工作区和插件库存就绪；180秒未就绪或进程提前退出即沿现有事务恢复旧目录。探针进程在创建时加入独占Job，整个进程树退出后才回收合成profile并返回结果；诊断保存到 `%LOCALAPPDATA%/mygo/installation-health.json`。该检查不读取真实账号或运行用户任务，不承诺某个真实profile的业务数据迁移已通过。显式shell-only开发包仍不启动其未携带的Host。

## 10. 路线 A 实施顺序与交付批次

2026-11-17 起按[系统优化方案](docs/route-a-system-optimization-20261117.md)的 M0–M6 推进。下面保留此前五批改造的历史范围与记录，不代表本轮所有接受项已通过；审查 F01–F19 的当前状态由新方案记录。

### 批次 1：退役 `pluginui` / `pad`、落地方案 A2 与 Host 切换 `0.2.1-rc.4`（Wave 1 已完成）
- 物理整包删除 `internal/desktop/pluginui`（89 文件）与 `internal/pad`（3 文件），退役 33 个 `mirror*` 镜像与 22 处字符串注入。
- 落地方案 A2 显式按需单窗兼容工作台（`closeWebViewHost()` 关窗即销毁，绝不隐身驻留）。
- `internal/harness` 优先切换至 `0.2.1-rc.4`，生成轻量 `--patch` overlay 禁用 HMR 500ms 轮询。

### 批次 2：主程序大拆包解耦、0 Hz 空闲休眠与原生中文输入法根治（Wave 2 已完成）
- 将 `cmd/whaleisle` 95 个文件拆分为 5 个单向依赖的深模块（`internal/app/{project,assistant,updater,market,launcher}`），解除跨全局 `dshMu` 锁竞争。
- 现状核对（2026-11-23）：5 个 `internal/app` 模块已存在，但业务状态仍集中在 `cmd/whaleisle` 的 `mainState`（约 430 个字段、363 个文件），尚未按完整工作流迁出；批次 2 完成的是依赖方向的模块边界，不是业务状态的迁出。
- 终态核对（2026-12-02，`origin/main@d0264ffc`）：`internal/app/*` 已扩展至 **10 包**（`assistant`、`dirpicker`、`gitwork`[取代旧 `gitpr`]、`launcher`、`market`、`project`、`skills`、`startup`、`updater`、`workbench`），S1–S4 已移除全部 10 个路由派生 `*Open` 投影字段；`cmd/whaleisle/main.go` 现为 **6,265 行**，`mainState` Go AST 实测收敛至 **327 字段**，`cmd/whaleisle/*.go` 共 **361 总 / 199 非测试文件**；`errcopy`（0/0）、`uipurity`（运行期 UI 0）、`designguard`（metrics 0）三大守卫清零收口。
- 窗口后台/无待渲染时挂起 1 Hz 强唤醒心跳，消除空闲自旋；以击键事务状态锁存替代 10ms 墙钟窗口，根治中文 IME 组合输入回车误发送。

### 批次 3：UI 虚拟列表视口化、流式选区保持与市场 2A 界面接入（Wave 2 已完成）
- `internal/ui/chat` 引入按 Turn 分段缓存；`files`、`diffsurface`、`sidebar` 接入 `ui.List` 视口虚拟化。
- `third_party/mygo/ui/textselection.go` 引入逻辑坐标解耦，滚出可见视口时仅跳过绘制而不清零选区。
- 市场接入 2A 能力画像，默认开启「纯原生可用」过滤并清晰标注 `web-ui-only` 兼容徽章。

### 批次 4：打包 3A 瘦身、零浏览器门禁脚本与构建存储收敛（Wave 2 已完成）
- 落实决策 3A：`scripts/package.ps1` 默认不强绑 `pet-render-assets`，历史阶段默认 Vendor/Node 曾切换为 `runtime-rc4` 并启用 `--slim` 运行时裁剪；2026-12 终态下 `package.ps1`、`perf-interaction.ps1`、`qa-gate-zero-webview.ps1` 与 `ui-compare/run.mjs` 已统一消费 `scripts/runtime-pin.json`（默认 `0.2.2-rc.5` / `runtime-0.2.2-rc5`）。
- 生产构建引入 `-tags release` 剥离测试钩子；原 Windows amd64 95 MiB 体积门限已按用户决定撤销，符号剥离检查保留。
- 新增零浏览器自动化门禁脚本 `scripts/qa-gate-zero-webview.ps1`（BFS 递归进程树断言 `msedgewebview2.exe == 0`，并已接入 `scripts/long-path-scan.ps1` 的 Win32 `\\?\` 长路径扫描与超时时间线留存）。
- CI 工作流早期覆盖 5 个 `internal/app/*` 及 39 包 `-race`，现已由 `internal/cicoverage` 自动核验覆盖全部包与架构守卫。

### 批次 5：实机性能基准测定与同条件对照验收（Wave 3 已完成）
- 在干净真机上启动同条件对照，测定冷启动进入稳定态耗时 0.33s（比 0.1.1 提速 57.1%）、带 Host 工作台就绪 1.08s（比 0.1.1 提速 68.97%）。
- 验证整树 WorkingSet 262.60 MiB（初始相比 Electron 0.3.14 降低 34.6%）；主界面工作台内存 312.50 MiB（相比 0.1.1 下降 12.7%）。
- 达成 0 Hz 待机：15 秒静置 CPU 增量 0.03%（相比 0.1.1 下降 76.9%）；整树严格 0 个 WebView2 进程。
- 产出真实瘦身安装包 242.28 MiB（净减 59.17 MiB / -19.63%）。

## 11. 验收决定什么可以宣称

### 11.1 实机性能基准测定结果与客观边界

以下为此前 Wave 3 的特定版本实测记录（Windows x64，16 逻辑核心；**空隔离数据目录，非真实用户 profile**），不作为本轮当前候选的性能结果：性能随机器、系统缓存和负载而变，跨机器不可比，数值只用于同机同条件的前后对照。新版分别测量原生首个可交互帧、Host Ready、工作区 Ready以及UI/Host资源，使用系统优化方案中的测量口径。

**性能门禁口径统一说明（2026-11-18 取消绝对预算 / 2026-11-23 恢复交互性能门禁）。** 2026-11-18 取消的是「3 秒工作区启动 / 0.5% 120s 空闲 CPU」这类跨机不可比的绝对数值预算（保留为同机参考观测）；**2026-11-23 用户批准恢复并硬化 `scripts/perf-interaction.ps1` 的 8 项同机交互性能门禁作为现行交付门禁**，在目标 Windows 机器上使用真实用户数据目录的快照副本、真实二进制/窗口/渲染器、后台窗口投递消息输入测量：
1. `build p95 ≤ 8 ms`；
2. 单帧最大 `frame max ≤ 50 ms`；
3. 超过 16 ms 的帧 `≤ 5%`；
4. 进程每帧分配 `≤ 10 MiB`；
5. 插件页分配 `≤ 50 MiB`；
6. 空闲 `idle == 0.0 fps`；
7. 日常路径 `msedgewebview2.exe == 0` 且 `ebwebview_dirs == 0`；
8. `every step found`（10 项交互步骤全部命中）。
结构性清理期间的中间 PR 不得回退任何一项指标；完整门禁在交付验收时统一适用，数值仅在同一台机器的前后对照中有效。

1. **已实施完成并实测通过的量化指标**：
   - **日常编码零常驻浏览器（铁律达成）**：`scripts/qa-gate-zero-webview.ps1` 实机递归进程树检测 `msedgewebview2.exe == 0`，`EBWebView` 缓存目录未生成。
   - **冷启动与工作台就绪耗时**：空隔离冷启进入稳定态耗时 **0.33 s**（相比 0.1.1 0.77s 提速 **57.1%**，超越 Electron 对照 0.36s）；带 `0.2.1-rc.4` Host 的完整工作台就绪耗时 **1.08 s**（相比 0.1.1 3.48s 提速 **68.97%**）。
   - **内存占用表现**：空隔离初始整树 WorkingSet **262.60 MiB**（相比 Electron 0.3.14 401.60 MiB 降低 **34.6%**）；完整工作台主界面 UI 进程 WorkingSet **312.50 MiB**（相比 0.1.1 358.09 MiB 下降 **12.7%** / -45.59 MiB）。
   - **空闲待机 CPU 消耗（0 Hz 待机达成）**：空隔离启动态（Host 未拉起阶段）15 秒静置 CPU 增量 **0.03%**（62.5 ms，相比 0.1.1 0.13% 直降 **76.9%**）。
   - **二进制与安装包减重**：`whaleisle.exe` 瘦身至 **91.37 MiB**（-11.18%）；NSIS 安装包瘦身至 **242.28 MiB**（相比 0.1.1 301.46 MiB 净减 **59.17 MiB** / **-19.63%**）。
2. **客观边界与 `2026-12-02`（`main@d0264ffc` / `0.2.2-rc.5`）M6 四门禁实机终验数据**：
   - **M6 四门禁全绿终验（同机 Windows x64，`0.2.2-rc.5` 共享运行时，无 `dshd-remote`）**：
     - **Gate 1（Release 构建与符号剥离）**：`third_party/mygo` `TestReleaseBuildStripsTestHooks` PASS；生产 `whaleisle.exe` **`99,853,312` 字节（`95.228 MiB`**，SHA-256 `25aa6cf0145d5485ad14e88f8780cac6a028d912f1f1a243b0d68fb947294ad0`）；`go tool nm` 核验 `0/12` `forbiddenSymbols` 命中。
     - **Gate 2（Zero-WebView2 启动与 30s 静置，Win32 `\\?\` 长路径扫描）**：`-WorkbenchOnly` `window.created = 384.53 ms`、`WebView2 = 0`；`-RequireWorkspaceReady -TimeoutSeconds 60 -IdleSeconds 30` 稳态 `workspace.ready = 21,838.93 ms`（`events_ready→workspace.ready` 仅 **`174.1 ms`**，`plugins.inventory_ready = 40,366.38 ms` 严格后移至工作区就绪之后）、`WebView2 = 0`、`EBWebView = 0`、30s Idle 采样 `desktop CPU = 0.771%` 单核、`host CPU = 13.884%` 单核（含后台 `pluginInventory` 落定）；紧接编译的首次冷页缓存触盘曾在 `host.readyline` 前触发 60s 超时，详见系统优化方案冷启动边界记录。
     - **Gate 3（`perf-interaction.ps1` 8 项交互性能硬门禁）**：**8/8 PASS（exit 0）**，`ready = 8,976.0 ms`、`build p95 = 2.2 ms`、`total p95 = 5.0 ms`、`max frame = 20.9 ms`、`>16 ms = 0.4%`、`alloc/frame = 9.3 MiB`、`plugin alloc = 7.4 MiB`、`idle = 0.0 fps`、`WebView2 = 0`（`0 EBWebView dirs`）、10/10 步骤全命中。
     - **Gate 4（`package-shared-local.ps1` 完整 Windows 安装包）**：生成 `WhaleIsle-MyGo-Setup-0.0.0-dev.exe`，**`187,491,939` 字节（`178.806 MiB`**，SHA-256 `5f077667e4efc0fe15020b13ee3fe9cd5b0b79e9a96d5432d93a6775ad263cca`），`session-runtime.mjs verify` PASS、零 `dshd-remote`、`-CleanStage` 自动回收阶段目录通过。相对早期携带 `dshd-remote` 的 `242.28 MiB` 历史包净减 `63.47 MiB`（`140–160 MiB` 仍仅作远期估算，不列作交付承诺）。
   - **上游 `0.2.2-rc.5` 运行时尚待优化边界（只读上游 `runtime` 未篡改）**：MyGo 侧 PR #223/#224 已消除 `warmup.go` 并发扫盘、`pluginInventory/list` 关键路径抢跑与 Attach 期非关键 RPC 并启用 `NODE_COMPILE_CACHE`；剩余绝对启动耗时与单次库存扫描延迟主要来自上游运行时本身（`dsh-hmr` `lastInputs === undefined` + `ignoreInitial: false` 导致就绪态无条件 `reconcileProfile()` 全量清缓存、`PluginPackages.metaOf()` 无缓存同步 `~319` 次 `readPluginMeta`、`cordis` 热路径 `new Error()` 捕栈、`web-app` 携带 72 项浏览器 UI 插件以及冷页缓存加载海量松散 ESM/CJS 模块的冷启动瓶颈），待后续上游 `deepseek-harness` 版本根治。

### 11.2 同条件对照规则

同一设备、窗口/DPI、模型与插件集合，使用隔离的等价数据副本；分别比较本体标准模式、本体精简模式、MyGo 原生版。记录源码、实际 EXE、Host/Node、启用插件和实际进程树。核心-only 与含前端扩展两种配置分别报告，不混用结果。

### 11.3 核心与扩展接受场景

- 中文输入法组合、连续编辑、选择/复制、附件与草稿；提交中切换会话、失败后继续编辑。
- 持续流输出时阅读旧消息、翻页、折叠工具、打开 Diff；停止后可正常续聊。
- 真实审批/提问、拒绝与允许一次、Host 断线/重启；无重复执行和错会话响应。
- DSH 插件安装/启用后的左侧空间、会话 View、右栏、设置贡献；Creator 仅准备草稿。
- 重名/替换贡献、作用域变化、禁用/卸载、HMR、空间打开时 Host 重启；撤销旧动作并保留用户状态。
- 至少一个依赖完整组合的核心界面扩展，验证完整兼容工作台和单一交互归属；不以普通面板通过代替所有插槽兼容。
- 安装覆盖 MyGo 自身、数据恢复和退回已支持版本；不触碰本体安装和真实用户数据。

真实界面检查使用隔离候选与获准的观察方式，不接管用户正在使用的桌面。自动测试、构建与源码检查分别服务上述风险，不能替代实际输入、呈现和插件生命周期；也不为文档编写提前搭建测试平台。

## 12. 原始依据与维护规则

### 原始依据

上游固定提交：`e8f7b93a344964de3dca1ace9e72b6e4d6de87cb`。

- [版本与 Node 要求](https://github.com/deepseek-ai/deepseek-harness/blob/e8f7b93a344964de3dca1ace9e72b6e4d6de87cb/package.json)
- [主布局与 main 插槽合同](https://github.com/deepseek-ai/deepseek-harness/blob/e8f7b93a344964de3dca1ace9e72b6e4d6de87cb/packages/client/ui-layout/src/client/index.ts)
- [新版侧栏合同](https://github.com/deepseek-ai/deepseek-harness/blob/e8f7b93a344964de3dca1ace9e72b6e4d6de87cb/packages/client/ui-sidebar/src/client/contract/slots.ts)
- [侧栏注册、排序与导航](https://github.com/deepseek-ai/deepseek-harness/blob/e8f7b93a344964de3dca1ace9e72b6e4d6de87cb/packages/client/ui-sidebar/src/client/index.ts)
- [创建插件入口与草稿行为](https://github.com/deepseek-ai/deepseek-harness/blob/e8f7b93a344964de3dca1ace9e72b6e4d6de87cb/packages/client/ui-entry-customization/README.zh.md)
- [hoc 插槽的组合语义](https://github.com/deepseek-ai/deepseek-harness/blob/e8f7b93a344964de3dca1ace9e72b6e4d6de87cb/.agents/notes/implemented/architecture/2026-11-03-hoc-slot-kind.zh.md)

现有实现依据：[插件网关](internal/desktop/pluginslots/gateway.go)、[固定原生贡献观察](internal/dsh/native_contributions.go)、[Bot 声明式面板](internal/store/custompanel/store.go)、[旧视图 Adapter](docs/plugin-slot-views.md)（注：原 `internal/desktop/pluginui` 镜像已在 Wave 1 全量退役删除）。这些是迁移输入，不代表已符合本文全部目标。

### 路线维护

涉及核心工作流、模块拆分、插件/自定义界面、Host 升级、性能或发布兼容的修改，先读本文相关章节，明确受影响合同，再实施和验收。

普通内部重构不需要重新讨论已定路线。若要更改原生/Web 分工、插件兼容合同、数据权威、安装身份或把某项性能数值列为验收条件，先把原因、取舍、迁移和验收影响写回本文，并由用户确认路线变更。旧计划、局部测试或单个插件的便利不自动覆盖本基线。
