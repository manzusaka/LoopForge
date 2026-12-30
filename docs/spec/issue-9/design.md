# Design: FR-005 对话与 LOOP 的 Agent 自动选型支持 Microsandbox

> 关联需求：FR-005 · SPEC v0.3（2026-12-30），平台工作项 `loop-forge-fr-005-microsandbox-auto-selection`。
> 需求权威文件：`docs/spec/requirement.md`（工作区根目录），详细稿 `FR-005-Microsandbox-v0.3.md`。
> 代码核查基线：`origin/dev` = `b5bc9e8c`（2026-12-30 执行 `git fetch origin --prune` 后核实）；当前本地分支 `feature/requirement-9-20261230-1039` 位于 `babb1887`。

## Context

### 基线与上游依赖合入核查（任务书要求项）

任务书/需求稿记载“平台交付记录显示 FR-003 PR #10 仍为 opened，文档分析基线为 `0391ea90`”。本节点实测最新远端状态：

| 依赖 | 平台工作项/分支 | 实际合入证据（`origin/dev`） | 结论 |
| --- | --- | --- | --- |
| FR-001 | 平台 #2，分支 `feature/requirement-2-20261228-1316` | PR #6，merge 提交 `174821ce`（在 `babb1887` 之前已合入）；提供 `SandboxDriverMicrosandbox`、`ValidateSandboxAssets`、`ValidateSandboxQuotas` | 已合入，直接复用 |
| FR-002 | 平台 #6，分支 `feature/requirement-6-20261230-0235` | PR #7，merge 提交 `aa409081`（在 `babb1887` 之前已合入）；提供 LOOP 固定沙箱、仓库首选 `PreferredSandboxID`、`RepositoryPreferredSandboxAllowed`、事务内引用校验 | 已合入，直接复用 |
| FR-004 / FR-004-A | 分支 `feature/requirement-7-...` 等 | PR #9（`0391ea90`）在 `babb1887` 之后合入 `origin/dev`，另有 `MicrosandboxEffectiveReady`、`RunnerVersionMicrosandbox = "0.14.0"`、`MicrosandboxPoolCandidates` 等探测/视图代码 | 仅提供就绪信息；FR-005 不调用其做选型过滤 |
| FR-003 | 平台 #8，分支 `feature/requirement-8-20261230-0754` | **PR #10 已合入 `origin/dev`**：merge 提交 `b5bc9e8c`，包含 `945d1a59 feat(fr-003)...`、`676dbc09 fix(fr-003)...`、`16328f4b docs(fr-003)...` | 代码已完整合入 `origin/dev`；平台展示“opened”为状态滞后，不重复开发 |

- `babb1887`（当前分支 HEAD）到 `origin/dev`（`b5bc9e8c`）之间的一手合并恰好是 PR #9（`0391ea90`，含 FR-004-A）和 PR #10（`b5bc9e8c`，FR-003）。
- 当前分支相对 `origin/dev` **无领先提交**（`git rev-list --count origin/dev..HEAD` = 0，`babb1887` 是 `b5bc9e8c` 的祖先）。因此实施前以 `git merge --ff-only origin/dev` 即可把 `feature/requirement-9-20261230-1039` 纯快进同步到最新 `dev`，无分叉冲突、不覆盖他人改动。本设计节点按约定只交付工作区根目录 `docs/spec/design.md`，不修改仓库代码或分支指针。
- 设计现状引用均以 `origin/dev`（`b5bc9e8c`）源码为准（不能用落后的本地工作树 `babb1887` 直接实现，否则看不到 FR-003 对话侧代码）。

### FR-003 已落地、FR-005 可直接复用的现状（已核对源码）

1. **对话候选、偏好、默认值与引导文案已支持 Microsandbox**
   - `internal/domain/assistant_preferences.go`：`ValidAssistantWorkspaceDriver` 已放行 `""`、`microsandbox`、`docker`、`native`。
   - `internal/domain/assets.go`：`SandboxDriverMicrosandbox = "microsandbox"`；`NativeSandboxDriver(driver)` 只对 `native`/`seatbelt`/`bwrap` 返回 true；`ConversationSandboxDriver(driver)` 放行 `microsandbox`、`docker`、native 家族。
   - `internal/repo/conversation_sandbox.go`：`validateConversationSandbox` 放行 `microsandbox`，校验可见性（`profile.Shared || projectID != "" && profile.ProjectID == projectID`，个人对话 `projectID == ""` 仅放行共享）与 Dockerfile 非空，并对 Microsandbox 调用 `domain.ValidateSandboxAssets`（配额、禁特权/禁只读 rootfs、依赖缓存约束、Dockerfile 语法、构建上下文与环境变量校验）。`ConversationSandboxes(projectID)` 与 `ResolveConversationSandbox`（空 ID 回退 `DefaultSandboxProfileID` 即内置 Docker）均复用该函数。
   - `internal/httpapi/assistant_workspace_open.go`：`conversationSandboxKind` 将 `microsandbox` 独立映射为 `microsandbox`；`conversationSandboxChoices` 只对 native 家族执行 `nativeAvailable` 过滤（**不检查 Microsandbox 就绪**），按偏好类型稳定排序（偏好类型内 `DefaultSandboxProfileID` 排 0、其余排 1，其他类型排 2），无匹配偏好返回默认 ID `""`；`workspaceSandboxGuide` 已有 Microsandbox 偏好引导文案（“…没有特殊要求时用 X，任务需要的语言或工具链只有其他环境具备时再换”）；`workspaceOpenDescriptorFor` 对每个候选输出 `ID`、名称、非 Docker 时附加 `<driver> 沙箱`、工具链 `profile.Toolchain`。`bindConversationWorkspace` 顺序为：会话显式 `s.SandboxProfileID` → Agent 参数 `choice.SandboxID` → 当前工作区复用判断 → 空 `wanted` 时采用 `conversationSandboxChoices` 的偏好默认 ID → 同环境历史工作区恢复 → `startConversationWorkspace`（内部 `ResolveConversationSandbox` + `engine.StartConversationWorkspace`，后者再次 `repo.ConversationSandbox` 校验）。选择 Microsandbox 不会改写 `AssistantPreferences`。
   - 工作区创建即冻结：`engine.StartConversationWorkspace`（`internal/engine/chat_workspace.go`）→ `startWorkflowDefinition(..., workspace=true)` → `case workspace: repo.ConversationSandbox(...)` → `resolveSandbox(profile)` → `wf.SandboxSnapshot = sandbox`、`wf.SandboxProfileID = profile.ID`，生成 `Status="waiting"`、`Kind=RunKindWorkspace` 记录并发出 `workspace.created` 事件，**创建记录阶段不启动 VM**（沙箱启动发生在后续 `workbench_workspace_tree` / 准备阶段）。`StartConversationWorkspace` 的 `wf.AutoSelectSandbox` 为 false（显式环境进入）。
   - 定时任务 `internal/httpapi/assistant_tasks.go`：`tickAssistantTasks`/`executeAssistantTask` 通过 `task.UserID` 加载保存人 `user`，会话、`AssistantGeneration.UserID` 与 Agent 会话均使用 `user.ID` 和 `task.ProjectID`（项目任务带项目范围，个人任务 `ProjectID=""`），因此 `AgentToolSession.UserID/ProjectID` 自然驱动保存人偏好与对话范围候选，**无需新增任务字段或改动任务表**。
   - 偏好修改后普通问答不创建工作区：普通问答模式不调用 `workbench_workspace_open`；已有 `s.workspaceRunID` 且 `wanted == ""`（或同环境）时 `bindConversationWorkspace` 直接复用冻结快照，不重新选型（AC-20）。

2. **LOOP 选型主流程结构（`internal/engine/sop_sandbox.go`）**
   - `selectSOPSandboxForTargets` 已实现 SPEC 要求的优先顺序与算法，且本身**无需改动**：
     1. `repositorySandboxPreference(projectID, repositories)` 忽略未设置首选的仓库，汇总非空 `PreferredSandboxID`；不同非空值报错 `所选仓库的首选沙箱不同。多仓库 LOOP 共用一个沙箱，请在 LOOP 中明确指定沙箱，或统一仓库的首选沙箱`（AC-21）。
     2. 唯一首选：`repo.ConversationSandbox(ec.ProjectID, preferred)` 重查资产并校验可见性/有效性，叠加 `profile.Privileged` 拒绝、`supported(profile)` 与 `bind(profile)`；任一失败报 `当前执行机器或项目无法使用仓库首选沙箱 %q，请更新仓库配置或在 LOOP 中明确指定沙箱` 并停止（AC-11）；成功直接返回 `"使用仓库首选沙箱 " + profile.ID` 依据文案，**跳过模型**（AC-10）。
     3. 无首选：`choices := e.repo.ConversationSandboxes(ec.ProjectID)`（已限定本项目或共享、配置有效），删除 `!supported` 项；为空返回 `当前项目和执行机器没有可用的 LOOP 沙箱` 且不调用模型（AC-15 分支二）。
     4. 排序 `rank`：`profile.ID == workspaceSandboxID` → 0（可沿用工作区沙箱），`DefaultSandboxProfileID` → 1（内置 Docker），`profile.ProjectID == ec.ProjectID` → 2（本项目其他沙箱），其余 → 3（其他共享沙箱）；同级 `cmp.Compare(a.ID, b.ID)` 按原 ID 字典序。与 AC-16/AC-22 完全一致。
     5. 模型调用条件：`!preflight && len(choices) > 1 && e.SelectSOPSandbox != nil`，`context.WithTimeout(ctx, 15*time.Second)`，超时/异常返回空字符串（NFR-001）。**不读取任何个人偏好**（`sopSandboxSelection` 不含 `AssistantPreferences`）。
     6. 模型结果核对：仅当 `selected` 与某个 `choice.ID` 精确相等才将其提到队首；候选外 ID 不会插入候选，最终走兜底。随后逐个 `e.repo.ConversationSandbox(ec.ProjectID, choice.ID)` 实时重查（删除/取消共享/失效即跳过）并复查 `supported`/`bind`，通过者返回及对应依据文案（`Agent 选择沙箱`、`自动选择沿用工作区沙箱`、`自动选择使用唯一可用的沙箱`、`自动选择使用默认沙箱`，均附 `<profile.ID>`）。唯一候选因 `len(choices) > 1` 为 false 不调模型，返回 `自动选择使用唯一可用的沙箱 <ID>`（AC-15 分支一）。

