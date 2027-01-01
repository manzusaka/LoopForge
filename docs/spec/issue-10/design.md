# Design: FR-006 对话与 LOOP 的 Microsandbox 调度准入与容量排队

> 需求依据：FR-006 SPEC v0.3（2026-12-30）及 Q1～Q14 定稿结论；工作区根目录 `docs/spec/requirement.md`（与平台输入逐字节一致）。
> 代码核对基线：`LoopForge` 当前分支 `feature/requirement-10-20261230-1526`，HEAD = `9ff24981dee8b2102c702ec2894b968005d99218`（即基线 `9ff24981`，含 FR-005 PR #11）。仓库为 shallow 克隆，本节点无需跨分支合并或旧提交历史。
> 交付位置约定：按任务契约，本设计文档写在运行工作区根目录 `docs/spec/design.md`，不写入 `./LoopForge` 仓库目录，不在本节点修改业务代码。

## Context

### 1. 上游已落地能力与可直接复用资产（均已核对源码）

1. **FR-004 / FR-004-A：Microsandbox 报告、周期标识与诊断（零新增探测即可复用）**
   - 领域判定集中在 `internal/domain/runner_microsandbox.go`：
     - `MicrosandboxEffectiveReady(r Runner, status *MicrosandboxStatus) bool`：真实就绪的唯一权威判据。条件为 `status != nil && r.Status == RunnerStatusOnline && r.SupportMicrosandbox() && status.CheckedAt != nil && status.OnlineSeq == r.OnlineSeq && status.DoctorReady && status.DockerReady`；不信赖客户端上报的 `ready` 字段，不按报告时长做历史宽限。
     - `r.SupportMicrosandbox()`（`internal/domain/runner.go:210`）= `MicrosandboxPlatformSupported(r.OS, r.Arch) && versionAtLeast(r.RunnerVersion, RunnerVersionMicrosandbox)`。支持平台为 Linux（`amd64`/`x86_64`/`arm64`/`aarch64`）和原生 Apple Silicon macOS（`darwin` + `arm64`/`aarch64`）；最低 Runner 版本常量 `RunnerVersionMicrosandbox = "0.14.0"`。
     - `ClassifyMicrosandboxSupport(r)` 按固定顺序返回：`unsupported_platform`（平台/架构不支持）→ `runner_unknown`（版本无法解析）→ `runner_outdated`（低于 0.14.0）→ `supported`。该顺序天然保证“版本无法识别”不会落入 Doctor 失败文案（AC-02）。
     - `BuildMicrosandboxMessage(doctorReady, dockerReady bool)`：仅 Doctor 失败返回 `MicrosandboxMsgDoctor`（运行 `msb doctor`），仅 Docker 失败返回 `MicrosandboxMsgDocker`（检查 Docker 服务与当前用户访问权限），双失败以换行拼接两者，双通过返回 `""`。服务端入库文案由该函数生成，从不持久化客户端自由文本，不含凭据或环境变量。
   - 周期与断线语义由 `OnlineSeq` 保证（`internal/repo/runners.go`、`internal/repo/runner_microsandbox.go`）：
     - `runners.online_seq` 在首次注册、重新注册、从离线恢复心跳、Runner 版本变化、`MarkOfflineRunners` 超时扫描（阈值 90s，15s 一次）及 `MarkRunnerOffline` 时递增。
     - `runner_microsandbox` 卫星表记录最近一次接受的就绪三元组及其所属 `OnlineSeq`；`RunnersRepo.Runner(id)` 与 `Runners()` 读取时会经 `attachRunnerMicrosandbox` 填充 `Runner.Microsandbox`（含 `OnlineSeq`、`EpochValid` 与 `CountedReady`），`Runner.OnlineSeq` 也已由 `runnerFromRow` 填充。因此直接调用 `MicrosandboxEffectiveReady` 就能自动拒绝断线前旧报告（AC-03）和重连后未重报的旧记录（AC-19）。
   - 既有 HTTP 只读视图（无需改动）：
     - `GET /api/runners`：`BuildMicrosandboxView(r, canUse)`，`canUse` 按 `CanUseInConversation` 或所有者门控 `CountedReady`，`runnerViewForUser` 清理非属主敏感字段。
     - `GET /api/runners/default?projectId=...`：`BuildPlatformMicrosandboxView(candidates)` 汇总池视图（单选展示节点、不跨节点混字段、`ReadyCount` 封顶为 1），不向项目成员暴露单节点 ID。
   - 诊断权限门控依据：`RunnersForUser(userID, projectID)`（`internal/repo/runner_sharing.go`）只返回本人机器或共享给可写项目的机器，`CanUseRunner`/`CanUseConversationRunner` 校验使用权限，`Project.HasWritableMember` 排除只读 Viewer。

2. **FR-005 已落地选型路径（FR-006 必须保持不动的部分）**
   - `internal/engine/sop_sandbox.go`：`selectSOPSandbox` / `selectSOPSandboxForTargets` 已实现仓库首选汇总与冲突报错、首选直选跳过模型、候选 `rank` 0~3 与 ID 字典序、非预检且 `len(choices)>1` 时 15s 模型调用、选中后 `ConversationSandbox` 重查与兜底。Microsandbox 的 `supported` 分支只看 `!Privileged`（L64-67），`bind` 分支对非 native 直接返回 true 不换机（L77）。
   - `internal/engine/runner_auto_assign.go`：
     - `candidateSupportsSandbox`（L126-140）对 Microsandbox 直接返回 true，注释明确“机器兼容与就绪准入交 FR-006”。它同时被 `prepareAutoAssign` 的**选型 `supported` 闭包**（L197）与后续 `compatible` 过滤（L206）以及 `autoAssignPlan`（L276）、`checkAutoRunReachable`（L292）使用。
     - **关键结论**：若直接把 `candidateSupportsSandbox` 改成按 Microsandbox 就绪过滤，`selectSOPSandboxForTargets` 的 `supported` 闭包会同步把未就绪 Microsandbox 从选型候选中剔除，违反 FR-005 和 FR-006 的 AC-11/AC-23/AC-24（选型不过滤、不降级）。因此 `candidateSupportsSandbox` 必须保持选型通用语义，Microsandbox 就绪过滤必须放在**选型结果确定之后**的目标过滤、预检评估与队列可达性/出队计划中。
   - 预检接口与展示契约：
     - `/api/runs/preflight`（`internal/httpapi/runs.go:343-355`）与 `/api/issues/:id/dispatch-preflight`（`internal/httpapi/issue_routes.go:366-391`）调用 `PreflightSOPRun`/`PreflightSOPDefinition`；返回非 nil `err` 时置 `check.Blocker = err.Error()` 并返回 HTTP 200（预检响应已带 `Cache-Control: private, no-store`）。正常返回时 `out.Warnings` 原样下发。
     - 前端 `web/app/sops.js` `renderWorkflowStartPreflight` 以 `!check.blocker` 判定是否允许启动并调用 `workflowReadinessDetails` 渲染 warnings/blocker；`web/app/issues.js:1458` 同样以 blocker 禁用启动按钮。因此**前端零改动**即可满足 AC-10 阻塞禁用与 AC-11/AC-12 警告可提交（Q13/NFR-004）。
   - 需求派发与直接运行最终都汇聚到 `Engine.StartWithRepositories` → `startWorkflowDefinitionSeeded`：
     - `/api/runs` → `runs.go:361` `StartWithRepositories`。
     - `/api/issues/:id/dispatch` → `internal/httpapi/dispatch.go:393` `StartWithRepositoriesContext` → `StartWithRepositories`；`planIssueDispatch` 将需求绑定机器写入 `ec.IssueRunnerID`，`applyWorkflowRunnerBinding` 将其设为 `WorkflowRunnerPinned=true` 的固定机器。
     - 对话借用 LOOP 工作区：`ec.WorkspaceRunID != ""` 时 `bindSOPConversationWorkspace` 固定 `ExecutionRunnerID` 为原工作区机器并设 `ExecutionPinned=true`。

3. **既有并发名额、队列、调度节奏与取消机制（FR-006 不另造队列/计时器）**
   - 名额桶（`internal/repo/run_admission.go`）：
     - 个人/共享机器（`owner_user_id > 0`）`ConcurrencyExempt=true`，桶键为 `runner:<id>`，上限为该机器 `RunLimit`。
     - 平台/池机器（`owner_user_id = 0`）共享 `platform` 桶（`PlatformAdmissionBucketKey`），上限 `PlatformRunnerRunLimit()`。
     - 项目自动分配未绑定机器时桶键为 `project-auto:<projectID>`，`status="queued"`、`admission_state="queued"`、`queue_entered_at` 记录入队时间，弹性队列不持有名额。
     - 对话工作区（`Kind = workspace`）和自由协作在 `loadSnapshots` 与 `prepareRunAdmission` 中显式豁免，不占 LOOP 名额（AC-07 的现有基础）。
   - 首次提交入队路径：
     - 固定/池非自动分配：`PutRun` → `prepareRunAdmission` 在桶锁事务内按 `wouldQueue`（`occupied >= limit` 或 `hasQueued`）决定是否 `markRunQueued`，并把新运行的 `run.started` 事件改写为 `run.queued`（文案 `queuedMessage(key)`，如“等待执行机器可用运行名额”）。运行详情与既有前端自然显示排队状态及原因（AC-18）。
     - 项目自动分配：`submitAutoAssignRun` 先用 `rankAutoAssignCandidates`（只保留 `OccupiedRuns < limit && QueuedRuns == 0` 的目标并按 `RunningRuns`/`OccupiedRuns` 负载排序）逐个尝试 `TryAdmitRunOnCandidate`（桶锁 + 机器行锁 + `canAssignProjectRun` 权限复查 + `wouldQueue` 原子占位），全部失败后调用 `EnqueueProjectAutoRun` 入项目弹性队列。
   - 出队与调度节奏：
     - 周期驱动：`StartClaimLoop`（默认间隔 `defaultRunClaimInterval = 2s`，`internal/engine/run_state.go:206`）调用 `ResumeInterruptedRuns` → `e.promoteQueuedRuns()` → `repo.PromoteQueuedRunsWithAuto(e.autoAssignEvaluator())`。另有名额释放、取消、限额调整等触发的 `PromoteQueuedRunsAsync()`（跨进程走 `/internal/runs/promote`）。
     - 桶晋升（`internal/repo/run_auto_admission.go` `promoteBucket`）：按 `(queue_entered_at, created_at, id)` FIFO 扫描 `status='queued'`，在桶锁事务内检查 `occupied < limit` 后调用 `promoteQueuedRun`（乐观锁 `status='queued' AND quota_bucket=? AND revision=?` 防并发重复晋升）；弹性行还必须命中 `plans.byID` 且 revision 一致才会写入绑定机器与执行上下文。
     - 项目自动弹性目标键包含 `platform` 桶和所有当前在线共享个人机器的 `runner:<id>` 桶；每个目标键先经引擎回调 `EvaluateAutoRun`（即 `autoAssignPlan`）算计划，再统一晋升，最后调用 `CheckAutoRunReachable` 并由 `failUnreachableAutoRuns` 对失败行以 `status='failed', admission_state='unstarted'`、revision 守卫更新、`RunEventFailed` 事件和 `OnAutoRunFailed`（`e.publish`）收尾，不占用并发名额。
     - 现有 `checkAutoRunReachable`（L283-310）与 `runnerOfflineSince`、`autoAssignOfflineGrace = 2 * time.Minute`（L18）已实现 Docker 离线 2 分钟宽限公式：`graceStart = max(run.QueueEnteredAt, max(offlineCandidates.runnerOfflineSince))`，判定为 `now.Sub(graceStart) <= autoAssignOfflineGrace`（正好 2 分钟仍在宽限内）。但它把所有“在线兼容机器”一律视为可达（L295-297），未区分 Microsandbox“在线但未就绪”。
   - 取消：`Engine.Cancel`（`internal/engine/run_ops.go:52`）先调 `repo.CancelQueuedRun`（行锁内仅对 `status='queued'` 原子更新为 `status='cancelled', admission_state='unstarted'`，bump revision，不写名额），随后 `e.publish` 并触发 `PromoteQueuedRunsAsync`。晋升 SQL 同样以 `status='queued'` 过滤，已取消任务不会再晋升或占名额（AC-22 现有机制已完备，补测试锁定即可）。

4. **对话与 LOOP 工作区启动、复用、恢复边界（核对源码后的精确挂点）**
   - 打开/切换唯一工具链路：`workbench_workspace_open` → `agentToolGateway.openConversationWorkspace`（`internal/httpapi/assistant_workspace_open.go:232`）→ `bindConversationWorkspace`（L458）→ 成功后 `callMainBotWorkspace(..., "workbench_workspace_tree")` 准备环境。
     - `bindConversationWorkspace` 内部顺序：权限/目标解析（`resolveWorkspaceRunTarget`）→ 复用当前或历史同沙箱工作区判定（`ownConversationWorkspace`）→ 非复用时 `startConversationWorkspace`（落库创建 `waiting` 工作区记录并冻结 `SandboxSnapshot`）→ 借用 LOOP 写权限检查 → 工作区机器与对话绑定机器一致性检查（L524）→ 冻结驱动白名单（L529）→ 原工作区 `checkpoint` → `repo.SetAssistantSessionWorkspaceRun` 持久化新绑定并更新 `s.workspaceRunID` → 释放旧工作区租约。
     - **失败保护现成机制**：只要准入检查在 L536 保存旧工作区快照和 L551 持久化新绑定之前、以及 `startConversationWorkspace` 落库之前同步返回 `error`，就不会修改原绑定、不会碰原工作区未提交修改、不需要回滚补偿。`callTool` 将 Go `error` 包装为 MCP `isError:true` 工具结果（`agent_tool_mcp.go:358`），模型收到原因后直接向用户解释，保持普通问答可用；不进入 L314 之后的模式切换，也不触发只针对 `ConversationWorkspaceSetupError` 的交接后回退文案掩盖本次具体原因。
     - 运行中工作区的现成判据：`domain.Run.LiveWorkspace()`（`internal/domain/run.go:78`：`IsWorkspace() && !CancelRequested && WorkspaceCleanedAt.IsZero() && (Status=="running" || Status=="waiting")`）及 `sopStopped(run)`（终态，或暂停等待且无运行节点）；引擎自身也以 `WorkspaceCleanedAt.IsZero()` 判断远端检出是否存活可直接复用。
   - 引擎侧环境恢复挂点（`internal/engine/conversation_workspace.go`）：
     - `ensureConversationWorkspace`（L260）：在 L295-313 对“未清理本地目录存在 / 未清理远端 runner 检出”直接 early return；执行流只有到 L314 之后才意味着清理后/缺失后的重建或快照恢复（L316 `cancelQueuedRunnerWorkspaceCleanup`、L319 `restoreOrReuseRemoteConversationCheckpoint`、L353 `restoreConversationCheckpoint`）。
     - 直接调用 `EnsureConversationWorkspace` 的入口包括每轮 workspace turn 首次准备（`assistant_workspace_turn.go:146`）、对话工具 `mainBotWorkspaceLease`/`openBorrowedConversationWorkspace`、后台恢复 `StartWorkspaceRestore`（`workspace_restore.go:94`）以及 `restoreCheckpointBeforeExecution`（L571）。因每轮都会调用，**严禁在 `ensureConversationWorkspace` 顶部无条件重查**，必须只在 L314 重建/恢复分支前检查（AC-08/NFR-005）。
     - `restoreCheckpointBeforeExecution`（L559）在 `checkpoint.SavedAt == nil` 且已清理时还会单独走 L576 分支取消清理后返回，需与 L314 共用同一个恢复前准入 helper。
     - 环境请求始终携带冻结快照：`preparedWorkspaceRequest`（`workspace_preparation.go:158`）通过 `runnerSandboxSpec(run)` 使用持久化 `WorkflowSnapshot.SandboxSnapshot`，不读客户端配置（满足冻结配置保留要求）。
   - LOOP 重启与重试（AC-17）：
     - `Engine.Retry` / `RetryContext`（`internal/engine/run_ops.go:452/457`）仅由显式 HTTP 重试接口与 Bot 重试按钮调用（非自动逐节点调用）。在 L622 调用 `validateExecutionReconnect`（已检查原机在线、能力、autoAssign 重连归属）之后、L625 `restoreCheckpointBeforeExecution` 与状态重置之前做启动/恢复准入复查，失败则原运行状态、快照和工作区完全不变。
     - 正在运行 LOOP 的逐节点执行、子 LOOP 嵌套启动（`ParentRunID != ""` 复用父运行环境/机器）和已运行实例不挂逐节点检查；诊断变化不会主动终止运行中的 run（本设计无任何扫描并杀运行实例的逻辑）。

5. **FR-007 / FR-008 交付边界**
   - 当前基线运行时 `internal/runtime/sandbox_manager.go` `createDriverSandbox` 与 `internal/runtime/conversation_process.go` 尚未实现 `microsandbox` 真实沙箱构造（fail-closed 报不支持）。
   - FR-006 只验证到**选型保留、驱动准入、机器绑定、名额获取/排队、出队拦截/晋升与取消**。准入通过后因下游 FR-007/FR-008 未接入产生的运行时“不支持 microsandbox”错误，**不得**作为准入失败、准入成功或正确拦截的验收证据（SPEC 验收边界明确要求）。

## 设计范围与关键决策

### 设计范围

**Goals:**

- 按 Q9/NFR-004 新增统一的轻量沙箱驱动准入接口（内部 Go 接口，Docker、Native、Microsandbox 分别实现），只回答“指定目标能否使用该驱动及原因”；权限、选型、排序、并发额度与排队仍由既有流程负责。
- Microsandbox 就绪判定唯一复用 `domain.MicrosandboxEffectiveReady()`，诊断复用 `ClassifyMicrosandboxSupport()` 与 `BuildMicrosandboxMessage()`，覆盖 AC-01～AC-05，不新增任何 Doctor/Docker 探测、模型调用或轮询。
- 对话工作区（项目对话、个人对话、`/api/assistant/tasks` 定时提示词任务）在新建、切换至需启动环境、重启或恢复快照前同步校验绑定机器；直接复用运行中环境不重查；失败保留原工作区、未提交修改、快照与绑定，普通问答可用（AC-06～AC-09）。
- LOOP 预检区分已确定 Microsandbox（显式绑定、唯一有效仓库首选、唯一合法候选）与待 Agent 选择（多个合法候选），输出阻塞或潜在风险/可能排队警告，不调用模型、不预留名额、不锁定结果（AC-10～AC-12）。
- LOOP 实际启动/派发服务端独立执行准入：固定机器只查原机、不跨机、首次启动无就绪不排队；项目自动分配与平台池只在原授权范围逐节点筛选就绪目标；已确定 Microsandbox 无就绪目标时即便 Docker 可用也拒绝且不降级（AC-13～AC-17、AC-23～AC-24）。
- 满载容量复用现有桶队列、FIFO、名额释放与取消机制：首次仅因容量不足入队；出队/晋升复查就绪；项目自动分配 AC-19 最后一台就绪机离线 2 分钟宽限（在线未就绪机不影响计时）、AC-20 全在线未就绪直接失败、AC-21 固定机出队失败不换机不加宽限且不永久占名额、AC-22 取消后不再启动。

