# H6 重建范围：interaction 投影移出绘制路径

审计编号原始定义在会话压缩中丢失，本文档按名称与代码证据重建施工范围，
经用户授权（2026-11-28）作为 H6 的正式范围。证据均可在括号内位置复核。

## 缺陷形态（实证）

帧装配（`internal/ui/frame/frame.go`，immediate-mode 每帧重建）内对
interaction/session 状态做**每帧重投影**，而非事件驱动缓存：

1. `SnapshotForAgent` 每帧调用（`frame.go:894`）——拷贝+过滤 Pending、
   重扫 question 草稿卡、锁内拷贝 QuestionHistory
   （`internal/store/interaction/store.go:598-619`）。帧率级重复分配。
2. `SyncNextPrompt` 每帧同步调用（`frame.go:995`）——**O(消息总数) 扫描
   turn/end seq**（`internal/store/session/next_prompt.go:56-61`），长会话
   每帧全表扫；且含请求生命周期判定，属业务逻辑混入绘制路径。
3. `composerInteraction`/`SelectComposerInteraction` 派生每帧重算
   （`frame.go:896`、`interui` 包）。
4. `sidebarPendingStatuses`、`SyncProjectedQuestionSnapshot` 与
   `syncQuestionHistory` 同样在帧装配内每帧重算/回写（`frame.go:531-532,733`）。

immediate-mode 的廉价读取是设计允许；**昂贵派生与业务生命周期逻辑**
必须在绘制路径之外。以上四项均属后者。

## 目标架构

- interaction/session 投影改为**事件驱动视图模型缓存**：store 变更通知
  （既有 `Changed()` pub/sub）触发一次性重投影，帧装配读取不可变快照，
  每帧成本 O(1)。
- `SyncNextPrompt` 的请求生命周期移出帧路径：由 store 侧事件循环驱动，
  帧装配只读最新建议快照。
- 行为完全不变（纯性能架构重构）——验收矩阵是回归证据。

## 验证计划

1. 行为回归：composer/submission-recovery/question 相关验收套件全绿
   （沿用既有实机矩阵）。
2. 性能证据：帧装配耗时埋点前后对比（stats 既有设施），长会话场景
   帧成本下降；投影重算次数从每帧一次降至每 store 变更一次（计数埋点）。

## 非目标

- 不改 immediate-mode 架构本身；不触碰廉价读取。
- H1（ownership lease）是同一包的并发所有权议题，按阶段联动施工。

## 施工日志与架构发现

### 2026-11-28 增量 1（已落地，2026-12-01 加固复合键）

`SyncNextPrompt` 的 `turn/end` 全表扫描已记忆化：以复合键
`(selectedID, followGeneration, historyRev, len(messages), tail.ID, tail.Seq, tail.EventType)`
缓存扫描结果，并在 `clearNextPromptLocked()` 显式失效——稳态帧成本从
O(消息总数) 降为 O(1)，同时覆盖会话切换、重连换代、尾消息就地变更与历史修订推进。

### 2026-11-28 增量 2（已落地）

帧内投影去重：`SnapshotForAgent` 在单帧装配中曾被重算至多 6 次（hero/phase
检测、composer 投影、collapse guards、next-prompt、stop 门、caption 头部），
每次重建过滤 Pending+问题卡+history 拷贝。现提升为装配顶端单次计算并穿线
至 caption 路径；helper 改读快照（`viewHasSessionInteractions`/
`viewHasPendingStop`）。事件时回调（OnStop）仍读 live store——正确区分。

### 2026-12-01 H1 耦合实测修正（基于 `main@3aed4403` 源码逐行复核）

前期草稿曾假设生产 UI 仍通过 `QuestionSingleSelectPtr` / `QuestionCustomPtr` /
`QuestionOptionCheckedPtr` 裸指针直接突变草稿；经全仓实测，精确现状如下：

1. **生产 UI 已迁离裸指针，但 H1 导出逃生门尚未封闭**：
   - `internal/ui/interaction/card_store.go:7-31`（`CardStore`）已不包含任何 `Question*Ptr`；
   - `internal/ui/interaction/question_editing.go:84,111-119` 已全部改为受控写调用
     （`SetQuestionOptionChecked`、帧局部副本 + `OnChange` 调 `SetQuestionCustom`）；
   - `internal/store/interaction/store.go:423,435,447` 的 3 个 `Question*Ptr` 方法在全部生产代码中零调用，
     仅 8 个测试文件用作断言读取，但它们在释放 `s.mu` 后暴露内部字段地址
     （`&ad.selectWire`、`&ad.custom`、`ad.checks[label]`），仍构成锁外数据竞争与所有权漏洞。
