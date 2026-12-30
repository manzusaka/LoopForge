# Implementation Record — FR-005 对话与 LOOP 的 Agent 自动选型支持 Microsandbox

- 平台工作项：`loop-forge-fr-005-microsandbox-auto-selection`
- 工作分支：`feature/requirement-9-20261230-1039`（PR 目标分支：`dev`）
- 权威需求：`FR-005-Microsandbox-v0.3.md` 与工作区 `docs/spec/requirement.md`（SHA-256 `9f11ad55…2e571`），设计 `docs/spec/design.md`（SHA-256 `ada974c9…42e9f0`），计划 `docs/spec/plan.md`（SHA-256 `c9655a77…17ceb`），两份人工审批均已通过。

## implement

- review fixed point: `b5bc9e8cd0b2fc8c99fc8904890739835e3de9f1`（同步后 `origin/dev` / 首次实现提交前的 HEAD）
- commit: `f3f605b48e2ef4e4a3d016d3d5801d3b7851b768`（评审修复后的最终实现提交；初版实现提交 `4a0844df9cfd328c14322c6e6ad1cfbec75fb5cf`；本记录汇总以随后的 `docs(fr-005)` 文档提交落库）
- code-review: pass（Standards / Spec 双轴并行独立评审已完成：生产代码无必须修复项；测试证据与结构 findings 已全部修复并复测通过，审查只跑一轮）

### 基线与依赖合入核查（计划 1.1 / 1.2）

- 任务书记载“FR-003 PR #10 平台显示 opened”，实测 `git fetch origin --prune` 后 `origin/dev = b5bc9e8cd0b2fc8c99fc8904890739835e3de9f1`，PR #10（`b5bc9e8c`）**已合入**，包含 `945d1a59 feat(fr-003)`、`676dbc09 fix(fr-003)`、`16328f4b docs(fr-003)`。平台状态显示滞后，不重复开发 FR-003。
- 上游依赖：FR-001（PR #6，merge `174821ce`）、FR-002（PR #7，merge `aa409081`）、FR-004/FR-004-A（PR #9，`0391ea90`）、FR-003（PR #10，`b5bc9e8c`）均已包含在 `origin/dev`。
- 本地分支原在 `babb1887`，无自有提交、工作树干净，`git merge --ff-only origin/dev` 纯快进到 `b5bc9e8c`（未强推）。
- 源码核查确认 FR-003 已提供：`conversationSandboxKind`、`conversationSandboxChoices`、`workspaceSandboxGuide`、`workspaceOpenDescriptorFor`、`bindConversationWorkspace`、`validateConversationSandbox` 放行 microsandbox、`ValidAssistantWorkspaceDriver` 支持 `microsandbox`。本次对话侧生产代码零改动。
- 环境构建前置：`go build ./...` 最初因缺少 `web/native-chat`（go:embed 目标）失败；执行 `npm --prefix chatbot ci --include=dev --no-audit --no-fund` 与 `npm --prefix chatbot run build` 生成嵌入资源后构建通过。前端源码零改动。
- 基线测试（`b5bc9e8c` 未改生产代码）：`go build ./...` 通过；`go test ./internal/engine/ ./internal/repo/ ./internal/httpapi/` 中 `repo` 通过（29.8s），`engine` 与 `httpapi` 有 3 个既有失败，共 115 个测试/子测试 SKIP（主要为 MySQL DSN 未配置、`AGENTFLOW_TEST_DOCKER!=1`、native 环境门控）：
  - `internal/engine`: `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`（环境 git `index.lock` 冲突：exit 128 无法创建 index.lock）
  - `internal/httpapi`: `TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands`（浏览器运行环境受限）
- 本机 `internal/runtime`（本次零改动）中 `TestProjectAgentGitIndexLockWaitStopsOnCancel` 同样因环境 git index.lock 行为失败；`TestCreateDriverSandboxMicrosandboxNotImplemented` 与 `TestOpenRemoteSandboxRejectsUnknownDriver` 单独执行通过。

### 测试边界复述

