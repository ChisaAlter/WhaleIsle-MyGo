# Wisle → MyGo：Host / 运行域逐项对齐台账

> Wisle 快照之后（至 `8ddbc8951dc`，2026-12-17）的 200 个 PR 分类与 MyGo 回填见 [增量对标台账](wisle-parity-delta-20261217.md)；本表行与状态未因此改写。

参考：固定 Wisle 源快照 `e06b372c7ecfbb69d0d2b15990ebff73658fb271`。目标：MyGo 隔离分支 `codex/wisle-native-parity`（底提交 `e6ab1feb`）当前源码。运行证据仅来自本机只读 `runtime-0.2.2-rc5/vendor`、纯计算器和合成 Host；不是已经打包、启动现场 Host、连接真实数据、或证明整个 Wisle 安装版的记录。桌面壳与发行的细项分别由各自台账管理。[此前摘要](wisle-native-parity.md) 不替代下表。

**判定**：「已验」指本轮实际跑过所列本地入口/夹具；「已有」指当前实现或前波证据，未在本轮重跑；「未验」须补输入或实际夹具；「待接」指尚无可启用的同等合同；「保留」是明确的 MyGo 边界。ID 不随顺序或结果重排。每行分别追到入口、权限和真实结果，不能把控件出现或 RPC 200 当完成。

## Project（含普通 Team 的边界）

| ID | Wisle 可达入口 | MyGo 授权和服务／真实结果 | 证据与状态 |
| --- | --- | --- | --- |
| PRJ-01 | `vendor/dsh-project/client/client.js` Project 列表、归档筛选和打开项目；`lib/http.js:285–313`。 | 原生 Project/observer 通过当前已认证 Host 列举、打开同一受权工作区的原 Lead；没有结果不生成替代 Lead。 | **已有** `internal/projectflow/client.go`、`internal/app/project/flow.go`；未对现场重新登录。 |
| PRJ-02 | Project 创建与目录定位。 | 从已登记目录打开正常的新建/Lead；Host 先 `directory/check`，`create` 带请求 ID，返回 Project/Lead 身份；本地目录换绑只由原生桥、已登记根和 Host 更新入口负责，不当成跨项目复制。 | **已有** `projectflow/client.go`、`projectbridge/source/main/dsh-project-directory-patch.js:28–64`、`TestProjectDirectoryRebind*`；既有 bridge 只给 `directory/update`，不是通用直写桥。 |
| PRJ-03 | 任务标题筛选，`client.js:3336–3361,6204–6238`。 | 输入始终先只筛已加载页面；用户显式选择「搜索项目需求页」才用已认证 `requests/list` 顺序读当前、交付、取消、归档的同项目页，只显示标题/版本及来源类别，点结果读原要求。查找不改普通分页、滚动、阅读顺序，不为搜索调用逐条详情或写入。跨项目或异常游标拒绝整个结果；达到安全页数／显示上限或观察到分类变化显示部分结果。 | **已验** `internal/projectflow/request_search.go`、`internal/app/project/request_search.go`、`internal/ui/projects/request_filter.go`；复用原生中英筛选夹具和一条传输合同，覆盖后续页及归档命中、精确展开、异项目拒绝。既有协议没有原子搜索快照，不保证并行变动时的绝对全集。 |
| PRJ-04 | 项目重命名、暂停、恢复、归档。 | 项目主视图与当前同代 Host 绑定；现有 `rename/stop/pause/resume/archive/restore` 按 Project 层操作，恢复项目不宣称启动旧要求；停止不等于工作已完成。 | **已有** 随附 `lib/service.js:1414–1418`、`projectflow/lifecycle.go`、`app/project/team.go`。对照原版“删除项目及可选归档关联会话”不是这个入口。 |
| PRJ-05 | 删除 Project，含可选关联会话处理，`client.js:211–224`。 | 当前可信 Project 仅生命周期归档/恢复；没有标准原子删除记录与影响清单。不能以目录清理或会话归档替代。 | **待接**；需要不可逆确认、精确受影响的会话、项目版本和恢复/失败回执，合成材料验只删除明确目标。 |
| PRJ-06 | 要求队列、移动、取消和恢复，及历史读取。 | 当前 Host 版本内串行 `requests/queue` 验 `requestRevision`、归属和状态。当前需求队列的恢复或重排不是单个 worker Task 的 Retry。 | **已有** `dsh-project/lib/queue.js:40–80`、`TestRequestQueueUsesSourceProjectionAndRevisionContract`。 |
| PRJ-07 | 已交付要求归档与恢复。 | 锁内校验生命周期、完成交付和当前活跃工作，返回 `{requestId,archivedAt}`。同 Host/Project/导航的 MyGo 核对正整数/显式 null，无法确认就只读目录，不再次发送。没有按前端显示版本执行的 CAS。 | **已验（定向回归）** `TestRequestCardsAndArchiveAuthority`、`TestQueueSubmissionKeepsRenderedHostAndRoute`。无真实要求归档。 |
| PRJ-08 | Task 的批准按钮，`client.js:2711,5512` → `lib/http.js:234–242`。 | 参考 `service.js:661–676` 在 Project 锁内持久 `approved=true`，只对本 Task，并可重复读回。当前 0.1.0 的原生工具审批 `approvals.js:33–65` 绑定当前 Agent、委派和 run，**不是**给 Task 写入批准位；没有 0.2 任务批准命令。 | **待接**；需要真实 Owner/Project/Task/revision 绑定的持久批准收据。暂停项目也须允许获授权的纯审批落盘，不自动启动。 |
| PRJ-09 | Task 重试按钮，`client.js:2715,5528` → `lib/http.js:245` → `runner.js:575–600`。 | 参考先在同一项目锁内从可重试状态置为 queued，清理本次结束信息，运行中或已解决则拒绝。MyGo `retry-draft` 只放到原 Lead 草稿等待用户确认，不发消息，不等于持久重试队列。 | **待接**；兼容 Host 必须提供同 Task、同旧版本→新队列状态的回执，且暂停项目实现“已排队，未启动”。 |
| PRJ-10 | 批准/重试之后，**请求的 Task** 实际开始。 | 参考 `service.js:678–687`、`runner.js:531–572,602–608` 检查 `dispatchedIds.includes(taskId)`，paused/archived、未批准、无联系人或 host admission 失败不发车；旁边另一个 Task 开始不能作证。当前 0.1.0 命令表无替代直写，`service.js:188–224,1439` 明确要求真实 Agent provenance。 | **待接**；见下方同一 fixture 的 paused/ready/旁路 case。必须见目标的 durable worker/dispatch receipt，不能把返回 queued、任何普通对话发送或工具要求当起跑。 |
| PRJ-11 | 审阅→已解决、Task 停止／删除、工作树合并／清理；`lib/http.js:234–280`。 | Stop 有现成分配/Host 归属管道；参考的 `PATCH status` 只准 resolved/review，另有可能唤起兄弟任务的效果。目前无等价直写、删除或 merge 路径；既有项目差异预览／回滚核对不等同合并，不能用裸 Git 替代。 | Stop/预览 **已有**；终端状态 PATCH、删除以及归并 **待接**；需明确 ID、版本、干净工作树与具名回执、不可逆二次确认。 |
| PRJ-12 | Project 记忆储存、检索、添加、元信息、归档/删除；`lib/http.js:98–202`。 | `store/read/write` 只用于当前 Project 允许的 notes/preferences/charter/research-hosts，写入原子文件并保留系统区；不是参考独立主题及自动整理。 | 已有安全允许清单；主题 CRUD/自动整理 **待接**，不能扫描私人目录或改存储表。 |
| PRJ-13 | Project 资料库读取及引用增删，`lib/http.js:207–220`。 | 本机 UI 有实际已准入的交付/工作区材料读取和原生引用；兼容参考的资料库持久引用增删不是临时文件选取。 | 读取 **已有** `app/project/browsers.go`、`projectflow/materials.go`；同 scope 的引用 CAS、撤销和异项目否决 **待接**。 |
| PRJ-14 | 向人提问、复核、回复、直接执行分工。 | 原生读取提问归属和指定 Lead，用户主动点击现有**答复**时走既有答复路径；准备重试/恢复草稿是另一个不发送的路径。禁止将上述任一作为 Task Owner 批准。 | **已有** `app/project/requests.go:839–918`；此轮未实际发送。 |
| TEAM-01 | 普通 Agent Team 任务板、当前成员或历史成员。 | `ui/projects/team_action.go` 和 `projectflow/team.go` 有绑定原 Team/session 的原生阅读与受权停止；普通 Team 不因此取得 Project 特权或任务授权。 | **已有** 当前/历史列表、成员目标；真实 worker lifecycle 与未观察到的营销行为不记同等。 |

