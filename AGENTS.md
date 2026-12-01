# 项目技术基线

进行核心工作流、模块拆分、DSH/Host 升级、插件与自定义空间、界面呈现、性能、数据或发布兼容相关工作前，先阅读 [ARCHITECTURE.md](ARCHITECTURE.md) 的对应章节；领域术语见 [GLOSSARY.md](GLOSSARY.md)。删除或回收仓库内文件前，先读 [CLEANUP.md](CLEANUP.md)：判定规则与已核实的保留项都在那里。修改任何用户可见的失败文案前，先读 [docs/error-copy.md](docs/error-copy.md)：原始错误不进界面，守卫的位置与新增 carrier 的方法都在那里。

以该文档作为后续技术路线依据。旧计划和历史验收记录用于追溯，不覆盖现行路线，也不证明当前候选已验证。实现任务同时遵守适用的执行与验收约束。

本体仓库 `C:/AI/Deepseek-Harness-Desktop` 在本项目中作为只读对照；实现、构建和依赖准备在 MyGo 工作区完成。保留工作区已有修改及用户数据。

实现迁移按具体任务授权推进；路线变更条件与完成标准统一维护在架构文档，不在此复制。

## 分支与工作树生命周期

适用于所有编码代理及贡献者。本机常态只有 main 分支和主目录，其余分支与工作树只在任务进行中存在。

- 主目录 `C:/AI/WhaleIsle-MyGo` 始终停在 `main`，只用于同步、阅读和发起任务，不在其中做分支开发。
- 一个进行中的任务对应一个分支，最多一个工作树，放在 `C:/AI/wt/<任务名>`。不为同一提交开多个分支或工作树；需要并行时先拆出互不重叠的文件范围。
- 改动及时提交并推送，不把未提交修改留在工作树里过夜或交给下一个代理。任务被中断时先提交 `wip:` 并推送，再停下。批量改写脚本（codemod）放在任务临时根，不提交，也不留在工作树根目录。
- 每个分支都经 PR 合并，合并前先更新到最新 `main`。GitHub 已开启合并后自动删除远程分支；创建者在 PR 合并或关闭后用 `git worktree remove` 删除工作树，用 `git branch -d` 删除本地分支。
- 放弃的工作关闭 PR 并删除分支。确需留档的，用 `git bundle` 或补丁存到仓库外并写明恢复方法，不靠保留分支或工作树留档。
- 交付或结束会话前运行 `git worktree list` 和 `git branch`，确认只剩仍在使用的条目，并在报告里写明保留原因。

## 实机验收 harness 合同

`cmd/whaleisle/*_acceptance_windows_test.go` 各套件用专属构建 tag（如 `composerflowacceptance`、`sessionrecovery`）编译 `go test -c` 二进制，在隔离环境实机运行。跨会话反复踩过的坑，先读再改：

- 环境合同：`WHALEISLE_ISOLATED=1` + 绝对路径 `WHALEISLE_USER_DATA`，`WHALEISLE_VENDOR`/`WHALEISLE_NODE` 指向发货 runtime 根（含 `node/`、`vendor/` 的目录本身，不是 vendor 子目录），输出 env 是文件路径不是目录。端口固定（各套件不同），跑前确认无僵尸 Host 占用。
- 空白会话复用：选中会话为空白时 `CreateSession` 正确复用它（`LastAction="blank session reused"`），选中 ID 不变。harness 等待"ID 变化"逻辑上永不成立；需要两个不同会话时，先在第一个会话用 loopback QA 模型真发一条消息使其非空白，再创建第二个。
- RequiresWorkspace：hero 态提交在工作区证据未就绪时被正确丢弃。harness 发送前的前置等待必须镜像 `composer.RequiresWorkspace` 的精确判定（`WorkspaceReady` 正面就绪 + 工作区行/路径匹配，不要求 SessionIDs 链接）。
- journal 计数：接纳写入（admission journaling）在桌面首次观察所有权时仍在飞行中，单次 follow 快照必然与写入竞争。计数断言要在全新订阅基线上重试；流式续读里 user/message 事件需要显式解析，不能只在初始快照扫描。
- 会话持久化证据优先级：transcript（`Snapshot().Messages`）> Host 列表 blank 标志（滞后）。journal 文件是多帧 zstd（首帧仅会话头），离线取证用 runtime 的 node `zlib.zstdDecompressSync` 逐帧解码，帧迭代参考 `internal/desktop/importer/catalog.go`。
- rich-history 合成持久化验收：`tools/rich-history-check` 是唯一入口（`go build -o rhc.exe ./tools/rich-history-check`，搭配 `-tags richhistoryacceptance` 编译的 cmd/whaleisle 测试二进制作 `-native`）。seed.mjs 用 runtime 自己的 Session/目录编码直接写合成 v4 journal，流水线双层判定：进程内 production Host follow + Go Store 投影 + UI tester 只读控件，加每 fixture 一个隐藏 Windows 实机进程。native 证据合同是 proof JSON+PNG 文件，不是进程退出码——宿主机停机可悬挂，流水线按 artifact 判定并有界等待后杀进程。
- `session/attachment` 边界校验要求完整 ImageAttachmentRef（mediaType/bytes/width/height 与存储字节一致性验证），id-only 请求结构性失败；客户端从投影消息 Raw 内容块扫描完整 ref（`imageAttachmentRef`）。
- 陈旧二进制假象：go build 报告 rc=0 不保证输出含最新源码的罕见情形下，验收失败字符串可能来自旧构建。对工具二进制做标记字符串取证（`node -e` 搜二进制字节）再信失败归因。
- 验收二进制必须 `go test -c` 构建，不是 `go build`：`go build` 产出纯应用二进制（`_test.go` 全部排除），boot 正常但 harness 从不存在——表现是健康 app + 零 harness 进展 + 无收据的静默悬挂。goroutine dump 里没有测试帧是第一判据。
- sidebar 合成种子机制（已实证）：journal 内嵌 `session/title` 事件（生产 fold 路径）+ 手写 `storages/session_projcache/sessions/<id>.json`（version 7，identity 的 cwd 用原样正斜杠——反斜杠转换会被拒；rows 至少 title(ver1,纯字符串 val)/titleInput(ver3)/sessionListMetadata(ver3)）。被 follow 的会话标题走 fold；冷列表标题只从缓存服务。
- sidebar workspace fold 建立是三层竞态：ToggleWorkspaceGroup 翻转的是有效态（缺省折叠来自 roster memo），host generation 变化会 wipe 乐观写入，async 持久化滞后于 live view。harness 驱动循环必须翻向目标态并在 fresh config 层验证收敛（`FlushWorkspacePreferences` + 重读）。
- Windows 桌面边界实证：UIA `AutomationElement.FromHandle` 对隐藏 owned 桌面上的活窗口返回 null——跨桌面 UIA 不可达；手工 PostMessage WM_MOUSE 到顶层框达不到 surface 命中测试。验收驱动的定案通道是进程内 `mygoui.DriveWindow`（composer 验收同款）：点击走引擎真实命中测试与指针事件。侧栏手势的状态无关合同：store 就绪远早于界面渲染（restart 恢复更慢），须等元素出现；侧栏可能持久化折叠为窄轨，先点 Open sidebar 再操作。accessibility 树仅在 AT 客户端接入后生成——`ui.SetAccessTreeHook` 设置时视同开启（非 release 诊断接缝，release 构建裁剪为空实现）。