**Non-Goals:**

- 不改动 FR-001～FR-005 的资产校验、权限模型、选择器、偏好与仓库首选、候选资格、排序、默认值、模型选型 policy、15s 超时与 `SOPSandboxSelection` 结构。
- 不修改 Docker、Native 既有准入/兼容检查条件与调用时机（含 Docker 远程默认支持、平台本机 `DockerReady`/`NativeSandboxAvailable`、Runner `SupportsNativeSandbox`），不让 Microsandbox 探测失败影响其他驱动。
- 不采集宿主机物理内存、不预测物理资源、不做容量预测（Q6，移交 FR-008）；不实现 Microsandbox 镜像构建导入（FR-007）或真实虚拟机进程/沙箱构造（FR-008），不修改运行时驱动支持矩阵。
- 不新增数据库表/列、SQL 迁移、HTTP 路由、页面、弹窗、状态类型、RunEvent 类型或配置项；不新增独立队列、调度器、计时器、轮询机制；不重新触发 Agent 选型或修改个人偏好/仓库首选。
- 不扫描中断已运行 LOOP 或对话环境；不在逐消息、逐命令、逐节点路径上重查运行中环境。

### 关键决策

| 决策 | 理由与取舍 | 备选方案 | 风险与应对 |
| --- | --- | --- | --- |
| D1. 新建内部 Go 接口 `sandboxDriverAdmission`（`Evaluate(target) verdict`），Docker、Native、Microsandbox 各自实现；只返回 `{Allowed, Reason}` | 满足 Q9/NFR-004 统一轻量接口与职责隔离；接口纯内存计算（输入为已读取的 `domain.Runner` 及本机标志），不访问 DB、不调模型、不探测、不碰名额，天然可在任意线程/事务外安全复用并做表驱动单测。Docker/Native 实现只在原有检查条件所在处替换等价谓词调用，保证原行为逐字不变 | 写成 `Engine` 大方法内部 switch，或新建包含权限/排序/并发判断的“调度准入服务” | 前者导致各驱动判断散落难测；后者违反 NFR-004 职责边界。对策：接口保持极小，DB 读取与权限判断全由调用方既有流程负责 |
| D2. 保持 `candidateSupportsSandbox` 对 Microsandbox 返回 `true`（选型通用候选语义），把 Microsandbox 就绪过滤放到沙箱选定之后 | 该方法被 `prepareAutoAssign` 的选型 `supported` 闭包复用（`runner_auto_assign.go:197`）。若在函数内改判就绪，会直接把未就绪 Microsandbox 从 FR-005 候选中剔除，违反 FR-005 排序/首选/AC-11/AC-24 | 修改 `candidateSupportsSandbox` 加就绪参数布尔开关 | 布尔参数切换职责且要求改动所有既有测试调用，违背简单设计与 FR-005 最小回归原则。对策：新增独立 `microsandboxReadyForTarget` 准入调用点，原函数 Microsandbox 分支原样保留并更新注释指向 FR-006 新调用点 |
| D3. Microsandbox `Allowed` 只取 `MicrosandboxEffectiveReady`，诊断文案按同一份失败条件映射（平台→版本未知→版本过低→无当前周期报告→Doctor/Docker 失败） | 与 `MicrosandboxEffectiveReady` 的合取条件一一对应，不另造第二套就绪规则（Q2）。`ClassifyMicrosandboxSupport` 先区分平台与版本解析，杜绝版本未知误报 Doctor 失败（AC-02）；`BuildMicrosandboxMessage` 直接复用 FR-004 固定脱敏文案（AC-04/Q12） | 使用存储的 `status.Ready` 或 `Message` 字符串匹配判定；或自行比对 `CheckedAt` 时间戳新鲜度 | `status.Ready` 非权威；FR-004 明确有效报告无时间过期（只看当前 `OnlineSeq`），自加时间窗会误判 AC-03/AC-19。对策：严格使用 `OnlineSeq` 周期一致性与 `BuildMicrosandboxMessage` |
| D4. 对话准入主检查放在 `bindConversationWorkspace` 持久化绑定与创建新 run **之前**，并以引擎恢复分支检查兜底 | 在 L536 旧工作区 checkpoint 与 L551 `SetAssistantSessionWorkspaceRun` 之前返回 error，可零副作用保证原绑定、未提交修改和快照完全不动（AC-06/AC-09），同时自然覆盖项目对话、个人对话和经普通会话执行 `workbench_workspace_open` 的 `/api/assistant/tasks`（Q3/AC-07 不占 LOOP 名额也自然成立）。引擎 `ensureConversationWorkspace` 仅在 L314 重建/恢复分支（early return 之后）兜底，既拦住直接 HTTP 恢复入口，又保证每轮复用不重查（AC-08） | 只在 `openConversationWorkspace` 准备失败后用 `rollbackConversationWorkspaceBinding` 回滚 | 新建分支虽可回滚，但准备前已做原工作区快照与绑定切换，且远端启动可能已发出；不符合“不在旧环境执行本次请求/保留选择”的干净边界。放在写绑定前更可靠 |
| D5. 复用“运行中实例直接复用不重查”的精确条件：`WorkspaceCleanedAt.IsZero()` 且未停止（`LiveWorkspace()` 或运行中的非 `sopStopped` LOOP） | 与引擎 `ensureConversationWorkspace` 未清理 early-return、`restoreConversationWorkspace` L688 早退逻辑一致；只有停止/取消/回收需重启或恢复快照时才重查（Q10/AC-09） | 每次打开/切入任何已存在工作区都重查 | 会误伤仍在运行但后续探测转差的既有环境，违反 Q10/AC-08 与 AC-09 的“停止或已回收”限定 |
| D6. 预检“确定性”由纯只读分类器基于 FR-005 同源输入判定：显式固定沙箱、`preferred != ""`（且选型已成功返回，说明首选有效直选）、无首选时 `len(supportedChoices)==1`；不读取 `profile` 是否等于 `choices[0]` | `selectSOPSandboxForTargets` 在 `preflight=true` 时仍会按 rank 返回首项预览（FR-005 代码 L150-165），若只看 `profile.Driver` 会把排序首项当确定选型，违反 AC-10/AC-11 与 Q7。复用 `repositorySandboxPreference` 与从 `selectSOPSandbox` 抽出的同源 `supported` 闭包，可准确区分 `len(choices)==1` 与 `len(choices)>1` | 给 `selectSOPSandbox` 增加第四个返回值表示确定性 | 该函数有约 16 处既有测试直接调用，改签名破坏 FR-005 测试基线（违反 NFR-005）。对策：不改 `selectSOPSandbox`/`prepareAutoAssign` 签名，只在 `sop_sandbox.go` 抽取原闭包构造为内部方法复用，并写小型只读分类器 |
| D7. 首次提交的就绪过滤与入队解耦：在 `startWorkflowDefinitionSeeded` 原有硬错误检查全部通过后，对 `!autoAssign` 固定机同步拒绝未就绪；对 `autoAssign` 把过滤后的“仅就绪候选”传给 `submitAutoAssignRun` | `submitAutoAssignRun` 内部原逻辑只会在就绪候选里做 `rankAutoAssignCandidates` 与 `TryAdmitRunOnCandidate`：有空闲名额即原子占位；全部满载才落入 `EnqueueProjectAutoRun`。天然满足“首次提交无就绪即拒绝、仅有就绪但满载才排队”（AC-14/15/18） | 修改 `TryAdmitRunOnCandidate` 内部 SQL 加 Microsandbox 判断 | 把机器报告判断耦合进通用名额事务，改动大且影响 Docker 路径。对策：调度前过滤候选，既有名额事务只负责原子占容量与权限复查 |
| D8. 出队复查双回调走 `AutoAssignEvaluator` 既有回调机制，不新建队列/调度器/计时器：项目自动改 `autoAssignPlan` + MSB 版 `checkAutoRunReachable`；固定队列在 `promoteBucket` 事务内按容量轮到时处理预计算的失败原因 | `PromoteQueuedRunsWithAuto` 本就在每次 `promoteQueuedRuns`（既有 2s claim loop + `PromoteQueuedRunsAsync`）调用 `EvaluateAutoRun`、`CheckAutoRunReachable` 与 `OnAutoRunFailed`。固定机出队失败只需在已有 `occupied < limit` 循环点（`promoteBucket` L299 之后）把目标行 CAS 更新为 `failed/unstarted` 并写 `RunEventFailed`，不递增 `occupied` 并继续处理后续行，既实现“轮到出队才复查”又立即释放 FIFO 位置、绝不永久占名额（AC-21） | 在 `promoteBucket` 事务内调用引擎 `e.repo.Runner()` 实时查报告 | SQLite 单连接测试下外层事务持锁时另开连接查询会死锁/忙等，且违反 repo 事务锁顺序。对策：在开启晋升事务前用只读查询预计算本桶待复查 Microsandbox 固定行的失败原因 map，事务内只做带 revision 守卫的行更新和写事件，不跨层反查 DB |
| D9. AC-19 与 AC-20 分流只看“当前在线就绪”“当前离线”“当前在线未就绪”三类状态 | 项目自动队列本就只能因容量不足进入（首次无就绪已拒）。重算可达性时：存在在线且 MSB 有效就绪候选 → 可达返回 `""`（满载则继续等名额，不受原离线计时影响）；无就绪但存在离线通用兼容候选 → 沿用 `graceStart = max(QueueEnteredAt, max(runnerOfflineSince(offline)))` 与 `<= 2min` 判断；无任何离线候选（全在线未就绪）→ 直接返回失败原因，无宽限（AC-20 分支二）。在线未就绪候选既不触发可达，也不进入 `offline` 集合，故不能阻止、重置或延长计时（Q14） | 把“在线”机器从 `includeOffline` 列表中简单删除后仍复用原循环 | 原循环遇到在线候选直接 `return ""` 判可达，B 在线未就绪会永久阻止超时。必须重写 MSB 分支的分类逻辑，但复用同一 `runnerOfflineSince`/`autoAssignOfflineGrace` 常量和函数签名 |
| D10. 平台机器池（非 `project-auto` 的云端池）与项目自动分配区分处理；池分配与实际绑定都按节点过滤 Microsandbox 就绪 | 池机器（`OwnerUserID==0`）同属 `platform` 名额桶，但机器调度范围由 `cloudPool` 标签与 `pool.serves(projectID)` 限定。在 `run_start.go` 首次提交拒绝无就绪池节点并把初始目标约束到就绪节点；在 `bindPoolRunner` 给 `pickPoolRunner` 传 Microsandbox `compatible` 过滤，确保任何实际绑定都只落在原池范围内就绪节点（AC-16） | 只改初始 `selectSOPExecutionTarget` 或只改 `bindPoolRunner` 一处 | 前者管不到延迟绑定/晋升后的实际绑定，后者管不到首次提交无就绪池节点的拒绝（AC-10 明确点名平台机器池预检与 AC-13）。两处配合且复用现有 `poolBindWait` 循环节奏，不新增计时器 |
| D11. 诊断展示按查看者权限分级；预检阻塞/警告沿用现有 `Blocker`/`Warnings` 字段，固定目标失败用 409/Conflict 或普通错误走既有启动报错 | 个人/共享机器只在调用方已有权限校验通过（或额外 `CanUseRunner` 复核）后展示具体 FR-004 平台/版本/Doctor/Docker 诊断；池范围提示不点名具体节点 ID/其他项目机器；无权者只见通用原因或先收到原有权限错误（NFR-002）。错误复用 HTTP 200 `blocker`（预检）、启动 4xx JSON `error`、对话工具 `isError:true`、运行 `run.failed`/`run.queued` 事件与详情 | 新增 HTTP 错误码、`SOPRunPreflight` 新字段或专用诊断页面 | 违反 Q13“完全复用现有交互，不新增状态类型”。现有前端已经根据 `blocker` 禁用按钮、展示 warnings、在运行详情渲染事件，零前端改动 |

### 未决问题

| 问题 | 影响或阻塞项 | 决策方 | 状态 |
| --- | --- | --- | --- |
| 业务需求与规则是否还有未确认项？ | 无 | 需求方（SPEC v0.3 Q1～Q14） | 已全部定稿，无业务未决问题 |
| 真实原生 Apple Silicon macOS 机器、Linux Runner 真机与 Microsandbox 真实虚拟机启动联调环境何时可用？ | 不阻塞 FR-006 代码实现与基于真实 DB `OnlineSeq`/报告链路的准入和调度自动化验收；只影响真机 VM 端到端联调记录，须按验收边界单独记为“待验证”，不得拿运行时“不支持 microsandbox”错误充当证据 | FR-007 / FR-008 负责人、测试负责人、平台交付协调方 | 非阻塞外部联调待验证项，测试报告单独列示 |

## 方案概览

FR-006 在架构上是**插到 FR-005 选型输出之后、既有调度/绑定/工作区生命周期执行之前的一层薄准入判断**，外加既有队列回调中的目标就绪复查：

1. **统一驱动准入层（新增 1 个引擎内部文件）**：定义 `sandboxDriverAdmission` 接口及 `docker`、`native`、`microsandbox` 三个轻量实现。Microsandbox 实现的 `Allowed` 唯一调用 `MicrosandboxEffectiveReady`；输入 `Runner` 必须来自 `repo.Runner`/`repo.Runners`/`RunnersForUser`（保证已 attach 卫星表 `Microsandbox` 且带真实 `OnlineSeq`）。
2. **对话工作区准入**：在 `bindConversationWorkspace` 选出候选目标并做完原有权限/机器一致性校验后、保存旧快照与写新绑定前，对“新建环境或停止/回收需重启恢复”的 Microsandbox 目标执行绑定机准入；引擎侧在 `ensureConversationWorkspace` 重建恢复分支与 `restoreCheckpointBeforeExecution` 无快照恢复分支做同一准入兜底。LOOP 重试在 `RetryContext` 的 `validateExecutionReconnect` 通过后做原机/原范围复查。运行中实例直接复用一律不重查。
3. **LOOP 预检准入**：`PreflightSOPDefinition` 完成原有 `selectSOPSandbox`/`prepareAutoAssign`（`preflight=true`，不调模型）及原有资产/首选/权限/机器离线/凭据/仓库/执行器硬检查之后，用只读分类器算出确定性；已确定 Microsandbox 时按当前原范围就绪目标给 `Blocker`（返回 error 由 HTTP 层转 `Blocker`）或追加“可能排队”警告；待 Agent 决定且候选含 Microsandbox 时只在当前范围无 Microsandbox 就绪机器时追加风险警告。
4. **LOOP 首次启动与机器绑定准入**：`startWorkflowDefinitionSeeded` 在原检查通过后，按固定机器（只查 A）、项目自动（过滤出原范围内 MSB 就绪候选 `candidates` 交 `submitAutoAssignRun`）、平台池（校验原池就绪节点并只从就绪节点选初始目标）分支处理；`bindPoolRunner` 的实际池绑定 `compatible` 对 Microsandbox 只放行当前就绪节点。
5. **容量排队、出队与取消**：不改表、不改队列桶结构、不改调度间隔。项目自动 `autoAssignPlan` 只产出 MSB 就绪计划，`checkAutoRunReachable` 对 Microsandbox 走三类状态与 2 分钟离线宽限公式；固定队列在 `promoteBucket` 内“轮到可占名额”的位置拦截复查失败的 Microsandbox 运行，标记 `failed/unstarted` 并写原因事件、广播更新且不消耗名额；取消完全沿用 `CancelQueuedRun` 既有原子状态与 revision 保护。

### 关键流程图

```mermaid
flowchart TD
    subgraph U["统一轻量驱动准入接口 (NFR-004)"]
        T["Target: Runner(含 OnlineSeq + Microsandbox 报告) 或 Local 标志"]
        I["sandboxDriverAdmission.Evaluate(Target) -> Allowed, Reason"]
        T --> I
        I --> MD["microsandbox: MicrosandboxEffectiveReady<br/>+ ClassifyMicrosandboxSupport / BuildMicrosandboxMessage 文案"]
        I --> DD["docker: 远程默认支持；本机 DockerReady 原条件"]
        I --> ND["native: SupportsNativeSandbox / NativeSandboxAvailable 原条件"]
    end

    subgraph C["对话 workbench_workspace_open / 定时提示词任务"]
        A1["bindConversationWorkspace 解析候选与原有权限/机器检查"] --> A2{"冻结驱动为 microsandbox<br/>且需新建/重启/恢复快照?"}
        A2 -- 否: 运行中实例直接复用 --> A6["原流程绑定/复用 (不重查)"]
        A2 -- 是 --> A3{"绑定机 MSB 准入"}
        A3 -- 未通过 --> A4["写任何绑定/创建 run 之前同步返回错误<br/>保留原工作区/未提交修改/快照; 普通问答继续"]
        A3 -- 通过 --> A5["startConversationWorkspace / 切换绑定<br/>不占 LOOP 名额、不检查 RunLimit"]
    end

    subgraph L["LOOP 预检与首次启动"]
        B1["/api/runs/preflight 或 dispatch-preflight"] --> B2["原 selectSOPSandbox / prepareAutoAssign (preflight=true, 不调模型)<br/>及原有权限/资产/离线等硬检查"]
        B2 --> B3{"选型确定性分类"}
        B3 -- 已确定 MSB --> B4{"原范围有 MSB 就绪目标?"}
        B4 -- 无 --> B5["error -> Blocker, 前端禁用启动"]
        B4 -- 有, 按现有负载需等 --> B6["out.Warnings 追加可能排队, 允许提交"]
        B3 -- 多候选待 Agent 决定, 含 MSB --> B7{"原范围有 MSB 就绪目标?"}
        B7 -- 无 --> B8["out.Warnings 追加潜在风险, 不阻塞/不改候选优先级"]
        C1["/api/runs 或 dispatch -> StartWithRepositories"] --> C2["原选型冻结 SandboxSnapshot 与原硬检查 (绝不重新选模型/降级)"]
        C2 --> C3{"目标模式"}
        C3 -- 固定机 A / 借用工作区机 --> C4{"A 当前 MSB 准入?"}
        C4 -- 否 --> C5["立即返回错误, 不跨机/不排队"]
        C3 -- 项目自动分配 --> C6["在原通用候选内逐节点过滤 MSB 就绪"]
        C6 --> C7{"就绪候选非空?"}
        C7 -- 空 --> C5
        C7 -- 非空 --> C8["submitAutoAssignRun(仅就绪候选): TryAdmit / EnqueueProjectAutoRun"]
        C3 -- 平台机器池 --> C9["原池范围内过滤 MSB 就绪节点, 无则拒; bindPoolRunner 同样按节点过滤"]
    end

    subgraph Q["既有队列与调度节奏 (2s claim loop / PromoteQueuedRunsAsync)"]
        Q0["queued 运行"] --> Q1{"桶类型"}
        Q1 -- 项目自动弹性 --> Q2["autoAssignPlan 只匹配 MSB 就绪候选<br/>promoteBucket 容量+权限+revision 复查晋升"]
        Q2 --> Q3{"checkAutoRunReachable (MSB)"}
        Q3 -- 有就绪机 (满载与否均可) --> Q4["保持 queued 等待名额"]
        Q3 -- 无就绪, 有离线机 --> Q5{"now - max(QueueEnteredAt, 离线机offlineSince) <= 2min?"}
        Q5 -- 是 (含正好2min) --> Q4
        Q5 -- 否 --> Q6["failUnreachableAutoRuns: failed/unstarted + 原因事件<br/>不改沙箱快照"]
        Q3 -- 无就绪且无离线 (全在线未就绪) --> Q7["直接失败, 不加等待时间 (AC-20)"]
        Q1 -- 固定机队列 --> Q8["promoteBucket 轮到且 occupied<limit 时复查原机 MSB"]
        Q8 -- 可用 --> Q9["原 promoteQueuedRun 晋升并占名额"]
        Q8 -- 不可用/离线 --> Q10["同事务 CAS 标 failed/unstarted + RunEventFailed<br/>不占 occupied, 不换机, 继续看后续队列"]
    end
```

