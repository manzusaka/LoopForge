# Implementation Record

## implement
- change: microsandbox-fr-001-配置与选择沙箱-01
- review fixed point: 86bcbcd7cc033f259ff92d69694b8f1561e48445
- commit: 860e57bb2a62fa9914afed2e05abb8c891b7ebd7
- code-review: pass — Standards 2 项文档 findings 已修复；Spec 的实时能力、复用复检和 driver 来源 3 项已修复，固定 AI 会话项按已确认锁定契约保持不变；审查后专项、回归、vet 与构建通过

### 迭代过程

- 范围与测试边界：依据 FR-001-AC-01～AC-04，在领域、Repo、Engine、HTTP 与前端现有公开/稳定接口验证配置保存、授权显式选择、兼容过滤自动选型和不可变快照；真实 KVM 启动及 FR-002～006 不在本节点范围。
- AC-01 领域与偏好：`go test ./internal/domain -run TestValidateSandboxAssets` 先因缺少 `SandboxDriverMicrosandbox` 编译失败（RED），实现驱动、Docker 同构校验、资源/缓存规则后通过（GREEN）；`TestValidAssistantWorkspaceDriver` 先拒绝 microsandbox（RED），扩展白名单后通过（GREEN）。
- AC-01/04 Runner 与快照：`TestRunnerSupportsMicrosandbox` 先因字段和方法缺失失败（RED），实现后在线 Linux 明确上报矩阵通过（GREEN）；`TestRunnerSandboxDeepCopiesNestedConfiguration` 先证明源 map 污染快照（RED），深拷贝 Environment 与 Dockerfile.Files 后通过（GREEN）。
- AC-01 Repo：`TestPutSandboxMicrosandboxRoundTripAndRejectedUpdateIsAtomic` 先因归一化清除 Dockerfile 失败（RED），校验前移并保留同构配置后，完整回读及特权/空白/越界/资源/环境失败零写入通过（GREEN）；`TestRunnerMicrosandboxCapabilityPersistsAcrossRegistrationAndHeartbeat` 先丢失能力位（RED），补齐列映射后通过（GREEN）。
- AC-02 共享定时任务：`TestSharedSchedulePinsDirectSandboxReference` 先缺少版本引用和资产（RED），加入 sandbox 资产图及私有 blocker 后通过（GREEN）；既有 SharedSchedule Repo 回归通过。
- AC-03 Engine：`TestCandidateSupportsMicrosandboxOnlyOnCompatibleTargets`、`TestAutomaticSOPSandboxFiltersMicrosandboxBeforeAgentSelection`、`TestRepositoryMicrosandboxPreferenceFallsBackOnlyForCompatibility`、`TestSOPPreflightUsesMicrosandboxRunnerCapability` 分别观察 RED 后实现显式驱动分支、目标过滤、首选回退和预检，聚焦测试均 GREEN；本机只读探测 `TestMicrosandboxAvailableUsesConservativeCachedProbe` 通过。
- AC-02/03 HTTP：`TestSessionMicrosandboxSelectionAuthorizesPersonalAndLockedConversations` 先拒绝个人共享选择（RED），放开个人会话并显式限制共享资产后通过（GREEN）；`TestConversationMicrosandboxChoicesFilterBeforePreference` 先缺探测 seam（RED），实现后 Runner/本机矩阵通过（GREEN）；Runner 注册能力测试先回读 false（RED），补请求映射后通过（GREEN）。
- AC-02/04 定时任务与运行：定时保存和 AI 会话测试先分别接受失效 ID、丢失会话选择（RED），加入 ConversationSandbox 校验与 AssistantTask/Session 传递后通过（GREEN）；共享订阅版本固定测试通过；`TestScheduledMicrosandboxOverrideFreezesRunSnapshot` 先错误自动选择 generic-docker（RED），在选型前应用固定覆盖后通过（GREEN），并证明旧运行 v1 不受源资产 v2 影响。
- 前端 chatbot：选择器测试先因排序和图标失败（RED），实现 Microsandbox/Docker/native 分组、个人共享过滤与 `sandbox-microvm` 后通过（GREEN）。
- 前端 web：Microsandbox 资产表单先缺少驱动选项（RED），实现后资产测试通过（GREEN）；定时任务覆盖先缺少表单字段（RED），实现后专项及 sync-schedule 通过（GREEN）；仓库失效首选先未禁用（RED），修复后专项通过（GREEN）。
- AC-02 LOOP 授权补强验证：`TestWorkflowSaveAuthorizesMicrosandboxReference` 覆盖本项目、共享及其他项目私有 Microsandbox；现有 `ValidateWorkflowSharing` 已满足授权约束，测试首次运行即通过，因此未修改生产代码。
- AC-03 对话 Agent 结果复检：`TestConversationAgentCannotSelectFilteredMicrosandbox` 先证明已过滤的 Microsandbox 仍能由 Agent 直接提交并创建工作区（RED）；在自动选择的新工作区路径按实时候选复核、同时保留用户显式固定选择语义后通过（GREEN），并断言拒绝时不新增 Run。
- 审查修复（AC-03 实时能力）：`TestSOPSelectionRechecksLiveMicrosandboxRunnerCapability` 与 `TestCandidateMicrosandboxCompatibilityUsesLatestRunnerReport` 分别复现固定 Runner 和自动分配使用旧能力快照（RED）；改为复检时读取最新 Runner、目标池实时重查后通过（GREEN）。
- 审查修复（AC-03 复用与来源）：扩展现有 Agent 测试后复现旧工作区复用绕过候选复检（RED），将模型选择复核前移到复用之前后通过（GREEN）；仓库首选来源测试先缺少 `microsandbox`（RED），来源增加 ID 对应 driver 后通过（GREEN）。
- 审查修复（文档）：`design.md` 的助手偏好词表补充 Microsandbox 及固定选择语义；OpenAPI 的 CPU、内存、存储说明改为 Docker/Microsandbox 一致契约。文档修改不改变代码行为，由 OpenAPI 服务测试及构建验证。