3. **FR-005 在 LOOP 侧的真实缺口：4 处把“非 Docker”当 Native 处理**
   - **`internal/engine/sop_sandbox.go` `selectSOPSandbox` 的 `supported` 闭包**（约 L62–67）：
     ```go
     if profile.Driver == domain.SandboxDriverDocker { return dockerAvailable && !profile.Privileged }
     return nativeAvailable(profile.Driver)
     ```
     `nativeAvailable` 在绑定机器/本地时分别是 `runner.SupportsNativeSandbox` / `runtime.NativeSandboxAvailable`，而 `Runner.SupportsNativeSandbox`（`internal/domain/runner.go` L128）用 `ResolveSandboxDriver` 后仅接受解析为 seatbelt/bwrap 的结果，对 `"microsandbox"` 恒返回 `false`；在云端池模式则是 `sopNativeRunnerSupports`（内部同样调 `SupportsNativeSandbox`），也恒为 false。后果：Microsandbox 在候选阶段被 `slices.DeleteFunc` 全部剔除，仓库首选因 `!supported` 报错，唯一候选/模型选型/兜底都选不到它（违反 AC-06、AC-07、AC-08、AC-10、AC-15、AC-16）。
   - **同函数 `bind` 闭包**（约 L68–85）：`if poolLabel == "" || profile.Driver == domain.SandboxDriverDocker { return true }`，非 Docker 走 `sopNativeRunnerSupports` 检查目标机器并在不满足时 `pickPoolRunner` 重绑 `ec.ExecutionRunnerID` 或返回 false。若只修 `supported` 不修 `bind`，Microsandbox 在云端池下仍会因没有 native 兼容机器而被拒绝或把 `ec.ExecutionRunnerID` 改绑到其他机器（违反 AC-08/AC-09“保留机器约束/原调度范围、不换机”）。
   - **`internal/engine/runner_auto_assign.go` `candidateSupportsSandbox`**（L127–135）：远端机器返回 `driver == docker || c.runner.SupportsNativeSandbox(driver)`，本地返回 `e.executes() && runtime.NativeSandboxAvailable(driver)`，对 Microsandbox 恒 false。导致项目自动分配（`prepareAutoAssign`）的模型可选范围与 `compatible` 候选机器列表全被滤空，报 `没有在线执行机器支持此 LOOP 的沙箱 ...`；`autoAssignPlan`/`checkAutoRunReachable` 也会误判无兼容机器（违反 AC-09）。`prepareAutoAssign` 调用 `selectSOPSandboxForTargets` 时 `bind` 传 `nil`。
   - **`internal/engine/cloud_pool.go` `bindPoolRunner`**（约 L277）：`if run.WorkflowSnapshot.AutoSelectSandbox && snapshot != nil && snapshot.Profile.Driver != domain.SandboxDriverDocker` 时以 `sopNativeRunnerSupports` 作为 `pickPoolRunner` 的 `compatible` 过滤条件。非 Docker 自动选型运行绑池机器时，Microsandbox 会因没有 native 兼容机器而空等到 `poolBindWait` 超时报错（违反 AC-09/FR-005-03“不得因误用 Native 兼容检查而拒绝 Microsandbox”）。

4. **其他已核对无需改动的检查与运行时安全边界**
   - 预检（`internal/engine/run_preflight.go` `PreflightSOPDefinition`）：调用 `selectSOPSandbox(..., preflight=true)` 或 `prepareAutoAssign(..., preflight=true)`；`preflight=true` 保证不调选型模型。后续检查中 `runtime.NativeSandboxDriver(profile.Driver) && !runner.SupportsNativeSandbox(...)` 与 `runtime.NativeSandboxAvailable(...)` 均因 `NativeSandboxDriver("microsandbox")==false` 而跳过，`profile.Driver == docker && !runtime.DockerReady()` 也不波及 Microsandbox。预检返回 `Blocker`/`Sandbox`/`Machine` 等视图，不锁定结果，启动时 `run_start.go` 独立重跑选型。
   - 固定/显式绑定沙箱：LOOP `!wf.AutoSelectSandbox` 走 `run_start.go` `default` 分支 `repo.WorkflowSandbox(wf.SandboxProfileID)`，不进入自动选型、不看仓库首选/个人偏好；保存侧已由 `PutWorkflowWithSandboxSharing` 与 `ValidateWorkflowSharing`（`internal/repo/catalog_sharing.go`）校验存在性、`CatalogVisible` 与共享约束。`requireWorkflowSandbox`（`internal/httpapi/catalog.go`）只要求存在，不限定驱动。
   - 通用安全限制：`run_start.go` 中 `if executionContext.WorkflowRunnerPinned && runtime.NativeSandboxDriver(profile.Driver) { ... }` 已只对 native 生效；`requireRunnerSandboxVersion`（`internal/engine/runner_dispatch.go`）仅在配置了特权或 CPU/内存配额时要求对应 Runner 协议版本（配额上限 Runner ≥ `0.12.6`），属于资源/特权安全门槛，不是 Microsandbox 就绪探测，**保留不动**。`requireProjectCredentialRunner`、`requireRunnerRepositoryCapabilities`、`requireRunnerExecutors`、`planSOPExecutors` 等通用凭据/仓库/执行器校验保持不动。
   - 运行时 fail-closed 边界（关键 NFR-003 依据）：
     - `ResolveSandboxDriver` 对 `"microsandbox"` 原样返回，绝不映射为 `native`/`seatbelt`/`bwrap`；`RunUsesNativeSandbox` 用 `NativeSandboxDriver` 判断，不会把 Microsandbox 当 native。
     - 本地/远端运行时构造 `createDriverSandbox`（`internal/runtime/sandbox_manager.go` L527）仅支持 `seatbelt`/`bwrap`/`docker`（及内部 `local`），对 `"microsandbox"` 返回错误 `unsupported ... driver "microsandbox"`。
     - 对话进程运行时（`internal/runtime/conversation_process.go` L634）只放行 `docker`/`bwrap`/`seatbelt`，对 microsandbox 返回 `ConversationWorkspaceSetupError`（错误文案目前写“对话工作区只支持 Docker 或 native 沙箱”，属底层运行时错误文案，留给 FR-007/008 实现真实启动时更新，FR-005 不改运行时构造器）。
     - 因此，在 FR-006/FR-007/FR-008 未接入前，选中 Microsandbox 后进入真实沙箱创建/启动会**报错失败关闭（fail-closed）**，绝不会静默按 Native、local 或 Docker 执行，也不会自动改选 Docker。
   - 前端与接口字段：FR-001/FR-002/FR-003 已交付资产页 Microsandbox、LOOP 沙箱选择/仓库首选选项、会话高级设置选择器与 AI 助手偏好下拉（`web/app/sops.js`、`web/app/repo_drawer.js`、`web/app/assistant-settings.js`、`chatbot/src/SandboxPicker.jsx` 等，及 `webtest/tests/microsandbox-selection.test.mjs`）。本需求无新增页面、字段、手动选项，**前端零改动**。

### 工程与验证环境约束

- 仓库规则（`LoopForge/AGENTS.md`）：`Store` 只做组合，不得新增跨领域方法（领域方法挂 `CatalogRepo`/`AssistantRepo` 等）；HTTP 方法挂所属 handler struct（本设计不改 handler 方法签名，只改 `agentToolGateway` 已有逻辑复用与 `*engine.Engine` 内部函数）；禁止代码内迁移/seed/自愈逻辑；测试默认数据走 `OpenTest`。
- 本机 Go 工具链可用（`go version go1.26.12 linux/amd64`）。既有单测有环境门控：部分对话端到端测试需 `AGENTFLOW_TEST_DOCKER=1` 才会执行真实 Docker 工作区准备（`assistant_workspace_open_test.go` 的 `hostConversationWorkspace`），native 相关测试在 `!runtime.NativeSandboxAvailable("native")` 时 skip。**FR-005 选型验证不得依赖 Microsandbox 真机 VM 启动**（SPEC 明确本期不以真实虚拟机启动作为验收前提），应对选型闭包、工作区记录创建（`waiting` 状态即冻结快照）与运行快照/事件做断言；环境导致 skip 的用例如实记入验收报告“未执行/受阻项”，不得以 skip 冒充通过。

## 设计范围与关键决策

### 设计范围

**Goals:**

- 让 Microsandbox 作为独立驱动（`driver="microsandbox"`）平等参与对话 `workbench_workspace_open` 与 LOOP `/api/runs`、`/api/issues/:id/dispatch` 的自动选型候选、仓库首选、唯一候选直选、模型选择、兜底与默认值。
- 彻底消除 LOOP 选型、项目自动分配与云端池绑定中的 Native 能力误判：不因 Microsandbox 就绪、未就绪、探测缺失或探测过期而排除候选、降低排序、改写默认、换机或报错；不发起实时 Microsandbox 探测。
- 保留显式绑定优先、仓库非空首选直选（唯一有效则跳过模型）、多仓库冲突报错、失效引用报错、LOOP 不读个人偏好、对话偏好仅作排序/默认参考、工作区复用与冻结配置快照、模型 15s 超时与无效结果兜底、服务端权限与资产有效性独立复核。
- 预检与实际启动选型阶段均不按就绪状态过滤；预检不调选型模型、不锁定结果；保留机器约束与调度范围并原样传递 Microsandbox 的 ID、驱动、快照与选择依据给下游（FR-006 准入 / FR-007、008 构建运行）。
- 逐项给出 AC-01～AC-22 的可执行验证设计与测试落点；AC-23、AC-24 明确标记为 FR-006 联调待验证。

**Non-Goals:**

- 不做 FR-006 的执行机器兼容匹配、Microsandbox 就绪准入、资源检查、启动拦截、容量排队与准入失败后的处置策略；不改 `autoAssignPlan`/`checkAutoRunReachable` 的排队/离线宽限算法本身，不新增 FR-006 的准入 API。
- 不做 FR-004/FR-004-A 的探测与上报，不在候选生成、预检或选型中调用 `MicrosandboxEffectiveReady`、msb doctor、SSH 探测或新增 Docker 探测。
- 不做 FR-007/FR-008 的 Microsandbox 镜像构建、VM 启动与运行时沙箱构造器实现（不修改 `createDriverSandbox` 或 `conversation_process.go` 的支持矩阵）。
- 不新增数据库表/列、迁移 SQL、配置页面、配置字段、手动选择项或定时任务沙箱字段；不修改 `AssistantPreferences` 数据结构与保存接口；不改动 LOOP 模型选型 policy 文案与 `SOPSandboxSelection` JSON 结构。
- 不放宽资产有效性、Dockerfile/构建上下文/受限开关校验、共享与项目权限、执行机器使用权/在线要求、仓库与凭据、特权与配额协议版本等既有安全限制；FR-006 未接入前不绕过任何执行安全限制。

### 关键决策