## 组件与依赖

| 组件 | 职责与数据归属 | 对外能力 | 依赖 | 代码位置 |
| --- | --- | --- | --- | --- |
| Microsandbox 就绪与诊断领域模型（FR-004 既有，不改） | 拥有平台/版本支持分类、`MicrosandboxStatus`/`MicrosandboxView` 与有效就绪计算；不拥有调度权限或容量状态 | `MicrosandboxEffectiveReady`、`ClassifyMicrosandboxSupport`、`BuildMicrosandboxMessage`、`MicrosandboxPlatformSupported`、`RunnerVersionMicrosandbox`、`Runner.SupportMicrosandbox` | `time`、版本解析 | `internal/domain/runner_microsandbox.go`、`internal/domain/runner.go`（均不改） |
| 统一轻量驱动准入层（**新增文件**） | 拥有 Docker/Native/Microsandbox 三种驱动针对指定目标的驱动兼容/就绪判断与原因文案；不读写存储、不持有可变状态、不管权限/排序/名额 | `sandboxDriverAdmission` 接口、`sandboxAdmissionTarget`、`driverAdmissionVerdict`、工厂 `e.sandboxDriverAdmission(driver)` 与 runner 准入便捷方法 | `domain`（`MicrosandboxEffectiveReady` 等） | `internal/engine/sandbox_driver_admission.go`（新增） |
| LOOP 沙箱选型与预检 | 拥有 FR-005 选型候选闭包、首选/唯一候选来源；本次只把 `selectSOPSandbox` 中 `supported` 闭包构造提取为可复用方法（逻辑逐字不变），并在 `PreflightSOPDefinition` 硬检查后追加 MSB 预检结论 | `sopSandboxSupportFilter`（内部新增）、`classifyPreflightSandbox`（内部新增纯只读）、`PreflightSOPDefinition`（追加 MSB 分支） | `CatalogRepo.ConversationSandbox(es)`、`repositorySandboxPreference`、`LoadSnapshots` | `internal/engine/sop_sandbox.go`（小幅整理）、`internal/engine/run_preflight.go`（修改） |
| 项目自动分配与容量调度（引擎侧） | 拥有候选机器收集、就绪过滤、自动分配计划与可达性判断；本次新增 MSB 出队计划过滤与 MSB 可达性/宽限分支，Docker/Native 分支不动 | `prepareAutoAssign`、`candidateSupportsSandbox`（MSB 通用分支保留 true）、`submitAutoAssignRun`、`autoAssignPlan`、`checkAutoRunReachable`、`autoAssignEvaluator` | 统一驱动准入层、`RunnersRepo`、`RunsRepo.LoadSnapshots` | `internal/engine/runner_auto_assign.go`（修改） |
| LOOP 首次启动、重试与环境恢复 | 拥有新运行/新对话工作区创建、重试前检查、快照/清理后恢复与重连校验；本次在原硬检查后接入统一准入 | `startWorkflowDefinitionSeeded`、`RetryContext`、`ensureConversationWorkspace`（仅恢复分支）、`restoreCheckpointBeforeExecution`（无快照恢复分支） | 统一驱动准入层、`RunnersRepo` | `internal/engine/run_start.go`、`internal/engine/run_ops.go`、`internal/engine/conversation_workspace.go`（均修改） |
| 平台机器池绑定 | 拥有池内合格机器选择与池运行绑定；本次在初始选机与 `pickPoolRunner` `compatible` 中仅对 Microsandbox 增加逐节点就绪过滤 | `bindPoolRunner`、`pickPoolRunner`、`eligiblePoolRunners` | 统一驱动准入层 | `internal/engine/cloud_pool.go`（修改） |
| 运行名额与队列晋升（repo） | 拥有名额桶、FIFO、桶锁事务、晋升与失败/取消落库；本次在既有 `AutoAssignEvaluator` 增加固定队列复查回调字段，并在 `promoteBucket` 既有的容量循环位插入固定行失败处理（不反查 DB、不加锁类型） | `AutoAssignEvaluator.CheckFixedRunReady`（新增函数字段）、`PromoteQueuedRunsWithAuto`、`promoteBucket`、`CancelQueuedRun`（不改） | `RunsRepo` 自身事务与 `appendAdmissionRunEvent` | `internal/repo/run_auto_admission.go`（修改） |
| 对话工作区打开工具网关 | 拥有工具参数、权限/绑定机一致性、原快照保存与绑定切换；本次在原权限/机器/驱动白名单校验之后、checkpoint/写绑定/新建 run 之前调用引擎暴露的对话准入方法 | `bindConversationWorkspace`（插入 MSB 准入前置检查） | `Engine` 暴露的对话/驱动准入方法、`CatalogRepo` | `internal/httpapi/assistant_workspace_open.go`（修改）；引擎侧需在 `engine` 包提供导出的薄入口供 `httpapi` 调用（见接口契约） |
| HTTP 预检/运行/取消/对话任务路由与前端页面 | 暴露既有路由、转换 `Blocker`/HTTP 错误与前端展示 | `/api/runs/preflight`、`/api/issues/:id/dispatch-preflight`、`/api/runs`、`/api/issues/:id/dispatch`、`/api/runs/:id/cancel`、`/api/assistant/tasks` | `engine` | `internal/httpapi/runs.go`、`internal/httpapi/issue_routes.go`、`internal/httpapi/assistant_tasks.go`、`web/app/sops.js`、`web/app/issues.js`（均不改，仅扩展回归测试） |

## 实现方案

### DDD 建模

#### 限界上下文与模型归属

```mermaid
flowchart LR
    MSB["驱动报告上下文 (FR-004 既有)<br/>Runner / OnlineSeq / MicrosandboxStatus<br/>判定: MicrosandboxEffectiveReady"]
    CAT["沙箱目录与选型上下文 (FR-001~003/005 既有)<br/>SandboxProfile / 候选 / 首选 / 偏好<br/>产出: 确定的 SandboxProfile 或待 Agent 候选集"]
    ADM["驱动准入上下文 (本次新增薄层)<br/>值对象: sandboxAdmissionTarget / driverAdmissionVerdict<br/>策略: docker / native / microsandbox 准入实现"]
    SCH["LOOP 调度与容量上下文 (既有)<br/>Run(SandboxSnapshot/EC) / 桶队列 / 名额 / 晋升<br/>协调: Engine + RunsRepo"]
    WS["对话与运行工作区上下文 (既有)<br/>Run(LiveWorkspace/WorkspaceCleanedAt) / 冻结快照 / 绑定<br/>协调: agentToolGateway + Engine 工作区生命周期"]
    MSB --> ADM
    CAT -- "选型结果 (Profile.Driver, 候选与选择依据)" --> SCH
    ADM -- "Allowed + Reason" --> SCH
    ADM -- "Allowed + Reason" --> WS
```

| 上下文或组件 | 拥有的概念与数据 | 对外能力 | 依赖 |
| --- | --- | --- | --- |
| 驱动报告（FR-004，`domain`/`RunnersRepo`） | Runner 平台/架构/版本、`OnlineSeq`、当前周期 Microsandbox 报告与诊断常量；拥有报告 epoch 规则与重连失效规则 | `MicrosandboxEffectiveReady`、`ClassifyMicrosandboxSupport`、`BuildMicrosandboxMessage` | 无（本次零改动） |
| 驱动准入（本次新增 `engine` 内部组件） | 值对象 `sandboxAdmissionTarget`、`driverAdmissionVerdict`；三种驱动的无状态策略实现 | 判断“该目标能否以指定驱动启动”并给出原因；不读写 DB、不管权限与名额 | 驱动报告上下文（只读函数调用） |
| 沙箱选型（FR-005 既有） | `SandboxProfile` 候选、首选、排序、模型选择与 `SandboxSnapshot` 冻结 | `selectSOPSandbox`、`selectSOPSandboxForTargets`、`prepareAutoAssign`（选型职责保持原样） | 目录资产、执行器配置 |
| LOOP 调度与容量（既有） | `Run` 绑定、`quota_bucket`、`QueueEnteredAt`、`AdmissionState`、`Revision`、负载快照 | 原桶队列、晋升、容量并发限制、取消、失败收尾；接入 MSB 复查回调 | 驱动准入判断（由 `Engine` 注入回调或调用） |
| 对话工作区生命周期（既有） | `AssistantSession.WorkspaceRunID`、冻结 `SandboxSnapshot`、`WorkspaceCleanedAt`、快照归档与租约 | 打开/切换/复用/恢复工作区；准入失败保留原聚合状态 | 驱动准入判断（绑定前 + 恢复分支） |

#### 领域模型与不变量

| 领域元素 | 类型 | 职责与关键属性 | 不变量或业务规则 |
| --- | --- | --- | --- |
| `sandboxAdmissionTarget` | 值对象 | `Runner domain.Runner`（远端或指定执行机器快照，含 `OnlineSeq` 与 `Microsandbox`）、`Local bool`（是否为无 Runner 记录的平台服务端本机伪候选） | 一个目标代表一台具体机器身份，绝不使用池汇总就绪值或别的机器报告替代；`Microsandbox` 数据只来自 repo 实时查询结构，不经 JSON 反序列化（`OnlineSeq` 为 `json:"-"`） |
| `driverAdmissionVerdict` | 值对象 | `Allowed bool`、`Reason string` | `Allowed=true` 时允许继续进入后续权限/容量/配额检查（不代表已获名额、不代表 VM 已启动）；`Allowed=false` 时 `Reason` 非空且不含凭据/环境变量/无权机器信息 |
| `sandboxDriverAdmission` | 领域服务（无状态策略） | `dockerDriverAdmission`、`nativeDriverAdmission`、`microsandboxDriverAdmission` | Microsandbox 的 `Allowed` 严格等于 `domain.MicrosandboxEffectiveReady`；Docker/Native 输出与原检查条件等价 |
| `MicrosandboxTargetScope`（概念而非新持久模型） | 计算上下文 | 原授权范围内的候选机器集合：固定机 `{A}`、项目自动 `compatible` 通用候选、平台池原项目范围内 `poolRunnerEligible` 节点 | 准入过滤只从该集合中排除不合格节点，永不扩大范围、永不跨池/跨共享边界换机；集合为空即“无就绪目标” |
| 排队运行 `Run`（既有实体，规则补充） | 聚合根（既有 `RunsRepo` 持久化） | 冻结 `WorkflowSnapshot.SandboxSnapshot`（含 `microsandbox` 驱动与资产 ID）、`Status`、`AdmissionState`、`QueueEnteredAt`、`Revision` | 首次入队仅因就绪目标容量不足；出队前复查目标资格；失败/取消行 `admission_state='unstarted'` 不计 `OccupiedRuns`；取消记录保留且不被晋升；`SandboxSnapshot.Profile.Driver` 永不改写 |
| `AutoAssignEvaluator.CheckFixedRunReady` | 领域回调契约（repo 定义、engine 注入） | `func(run domain.Run) string`：返回非空失败原因表示该固定队列 Microsandbox 运行不得出队到原机 | repo 只在晋升事务内、当前桶有空闲名额（`occupied < limit`）时才消费该结果；检查本身在事务外执行，失败更新必须带 `status='queued' AND revision=?` CAS |

#### 应用用例与事务边界

| 用例或命令 | 执行顺序 | 事务或一致性边界 | 失败与恢复 |
| --- | --- | --- | --- |
| 对话打开/切入 Microsandbox 工作区 | ① 既有参数/会话权限/目标解析/机器一致性/冻结驱动检查 → ② 若需启动/恢复：读 `repo.Runner(绑定机ID)` 执行 MSB 准入 → ③ 不通过：立即返回 error；通过：走原 checkpoint 与写绑定（新建分支已在更早处预检通过后再 `startConversationWorkspace`） | 只读检查不落库；通过后的原绑定更新仍走既有 `SetAssistantSessionWorkspaceRun` 行锁事务 | 失败发生在任何写绑定与新 run 落库之前：原工作区、快照、未提交修改与 `s.workspaceRunID` 不变；返回工具 `isError:true` 文案，普通问答继续；原机恢复后用户/定时任务下一次请求自然重检 |
| 对话引擎恢复已清理/无目录工作区 | `EnsureConversationWorkspace`/`StartWorkspaceRestore`/LOOP 恢复进入重建分支 → 先查 MSB 准入 → 通过后才 `cancelQueuedRunnerWorkspaceCleanup` 与快照恢复 | 复用既有 workspace lease token；准入检查在清理标记清除和文件覆盖前执行 | 失败原样保留 `WorkspaceCleanedAt` 非零状态、归档快照与绑定（不主动取消排队中的清理任务之外的任何用户文件），错误写入 `FinishWorkspaceRestore` 的既有错误字段或直接返回；机器恢复后可再次请求 |
| LOOP 预检（runs/dispatch-preflight） | ① 原预检全流程（不调模型）→ ② 原硬错误检查 → ③ 只读计算 MSB 选择确定性、原范围就绪集与只读负载 → ④ 写 `out.Blocker`（经 error）或 `out.Warnings` | 全程只读（`ConversationSandboxes`、`LoadSnapshots` 等只读查询）；不调用模型、不入队、不加桶锁 | 目标状态变化只影响下一次预检；预检响应已 `no-store`；原选择配置不修改，恢复后直接重检即可 |
| LOOP 首次启动/需求派发 | ① 原沙箱选型（可含模型，FR-005 不变）与 `SandboxSnapshot` 准备、原权限/配额/凭据/执行器检查 → ② 沙箱为 Microsandbox 时按模式做目标准入/候选过滤（项目自动空集报错）→ ③ 原 `submitAutoAssignRun` 或 `PutRun` | 准入检查在名额写入前；真正名额由既有桶锁事务 `TryAdmitRunOnCandidate`/`prepareRunAdmission` 原子决定，`canAssignProjectRun` 权限在事务内复查 | 无就绪目标直接返回错误（不产生 run 行、不改偏好/配置）；就绪但满载进既有队列并返回 `queued` 状态与排队原因；并发抢名额失败由既有 `TryAdmit` 回退到下一候选或入队，绝不重复占位 |
| 队列周期晋升与可达性检查 | `promoteQueuedRuns`（既有 2s claim loop / Async 唤醒）→ `PromoteQueuedRunsWithAuto(eval)`：① 只读计算弹性 `plans` 与固定 Microsandbox 待出队行的 `fixedFail` map → ② 各桶按桶锁事务晋升/固定行失败落库 → ③ `failUnreachableAutoRuns` 处理项目自动不可达超时/全在线未就绪 | 检查在事务外（只读 repo 报告），落库在既有桶锁/行锁事务内并以 `status='queued'` + `revision` CAS 防竞争；不嵌套获取第二条连接 | 某桶失败只 `errors.Join` 记录不影响其他桶；CAS 失败（已被取消/晋升）静默跳过；失败行不发新 VM 任务，通过 `OnAutoRunFailed`/`e.publish` 推送最新详情 |
| 取消排队任务 | 原 `POST /api/runs/:id/cancel` → `Engine.Cancel` → `CancelQueuedRun` 行锁内 `status: queued → cancelled, admission_state: unstarted` → `publish` + `PromoteQueuedRunsAsync` | 单行事务与行锁；与晋升事务通过同行状态与 revision 互斥 | 已成功取消返回后，任何后续晋升 SQL 都因 `status='queued'` 条件不匹配而跳过；`OccupiedRuns` 不含 `unstarted` |

### 数据库表结构

本需求**不新增或变更任何表、字段、索引或迁移 SQL**，也无数据回填与 seed。仅读写既有存储：

| 表 | 相关既有字段与类型（本次无 DDL 变更） | 约束与索引（沿用现状） | 读写及关联 |
| --- | --- | --- | --- |
| `runners` | `id`、`status`、`online_seq`、`runner_version`、`os`、`arch`、`updated_at`、`last_seen_at`、`owner_user_id`、`run_limit`、`shared_project_ids` 等 | 主键 `id`；`online_seq` 由既有 `RegisterRunner`/`RunnerHeartbeat`/`MarkOfflineRunners`/`MarkRunnerOffline` 单调推进 | 只读读取目标机器状态与 `OnlineSeq`；FR-006 不写该表 |
| `runner_microsandbox` | `runner_id` PK、`ready`、`doctor_ready`、`docker_ready`、`msb_version`、`docker_version`、`checked_at`、`message`、`online_seq`、`updated_at` | 主键 `runner_id`；与 `runners` 锁顺序固定为 `runners` → `runner_microsandbox`（FR-006 不持有写锁也不加新锁） | 由 `RunnersRepo.Runner`/`Runners`/`RunnersForUser` 内部 `attachRunnerMicrosandbox` 批量只读关联到 `Runner.Microsandbox`；本需求代码不直接写 SQL 查它，全部经 repo 读取与 `MicrosandboxEffectiveReady` 判断 |
| `runs` | `status`、`admission_state`、`quota_bucket`、`queue_entered_at`、`revision`、`cancel_requested`、`snapshot`、`execution_context`、`quota_exempt` 等 | 既有列与索引不变；乐观并发依靠 `WHERE status='queued' AND revision=?` 与桶锁 `run_admission_locks` | 写入沿用 `PutRun`、`TryAdmitRunOnCandidate`、`EnqueueProjectAutoRun`、`promoteQueuedRun`、`failUnreachableAutoRuns`、`CancelQueuedRun`；仅固定队列出队失败新增一处与 `failUnreachableAutoRuns` 完全同构的 `failed/unstarted` 更新（复用同一事务内 GORM `Updates`） |
| `run_events`（经既有 append 帮助函数写入） | `run_id`、`type`、`message`、`created_at` 等既有结构 | 事件类型只用既有 `domain.RunEventFailed`（`run.failed`）与既有 `run.queued`/`execution.bound`/`run.started` | 失败原因通过 `appendAdmissionRunEvent` 写入既有失败事件类型，不新增事件枚举值 |

### 接口与集成契约