## Standards

独立审查基于 `git diff 86bcbcd7cc033f259ff92d69694b8f1561e48445...f97f1aa2`，读取 `AGENTS.md`、`CONTRIBUTING.md`、`design.md`，并执行 commit log 与定向 diff。发现 2 项文档标准问题，均已修复：

1. AI 助手设置实现已支持 Microsandbox，但 `design.md` 仍只允许 Docker/native；已补充 Microsandbox 倾向、授权/兼容过滤和显式选择不降级约定。
2. OpenAPI 已扩展资源字段适用驱动，但 CPU/内存/存储描述仍只写 Docker；已统一为 Docker/Microsandbox，并说明存储能力不支持时跳过。

其余 Repo/handler 归属、手动迁移、禁止 seed、敏感信息、Conventional Commits 和 Fowler smell 基线无新增 findings。修复后 `go vet` 与 OpenAPI 服务定向测试通过；审查轴未重复运行全量测试。

## Spec

独立审查逐项核对 FR-001-AC-01～AC-04，并运行聚焦 Engine/HTTP 测试。发现 4 项，处理如下：

1. **高：LOOP/自动分配复检使用旧 Runner 能力。** 已修复：固定 Runner 和目标池在复检时读取最新状态，自动分配候选也查询当前能力；两个 RED 用例转 GREEN。
2. **中：固定 AI 会话不随后续覆盖编辑切换。** 不修改：已确认 plan 6.4 明确只有新会话携带选择，且任务会话在 AC-02/AC-04 中必须锁定；既有固定会话继续原选择，编辑只影响按规则新建的会话，不增加隐式切换。
3. **中：Agent 复用旧工作区绕过候选复检。** 已修复：模型提供的 ID 在复用判断前也必须属于实时筛选候选；回归测试覆盖能力撤销后的复用拒绝且 Run 数不增加。
4. **低：仓库首选来源缺少 driver。** 已修复：来源同时记录资产 ID、driver 和命中首选原因；测试已覆盖 `microsandbox`。

审查后跨包 Microsandbox 专项、既有对话复用/兜底、工作流授权及 OpenAPI 测试均通过，无未修复的代码 findings。审查轴未重复运行完整套件。

### 代码变更

| 模块 | 类型 | 文件 | 变更摘要 |
| --- | --- | --- | --- |
| 领域模型 | 新增 / 修改 | `internal/domain/assets.go`、`runner.go`、`assistant_preferences.go`、`sync.go`、`shared_schedule.go` | 新增 microsandbox 驱动与 Docker 同构校验、非特权约束、Runner 兼容判定、快照深拷贝、助手偏好和定时任务字段 |
| 持久化与迁移 | 新增 / 修改 | `internal/repo/catalog.go`、`conversation_sandbox.go`、`runners.go`、`shared_schedule_assets.go`、`migrations/057_runner_microsandbox_capability.sql` | 原始输入先校验、配置完整保存、授权引用、Runner 能力列与共享版本沙箱资产图 |
| 自动选型与快照 | 新增 / 修改 | `internal/engine/sop_sandbox.go`、`runner_auto_assign.go`、`run_preflight.go`、`run_start.go`、`microsandbox.go` | 在 Agent 前过滤不兼容候选；支持本机/固定 Runner/目标池；首选不兼容回退、结果复检、调度覆盖与运行冻结 |
| HTTP 与 Runner | 修改 | `internal/httpapi/assistant_sandbox.go`、`assistant_workspace_open.go`、`schedule.go`、`assistant_schedule.go`、`internal/runner/daemon.go` | 项目/个人对话授权选择、实时候选复核、AI/LOOP 定时覆盖、共享订阅固定版本及注册/心跳能力上报 |
| 本机探测 | 新增 | `internal/runtime/microsandbox.go` | Linux/KVM/msb 只读短缓存探测，失败或未知保守返回 false |
| web 前端 | 修改 | `web/app/assets.js`、`assistant-settings.js`、`repo_drawer.js`、`sops.js`、`sync-schedule.js`、`web/index.html` | 资产表单、偏好、仓库首选、LOOP 提示及定时任务沙箱覆盖 |
| chatbot 前端 | 修改 | `chatbot/src/SandboxPicker.jsx`、`harness-icon-definitions.json` | Microsandbox/Docker/native 分组、搜索与键盘交互、独立轻量虚拟机图标和顶栏回显 |
| API 与前端设计文档 | 修改 | `docs/api/openapi.yaml`、`design.md` | 驱动枚举、Dockerfile/特权/资源约束、会话/定时任务字段、Runner 能力字段及助手偏好设计约定 |