| 决策 | 理由与取舍 | 备选方案 | 风险与应对 |
| --- | --- | --- | --- |
| D1. 仅放宽 Microsandbox 的 Native 兼容判断，严格保留 Docker 与 native 分支原样；`selectSOPSandboxForTargets` 主体算法零改动 | Microsandbox 被误排除的根因就是 4 处把非 Docker 统一送进 `SupportsNativeSandbox`/`sopNativeRunnerSupports`。用驱动分支隔离（Microsandbox 独立短路返回，native 家族走原逻辑，Docker 走原逻辑）可将爆炸半径控制在 3 个源码文件内，天然满足 AC-17 回归一致。`selectSOPSandboxForTargets` 的首选直选、rank 0~3、15s 模型超时、结果重查与兜底已经完全符合 SPEC | 重写统一候选评估器或给 `selectSOPSandboxForTargets` 加驱动白名单参数 | 新增抽象与参数会改变调用契约并扩大回归面。对策：不改函数签名，只改 `selectSOPSandbox` 内的 `supported`/`bind` 闭包、auto-assign 的 `candidateSupportsSandbox` 和池绑定的过滤条件，用既有 Docker/native 单测全量回归 |
| D2. Microsandbox 的 `supported` 判定为资产已通过 `ConversationSandbox` 校验且 `!Privileged`，`bind` 对 Microsandbox 直接返回 true 且不重绑 `ec.ExecutionRunnerID` | 资产 Dockerfile/配额/受限开关/环境变量/可见性已由 `ConversationSandbox`/`ConversationSandboxes` 把关；机器在线、使用权、仓库和凭据由既有入口与 `autoAssignRunnerCapabilities`/`requireWorkflowRunner` 等保证。选型阶段不再检查目标机 Microsandbox 就绪，也不在云端池为 Microsandbox 换机，符合 AC-08/AC-09 与“不将任意机器直接判为兼容”（这里的“兼容”指通用调度资格，不是 Microsandbox 就绪兼容） | 在 `supported` 中检查 `runner.SupportMicrosandbox()` 或 `MicrosandboxEffectiveReady` | 违反 FR-005-01/AC-06/AC-08（就绪状态影响候选资格），明确否决。保留 `!profile.Privileged` 作为纵深防御（即便历史脏数据绕过 `ValidateSandboxAssets` 也不会进入候选） |
| D3. `candidateSupportsSandbox` 对 `microsandbox` 返回 true（候选已通过通用机器准入），保留通用候选集合进入调度/排队 | `candidateSupportsSandbox` 同时服务于 `prepareAutoAssign` 的选型范围、`compatible` 机器范围以及队列晋升 `autoAssignPlan`/`checkAutoRunReachable`。对 Microsandbox 统一不再按 native/MSB 能力过滤，可使 AC-09 在指定自动分配与机器池下保留全部通用合格机器及原调度范围，并避免队列误判“无兼容机器” | 只在 `prepareAutoAssign` 内绕开 `candidateSupportsSandbox`，保留其在 `autoAssignPlan` 的 native 检查 | 会导致运行入选后因 `autoAssignPlan`/`checkAutoRunReachable` 过滤 Microsandbox 而立即判“无兼容机器”，前后矛盾。统一在函数入口处理保持一致 |
| D4. `bindPoolRunner` 的 native 兼容过滤条件由 `driver != docker` 收紧为 `domain.NativeSandboxDriver(driver)` | 该处本意是为 native 沙箱挑选支持 native 隔离的池机器（Docker 原本就是 `compatible=nil` 从通用池机器里挑）。收紧到 `NativeSandboxDriver` 后：Docker 与 native 行为逐字不变，Microsandbox 与 Docker 一样只受 `eligiblePoolRunners`（在线 + 池标签 + `poolRunnerCapable` 协议能力）约束，不再因 native 检查空等超时 | 为 Microsandbox 增加基于 `MicrosandboxEffectiveReady` 的池过滤 | 违反“选型/绑定前不按 Microsandbox 就绪排除”和“机器匹配交 FR-006”，否决 |
| D5. 对话侧不修改 FR-003 代码，只做回归与缺口测试；验证绑定/快照层时直接测 `bindConversationWorkspace`/`startConversationWorkspace` 而非触发 VM 准备 | 核查确认 `conversationSandboxKind`、`ConversationSandboxes`、`conversationSandboxChoices`、`workspaceSandboxGuide`、`workspaceOpenDescriptorFor`、`bindConversationWorkspace`、偏好默认值回退、个人对话共享限制、定时任务身份传递在 FR-003 合入后已全部满足 FR-005-02。而 `openConversationWorkspace` 工具入口后半段会调 `workbench_workspace_tree` 启动沙箱，对 Microsandbox 触发未实现的运行时错误并回滚 | 为对话选型再写一套独立选择器或新工具 | 重复开发且违背复用 FR-003 要求。测试直接覆盖 `conversationSandboxChoices`、`workspaceOpenDescriptorFor` 描述文案与 `bindConversationWorkspace`（创建 `waiting` 工作区记录即冻结快照，不启动 VM），既真实又无需 Docker/MSB 守护进程 |
| D6. FR-006/007/008 未接入前依赖底层运行时 fail-closed 报错，不在选型层“预拦截”Microsandbox | NFR-003 要求选型成功不代表启动成功、FR-006 未接入时不得绕过执行安全限制；同时 FR-005-02/03 要求选型必须成功返回 Microsandbox 结果。二者通过“选型放行 + 运行时拒绝未知驱动（`unsupported ... driver "microsandbox"` / `ConversationWorkspaceSetupError`）”同时满足 | 为了防误执行而在选型后强制改选 Docker，或提前拦截 Microsandbox 启动 | 改选 Docker 是 SPEC 明令禁止的静默降级；提前拦截又会让 AC-01/02/10/18/19 的选型结果无法产生。保持 fail-closed 并报错最符合边界 |
| D7. 复用既有错误语义与选择依据文案，不新增错误码或 RunEvent 类型 | AC-11/AC-15/AC-21/AC-14 均要求“沿用原有错误/原无效结果处理”；LOOP 选择依据已通过返回字符串写入 `domain.RunEventSandboxSelected`（非 workspace 运行在 `run_start.go` 写入事件）；对话工作区通过 `WorkflowSnapshot.SandboxProfileID` + `SandboxSnapshot`（`Profile.Driver="microsandbox"`）持久化 | 新增 `sandbox-microsandbox-unready` 错误码或新事件 | 无就绪拦截本就不该有 unready 选型错误；新增事件类型无必要且破坏快照/事件兼容 |

### 未决问题

| 问题 | 影响或阻塞项 | 决策方 | 状态 |
| --- | --- | --- | --- |
| FR-006 何时合入并开放联调环境，以便执行 AC-23、AC-24 的真实启动拦截与恢复准入验证？ | 仅影响 AC-23/24（标记“待 FR-006 联调验证”），**不阻塞** FR-005 独立验收 AC-01～AC-22 与 PR 交付；平台 PR #10 状态显示滞后不影响代码合入事实 | FR-006 负责人 / 平台交付协调方 | 非阻塞待联调；本需求验收报告单独列出 AC-23/24 待验证 |
| FR-006 接入后，`bindPoolRunner` 与 `autoAssignPlan`/`checkAutoRunReachable` 是否改由 FR-006 的 Microsandbox 兼容机器匹配接管？ | 影响后续 FR-006 的机器准入实现位置，不影响 FR-005 选型结果；本设计在代码注释中明确标注“Microsandbox 兼容机器匹配交 FR-006”，防止后续开发者误以为此处已是就绪准入 | FR-006 负责人 | 非阻塞交接项，代码注释 + PR 描述声明边界 |

## 方案概览

### 总体改动概览

本需求是对既有选择器的**驱动识别修正与边界交接**，而非重写选型器：

- **对话线（FR-005-02，含 `/api/assistant/tasks`）**：FR-003 已使 `ConversationSandboxes` / `conversationSandboxKind` / `conversationSandboxChoices` / `workspaceSandboxGuide` 原生支持 Microsandbox 且不查就绪。FR-005 不修改这条线的生产代码，只补齐自动化测试锁定 AC-01～AC-05、AC-12、AC-14、AC-19、AC-20、AC-22。
- **LOOP 自动选型线（FR-005-03）**：在 `selectSOPSandbox` 的 `supported`/`bind` 闭包中把 Microsandbox 从 `nativeAvailable` 分支剥离；在 `candidateSupportsSandbox` 中让 Microsandbox 通过通用候选过滤；在 `bindPoolRunner` 中把 native 机器过滤条件收紧到 `NativeSandboxDriver`。`selectSOPSandboxForTargets` 的首选检查、候选排序、模型调用与 15s 超时、结果复核与默认兜底逻辑完全复用。
- **预检与准入交接（FR-005-04）**：`/api/runs/preflight`、`/api/issues/:id/dispatch-preflight` 经同一 `selectSOPSandbox`/`prepareAutoAssign` 路径自然不再剔除 Microsandbox，且不调用模型、不锁定结果；`/api/runs`、`/api/issues/:id/dispatch` 实际启动重新选型并冻结 `SandboxSnapshot`，通过 `RunEventSandboxSelected`（LOOP）或工作区快照（对话）记录选择依据与驱动。

### 关键流程图

```mermaid
flowchart TD
    subgraph 对话入口
        A[workbench_workspace_open] --> B{显式 s.SandboxProfileID 或 Agent sandboxProfileId?}
        B -- 是 --> C[repo.ConversationSandbox 权限/有效性复核]
        B -- 否 --> D{当前工作区可复用?}
        D -- 是 --> E[沿用冻结快照 不重选型]
        D -- 否 --> F[conversationSandboxChoices: 偏好排序/默认ID 不按MSB就绪过滤]
        F --> G{有匹配偏好默认?}
        G -- 是 --> H[采用偏好默认 Microsandbox]
        G -- 否 --> I[空ID走 ResolveConversationSandbox 内置 Docker]
        C --> J[startConversationWorkspace 冻结 Snapshot driver=microsandbox]
        H --> J
    end

    subgraph LOOP入口 /api/runs 与 /api/issues/:id/dispatch 及对应 preflight
        K[StartWithRepositories 或 PreflightSOPDefinition] --> L{wf.AutoSelectSandbox?}
        L -- 否 显式绑定 --> M[WorkflowSandbox 固定沙箱 跳过自动选型]
        L -- 是 --> N{自动分配 ExecutionPoolProjectAuto?}
        N -- 是 --> O[prepareAutoAssign: 通用机器候选过滤 MSB candidateSupportsSandbox=true]
        N -- 否 --> P[selectSOPSandbox: MSB supported=true bind=true 不换机]
        O --> Q[selectSOPSandboxForTargets]
        P --> Q
        Q --> R{仓库非空首选一致?}
        R -- 不一致 --> R1[报多仓库首选冲突 停止]
        R -- 唯一值 --> S{ConversationSandbox 有效且未特权?}
        S -- 否 --> S1[报仓库首选无法使用 停止]
        S -- 是 --> T[采用首选 跳过模型 依据: 使用仓库首选沙箱 id]
        R -- 无首选 --> U{候选集 choices 为空?}
        U -- 是 --> U1[报无可用 LOOP 沙箱 不调模型]
        U -- 否 --> V{非 preflight 且 len>1?}
        V -- 是 --> W[模型选型 15s 超时 仅传 ID/Name/Driver/Toolchain/Project]
        V -- 否 --> X[不调用模型]
        W --> Y[按 rank 0-3 + ID序 重查 ConversationSandbox 兜底/核对]
        X --> Y
        T --> Z[冻结 SandboxSnapshot + 记录 RunEventSandboxSelected]
        Y --> Z
        Z --> AA[交给既有通用检查与 FR-006 机器准入/FR-007/008 运行]
        AA --> AB[FR-006/007 未接入前: 底层运行时对 microsandbox fail-closed 报错 绝不按 Native/Docker 执行]
    end
```

## 组件与依赖