- LOOP 自动选型：包内 `selectSOPSandbox` / `selectSOPSandboxForTargets`（驱动识别、仓库首选、rank 0~3、15s 超时、落库前实时重查），以及 `prepareAutoAssign`（自动分配候选机器集合）与 `bindPoolRunner`（云端池机器绑定）。
- 对话工作区：不触发 VM 启动的 `conversationSandboxChoices`、`workspaceOpenDescriptorFor`、`bindConversationWorkspace`（生成 `waiting` 状态 `RunKindWorkspace` 记录与冻结快照；VM 构建/启动属 FR-007/008，本期底层对 `microsandbox` 保持 fail-closed）。
- HTTP 契约：`POST /api/runs`、`POST /api/runs/preflight`、`POST /api/issues/:id/dispatch`、`POST /api/issues/:id/dispatch-preflight` 与 `sopSandboxSelectionPrompt` 脱敏；运行时 fail-closed 通过 `runtime.OpenRemoteSandbox` 公开边界断言。
- 覆盖限制：AC-15“唯一候选”在 `selectSOPSandboxForTargets` 层用 `supported` 闭包精确放行单个 MSB 注入覆盖（因内置共享 `generic-docker` 恒在 `ConversationSandboxes` 中，端到端正常项目至少存在 2 个候选）。模型选型回调使用规则级 mock 验证；环境未使用真实外部模型凭据发起 LLM 选型。

### 迭代过程

- 基线同步与回归对照（1.1–1.2）：快进 `babb1887..b5bc9e8c`；`go build ./...` 通过；记录 3 个既有失败与 115 项 skip 基线。
- Slice A — LOOP `selectSOPSandbox` 驱动识别与池绑定不换机（2.1、AC-06/07/08/10/11/12/13/14/15/16/18/21/22、NFR-001/002/003）：
  - RED：未改生产代码时 `go test ./internal/engine/ -run 'TestSOPSandboxMicrosandbox' -count=1` 失败 —— MSB 候选被 `nativeAvailable` 滤掉导致模型只收到 Docker、仓库首选报 `当前执行机器或项目无法使用仓库首选沙箱`、预检同样报错（其中 AC-15/16 注入闭包的测试逻辑修正后亦对齐验证）。
  - GREEN：修改 `internal/engine/sop_sandbox.go` 的 `supported`（增加 `SandboxDriverMicrosandbox` 分支返回 `!profile.Privileged`，Docker 分支与 native `default` 保持原样）和 `bind`（仅 `poolLabel == "" || !domain.NativeSandboxDriver(profile.Driver)` 时直接 `true` 不换绑机器）。`selectSOPSandboxForTargets` 主体零改动。
  - 验证：`go test ./internal/engine/ -run 'TestSOPSandboxMicrosandbox' -count=1` 通过；`go build ./...` 与 `go test ./internal/engine/ -run 'TestAutomaticSOPSandbox|TestAutoAssign|TestCloudPool|TestPool|TestPreflight|TestSOP' -count=1` 通过（含 `TestAutomaticSOPSandboxUsesCompatibleCloudRunner`）。
- Slice B — 自动分配通用机器候选不被 native 误判过滤（2.2、AC-09 自动分配）：
  - RED：新增 `TestPrepareAutoAssignMicrosandboxUnreadyKeepsGeneralCandidates`，改动前 MSB 不在可选范围，`prepareAutoAssign` 回退选中 `generic-docker`。
  - GREEN：`internal/engine/runner_auto_assign.go` `candidateSupportsSandbox` 入口对 `SandboxDriverMicrosandbox` 返回 `true`（附通用条件与 FR-006 边界注释），原 Docker/native 分支逐字保留。同测试转绿（通用合格平台池机器与用户共享机器两个 bucket 均保留；preflight 仓库首选 MSB 0 次模型调用）。
- Slice C — 云端池机器绑定不误用 native 兼容过滤（2.3、AC-09 机器池）：
  - RED：`TestBindPoolRunnerMicrosandboxIgnoresNativeCompatibility`（将 `poolBindWait` 临时调为 200ms）在改动前报 `云端执行池（pool=msb-bind）在 0 分钟内没有在线的执行机器`。
  - GREEN：`internal/engine/cloud_pool.go` `bindPoolRunner` 自动选型沙箱 native 过滤条件由 `snapshot.Profile.Driver != domain.SandboxDriverDocker` 收紧为 `domain.NativeSandboxDriver(snapshot.Profile.Driver)`，闭包内部不动并补 FR-006 交接注释。测试转绿且绑定耗时 <1s（实测 0.11s）。