### 测试情况

| 测试文件 | 覆盖行为 | 变更 |
| --- | --- | --- |
| `internal/domain/assets_test.go`、`runner_test.go`、`assistant_preferences_test.go` | 配置校验矩阵、非特权、路径/资源/环境、兼容矩阵、快照隔离、偏好词表 | 新增 / 修改 |
| `internal/repo/sandbox_microsandbox_test.go`、`runner_microsandbox_test.go`、`shared_schedule_sandbox_test.go` | 完整回读与失败零写入、能力持久化、共享发布资产图与 blocker | 新增 |
| `internal/repo/runner_microsandbox_migration_mysql_test.go` | 057 执行两次、旧 Runner 默认 false | 新增 |
| `internal/engine/sop_sandbox_microsandbox_test.go` | 固定/本机/目标池过滤、首选回退、预检、调度覆盖、历史快照 | 新增 |
| `internal/httpapi/assistant_microsandbox_test.go`、`schedule_microsandbox_test.go`、`workflow_sandbox_validation_test.go` | 项目/个人权限、会话锁、Agent 结果复检、LOOP 授权、AI/LOOP 调度及共享订阅 | 新增 / 修改 |
| `chatbot/tests/sandbox-picker.test.jsx`、`execution-machine-picker.test.jsx` | 分组、搜索、键盘、个人共享过滤、图标与顶栏 | 修改 |
| `webtest/tests/assets-agents.test.mjs`、`projects-repos.test.mjs`、`sync-schedule.test.mjs` | 表单、特权清理、空 Dockerfile、仓库失效项、定时覆盖回显 | 修改 |

| 验证命令 | 结果 | 说明 |
| --- | --- | --- |
| `go test ./internal/domain ./internal/repo ./internal/engine ./internal/httpapi ./internal/runtime -run 'Microsandbox\|TestValidAssistantWorkspaceDriver\|TestRunnerSandboxDeepCopiesNestedConfiguration' -count=1` | 通过 | 最终跨包专项复验五包全部通过 |
| `go test ./internal/httpapi -run 'TestConversationWorkspace…\|TestPersonalWorkspaceBindingAndReuse\|TestProjectParticipant…'` | 通过 | 既有对话复用、共享切换和 generic-docker 兜底回归通过 |
| `npm --prefix chatbot test` | 通过 | 67 个测试文件、702 项全部通过 |
| `npm --prefix webtest test` | 通过 | 738 项：737 通过、1 项既有跳过、0 失败 |
| `npm --prefix chatbot run build` | 通过 | Vite 构建成功；仅有既有 chunk 大小提示 |
| Makefile 展开的 Go build 命令 | 通过 | 平台、MCP、Runner 和四个 gateway 目标均构建成功；环境无 `make`，故未直接执行 `make build` |
| `go vet ./...` | 通过 | 全仓静态检查通过 |
| `python3 scripts/check-public.py` | 通过 | Public content 检查通过 |
| `bash scripts/scan-secrets.sh` | 未通过（环境） | 两次均在下载固定版本 gitleaks 时发生 TLS EOF，未进入扫描；不能记为扫描通过 |
| Go 受影响包全量测试 | 部分失败（非本需求区域） | domain/repo 通过；engine/httpapi/runtime/runner 的失败集中在未改动的 Chromium 与 Git index.lock/bwrap 测试，详见下方限制 |
| MySQL repo + 057 迁移测试 | 未执行完成（环境） | 首次在镜像下载时达到 10 分钟工具上限；延长重试仍未完成下载，已停止且确认无遗留容器，未进入测试 |

### 全量回归限制