| 组件 | 职责与数据归属 | 对外能力 | 依赖 | 代码位置 |
| --- | --- | --- | --- | --- |
| 沙箱领域与资产校验 | 拥有驱动常量、`NativeSandboxDriver`、`ConversationSandboxDriver`、`ValidateSandboxAssets`、`ValidateFrozenSandbox`、`ResolveSandboxDriver` | `SandboxDriverMicrosandbox`、`SandboxProfile` | 无 | `internal/domain/assets.go`（不改） |
| 用户助手偏好 | 拥有 `AssistantPreferences.WorkspaceDriver` 合法值规则与读写 | `ValidAssistantWorkspaceDriver`、`AssistantRepo.AssistantPreferences(userID)` | `domain` | `internal/domain/assistant_preferences.go`、`internal/repo/assistant_preferences.go`（不改） |
| 对话沙箱目录校验 | 拥有对话/LOOP 候选可见性与驱动资产校验、按项目列出候选与解析默认 Docker | `ConversationSandbox`、`ConversationSandboxes`、`ResolveConversationSandbox` | `domain` | `internal/repo/conversation_sandbox.go`（不改） |
| LOOP 沙箱自动选型 | 拥有 LOOP 首选汇总、候选排序、模型调用超时、结果重查与兜底；本次仅改 `selectSOPSandbox` 的 `supported`/`bind` 两个闭包 | `selectSOPSandbox`、`selectSOPSandboxForTargets`、`SOPSandboxSelection` | `CatalogRepo`、运行时 `DockerReady`（仅既有 Docker 分支） | `internal/engine/sop_sandbox.go`（**修改**） |
| 项目自动分配与机器匹配 | 拥有通用机器候选构建、沙箱支持判定、机器排序与提交；本次仅改 `candidateSupportsSandbox` 增加 Microsandbox 分支 | `prepareAutoAssign`、`candidateSupportsSandbox` | `autoAssignRunnerCapabilities`、`planAutoAssignCandidate` | `internal/engine/runner_auto_assign.go`（**修改**） |
| 云端机器池绑定 | 拥有池内在线合格机器选择；本次仅把 `bindPoolRunner` 的 native 兼容过滤条件收紧到 native 家族 | `bindPoolRunner`、`pickPoolRunner`、`eligiblePoolRunners` | `poolRunnerEligible`/`poolRunnerCapable` | `internal/engine/cloud_pool.go`（**修改**） |
| LOOP 启动与预检编排 | 拥有启动/预检顺序、冻结快照 `SandboxSnapshot` 与 `RunEventSandboxSelected` 写入、通用 runner/凭据/配额协议校验 | `StartWithRepositories`、`PreflightSOPDefinition`/`PreflightSOPRun` | 上述选型函数、`resolveSandbox` | `internal/engine/run_start.go`、`internal/engine/run_preflight.go`、`internal/engine/runner_dispatch.go`（不改，复用） |
| 对话工作区工具与网关 | 拥有 `workbench_workspace_open` 描述、候选展示、偏好引导文案与工作区绑定/复用 | `workspaceOpenDescriptorFor`、`conversationSandboxChoices`、`bindConversationWorkspace` | `CatalogRepo`、`Engine.StartConversationWorkspace` | `internal/httpapi/assistant_workspace_open.go`（不改，复用与测试） |
| LOOP 模型选择器（HTTP 层） | 把 `SOPSandboxSelection` 脱敏后组装 JSON prompt 调用 CLI helper，只提取候选 ID | `assistantHandlers.selectSOPSandbox`、`sopSandboxSelectionPrompt` | `runSOPHelper`、`redactSOPHelperText` | `internal/httpapi/assistant_sop_sandbox.go`（不改，复用） |
| HTTP 路由入口与定时任务 | 暴露 4 个 LOOP 运行/预检/派发接口及 `/api/assistant/tasks`；定时任务沿用保存人身份触发对话会话 | `POST /api/runs`、`POST /api/runs/preflight`、`POST /api/issues/:id/dispatch`、`POST /api/issues/:id/dispatch-preflight`、`/api/assistant/tasks` | `engine`、`deps` | `internal/httpapi/runs.go`、`internal/httpapi/issues.go`、`internal/httpapi/issue_routes.go`、`internal/httpapi/dispatch.go`、`internal/httpapi/assistant_tasks.go`（不改） |
| 运行时构造安全兜底 | 对未实现的 `microsandbox` 驱动返回不支持错误（fail-closed），防止按 native/local/docker 误执行 | `OpenRemoteSandbox`/`createDriverSandbox`、对话进程沙箱启动 | `domain` | `internal/runtime/sandbox_manager.go`、`internal/runtime/conversation_process.go`（不改） |

## 实现方案

### 代码级改动明细（仅 3 个生产文件）

以下伪 diff 基于 `origin/dev` `b5bc9e8c`；实施分支须先 `git merge --ff-only origin/dev` 再动手，确保基线一致。

1. **`internal/engine/sop_sandbox.go` — `selectSOPSandbox`（`selectSOPSandboxForTargets` 不改）**

```go
supported := func(profile domain.SandboxProfile) bool {
	switch profile.Driver {
	case domain.SandboxDriverMicrosandbox:
		// Microsandbox 独立于 native 判断：候选资格只看资产有效性与非特权；
		// 目标机器 Microsandbox 就绪与兼容匹配交给 FR-006 启动准入。
		return !profile.Privileged
	case domain.SandboxDriverDocker:
		return dockerAvailable && !profile.Privileged
	default:
		return nativeAvailable(profile.Driver)
	}
}
bind := func(profile domain.SandboxProfile) bool {
	// 只有 native 家族（native/seatbelt/bwrap）需要按池内机器 native 能力换绑；
	// Docker 与 Microsandbox 均保留原机器约束与调度范围。
	if poolLabel == "" || !domain.NativeSandboxDriver(profile.Driver) {
		return true
	}
	// 以下兼容检查、pickPoolRunner 与 ec.ExecutionRunnerID 回写保持原代码不变
	compatible := func(runner domain.Runner) bool {
		return sopNativeRunnerSupports(runner, profile.Driver, wf, repositories)
	}
	target, ok := e.repo.Runner(ec.ExecutionRunnerID)
	if !ok || !poolRunnerEligible(target, poolLabel) || !compatible(target) {
		target, ok = e.pickPoolRunner(poolLabel, compatible)
		if !ok {
			return false
		}
		ec.ExecutionRunnerID = target.ID
	}
	return true
}
```
说明：`profile.Driver` 对资产库存储值使用 `domain.SandboxDriverMicrosandbox` 常量精确比较即可（Microsandbox 无 legacy 别名）；`default` 分支只服务 native/seatbelt/bwrap，`nativeAvailable` 行为与改前逐字一致。

2. **`internal/engine/runner_auto_assign.go` — `candidateSupportsSandbox`**

```go
func (e *Engine) candidateSupportsSandbox(c autoAssignCandidate, driver string) bool {
	if driver == domain.SandboxDriverMicrosandbox {
		// 通用在线、仓库、凭据与执行器条件已在候选收集和 planAutoAssignCandidate 中校验；
		// Microsandbox 机器兼容与就绪交 FR-006 准入，不在选型/预检/排队可达性里按 native 过滤。
		return true
	}
	if c.runner.ID == "" {
		if driver == domain.SandboxDriverDocker {
			return !e.executes() || runtime.DockerReady()
		}
		return e.executes() && runtime.NativeSandboxAvailable(driver)
	}
	// Repository and credential support were checked before native isolation.
	return driver == domain.SandboxDriverDocker || c.runner.SupportsNativeSandbox(driver)
}
```
说明：`prepareAutoAssign` 中 `selectSOPSandboxForTargets` 的 `supported` 闭包（“至少一台通用合格候选可用”）与后续 `compatible` 机器列表过滤均调用此函数，一处修改同时保证 AC-09 的“可选中 + 保留全部通用候选机器与原调度范围”，并让 `autoAssignPlan`/`checkAutoRunReachable` 不误判 Microsandbox 无兼容机器。原有 `len(candidates) == 0` 的通用机器不足报错仍在沙箱选择之前触发。

3. **`internal/engine/cloud_pool.go` — `bindPoolRunner`**

```go
if snapshot := run.WorkflowSnapshot.SandboxSnapshot; run.WorkflowSnapshot.AutoSelectSandbox && snapshot != nil && domain.NativeSandboxDriver(snapshot.Profile.Driver) {
	repositories := run.RepositoryContexts()
	compatible = func(runner domain.Runner) bool {
		return sopNativeRunnerSupports(runner, snapshot.Profile.Driver, run.WorkflowSnapshot, repositories)
	}
}
```
说明：只把判断条件 `snapshot.Profile.Driver != domain.SandboxDriverDocker` 改为 `domain.NativeSandboxDriver(snapshot.Profile.Driver)`（或 `domain.SandboxDriverDocker` 反向条件中的 native 家族限定），闭包内部不动。Microsandbox 不再走 native 兼容闭包，`pickPoolRunner(label, nil)` 从 `eligiblePoolRunners(label)`（在线 + 池标签 + `poolRunnerCapable`）中分配，不会空等 `poolBindWait` 报 native 不兼容超时。注意本函数前面 `if !isPoolRun(run) && !convert`、指定机器在线检查、`ExecutionPinned`/`ExecutionPoolProjectAuto` 分支均不动（指定机器保留原机器约束）。

4. **交接注释（无逻辑变化）**：在上述改动处补简短注释，标明 Microsandbox 机器兼容匹配/就绪准入由 FR-006 负责；在 `run_start.go`/`runner_auto_assign.go` 不改其他分支，确保 FR-006 合入时清楚挂载点。

### DDD 建模

本期为既有限界上下文内的行为修正，不引入新聚合或新表；沿用项目“目录资产（Catalog）— 助手会话（Assistant）— 运行与调度（Run/Engine）— 机器（Runner）”的划分。

#### 限界上下文与模型归属

```mermaid
flowchart LR
    Catalog[沙箱目录上下文 Catalog<br/>SandboxProfile / Repository.PreferredSandboxID] --> Assistant[对话助手上下文 Assistant<br/>AssistantPreferences / AgentToolSession]
    Catalog --> Selection[LOOP 选型上下文 Engine Selection<br/>SOPSandboxSelection / SandboxProfile]
    Assistant --> WorkspaceRun[运行上下文 Run<br/>WorkflowSnapshot.SandboxSnapshot]
    Selection --> WorkspaceRun
    Runners[机器上下文 Runner<br/>Runner.NativeSandboxAvailable / Microsandbox 报告] -. FR-004 就绪信息仅供 FR-006 .-> Admission[FR-006 启动准入上下文<br/>非本期实现]
    WorkspaceRun --> Admission
```

| 上下文或组件 | 拥有的概念与数据 | 对外能力 | 依赖 |
| --- | --- | --- | --- |
| 沙箱目录（CatalogRepo / domain） | `SandboxProfile`（ID、Name、Driver、Toolchain、Shared、ProjectID、Privileged、Dockerfile、配额、Environment）与资产不变量；`Repository.PreferredSandboxID` | `ConversationSandbox`（带作用域复核）、`ConversationSandboxes`、`ValidateSandboxAssets` | `domain` 校验函数 |
| 助手偏好与会话（AssistantRepo / httpapi） | `AssistantPreferences.WorkspaceDriver`（按 `userID` 归属）、`AssistantSession.SandboxProfileID`、`AgentToolSession.UserID/ProjectID/SandboxProfileID` | 偏好读取（只读参考，选型不改写）、`ConversationSandboxes(s.ProjectID)` 过滤与偏好排序 | 沙箱目录查询 |
| LOOP 沙箱选型（engine） | 非持久化选择上下文：`SOPSandboxSelection`、`SOPSandboxCandidate`、仓库首选汇总结果、`workspaceSandboxID` | `selectSOPSandbox`、`selectSOPSandboxForTargets`、`prepareAutoAssign` | `CatalogRepo` 重查、模型回调 `SelectSOPSandbox`（15s 超时） |
| 运行与快照（RunsRepo / domain.Run） | `WorkflowSnapshot.SandboxProfileID`、`WorkflowSnapshot.AutoSelectSandbox`、`WorkflowSnapshot.SandboxSnapshot`（`RunnerSandboxSpec`，含深拷贝的 Profile 与 Dockerfile）、`RunEventSandboxSelected` | `StartWithRepositories`、`StartConversationWorkspace`、`PreflightSOPDefinition` | 选型结果 + `resolveSandbox` |
| 机器就绪信息（FR-004）/ 启动准入（FR-006） | `Runner.Microsandbox` 报告与状态（归属 Runner 上下文）；机器兼容性/准入结论（归属 FR-006） | `MicrosandboxEffectiveReady` 等（FR-005 **禁止在选型中调用**） | Runner 上下文 |

#### 领域模型与不变量