- 对话与定时任务测试取证（4.1–4.4、AC-01～05/12/14/18/19/20/22）：FR-003 生产代码已满足预期，新增 `internal/httpapi/assistant_microsandbox_auto_select_test.go` 6 个测试首次运行即 GREEN（属复用 FR-003 的缺口测试取证，非本轮新生产行为）。
- HTTP 契约与安全脱敏（5.1）：4 个运行/预检/派发接口集成测试与 prompt 脱敏测试通过；HTTP 侧初次因测试 fixture 机器 `OwnerUserID=0` 未通过 `CanUseRunner`、以及无仓库需求派发 409（`issue_dispatch_repository_required`）导致 fixture 调整，修正 fixture 归属与仓库绑定后全部通过。
- 独立评审修复轮（提交后双轴评审 → 测试证据修正 → 全量回归）：
  - 性质说明：生产代码无缺陷，本轮修正的是测试证据失真与测试结构问题，非生产行为变更；逐条补强断言前置条件，确保测试在状态/脱敏未满足时能真实失败（非恒真断言）。
  - NFR-002 HTTP prompt：将 `envSecret`/`dockerSecret` 放入真实 `SandboxProfile.Environment`/`Dockerfile` 并断言前置条件成立，把用户 `CodeBuddyAPIKey` 放入 `Task` 验证 `redactSOPHelperText` 确实脱敏，并解析 prompt JSON 断言 `candidates` 字段仅属于 `{id,name,driver,toolchain,projectSandbox}` 白名单。定向运行 PASS。
  - AC-06 stale 真实过期（engine + httpapi）：先写 `ready=true` 报告，再 `UPDATE runners SET online_seq = online_seq + 1` 制造跨 epoch 过期，显式断言 `MicrosandboxEffectiveReady(...) == false`、`CheckedAt != nil`、`status.OnlineSeq != r.OnlineSeq`（ready 状态断言 `MicrosandboxEffectiveReady == true`、missing 断言无报告且非就绪）。定向运行 PASS。
  - AC-13 `dispatch-preflight` 与 `/api/runs/preflight`：首选 MSB 且机器未就绪时断言 `Blocker == ""` 且 `Sandbox == fx.msbB.Name`（此前 `issue` 绑的是 Docker 首选仓库，断言也偏宽）；定向运行 PASS。
  - AC-04 定时任务：去掉 `reflect` tag 检查与纯手工镜像，改为调用生产函数 `saveAssistantTask` 与 `listDueAssistantTasks` 解析 `due.UserID`/`due.ProjectID`，再按 `task.UserID` 加载用户驱动选择；保留“未触发外部真实 LLM CLI”声明。定向运行 PASS（含 project/personal 子测试）。
  - 结构清理：抽取 `sandboxIDs` 替换 4 处重复循环，删除 `notReady` 冗余与矛盾注释；仓库内报告移至惯例位置 `docs/spec/issue-9/implementation.md`，并同步交付到运行工作区根 `docs/spec/implementation.md` 与 `implementation.md`。
  - 评审修复后完整验证：`go build ./...`、`go vet ./...` 通过；`go test ./internal/engine/ ./internal/repo/ ./internal/httpapi/ -count=1 -v` 中 15 个新增测试全部 PASS、0 skip，全包 `--- PASS` 4487 项、`--- SKIP` 115 项（与基线 115 完全一致），`--- FAIL` 仅为基线 3 个环境失败；webtest 4 个沙箱文件复跑 26 pass / 0 fail / 0 skip。

### 代码变更

| 模块 | 类型 | 文件 | 变更摘要 |
| --- | --- | --- | --- |
| engine LOOP 选型 | 修改 | `internal/engine/sop_sandbox.go` | `selectSOPSandbox` `supported` 独立放行非特权 Microsandbox；`bind` 只对 native 家族做池内换绑，保留原机器约束 |
| engine 自动分配 | 修改 | `internal/engine/runner_auto_assign.go` | `candidateSupportsSandbox` 对 Microsandbox 返回 true，保留通用合格候选机器范围 |
| engine 云端机器池 | 修改 | `internal/engine/cloud_pool.go` | `bindPoolRunner` native 过滤条件收紧为 `NativeSandboxDriver`，Microsandbox 不再空等 native 兼容超时 |
| engine 单测 | 新增 | `internal/engine/sop_sandbox_microsandbox_test.go` | 9 个测试函数覆盖 AC-06～11、AC-12～16（LOOP）、AC-18、AC-21、AC-22（LOOP）、AC-09 池与自动分配、NFR-001～003 |
| httpapi 单测 | 新增 | `internal/httpapi/assistant_microsandbox_auto_select_test.go` | 6 个测试函数覆盖对话 AC-01～05/12/14/18/19/20/22、AC-04 定时任务保存人身份、AC-06 对话排序、AC-11/12/13/18 HTTP 契约、NFR-002 HTTP prompt 脱敏 |
| 实现报告 | 新增 | `docs/spec/issue-9/implementation.md`（与运行工作区根 `docs/spec/implementation.md`、`implementation.md` 内容一致） | 本记录与 AC-01～AC-24 验收证据矩阵 |