### PRJ-15：可复验的 Project 0.2.0 只读兼容候选

`scripts/wisle-project-candidate.ps1` 从固定参考清单逐文件核验后，在临时目录装配 11 个源包文件和完全合成的项目资料；第二进程没有写权限、子进程或监听，使用随附 rc.5 的真正 Connection 来签发并核验内存凭据，加载的 102 个运行时模块逐项匹配封闭图。覆盖参考 `vendor/dsh-project/lib/{http,store}.js` 的真实 `GET /projects-api/projects`，保留已登记合成目录、原 Lead、暂停和队列计数。候选由脚本复建，不写入当前 runtime，不复制参考 UI，也不调用完整 Project 插件。

```powershell
.\scripts\wisle-project-candidate.ps1 `
  -ReferenceRoot 'C:\AI\Wisle-reference-e06b372c7e' `
  -RuntimeRoot 'C:\AI\WhaleIsle-MyGo\runtime-0.2.2-rc5'
```

- **已验**：候选胶囊摘要 `61ec12300942325a7c7e5332ec73d6d8b2eff44448b2b982048134987d88ebc2`；实际 rc.5 的合成 Owner 200、无身份 401、同凭据错来源 403；胶囊自己的只读入口拒 POST 405 和未开放详情 404，合成项目文件字节不变。未启动 WebServer、ProjectService、Agent 或 Git，不打开工作树或对外请求；临时夹具已清理。
- **当前产品不能直接换包**：随附 `dsh-project@0.1.0` 走 MyGo 的 `projectflow.Client.List` → pluginrpc 请求/关联 ID 与结果信封；参考 0.2.0 用上面的原始 GET/list，字段为 `name/workspace/counts`，不带现有 `available/title/canonicalWorkingDirectory` 语义。离线输出的 `productReady: false` 不代表需要访问真实账号；下一步可在隔离新制品中写显式版本化的**只读**原生列表适配，然后以当前已授权的工作区、同 Host、无陈旧回执为准入，独立验收映射与拒绝。不可把 `paused` 或空列表冒充旧版本完整的 queue/lifecycle 协议。
- **不要扩大读范围**：候选全量 `ProjectService` 构造器的 `primeSync()` 会试图恢复并写回被中断任务（`lib/store.js:167–194`）；项目详情里的 `readMemoryFiles()` 能迁移或重建索引（`lib/memory.js:219–228`）。本次刻意不挂两条路径。批准、重试、目标任务真正开始（PRJ-08～10）仍须受信的兼容写合同、真实 Host 运行权限及新制品证据，不能用此次只读结果代替。