| 契约 | 调用方 → 提供方 | 输入与输出 | 错误、兼容与安全要求 | 定义或代码位置 |
| --- | --- | --- | --- | --- |
| `sandboxDriverAdmission`（内部 Go 接口） | `engine` 各调用点 → 三个驱动实现 | 输入 `sandboxAdmissionTarget{Runner domain.Runner, Local bool}`；输出 `driverAdmissionVerdict{Allowed bool, Reason string}` | 纯函数、并发安全；不查 DB、不调外部命令/网络/模型；`Local=true` 时 Docker/Native 用既有本机谓词，Microsandbox 返回未就绪（本机无 Runner 报告）；`Reason` 不含敏感环境变量或凭据 | `internal/engine/sandbox_driver_admission.go`（新增） |
| `Engine` 对 `httpapi` 暴露的对话/目标准入方法 | `agentToolGateway`（`httpapi`）→ `Engine` | 例如 `CheckConversationSandboxAdmission(runOrProfile domain..., runnerID string, forRebuild bool) error`（具体 Go 类型见下方分层落点 `admitConversationMicrosandbox`）与通用 `SandboxDriverAdmissionError`（可选薄类型，普通 `error` 亦可） | `httpapi` 不直接拼 Microsandbox 判定规则，只传入已解析目标与绑定机器；`Engine` 内部走 `sandboxDriverAdmission`；返回普通错误经 MCP 包装为 `isError:true` 工具结果，HTTP 200 JSON-RPC，不改既有错误协议 | `internal/engine/sandbox_driver_admission.go`（导出方法）+ `internal/httpapi/assistant_workspace_open.go`（调用） |
| `AutoAssignEvaluator` 扩展回调 | `engine.autoAssignEvaluator()` → `repo.PromoteQueuedRunsWithAuto` | 新增字段 `CheckFixedRunReady func(run domain.Run) string`（nil 安全：`nil` 时不做固定队列额外拦截，保证旧测试 `PromoteQueuedRunsWithAuto(nil)` 行为不变） | 只由 engine 注入；repo 仅对非 `project-auto:` 桶内且即将轮到名额的固定行调用其预计算结果；回调返回 `""` 表示可出队，非空为失败原因（仅 Microsandbox 固定运行产生非空） | `internal/repo/run_auto_admission.go`（修改 `AutoAssignEvaluator` 与 `promoteBucket`） |
| `POST /api/runs/preflight` 与 `POST /api/issues/:id/dispatch-preflight` | 前端 `sops.js`/`issues.js` → `runsHandlers` / `issuesHandlers.dispatchIssueRoute` → `Engine.PreflightSOPRun` | 请求/响应 JSON 结构完全不变；复用 `SOPRunPreflight.Blocker`、`Warnings`、`Sandbox`、`Machine`、`Target` | 已确定 MSB 无就绪：HTTP 200 且 `blocker != ""`（`errors.New` 由 handler 现有 `if err != nil { check.Blocker = err.Error() }` 转换），前端按钮禁用；风险/可能排队：`blocker == ""` 且 `warnings` 含对应文案；不改缓存头（已 `no-store`）；权限/首选冲突等原错误优先走原路径 | `internal/engine/run_preflight.go`、`internal/httpapi/runs.go`（不改）、`internal/httpapi/issue_routes.go`（不改） |
| `POST /api/runs` 与 `POST /api/issues/:id/dispatch` | 前端 / 派发器 → `runsHandlers` / `dispatchIssue` → `Engine.StartWithRepositories` | 请求与响应契约不变；无就绪首次启动返回既有 HTTP 错误 JSON `{"error": ...}`（`respond(c, err)`）；有就绪但满载返回 `201` 且 run `status="queued"`、`admissionState` 既有字段 | 服务端独立判断，调用方跳过预检或直接 POST 也无法绕过；权限/凭据/仓库/禁特权等原校验与错误码优先 | `internal/engine/run_start.go`；`internal/httpapi/runs.go`、`internal/httpapi/dispatch.go`（不改） |
| `POST /api/runs/:id/cancel` | 用户/前端 → `runsHandlers` → `Engine.Cancel` → `CancelQueuedRun` | 完全沿用现有契约；排队任务取消后 `status="cancelled"`、`admission_state="unstarted"`，记录保留在运行详情 | 不新增取消状态；取消与晋升竞争由既有行锁/revision/status 条件保证安全 | 无需改代码；在 `internal/httpapi` 或 `internal/engine` 扩展测试验证 AC-22 |
| `workbench_workspace_open` MCP 工具与 `/api/assistant/tasks` | Main Bot / 定时提示词任务 → `agentToolGateway.openConversationWorkspace` → `bindConversationWorkspace` | 参数与成功返回 JSON 不变；准入失败走既有 `callTool` `mcpToolTextResult(err.Error(), true)`（HTTP 200 JSON-RPC result `isError: true`） | 不改工具 schema、不新增工具；返回文本包含绑定机原因与 FR-004 诊断（有权查看者），提示保留原工作区且可在恢复后重试 | `internal/httpapi/assistant_workspace_open.go`（仅函数体插入校验，签名不变） |
| Runner 报告链路（FR-004 既有，只读依赖） | Runner → `POST /runners/microsandbox/report`、`POST /runners/heartbeat` → `RunnersRepo` | 既有上报 payload 与 `online_seq` 语义不变 | FR-006 绝不主动调用该接口或同步触发探测；也不修改 epoch 递增与报告合并规则 | 无改动 |

### 分层与代码落点

#### 1. 统一轻量驱动准入接口（新增 `internal/engine/sandbox_driver_admission.go`）

```go
package engine

type sandboxAdmissionTarget struct {
	runner domain.Runner // 含 OnlineSeq 与已 attach 的 Microsandbox；Local 时可为零值
	local  bool          // 平台服务端本机伪候选（runner.ID == ""）
}

type driverAdmissionVerdict struct {
	allowed bool
	reason  string
}

type sandboxDriverAdmission interface {
	evaluate(target sandboxAdmissionTarget) driverAdmissionVerdict
}
```

- **`microsandboxDriverAdmission`**（无字段 struct）：
  1. 取状态指针：`st` = `nil` 或 `&r.Microsandbox.MicrosandboxStatus`（仅当 `r.Microsandbox != nil`）。先算 `domain.MicrosandboxEffectiveReady(r, st)`，为 true 返回 `driverAdmissionVerdict{allowed: true}`。
  2. 为 false 时按下列**精确顺序**选择 `reason`（注意此顺序就是上述合取谓词取反的分解，不构成第二套判定规则）：
     - `target.local || r.ID == ""`：`"平台服务端本机未关联 Microsandbox 执行机器报告，请使用具备当前周期检查结果的就绪执行机器"`。
     - `r.Status != domain.RunnerStatusOnline`：`"执行机器当前不在线，无法启动 Microsandbox 环境"`。
     - `support := domain.ClassifyMicrosandboxSupport(r)`：
       - `domain.MicrosandboxSupportUnsupportedPlatform`：`"执行机器平台或架构不支持 Microsandbox（支持 Linux amd64/x86_64/arm64/aarch64 与原生 Apple Silicon macOS arm64/aarch64）"`。
       - `domain.MicrosandboxSupportRunnerUnknown`：`"无法识别执行机器的 Runner 版本，不能确认 Microsandbox 支持，请升级 Runner 至 " + domain.RunnerVersionMicrosandbox + " 或更新版本"`（**不含任何 Doctor/Docker 失败字样**）。
       - `domain.MicrosandboxSupportRunnerOutdated`：`fmt.Sprintf("执行机器 Runner 版本 %s 低于 Microsandbox 最低版本 %s，请升级 Runner 后重试", r.RunnerVersion, domain.RunnerVersionMicrosandbox)`。
     - `st == nil || st.CheckedAt == nil || r.OnlineSeq <= 0 || st.OnlineSeq != r.OnlineSeq`：`"该执行机器尚无本次上线周期的有效 Microsandbox 检查结果，请等待当前在线周期的探测报告完成后重试"`（覆盖报告缺失、`CheckedAt` 缺失、重连/重启后仅有断线前旧 `online_seq` 报告；不使用池汇总值或历史 `ready`）。
     - 以上均非（即平台/版本支持且当前周期报告完整但 Doctor/Docker 未全过）：`"Microsandbox 未就绪：" + domain.BuildMicrosandboxMessage(st.DoctorReady, st.DockerReady)`（双失败时 `BuildMicrosandboxMessage` 返回含 `msb doctor` 与 Docker 服务/当前用户访问权限两行提示）。若异常数据导致拼出空串，兜底 `domain.MicrosandboxMsgDoctor`。
- **`dockerDriverAdmission`**：
  - 为保持接口可纯测且本机条件与原位置完全一致，结构体注入本机检查闭包 `localDockerOK func() bool`（工厂在引擎中注入 `func() bool { return !e.executes() || runtime.DockerReady() }`；非引擎侧直接构造默认实例时可用 `runtime.DockerReady`）。
  - 判定：`target.local`（即 `runner.ID == ""` 的本机平台候选）→ `localDockerOK()`，失败原因沿用预检本机 Docker 文案；非本机远程 Runner → `allowed=true`（Docker 远程默认支持，与原 `candidateSupportsSandbox` L139 一致；Runner 在线/权限仍由原检查负责）。
- **`nativeDriverAdmission`**：
  - 字段 `driver string`、`localNativeOK func(string) bool`（工厂注入 `runtime.NativeSandboxAvailable`，外层在原条件处保留 `e.executes()` 因子——与原 `candidateSupportsSandbox` L136 `e.executes() && runtime.NativeSandboxAvailable(driver)` 完全一致）。
  - 判定：`target.local` → 原 `e.executes() && runtime.NativeSandboxAvailable(driver)`；远程 → `target.runner.SupportsNativeSandbox(driver)`；失败原因 `fmt.Sprintf("目标机器不支持沙箱「%s」", driver)`。仅用于替换原本就在调用这些条件的代码点（如 `candidateSupportsSandbox` 非 MSB 分支），不新增调用时机。

**引擎辅助方法（同文件或 `runner_auto_assign.go` 小函数）**：
- `func (e *Engine) sandboxDriverAdmission(driver string) sandboxDriverAdmission`：工厂，`microsandbox` → `microsandboxDriverAdmission{}`，`docker` → 对应 Docker 实现，默认/native 家族 → 对应 Native 实现。
- `func microsandboxStatusPtr(r domain.Runner) *domain.MicrosandboxStatus`：封装上述空值安全指针提取。
- `func (e *Engine) checkMicrosandboxRunnerAdmission(runnerID string) (domain.Runner, driverAdmissionVerdict)`：当 `runnerID != ""` 时经 `e.repo.Runner(runnerID)` 实时读取（保证 `Microsandbox` 与 `OnlineSeq` 最新；2 次轻量主键查询），不存在则返回离线/不存在原因；`runnerID == ""` 时返回未就绪的本机原因。
- 诊断权限门控辅助：`canViewRunnerDiagnostics(runner domain.Runner, projectID string, userID int64) bool`：个人对话 `projectID == ""` 用 `repo.CanUseConversationRunner`（或 `runner.OwnerUserID == userID && runner.OwnerUserID > 0`），项目范围用 `repo.CanUseRunner(runner, projectID, userID)`（平台池节点不在这里展示单机名/ID，池范围统一用汇总措辞）。调用方若尚未做权限检查，先用它包裹具体诊断，避免越权泄露（NFR-002）。

#### 2. 对话工作区准入落点（FR-006-02，AC-06～AC-09，AC-23～AC-24）

**(a) `httpapi` 层前置检查：`internal/httpapi/assistant_workspace_open.go` `bindConversationWorkspace`**

为保证“新建分支在创建 run 记录之前失败”与“切换/接入分支在保存旧快照、写新绑定之前失败”，分两个紧邻插入点，共用 `agentToolGateway` 上一个私有方法 `checkConversationSandboxOpenAdmission(bindingRun domain.Run, forNew bool, wantedSandboxID string, conv domain.AssistantSession, s *AgentToolSession) error`（或内联两段短逻辑）：

1. **新建分支插入点（L509 `if !reuse {` 内部、`startConversationWorkspace` 之前）**：
   - 先按原代码 `sandbox, err := h.repo.ResolveConversationSandbox(s.ProjectID, wanted)`（与 `startConversationWorkspace` L594 完全一致的解析）取得 `sandbox`；解析失败原样返回资产/可见性错误（原错误优先）。
   - 若 `sandbox.Driver != domain.SandboxDriverMicrosandbox` 直接继续原 `startConversationWorkspace`（Docker/Native 零改动）。
   - 若 `sandbox.Driver == domain.SandboxDriverMicrosandbox`：目标绑定机器 ID 为 `target := conv.Execution()` 的 `target.RunnerID`（与 `startConversationWorkspace` L602-605 写入的 `ExecutionRunnerID` 完全相同），`ProjectID` 为 `s.ProjectID`、用户为 `s.UserID`。
   - 调用引擎方法 `h.engine.CheckMicrosandboxRunnerStart(projectID string, userID int64, runnerID string, detailAllowed bool) error`（引擎导出方法，内部用统一接口 + 诊断权限门控；若 `runnerID == ""` 返回未就绪原因）。失败立即 `return binding, err`（未创建任何 run、未触碰原绑定）。通过后再调原 `startConversationWorkspace`（其内部 `startWorkflowDefinitionSeeded` 还会做一次服务端兜底检查，见第 4 节）。
2. **已存在目标分支插入点（L529-531 冻结驱动白名单检查之后、L532 `if binding.Run.ID == s.workspaceRunID` 之前）**：
   - 只对冻结驱动为 Microsandbox 的目标检查：`driver` 取 `binding.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver`（`SandboxSnapshot == nil` 的旧运行回退用 `WorkflowSandbox(SandboxProfileID)` 查 Driver；不为 Microsandbox 则零改动跳过）。
   - 运行中实例直接复用（不重查）的精确谓词 `conversationWorkspaceReusableLive(run)`：
     ```go
     reusableLive := run.WorkspaceCleanedAt.IsZero() && !run.CancelRequested &&
         ((run.IsWorkspace() && run.LiveWorkspace()) ||
             (!run.IsWorkspace() && run.Status != "queued" && !sopStopped(run)))
     ```
     即：未回收、未取消的对话工作区且处于 `running/waiting`（`LiveWorkspace()`），或未回收、未取消且未停止（非终态、非已暂停 `sopStopped`）的借用 LOOP 工作区 → 属于“运行中实例直接复用”，**不检查 Microsandbox 就绪**（Q10/AC-08），直接返回原流程。
   - 其余（新建以外的已存在目标）即停止/已回收/取消中需重启或恢复快照（AC-09，包括 `choice.WorkspaceRunID` 接入已停止或回收的原 LOOP 工作区）：
     - 目标机器：`runnerID := h.workspaceExecutionRunner(binding.Run)`（已含 legacy 默认机回退，且前面 L524 已保证它等于对话绑定机 `conv.Execution().RunnerID`，满足“原机器”约束）。
     - 权限：借用 LOOP 写权限 L521 和机器一致性 L524 已在前面通过；此处再取 `runner` 用 `CanUseConversationRunner(runner, s.ProjectID, s.UserID)` 判定是否展示详细 FR-004 诊断。
     - 调 `h.engine.CheckMicrosandboxRunnerStart(s.ProjectID, s.UserID, runnerID, detailAllowed)`；失败立即返回 error，不执行后面的 `s.workspaceTurn.checkpoint`（L540）、`SetAssistantSessionWorkspaceRun`（L551）和 `ReleaseConversationWorkspace`（L559）。

**为什么覆盖三类入口且满足错误/交互要求：**
- 项目对话、个人对话、`/api/assistant/tasks`（`executeAssistantTask` 创建 `RunID==""` 的普通项目会话并提示调用 `workbench_workspace_open`）全部经过 `bindConversationWorkspace`，且各自原有的机器绑定、手动绑定权限（`bindTurnExecutionTarget`/`canUseBoundRunner`）未动。
- 对话工作区准入函数**只查驱动就绪、不查 `RunLimit`、不查 `LoadSnapshots`、不调 `PutRun` 的 LOOP 名额**（对话 `Kind=workspace` 的 `startWorkflowDefinitionSeeded` 本来就 `prepareRunAdmission` 早退），LOOP 名额满不影响对话（Q3/AC-07）。
- 错误经 `callTool` 成为 MCP `isError:true` 文本（HTTP 200），保留当前会话模式和原绑定工作区；模型可向用户说明原因并继续平台/普通问答；原机恢复后再次调用 `workbench_workspace_open`（或下一轮定时任务）重新走准入即可成功。由于检查失败发生在 `openConversationWorkspace` L314 之前，不会触发 `s.requestMode(...)` 或把详细原因替换成通用 `assistantWorkspaceFallbackPrompt`。
- AC-23：准入失败不改 `s.SandboxProfileID`、`conv.SandboxProfileID`、`AssistantPreferences`、仓库首选或原 `Run.WorkflowSnapshot`，绝不改选 Docker/Native。
- AC-24：检查是每次请求执行时实时 `repo.Runner` 读取当前 `OnlineSeq` 有效报告；若选型/预检时未就绪但进入准入时已就绪，准入自然放行原 Microsandbox 资产与冻结配置。

**(b) 引擎恢复分支兜底（`internal/engine/conversation_workspace.go`）**

防止不经 `bindConversationWorkspace` 的恢复入口绕过准入（如 `StartWorkspaceRestore` 后台恢复、`PrepareConversationWorkspace` HTTP 准备接口、LOOP 恢复 `RestoreConversationWorkspaceIfNeeded`）：

- 在 `Engine` 增加私有方法 `admitMicrosandboxWorkspaceRebuild(run domain.Run) error`：
  - 取冻结驱动 `run.WorkflowSnapshot.SandboxSnapshot`（nil 时回退 `SandboxProfileID`）；非 Microsandbox 直接 `return nil`。
  - 若 `run.WorkspaceCleanedAt.IsZero()` 且满足运行环境直接复用条件（对远端 runner：`defaultExecutionRunner(run) != ""` 的未清理工作区；对话新建未清理工作区已由首次打开前置准入与 `startWorkflowDefinitionSeeded` 覆盖）则 `return nil`；本函数核心只在**已回收/已清理需恢复**或明确要求重建时返回 `checkMicrosandboxRunnerStart` 结果。
- 插入点 1：`ensureConversationWorkspace` 在 L311-313 `else if runner != "" && run.WorkspaceCleanedAt.IsZero() { return nil }` 以及 L295-310 本地未清理 early-return **之后**的 L314（`var err error` 前、L316 `cancelQueuedRunnerWorkspaceCleanup` **之前**）调用 `admitMicrosandboxWorkspaceRebuild(run)`。这样未清理 runner 工作区的每轮调用（`assistant_workspace_turn.go:146`）已在 L312 返回，绝不会逐轮重查。
- 插入点 2：`restoreCheckpointBeforeExecution` 在 `checkpoint.SavedAt == nil` 分支 L575 `if !run.WorkspaceCleanedAt.IsZero() && e.defaultExecutionRunner(run) != ""` 内、`cancelQueuedRunnerWorkspaceCleanup` 之前，也调用同一 helper（因 `restoreCheckpointBeforeExecution` 调 `EnsureConversationWorkspace` 时也会经过插入点 1，检查是纯只读幂等，不会重复副作用）。