| 领域元素 | 类型 | 职责与关键属性 | 不变量或业务规则 |
| --- | --- | --- | --- |
| `SandboxProfile.Driver`（Microsandbox） | 值对象属性 | 独立驱动标识 `"microsandbox"` | 不参与 `NativeSandboxDriver`；不经 `ResolveSandboxDriver` 映射为 seatbelt/bwrap；`Privileged=false`、`ReadOnlyRootFS=false`、Dockerfile 非空且通过 `ValidateSandboxAssets` |
| 自动选型候选集 | 值对象（内存切片） | 对话 `ConversationSandboxes(s.ProjectID)` / LOOP `ConversationSandboxes(ec.ProjectID)` | 仅含本项目可见或共享资产（个人对话仅共享），不含他项目私有资产；Microsandbox 不因就绪/未就绪/缺失/过期被增删或改变 rank |
| 对话默认与偏好 | 领域规则 | `WorkspaceDriver` 决定偏好 kind 优先展示与空参默认 ID | 排序算法不新增分值；默认偏好不改写已存偏好；Agent 工具链匹配可选其他驱动；显式 ID 优先于偏好；普通问答不新建工作区 |
| LOOP 选择优先级 | 领域服务规则（`selectSOPSandboxForTargets`） | 显式绑定（外层分支）→ 仓库非空首选 → 可沿用工作区沙箱 → 内置 Docker → 本项目其他沙箱 → 其他共享沙箱 | 首选非空一致且有效直接采用并跳过模型；首选失效或冲突直接报错；无首选时不读个人偏好；只有 `!preflight && len(choices)>1` 才调模型，超时 15s |
| 选型结果与冻结快照 | 实体属性（Run/WorkflowSnapshot） | 选中的资产 `ID`、`Profile.Driver`、`RunnerSandboxSpec`（深拷贝 Dockerfile/Files/Environment）与 `sandboxSelection` 文案 | 选中后 `SandboxSnapshot.Profile.Driver == "microsandbox"`、`SandboxProfileID == 资产ID`；权限与资产有效性在冻结前通过 `ConversationSandbox` 复核；已冻结快照不随后续偏好/资产修改而变化 |
| 调度与机器约束 | 值对象（`TelemetryContext`） | `ExecutionRunnerID`、`ExecutionPool`、`ExecutionPinned`、`WorkflowRunnerPinned` 等 | 指定/绑定机器在 Microsandbox 选型前后不变；自动分配保留通用合格机器集合；不主动把任意机器声明为 Microsandbox 就绪兼容 |

#### 应用用例与事务边界

| 用例或命令 | 执行顺序 | 事务或一致性边界 | 失败与恢复 |
| --- | --- | --- | --- |
| 对话打开/切换工作区（`bindConversationWorkspace` → `startConversationWorkspace`） | 解析参数 → 校验会话归属/权限 → 若带 `workspaceRunId` 走原目标解析；否则计算 `wanted`（会话显式 ID → Agent 参数 → 复用判断 → 偏好默认）→ 同环境历史工作区恢复或 `StartConversationWorkspace`（内两次 `ConversationSandbox` 校验）→ 深拷贝快照并落库 `PutRun` → `SetAssistantSessionWorkspaceRun` 更新会话绑定 → 解绑旧工作区 | 无跨表长事务；以会话锁（`s.workspaceMu`）与可选 `workspaceTurn.operations` 串行化同会话操作；工作区运行记录持久化成功后才改会话绑定 | 资产无效/越权/已删除：`ConversationSandbox` 报错，不写新实例或放弃绑定；绑定后沙箱准备失败沿用既有回滚 `rollbackConversationWorkspaceBinding`；不修改 `AssistantPreferences` |
| LOOP 预检（`/api/runs/preflight`、`/api/issues/:id/dispatch-preflight`） | 权限与草稿授权 → 加载 LOOP/仓库 → `applyWorkflowRunnerBinding`/`selectSOPExecutionTarget` → `prepareAutoAssign(preflight=true)` 或 `selectSOPSandbox(preflight=true)`（不调模型）→ 通用 runner/凭据/仓库检查 → 返回 `SOPRunPreflight`（HTTP 200，`Blocker` 承载错误） | 只读检查，不写运行实例、不锁沙箱；`Cache-Control: private, no-store` | 首选失效/冲突、无通用机器或无可用沙箱作为 `Blocker` 返回；就绪状态变化不影响候选；预检结果不约束后续启动 |
| LOOP 实际启动自动选型（`/api/runs`、`/api/issues/:id/dispatch`） | `startWorkflowDefinition`：权限与 `prepareWorkflowForRun` → `bindSOPConversationWorkspace`（若指定基线对话工作区）→ `applyWorkflowRunnerBinding` → `selectSOPExecutionTarget` → 按 `workspace`/`autoAssign`/`AutoSelectSandbox`/固定 分支选 `profile` → `resolveSandbox` 与 native 专属检查（对 MSB 跳过）、`requireRunnerSandboxVersion` 等通用校验 → 冻结 `wf.SandboxSnapshot` 并持久化 Run、写 `RunEventSandboxSelected` → 非 workspace 进入执行 | `PutRun`（自动分配 `submitAutoAssignRun`）持久化冻结快照；选型与落库之间无沙箱表锁，因此**落库前最后一刻复核**由 `ConversationSandbox` 在 `selectSOPSandboxForTargets` 循环内完成；若复核失败则不写入该 ID | 首选错误/无候选直接返回错误且不创建运行；模型超时/空返回/候选外 ID 静默进入 rank 兜底；显式绑定或已选中 Microsandbox 不因未就绪改选或换机；后续机器准入失败由 FR-006 拦截，不自动回退 Docker |
| 定时 AI 提示词任务触发对话（`/api/assistant/tasks`） | 到期按 `task.UserID` 取保存人 `user` → 创建/复用 `ProjectID=task.ProjectID` 的会话与 `AgentToolSession{UserID: user.ID, ProjectID: task.ProjectID}` → Agent 调 `workbench_workspace_open` 走同一对话用例 | 复用会话与运行持久化边界；任务定义表不新增字段 | 沿用保存人的权限与偏好；保存人无权使用某私有资产时 `ConversationSandbox` 拒绝；不读取触发器或他人偏好 |

### 数据库表结构

本期**不新增表、字段、索引，不写 `migrations/` SQL，不改 GORM AutoMigrate 模型**。全部复用既有列：

| 表 | 字段与类型 | 约束与索引 | 读写及关联 |
| --- | --- | --- | --- |
| `sandboxes`（既有） | `id`（string 主键）、`name`、`project_id`、`shared`、`payload`（JSON 序列化 `SandboxProfile`，内含 `driver`、`toolchain`、`privileged`、`dockerfile` 等） | 主键 `id`；有效性由 `validateConversationSandbox` 与 `ValidateSandboxAssets` 在读写边界保证，不依赖新索引 | 只读复用：`r.Sandbox(id)`、`r.Sandboxes()`（被 `ConversationSandbox`/`ConversationSandboxes` 调用）；FR-005 选型不写 `sandboxes` |
| `assistant_preferences`（既有，`assistantPreferenceRow`） | `user_id`（查询条件）、`workspace_driver`（string，值 `"microsandbox"`/`"docker"`/`"native"`/`""`）等 | `WHERE user_id = ?` 读取；写权限/合法值由 FR-003 的偏好 PUT 接口保证 | 只读复用：`AssistantRepo.AssistantPreferences(userID).WorkspaceDriver`；FR-005 选型绝不更新此表 |
| `repositories`（既有） | `preferred_sandbox_id`（string，对应 `Repository.PreferredSandboxID`）、`project_id` | 非空值与可见性由 `RepositoryPreferredSandboxAllowed` 与 `PutRepositoryWithSandboxCheck` 在保存时校验 | 只读复用：`e.repo.Repository(rc.RepositoryID).PreferredSandboxID` |
| `runs`（既有） | `id`、`kind`（工作区为 `RunKindWorkspace`）、`status`（新建工作区 `"waiting"`）、`payload`（含 `WorkflowSnapshot.SandboxProfileID`、`SandboxSnapshot`、`ExecutionContext` 等）及事件子表 | 沿用既有持久化与事件写入；无新约束 | 选型成功后创建/更新运行记录：快照内 `Profile.Driver` 保存 `"microsandbox"`，选择依据写 `RunEventSandboxSelected` 事件（非 workspace 运行） |

### 接口与集成契约

所有 HTTP 接口路径、请求体、响应结构均**保持不变**（兼容现有调用方与前端）；变化仅体现在 Microsandbox 资产在这些接口内部不再被错误拒绝或过滤。

| 契约 | 调用方 → 提供方 | 输入与输出 | 错误、兼容与安全要求 | 定义或代码位置 |
| --- | --- | --- | --- | --- |
| `workbench_workspace_open`（Agent 工具） | Main Bot Agent → `agentToolGateway` | 入参 `{"sandboxProfileId"?: string, "workspaceRunId"?: string}`（schema 不变）。工具描述中的候选列表含 `microsandbox` 项（名称 + `microsandbox 沙箱` + `· toolchain`）与 Microsandbox 偏好引导语。输出 JSON 含 `runId`、`reused`、`created`、`sandboxProfileId`（可为 Microsandbox ID） | 越权/私有他项目/无 Dockerfile/配置非法 ID 被拒绝并返回错误，不写实例；Agent 未指定 ID 且有偏好 Microsandbox 默认时采用该默认；个人对话仅共享候选；已有可复用工作区复用冻结配置；准备 VM 失败时按原规则回滚绑定 | `internal/httpapi/assistant_workspace_open.go`（`workspaceOpenSchema`、`workspaceOpenDescriptorFor`、`openConversationWorkspace`） |
| `POST /api/runs`（LOOP 启动） | 前端/调用方 → `runsHandlers` → `Engine.StartWithRepositories` | 入参 `workflowId/input/projectId/repositoryId?/draft?（非 preflight 禁 draft）` 等不变。自动模式允许选中 `microsandbox` 资产；响应 201 `publicRun`，其 `workflow.sandboxProfileId` 与冻结快照 `sandboxSnapshot.profile.driver == "microsandbox"` | 显式固定沙箱（`AutoSelectSandbox=false`）跳过自动选型；首选冲突/失效、无候选报错（非 201）；机器未就绪不影响选型；不新增模型调用；个人偏好不参与；落库前复核权限与资产有效性 | `internal/httpapi/runs.go`、`internal/engine/run_start.go` |
| `POST /api/runs/preflight`（运行预检） | 前端/调用方 → `runsHandlers` → `Engine.PreflightSOPRun`/`PreflightSOPDefinition` | 入参同原接口（允许已授权的 `draft`）；响应 HTTP 200 `SOPRunPreflight`（`autoSandbox`、`sandbox` 名称、`machine`、`warnings`、`blocker` 等） | 不调用选型模型（含 autoAssign 分支）；不创建 Run、不锁定预测结果；不因 Microsandbox 未就绪把 `blocker` 置为 native 不支持或剔除候选；预检后状态变化由实际启动重新选型 | `internal/httpapi/runs.go`、`internal/engine/run_preflight.go` |
| `POST /api/issues/:id/dispatch-preflight`（派发预检） | 前端/调用方 → `issuesHandlers.dispatchIssueRoute` → `planIssueDispatch` + `PreflightSOPRun` | 入参 `rerun/workflowId/reopen/clarification` 不变；响应 HTTP 200 `SOPRunPreflight` | 与 `/api/runs/preflight` 相同：不调模型、不锁结果、不按 MSB 就绪过滤；权限复用 `requireProjectWriter`/派发授权 | `internal/httpapi/issue_routes.go`、`internal/httpapi/dispatch.go` |
| `POST /api/issues/:id/dispatch`（需求派发启动） | 前端/Bot/定时触发 → `dispatchIssueRoute` → `dispatchIssue` → `engine` 启动 | 入参不变；响应 201 `publicTask`；LOOP 选中 Microsandbox 时冻结 `SandboxSnapshot`（`driver="microsandbox"`）并保留原执行约束（`IssueRunnerID` → `applyWorkflowRunnerBinding` 固定 `ExecutionRunnerID`；自动模式保留 `ExecutionPoolProjectAuto` 或池范围） | 指定机器 `requireWorkflowRunner` 等通用校验保留；不因 MSB 未就绪换机或改选；首选无效/冲突报错；不写非法 ID 快照 | `internal/httpapi/issue_routes.go`、`internal/httpapi/dispatch.go`、`internal/engine/workflow_runner_binding.go` |
| `Engine` 内部契约：`selectSOPSandbox` / `selectSOPSandboxForTargets` / `prepareAutoAssign` | Engine 启动/预检/auto-assign → 选型函数 | `selectSOPSandbox(...) (domain.SandboxProfile, string, error)` 返回 `profile`（含 `Driver="microsandbox"`）、`selection` 依据文本；`prepareAutoAssign` 返回 `compatible` 通用合格机器切片、`profile`、`selection` | `preflight=true` 绝不调用 `e.SelectSOPSandbox`；`len(choices)==1` 不调用模型；`len(choices)==0` 返回原错误；模型 15s 超时；模型返回候选外 ID 忽略并兜底 | `internal/engine/sop_sandbox.go`、`internal/engine/runner_auto_assign.go` |
| 模型选型回调 `Engine.SelectSOPSandbox` | Engine → `assistantHandlers.selectSOPSandbox` → `runSOPHelper` → CLI 模型 | 输入 `SOPSandboxSelection`：仅 `ProjectName/Description`、`WorkflowName/Description`、`Task`（截断脱敏）、`Repositories`（仅名称，无凭据）、`ScriptLanguages`、`DefaultSandboxID`、`WorkspaceSandboxID`、`Candidates[{id,name,driver,toolchain,projectSandbox}]`（`driver` 原样为 `"microsandbox"`）；输出模型 JSON 中的 `sandboxProfileId` | NFR-002：禁止把 `Environment`、凭据、`Dockerfile.Content`、`Dockerfile.Files` 放入 `SOPSandboxCandidate`（现有结构已满足，测试断言序列化不含环境变量/密钥/Dockerfile 内容）；所有文本经 `redactSOPHelperText` 脱敏与长度截断；15s context 超时 | `internal/engine/sop_sandbox.go`（`SOPSandboxCandidate`、`sopSandboxSelection`）、`internal/httpapi/assistant_sop_sandbox.go` |
| 运行时交接（给 FR-006 / FR-007 / FR-008） | 运行/对话执行层 → 准入与运行时 | `RunnerSandboxSpec{Profile.Driver: "microsandbox", Profile.ID, Dockerfile: {...}}` 与未变的 `ExecutionContext`（`ExecutionRunnerID`/`ExecutionPool`/`ExecutionPinned`） | FR-005 不把选中解释为机器就绪；FR-006 未接入时底层 `createDriverSandbox`/对话进程启动对 `microsandbox` 返回不支持错误（fail-closed），绝不映射成 native/local/docker 执行 | `internal/engine/run_environment.go`（`resolveSandbox`、`resolvedSandboxSnapshot`）、`internal/runtime/sandbox_manager.go` |