<!-- project-build-storage:start -->
## 构建产物与磁盘约束

适用于本项目的开发、工作树和临时验收，供所有编码代理及贡献者遵守。

### 构建与验收前

- 本机 Windows 的多个 MyGo 工作树要复用 Host 或只交付安装包时，先使用 [共享 runtime 打包入口](docs/build-storage.md#安装包保留打包副本按需回收)；需要保留展开载荷的验收走 `package.ps1 -StageOnly`。
- 普通构建复用工具的用户级共享缓存，包括 Go、npm、pnpm、Bun、Gradle、浏览器与编译器下载缓存。保留锁文件、工具链版本和调用方显式覆盖；不按项目、工作树或任务另建整套缓存，不强行共用可写的 node_modules。
- 冷缓存测试仅在验收目的确实要求时使用独立缓存，放入本次任务拥有的临时目录，结束后回收并恢复环境变量。现成的项目回收入口优先于手写临时脚本。
- 预计新增超过 1 GiB 的依赖安装、运行时复制、构建或打包前，检查目标卷空闲并估算峰值，计入副本、staging 和最终包。C 盘应保留至少 50 GiB 空闲；预计不足时先复用已有产物、回收已完成任务的明确可重建目录，或使用有空间的其他卷。仍不够时暂停这项大操作并说明所需空间，不影响可独立进行的小任务。

### 中间产物由创建者回收

- 每个任务只创建自己拥有的唯一临时目录，集中放置临时编译文件、合成 profile、解包工具、冷缓存和验收 runtime。日志、结果摘要、最终交付包放在目录外；源码、唯一补丁、真实账号和数据库不移入临时目录。
- 在现有构建/验收入口中使用 finally、defer 或测试 teardown 回收自有中间产物，覆盖正常完成、失败、超时和取消。先等使用它们的进程退出；仍在使用则保留并报告准确路径，不结束用户进程来腾空间。
- 打包副本在最终包及必要更新文件成功生成、且没有后续消费者时回收。保留原有 StageOnly、失败诊断和后续验收需要的输出合同；新增清理能力不能破坏旧入口。
- 优先复用同一候选的只读 runtime；只有会修改它的验收才复制。证据保留日志和必要的最小复现，不为每次成功或失败永久留一整套源码、依赖、浏览器或 Electron。

### 回收边界与交付

- 只删除本任务刚创建、归属已知的目录，或另经明确分类授权的旧产物。递归删除前检查解析后的绝对边界与目录联接；解除链接，不跟随到外部目标。共享缓存使用官方维护命令，且确认没有活动构建占用。
- 保留未提交代码、Git 历史/工作树、数据库、真实 profile、账号/会话、附件、恢复快照和有效备份。不因名字叫 tmp、cache、outputs、diagnostics、rollback 或 archives 就整删；不按年龄自动删除混合目录，不擅自卸载、清空回收站或调整分页/休眠。
- 修改产物生成入口后，实际运行相关路径，检查正常及受影响的失败分支，并确认重复执行不会按次数遗留中间环境。交付只报告最终产物和确实仍需保留的临时路径及原因；不把写入规则说成所有旧脚本已自动执行回收。
<!-- project-build-storage:end -->