## 自动化

| ID | 入口 | 授权和服务／结果 | 证据与状态 |
| --- | --- | --- | --- |
| SCH-01 | 自动化目录、搜索/筛选、详情及记录。参考 `ui-schedule/src/client/index.ts`。 | 目录、历史、运行会话由同 Host/租约的 `internal/store/schedule` 与原生 UI 读取；针对离线、未知、正在加载不伪装成空目录。 | **已有** `TestScheduleRecommendationsRequireAnAuthoritativeUnfilteredEmptyCatalog`、`TestDeliveryHistoryCapturedOwnerAndCursor`。 |
| SCH-02 | 推荐、新建会话并预填。 | 只在当前工作区/Host 尚未发送的草稿中更新，显式模板选择、保留已有独立草稿；不会因此创建定时任务或发送会话。 | **已有** `TestScheduleRecommendationsOpenOnlyAnUnsentDraft`、`TestScheduleDraftPrefill*`。 |
| SCH-03 | 手工直接创建、选择投递目标或修改已存在目标。 | `schedule/create` 与 `schedule/edit`，只可选择同 Host 已登记工作区/会话；编辑使用原规则快照和目标读回。保存启用不等于立即投递，是否触发由 Host 决定。 | **已验** 复用 `TestNativeManagedTaskLifecycle`，合成新 session 目标后切换已存在会话；不运行真人任务。 |
| SCH-04 | 每月某日、短月顺延至月底；Custom RRULE。参考 `ui-schedule/src/client/editor-timing.ts:71–105`。 | 继承当前隔离树的原生 `rrule_editor.go`、`panel.go` 与 `store/schedule/edit.go`，保持 `DTSTART` + `BYMONTHDAY=n,-1;BYSETPOS=1`，复杂规则保留原字节语义；只有显式编辑发送 timing，Host 验 rule，客户端核对读回。 | **已验** 复用 `TestNativeManagedTaskLifecycle` 覆盖 31 日创建、重开、原样保留复杂规则与显式编辑；直接调用随附 rc.5 **纯时间计算库**验证 2028 年 2 月 29 日、2030 年 2 月 28 日、30 日月份及隔月，未启动 scheduler。 |
| SCH-05 | 有日期锚的每 N 分钟、小时、天、周。参考 `editor-timing.ts:71–105`。 | 新增原生「从指定日期重复」及分钟／小时／天／周、间隔、多星期、起点和时区，沿已受权的 `rrule` wire。只复原能用原生预设无歧义表达的规则，其余保留为自定义。固定秒数、旧日／周和 Cron 模式未被替换；不计算或自行启动派发。 | **已验** `TestB27AnchoredRecurrenceWireKeepsSavedAnchorAndCustomRules`、扩充既有生命周期夹具、真正随附 rc.5 纯时间库复核上海隔周双日、纽约跨 DST 隔天及 UTC 小时/分钟。未启动 Host 或实际执行任务。 |
| SCH-06 | 暂停、恢复、立即运行和查看结果。 | 控件核对当前任务和最新视图。Run 接口只收 ID，MyGo 最新预检不是服务端 CAS；确认默认取消，及时读回匹配投递目标，显示“消息投递”而非“助手跑完”。 | **已验** `TestNativeManagedTaskLifecycle` 的合成旧视图/取消为零写、一次显式确认、记录同 Host 会话链接。保留真实任务、实际模型执行未验。 |
| SCH-07 | 删除单条、清理所有已结束规则。 | 未有所属会话的 `new` 不开放单项删除。已审核随附 rc.5 的 `schedule/deleteInactive` 单次 Host 原子删除已结束；界面说明跨筛选/工作区及运行记录影响，默认取消。 | **已有** `TestEndedBulkCleanup*`、`TestNativeEndedBulkCleanup*`；不承认自定义 Host，也未删除任何真实记录。 |

## IM、手机和远程