未修改：`internal/repo`、数据库迁移/表结构、`Store` 方法、HTTP handler 方法/路由/schema、对话 FR-003 生产代码、前端 `web/` 与 `chatbot/` 源码、运行时构造器支持矩阵；未新增依赖，未新增 Microsandbox 探测或 Docker 探测调用。

### 测试情况

| 测试文件 | 覆盖行为 | 变更 |
| --- | --- | --- |
| `internal/engine/sop_sandbox_microsandbox_test.go` | AC-06/07/08/09/10/11/12/13/14/15/16/18/21/22 LOOP 侧与 NFR-001/002/003 | 新增 |
| `internal/httpapi/assistant_microsandbox_auto_select_test.go` | AC-01/02/03/04/05/06/11/12/13/14/18/19/20/22 对话与 HTTP 侧及 NFR-002 | 新增 |
| 既有 `internal/engine`、`internal/httpapi`、`internal/repo` 测试 | Docker/native 行为回归（AC-17） | 未修改，回归对照基线 |
| 既有 4 个 `webtest` 沙箱测试文件 | 手动选项、偏好下拉、配置字段回归（NFR-004、AC-17） | 未修改，26 pass / 0 fail / 0 skip |

| 验证命令 | 结果 | 说明 |
| --- | --- | --- |
| `npm --prefix chatbot run build`（先 `npm ci`） | 通过 | 生成 `web/native-chat` 供 go:embed 使用 |
| `go build ./...` | 通过 | 基线与改动后均通过 |
| `go vet ./...` | 通过 | 0 告警 |
| `go test ./internal/engine/ -run 'TestAutomaticSOPSandbox\|TestAutoAssign\|TestCloudPool\|TestPool\|TestPreflight\|TestSOP' -count=1` | 通过 | 22.7s，Docker/native 与既有选型回归一致 |
| `go test ./internal/engine/ -run 'TestSOPSandboxMicrosandbox\|TestPrepareAutoAssignMicrosandbox\|TestCloudPoolSelectSOPSandboxMicrosandbox\|TestBindPoolRunnerMicrosandbox' -count=1 -v` | 通过 | 9 个测试全部 PASS（含真实 15s 超时回退测试 15.05s） |
| `go test ./internal/httpapi/ -run 'TestConversationMicrosandboxAutoSelectPreferenceDefaultAndToolchain\|TestConversationMicrosandboxAuthorizationScopeAndRejection\|TestConversationMicrosandboxExplicitBindingAndFrozenReuse\|TestAssistantTaskMicrosandboxUsesSaverIdentityAndScope\|TestSOPSandboxSelectionPromptRedactsAndOmitsSandboxSecrets\|TestMicrosandboxAutoSelectionRunAndPreflightHTTP' -count=1 -v` | 通过 | 6 个测试全部 PASS |
| `go test ./internal/engine/ ./internal/repo/ ./internal/httpapi/ -count=1` | 失败（仅既有基线失败） | `repo` ok；`engine` 仅 `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` 失败；`httpapi` 仅 `TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands` 失败 —— 与基线完全一致，无新增失败 |
| `go test ./internal/runtime/ -run 'TestCreateDriverSandboxMicrosandbox\|TestOpenRemoteSandboxRejectsUnknownDriver' -count=1` | 通过 | 底层运行时 fail-closed 不被绕过 |
| `node --test tests/microsandbox-selection.test.mjs tests/sop-sandbox-selection.test.mjs tests/assistant-settings-microsandbox.test.mjs tests/assets-sandbox-microsandbox.test.mjs`（于 `webtest/`） | 通过 | 26 tests / 26 pass / 0 fail / 0 skip |
| 真实外部模型 LLM 选型调用 | 未执行 | 环境未提供真实模型凭据；模型行为用规则级回调 mock 覆盖（15s 超时为真实 context 计时） |
| 对话 VM / Microsandbox 真实启动 | 未执行（属 FR-007/008） | 本期按边界验证到冻结工作区/运行记录与快照 |