### 分层与代码落点

| 层或模块 | 本次职责 | 代码位置 |
| --- | --- | --- |
| 领域层 `domain` | 不改代码；直接复用 `SandboxDriverMicrosandbox`、`NativeSandboxDriver`、`ConversationSandboxDriver`、`ValidateSandboxAssets` | `internal/domain/assets.go`、`internal/domain/sandbox_selection.go`、`internal/domain/assistant_preferences.go` |
| 仓储层 `repo` | 不改代码；复用 `CatalogRepo.ConversationSandbox`/`ConversationSandboxes`（内建可见性、Dockerfile 与 `ValidateSandboxAssets` 复核）与 `AssistantRepo.AssistantPreferences` | `internal/repo/conversation_sandbox.go`、`internal/repo/assistant_preferences.go` |
| 引擎层 `engine` — LOOP 选型 | **修改** `selectSOPSandbox` 的 `supported`、`bind` 闭包：Microsandbox 独立于 native 判断，保留原机器/池范围不换机；其余逻辑不变 | `internal/engine/sop_sandbox.go` |
| 引擎层 `engine` — 自动分配与机器池 | **修改** `candidateSupportsSandbox`（Microsandbox 返回 true）与 `bindPoolRunner` 过滤条件（收紧为 `domain.NativeSandboxDriver`） | `internal/engine/runner_auto_assign.go`、`internal/engine/cloud_pool.go` |
| HTTP 层 `httpapi` | 不改生产代码；复用 `workbench_workspace_open`、4 个运行/预检/派发路由与 `selectSOPSandbox` 模型回调 | `internal/httpapi/assistant_workspace_open.go`、`internal/httpapi/runs.go`、`internal/httpapi/issue_routes.go`、`internal/httpapi/assistant_sop_sandbox.go` |
| 前端 `web/`、`chatbot/` | 零改动；手动选项与偏好入口已由 FR-001/002/003 提供（NFR-004 回归通过既有 `webtest` 验证） | 既有 `webtest/tests/microsandbox-selection.test.mjs`、`webtest/tests/sop-sandbox-selection.test.mjs` |
| 单测（engine 包内新增文件，便于测试未导出函数） | 新增 Microsandbox 自动选型、仓库首选、自动分配/机器池、预检与快照的单元测试 | 新增 `internal/engine/sop_sandbox_microsandbox_test.go`（可包含 `prepareAutoAssign`/`bindPoolRunner` 用例，或另建 `runner_auto_assign_microsandbox_test.go`）；扩展 `internal/engine/run_preflight_test.go` |
| 单测（httpapi 包） | 新增对话 `workbench_workspace_open` 选型/权限/默认/复用、定时任务身份与偏好范围、4 个 HTTP 接口与模型候选脱敏测试 | 新增 `internal/httpapi/assistant_microsandbox_auto_select_test.go`；复用 `sandbox_selection_http_test.go` 的 `newSelFixture` 与 `assistant_workspace_open_test.go` 的网关构造模式 |
| 运行时层 `runtime` | 不改代码；保留对 `microsandbox` 的 fail-closed 拒绝作为 FR-006/007/008 接入前的安全底线，并可加/跑契约断言确认其未被改成 native | `internal/runtime/sandbox_manager.go`、`internal/runtime/conversation_process.go` |

### 关键验证场景的具体测试设计（避免验证盲区）

1. **构造 Microsandbox 资产测试数据**：合法 Microsandbox 必须有非空且语法合法的 `Dockerfile`（例如 `FROM alpine:3.20` 或带 JDK 21 描述 `FROM eclipse-temurin:21-jdk` 的 content，`Toolchain: "JDK 21"`），`Privileged=false`、`ReadOnlyRootFS=false`。通过 `store.PutSandbox` 写入时即走 FR-001 校验；构造“无 Dockerfile 或越权脏数据”时使用测试 SQL 直写（参考 `assistant_microsandbox_test.go` 的做法），验证 `ConversationSandboxes` 与 `ConversationSandbox` 拒绝。
2. **切换 4 种就绪状态而不改变排序/资格（AC-06）**：用同一组资产与任务，仅修改关联 Runner 的 `Runner.Microsandbox`（`Ready`/`CheckedAt`/`OnlineSeq` 或缺失状态）与 `NativeSandboxAvailable`，分别调用对话 `conversationSandboxChoices`、LOOP `selectSOPSandbox`（`SelectSOPSandbox` 固定返回目标 ID 或返回空测兜底）、`selectSOPSandboxForTargets`。断言候选 ID 列表与顺序完全一致。确保不构造会触发真实 SSH 探测的路径。
3. **对话选择不依赖真 Docker/MSB 进程启动（AC-01/02/05/12/14/19/20/22）**：
   - 构造 `agentToolGateway{deps: h.deps}` 与 `AgentToolSession{UserID, ChatOwnerID, ChatSessionID, ProjectID, ...}`（参照 `assistant_workspace_open_test.go` 中不依赖 `AGENTFLOW_TEST_DOCKER` 的测试）。对会话调用 `repo.SetAssistantSessionWorkspaceRun` 或先准备一个可复用的已有 `Run` 时，直接断言 `reuse` 分支不新建运行。
   - 新开工作区场景：直接调用 `bindConversationWorkspace(ctx, s, choice)`（其内部 `startConversationWorkspace` → `StartConversationWorkspace` 只落库 `waiting` 工作区记录并冻结 `SandboxSnapshot`，不启动容器/VM），断言返回的 `bound.Run.WorkflowSnapshot.SandboxProfileID`、`SandboxSnapshot.Profile.Driver` 与 `bound.Created/Reused`。若测试 `openConversationWorkspace` 完整函数，需预判后续 `workbench_workspace_tree` 会因底层运行时未实现 microsandbox 而失败并回滚——因此 AC 证据以 `bindConversationWorkspace` 前后的绑定记录与 `RunState` 快照为准，并在测试注释说明 VM 启动属 FR-007/008。
   - 会话显式环境 `s.SandboxProfileID`：写入会话 `SandboxProfileID`（或 `AgentToolSession.SandboxProfileID`），偏好设为不同值，验证 AC-12 对话侧保留显式绑定且不调偏好默认。
4. **AC-14 选型期间失效**：在 `e.SelectSOPSandbox` 回调内部执行 `store.DeleteSandbox(msb.ID)` 或把资产改为不共享且非本项目（`store.PutSandbox` 改 `Shared=false, ProjectID=other`）后返回 `msb.ID`。断言 `selectSOPSandbox` 不把 `msb.ID` 写入 `profile.ID`（走兜底或报无可用沙箱），且 LOOP 运行 `WorkflowSnapshot` 不含该失效 ID；对话侧在调用 `bindConversationWorkspace` 前删除或改共享该资产，断言返回错误且无新工作区 Run 创建。越权测试直接让模型回调返回他项目私有未共享沙箱 ID，断言该 ID 不在 `choices` 且不被接受。
5. **AC-04 定时任务身份与范围**：`assistant_tasks.go` 无字段改动，但须证明“沿用保存人偏好与所属对话范围、不读他人偏好”。测试方法：创建用户 U1（保存人，`WorkspaceDriver="microsandbox"`）和 U2（项目 Owner 或另一成员，`WorkspaceDriver="docker"`），保存一条 `assistantTask{UserID: U1.ID, ProjectID: proj}`（及一条 `ProjectID=""` 个人任务）。不跑真实 LLM CLI，而是按 `executeAssistantTask`/`tickAssistantTasks` 构造会话与 `AgentToolSession` 的相同身份来源（`UserID: task.UserID`、`ProjectID: task.ProjectID`），并断言 `executeAssistantTask` 代码路径中会话/`AgentToolSession` 的 `UserID` 确为 `task.UserID`（可通过 `listDueAssistantTasks` → 加载 `repo.User(item.UserID)` 及构造的 `AgentToolSession` 调 `conversationSandboxChoices`/`bindConversationWorkspace` 验证返回的是 U1 的 Microsandbox 偏好与对应项目/共享范围）。在测试报告中如实记录“验证了保存人身份与候选/偏好传递，未触发外部真实模型 CLI”。
6. **AC-18 选择依据与快照核对**：LOOP 自动选型断言 `run.WorkflowSnapshot.SandboxProfileID == msb.ID`、`run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver == "microsandbox"`、`SandboxSnapshot.Dockerfile.Content` 与资产一致，并从 `repo` 运行事件中查到 `domain.RunEventSandboxSelected` 且文案包含依据（如 `"Agent 选择沙箱"` 或 `"使用仓库首选沙箱"`）和 `msb.ID`；对话工作区断言 `SandboxSnapshot` 与 `SandboxProfileID` 一致、`Kind == RunKindWorkspace`（对话工作区不发 `sandbox.selected` 事件，以快照与 `workspace.created` 记录为准）。不启动 VM（在 `workspace` 或引擎 `ConfigureExecution(..., executeRuns=false)` 下启动不会跑真实节点；若跑 LOOP 非 workspace 且无执行器授权/会进入执行，可在选型断言后直接 `Cancel`/清理，或设置控制面不领取执行的条件，重点断言启动返回时的持久化记录）。

### 非功能需求设计