- Engine：`TestEnsureRunBrowserRestoresReclaimedWorkspaceWithStaleRun` 因 Chromium 环境失败；`TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` 因 stale `index.lock` 失败，单独重跑仍失败。
- HTTP：`TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands` 因 Chromium 环境失败。
- Runtime：5 个 Git index.lock 测试及 `TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden` 失败；本次只新增独立的 `microsandbox.go`，未修改这些路径。
- Runner：`TestRunnerStartsPanelBrowserInRunSandbox` 因 Chromium 环境失败。
- 初次合并 Go 命令在 600 秒工具上限被终止；随后按包延长到 15 分钟并完成，得到上述真实结果。未伪造全量通过结论。

### 本轮失败项复验（2026-12-25）

首次复验误在工作区根目录执行 Go/Node 命令，因找不到 `go.mod` / `package.json` 而未进入测试；改用 `go -C ./LoopForge` 与 `npm --prefix ./LoopForge/...` 后取得以下有效结果。本轮未修改实现代码。

| 验证命令 | 结果 | 说明 |
| --- | --- | --- |
| `go -C ./LoopForge test ./internal/domain ./internal/repo ./internal/engine ./internal/httpapi ./internal/runtime -run 'Microsandbox\|TestValidAssistantWorkspaceDriver\|TestRunnerSandboxDeepCopiesNestedConfiguration\|TestWorkflowSaveAuthorizesMicrosandboxReference\|TestSharedSchedulePinsDirectSandboxReference' -count=1` | 通过 | 五个后端包的 Microsandbox 专项全部通过 |
| `go -C ./LoopForge test ./internal/domain ./internal/repo -count=1` | 通过 | domain 与 repo 全量通过，repo 用时 77.768s |
| `npm --prefix ./LoopForge/chatbot test` | 通过 | 67 个测试文件、702 项全部通过 |
| `npm --prefix ./LoopForge/webtest test` | 通过 | 738 项：737 通过、1 项既有跳过、0 失败，用时 521.402s |
| `npm --prefix ./LoopForge/chatbot run build` | 通过 | Vite 生产构建成功；仅有既有脚本与大 chunk 提示 |
| `go -C ./LoopForge vet ./...` | 通过 | 全仓 Go 静态检查通过 |
| `go -C ./LoopForge build ./cmd/...` | 通过 | 全部 Go 命令目标编译通过，构建后 Git 工作区干净 |
| `go -C ./LoopForge test ./internal/engine -count=1 -timeout=20m` | 部分失败（非本需求区域） | 延长超时后完成；仅既存 Chromium 启动与 stale Git index.lock 两项失败，对应测试文件不在本需求 diff 中 |
| `go -C ./LoopForge test ./internal/httpapi -count=1 -timeout=20m` | 部分失败（非本需求区域） | 497.477s 完成；仅 `TestMainBotBrowserStartsAndDrivesRunBrowser` 的 Chromium 不可用及 `TestBrowserStreamPushesFramesAndRunsCommands` 的浏览器流超时失败，对应测试文件未修改；Microsandbox 专项通过 |
| `go -C ./LoopForge test ./internal/runtime -count=1 -timeout=20m` | 部分失败（非本需求区域） | 5 项既存 Git index.lock 测试及只读 `/var/tmp` 导致的 bwrap 测试失败；Microsandbox 专项通过，相关测试文件未修改 |
| `go -C ./LoopForge test ./internal/runner -count=1 -timeout=20m` | 部分失败（非本需求区域） | 仅 `TestRunnerStartsPanelBrowserInRunSandbox` 因 Chromium 不可用失败，对应测试文件未修改 |
| `docker pull mysql:8.0` → MySQL repo + 057 迁移测试 | 未执行完成（环境） | 本轮将下载命令超时上限延至 60 分钟；等待约 11 分钟后镜像仍未可用，主动停止下载，未创建容器、未进入迁移测试，不能记为通过 |

### 功能影响范围

#### 直接变更的功能

- Microsandbox 资产配置、校验、保存与回显，以及 AI 助手驱动倾向：专项测试通过。
- 项目/个人对话、LOOP、仓库首选、普通/共享定时任务的授权显式选择：HTTP、Repo 与前端测试通过。
- Runner/本机/目标池兼容过滤、仓库首选回退、Agent 结果复检及 generic-docker 兜底：专项与既有选择回归通过。
- 工作区/LOOP 运行完整快照与源配置隔离：领域、Engine、HTTP 测试通过。

#### 可能受影响的关联功能

- Docker、native、共享资产与失效引用：相关全量前端测试及后端专项回归通过；Go 全量存在上述未改动区域失败。
- 浏览器与真实 KVM/VM 生命周期：真实 KVM 属后续 FR；浏览器全量测试受当前 Chromium 环境影响，未作为本需求通过证据。