| ID | 入口 | 授权和服务／结果 | 证据与状态 |
| --- | --- | --- | --- |
| IM-01 | 普通平台接入、渠道配置、绑定会话/助手、扫码。参考 `vendor/dsh-im/plugin-src/client/index.js:254–323`。 | 原生 `internal/ui/im/{settings,channel_setup,channel_bindings}.go` 指向已登录 Host 对应渠道和确认，扫码成功只证明渠道连接，不能据此认定该渠道已批准某个人为唯一 Owner。 | **已有** 原生渠道/挂接夹具；没有登录、真实扫码或收发。 |
| IM-07 | 普通渠道的工作区绑定、代理预设和交付位置。 | `internal/ui/im/channel_bindings.go:14–53` 的 Save 受当前渠道/Bot/Host scope 限制，回到已认证连接，只由现有存储更新目标。不能据此发送一条真实消息，或把已有平台帐号的授权扩展到另一个接收人。 | **已有** `internal/ui/im/parity_workspace_test.go` 和 `bound_inputs_test.go`；不连真实个人帐号。 |
| IM-02 | AI Office 工作区配置。 | 原生 `internal/ui/im/office.go` 独立处理当前 Host 与工作区，不与普通渠道 Owner 控件混用。 | **已有** `internal/ui/im/office_test.go`，未联系外部组织。 |
| IM-03 | Owner 状态：`/dsh-im` + `access/status`。 | 参考 `single-owner-rpc.mjs:61–82,123–190` 只给匹配 channel/bot 且获授权的请求脱敏投影。随附同名 `@xmanrui/dsh-im@3.0.1` 集成包不带该注册；不以渠道二维码或客户端 badge 代替。 | **待接** 限明确版本/目标能力声明后，先只授权状态读，不靠发送写请求探测。 |
| IM-04 | 批准一个待处理 Owner。 | 固定参考 `single-owner-rpc.mjs:84–95` 接受显式确认及当前 request/挑战；兼容 Host 应绑定同 bot/渠道、单一所有者和幂等消息，返回持久决定。 | **待接**：有过期/错 bot/本人已经绑定/重复这几类零副作用证据前不挂 UI。 |
| IM-05 | 拒绝待处理 Owner。 | 参考同文件 `96–105` 要求明确确认、精确请求；不是断开 bot 或删除配置。 | **待接**；只收匹配决定回执，禁止触达真实请求。 |
| IM-06 | 撤销已有 Owner。 | 参考同文件 `106–119` 校验匿名 senderKey 等，公开投影剔除原始平台身份、电话号码等。兼容事务需要当前Owner与版本、撤销读回和重复处理。 | **待接**；测试只使用模拟渠道身份、没有外部连接与消息。 |
| REM-01 | 连接远端工作区及文件，区别本机预览。 | MyGo 原生的显式 SSH/SFTP 入口、Host key 校验、登记根和安全文件角色为独立功能（`internal/desktop/sshremote`、`internal/ui/remote`）。 | **保留**；不等同 Wisle 手机 companion、设备在线、同账号中继。 |
| REM-02 | 查看遗留的已配对手机条目和删除。 | `internal/store/phonedevices/store.go` 只投影本机旧条目公开字段，确认后仅删除本机记录；不读取真实个人资料也不假报网络撤销。 | **已有** 本地夹具；网络撤销见 REM-06。 |
| REM-03 | 主动开启远端、短时二维码/链接 pairing；参考 `src/main/ipc.js:532–568`、`src/main/dshd-remote.js:212–244,321–324` 与 `mobile/web/pair/scan.js`。 | `chisacode-v2` 需要只读 readiness、显式用户开启、短时绑定至正确实例的邀请，以及匹配的手机/网页协议。应用的 Host stage `dsh-remote@0.8.21` 不是 `ChisaCode@1.0.3` daemon。 | **待接**：先有受信的分平台 daemon 与 controller、正式声明和临时身份 fixture，再开放扫码。无 daemon 不造 QR、监听或凭据。 |
| REM-04 | 主动撤销/更换未使用的配对链接；`ipc.js:570–587`。 | 需要真实已配对服务的 scoped 收据；撤销链接不应等同既有设备断线，不能只改本地标志。 | **待接**；合成链接状态读回及一次性过期，真实中继不触发。 |
| REM-05 | 设备列表/在线状态、重命名。 | `ipc.js:603–608` 与 daemon 生命周期关联，需真实实例的设备 ID/世代、脱敏状态与重命名写回。遗留记录影子没有该状态。 | **待接**；不使用真实手机帐户。 |
| REM-06 | 设备解绑。 | 参考优先 `unbindDeviceWithAck`（`ipc.js:590–600`、`dshd-remote.js:847`）。兼容版只能对当前配对身份发撤销，至少本机和可核对远端回执分开，缺回执保留未知。 | **待接**；需短时邀请/连接/撤销模拟对端完整闭环，不能以“忘记记录”冒充。 |
| REM-07 | 手机 Android/Web 独立产品交付。 | 现有 `build-mobile-runtime.ps1`、`mobile-runtime.mjs`、`installed-mobile-runtime.mjs` 是 staging 和 ABI/源清单校验，不是桌面生命周期接入或替代 mobile 客户端。 | **待接**；保持独立制品兼容，不将 Web/Electron renderer、后台监听默认带入 MyGo。 |

## 云工作台、设备信任及本机／云混合路径（发行 REL-P01）