2. **真正阻塞跨帧事件驱动缓存的四项根因**：
   - `unlockPublish()`（`store.go:239-255`）仅发布 `{QuestionDraftError, AutoAllow, Banner, Pending}`，
     `QuestionCards`、`QuestionHistory`、`QuestionStatus` 均未纳入发布版本；且
     `SetQuestionSingleSelect` / `SetQuestionOptionChecked` / `SetQuestionCustom`（`store.go:320-420`）
     既不推进 `state.Version.Rev`，也未调用 `s.fire()`；
   - 纯读方法（`SnapshotForAgent`、`PendingStatuses`、`QuestionsCanSubmit`、`HasQuestionDrafts`）
     误以 `defer s.unlockPublish()` 解锁，导致读路径重复构造并排序 `pendingViewLocked()`；
   - 帧路径仍有每帧同步/写副作用：`frame.go:531` 调 `SyncProjectedQuestionSnapshot`
     （`projected_questions.go:111,146` 使用 `>=` 导致 seq 未变仍重复 `json.Unmarshal`）、
     `frame.go:532` 调 `syncQuestionHistory`、`frame.go:733` 调 `sidebarPendingStatuses`、
     `frame.go:995` 调 `SyncNextPrompt` 触发异步 RPC；
   - `draftSession.cardView`（`questions.go:91-114`）的三层拆分依然成立：
     静态题面结构随请求不变；草稿镜像与历史/恢复态可纳入版本化不可变缓存；
     仅 `ds.wait.view(time.Now())` 属瞬态活时钟（由 `runQuestionWait` ≤1s 节拍唤醒）。

### 后续阶段路线

- **H1 阶段（已合入，PR #198）**：删除 3 个 `Question*Ptr` 逃生门与 `answerDraft` 影子字段（迁移 8 个单测），
  纯读方法改 `s.mu.Unlock()`，建立覆盖全部草稿/翻页/显隐/历史/恢复状态的版本推进并统一调 `s.fire()`。
- **H6 阶段 3（已落地）**：
  1. `draftSession` 静态题面结构拆分（`internal/store/interaction/questions.go`）：`newDraftSession` 一次性预计算 `planReview` 与 `staticRows`（含 `OptionLabels`/`OptionDescriptions`/`Recommended` 正则判定），`cardViewAt` 仅叠加草稿选中/输入/跳过状态与活时钟。
  2. `SnapshotForAgent` 版本化不可变缓存（`internal/store/interaction/store.go`）：以 `s.Snapshot().Rev` 为版本键缓存每会话不可变 `ViewState`；稳态帧 O(1) 命中零重过滤、零历史深拷贝，仅对活跃倒计时卡片叠加 `ds.wait.view(time.Now())`；暴露 `PublishedRevision()`、`AgentProjectionBuilds()`、`ProjectedQuestionParses()` 观测指标。
  3. `PendingStatuses` 纳入 `s.pub`（`store.go` / `sidebar_status.go`）：发布不可变 `pendingStatuses`，`PendingStatuses()` 变为 O(1) 零锁零分配读取；`ProjectedSidebarStatus` 在无忽略集合时直接复用 `projectedStatusMemo`；`frame.sidebarPendingStatuses` 按 `(session.QuestionProjectionRevision(), interaction.PublishedRevision())` 缓存。
  4. `SyncProjectedQuestionSnapshot` / `SyncApprovalCalls` / `SyncQuestionHistory` 严格去重并事件驱动化（`projected_questions.go` / `approval_context.go` / `question_history.go` / `frame/question_history.go` / `cmd/whaleisle/main.go`）：相同原始载荷跳过 `json.Unmarshal`（仅新 seq 推进水位并触发必要 reconcile），无变更快路径跳过 `unlockPublish()`；`QuestionProjectionState` 内聚采样自同一快照的 `Key()`（保持 `reflect.DeepEqual` 语义），`session.Store` 暴露 `Changed()` 与 `ProjectionRevision(ProjectionKey)`，`cmd/whaleisle/main.go` 以 `runSessionInteractionProjectionLoop` 在绘制路径外驱动同步，帧路径 `SyncSessionInteractions` 按对串行化并严格以快照自身 `(selectedID, HistoryProjectionKey, QuestionProjection.Key(), QuestionsSeq, InboxSeq, PublishedRevision)` 与单调 `ProjectionRevision` 守卫实现 O(1) 命中与乱序旧快照拦截。
  5. `SyncNextPrompt` RPC 生命周期迁出绘制路径（`internal/store/session/next_prompt.go` / `frame.go` / `cmd/whaleisle/main.go`）：拆分为零锁零分配的 `NextPromptSnapshot()`、边沿触发 `SetNextPromptEligible(bool)`（与异步回包在 `s.mu` 下串行化杜绝失格后回写）与带 `loopGen`/`loopStop` 代际归属保护的 store 侧事件循环 `RunNextPromptLoop(ctx)`（随 Host 生成周期在 `syncDialogue` 启动与退出，旧代退出不干扰新代请求），绘制路径不再触发或取消异步 RPC。