| 需求 ID | 质量目标 | 设计响应 | 验证方式 |
| --- | --- | --- | --- |
| NFR-001（性能） | 保留 LOOP 模型调用条件与 15s 超时；不新增选型模型请求；预检与候选生成不做实时 MSB 探测、不增加 Docker 探测 | 不改 `if !preflight && len(choices) > 1 && e.SelectSOPSandbox != nil` 与 `context.WithTimeout(ctx, 15*time.Second)`；首选直选、唯一候选、无候选、预检分支天然绕过模型；Microsandbox 分支不调用任何 `MicrosandboxEffectiveReady`/SSH/`runtime.DockerReady()` 新路径（`DockerReady` 仅在原 Docker local 分支按原频率执行） | 单测统计 `e.SelectSOPSandbox` 调用次数：预检（含 autoAssign）=0、首选=0、唯一候选=0、无候选=0、多候选实际启动=1；用返回超时的阻塞 mock（监听 `ctx.Done()`）断言约 15s（或测试环境短超时上下文取消）内回退兜底；代码走查确认无新探测调用 |
| NFR-002（安全与隐私） | 服务端独立校验权限；最小授权元数据；禁止泄露 env/凭据/Dockerfile 正文/构建上下文；拒绝候选外或失效 ID | 对话与 LOOP 均通过 `ConversationSandboxes(projectID)` 过滤、`ConversationSandbox(projectID, id)` 在使用前实时重查可见性与资产有效性；LOOP 首选额外拒绝 `Privileged`；`SOPSandboxCandidate` 结构不含敏感字段，`sopSandboxSelectionPrompt` 沿用 `redactSOPHelperText`；`workspaceOpenDescriptorFor` 只输出 ID、名称（截断 80 rune）、驱动标签和 `Toolchain`（不含 `Environment`/Dockerfile） | 单测构造含 `SECRET` 的 `Environment`、带私密串的 Dockerfile 正文与 `Files`，捕获 `SelectSOPSandbox` 收到的 `SOPSandboxSelection` 及 `sopSandboxSelectionPrompt` 输出，断言不含这些敏感子串；越权私有 ID、候选外 ID、选型中取消共享/删除 ID 用例断言均不被写入实例 |
| NFR-003（可用性与可靠性） | 保留模型无结果兜底；禁止准入失败后静默降级；选型成功≠启动成功；FR-006 未接入不绕过安全限制；显式/已选中环境不被替换 | 完整保留 rank 0~3 兜底与首选错误即停止语义；显式绑定走非自动分支，已冻结快照复用走 `reuse`；不改 `createDriverSandbox` 和对话进程驱动的支持白名单，确保 Microsandbox 在运行层 fail-closed 报错，绝不降级为 native/local/docker 执行 | 模型不可用（`SelectSOPSandbox=nil` 或返回 `""`）、超时、候选外 ID 三组用例断言兜底顺序一致；断言 `ResolveSandboxDriver("microsandbox", "linux")` 原样返回 `"microsandbox"` 且 `runtime` 沙箱构造对 `"microsandbox"` 返回错误而非成功创建 native/local 沙箱；复用与显式绑定用例断言不改选 |
| NFR-004（兼容性与验收边界） | 保留页面、配置字段、手动选项、工具链匹配、复用与切换时机；Docker/native 回归一致且不新增 Docker 探测；AC-01～22 独立验收、AC-23/24 单独标记 | 前端零改动、API schema 零改动、DB 零迁移；Docker/native 分支逻辑逐字保留（`supported` Docker 分支不变、native `default` 分支不变、`bind` 仅对 `NativeSandboxDriver` 生效、`candidateSupportsSandbox` native/docker 原样）；验收报告模板按 AC-01～AC-24 单列证据与状态 | 运行既有 `internal/engine`（`sop_sandbox_test.go`、`runner_auto_assign_test.go`、`run_preflight_test.go` 等）、`internal/httpapi`、`internal/repo` 测试及 `webtest` 相关沙箱测试；逐项填写 AC-01～AC-22 证据，AC-23/AC-24 标“待 FR-006 联调验证” |

## 需求追踪与实施约束

### 需求追踪与验证

#### FR / NFR 需求追踪

| 需求 ID | 设计位置 | 验证方式 | 状态 |
| --- | --- | --- | --- |
| FR-005-01（候选资格、驱动识别、权限与有效性） | `supported`/`candidateSupportsSandbox` Microsandbox 分支；复用 `validateConversationSandbox` 与 `ConversationSandbox` 复核（见“代码级改动明细”“领域模型与不变量”） | AC-03、AC-06、AC-14 单测 + 现有 `conversation_sandbox_test.go` 回归 | 已覆盖（待实现与测试） |
| FR-005-02（对话自动选型、偏好、复用、定时任务） | FR-003 已有链路 + `bindConversationWorkspace`/`startConversationWorkspace` 选型冻结；D5 与“关键验证场景的具体测试设计”1–3、5 | AC-01、AC-02、AC-04、AC-05、AC-19、AC-20、AC-22（对话侧）测试 | 已覆盖（复用 FR-003，待测试取证） |
| FR-005-03（LOOP 自动选型与优先级） | `sop_sandbox.go` 闭包修改、`runner_auto_assign.go` 与 `cloud_pool.go` 修改；`selectSOPSandboxForTargets` 不变 | AC-06、AC-07、AC-08、AC-09、AC-10、AC-11、AC-15、AC-16、AC-21、AC-22（LOOP 侧）测试 | 已覆盖（待实现与测试） |
| FR-005-04（预检、显式绑定、准入交接与快照） | 预检 `preflight=true` 路径、固定沙箱 `default` 分支、`wf.SandboxSnapshot`/`RunEventSandboxSelected`、fail-closed 运行时边界 | AC-12、AC-13、AC-17、AC-18、AC-19 测试；AC-23、AC-24 联调待验证 | 已覆盖 FR-005 范围；AC-23/24 待 FR-006 联调 |
| NFR-001 | 非功能需求设计 NFR-001；`selectSOPSandboxForTargets` 未改超时与调用条件 | 模型调用次数统计与超时回退单测 | 已覆盖 |
| NFR-002 | 非功能需求设计 NFR-002；最小候选结构与服务端复核 | prompt 脱敏断言、越权/候选外/失效 ID 测试 | 已覆盖 |
| NFR-003 | 非功能需求设计 NFR-003；D6 fail-closed 边界 | 兜底用例 + 快照驱动断言 + 运行时拒绝 microsandbox 断言 | 已覆盖 |
| NFR-004 | 非功能需求设计 NFR-004；前端/DB/API 零变更 | 既有 Go 回归测试与 `webtest` 沙箱用例；逐项 AC 证据表 | 已覆盖（AC-23/24 按边界延后联调） |

#### AC-01～AC-24 独立验收矩阵（供测试报告逐项登记证据）

> 执行原则：AC-01～AC-22 由 FR-005 独立验证并逐条给出测试名/结果/证据；因环境缺失或需真实外部模型而未跑通的项如实标“受阻/未执行”，不得用模拟结果冒称端到端通过。AC-23、AC-24 在本期缺少 FR-006 联调条件时固定标记“待验证（FR-006 联调）”。