| ID | Wisle 可达入口 | MyGo 授权和服务／真实结果 | 证据与状态 |
| --- | --- | --- | --- |
| CLD-01 | `vendor/dsh-cloud/README.md:7–18`：账户入口、会话来源徽标、发起或移交目标。 | MyGo 在「远程工作区」设置及独立页显示**当前工作区来源**。同 Git 共用本机 supervisor/代次、认证 client、当前会话 CWD 或当前已登记工作区核对；区分已核本机、SSH 镜像、匹配的 SSH 转发及未选／未知。镜像路径不代表远端在线；转发到本机端口不代表本机 Host。卡片只投影已绑定证据，不增发探测、不呈现地址、路径、令牌或设备身份。 | **已验** `cmd/whaleisle/{git_workspace_scope,remote_view}.go`、`internal/ui/remote/workspace_source.go`，扩充同一 `TestGitWorkspaceRoutingDoesNotFallBack`：有效本机、相同路径的镜像、匹配转发、失效/换代/重定向判定和原生显示。未启动真实 SSH、Host 或云。它不是云来源枚举、登录状态或运行权限。 |
| CLD-02 | 固定参考 `package.json:186–188` + `src/main/harness-controller.js:709–710` 随安装挂 `dsh-cloud@0.1.0`；`cloud-ipc.js:32–59`、`cloud-runtime.js:254–273,326–357` 获得账号、空间和世代。 | 参考 Host `vendor/dsh-cloud/lib/index.js:22–38` 的 `cloudStatus` 只是能力名，不是可信连接。MyGo 随附 rc.5 的 `host-session-runtime.json`、`runtime-graph.json` 和 Go RPC registry 不含这套桥。旁置服务候选的 `GET /api/v1/server-info` 是公开能力声明，不是身份验证或默认可访问地址。现有平台用量/充值不是 Cloud Owner。 | 云账户、官方／自建切换、PKCE/OIDC 登录和空间选择 **待接**。先批准 MyGo 实例 origin/证书与受控发行 ID、注册专属 OAuth client/回调；仅向明确批准的实例读声明，验协议版本、最低客户端与能力，随后才进实身份的 issuer/user/space/member 只读验证。声明、URL、显示名均不颁发权限。 |
| CLD-03 | `cloud-ipc.js:65–100`，`cloud-api.js:312–362` 设备注册、列表、撤销及授权；`device-trust.js` 本机策略与 `.seal` 核验，`cloud-runtime.js:568–604` 区分信任模式、具名长期授权与远端同步。 | SSH 主机密钥证明机器端点，旧手机记录只在本机；两者不是云已登记设备、在线会话、可信设备或 Owner 授权。未来设备信任同时绑定实例、空间、主体、设备、公钥/封印、权限范围、撤销和有效期。 | **待接**。需要平台密钥链的受支持实现、设备隧道 v1 版本门、原生可信确认、默认最小权限。合成验证注册/批准与读回独立、错空间/错身份/过时挑战拒绝、吊销关闭连接、封印破坏后不放宽。无凭据、宣称或写入口。 |
| CLD-04 | `vendor/dsh-cloud/client-src/multiplexer-boot.js:59–80,146–180` 登录后才接云，并以空间构造后端；`src/shared/cloud-multiplexer/transport-mux.js:81–164` 区分显式的本机、云沙箱和云加授权本机设备目标，保留来源。 | 现有 SSH/SFTP 或 SSH 转发不是云沙箱／设备回拨；GT-08 也拒用本机 Git 替代远端请求。目前无官方允许的同实例 Space 代理、版本化新会话目标、后端标识和回执。 | 混合读／创建／文件路由 **待接**。合成两个重名目录或会话并验证只进选定后端；切空间、设备吊销、过期、断线不得变成本机执行，未知后端 ID 不可自动转发。进入写操作必须再次核验 Owner 和目的。 |
| CLD-05 | `cloud-ipc.js:98–113`、`cloud-runtime.js:741–745`、`credential-broker.js`：默认关闭的凭据同步及三层模型路由。 | 本机模型设置和连接诊断没有向云同步的授权；切换账号、模型或 SSH 不能将本机密钥发送到别处。 | **待接**。需实例空间 Owner、最小字段脱敏读、显式选择单凭据和用途、密钥储存/轮换/撤销与可核对回执；合成只能看到状态，不传真实密钥或配置。 |
| CLD-06 | `cloud-handoff.js:135–171,241–279,299–362` 绑定服务器、用户和会话世代，按授权目录制作/核对摘要，分别处理导入、导出和恢复；`cloud-phase2-ops.js:346–420` 会话可携包另有流程。 | 登记本机路径、SSH 镜像缓存或本地 Git 提交不是云迁移。缺目的空间/设备的可信授权，不读取、封装、上传、应用、推送或挂载真实数据。 | **待接**。候选须提供版本、源/目的、归属/版本化摘要、独立审阅和明确动作、每阶段已落盘收据及失败后可恢复语义。只在两侧隔离合成仓库验，不能把请求成功或部分写入当成完成。 |
| CLD-07 | `cloud-ipc.js:123–154`：云计划及空间沙箱配置、设备之外的 linked server 列举/管理/轮换/切换。 | MyGo 本机平台资料不是对应云订阅或沙箱；不得复用 Wisle 凭据、OIDC 秘密或自动切到外部服务。 | **待接** 对应租户的隔离读，以及费用、数据访问、持久修改分别确认且结果可核验。沙箱和 linked server 必须有明确版本、Owner 和允许来源。 |