#### 3. LOOP 预检落点（FR-006-03，AC-10～AC-13）

**(a) `sop_sandbox.go` 同源 `supported` 闭包提取（行为零变化）**

- 把 `selectSOPSandbox` L43-73 的 `runner`、`nativeAvailable`、`dockerAvailable`、`poolLabel`、`supported` 构造原封不动提取为：
  `func (e *Engine) sopSandboxSupportFilter(wf domain.WorkflowDefinition, ec *domain.TelemetryContext, repositories []domain.RepositoryContext) func(domain.SandboxProfile) bool`
  （`poolLabel` 只在该闭包与 `bind` 中使用；`bind` 需要的 `poolLabel` 可在 `selectSOPSandbox` 里按原表达式 `poolLabel := ""` / 原条件保留，或让提取方法多返回 `poolLabel string`——推荐返回 `(supported func(domain.SandboxProfile) bool, poolLabel string)`，`selectSOPSandbox` 内 `supported, poolLabel := e.sopSandboxSupportFilter(...)`，`bind` 闭包原文不动）。
- 这样 FR-005 选型闭包与预检候选计数共用同一 SSOT，不改 `selectSOPSandbox`/`selectSOPSandboxForTargets` 签名与返回契约，既有 16 处调用测试无需改动。

**(b) `runner_auto_assign.go` 通用候选收集提取（行为零变化）**

- 把 `prepareAutoAssign` L150-166（遍历 `autoAssignCandidates(ec, false)`、跑 `planAutoAssignCandidate` 过滤与记录 `incompatible`、两类 `len(candidates)==0` 错误）提取为 `func (e *Engine) generalAutoAssignCandidates(wf domain.WorkflowDefinition, ec domain.TelemetryContext, repositories []domain.RepositoryContext) ([]autoAssignCandidate, error)`。
- `prepareAutoAssign` 首行调用它；预检分类器在 `autoAssign` 场景也调用它，从而和 `prepareAutoAssign` 内的 `supported` 闭包 `slices.ContainsFunc(general, func(c) { return e.candidateSupportsSandbox(c, profile.Driver) })` 输入集合严格一致（避开 L204 `candidates[:0]` 原地复用底层数组造成的切片别名问题）。

**(c) 预检确定性分类器（`run_preflight.go` 或同包新私有方法，纯只读）**

在 `PreflightSOPDefinition` 的 switch（L252-263）里已得到 `profile` 与 `candidates`（`autoAssign` 分支已有 `candidates`，非自动分支通过 `prepareAutoAssign` 同源计算）之后，只在需要时运行 `classifyPreflightSandbox`：

输入：`wf, ec, repositories, autoAssign, profile, autoCandidates`（`autoAssign` 时把 L255 `prepareAutoAssign` 返回的 `candidates` 作为通用兼容候选——对于 `supported` 过滤 `ConversationSandboxes` 时直接复用 `e.candidateSupportsSandbox(c, p.Driver)` 配合 `general` 候选列表；简单起见在 `autoAssign` 分支预检里直接用 `e.generalAutoAssignCandidates` 结果，只做只读内存计算，成本为既有候选遍历同级，且无外部调用）。
输出结构：`determined bool`、`msbCandidatePresent bool`：

1. `!wf.AutoSelectSandbox`：`determined = true`，`msbCandidatePresent = profile.Driver == microsandbox`（固定沙箱显式绑定，不走模型）。
2. `wf.AutoSelectSandbox == true`：
   - `preferred, err := e.repositorySandboxPreference(ec.ProjectID, repositories)`。因为原 `selectSOPSandbox`/`prepareAutoAssign` 已经先执行成功（若首选冲突或首选无效它们已返回 error → Blocker，满足原错误优先），此处 `err == nil`；若 `preferred != ""` → `determined = true`（唯一有效仓库首选直选，且 `profile` 就是该首选沙箱）。
   - `preferred == ""`：计算 `choices` = `e.repo.ConversationSandboxes(ec.ProjectID)` 过滤 `supported`（非 `autoAssign` 用 `e.sopSandboxSupportFilter(wf, &ec, repositories)`；`autoAssign` 用与 `prepareAutoAssign` L197 相同的闭包）。注意此处**不按 `workspaceSandboxID` 单独判确定**（AC-10 禁止把排序首项当确定选型）：
     - `len(choices) == 1` → `determined = true`（唯一合法候选，FR-005 此时不调模型直选它）。
     - `len(choices) > 1` → `determined = false`（仍待 Agent 决定；`preflight=true` 返回的 rank-0 `profile` 仅是预览）；`msbCandidatePresent` = `choices` 中是否存在 `Driver == microsandbox`。

**(d) 在 `PreflightSOPDefinition` 中的插入位置与判断规则**

- 插入点：放在原有目标机器检查块（L275-304）以及原有 `requireRunnerSandboxVersion`/`requireProjectCredentialRunner`/`requireRunnerRepositoryCapabilities`/`requireRunnerExecutors`/`planSOPExecutorSteps`（L305-320）**全部通过之后**、`for _, repository := range repositories` Git Token 警告循环之前（约 L326 后），确保“资产失效、首选冲突、权限、离线、凭据等原有错误优先处理”。返回硬阻塞时使用 `return out, err`（与函数内其他 Blocker 一致，由两个 HTTP handler 的 `if err != nil { check.Blocker = err.Error() }` 统一转 HTTP 200 `blocker`；`out` 上已计算的 `Warnings` 若随 error 返回——检查现有 handler：`if err != nil { check.Blocker = err.Error() }` 后 `check` 变量是值拷贝，`PreflightSOPDefinition` 返回的 `out` 被赋给 `check` 后再覆盖 `check.Blocker`，所以 `out.Warnings` 不会丢，且预检阻塞时只关心 `Blocker`）。
- 具体分支（只影响 Microsandbox 及含 Microsandbox 的待定候选；Docker/Native 直接跳过本段）：
  - 计算 `readyTargets` 与 `wouldQueue`（全部只读，不入队、不预留）：
    - `autoAssign == true`：遍历 switch 里 `prepareAutoAssign` 返回的 `candidates`（已是通用兼容候选），以 `microsandboxAdmission`（`e.checkMicrosandboxRunnerAdmission` 或直接对候选携带的已 attach `c.runner` 调统一接口；为避免循环内 N 次 DB 往返，优先对 `c.runner` 直接调 `microsandboxDriverAdmission.evaluate`——`c.runner` 来自 `autoAssignCandidates` 内部 `Runners()`/`RunnersForUser`，已带最新读取的 `Microsandbox` 与 `OnlineSeq`）筛出 `readyCandidates`。
      - `wouldQueue`：收集 `readyCandidates` 中 `shared == true` 的 ID，调 `loads, err := e.repo.LoadSnapshots(sharedIDs)`，再算 `platformLimit := e.repo.PlatformRunnerRunLimit()`；直接复用纯函数 `rankAutoAssignCandidates(readyCandidates, loads, platformLimit)`，`len(...) == 0` 即按现有并发策略需排队（与首次提交实际用的可用目标筛选函数完全相同）。
      - `out.Machine`：若 `len(readyCandidates) > 0`，可将其排在展示首位或保持原 `candidates[0]`（推荐仅用于内部判断，保留原 `out.Machine` 展示或设为 `readyCandidates[0]` 均可；为减少行为差异，保留原 `out.Machine` 赋值不动，`blocker`/`warnings` 按 `readyCandidates` 计算）。
    - `!autoAssign && ec.ExecutionPool == domain.ExecutionModeCloud && !ec.ExecutionPinned && !ec.WorkflowRunnerPinned`（平台机器池目标，对应预检 L278 `cloud_pool` 分支）：取原 `poolLabel := e.cloudPoolLabel()`，遍历 `e.eligiblePoolRunners(poolLabel)`（`eligiblePoolRunners` 内部基于 `e.repo.Runners()`，已带 `Microsandbox`），过滤 `poolRunnerEligible` 已由函数保证，再逐个调 MSB 准入筛出 `readyPool`；`readyTargets` 即 `readyPool`。`wouldQueue` 用 `e.repo.LoadSnapshots(nil)[repo.PlatformAdmissionBucketKey]` 与 `e.repo.PlatformRunnerRunLimit()`（`limit > 0 && (load.OccupiedRuns >= limit || load.QueuedRuns > 0)`）。池的 blocker 文案用汇总原因（不点名具体节点 ID/名称，可概括主要失败项如“池内节点无当前有效报告或 Doctor/Docker 未通过”），不泄露其他项目机器信息。
    - 其余为固定机器 A（含 `ec.ExecutionRunnerID != ""` 的固定/绑定/借用工作区机器；若 `ec.ExecutionRunnerID == ""` 的本机平台路径 `target="cloud"` 且 driver 为 Microsandbox，则按本机目标准入判断，无报告即阻塞）：`ready` = 对 `repo.Runner(ec.ExecutionRunnerID)` 跑统一 MSB 准入（离线已在 L290-292 原检查报过原错误；在线未就绪进入此处判定）。`wouldQueue`：若 `runner` 就绪且为本机个人桶（`runner.OwnerUserID > 0`）读 `loads["runner:"+id]` 与 `runner.RunLimit`（`limit > 0 && (occupied >= limit || queued > 0)`）；`OwnerUserID == 0` 的共享平台桶读 `loads[repo.PlatformAdmissionBucketKey]` 与平台 `limit`（`LoadSnapshots([]string{ec.ExecutionRunnerID})` 一次已同时返回这两个桶的负载）。
  - 判定规则（严格对应 AC-10/11/12）：
    - `determined && profile.Driver == domain.SandboxDriverMicrosandbox`：
      - `readyCount == 0` → `return out, errors.New(blockerReason)`（与函数内其他预检硬错误一致，固定机 `blockerReason` 直接取统一准入 `verdict.reason`——包含平台/版本/无当前报告/`msb doctor`/Docker 提示；项目自动无就绪可用 `"当前允许范围内没有 Microsandbox 就绪的执行机器"` 加首个通用原因或概括指引；池用上述汇总原因）。HTTP handler 转为 `Blocker != ""`，前端 `start.disabled=true`（AC-10）。
      - `readyCount > 0 && wouldQueue` → `out.Warnings = append(out.Warnings, lang.Text("提交后可能排队：当前 Microsandbox 就绪的执行机器运行名额已满或已有排队任务，提交后任务将进入队列等待名额。", "Submission may queue: ..."))`，不返回 error，允许提交（AC-12）。
      - `readyCount > 0 && !wouldQueue` → 不加 Blocker 也不加 MSB 排队警告。
    - `!determined && msbCandidatePresent`（多个合法候选含 Microsandbox 且待 Agent 决定）：计算当前原授权范围内 MSB 就绪机器数（无论最终若选其他驱动如何，只看 Microsandbox 就绪资源）：若为 0，追加 `out.Warnings = append(out.Warnings, lang.Text("潜在风险：多个沙箱候选仍待运行时 Agent 选择，其中包含 Microsandbox，但当前允许范围内暂无 Microsandbox 就绪执行机器；若 Agent 选定 Microsandbox 可能无法启动。本次预检不阻塞其他沙箱选型。", "..."))`；**绝不**移除或重排候选、不改 `out.Sandbox`/`AutoSandbox` 的既有 FR-005 预览逻辑（AC-11）。
  - AC-13 由第 4 节的启动时实时准入保证：预检不保存任何凭证/token、不锁定结果，`/api/runs` 与 `/api/issues/:id/dispatch` 每次都会走 `startWorkflowDefinitionSeeded` 的最新判断。

#### 4. LOOP 首次启动与平台池绑定落点（FR-006-04，AC-13～AC-17、AC-23、AC-24）

**(a) `startWorkflowDefinitionSeeded`（`internal/engine/run_start.go`）**

- 选型 switch（L206-218）、`resolveSandbox`（L222）、`requireRunnerSandboxVersion`（L232）与 `!autoAssign` 的凭据/执行器/分支/仓库能力检查（L244-266）**全部原样保留且先执行**。
- 在 L266 之后（`now := time.Now().UTC()` 之前）插入统一的首启动 Microsandbox 准入块：
  - 前置跳过条件：`profile.Driver != domain.SandboxDriverMicrosandbox`（Docker/Native 原逻辑零触碰）或 `executionContext.ParentRunID != ""`（嵌套子 LOOP 直接复用父运行已启动环境，满足 AC-17 不逐节点重查；父 LOOP 顶层首次启动已完成准入）。
  - 分支 1 `autoAssign`（项目自动分配，`ec.ExecutionPool == domain.ExecutionPoolProjectAuto`）：
    - 对 `candidates` 逐个跑 `microsandboxDriverAdmission{}.evaluate(sandboxAdmissionTarget{runner: candidate.runner})` 过滤出 `readyCandidates`。
    - 若 `len(readyCandidates) == 0`：返回 `apperr.New(apperr.Conflict, reason)`（reason 概括原允许范围内无 MSB 就绪机器；由于项目自动候选都来自项目授权范围，附加首台候选失败的通用类别原因如版本过低/报告缺失/Doctor-Docker 未通过指引不涉密），**在创建 `r` 和 `PutRun` 之前返回**——首次提交无就绪绝不入队（AC-14/AC-23）。
    - 若 `len(readyCandidates) > 0`：用 `candidates = readyCandidates` 继续原代码（L328 `e.submitAutoAssignRun(r, candidates)`）。`submitAutoAssignRun` 原有的 `LoadSnapshots` → `rankAutoAssignCandidates`（仅空闲可用桶）→ `TryAdmitRunOnCandidate`（原子占位 + 权限复查）→ 全部未获名额时 `EnqueueProjectAutoRun` 完全不动。结果自然实现 AC-15（A 空闲未就绪被过滤、B 就绪有名额可承接、C 满载不在 available 中、D 无权在 `autoAssignCandidates`/`canAssignProjectRun` 已被排除）、AC-18（全就绪满载才入队并显示原排队原因）、AC-24（准入时刻已就绪的候选正常入选）。
    - 多目标负载排序细节：`rankAutoAssignCandidates` 会打乱可用候选并稳定按 `(RunningRuns, OccupiedRuns)` 排序，`submitAutoAssignRun` 按该序尝试；如果有多个空闲目标，沿用既有负载排序规则（AC-15“多目标沿用现有负载排序、授权与并发上限”）。
  - 分支 2 未固定平台机器池目标：`executionContext.ExecutionPool == domain.ExecutionModeCloud && !executionContext.ExecutionPinned && !executionContext.WorkflowRunnerPinned`：
    - `poolLabel := e.cloudPoolLabel()`，构造 `compatible := func(r domain.Runner) bool { return microsandboxDriverAdmission{}.evaluate(sandboxAdmissionTarget{runner: r}).allowed }`。
    - 若 `e.cloudPool.serves(ec.ProjectID)` 为 false 且 `cloudPool` 要求原范围限制：与 `cloudPoolRunner`/`bindPoolRunner` 既有语义一致（既有 `ExecutionPool==Cloud` 运行本就走 `bindPoolRunner` 按 `cloudPoolLabel` 分配）；只在原池标签与项目服务范围内取 `readyPool`（遍历 `eligiblePoolRunners(poolLabel)` 并应用 MSB `compatible`；同时 `eligiblePoolRunners` 只做 label/capable 过滤，若池配置了 `Projects` 限制须先用 `e.cloudPool.serves(ec.ProjectID)` 校验当前项目确在原池服务范围内，池配置不服务该项目时按原错误处理）。
    - `len(readyPool) == 0` → 返回错误，首次提交不进入 `PutRun` 排队（AC-13/AC-16）。
    - 若 `readyPool` 非空：若当前 `executionContext.ExecutionRunnerID` 不在 `readyPool` 中（例如 `selectSOPExecutionTarget` L375 的 `cloudPoolRunner` 在不知沙箱类型时预挑了一台在线但未就绪的池机器），用 `pickPoolRunner(poolLabel, compatible)` 在就绪节点内重选初始 `ExecutionRunnerID` 并保持 `ExecutionPool = ExecutionModeCloud`。后续仍由原 `PutRun` 处理 `platform` 桶容量（池节点 `OwnerUserID==0` 不占个人豁免桶），名额满可入队。
  - 分支 3 固定机器 A（其余全部情况：`workspace == true` 对话新工作区、`ExecutionPinned` 会话绑定、`WorkflowRunnerPinned` 流程/需求指定机器、`WorkspaceRunID != ""` 借用对话工作区且非子嵌套、用户手动/默认指定 `ExecutionRunnerID`）：
    - `runnerID := executionContext.ExecutionRunnerID`（若为空且为本机平台目标，按 `local` 目标调准入 → 未就绪）。
    - 用 `e.checkMicrosandboxRunnerAdmission(runnerID)` 实时取 `repo.Runner` 跑统一 MSB 准入；不通过 → 返回 `apperr.New(apperr.Conflict, reason)`。注意此处不额外改 `CanUseRunner` 权限语义（原有 `requireWorkflowRunner`/`bindSOPConversationWorkspace`/调用方权限检查已在前置执行；若 `runnerID` 非流程绑定而是个人默认机，权限仍归既有绑定规则），详细诊断因目标是调用方绑定/指定机器而允许展示。
    - 通过 → 继续原 `PutRun`：若桶满载由 `prepareRunAdmission` 原机制入队（AC-14“A 就绪时仍只用 A”、AC-18/AC-21）；绝不把 `ExecutionRunnerID` 改成 B。

**(b) 平台池实际绑定 `bindPoolRunner`（`internal/engine/cloud_pool.go`）**

- 保持函数开头的 `WorkflowRunnerPinned`、`ExecutionPool == ProjectAuto`、`ExecutionPinned` 分支不动（固定/借用/对话绑定工作区已走各自原机约束）。
- 在 L279 构造 `compatible` 处调整为：
  ```go
  if snapshot := run.WorkflowSnapshot.SandboxSnapshot; snapshot != nil &&
      snapshot.Profile.Driver == domain.SandboxDriverMicrosandbox {
      compatible = func(r domain.Runner) bool {
          return microsandboxDriverAdmission{}.evaluate(sandboxAdmissionTarget{runner: r}).allowed
      }
  } else if snapshot := run.WorkflowSnapshot.SandboxSnapshot; run.WorkflowSnapshot.AutoSelectSandbox &&
      snapshot != nil && domain.NativeSandboxDriver(snapshot.Profile.Driver) {
      // 原 native compatible 闭包逐字不动
  }
  ```
  （即 Microsandbox 无论 `AutoSelectSandbox` 是否开启，池内实际挑选只认 MSB 就绪节点；`pickPoolRunner` 内部先跑 `eligiblePoolRunners(label)` 已限定池标签、`OwnerUserID==0`、协议能力，再应用 `compatible`，因此严格只在原池范围内选就绪节点，满足 AC-16。）