### AC-01～AC-24 独立验收证据索引

| AC | 状态 | 对应测试函数（文件）与关键证据 |
| --- | --- | --- |
| AC-01 | 通过（规则/绑定级） | `TestConversationMicrosandboxAutoSelectPreferenceDefaultAndToolchain`（`internal/httpapi/assistant_microsandbox_auto_select_test.go`）：偏好 microsandbox 时首项与默认偏好均为 MSB，描述含 `microsandbox 沙箱`、`JDK 21` 与偏好引导文案，Agent 传 MSB ID 选中且快照 `driver="microsandbox"` |
| AC-02 | 通过 | 同文件同函数：绑定 Runner MSB `ready=false`、存在偏好 MSB 与可用 Docker、无复用工作区、Agent 空参 -> 选中偏好 MSB 默认，`WorkspaceDriver` 保持 `microsandbox` |
| AC-03 | 通过 | `TestConversationMicrosandboxAuthorizationScopeAndRejection`：项目对话仅见本项目+共享（不含他项目私有 `fx.foreignPriv`），个人对话仅见共享；直接指定私有 ID 报错且不建 Run、描述不泄露私有 ID |
| AC-04 | 通过（未触发外部 LLM CLI） | `TestAssistantTaskMicrosandboxUsesSaverIdentityAndScope`：保存人 U1 偏好 MSB、项目 Owner U2 偏好 Docker；按 `task.UserID`/`task.ProjectID` 构造会话与 `AgentToolSession` 命中 U1 偏好；项目任务候选=本项目+共享、个人任务仅共享；通过生产函数 `saveAssistantTask` + `listDueAssistantTasks` 解析 `due.UserID`/`due.ProjectID` 作为身份来源（未新增任务字段由 `assistant_tasks.go`/`domain.AssistantTask` 零改动保证） |
| AC-05 | 通过 | `TestConversationMicrosandboxAutoSelectPreferenceDefaultAndToolchain`：偏好 MSB 下 Agent 选工具链匹配的 `dockerPy.ID` 成功，偏好仍 `microsandbox` |
| AC-06 | 通过 | `TestSOPSandboxMicrosandboxReadinessDoesNotAffectCandidatesOrOrder`（engine）与 AC-03 测试中 AC-06 段（httpapi）：Runner 切换 ready/unready/missing/stale 四种状态（每态均断言 `MicrosandboxEffectiveReady`/`EpochValid` 前置条件，stale 为真实 `OnlineSeq` 跨 epoch 过期且未就绪），`conversationSandboxChoices` 与 LOOP 模型候选列表及顺序、选中结果完全一致；候选 `Driver="microsandbox"`，不经 `SupportsNativeSandbox` |
| AC-07 | 通过 | `TestSOPSandboxMicrosandboxIgnoresPersonalPreferenceAndNativeCapability`：责任人个人偏好 `docker`、Runner `SupportsNativeSandbox(microsandbox)==false`，无仓库首选时模型收到含 MSB 驱动/工具链的候选并选中 MSB（`Agent 选择沙箱`），个人偏好不被修改 |
| AC-08 | 通过 | `TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation` 与 `TestMicrosandboxAutoSelectionRunAndPreflightHTTP`：`ExecutionPinned` 绑定机器 MSB 未就绪仍选中 MSB，`ExecutionRunnerID` 保持原机器，HTTP 派发同样保留指定机器 |
| AC-09 | 通过 | `TestPrepareAutoAssignMicrosandboxUnreadyKeepsGeneralCandidates`（自动分配 MSB 未就绪仍选中，两个不同 bucket 的通用合格机器均保留）、`TestCloudPoolSelectSOPSandboxMicrosandboxKeepsPoolScope`（池模式选中且不改绑 `ExecutionRunnerID`）、`TestBindPoolRunnerMicrosandboxIgnoresNativeCompatibility`（池机器未就绪/无 native 能力时 `bindPoolRunner` 立即绑定成功不空等超时） |
| AC-10 | 通过 | `TestSOPSandboxMicrosandboxRepositoryPreferenceAndConflict`：两仓库首选同为 MSB、第三仓库首选为空，ready/unready/missing ready/unready/missing/stale 四种状态下均直接返回 MSB 与 `使用仓库首选沙箱` 依据，模型调用 0 次 |
| AC-11 | 通过 | `TestSOPSandboxMicrosandboxRepositoryPreferenceAndConflict`（已删除、无 Dockerfile 非法配置、他项目私有三种场景均报首选不可用错误、不调模型、预检同样失败）与 `TestMicrosandboxAutoSelectionRunAndPreflightHTTP`（`/api/runs/preflight` 与 `/api/issues/:id/dispatch-preflight` 返回 HTTP 200 且 `blocker` 含 `首选沙箱`、模型 0 次、不落库 Run） |
| AC-12 | 通过 | LOOP：上述 Pinned 测试与 `TestMicrosandboxAutoSelectionRunAndPreflightHTTP`（`AutoSelectSandbox=false` 固定 MSB，仓库首选另一沙箱，启动/预检/派发均走固定分支、模型 0 次、保留机器约束）。对话：`TestConversationMicrosandboxExplicitBindingAndFrozenReuse`（会话 `s.SandboxProfileID` 与 Agent 参数显式 MSB 均覆盖 Docker 偏好） |
| AC-13 | 通过 | `TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation` 与 `TestMicrosandboxAutoSelectionRunAndPreflightHTTP`：未就绪时 `PreflightSOPDefinition` / 两个 HTTP preflight 均 0 次模型调用、无新 Run、不因 native 误判产生 Blocker（且首选 MSB 的 `/api/runs/preflight` 与 `/api/issues/:id/dispatch-preflight` 均返回 `Blocker==""` 且 `Sandbox` 为该 MSB 名称）；随后切换 ready 再启动独立选型，不受预检锁定 |
| AC-14 | 通过 | LOOP（`TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation`）：模型返回他项目私有 ID、回调期间删除 MSB、回调期间撤销共享改为他项目私有，实时重查均拒绝该 ID、绝不写入返回 `profile`。对话（`TestConversationMicrosandboxAuthorizationScopeAndRejection`）：他项目私有、绑定前删除、撤销共享三种均报错且不建新 Run、不改会话绑定 |
| AC-15 | 通过（`selectSOPSandboxForTargets` 注入覆盖） | `TestSOPSandboxMicrosandboxSingleCandidateAndFallbackOrder`：`supported` 仅放行目标 MSB 时直选 `唯一可用` 且模型 0 次；`supported` 全 false 时报 `当前项目和执行机器没有可用的 LOOP 沙箱` 且模型 0 次（因内置 `generic-docker` 恒在，`ConversationSandboxes` 层难以自然只剩 1 项，按设计在注入层精确覆盖） |
| AC-16 | 通过 | `TestSOPSandboxMicrosandboxSingleCandidateAndFallbackOrder`：nil model、空返回、候选外 ID、真实 15s 超时（监听 `ctx.Done()`，实测 15.05s 回退）四种情况下按 rank 0（工作区沙箱）→ rank 1（内置 Docker）→ rank 2（本项目 MSB）→ rank 3（共享 MSB，同级按 ID 字典序 `b-shared-msb-a` 先于 `z-shared-msb-b`）回退；切换 Runner MSB ready/unready（含真实 epoch 断言）不改变 rank 3 顺序 |
| AC-17 | 通过（既有测试对照） | 既有 `TestAutomaticSOPSandbox|TestAutoAssign|TestCloudPool|TestPool|TestPreflight|TestSOP` 全通过；三包全量测试无新增失败；4 个 `webtest` 文件 26/26 通过；`supported` Docker 分支、`candidateSupportsSandbox` Docker/native 分支、`bind` native 分支逻辑逐字未变；未新增 Docker 探测调用 |
| AC-18 | 通过 | `TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation`（`SandboxProfileID`、`SandboxSnapshot.Profile.Driver=="microsandbox"`、`SandboxSnapshot.Dockerfile.Content` 与资产一致、`RunEventSandboxSelected` 含选择依据与 ID）、`TestMicrosandboxAutoSelectionRunAndPreflightHTTP`（`POST /api/runs` 与 `/dispatch` 持久化快照与事件一致）、对话侧工作区快照在 AC-01/AC-20 断言一致 |
| AC-19 | 通过 | `TestConversationMicrosandboxAutoSelectPreferenceDefaultAndToolchain`：无个人偏好、机器 MSB 未就绪时 Agent 传 `msbGo.ID` 主动选中，保留 ID 与驱动 |
| AC-20 | 通过 | `TestConversationMicrosandboxExplicitBindingAndFrozenReuse`：先建 MSB 工作区，改偏好为 docker 并修改源资产 Dockerfile/Environment 后未新建 Run；`bindConversationWorkspace` 空 `wanted` 复用原 `workspaceRunID`（`Reused=true, Created=false`，Run 数不变），冻结快照的 Dockerfile 与 Environment 保持原值 |
| AC-21 | 通过 | `TestSOPSandboxMicrosandboxRepositoryPreferenceAndConflict`：两个仓库非空首选不同时报含 `首选沙箱不同` 与 `明确指定沙箱` 的错误，模型调用 0 次 |
| AC-22 | 通过 | 对话：同 AC-01 测试末段无偏好空参回退 `repo.DefaultSandboxProfileID` 且驱动为 docker；LOOP：`TestSOPSandboxMicrosandboxSingleCandidateAndFallbackOrder` 模型无效返回时回退默认 Docker，且已选中的 MSB 不被默认 Docker 覆盖 |
| AC-23 | 待验证（FR-006 联调） | 本阶段缺少 FR-006 准入实现，不以选型成功或底层 fail-closed 报错冒充准入拦截联调通过。已确认 FR-005 侧选中结果不被篡改、偏好/仓库配置/工作区不被选型改写 |
| AC-24 | 待验证（FR-006 联调） | 同上，待 FR-006 接入后验证按最新就绪状态放行及授权范围机器匹配 |