**已找到具名候选，不等于可用实例。** 旁置 `C:\AI\Wisle-Cloud` 的 `wisle-cloud@0.1.0` 有 `src/app.ts`、`src/modules/{auth,devices,runtime,credentials}`、`dist/app.js`、`package-lock.json` 和 `docs/protocol/{rest-api-v1,device-tunnel-v1,portable-session-bundle-v1}.md`。只读核对了声明、版本门与处理器；锁文件／服务源／构建 `app.js` 的 SHA-256 前缀分别为 `3e6bdbfac19a8cec`、`57f41d5fab239454`、`eaad2d12f0bf4b9f`。未核准这份旁置制品的已签提交/干净构建；Git 所有权检查拒绝读取该旁置仓库元数据，未改全局或仓库信任。它的 REST v1 例证有实例 ID、协议/最低客户端、S256 OAuth 与声明能力，但不能证明凭据、角色或绑定可用。固定参考客户端 `dsh-cloud@0.1.0` 的包/Host 入口/挂载补丁 SHA-256 前缀为 `ba12ab40d2ae` / `544c79d5527d` / `386c82e4e060`；同名版本号既不是已封闭 MyGo runtime 的安装证据，也不证明与候选兼容。下一步用明确来源 commit 和锁文件重建，签 MyGo 发布 manifest 和批准运行服务／发行身份；先用全隔离的已批准测试实例，仅验证公开 `server-info` 与拒绝路径，再加独立合成 Owner/device/space 测试。当前未启动该旁置服务、未读取其配置／凭据、未改缓存或引用路径、未联网或迁移。

### REL-P01 离线预检（2026-12-09）

`scripts/wisle-cloud-preflight.ps1` 是独立离线检查，不是 MyGo 的启动、安装或云登录入口。它固定了邻接候选的 52 个 TypeScript 源文件、两个编译设置、锁文件、已安装 TypeScript 7.0.2 的 Windows 编译器、SQLite 原生制品和 rc.5 的 Node；还核对固定参考 `dsh-cloud` 的包、Host 入口与挂载补丁。重建仅写新建的临时目录，退出时检查并清除。可复验：

```powershell
.\scripts\wisle-cloud-preflight.ps1 `
  -CloudRoot 'C:\AI\Wisle-Cloud' `
  -ReferenceRoot 'C:\AI\Wisle-reference-e06b372c7e' `
  -RuntimeRoot 'C:\AI\WhaleIsle-MyGo\runtime-0.2.2-rc5'