- L255 `previous != ""`（此前已绑定但未推进过节点）的复用短路条件增加对 Microsandbox 的就绪判断：
  - 若 `previous` runner 在线且驱动非 MSB → 原样立即返回。
  - 若驱动为 MSB 且该 runner 仍 MSB 有效就绪（或该机已有代码工作区进度 `hasWorkspaceProgress`，尊重工作区归属约束）→ 原样返回。
  - 若驱动为 MSB、`previous` 在线但已未就绪且尚未产生代码进度 → 不保留它，继续向下到 L271 `pickPoolRunner(label, compatible)` 在原池内挑当前就绪节点（绑定到别的池内就绪节点属于平台池原范围内分配，不违反固定机规则）。若此时池内暂无 MSB 就绪节点，沿用函数既有 `poolBindWait`（10 分钟）+ 2s `select` 循环节奏等待池机器状态变化，不新增计时器；只是把超时/等待提示对 Microsandbox 分支补充“Microsandbox 就绪”字样，避免误导用户（复用 `execution.waiting` 既有事件类型）。
- `waitForBoundPoolRunner` 与 `validateAutoAssignBinding` 的既有离线重连和工作区归属约束保留；已运行 LOOP 恢复时经 `RetryContext` 走第 5 节检查。

#### 5. 容量排队、出队、异常与重试落点（FR-006-05，AC-17～AC-22；AC-15/18 出队复查）

**(a) 项目自动分配出队计划 `autoAssignPlan`（`internal/engine/runner_auto_assign.go`）**

- 保持 `candidates` 构建（`platformAutoCandidates` 或带 `CanUseRunner` 与 `DefaultSelectionBlocker()==""` 的单机候选）和 `planAutoAssignCandidate`（仓库/凭据/执行器通用能力）原样。
- L275-277 过滤条件在原 `candidateSupportsSandbox` 之外追加 `&& e.candidateSandboxTargetReady(candidate, driver)`，其中新增小方法：
  `func (e *Engine) candidateSandboxTargetReady(c autoAssignCandidate, driver string) bool`：当 `driver != microsandbox` 时恒返回 `true`（Docker/Native 原行为零变化）；当 `driver == microsandbox` 时要求 `c.runner.ID != ""` 且 `microsandboxDriverAdmission{}.evaluate(sandboxAdmissionTarget{runner: c.runner}).allowed`。
- 结果：进入 `plans.byID` 的每个弹性计划都只指向该目标桶内当前 MSB 就绪且通用兼容的机器；未就绪机器 B（即使在线、有名额释放）也不会把排队任务绑到自己身上（AC-18“未就绪机器释放名额不能触发错误分配”）。
- `autoAssignPlan` 在 `PromoteQueuedRunsWithAuto` 的既有调用位置（事务外 `planAutoRuns`）执行；`promoteBucket`/`promoteQueuedRun` 事务内原有 `canAssignProjectRun` 权限复查、`row.Revision` 乐观锁、`limit/occupied` 桶锁检查全部保留，防止竞态越权或重复晋升（NFR-003）。

**(b) 项目自动可达性与宽限 `checkAutoRunReachable`（`runner_auto_assign.go`）**

- 保留原函数签名 `func (e *Engine) checkAutoRunReachable(run domain.Run, now time.Time) string`（`repo` 只通过函数字段调用它，单测可直接传受控 `now` 验证精确 2 分钟边界而无需 sleep）。
- 若 `wf.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox`：原函数体一字不动执行（Docker/Native 离线宽限与兼容规则完全回归不变）。
- 当 `driver == microsandbox` 执行以下专用分支（先保留 L284 `wf.SandboxSnapshot == nil` 守卫）：

```go
// 仅项目自动分配弹性队列会调用本函数；只处理 Microsandbox。
generalCount := 0
readyOnline := false
var offline []autoAssignCandidate
for _, c := range e.autoAssignCandidates(ec, true) {
    // 通用能力兼容（仓库/凭据/执行器/项目共享授权）仍按原规则过滤；
    // 注意 autoAssignCandidates(includeOffline=true) 内部局部变量 Status 覆写
    // 不影响追加的 view.Runner，因此 c.runner.Status 是持久化真实在线状态。
    if e.planAutoAssignCandidate(&c, wf, ec, run.RepositoryContexts()) != nil {
        continue
    }
    generalCount++
    online := c.runner.ID != "" && c.runner.Status == domain.RunnerStatusOnline
    // 本机伪候选 runner.ID == "" 无 MSB 报告，不视为 readyOnline，也不入 offline
    if online && microsandboxDriverAdmission{}.evaluate(sandboxAdmissionTarget{runner: c.runner}).allowed {
        readyOnline = true
        break
    }
    if !online && c.runner.ID != "" && c.runner.Status != domain.RunnerStatusOnline {
        offline = append(offline, c)
    }
    // 在线但 Microsandbox 未就绪：既不触发 readyOnline，也不放入 offline。
}
if readyOnline {
    return "" // AC-19/AC-20 分支一：有就绪目标即可达；满载与否由原名额机制决定
}
if len(offline) == 0 {
    if generalCount == 0 {
        return "项目已无兼容的执行机器，请检查机器共享、沙箱和执行器凭据后重试"
    }
    // AC-20 分支二：所有候选均在线但均未就绪，直接失败，不加宽限。
    return "项目候选执行机器当前均在线但均未通过 Microsandbox 就绪检查，请检查 msb doctor、Docker 服务或当前用户访问权限后重试"
}
graceStart := run.QueueEnteredAt // 之前等待容量的时间不计入离线宽限
for _, c := range offline {
    if since := runnerOfflineSince(c.runner); since.After(graceStart) {
        graceStart = since
    }
}
if now.Sub(graceStart) <= autoAssignOfflineGrace {
    return "" // 正好 2 分钟仍在宽限内
}
// AC-19 超宽限：failUnreachableAutoRuns 将 status=failed, admission_state=unstarted，
// 写 RunEventFailed 原因并广播，不修改 WorkflowSnapshot.SandboxSnapshot（不改选沙箱）。
return "最后就绪的 Microsandbox 执行机器离线超过 2 分钟且仍无就绪机器恢复，请恢复执行机器 Microsandbox 检查后重试"
```

逐场景核对（全部映射到上述分支）：
- **AC-19 分支一（全兼容离线）**：无 `readyOnline`，`len(offline) > 0`。A 是最后离线者，`runnerOfflineSince(A)` 为 A 离线转换时间且晚于 `QueueEnteredAt`，故 `graceStart = A 离线时刻`，与之前排队时长无关；`now == graceStart+2min` 返回 `""`，`now == graceStart+2min+1ms` 返回非空 → 在当次调度检查被 `failUnreachableAutoRuns` 标失败并记录原因。
- **AC-19 宽限内 A 重连**：重连时 `RunnerHeartbeat` 已将 `online_seq` 递增，若 A 只重连但还未完成本次上线周期探测，`st.OnlineSeq != r.OnlineSeq` → `MicrosandboxEffectiveReady` 为 false（不沿用旧记录）。若 A 重连且完成本周期检查通过 → `readyOnline=true` 返回 `""`；有名额则由 `autoAssignPlan` 承接，仍满载则留在队列等名额。
- **AC-19 分支二（A 离线 + B 一直在线但未就绪）**：B 在线未就绪，不进 `offline` 也不置 `readyOnline`，因此 B 的存在、B 心跳（`LastSeenAt`/`UpdatedAt` 更新）都完全不改变 `graceStart`（只对 `offline` 集合计算 max），也不会让函数提前返回 `""`。正好 2 分钟还在宽限内，超过才失败。宽限内 B 或授权范围内其他机器恢复有效就绪 → `readyOnline=true` → 立即可承接或按原顺序等容量，不再受原离线计时影响。
- **AC-20 分支一（部分在线机失去就绪资格，仍有其他就绪机）**：其他就绪机使 `readyOnline=true` → 不失败；`autoAssignPlan` 又因就绪过滤只把任务分给就绪机（有容量则分配，无容量则等名额）。
- **AC-20 分支二（全部候选均在线且均未就绪，不存在离线机）**：`len(offline) == 0 && generalCount > 0` → 下一次调度检查立即返回失败原因，不为探测失败提供 2 分钟等待。
- **AC-23/冻结保留**：以上分支只返回原因字符串或空串，不改 `run.WorkflowSnapshot`、`SandboxProfileID`、`SandboxSnapshot`、个人偏好或仓库首选。

**(c) 固定机器出队复查（`internal/repo/run_auto_admission.go`）**

目标：固定机器满载入队后，若轮到出队时原机离线或失去 Microsandbox 就绪资格，拦截并标记失败、不换机、不追加宽限、不永久占名额；Docker/Native 固定队列行为完全不变。

1. `AutoAssignEvaluator` 增加字段：
   ```go
   // CheckFixedRunReady 检查固定队列运行（非 project-auto 弹性队列）目标机当前是否可出队。
   // 返回 "" 表示允许；非空为失败原因。nil 时不启用。
   CheckFixedRunReady func(run domain.Run) string
   ```
   `engine.autoAssignEvaluator()` 返回结构体里设置 `CheckFixedRunReady: e.checkFixedRunSandboxReady`。`e.checkFixedRunSandboxReady(run)` 实现：
   - 仅当 `run.WorkflowSnapshot.SandboxSnapshot != nil && run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver == domain.SandboxDriverMicrosandbox` 且为固定目标（`run.ExecutionContext.ExecutionPool != domain.ExecutionPoolProjectAuto`，`run.ExecutionContext.ParentRunID == ""`，`!isPoolRun(run)`——即非 `ExecutionModeCloud` 非固定池的绑定机器）时才继续；其他情况返回 `""`。这样 Docker/Native 以及池范围可重选的运行绝不误杀。
   - 对 `run.ExecutionContext.ExecutionRunnerID` 调 `e.checkMicrosandboxRunnerAdmission(runnerID)`（实时读 `repo.Runner` 跑统一准入，同时覆盖离线 `Status != online` 与失去 MSB 就绪资格），不通过返回 `verdict.reason`；通过返回 `""`。
2. 在 `PromoteQueuedRunsWithAuto` 中：
   - 事务外为每个非 `project-auto` 前缀的目标桶键 `key`（`keys` 遍历处，`r.planAutoRuns` 旁边或之前）预计算 `fixedFail := map[string]string{}`（每个桶独立小 map 传给 `promoteBucket`）：用 `r.visitQueuedAutoRuns([]string{key}, ...)` 只读遍历该桶 `status='queued'` 行（注意 `key == PlatformAdmissionBucketKey` 时 `visitQueuedAutoRuns` 按 `quota_bucket IN ?` 查，`platform` 桶固定行 `quota_bucket` 就是 `"platform"`，匹配正确），对满足固定行条件（`row.QuotaBucket != nil && *row.QuotaBucket == key`，或统一 bucket 规范化非 `project-auto:` 前缀）的行调 `eval.CheckFixedRunReady(runFromRow(row))`，非空则 `fixedFail[row.ID] = reason`。
   - 修改未导出方法签名（仅 `run_auto_admission.go` 内部及本包测试调用）：
     `promoteBucket(key string, plans queuedAutoPlans, fixedFail map[string]string) (promoted []string, failedFixed []string, err error)`。
   - 在 `promoteBucket` 事务内循环 `for _, row := range queued`（L298 起）中的插入点：
     ```go
     for _, row := range queued {
         if limit > 0 && occupied >= limit {
             break
         }
         // fixedFail 在事务外只针对固定桶固定行计算，命中即表示轮到出队但复查未通过。
         if reason, bad := fixedFail[row.ID]; bad {
             // row 来自事务内查询，status 仍为 queued；再以 CAS 守卫并发取消/晋升。
             res := tx.Model(&runRow{}).Where("id = ? AND status = ? AND revision = ?", row.ID, "queued", row.Revision).
                 Updates(map[string]any{
                     "status": "failed", "admission_state": "unstarted",
                     "revision": gorm.Expr("revision + 1"), "updated_at": now,
                 })
             if res.Error != nil { return res.Error }
             if res.RowsAffected == 1 {
                 if err := appendAdmissionRunEvent(tx, row.ID, domain.RunEventFailed, reason, now); err != nil {
                     return err
                 }
                 failedFixed = append(failedFixed, row.ID)
                 continue // 不 occupied++，不调用 promoteQueuedRun，继续扫描后续可晋升行
             }
             // CAS 冲突（并发被取消/修改）：不晋升本行，也不占名额，继续看下一行。
             continue
         }
         claimed, err := r.promoteQueuedRun(tx, row, key, runner, plans.byID[row.ID])
         ...
     ```
     注：`now` 在 `promoteBucket` 事务回调开头取 `time.Now().UTC()`；外层 `promoteBucket` 在事务前声明 `var failedFixed []string`，事务成功返回后统一 `return promoted, failedFixed, err`（事务内 `return ...` 的错误路径同步改为三元返回 `nil, nil, err`）。预计算 `fixedFail` 时严格跳过 `quota_bucket` 以 `project-auto:` 开头的弹性行，因此弹性行永远不会被误放入 `fixedFail`；历史 `quota_bucket` 为 NULL 的行预计算时规范化桶键匹配后才纳入。
   - `PromoteQueuedRunsWithAuto` 在 `promoteBucket` 成功提交后，遍历 `failedFixed` 调用 `eval.OnAutoRunFailed(id)`（现有非 nil 即调，engine 注入的是 `e.publish`），与 `failUnreachableAutoRuns` 的失败通知完全一致。
   - 为什么严格满足 AC-21 与 NFR-003：
     - “轮到出队检查”：只有 `occupied < limit`（循环在满员时先 `break`）才轮到当前行，没轮到不提前判死；轮到但原机不可用 → 标 `failed/unstarted`。
     - 不换机、不加宽限：固定行不修改 `quota_bucket`/`execution_context`，直接失败，无 `poolBindWait` 或 2 分钟离线宽限。
     - 按原机制处理名额、不永久占用：失败行 `status='failed'` 且 `admission_state='unstarted'`，`loadSnapshots` 只统计非 `unstarted` 的非 queued 运行，因此不占并发名额；不 `occupied++` 让紧随其后的其他合格排队任务在同一事务/下一轮继续使用释放出的名额。`AppendRunEvent` 写原因，`e.publish` 实时推送运行详情。
     - 并发取消安全：与 `CancelQueuedRun` 并发时二者都以行状态/`revision` 守卫，若取消先提交则 `RowsAffected=0` 或 `row` 不再出现在后续 promotion 查询中，取消记录不被覆盖，也绝不会启动（与 AC-22 协同成立）。

**(d) 取消（AC-22）**

不改 `Engine.Cancel`、`CancelQueuedRun` 或 `promoteQueuedRun`。新增测试覆盖：构造 Microsandbox 排队运行（固定桶 `runner:A` 和 `project-auto:P` 弹性桶各一组）→ 调 `Engine.Cancel(id)`（或直接 HTTP `POST /api/runs/:id/cancel`）→ 断言 `status=cancelled`、取消事件/记录保留、`admission_state=unstarted`；随后释放桶内其他任务名额并反复调用 `PromoteQueuedRunsWithAuto` → 断言该任务始终未变 `running`、未绑定机器、`OccupiedRuns` 不包含它。

**(e) 已启动 LOOP 的重启/恢复复查（AC-17，Q11）**

- **运行中不查**：本设计不修改 `executeSOPNode`、节点派发循环、`bindPoolRunner` 的 `WorkflowRunnerPinned`/`ExecutionPinned` 提前返回分支和 `startWorkflowDefinitionSeeded` 的 `ParentRunID != ""` 子嵌套路径；没有任何后台任务扫描运行中实例并因 Microsandbox 报告变差而取消/失败它。
- **显式重试前复查**：在 `Engine.RetryContext`（`internal/engine/run_ops.go`）L622 原 `if err := e.validateExecutionReconnect(r, nodeID); err != nil { return err }` **之后**、L625 `ShouldDeferRestoreUntilAdmitted` 与快照恢复/状态重置之前插入 `e.checkMicrosandboxRetryAdmission(r)`：
  - `r.WorkflowSnapshot.SandboxSnapshot == nil` 或 `Driver != microsandbox` → 返回 `nil`（Docker/Native 不动）。
  - 目标判定（沿用冻结 `ExecutionContext` 与 `SandboxSnapshot`，不调模型重新选型）：
    - 非池固定目标（`!isPoolRun(r)` 且 `defaultExecutionRunner(r) != ""`）：`validateExecutionReconnect` 已保证机器存在且在线，再跑 `checkMicrosandboxRunnerAdmission(runnerID)`；不通过返回错误，`RetryContext` 直接 return，原运行状态、Attempt、工作区和未提交修改保持不变。
    - `ExecutionPool == domain.ExecutionPoolProjectAuto`：`validateAutoAssignBinding`（已由 `validateExecutionReconnect` 调用）已确认原绑定 runner 在线；对该 `ExecutionRunnerID` 再跑 MSB 准入，失败返回错误。
    - 池目标（`isPoolRun(r)`）：检查原池标签与项目服务范围内是否存在当前 MSB 就绪池节点（复用第 4 节的池就绪候选函数）；为 0 返回错误；非 0 允许重试，后续实际绑定由改造后的 `bindPoolRunner` `compatible` 保证落在就绪池节点。
  - 若工作区已被回收（`!r.WorkspaceCleanedAt.IsZero()`），随后的 `restoreCheckpointBeforeExecution`/`ensureConversationWorkspace` 恢复分支也有第 2(b) 节兜底准入，形成完整双保险。

### 非功能需求设计