## Standards

- 审查对象：`git diff b5bc9e8cd0b2fc8c99fc8904890739835e3de9f1...HEAD`（初版评审提交 `4a0844df`）。独立子代理报告结论：**硬性违规 0 findings**（AGENTS.md repo/handler 分层、无新增 Store 方法、无迁移/seed/自愈、前端零改动均合规）；判断性建议 5 项。
- 评审员针对性检查：`go vet ./internal/engine/ ./internal/httpapi/` 通过；engine 与 httpapi 新增测试定向执行均 `ok`。

| 原 Standards 建议 | 处置 |
| --- | --- |
| 1. Duplicated Code：httpapi 4 处提取 ID 循环、两包 MSB 资产/就绪模拟重复，且 httpapi `stale` 误当 `ready` | 已修复：抽取 `sandboxIDs`；两包 `setRunnerMSBReadiness` / `setConversationRunnerMSBState` 均改为真实四态并断言前置条件。测试资产构造字面量保留以显式表达各 AC 场景差异。 |
| 2. 空断言：`envSecret`/`dockerSecret` 从未写入输入 | 已修复：写入真实 profile 字段并断言前置条件，配合用户密钥脱敏断言与候选 JSON 字段白名单断言。 |
| 3. 手工复刻生产逻辑：反射检查 `assistantTask` tag、手工拼 session | 已修复：去掉反射，改用生产函数 `saveAssistantTask` + `listDueAssistantTasks` 获取身份与项目范围。会话→`AgentToolSession` 字段传递仍按设计 352 约定在注释中如实声明未触发外部 LLM CLI（不为测试改动 `assistant_tasks.go` 生产代码）。 |
| 4. 超长多职责测试（`...PinnedRunnerExplicitPreflightSnapshotAndRevalidation` 120 行、`TestMicrosandboxAutoSelectionRunAndPreflightHTTP` 220 行）与矛盾注释 | 矛盾注释已删并。两个测试保留顺序分段：HTTP 集成用例各阶段在同一 fixture 上验证预检→固定/首选→派发状态演进，拆成独立 fixture 会显著膨胀且丢失端到端约束连续性（判断性 smell 建议，非硬性违规）。 |
| 5. 文档位置与占位残留（根级 `docs/spec/implementation.md`、`commit: 待填写`、`code-review: 待执行`） | 已修复：仓库内移至 `docs/spec/issue-9/implementation.md`（沿用 `issue-5`/`issue-8` 惯例）；按任务书要求同步到运行工作区根 `docs/spec/implementation.md` 与 `implementation.md`；SHA 与评审结论已回填。 |