| AC | 归属 | 场景要点 | 验证方法与断言要点 | 设计状态 |
| --- | --- | --- | --- | --- |
| AC-01 | 对话 | 偏好 Microsandbox + 任务需 JDK 21 | 建 `Toolchain="JDK 21"` 的合法 Microsandbox，设 `WorkspaceDriver="microsandbox"`；断言 `conversationSandboxChoices` 首项为该类型、`preferred` 非空，`workspaceOpenDescriptorFor` 含该 ID、`microsandbox` 与 `JDK 21`；`bindConversationWorkspace`（Agent 传该 ID 或空 ID 走默认）返回 `driver="microsandbox"` | 已覆盖 |
| AC-02 | 对话 | 绑定机 MSB 未就绪，偏好 Microsandbox，有匹配资产和 Docker、无复用工作区，Agent 不传 ID | 将对话执行 Runner 设为 `NativeSandboxAvailable=false` 且 `Microsandbox` 未就绪/缺失；`bindConversationWorkspace(choice={})` 选中 Microsandbox 默认而非 Docker，偏好表 `WorkspaceDriver` 仍为 `microsandbox` | 已覆盖 |
| AC-03 | 对话 | 项目/个人对话资产授权范围 | 混合本项目私有、本项目共享（他项目）、他项目私有 MSB：项目对话 `ConversationSandboxes(proj)` 与 `workspaceOpenDescriptorFor` 只含前两类；个人对话（`ProjectID=""`）只含共享项；对他项目私有 ID 直接调 `bindConversationWorkspace`/`ConversationSandbox` 报错且不建实例 | 已覆盖 |
| AC-04 | 对话/定时 | `/api/assistant/tasks` 沿用保存人偏好、权限、所属对话范围 | 按“关键验证场景 5”构造保存人 U1 偏好 MSB、他人偏好 Docker；以 `task.UserID`/`task.ProjectID` 驱动 `AgentToolSession` 验证项目任务可见本项目+共享、个人任务仅共享、命中 U1 偏好；断言未新增任务字段（请求/存储结构未变） | 已覆盖（外部 LLM 调用部分如未跑需注明） |
| AC-05 | 对话 | 偏好 Microsandbox，但只有 Docker 有任务必需工具链 | 偏好设为 microsandbox，Microsandbox 候选 toolchain 为其他或 Agent 在工具链匹配后返回可用 Docker ID；`bindConversationWorkspace` 接受该 Docker，DB 中 `WorkspaceDriver` 不变 | 已覆盖 |
| AC-06 | 共用 | 仅切换就绪/未就绪/缺失/过期，候选与排序不变 | 在对话 `conversationSandboxChoices` 与 LOOP `selectSOPSandbox`（模型返回固定 ID 及空返回兜底两组）下切换 Runner Microsandbox 状态，候选集合与顺序深比较相等；候选/选中结果 `Driver == "microsandbox"` 且不经过 `SupportsNativeSandbox` | 已覆盖 |
| AC-07 | LOOP | 无仓库首选、多候选、责任人个人偏好 Docker，模型按工具链选 Microsandbox | 设责任人 `WorkspaceDriver="docker"`，LOOP 无仓库首选；mock `SelectSOPSandbox` 断言候选含目标 MSB 且选择它；结果 `profile.ID == msb.ID`、`source` 含 `Agent 选择沙箱`，个人偏好未参与 | 已覆盖 |
| AC-08 | LOOP | 指定机器通用前提满足但 MSB 未就绪 | 通过 `applyWorkflowRunnerBinding` 前置条件或 `ExecutionRunnerID` + `ExecutionPinned` 绑定机器（Runner 在线、`SupportsNativeSandbox` 为 false、MSB 未就绪）；选中 MSB 后断言 `profile.ID == msb.ID` 且 `ec.ExecutionRunnerID` 未变、未改选 Docker；`run_start.go` native 专属报错分支不触发 | 已覆盖 |
| AC-09 | LOOP | 自动分配 / 机器池有通用合格机器但均未就绪 | 调用 `prepareAutoAssign`（`ExecutionPoolProjectAuto`）与云端池 `selectSOPSandbox`/`bindPoolRunner`（池内 Runner 均无 native 支持或 MSB 未就绪）：自动分配返回 MSB profile 且 `compatible` 保留所有通用合格候选；`bindPoolRunner` 不在 native `compatible` 上空等超时（在池有在线合格机时可完成绑定，不修改 profile） | 已覆盖 |
| AC-10 | LOOP | 多仓库非空首选一致指向同一有效 MSB，另一仓库首选为空 | 两个关联仓库 `PreferredSandboxID` 同为 `msb.ID`，第三个为空；分别置 `msb` 关联机器 MSB 就绪与未就绪调 `selectSOPSandbox`；两次均返回 `msb.ID`、依据 `"使用仓库首选沙箱 ..."`，且 `SelectSOPSandbox` 调用次数为 0 | 已覆盖 |
| AC-11 | LOOP | 仓库首选已删除、配置无效或无权访问 | 分别构造首选资产删除、直写无 Dockerfile/非法配置、改为不可见他项目私有（非共享）三种场景；断言 `selectSOPSandbox` 与预检 `Blocker` 返回首选不可用错误并停止，`SelectSOPSandbox` 未调用，无新运行 | 已覆盖 |
| AC-12 | 共用 | 显式指定有效 MSB（对话显式 `sandboxProfileId` / 会话设置，LOOP `AutoSelectSandbox=false` + `SandboxProfileID`），另有不同偏好/仓库首选 | 对话：`s.SandboxProfileID=msb.ID` 且偏好 docker，验证保留 `msb.ID`；LOOP：固定 `SandboxProfileID=msb.ID`、仓库首选另一沙箱，启动与预检均走固定分支，不调 `SelectSOPSandbox`、不读仓库首选，快照为 MSB；切换绑定机未就绪仍保留 | 已覆盖 |
| AC-13 | LOOP | 预检与启动之间 MSB 就绪状态变化 | 先调 `PreflightSOPDefinition`/`PreflightSOPRun`（`SelectSOPSandbox` 计数器保持 0，无 Run 落库，候选不因未就绪剔除），随后修改 Runner MSB 状态再调启动选型（`preflight=false`）；断言两阶段候选都未因就绪状态删除，预检结果不被锁定，启动独立选型 | 已覆盖 |
| AC-14 | 共用 | 越权 ID、候选外 ID，或选型期间删除/撤销共享 | 按“关键验证场景 4”实现 4 个子用例；断言无效 ID 绝不写入 `profile` 与新 Run/工作区快照；对话返回错误或按原规则处理，LOOP 走原兜底或报无可用沙箱错误 | 已覆盖 |
| AC-15 | LOOP | 无首选且仅一个合法 MSB → 直选不调模型；无任何有效候选 → 报错不调模型 | 分支一：候选集中只有 1 个 MSB（可通过 `supported` 后其余资产不满足通用条件或构造仅 1 个可见资产的隔离项目/环境使 Docker 不可用，注意内置 `generic-docker` 在 `ConversationSandboxes` 中始终存在且 shared——因此需仔细构造：让 `choices` 长度为 1 的场景需使用无项目/特殊可见性配置或直接单测 `selectSOPSandboxForTargets` 注入仅含 1 项的候选环境；若通用环境下 `generic-docker` 恒在导致 `len(choices)>=2`，应通过直接调用 `selectSOPSandboxForTargets` 时让 `supported` 仅放行该 MSB 的单测用例精确覆盖“唯一候选”分支，并在报告中写明覆盖方式）；分支二：`supported` 全 false 时断言返回 `当前项目和执行机器没有可用的 LOOP 沙箱` 且模型调用 0 次 | 已覆盖 |
| AC-16 | LOOP | 模型不可用/超时/空返回/候选外 ID 时的默认顺序 | 构造工作区沙箱（或 `workspaceSandboxID` 参数）、内置 Docker、本项目另一个 MSB、他项目共享 MSB，断言四种无效模型场景下依次选中 rank 0→1→2→3，同级按 ID 字典序；另将某低优先级共享 MSB 设为“已就绪”、内置 Docker 不可用或位置不变，证明就绪本身不改变 rank | 已覆盖 |
| AC-17 | 共用 | Docker 与 native 回归一致、不新增 Docker 探测 | 跑既有全部引擎选型/auto-assign/preflight 与 httpapi 沙箱测试；新增对比用例断言相同 Docker/native 输入下修改前后 `selectSOPSandbox`（含云端池换绑用例 `TestAutomaticSOPSandboxUsesCompatibleCloudRunner`）输出一致；无新增 `DockerReady()` 调用 | 已覆盖 |
| AC-18 | 共用 | 交给准入的 ID/驱动正确，允许创建实例后记录与快照一致，可核对依据 | LOOP 断言 `Run.WorkflowSnapshot.SandboxProfileID`、`SandboxSnapshot.Profile.Driver=="microsandbox"`、`RunEventSandboxSelected` 文案与依据；对话工作区断言 `RunState` 的 `SandboxSnapshot`（Driver、ID、Dockerfile）与选中一致，不误标 Docker/native | 已覆盖 |
| AC-19 | 对话 | 无个人偏好、机器 MSB 未就绪，Agent 主动选中合法 MSB | `WorkspaceDriver=""`，Agent 在 `bindConversationWorkspace` 传 `choice.SandboxID=msb.ID`；断言选中且 `Run` 快照保留 `msb.ID` 与 `microsandbox` 供下游准入 | 已覆盖 |
| AC-20 | 对话 | 有可复用工作区，修改个人偏好后普通问答不建新工作区，复用保留冻结配置 | 先建 MSB-A 工作区，改偏好为 docker 或其他；普通问答路径（无 `workbench_workspace_open`）不新增 Run；随后 `bindConversationWorkspace` 不传不同 ID（`wanted==""`）复用原 `s.workspaceRunID`，断言未新建运行、`SandboxSnapshot` 与冻结配置不变（含 Dockerfile 与环境变量深拷贝未被源资产修改污染） | 已覆盖 |
| AC-21 | LOOP | 多仓库不同非空首选冲突 | 两个仓库分别设 `msb1.ID` 与 `docker2.ID`；调用 `selectSOPSandbox`/预检，断言返回含 `所选仓库的首选沙箱不同` 与提示明确指定/统一首选的错误，`SelectSOPSandbox` 未调用，不由模型裁决 | 已覆盖 |
| AC-22 | 共用 | 无显式绑定/首选/复用/有效偏好/工具链匹配且内置 Docker 可用 → 默认 Docker | 对话：无偏好时 `conversationSandboxChoices` 返回默认 `""`，`bindConversationWorkspace` 空参最终 `ResolveConversationSandbox` 解析到 `DefaultSandboxProfileID`；LOOP：模型返回空/无有效选择时 rank 1 `DefaultSandboxProfileID` 在内置 Docker 可用且非工作区沙箱场景下被选中；已选中 MSB 不被默认 Docker 覆盖 | 已覆盖 |
| AC-23 | FR-006 联调 | 选中后目标机/调度范围无兼容就绪 MSB，即使 Docker 可用也由 FR-006 拦截说明原因，不换 Docker/不按 native/不改配置 | FR-006 接入后联调验证启动准入拦截与错误说明，核对偏好/仓库配置/已有工作区未被修改。FR-005 阶段只保证选中结果不被篡改及运行时 fail-closed | **待验证（FR-006 联调）** |
| AC-24 | FR-006 联调 | 选型未就绪、准入恢复就绪且其他条件满足，FR-006 放行且保留所选环境；指定机器不跨机，自动分配仅匹配授权兼容机 | FR-006 接入后联调验证最新状态准入与机器范围匹配 | **待验证（FR-006 联调）** |

> AC-15 补充说明（实现测试时注意的细节）：因为 `generic-docker` 是共享且合法的内置沙箱，`repo.ConversationSandboxes(projectID)` 在正常项目下通常至少包含内置 Docker。实现 AC-15“唯一候选”单测时，推荐在 `selectSOPSandboxForTargets` 层用 `supported` 闭包只放行目标 Microsandbox（`profile.ID == msbID`），这样 `choices` 经 `supported` 过滤后精确剩 1 个候选，可直接、确定性地断言“不调模型 + 返回唯一候选 + 文案含唯一可用沙箱”；另补一个端到端场景（例如绑定本地环境无 Docker 且只有 1 个可见 MSB，或只验证候选资格/首选路径）辅助说明。AC-16 同理可通过 `selectSOPSandboxForTargets` 直接注入可控 `supported` 精确控制 `choices` 规模，同时用 `selectSOPSandbox` 集成用例覆盖真实可见性过滤。

### 实施约束

1. **基线同步前置（强制第一步）**：当前 `LoopForge` 检出在 `feature/requirement-9-20261230-1039`（HEAD `babb1887`），落后最新 `origin/dev`（`b5bc9e8c`）且无自有提交。实现前必须执行 `git fetch origin` 并核对 `origin/dev` 最新 HEAD；若仍为 `b5bc9e8c`（或其后继且仍包含 FR-003），执行 `git merge --ff-only origin/dev`（若远端 `dev` 又前进且有他人提交，直接 `git merge origin/dev` 并解决冲突，禁止强推覆盖他人改动，冲突时优先保留 FR-003 的对话与偏好代码）。**切勿在未同步的分支上重复实现 FR-003 的 `conversationSandboxKind`/`validateConversationSandbox`/偏好合法值。**
2. **任务拆分顺序约束**（供下游 `plan.md` 编排参考，本设计不展开任务清单）：
   - 步骤 A（前置同步与回归基线确认）：快进分支到 `origin/dev`，运行 `go build ./...` 及既有 `go test ./internal/engine/ ./internal/repo/ ./internal/httpapi/`（记录基线中因环境缺失已 skip 的用例）。
   - 步骤 B（LOOP 三处引擎修正，无相互代码冲突但同属引擎层，宜在同一小步完成）：修改 `sop_sandbox.go`、`runner_auto_assign.go`、`cloud_pool.go`，随即运行既有引擎沙箱/自动分配/池测试确认无回归（尤其 `TestAutomaticSOPSandboxUsesCompatibleCloudRunner`、`TestAutoAssignFreezesAutomaticSandboxAndSkipsIncompatibleHead` 必须原样通过）。
   - 步骤 C（新增测试与 AC 取证）：新增 `internal/engine/sop_sandbox_microsandbox_test.go`（含 auto-assign 与池绑定用例）及 `internal/httpapi/assistant_microsandbox_auto_select_test.go`（复用 `newSelFixture` 等既有 fixture），覆盖 AC-01～AC-22 与 NFR-001～004；前端零改动，运行既有 `webtest` 沙箱相关用例做回归佐证。
   - 步骤 D（独立评审、真实验证、验收报告与 PR）：逐项记录 AC-01～AC-22 通过证据或受阻说明；AC-23/AC-24 标“待 FR-006 联调验证”；向 `dev` 发起 PR，不自动合并。
3. **架构规则约束（`LoopForge/AGENTS.md`）**：不在 `Store` 上新增方法；不往 HTTP handler struct 挂新领域方法（本设计本就不改 HTTP handler）；不新增迁移/seed/`ensureXxx` 自愈逻辑；不引入跨层循环依赖（`engine` 继续只依赖 `domain`/`repo`/`runtime`，不 import `httpapi`）。
4. **不覆盖上游改动**：`repo.ConversationSandbox`/`validateConversationSandbox`、`conversationSandboxChoices`、`workspaceSandboxGuide`、`assistant_preferences.go` 均为 FR-003 已合入代码，本需求只读复用；如核对发现最新 `origin/dev` 又被其他 PR 修改，按最小差异合并，禁止回退 FR-003 行为（个人对话手动指定返回 403 的 `personalSandboxForbiddenMessage` 规则也属于 FR-003 已上线约束，不能因 Agent 自动选型而放开个人对话手动 `PUT` 沙箱绑定）。
5. **测试真实性约束**：单测中的模型 mock（`e.SelectSOPSandbox`）仅用于验证选择规则与超时/回退契约；验收报告需区分“规则级 mock 模型验证”与“真实模型调用验证”，若环境无可用模型凭据则明确记录真实模型调用未执行/受阻项，不伪造调用记录。沙箱 VM 启动属 FR-007/008，不在本期验收前提内；对 AC-23/AC-24 严禁以“选型成功”或“运行时 fail-closed 报错”冒充 FR-006 联调通过。