| 需求 ID | 质量目标 | 设计响应 | 验证方式 |
| --- | --- | --- | --- |
| NFR-001 | 性能：零新增同步探测/模型调用/采集/轮询；预检不调模型；保留调度与离线宽限节奏 | 准入实现为纯内存函数，输入来自已有 repo 读（复用 `Runners`/`RunnersForUser` 批量 attach 结果；固定目标单查 `Runner`）；预检沿用 `preflight=true` 与现有只读 `LoadSnapshots`；队列复查挂载既有 2s claim loop 与 `PromoteQueuedRunsAsync` 和 `AutoAssignEvaluator` 回调；固定出队预计算在事务外做避免长事务与死锁 | 预检测试注入计数器 `SelectSOPSandbox` 断言调用次数为 0；`submitAutoAssignRun` 提交次数不变；用 fake/spy 或检查无新 ticker（代码审查 + 测试无外部命令执行） |
| NFR-002 | 安全与隐私：服务端独立准入；不扩大分配范围；不泄露无权机器诊断、凭据或环境变量 | 所有启动、派发、出队、池绑定、对话绑定写库前均由服务端 engine/repo 独立判断；授权与候选范围仍由 `CanUseRunner`/`RunnersForUser`/`poolRunnerCapable`/`pool.serves` 和事务内 `canAssignProjectRun` 决定；Microsandbox 文案只用 FR-004 固定模板（无客户端自由 message）；详细单机诊断经 `CanUseConversationRunner`/`CanUseRunner` 门控，池原因不点名节点 | 直接跳过预检 POST `/api/runs` 被拒测试；D 无权机器不被选且不出现在报错机器列表；Viewer/非成员拿不到其他项目机器的详细报告诊断；断言错误文本不含凭据/env key 值 |
| NFR-003 | 可靠性与一致性：预检不锁结果；运行中不被就绪变化中断；失败/取消/并发竞争不重复启动、不丢修改、不永久占名额 | 对话写绑定前校验 + 原 rollback/快照机制；重试在状态变更前校验；晋升沿用桶锁、行锁与 `revision` CAS；固定失败行同事务写 `failed/unstarted` 且不增 `occupied`；取消与晋升双向 CAS 互斥；运行中实例路径零新增检查 | 并发取消 vs 晋升压力测试（含 MySQL `make test-mysql` 门控测试）；恢复失败快照与 `WorkspaceCleanedAt` 不变测试；诊断转差后运行中 run 继续执行不中断测试 |
| NFR-004 | 可维护性：统一轻量接口、三驱动分实现；调度与排队归原流程；原交互零新增状态/UI | `sandboxDriverAdmission` 单方法接口 + 3 个小型 struct 实现；Docker/Native 实现只替换原调用点等价谓词；`SOPRunPreflight`/`Run`/事件/路由/页面零结构改动 | Docker/Native 全量既有单测无改动通过（AC-05）；检查 diff 无 `web/` 业务文件改动、无新路由/新表/新 `RunEvent` 常量 |
| NFR-005 | 兼容与最小改动：保留 FR-005 断言与选型、直接复用 `MicrosandboxEffectiveReady`、按时机检查、不新增队列/计时器/轮询 | `selectSOPSandbox` 仅抽取闭包构造；`prepareAutoAssign` 仅抽取通用候选收集且保持返回签名；`candidateSupportsSandbox` 对 MSB 保持 `true`；就绪过滤全部在沙箱选定后；对话只在需启动/恢复时检查；离线宽限复用 `autoAssignOfflineGrace` 和 `runnerOfflineSince` | `go test ./internal/engine -run 'TestSOPSandbox|TestSelectSOPSandbox|Test.*AutoSelect'` 及 `internal/httpapi/assistant_microsandbox_auto_select_test.go` 全部原断言通过；优先扩展既有测试文件而非新建平行测试体系 |

## 需求追踪与实施约束

### 需求追踪与验证

验收统一区分四层结果并在测试名称/注释与验收报告中分开记录：
1. **选型（FR-005）**：`SandboxSnapshot.Profile.Driver/ID`、选择依据 `RunEventSandboxSelected`、候选与模型调用次数；
2. **准入（FR-006）**：预检 `Blocker`/`Warnings`、启动/打开同步返回的错误或放行、`bindPoolRunner` 绑定目标；
3. **获得名额与调度（既有）**：run `Status`/`AdmissionState`/`ExecutionContext.ExecutionRunnerID`/`QuotaBucket`、队列晋升或失败收尾、名额占用计数；
4. **真实虚拟机启动（FR-007/FR-008）**：本期不验收，不将运行时 `unsupported driver` 错误作为上述任一层证据。

| 需求 ID / 验收标准 | 设计位置（章节与代码位置） | 验证方式（优先扩展既有测试文件） | 状态 |
| --- | --- | --- | --- |
| FR-006-01 统一驱动就绪判断、诊断与接口 | 实现方案第 1 节：`sandbox_driver_admission.go`（`sandboxDriverAdmission` 三实现 + `MicrosandboxEffectiveReady`） | `internal/engine/sandbox_driver_admission_test.go`（或并入 `runner_auto_assign_test.go` 新用例）表驱动测试 + 全部场景测试 | 已覆盖（设计） |
| AC-01 Linux 与 Apple Silicon 就绪放行 | 第 1 节 `microsandboxDriverAdmission`：Linux amd64/x86_64/arm64/aarch64 与 darwin arm64/aarch64、`RunnerVersion >= 0.14.0`、当前周期 Doctor+Docker 双通过 | 表驱动单测：各支持 OS/Arch 与版本边界 0.14.0，经 `PutRunner` + `ApplyRunnerMicrosandboxReport`（当前 `OnlineSeq`）真实持久化报告后断言 `allowed=true`；另在启动准入上验证仍受权限/容量约束 | 已覆盖（设计） |
| AC-02 架构不支持 / 版本过低 / 版本无法识别 | 第 1 节 `ClassifyMicrosandboxSupport` 顺序分支 | 子测试：Intel Mac / Rosetta x86_64 Darwin / Windows → 平台架构原因；0.13.9 → 版本过低且含 0.14.0 指引；空版本或 `"abc"` → “无法识别 Runner 版本”且断言文案不含 `msb doctor`/`Docker` 失败字样 | 已覆盖（设计） |
| AC-03 报告缺失 / 未完成 / 断线前旧记录，不拿池汇总替代 | 第 1 节 `CheckedAt == nil` 与 `st.OnlineSeq != r.OnlineSeq` 分支 | 构造四种状态：无 `runner_microsandbox` 行、只有版本无三元组（或部分字段）、旧 `online_seq` 报告（重连 `online_seq+1` 后未重报）、同池另一台就绪且池视图 `ReadyCount=1`；断言目标单机全部判未就绪且提示“尚无/无当前上线周期有效检查结果”，同池就绪节点不被排除 | 已覆盖（设计） |
| AC-04 Doctor/Docker 单失败或双失败与权限门控 | 第 1 节 `BuildMicrosandboxMessage` + 调用处 `CanUseConversationRunner`/`CanUseRunner` 门控 | 子测试 doctor=false/docker=true、反之、双 false → 分别含 `msb doctor`、Docker 服务与当前用户访问权限（双失败两者皆有）；HTTP 预检以 Viewer/非共享成员调用验证不泄露单机详情与凭据/env | 已覆盖（设计） |
| AC-05 Docker/Native 原检查与 Microsandbox 失败不影响其他驱动 | 第 1 节 `docker`/`native` 实现 + `candidateSupportsSandbox` 非 MSB 分支等价委托 + 预检原检查行不动 | 全量回归 `internal/engine` 与 `internal/httpapi` 既有 Docker/Native/预检/工作区测试；新增混合用例：池内/项目内 Microsandbox 报告失败，Docker 候选和 Native 候选的 `supported`/`candidateSupportsSandbox`/预检结果与仅 Docker/Native 时一致 | 已覆盖（设计） |
| FR-006-02 对话工作区启动与复用 | 实现方案第 2 节：`bindConversationWorkspace` 两个前置插入点 + `conversation_workspace.go` 恢复分支兜底 | `internal/httpapi/assistant_microsandbox_test.go` 或新增 `assistant_microsandbox_admission_test.go`（扩展 `assistant_microsandbox_auto_select_test.go` 夹具）+ `internal/engine/conversation_workspace_test.go` | 已覆盖（设计） |
| AC-06 打开/切入新环境绑定机离线或未就绪同步拒绝（有 B 也不换机/不排队/不在旧环境执行），保留原状态、普通问答可用 | 第 2(a) 新建分支 L509 前预检 + 已存在目标 L532 前预检 | 对话绑定 A 并已有旧工作区（含未提交标记文件/绑定 ID 记录），A 设为离线或未就绪，项目内 B 设为 MSB 就绪：调 `workbench_workspace_open` 断言工具结果 `isError=true`、含原因；`conv.WorkspaceRunID` 与 `s.workspaceRunID` 不变、旧工作区文件与状态不变、未新建 run（新建分支计数前后相等）或不存在运行态目标工作区、不在 A 旧环境执行本次命令；随后普通文本回复可正常生成 | 已覆盖（设计） |
| AC-07 就绪但 LOOP 名额满，三类对话不受限不占额度 | 第 2(a) 准入函数不含任何 `LoadSnapshots`/`RunLimit` 判断；对话 `Kind=workspace` 原豁免 | 项目对话、个人对话、`POST /api/assistant/tasks/:id/run` 触发的定时任务会话（直接调用其会话内 `workbench_workspace_open` 或跑任务 turn）在绑定机 `RunLimit=1` 且 LOOP `OccupiedRuns` 已满时请求打开/切入：成功且 `OccupiedRuns`/`QuotaBucket` 占用数前后不变、对话工作区未进入 `queued` | 已覆盖（设计） |
| AC-08 运行中直接复用时后续探测转差不打断、保留冻结配置、不逐消息重查 | 第 2(a) `conversationWorkspaceReusableLive` 跳过 + `ensureConversationWorkspace` 仅 L314 后检查（未清理早退在前） | 先以就绪创建并打开环境；运行后将 MSB 报告改为 Doctor 失败；继续多轮对话/命令与重复 `workbench_workspace_open` 复用：成功复用同一 `runId`、冻结 `SandboxSnapshot` 深比较不变、会话未取消/未失败；将报告改为更差状态并校验准入接口调用计数为 0（可在 Engine 测试包装或统计 `runner_microsandbox` 查询/行为断言） | 已覆盖（设计） |
| AC-09 停止/已回收重启或快照恢复（含接入原 LOOP 工作区）按原机与冻结配置复查；失败保留快照与绑定，恢复后可再试 | 第 2(a) 需启动分支 + `ensureConversationWorkspace` L314 前与 `restoreCheckpointBeforeExecution` 无快照分支兜底 | 构造已回收（`WorkspaceCleanedAt` 非零且有已保存 checkpoint）工作区与已停止 LOOP 工作区：未就绪时调 `workbench_workspace_open` 或直接 HTTP 恢复接口 → 失败且 checkpoint 归档、`WorkspaceCleanedAt`、绑定不变；将原机设为当前周期就绪后再次请求 → 恢复/打开成功且驱动与冻结资产 ID 不变 | 已覆盖（设计） |
| FR-006-03 LOOP 预检 | 实现方案第 3 节：`PreflightSOPDefinition` 尾部只读分类与 MSB 预检评估 | `internal/engine/run_preflight_test.go` + `internal/httpapi/run_preflight_test.go` / `dispatch_repository_test.go` 扩展 | 已覆盖（设计） |
| AC-10 已确定 MSB（显式绑定/唯一首选/唯一候选）无就绪阻塞禁用；恢复后直接重检通过；不调模型不占位 | 第 3(c)(d)：`determined=true` 且 `readyCount==0` → `return out, errors.New(...)` → handler 写 `Blocker` | HTTP 层分别测三种确定来源：返回 200 且 `Blocker != ""`、`Sandbox` 仍指向 MSB 资产；`SelectSOPSandbox` 计数 0、`Runs()` 数不变、`LoadSnapshots` 不变；随后将原目标恢复为当前周期 `ready`，不改请求参数重发预检 → `Blocker == ""` | 已覆盖（设计） |
| AC-11 多合法候选含 MSB 待 Agent 决定，无就绪仅警告不阻塞、不移除/降优先级 | 第 3(c) `len(choices)>1` → `determined=false`；第 3(d) 仅追加 `Warnings` | 准备 ≥2 个合法候选含 MSB（确保排序首项若是 MSB 时也不误判为确定）：预检返回 200、`Blocker == ""`、`Warnings` 含潜在风险文案、`SelectSOPSandbox` 调用 0；非预检选型 `selectSOPSandbox` 候选顺序与模型候选列表与未做准入前完全一致 | 已覆盖（设计） |
| AC-12 已确定 MSB 有就绪但需等容量：警告可能排队，允许提交，预检不入队 | 第 3(d) `rankAutoAssignCandidates(readyCandidates,...)` 为空或固定桶 `occupied>=limit||queued>0` 判断 → 追加 `Warnings` | 占满个人机 `RunLimit` 或 `platform` 桶制造满载（另设 `QueuedRuns>0` 场景）：预检 `Blocker == ""` 且 `Warnings` 含“排队”提示；预检前后 `status='queued'` 行数、`runs` 总数、`LoadSnapshots` 完全一致 | 已覆盖（设计） |
| AC-13 预检后失去就绪或直接启动绕过预检，服务端按最终选型与当前状态重判 | 第 4(a) `startWorkflowDefinitionSeeded` 实时准入 + `autoAssign` 就绪候选过滤 | ① 先预检 `Blocker==""`，再把目标改为未就绪，调 `/api/runs` 或 `/api/issues/:id/dispatch` → 非 201 拒绝且无 run 落库；② 不做预检直接 POST 启动/派发，固定机未就绪、项目自动全未就绪、池无就绪均返回错误且不改沙箱 | 已覆盖（设计） |
| FR-006-04 固定机器与自动分配 | 实现方案第 4 节：`run_start.go` 首启动块 + `cloud_pool.go` 池绑定过滤 | `internal/engine/runner_auto_assign_test.go`、`cloud_pool_test.go`、`internal/engine/runner_sandbox_test.go` 扩展 | 已覆盖（设计） |
| AC-14 固定 A 未就绪即 B 就绪也拒绝首次启动不换机不排队；A 就绪只用 A | 第 4(a) 分支 3 固定机仅查 `ExecutionRunnerID`（A） | 手动指定 A、步骤/角色绑定 A（`IssueRunnerID`/`WorkflowRunnerPinned`）、`WorkspaceRunID` 复用工作区约束 A 三组参数：A 离线/未就绪且 B 就绪 → 报错且 `s.Runs()` 不新增；A 就绪（无满载时）启动成功且 `ExecutionContext.ExecutionRunnerID == A.ID`；A 满载时仍只排队到 A 对应桶 | 已覆盖（设计） |
| AC-15 项目自动 A 空闲未就绪、B 就绪有名额、C 就绪满载、D 就绪无权 → 仅 B 立即承接 | 第 4(a) 分支 1 先过滤 MSB 就绪再交原 `submitAutoAssignRun`；授权由原候选与 `canAssignProjectRun` 保证 | 四机 fixture：A 就绪失败、B 就绪未满、C 就绪但 `RunLimit` 占满、D 就绪但未共享给当前项目/用户；启动后断言 run 已 `running`/绑定且 `ExecutionRunnerID == B.ID`，A/C/D 无绑定事件，负载与上限不被突破；再放多台就绪空闲机验证负载排序仍沿用 `rankAutoAssignCandidates` | 已覆盖（设计） |
| AC-16 平台池逐节点检查、只用原范围就绪节点、保留池额度与项目范围；单节点未就绪不排除同池他节点 | 第 4(a) 分支 2 初始池目标 + 第 4(b) `bindPoolRunner` `compatible` | 池标签覆盖项目 P1：池节点池 A 未就绪、B 就绪、C 不在池标签、D 属其他项目标签（或不在 `pool.Projects` 内）；验证 P1 分配与实际 `bindPoolRunner` 绑定只落 B，池外标签机器不被选，`platform` 池额度计算不变；池内部分节点未就绪但 B 就绪时正常分配；全池无有效就绪时预检 Blocker 且首次启动拒绝 | 已覆盖（设计） |
| AC-17 已启动 LOOP 复用运行中环境不逐节点重查、不因诊断变化中断；重启/恢复复查 | 第 4(a) `ParentRunID` 跳过 + 第 4(b) `bindPoolRunner` 既有绑定保留 + 第 5(e) `RetryContext` 复查 | 已启动 MSB LOOP 运行到中途把绑定机 MSB 报告改为未就绪：推进后续节点执行与（非重启类）复用不被 FR-006 拦截、run 不被主动置失败；随后显式调 `Retry`/`RetryContext` 或工作区恢复：原机未就绪返回错误且 run 状态/snapshot/节点状态不变；恢复原机 MSB 就绪后重试成功；离线重连与归属错误仍走原规则 | 已覆盖（设计） |
| FR-006-05 容量排队、出队与异常 | 实现方案第 5(a)-(d)：`autoAssignPlan`、`checkAutoRunReachable`、`promoteBucket` 固定复查、`CancelQueuedRun` | `internal/engine/runner_auto_assign_test.go`、`internal/repo/run_admission_test.go`（及 `run_admission_mysql_test.go` 门控并发测试）、`internal/httpapi` 取消接口测试 | 已覆盖（设计） |
| AC-18 首次提交全就绪满载入队显示排队与原因；按原顺序出队复查；未就绪机释放名额不触发错误分配 | 第 4(a) `candidates=ready` → `submitAutoAssignRun` 入弹性队；固定 `PutRun` 原入队；第 5(a)(c) 出队复查 | 提交前所有 MSB 就绪目标占满：断言 run `status=queued` 且有 `run.queued` 事件原因，驱动仍为 MSB、`SelectSOPSandbox` 次数不为准入额外增加；随后制造一台未就绪机释放桶位、让其他就绪机也释放名额：验证只有出队时复查通过的原目标承接，未就绪机不承接；两任务 FIFO 顺序保持 | 已覆盖（设计） |
| AC-19 项目自动已因容量入队后最后就绪机 A 离线：全离线宽限与 A 重连新周期检查；B 在线未就绪不阻止/重置/延长；正好 2 分钟在内、超过失败 | 第 5(b) MSB `checkAutoRunReachable` 分支（`readyOnline` / `offline` 集合 / `max(QueueEnteredAt, offlineSince)` / `<= autoAssignOfflineGrace`） | 直接以受控 `now` 单测 `checkAutoRunReachable`：① A 离线 `t0`、run 入队 `t0-10m` → `now=t0+2m` 返回 `""`，`t0+2m+1ms` 返回失败原因；② A 离线 + B 在线未就绪 → 推进 B 心跳/改 `LastSeenAt`，边界判定完全不变；③ 宽限内 A 重连仅 `online_seq+1` 无新报告 → 仍未就绪计时继续，B 变为本周期就绪 → 返回 `""`；④ 集成跑 `PromoteQueuedRunsWithAuto`（用 SQL 将 A 的 `updated_at` 调到 >2min 前或调 `checkAutoRunReachable` 配合 `failUnreachableAutoRuns`）→ run 标 `failed`、事件含原因、`SandboxSnapshot` 驱动仍为 `microsandbox`；B 恢复但满载时留在队列不失败 | 已覆盖（设计） |
| AC-20 在线机失去资格仍有就绪机则分配或等名额；全部候选在线均未就绪直接失败不加等待 | 第 5(b) `len(offline)==0 && !readyOnline` 立即返回失败 + 第 5(a) `autoAssignPlan` 过滤 | ① 两台候选：A 在线变为未就绪、B 在线就绪（再分 B 空闲/B 满载两种）→ A 不被分配，B 承接或排队等待且不触发失败；② 全部候选在线且均未就绪（含部分 Doctor 失败/部分版本过低混合）且刚入队不足 2 秒 → 立即调用 `PromoteQueuedRunsWithAuto` 后即为 `failed` 而非 `queued` 满 2 分钟 | 已覆盖（设计） |
| AC-21 固定机满载入队后离线/失去资格，出队复查原机仍不可用则失败不换机不加宽限不占名额 | 第 5(c) `CheckFixedRunReady` 预计算 + `promoteBucket` 在 `occupied<limit` 循环位 CAS 置 `failed/unstarted` 并继续 | 固定机 A `RunLimit=1`：占用者占满 → Microsandbox run R 排队；A 离线或 MSB 改未就绪；释放占用者触发 `promoteQueuedRuns`：R 立即变为 `status=failed, admission_state=unstarted` 并带失败事件，不换到就绪 B、未经过 2 分钟；随后 `LoadSnapshots` 中 A 桶 `OccupiedRuns` 不增加，同桶后续健康任务能正常晋升占满名额。另测未轮到时（桶仍满）R 保持 `queued` 不误杀 | 已覆盖（设计） |
| AC-22 `/api/runs/:id/cancel` 取消排队成功保留记录，释放名额后不启动不占名额 | 第 5(d) 复用 `Engine.Cancel`/`CancelQueuedRun` | 固定桶与 `project-auto` 桶各造 Microsandbox 排队任务：POST cancel → 200、run `cancelled` 且取消记录可查；释放全部占用名额并多次 `promoteQueuedRuns`/`PromoteQueuedRunsAsync` → 仍为 `cancelled`，无 `run.started` 事件，`OccupiedRuns` 不含它；另做 cancel 与 promote 并发循环测试（SQLite 单测 + MySQL 门控测试） | 已覆盖（设计） |
| 与 FR-005 联合验收（FR-005 联合边界） | 全链路保留 `SandboxSnapshot`、资产 ID 与 `Driver`；不改偏好/仓库/绑定 | 下述 AC-23、AC-24 专项集成测试 + FR-005 纯选型测试原样回归 | 已覆盖（设计） |
| AC-23 选定 MSB 首次启动无就绪目标，即使 Docker 可用也拒绝且不降级、不改配置与工作区 | 第 2、4(a) 准入失败直接返回 error，任何分支无 Docker/Native fallback | 三种来源（显式指定/有效仓库首选/Agent 模型返回 MSB）分别在不就绪目标 + Docker 可用条件下走 `/api/runs`、`dispatch`、对话 `workbench_workspace_open`：全部拒绝且无新运行、无新对话环境绑定；断言所选资产 ID/`driver=microsandbox` 的目录配置、个人 `AssistantPreferences`、仓库 `PreferredSandboxID` 与已有工作区快照逐字段未变 | 已覆盖（设计） |
| AC-24 选型时未就绪、准入时已获当前上线周期有效就绪结果且其他满足 → 按原选型继续 | `MicrosandboxEffectiveReady` 只读实时状态；第 2、4(a) 使用准入时刻最新读取结果 | 模型选择/预检阶段目标为 `unready`（选型仍返回 MSB），在真正调用启动/打开准入前更新为当前周期 `ready`（同 `OnlineSeq` 新 `CheckedAt`）→ 启动/打开按原 MSB 资产继续，保留原资产 ID 与驱动；固定机 A 不用 B；自动分配只用授权范围内已就绪机器 | 已覆盖（设计） |
| NFR-001～NFR-005 | 实现方案“非功能需求设计”表与 D3/D6/D7/D8/D10 | 见该表“验证方式”列及全部 Docker/Native/FR-005 回归测试 | 已覆盖（设计） |
| 交付边界（FR-007/FR-008 与真机联调） | Context 第 5 节与下方实施约束 | 验收报告按 AC 逐条附“选型/准入/名额”证据；缺真机或下游未合入项单列“待验证”，严禁引用运行时驱动不支持错误 | 已覆盖（设计） |