## Spec

- 审查对象：`b5bc9e8c...HEAD`（初版评审提交 `4a0844df`）。独立对抗子代理结论：**生产代码无必须修复项**（LOOP/预检/自动分配/池均不走 Native 或 MSB 就绪过滤、不换机、越权与失效 ID 经实时重查拒绝、预检不调模型、不读个人偏好、不泄露 env/Dockerfile、底层 fail-closed、AC-23/24 与真实 LLM 声明诚实）。对抗审查发现 **2 项必须修复测试证据失真** 和 **1 项可选覆盖增强**。
- 评审员针对性检查：新增测试定向运行全 PASS；`TestAutoAssignFreezesAutomaticSandboxAndSkipsIncompatibleHead`、`TestAutomaticSOPSandboxUsesCompatibleCloudRunner` 均 PASS；临时测试验证 MSB 首选未就绪机器的真实 `dispatch-preflight` 返回 `Sandbox="sel-msb-b", Blocker="", calls=0`（临时文件已清理）。

| 原 Spec finding | 处置与验证 |
| --- | --- |
| 必须修复 1：NFR-002 prompt 脱敏断言形同虚设（`envSecret`/`dockerSecret` 未进输入） | 已修复（见迭代过程评审修复轮）：profile 真实含敏感值并断言前置条件，用户密钥在 Task 中经 `redactSOPHelperText` 脱敏且原串不出现，候选 JSON 仅含 5 个白名单元数据键。`TestSOPSandboxSelectionPromptRedactsAndOmitsSandboxSecrets` PASS。 |
| 必须修复 2：AC-06 `stale` 未真实模拟（httpapi 当 ready 写入；engine 只改 CheckedAt 而 epoch 未变，仍为 effective ready） | 已修复：两包均在 ready 报告后递增 `runners.online_seq` 使报告跨 epoch 失效，断言 `MicrosandboxEffectiveReady == false` 且 `status.OnlineSeq != r.OnlineSeq`；ready/unready/missing 同步断言真实状态前置条件。engine 与 httpapi AC-06/AC-10 相关测试 PASS。 |
| 可选增强 3：AC-13 `dispatch-preflight` 选了 Docker 首选仓库且只排除部分 Blocker；AC-04 未走真实任务解析入口 | 已修复：`issuePrefMSB` 绑定首选为 `fx.msbB` 的仓库，断言 `Blocker == ""` 且 `Sandbox == fx.msbB.Name`、模型 0 调用、无新 Run；`preAuto` 同步加强；AC-04 接入 `saveAssistantTask` + `listDueAssistantTasks`。相关测试全部 PASS。 |