```

- **旁置 dist 不可作为当前源码验证。** 此次成功从现有锁定编译器重编 52 个 JS；36 个与盘上的 `dist` 字节相同，16 个不同，包括身份、认证、设备服务及路由。邻接旧 `dist` 未被修改，执行探针也没有从其中加载模块；不同版本须重新核定源码摘要和制品。锁条目与安装版本核对并不等同于全部依赖包的重新构建或生产签名。
- **真实只读合同有合成正反例。** 同一进程用本次重编的实际认证、Space RBAC、设备路由及原实现内存 SQLite。公开声明的方法返回协议 `1.0`、最低客户端 `0.4.0` 和 S256；用真实候选处理器在内存注册一台合成设备后，已认证所属 Space 的设备列表返回 200 和该设备的脱敏 `paired_offline` 状态，非成员返回 403，缺身份 401，过旧客户端和错协议各 426。没有旁置完整 Host、监听端口、OAuth、隧道、外网、实际账户或同步/迁移；没有使用 `.env`、运行配置或真实密钥。合成注册只为给读取路径提供内存数据，不是启用产品注册。
- **现有 MyGo 仍不能启用云能力。** rc.5 组成图 SHA-256 为 `f804de6fb6fea9ed6f08bc4e29fa6e10587a4b1ee46db50282d2457f06ba70f8`；`dsh-cloud/package.json`、`lib/index.js`、`cordis.patch.yml` 三项均不在实际盘、文件图或 Host 制品表，也无链接。JSON 的 `offlineCandidatePassed: true` 只表示离线合同通过；`productReady: false` 明确不是可发布/可连接。后续仍要在新制品中签并核验原生只读适配与 Host 扩展的来源、能力和 mounts，取得明确批准的实例和 MyGo 身份后再验同一 Owner/Space/device 的真实读；不能直接挂参考的凭据及工具写入钩子，也不能把这个探针当生产路由。

## 助手、插件和模型

| ID | 入口 | 授权和服务／结果 | 证据与状态 |
| --- | --- | --- | --- |
| BOT-01 | 助手列表、原生新建、复制、改资料。 | 当前 Host 的既有 `dshbot/lib/control-plane.js:671–673` 等接口和 `internal/desktop/pluginrpc/dshbot_bot_{create,duplicate}.go` 绑定本机 catalog、工作区和回执。复制已有助手不读取另一个客户端或导入外部技能。 | **已有** `internal/store/dshbot/bot_create_test.go`、`bot_duplicate_test.go`；未操作真实 bot。 |
| BOT-02 | 助手记忆、人物资料、可见性、自动化、房间。 | `internal/store/dshbot` 的权限、创建/选择目标、记忆审阅与运行控制分开；普通房间发送是已有显式用户动作，不把推荐包导入副作用变成发送。 | **已有** 现有原生 owner 适配，未将所有 Wisle 多 Bot 群组模式认作同等。 |
| BOT-06 | 助手资料的独立字段、模型及工具能力。 | 现有 `dshbot_profile_save.go`、`dshbot_text_profile.go`、`dshbot_capabilities.go` 用已绑定 Bot 的命令、原字段核对和 `bot/update` 回执；只修改选择字段，不将“启用”与“运行一次”合并。 | **已有** 对应 profile/能力夹具；不自动启用外部连接或工具。 |
| BOT-07 | 助手记忆内容及自动审阅开关。 | 原生分开 `dshbot_memory.go` 的读取/编辑与 `dshbot_memory_review.go` 的显式策略写入；切换目标后不可携带前一助手的记忆或确认。 | **已有** `dshbot_memory_test.go`、`dshbot_memory_review_test.go`。实际用户记忆及分享包未打开。 |
| BOT-08 | 个人例程、未运行提醒、主动触发和任务管理。 | `dshbot_routines.go`、`dshbot_routine_trigger.go`、`dshbot_tasks.go` 先读取当前机器人及任务/例程，主动执行与自动投递设置分开；后台“建议运行”不能替代明确审阅。 | **已有** 既有例程触发、目标范围和任务状态夹具；不发起真实例程。 |
| BOT-09 | 多 Bot 房间、房间成员执行记录和手工消息。 | 本机 `dshbot_room_{create,edit,runtime}.go` 验 catalog/room/member/session，`group/runtime` 读取同房间执行对象；常规发送须用户另行操作，不对齐成自动转发未审阅的数据。 | **已有** room create/runtime 定向；Wisle 全部群组集成、真实机器人交互与兼容历史未验。 |
| BOT-10 | 助手发件人范围与通知。 | `dshbot_sender_policy.go` 与 `dshbot_notify.go` 接受当前 Bot 的受控范围及明确回执；此策略不同于整个普通 IM 渠道的单一平台 Owner。 | **已有** 既有合成字段确认；无现场读写。 |
| BOT-03 | 已存在助手来源列表及审阅：`BotImportDialog.tsx:99,239–251`。 | 参考 `bots.import.sources` 会扫描已知源；MyGo 如接入应只在用户明确选择的受权路径/包后，先出只读安全预览，路径、摘要和目的范围锁定。随附未登记。 | **待接**；禁止自动扫描私人 profile、跟随可逃逸链接或把发现当创建。 |
| BOT-04 | 共享包审阅/导入：`bots.share.review/import` 与 `bots.import.execute`。 | 参考 `vendor/dsh-whale/lib/bots/rpc-router.js:711–717`，`share-import-service.js:490–563` 有 secrets 硬阻断及禁用导入自动化，但创建和后续写入分别发生，不能把两步序列宣称原子。MyGo 已随附的 `dsh-whale@0.1.0` 和 `dshbot@0.2.0` 未挂这些接口。 | **待接**；新 Host 需版本化包 schema、预览的摘要、单独明确确认、全部提交或明确/可恢复收据；自动化为关闭，不运行或写外部会话。 |
| BOT-05 | 分享包生成和脱敏导出：`bots.share.prepare/export`。 | 只在授权用户主动选择时才可能生成脱敏可携包；不能把现有资料导出、复制或读用户私有凭证等同。 | **待接**；参考 secrets 硬阻断可作为独立合同的测试向量，当前不打开真实包。 |
| PLG-01 | 设置插件设计及市场，已安装、发现、详情、显式变更。 | 现有原生 `internal/ui/pluginmanager`、`internal/ui/market` 使用当前可信 Host、版本、连接和已确认操作；市场可发现不代表允许安装，更不表示网页专用插件有 Native renderer。 | **已有** 原生状态与详情；变更/安装/升级均不联现场测试。 |
| PLG-02 | 已安装插件 README。 | 只有显式点击才读绑定的 Windows 本机 profile、已安装同名同版本的固定 README；不走任意路径、CDN 或远程。PNPM 子路径须可核定并不跨根。 | **已有** 扩充 `TestInstalledPluginDescriptionUsesOnlyInertManifestMetadata`；PNPM 实机、随附/远程/其它平台未验，不扩大支持。 |
| PLG-03 | 对话内官方插件推荐、审阅及动作。 | rc.5 `experimental/plugin-recommendations` + action card 已落盘提议，MyGo 仅在当前根会话显式打开后读取 `describe`，不从卡片安装或启用。 | **已有** `TestOfficialPluginRecommendationIsAnExplicitCurrentSessionRead`；直接在建议里执行与通用第三方卡 **保留** 不开放。 |
| PLG-05 | 插件的启用／停用、安装进度和取消。 | `internal/ui/pluginmanager/view.go:169–178,250–274` 按当前管理租约、状态和请求 ID 打开操作，以 Host 读回为成败；只读推荐不预先安装或启用。未核定来源包不等同于正式市场构件。 | **已有** 对应 Settings 及进度控件，未实际安装、启用、更新或连接第三方服务。 |
| MOD-01 | 供应商模型列表、排序、编辑与重新打开。 | 原生设置文档按同一 Host 世代读写，纯拖排序保持行身份和既有字段；未知版本不覆盖后续编辑。模型目录只能佐证目录，不佐证真实连接。 | **已有** `TestOrderedModelCatalog*`、`TestOpenSettingsDocument*`；未触真实 key。 |
| MOD-02 | 按供应商独立连接检查与计时。 | 仅对当前用户显式填入凭据的三个已核对一方 HTTPS 协议合同发起，禁任意端点、代理与跳转。 | **已有** `TestOfficialConnectionChecksOnlyExplicitHTTPSContract`；合成仅验证请求/结果，不宣称真实网络连通。 |
| MOD-03 | 任意自定义网关及业务发送验通。 | 未证明用户指定来源、证书/目标、重定向和凭据隔离时，不以模型发现/静态 catalog 或真实发送做探测。 | **待接** 受信接口能只读查看健康状态时才开放；需要分网络或 mock 验证许可。 |

## 四项待接的可复核入料

1. **Project**：候选来源优先固定 Wisle 参考 `vendor/dsh-project@0.2.0` 里的 `http.js`、`store.js`、`runner.js`，不是覆写现有 `0.1.0` 文件。0.2 用另一套 Task schema/HTTP owner admission，MyGo 现有目录补丁只找已知 `service.js` 命令锚点。拿到同版本且可重建、声明 schema/Host ABI 的候选后，优先把批准、retry、dispatch 三个受控合同在原生 Host 边界逐条实现或桥接，保留真实 Agent、权限和工作树 scope。现有 `internal/projectflow/functional_runtime_test.go` 优先共用**同一测试**：同授权 Task 分支 (a) paused 记录批准／重试入队、不得启动；(b) ready 有效审批后只见目标 Task durable dispatch ID；(c) 同次刷新别的 Task 起跑、目标仍 queued，不得误报；(d) 过期/非 Owner 零写、超时仅读回。不建立假的 RPC 来让测试变绿。
2. **IM**：参考源有 `plugin-src/host/channels/shared/single-owner-rpc.mjs`、底层 gate 和 sender 约束；须拿到同一版本编译产物+lockfile 的明确来源/摘要并证明 Host authority hook 实际装入；**同版号不能替代这一步**。当前 `scripts/session-runtime-desktop-plugins.mjs:45–53` 源落料只认 rc.4、拒修改已封闭图；rc.5 必须在新鲜候选中按 `session-runtime-complete.mjs:47–56` 的同发布组合或独立明确批准的可重复构建路径，不能拷一个注册文件到缓存。先在合成渠道验证无敏感 IDs 的能力读，再验证审批、拒绝、撤销，核对旧挑战、跨渠道、并发不能合并 Owner。通过后才放开原生状态/按钮。
3. **手机**：固定参考 `vendor/chisacode-remote@1.0.3` 的 pairing 源和 `src/main/dshd-remote.js` 是适配参考，不是当前产品提供的端点。指定平台的 ABI、Node 版本、daemon、Web/Android client、asset 和构件清单需匹配。当前 `installed-mobile-runtime.mjs:46–58` 明确不认可没有对应官方桌面的 rc.5 导入配对；`build-mobile-runtime.ps1` 是独立 Node ABI 路径，构建后还要验用户可授权的 native 生命周期／只读 capability 及对端解绑回执。先在新隔离测试下无账号的模拟 companion 验，不启动或升级用户实例。
4. **助手导入**：固定参考的 `dsh-whale/lib/bots/{rpc-router,share-import-service}.js` 与 `src/shared/bot-package.js` 可独立提炼版本、secret 扫描、禁用已导入自动化及选择记忆的合同；不能把新建/复制接口串联冒充原子导入。候选须声明具体协议、带 review digest 和选项；以合成 bundle 验读取→预览→确认→精确落盘、取消/秘密/失效拒绝、重复同 ID、失败可读回且无半启用。现有 `session-runtime-dshbot.mjs:8–29` 只检验 0.2.0 旧适配；本机 `dshbot/mygo-compatibility.json` 仍记录 rc.2 来源兼容目标，不是新增 import 的证据。

补充来源判定：只比较已指明的旁置 Desktop 源码，不读个人配置。其 Project HTTP、IM Owner 和助手 RPC 三个关键文件 SHA-256 前缀分别为 `74c4613e` / `fe213b93` / `05687e55`，固定参考为 `25345ddb` / `5e1283de` / `fc129dec`；不能凭目录或文件同名当所选参考。配对 `pairing-offer.ts` 的两份源码前缀相同 `589a8a47`，但本机 stage 没有该项制品。新候选应记录来源 commit、锁文件和组件哈希；先走 `session-runtime.mjs verify`、`session-runtime-composition.mjs verify`，再按上述受权只读和合成写回证实真实能力。当前没有被该链条核验且可开放四项的新候选，未修改主树、已封闭 stage、参考、外部账号或配对。