### 实施约束

以下约束直接影响后续 `plan.md` 的任务拆分与执行顺序；实施节点必须严格遵守。

#### 1. 生产代码改动清单与依赖顺序（建议 plan 拆分的先后顺序）

只改下列 **8 个生产 Go 文件**（其中 1 个新增），零 SQL、零前端、零 HTTP 路由/字段结构改动：

| 顺序 | 代码位置（均在 `./LoopForge` 内） | 改动内容与前置依赖 | 单步验证 |
| --- | --- | --- | --- |
| Step 1 | 新增 `internal/engine/sandbox_driver_admission.go` | 实现 `sandboxAdmissionTarget`、`driverAdmissionVerdict`、`sandboxDriverAdmission` 接口与 docker/native/microsandbox 三实现、工厂及 `checkMicrosandboxRunnerAdmission`/`CheckMicrosandboxRunnerStart`/`canViewRunnerDiagnostics` 辅助；无外部改动依赖 | `go test ./internal/engine -run TestMicrosandboxDriverAdmission`（新写表驱动单测先过） |
| Step 2 | `internal/engine/sop_sandbox.go` + `internal/engine/runner_auto_assign.go`（仅提取无行为变化的纯 helper） | 提取 `sopSandboxSupportFilter`、`generalAutoAssignCandidates` 供预检与选型复用；`candidateSupportsSandbox` 的 Microsandbox 分支保持 `true` 仅更新注释；先单独跑全量 FR-005 选型测试确认纯整理无行为变化 | `go test ./internal/engine -run 'Microsandbox|Sandbox|AutoAssign' -count=1` 原有断言全过 |
| Step 3 | `internal/engine/run_preflight.go` | 在原有全部硬错误检查后加入 MSB 预检确定性分类与 Blocker/Warnings 逻辑（确定性分类依赖 Step 2 提取的 SSOT） | 新增预检测试 AC-10/11/12 通过；`go test ./internal/httpapi -run Preflight` |
| Step 4 | `internal/engine/run_start.go`、`internal/engine/cloud_pool.go` | 在首启动 L266 后接入固定/自动/池准入与候选过滤（AC-13/14/15/16/23/24）；`bindPoolRunner` 对 MSB 的 `compatible` 与实际绑定约束 | 新增启动与池绑定测试通过；同步按第 3 节说明迁移 FR-005 跨层旧断言 |
| Step 5 | `internal/repo/run_auto_admission.go` + `internal/engine/runner_auto_assign.go`（`autoAssignPlan`、`checkAutoRunReachable`、`autoAssignEvaluator`） | `AutoAssignEvaluator` 增加 `CheckFixedRunReady`，`promoteBucket` 支持固定行出队失败 CAS 落库与 `failedFixed` 广播；引擎侧 MSB 计划过滤与可达性/宽限分支 | `go test ./internal/repo -run 'Admission|Auto' -count=1` 与 engine 队列测试全过（含 AC-19/20/21/22） |
| Step 6 | `internal/httpapi/assistant_workspace_open.go` + `internal/engine/conversation_workspace.go` + `internal/engine/run_ops.go` | 对话写绑定前/新建 run 前准入（`httpapi` 调 Step 1 导出的引擎方法）与引擎恢复分支、`RetryContext` 兜底准入（依赖 Step 1） | `go test ./internal/engine -run 'ConversationWorkspace|Retry' -count=1` 与 `go test ./internal/httpapi -run 'WorkspaceOpen|Microsandbox'` |
| Step 7 | 全量回归与验收证据整理 | 跑仓库标准测试命令；逐条汇总 AC-01～AC-24 证据表，列出 skipped 或环境受阻项及真机/FR-007/FR-008 待验证边界 | `make test`（或等效 `go test`）全绿，无跳过项冒充通过 |

依赖关系：Step 1 是其余所有步骤的基础；Step 2 是纯提取必须先独立验证；Step 3/4 可并行；Step 5 涉及 repo 事务与 engine 回调需同一任务完成；Step 6 依赖 Step 1（与 Step 3/4 文件互不冲突）；最后统一 Step 7。

#### 2. 必须遵守的仓库工程规则（`LoopForge/AGENTS.md`）

- `Store`（`internal/repo/repo.go`）不得新增领域方法；所有新增 helper 都是 `engine` 包私有函数/`Engine` 方法或 `httpapi` 网关既有结构体上的私有方法。导出的 `Engine.CheckMicrosandboxRunnerStart` 是引擎能力方法，不是 repo `Store` 方法，符合规则。
- repo 层改动只在 `internal/repo/run_auto_admission.go`（归属 `RunsRepo` 领域，文件只为 `RunsRepo`/`AutoAssignEvaluator` 定义方法与类型，不跨领域 receiver）；不在事务内调用 `e.repo.Runner` 或任何另开 DB 连接的查询（锁顺序与 SQLite 单连接安全，见 D8）。`RunnersRepo` 现有方法只读复用，不新增跨领域依赖字段到 `deps`。
- HTTP handler struct 归属不变：不给 `Server` 加方法，不在 `runs.go` 里写 `issuesHandlers` 方法；两个 preflight handler 函数体无需改动（复用 `if err != nil { check.Blocker = err.Error() }`）。
- 禁止代码内迁移/seed/自愈 `ensureXxx`；测试数据只走 `repo.OpenTest` 与测试 helper。
- 新增错误文案如需双语可在 `run_preflight.go` 用 `lang := locale.FromContext(ctx)` 的 `lang.Text(zh, en)`；引擎固定机启动错误与 FR-004 中文指引保持与现有 `run_start.go` 风格一致（既有大量中文错误常量），测试断言用稳定中文子串（如“Microsandbox”“未就绪”“msb doctor”“Docker 服务”“2 分钟”等）。

#### 3. FR-005 既有测试断言边界迁移说明（不得静默删测试或弱化选型断言）

基线中 FR-005 交付时为验证“选型不看 Microsandbox 就绪”写过若干**跨层端到端断言**，直接断言了“未就绪机器上预检 `Blocker==""`”或“未就绪机器上 `StartWithRepositories`/`bindPoolRunner` 成功”。FR-006 的职责恰恰是在沙箱选定后对这些位置做准入拦截（SPEC 基线核对与代码注释已明确预留 FR-006），因此这些测试中的**跨层放行预期会被 FR-006 合法改变**；而纯选型函数（`selectSOPSandbox`、`selectSOPSandboxForTargets`、`prepareAutoAssign`、`candidateSupportsSandbox`）上的全部 FR-005 断言**保持原样、一行不改**（本设计中 `prepareAutoAssign` 返回的 `candidates` 仍是通用兼容候选，`candidateSupportsSandbox` 对 MSB 仍 true）。

实施时必须按下表逐项精确迁移，并在测试注释标明 `FR-006 AC-xx 更新跨层准入预期，FR-005 选型断言保留`，禁止用 `t.Skip` 跳过：

| 既有测试位置 | 当前断言 | FR-006 下迁移方式（保留全部选型核心断言） |
| --- | --- | --- |
| `internal/engine/sop_sandbox_microsandbox_test.go` 所有循环 `["ready","unready","missing","stale"]` 调 `selectSOPSandbox`/`selectSOPSandboxForTargets` 的用例（L127、L219、L345 等）与 `TestPrepareAutoAssign...`（L574-603，只调 `prepareAutoAssign` 与 `candidateSupportsSandbox`） | 未就绪不影响候选、首选、排序、模型与结果；`prepareAutoAssign` 保留通用候选机器 | **完全不改，必须原样通过**（这是“保留 FR-005 选型断言”的核心证据） |
| 同文件约 L401-439（固定机 unready 下 `PreflightSOPDefinition` 期望无 Blocker、`StartWithRepositoriesContext` 期望成功冻结快照） | `check.Blocker == ""`、启动成功且 `SandboxProfileID/Snapshot/Dockerfile/ExecutionRunnerID/RunEventSandboxSelected` 正确 | 拆为两段断言：① `unready` 时 `PreflightSOPRun` 返回 `check.Blocker != ""`（同时 `check.Sandbox != ""` 证明沙箱仍解析为 MSB）、模型调用 0、run 数不变；直接 `StartWithRepositoriesContext` 返回 error 且无新 run（新加 AC-10/13/14 断言）；② 将同一 runner 设为 `ready` 后再执行原 `StartWithRepositoriesContext` 的**全部**快照、`ExecutionRunnerID` 和 `RunEventSandboxSelected` 断言（一字不删） |
| 同文件约 L456-470（显式固定 MSB `unready` 下 preflight 无 Blocker 且 `Start` 成功） | `explicitPreflight.Blocker == ""`、启动 `SandboxProfileID == msb.ID`、`explicitCalls == 0` | 显式绑定未就绪按 AC-10/AC-14 应阻塞：`unready` 断言 `Blocker != ""` 且 `Sandbox` 为 MSB、`explicitCalls == 0`、启动报错；改为 `ready` 后执行原成功断言（含 `SandboxProfileID` 与 `explicitCalls == 0`） |
| 同文件末尾 `TestCloudPool...` 调 `bindPoolRunner`（约 L646-681，`pr` 设为 `unready` 却期望绑定到 `pr.ID` 且不按 native 能力空等） | 非 native 机器也能快速池绑定、冻结快照不变 | 该测试本意是验证“不拿 native 兼容过滤池机器”（`NativeSandboxAvailable:false`）。把 `setRunnerMSBReadiness(t, s, pr.ID, "unready")` 改为 `"ready"`：保留 `NativeSandboxAvailable:false` 与全部快速绑定/冻结快照断言；另新增 `pr` 未就绪且池内无其他就绪节点时不绑定到 `pr` 的 FR-006 测试 |
| `internal/httpapi/assistant_microsandbox_auto_select_test.go` L577-580（`preAuto` 首选 MSB 未就绪预检）与 L639-640（`issuePre` 首选 MSB 未就绪派发预检） | `Blocker == "" && preAuto.Sandbox == fx.msbB.Name && modelCalls 不变 && runs 不变` | 改为 `Blocker != ""`（FR-006 AC-10）**并保留** `preAuto.Sandbox == fx.msbB.Name`/`issuePre.Sandbox == fx.msbB.Name`（证明预检仍解析出首选 MSB，未被换成 Docker）、`modelCalls` 增量 0、`Runs()` 数不变全部断言 |
| 同文件约 L644-700+（`unready` 机器状态下 `POST /api/runs` 期望 201、`dispatch` 期望 201 及后续模型选型 MSB 成功断言） | 201 返回 run 且 `SandboxProfileID`、快照驱动、绑定 `ExecutionRunnerID`、模型调用次数符合 FR-005 预期 | 将验证这些 FR-005 端到端冻结结果的分支放在目标机 `ready` 状态下执行（测试内局部调整 `setConversationRunnerMSBState(..., "ready")`，原有的模型/首选/显式不调用模型及冻结快照全部断言一字不删）；未就绪拒绝与 AC-23 不降级由新增 FR-006 测试覆盖。实施后用 `grep -n 'StatusCreated\|Blocker' internal/httpapi/assistant_microsandbox_auto_select_test.go internal/engine/sop_sandbox_microsandbox_test.go` 审计无遗漏 |

#### 4. 测试夹具与关键边界测试技巧

- **真实 epoch 报告构造（不手写 `Runner.Microsandbox` 内存假值）**：参照 `internal/httpapi/assistant_microsandbox_auto_select_test.go:40` `setConversationRunnerMSBState` 和 `internal/engine/sop_sandbox_microsandbox_test.go:72` `setRunnerMSBReadiness`：先 `PutRunner`/`RegisterRunner` 得到带 `OnlineSeq` 的 runner，再构造 `domain.MicrosandboxReport{OnlineSeq: r.OnlineSeq, DoctorReady: &d, DockerReady: &k, CheckedAt: &now}` 调 `s.ApplyRunnerMicrosandboxReport(runnerID, report)`；构造断线前旧报告时用真实 `RunnerHeartbeat` 恢复上线或 `RegisterRunner` 重注册让 `online_seq` 自增（或测试 SQL 递增 `online_seq`），随后 `s.Runner(id)` 重新读取验证 `domain.MicrosandboxEffectiveReady` 真值与预期一致（夹具自检，避免测错状态）。
- **平台/架构/版本测试**：通过 `PutRunner` 写入 `OS`/`Arch`/`RunnerVersion`（注意 `RunnerHeartbeat` 的 `version != "" && version != locked.RunnerVersion` 会递增 `online_seq`，改版本后报告也要按新 `OnlineSeq` 重报，避免把 `runner_outdated` 和 epoch mismatch 混在一起）。
- **AC-19 精确 2 分钟边界（禁止 sleep 2 分钟）**：
  - 纯函数层：直接调 `e.checkAutoRunReachable(run, controlledNow)`，`run.QueueEnteredAt` 与 A 离线时间用 `runnerOfflineSince` 返回的真实基准设置 `controlledNow = offlineAt.Add(2*time.Minute)` 断言返回 `""`，再加 `time.Millisecond` 断言非空。
  - 队列落库层：把 A 的离线 `updated_at`（保证晚于 `last_seen_at`）在测试 DB 更新到 `time.Now().Add(-2*time.Minute - time.Second)`，再调 `repo.PromoteQueuedRunsWithAuto(e.autoAssignEvaluator())` 或触发引擎晋升入口，验证 `failed/unstarted` 与事件；宽限内用例把离线时间设为 `now.Add(-1*time.Minute)` 验证仍保持 `queued`。
- **避免触发下游未实现的运行时沙箱启动**：单测优先在 `New(repo, runtime.NewManager(tmp))` 默认引擎或 HTTP fixture 上做准入/落库断言（`startWorkflowDefinitionSeeded` 同步返回错误时根本不会进入 `execute` goroutine；准入通过的工作区初始为 `waiting` 状态不会启动 VM）。对 LOOP `running` 后直接执行环境步骤的测试，只断言准入/名额/绑定结果或注入测试控制，不把运行时返回的 `unsupported ... driver "microsandbox"` 计作任何 AC 证据（`assistant_workspace_open_test.go` 现有 `hostConversationWorkspace` 需 `AGENTFLOW_TEST_DOCKER=1` 的环境门控也同理：环境缺失而 skip 必须在验收报告中列为受阻项）。

#### 5. 构建与测试命令（使用仓库现有命令）

在 `./LoopForge` 目录下执行（本机已核对 `go version go1.26.12 linux/amd64`）：

```bash
# 分层快速迭代（先用单包精准用例，再扩大）
go test ./internal/engine -run 'Microsandbox|Sandbox|AutoAssign|Preflight' -count=1 -timeout=4m
go test ./internal/repo -run 'Admission|Auto|Microsandbox' -count=1 -timeout=4m
go test ./internal/httpapi -run 'Preflight|Microsandbox|WorkspaceOpen|Dispatch' -count=1 -timeout=6m

# 仓库 Makefile 标准全量测试（Makefile: test = go test -p=16 ./... -count=1 -timeout=4m）
make test

# 若环境具备 Docker 可启动临时 MySQL，再跑名额事务 MySQL 门控测试（验证 promotion/Cancel CAS 与事务隔离）
make test-mysql
```

若 `make test` 因本机 Docker/外部依赖导致既有门控测试 skip 或超时，如实记录具体包、用例名与原因，不得将 skip 写成通过。

#### 6. 验收证据与受阻项记录格式（交付报告要求）

后续实现/验收节点应按 AC-01～AC-24 逐条输出证据表，至少包含列：`AC 编号 | 测试函数名与包路径 | 验证层级（选型/准入/名额调度/池绑定/对话工作区状态） | 关键断言结果 | 证据状态（已验证/环境受阻/skip/待真机联调） | 备注`。明确写入报告的限制说明：

- 本期验证到准入与调度/名额结果为止；真实 Microsandbox VM 启动、镜像构建导入、宿主机物理内存与虚拟化资源不足失败分别属于 FR-007、FR-008，不在本节点或本需求测试内判定。
- 原生 Apple Silicon macOS 真机与真实 Runner/msb 探测环境若不可用，AC-01 中的 darwin/arm64 分支以 `MicrosandboxPlatformSupported` + 真实 repo epoch 报告持久化的单元/集成测试证据交付，同时把真机端到端探测与 VM 运行单列为“待真机联调”。