### 功能影响范围

#### 直接变更的功能
- LOOP 自动选型（`/api/runs`、`/api/issues/:id/dispatch`）与预检：Microsandbox 作为独立驱动参与候选、仓库首选、唯一候选、模型选型与兜底，不再被 Native 能力检查误滤；已用新增单测与既有回归验证。
- LOOP 项目自动分配与云端机器池绑定：Microsandbox 不再被 `candidateSupportsSandbox` 或池绑定 native 过滤排除，保留原调度范围与通用合格机器集合；已由 `TestPrepareAutoAssignMicrosandboxUnreadyKeepsGeneralCandidates` 与池测试验证。
- 对话与 `/api/assistant/tasks`：复用 FR-003 代码零改动，补齐偏好默认、工具链、授权范围、复用冻结、定时任务身份等测试证据。

#### 可能受影响的关联功能
- 自动分配队列晋升可达性（`autoAssignPlan`/`checkAutoRunReachable` 复用 `candidateSupportsSandbox`）：Microsandbox 不再因 native 检查被队列误判为无兼容机器；Docker/native 分支未改动（既有 `TestAutoAssign` 回归通过）。FR-006 机器级就绪准入未接入，保持待联调。
- 选中 Microsandbox 后的真实节点/VM 启动：本期运行时仍 fail-closed 报 `unsupported runner sandbox driver "microsandbox"`（NFR-003 预期行为），不会静默按 Docker/native/local 执行；由 FR-006/007/008 后续接管。
