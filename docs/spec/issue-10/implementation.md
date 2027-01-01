# Implementation Record

- 需求：FR-006 · 对话与 LOOP 的 Microsandbox 调度准入与容量排队（SPEC v0.3，Q1～Q14 定稿）
- 仓库与分支：`./LoopForge`（github:manzusaka/LoopForge），工作分支 `feature/requirement-10-20261230-1526`

## implement

- review fixed point: `9ff24981dee8b2102c702ec2894b968005d99218`（含 FR-005 PR #11 的指定基线 `9ff2498`）
- commit: `a346e0548d649682e3a92c69aab523f903e3a11f`（实现主提交 `d0f1146dfd22443e7419501c46520da8a73f424f` + 审查修复提交 `a346e05`，均本地提交在既有工作分支，未推送远端）
- code-review: **已按 `loop-implement` 双轴并行审查（Standards + Spec 两个独立 sub-agent）执行，blocker 与工程效率 findings 已修复并 TDD 验证通过，其余 2 条判断性建议保留上游已定稿算法并给出依据（详见「对抗性代码审核记录」）**。审查后全量 MySQL `internal/repo` 门控测试与核心分层测试通过。

### 实现范围与测试边界复述

- **实现范围**：在 FR-005 沙箱选定之后提供统一轻量驱动准入接口（`sandboxDriverAdmission`：Docker / Native / Microsandbox 三实现），唯一复用 FR-004 的 `domain.MicrosandboxEffectiveReady()` 与脱敏诊断；覆盖对话工作区新建/切换/重启/恢复与运行中复用边界、LOOP 预检确定性分类、首次启动与平台池逐节点准入、既有桶队列出队复查与离线宽限、取消保护，以及 LOOP 显式 Retry 原机复查。不改选型候选/排序/模型策略，不改偏好/仓库首选，不降级 Docker/Native，不新增表结构/SQL 迁移/HTTP 路由/字段结构/前端页面/弹窗/状态类型/RunEvent 类型/配置项/独立队列/计时器/轮询。
- **测试边界（Scenarios 锚点 AC-01～AC-24）**：测试停在选型保留、驱动准入、池绑定、名额获取/排队、出队拦截或晋升、取消落库与运行详情事件这一层；对话工作区落库后为 `waiting`（对话测试不触发真实 VM），非工作区测试引擎 `executeRuns=false` 或显式失败路径，不把 FR-007/FR-008 未接入导致的运行时 `unsupported ... "microsandbox"` 错误作为任何验收证据。宿主机物理内存不采集、不预测（Q6，移交 FR-008）。

### 迭代过程（TDD RED → GREEN）

- **任务 1（FR-006-01 统一驱动准入接口）**：新增 `internal/engine/sandbox_driver_admission.go`（接口 + 三实现 + 工厂 + `microsandboxStatusPtr` / `checkMicrosandboxRunnerAdmission` / `CheckMicrosandboxRunnerStart` / `canViewRunnerDiagnostics`），新建 `sandbox_driver_admission_test.go`。初跑因 `PutRunner` 不初始化 `online_seq` 调整测试改用 `RegisterRunner` 真实写入 `online_seq`；命令 `GOCACHE=/tmp/agentflow-gocache go test ./internal/engine -run 'TestMicrosandboxDriverAdmission|TestDockerAndNativeDriverAdmission' -count=1`：RED（未定义 `microsandboxDriverAdmission` 等类型）→ GREEN（ok，覆盖 Linux 4 架构与 darwin arm64/aarch64、`0.14.0` 边界、Intel/Rosetta/Windows/低版本/未知版本不误报 Doctor、无报告/部分报告/重连旧 epoch 不借池汇总、Doctor/Docker 单双失败、权限门控）。
- **任务 2（纯提取整理，行为零变化）**：`sop_sandbox.go` 提取 `sopSandboxSupportFilter`（返回 `supported` 与 `poolLabel`，`bind` 与选型签名不变）；`runner_auto_assign.go` 提取 `generalAutoAssignCandidates`，`candidateSupportsSandbox` 的 MSB 分支保持 `return true` 仅更新注释。命令 `go test ./internal/engine -run 'Microsandbox|Sandbox|AutoAssign' -count=1`（ok，18.2s）——纯重构未制造 RED，FR-005 纯选型断言一行未改全部通过。
- **任务 3（FR-006-03 LOOP 预检准入）**：`run_preflight.go` 新增只读 `classifyPreflightSandbox` 与 `applyPreflightMicrosandboxAdmission`，插在原资产/首选冲突/权限/离线/凭据/执行器等检查之后。命令 `go test ./internal/engine -run 'TestPreflight' -count=1`（RED：`classifyPreflightSandbox` 未定义）→ 实现后 GREEN；`go test ./internal/httpapi -run 'TestHTTPPreflightMicrosandbox' -count=1` 通过（HTTP 200 `blocker`/`warnings` 契约、模型调用 0、runs 与负载不变、恢复不改参数重检通过；派发预检补齐测试仓库绑定）。
- **任务 4（FR-006-04 首次启动与平台池准入 + FR-005 跨层断言迁移）**：`run_start.go` 在原硬检查后、`PutRun`/入队前插入 `admitMicrosandboxRunStart`（`ParentRunID != ""` 跳过）；`cloud_pool.go` 的 `bindPoolRunner` 对 MSB 冻结驱动设置 `compatible` 就绪过滤并调整 `previous` 在线但未就绪且无进度时的重选。测试 `TestMicrosandboxStartFixedRunnerNeverSwitchesMachine`、`TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity`、`TestMicrosandboxStartAC23NoFallbackAcrossThreeSources`、`TestMicrosandboxCloudPoolAdmissionOnlyReadyInScope` 首跑 RED（未就绪 A 未拒、自动分配错绑 A、未降级约束未生效）→ GREEN。期间发现并修复 AC-24 真实根因：`prepareAutoAssign` 在模型选型前收集 `candidates` 缓存了旧报告，准入改为实时 `repo.Runner` 读取，确保选型期间取得当前周期就绪后按原 MSB 继续。随后按计划 7.1 精确迁移 FR-005 跨层断言（均标注 `FR-006 AC-xx 更新跨层准入预期，FR-005 选型断言保留`，未用 `t.Skip`、未删快照/事件/模型次数断言），并给纯快照/权限测试补上绑定机在线且 MSB 就绪的 fixture 前提。
- **任务 5（FR-006-05 排队、出队、宽限与取消）**：`runner_auto_assign.go` 新增 `candidateSandboxTargetReady`（仅作用于出队 `autoAssignPlan`）与 MSB `checkAutoRunReachable` 专用分支，注入 `CheckFixedRunReady`；`internal/repo/run_auto_admission.go` 在 `AutoAssignEvaluator` 增加 nil 安全的 `CheckFixedRunReady`，事务外预计算 `fixedFail`，`promoteBucket` 在桶有空闲名额、轮到该行的位置以 `id + status='queued' + revision` CAS 置 `failed/unstarted`、写既有 `domain.RunEventFailed` 事件并 `continue`（不占 `occupied`、不换机），提交后调 `OnAutoRunFailed`。repo 与 engine 测试先观察 RED（`CheckFixedRunReady` 未定义、未就绪 A 释放名额后任务被错误晋升绑定到 A、超 2m 离线未失败）→ GREEN。补充 MySQL 跨连接取消/晋升 CAS 门控测试 `TestMySQLFixedMicrosandboxPromotionRecheckAndCancelCAS`。
- **任务 6（FR-006-02 对话工作区与 AC-17 LOOP Retry）**：`assistant_workspace_open.go` 在新建分支 `startConversationWorkspace` 前与已存在目标原权限/机器/驱动检查之后分别接入 `CheckMicrosandboxRunnerStart`，运行中谓词 `conversationWorkspaceReusableLive` 直接复用跳过重查；`conversation_workspace.go` 仅在未清理 early-return 之后的重建分支及 `restoreCheckpointBeforeExecution` 的 `SavedAt == nil` 恢复分支调用 `admitMicrosandboxWorkspaceRebuild`；`run_ops.go` 的 `retryContext` 在 `validateExecutionReconnect` 之后、快照恢复与状态重置前调用 `checkMicrosandboxRetryAdmission`。RED：已停 LOOP 工作区接入在未就绪原机上原返回 `<nil>`、引擎方法缺失 → 实现后 `go test ./internal/engine -run 'ConversationWorkspace|Retry' -count=1`（ok）与 `go test ./internal/httpapi -run 'WorkspaceOpen|Microsandbox' -count=1`（ok）。
- **任务 7（全量回归、双轴审查、修复与证据整理）**：分层命令与 MySQL 全包测试通过；全量 `go test -p=16 ./...` 的 12 个失败均在干净基线 worktree `9ff2498` 逐一复现（详见测试情况表）；双轴审查后完成 finding 修复（见下节），重跑分层回归、未过滤核心三包与全量 MySQL `internal/repo` 均确认无新增失败。

### 代码变更

生产代码严格限定在计划 7.2 指定的 10 个 Go 文件（9 修改 + 1 新增）；零 SQL/迁移、零 `web/` 业务改动、零路由/响应结构/事件枚举/配置项新增。

| 模块 | 类型 | 文件 | 变更摘要 |
| --- | --- | --- | --- |
| 统一驱动准入 | 新增 | `internal/engine/sandbox_driver_admission.go` | `sandboxDriverAdmission` 单方法接口与 `microsandbox` / `docker` / `native` 三实现；MSB `allowed` 严格等于 `MicrosandboxEffectiveReady`，原因按本机→离线→平台/版本分类→当前周期报告→`BuildMicrosandboxMessage` 顺序生成；辅助 `checkMicrosandboxRunnerAdmission`、`CheckMicrosandboxRunnerStart`（`detailAllowed` 门控）、`canViewRunnerDiagnostics`、`readyMicrosandboxPoolRunners`、`checkMicrosandboxRetryAdmission` |
| 沙箱选型 | 修改 | `internal/engine/sop_sandbox.go` | 纯提取 `sopSandboxSupportFilter` 供选型与预检分类同源复用，选型签名与候选逻辑零变化 |
| LOOP 预检 | 修改 | `internal/engine/run_preflight.go` | 原硬检查后只读执行确定性分类与 MSB 预检：`determined` 无就绪返回 `out.Blocker` + error（HTTP 200 `blocker`）；有就绪需等容量仅追加排队警告；多候选待 Agent 含 MSB 且范围无就绪仅追加潜在风险警告 |
| LOOP 首次启动 | 修改 | `internal/engine/run_start.go` | 原检查全过后、建 run 前执行 MSB 准入：固定 A 只查 A（实时 `repo.Runner`）；平台池原范围过滤就绪节点；项目自动对桶去重前全量通用候选实时过滤 MSB 就绪（含 platform 桶单代表在去重后收敛）交原 `submitAutoAssignRun`；`ParentRunID != ""` 跳过 |
| 平台机器池绑定 | 修改 | `internal/engine/cloud_pool.go` | `bindPoolRunner` 对冻结 `microsandbox` 驱动的 `compatible` 只放行 MSB 准入节点；`previous` 在线但未就绪且无进度时不短路保留、在原池就绪节点内重选，沿用原 `poolBindWait` + 2s 节奏；新增只读 `cloudPoolServesProject` |
| 自动分配与可达性 | 修改 | `internal/engine/runner_auto_assign.go` | `autoAssignPlan` 追加 `candidateSandboxTargetReady` 过滤；`checkAutoRunReachable` 非 MSB 原函数体不变，MSB 分支区分在线就绪/离线集合/在线未就绪并复用 `autoAssignOfflineGrace` 与 `runnerOfflineSince`；注入 `CheckFixedRunReady` |
| 运行名额与晋升（repo） | 修改 | `internal/repo/run_auto_admission.go` | `AutoAssignEvaluator` 增加 nil 安全 `CheckFixedRunReady`；`PromoteQueuedRunsWithAuto` 在桶非满时对非弹性行只读预计算 `fixedFail`（事务外无嵌套连接）；`promoteBucket` 在容量检查之后对命中行做 revision/status CAS 更新为 `failed/unstarted`、同事务写 `RunEventFailed`、`continue` 且不占名额，提交后回调 `OnAutoRunFailed` |
| 对话工作区网关 | 修改 | `internal/httpapi/assistant_workspace_open.go` | `bindConversationWorkspace` 新建 run 前与已存在目标写 checkpoint/绑定前调用引擎 MSB 准入；`conversationWorkspaceReusableLive` 运行中实例不重查；`detailAllowed` 用 `CanUseConversationRunner` 判定；不查 `RunLimit`/名额 |
| 对话工作区引擎恢复 | 修改 | `internal/engine/conversation_workspace.go` | 仅在未清理 early-return 之后的重建分支与 `restoreCheckpointBeforeExecution` 无快照恢复分支调用 `admitMicrosandboxWorkspaceRebuild` |
| LOOP 重试准入 | 修改 | `internal/engine/run_ops.go` | `retryContext` 在 `validateExecutionReconnect` 通过后、快照恢复与状态重置前调用 `checkMicrosandboxRetryAdmission`（失败原状态/Attempt/快照不变） |

### 测试情况

**测试文件与覆盖行为**

| 测试文件 | 覆盖行为 | 变更 |
| --- | --- | --- |
| `internal/engine/sandbox_driver_admission_test.go` | AC-01～AC-05、诊断权限门控、Docker/Native 谓词独立 | 新增 |
| `internal/engine/run_preflight_test.go` | AC-10/11/12 分类器、固定/首选/多候选/自动分配/平台池预检、恢复重检、负载不变 | 修改（追加） |
| `internal/httpapi/run_preflight_test.go` | AC-10/12 HTTP 200 `blocker` 与 `warnings`、dispatch-preflight、模型 0 调用、runs 不变 | 修改（追加） |
| `internal/engine/runner_auto_assign_test.go` | AC-14/15/18/23/24 首启、四机授权与满载、桶去重前就绪过滤、AC-19 精确 2m 边界与 B 在线未就绪/心跳、AC-20 立即失败、AC-22 弹性取消并发、AC-24 选型期间恢复就绪、旧 epoch 重连 | 修改（追加） |
| `internal/engine/cloud_pool_test.go` | AC-16 池内未就绪节点不排除同池就绪节点、池外节点不选、平台池额度不变、全池无就绪拒绝、`bindPoolRunner` 重选与无就绪不绑定 | 修改（追加） |
| `internal/repo/run_admission_test.go` | AC-21 未轮到不误杀、轮到后固定失败不占 `occupied` 且后续任务同轮承接；取消与晋升 CAS 并发 | 修改（追加） |
| `internal/repo/run_admission_mysql_test.go` | 既有签名适配（传 `nil`）；MySQL `READ COMMITTED` 下跨连接 `CancelQueuedRun` vs `PromoteQueuedRunsWithAuto` 的固定 MSB 失败/取消 CAS | 修改 |
| `internal/httpapi/microsandbox_admission_test.go` | AC-13/23 绕过预检直接 `/api/runs` 与 `/api/issues/:id/dispatch` 拒绝且无 run 落库；AC-22 HTTP `/api/runs/:id/cancel` 后多轮晋升不启动不占名额 | 新增 |
| `internal/httpapi/assistant_microsandbox_admission_test.go` | AC-06 工具 `isError:true` 拒绝且绑定/旧工作区/runs 不变、Docker 不受影响、普通问答状态保留；AC-07 三类会话在 LOOP 满载时打开成功不占额度；AC-08 运行中复用不重查且冻结快照深比较不变；AC-09 已停 LOOP/已回收工作区复查、失败保留绑定与快照、恢复后可重试 | 新增 |
| `internal/engine/conversation_workspace_test.go`、`runner_sandbox_test.go` | AC-09 引擎重建/恢复兜底、失败保留 `WorkspaceCleanedAt`、就绪后恢复通过；AC-17 Retry 原机复查失败状态不变、运行中 LOOP 不被诊断变化中断 | 修改（追加） |
| FR-005 跨层既有文件（`sop_sandbox_microsandbox_test.go`、`snapshot_deepcopy_test.go`、`assistant_microsandbox_auto_select_test.go`、`assistant_microsandbox_test.go`） | 按计划 7.1 与跨层准入边界迁移：显式标注迁移注释；纯选型断言原样保留；原快照/冻结/201/模型次数断言在目标机 `ready` 前提继续执行；未就绪跨层拒绝另行断言 | 修改 |

**验证命令与真实结果**

环境说明：当前机器未安装 `make`（`/bin/bash: make: 未找到命令`），因此直接执行 `LoopForge/Makefile` 中等价的原始命令（`Makefile` 中 `test = GOCACHE=$(GOCACHE) go test -p=16 ./... -count=1 -timeout=4m`）；本机无原生 Apple Silicon macOS 或真实 `msb` 环境，Docker 与 `mysql:8.0` 镜像可用（已实际运行 MySQL 门控测试）。为让 `internal/httpapi`、`internal/runner` 编译（`web/embed.go` 嵌入 `all:native-chat`），先执行了 `npm --prefix chatbot ci --include=dev --no-audit --no-fund && npm --prefix chatbot run build` 生成被 `.gitignore` 忽略的 `web/native-chat`（`git status` 无前端业务文件变更）。

| 验证命令（均在 `./LoopForge` 下执行，`GOCACHE=/tmp/agentflow-gocache`） | 结果 | 说明 |
| --- | --- | --- |
| `go vet ./internal/engine ./internal/repo ./internal/httpapi` | 通过 | 审查修复后无告警 |
| `go test ./internal/engine -run 'TestMicrosandboxDriverAdmission\|TestDockerAndNativeDriverAdmission' -count=1` | 通过 | 最终审查后随分层套件一并复跑通过 |
| `go test ./internal/engine -run 'Microsandbox\|Sandbox\|AutoAssign' -count=1` | 通过 | FR-005 纯选型断言未改原样通过（约 18–23s） |
| `go test ./internal/engine -run 'Microsandbox\|Sandbox\|AutoAssign\|Preflight' -count=1 -timeout=4m` | 通过 | ok（23.454s，审查修复后） |
| `go test ./internal/repo -run 'Admission\|Auto\|Microsandbox' -count=1 -timeout=4m` | 通过 | ok（SQLite 名额/CAS） |
| `go test ./internal/httpapi -run 'Preflight\|Microsandbox\|WorkspaceOpen\|Dispatch' -count=1 -timeout=6m` | 通过 | ok（8.544s，审查修复后） |
| `go test ./internal/engine -run 'ConversationWorkspace\|Retry' -count=1` 与 `go test ./internal/httpapi -run 'WorkspaceOpen\|Microsandbox' -count=1` | 通过 | Step 6 要求的两条命令均 ok |
| `go test -p=16 ./... -count=1 -timeout=4m`（Makefile `make test` 等价） | **部分失败（12 个用例，均为基线环境既有失败，非本次改动引入）** | 全部 12 个失败用例在干净基线 worktree `9ff2498` 上单独复跑同样失败（已逐包实测）。逐条见下方「基线/环境失败明细」。除这 12 个用例外其余包/用例通过；`web`、`domain`、`schedule` 等均 ok |
| `go test ./internal/engine ./internal/repo ./internal/httpapi -count=1 -timeout=4m`（审查修复后未过滤核心三包） | 通过本次改动相关全部用例（含 3 个基线环境失败） | `internal/repo` ok；`internal/engine` 仅失败基线已证实的 `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`；`internal/httpapi` 仅失败基线已证实的 2 个浏览器用例 |
| MySQL 门控：`AGENTFLOW_TEST_MYSQL_DSN="root:root@tcp(127.0.0.1:33306)/agentflow_it" go test -p=1 ./internal/repo/ -count=1 -timeout=180s`（Makefile `make test-mysql` 等价，临时 `mysql:8.0` 容器用后已删除） | 通过（两次全包运行 + 单测） | 首次全包 ok（147.974s）；审查修复后再次全包 ok（149.743s）；新增 `TestMySQLFixedMicrosandboxPromotionRecheckAndCancelCAS` 单独运行 PASS（4.196s） |

**基线/环境失败明细（12/12 均在干净基线 `9ff2498` worktree 复现，0 个由 FR-006 引入）**：

1. `internal/engine` `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`：git 报 `.git/index.lock 文件已存在`（基线 worktree 同样失败，属本机 git 版本/行为差异）。
2. `internal/gitwork` `TestCIncludesOutputOnFailure`（`不是 Git 仓库`）、`TestDefaultWorkBranchMayStillBeCreated`（`无法找到远程引用`）：基线 worktree 同样失败。
3. `internal/runtime` `TestRestoreProjectAgentGitIndexKeepsAlternatePathLock`、`TestRestoreProjectAgentGitIndexRemovesStaleIndexLock`、`TestRestoreProjectAgentGitIndexKeepsLiveIndexLock`、`TestProjectAgentGitIndexWaitsForBriefLiveLock`、`TestProjectAgentGitIndexLockWaitStopsOnCancel`（均为 `index.lock` 已存在）及 `TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden`：基线 worktree 同样失败（git lock 与 bwrap 挂载环境差异）。
4. `internal/httpapi` `TestMainBotBrowserStartsAndDrivesRunBrowser`（`navigate failed=true`）、`TestBrowserStreamPushesFramesAndRunsCommands`（浏览器流超时）与 `internal/runner` `TestRunnerStartsPanelBrowserInRunSandbox`：基线 worktree 同样失败（容器内无头浏览器运行环境受限）。本节点 FR-006 测试无 `t.Skip`、无环境受阻 skip；MySQL 门控测试全部实际执行并通过。

---

## FR-006 AC-01～AC-24 验收证据表

四层口径区分：① 选型（FR-005）、② 准入（FR-006）、③ 获得名额与名额调度/绑定（既有）、④ 真实虚拟机启动（FR-007/008，本期不验收）。所有证据均**未**引用运行时 `unsupported driver "microsandbox"` 错误。

| AC 编号 | 测试函数名与包路径 | 验证层级 | 关键断言结果 | 证据状态 | 备注 |
| --- | --- | --- | --- | --- | --- |
| AC-01 | `TestMicrosandboxDriverAdmission/supported_platforms_and_version_boundary_pass`（`internal/engine`）；`TestMicrosandboxStartFixedRunnerNeverSwitchesMachine`（`internal/engine`） | 准入（权限/容量约束衔接） | Linux `amd64/x86_64/arm64/aarch64` 与 `darwin arm64/aarch64`、版本 `0.14.0`/`0.14.1`/`0.15.0`/`1.0.0` 且当前 `OnlineSeq` Doctor+Docker 双过时 `allowed=true`；测试前夹具自检 `MicrosandboxEffectiveReady=true` | 已验证（平台判定+真实 repo epoch 报告持久化）；原生 Apple Silicon 真机端到端探测与 VM 运行为**待真机联调** | 通过准入后仍由既有权限与名额桶规则约束（AC-07 反向证明对话豁免） |
| AC-02 | `TestMicrosandboxDriverAdmission/unsupported_arch,_outdated_or_unknown_version_diagnostics`（`internal/engine`） | 准入/诊断 | `darwin amd64`、`darwin x86_64`、Windows、`armv7` 报平台架构不支持；`0.13.9` 报低于 `0.14.0`；空/非法版本报“无法识别”，且即使上报 Doctor/Docker=false 文案也不含 `msb doctor`/`Docker 服务` | 已验证 | 顺序与 `ClassifyMicrosandboxSupport` 一致 |
| AC-03 | `TestMicrosandboxDriverAdmission/missing_incomplete_or_stale_epoch_reports_never_borrow_pool_readiness`（`internal/engine`）；`TestMicrosandboxAutoAssignReconnectStaleEpochNotAdmitted`（`internal/engine`） | 准入 | 无报告、仅有版本（`CheckedAt=nil`）、重注册后 `online_seq` 变化但报告仍为旧 `OnlineSeq` 均拒绝并提示尚无本次上线周期有效检查结果；同池兄弟机就绪使 `BuildPlatformMicrosandboxView.ReadyCount=1` 时目标单机仍判未就绪；重连旧 epoch 不进 `autoAssignPlan` | 已验证 | 不读取客户端 `ready`、不用池汇总或历史 `ready` |
| AC-04 | `TestMicrosandboxDriverAdmission/doctor_docker_single_and_double_failure_diagnostics`（`internal/engine`）；`.../CheckMicrosandboxRunnerStart_honors_detail_permission`（`internal/engine`） | 准入/诊断/权限门控 | Doctor 失败仅含 `msb doctor`；Docker 失败含 Docker 服务与当前用户访问权限且不含 `msb doctor`；双失败两者兼具；`detailAllowed=false` 不泄露单机诊断，非属主 `canViewRunnerDiagnostics` 为 false；预检无权者给通用原因 | 已验证 | 文案复用 FR-004 固定模板，无凭据/环境变量 |
| AC-05 | `TestDockerAndNativeDriverAdmission`（`internal/engine`）；`TestConversationMicrosandboxAdmissionOpenAndReuse`（`internal/httpapi`）；既有 Docker/Native/Sandbox/CloudPool/Retry 全套回归 | 准入/回归 | Docker 远程默认 `allowed=true`、本机 `localDockerOK` 与原条件一致；Native `SupportsNativeSandbox`/`localNativeOK` 不变；A MSB 未就绪时同机 Docker 工作区仍正常打开；非 MSB `checkAutoRunReachable` 原函数体未改 | 已验证 | `bindPoolRunner` 非 MSB 分支原条件保留 |
| AC-06 | `TestConversationMicrosandboxAdmissionOpenAndReuse`（`internal/httpapi`）；`TestMicrosandboxStartFixedRunnerNeverSwitchesMachine`（`internal/engine`） | 对话工作区状态/准入 | 绑定 A 未就绪且 B 就绪时 `workbench_workspace_open` 经 `callTool` 返回 `isError:true` 且文案含原因；不新建 run、不换 B、`conv.WorkspaceRunID` 与 `s.workspaceRunID` 不变、旧工作区 `waiting` 且未清理未取消、不在旧环境执行本次命令；`workspaceStartFailed` 未置位、RuntimeMode 未被切走，Docker 仍可用 | 已验证 | 离线 A 亦走同样拒绝（准入覆盖 `Status != online`） |
| AC-07 | `TestConversationMicrosandboxLoopCapacityDoesNotLimitConversation`（`internal/httpapi`） | 对话工作区状态/名额调度 | 绑定机 `RunLimit=1` 且 LOOP `OccupiedRuns=1` 满载时，项目对话、个人对话、任务式普通会话三类打开 MSB 工作区均成功且 `Status="waiting"`、`IsWorkspace()`；前后 `OccupiedRuns=1`、`QueuedRuns=0` 不变 | 已验证 | 准入函数不含 `RunLimit`/`LoadSnapshots` 拦截，沿用 `Kind=workspace` 豁免 |
| AC-08 | `TestConversationMicrosandboxAdmissionOpenAndReuse`（`internal/httpapi`） | 对话工作区状态 | 打开后把报告改 Doctor/Docker 失败，复用当前工作区与切入另一未清理 `waiting` 工作区均成功复用同一 `runId`、`Reused=true`；`SandboxSnapshot` 深比较不变；运行状态未受影响 | 已验证 | `bindConversationWorkspace` 的 `reusableLive` 跳过与 `ensureConversationWorkspace` 未清理 early-return 双重保证 |
| AC-09 | `TestConversationMicrosandboxStoppedAndBorrowedWorkspaceRecheck`（`internal/httpapi`）；`TestMicrosandboxWorkspaceRebuildAdmissionBlocksUntilRunnerReady`（`internal/engine`） | 对话工作区状态/准入 | 接入已停止 LOOP 工作区与打开已回收（`WorkspaceCleanedAt` 非零）工作区在未就绪 A 上失败，绑定保持原值、目标冻结 MSB 快照不变；A 恢复当前周期 ready 后接入成功且驱动/资产 ID 不变；引擎 `restoreCheckpointBeforeExecution` 与 `EnsureConversationWorkspace` 兜底在失败时保留 `WorkspaceCleanedAt`，恢复后可执行通过 | 已验证 | 含 `h.workspaceExecutionRunner` 原机复查 |
| AC-10 | `TestPreflightSandboxClassifierDetermination`、`TestPreflightMicrosandboxFixedRunnerBlockerAndRecovery`、`TestPreflightMicrosandboxPreferredAndMultiCandidateWarning`、`TestPreflightMicrosandboxAutoAssignAndPool`（`internal/engine`）；`TestHTTPPreflightMicrosandboxBlockerAndWarnings`（`internal/httpapi`） | 选型保留/准入 | 显式绑定、唯一有效仓库首选、唯一合法候选三种来源未就绪均 `err != nil`/`Blocker != ""` 且 `Sandbox` 仍为 MSB；HTTP `/api/runs/preflight` 与 `/api/issues/:id/dispatch-preflight` 均 200 `blocker != ""`；模型调用 0、`Runs()` 不变、负载不变；恢复 ready 不改参数重检 `Blocker == ""` | 已验证 | 排序首项不作确定依据由分类器单测锁定 |
| AC-11 | `TestPreflightSandboxClassifierDetermination`、`TestPreflightMicrosandboxPreferredAndMultiCandidateWarning`（`internal/engine`） | 选型保留/准入 | 多合法候选含 MSB（即使 rank 0/预览首项为 MSB）`determined=false`；无就绪时 `err==nil`、`Blocker==""`、`Warnings` 含“潜在风险”与 `Microsandbox`，模型调用 0；候选不移除、不降优先级（FR-005 候选/排序测试原样通过） | 已验证 | Q7 |
| AC-12 | `TestPreflightMicrosandboxAutoAssignAndPool`（`internal/engine`）；`TestHTTPPreflightMicrosandboxBlockerAndWarnings`（`internal/httpapi`） | 准入/名额调度（只读） | 就绪机有容量时无排队警告；满载（`occupied>=limit` / `RunLimit` 满）时 `Blocker==""`、`Warnings` 含“排队”；预检前后 `Runs()`、`queued` 行数、`LoadSnapshots` 完全一致（不入队、不预占名额） | 已验证 | Q13 原 `Warnings` 字段 |
| AC-13 | `TestHTTPMicrosandboxAdmissionBypassesPreflight`（`internal/httpapi`）；`TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation`（`internal/engine` 迁移用例） | 准入 | 预检通过后把 A 改未就绪，`POST /api/runs` 返回非 201 且 `len(Runs())` 不变；绕过预检直接 `POST /api/issues/:id/dispatch` 也拒绝且无 run 落库；错误含 MSB 原因 | 已验证 | 服务端独立重判，不信任预检 |
| AC-14 | `TestMicrosandboxStartFixedRunnerNeverSwitchesMachine`（`internal/engine`）；`TestHTTPMicrosandboxAdmissionBypassesPreflight`（`internal/httpapi`） | 准入/名额调度 | 手动指定 A（`ExecutionPinned`）与需求/流程绑定（`IssueRunnerID`→`WorkflowRunnerPinned`）在 A 未就绪 B 就绪时拒绝、无新 run、不排队、不换 B；A 就绪后两条路径均成功且 `ExecutionRunnerID==A.ID` | 已验证 | 对话工作区约束 A 同走固定分支（`ExecutionPinned=true` 且 `WorkspaceRunID` 约束在绑定检查中保证同机） |
| AC-15 | `TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity`（`internal/engine`）；`TestMicrosandboxAutoAssignPoolNodesNotCollapsedBeforeReadiness`（`internal/engine`） | 准入/名额调度 | A 空闲未就绪、B 就绪有名额、C 就绪满载（RunLimit=1 已占满）、D 就绪但未共享给项目：仅 B 立即承接；池场景 30 次随机均不错误绑定未就绪节点或误拒；多候选沿用 `rankAutoAssignCandidates` 与 `TryAdmitRunOnCandidate` | 已验证 | 审查修复平台桶去重前置问题 |
| AC-16 | `TestMicrosandboxCloudPoolAdmissionOnlyReadyInScope`（`internal/engine`）、`TestBindPoolRunnerMicrosandboxSkipsUnreadyPoolNode`（`internal/engine`）、`TestPreflightMicrosandboxPoolTargetSummary`（`internal/engine`） | 池绑定/准入/名额调度 | 池节点 A 未就绪、B 就绪、C 属其他 label：首次池分配与 `bindPoolRunner` 均只落 B，C 不入选；`PlatformRunnerRunLimit` 不变；单节点未就绪不排除同池 B；全池无就绪时预检 Blocker（汇总文案不含节点 ID/名称）且首次启动拒绝；`previous` 在线未就绪且无进度改选 B | 已验证 | 保留 `eligiblePoolRunners`/`poolRunnerCapable` 与 `platform` 桶约束 |
| AC-17 | `TestMicrosandboxLoopRetryAdmissionRechecksOriginalRunnerAndDoesNotInterruptRunning`（`internal/engine`） | 准入/运行状态 | 已启动 LOOP 在诊断转差后保持 `running` 不被 `promoteQueuedRuns` 中断；显式 `Retry` 在原机 MSB 未就绪时返回错误且原 `Status`、`Nodes[work]`、`Attempt`、冻结快照均不变；`checkMicrosandboxRetryAdmission` 在原机恢复当前周期就绪后通过 | 已验证（固定/项目自动原机分支；池 Retry 复用同一 `readyMicrosandboxPoolRunners` helper） | `ParentRunID != ""` 子嵌套跳过；不在 `executeSOPNode` 加逐节点检查 |
| AC-18 | `TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity`、`TestMicrosandboxAutoRunReachableAllOnlineUnreadyFailsImmediatelyAndDequeueSkipsUnready`、`TestMicrosandboxAutoAssignPoolNodesNotCollapsedBeforeReadiness`（`internal/engine`） | 名额调度 | 全就绪目标满载首次提交返回 `Status="queued"` 且含 `run.queued` 原因事件（固定桶满载也走原 `markRunQueued`）；未就绪 A 释放名额触发晋升时 R 仍保持 `queued` 且不绑定 A；FIFO 由 `promoteBucket` 原排序与 revision 守卫保证（既有 `TestAutoAssignElasticPromotionMergesFixedFIFO` 回归通过） | 已验证 | 首次无就绪绝不入队（AC-23 测试同步覆盖） |
| AC-19 | `TestMicrosandboxCheckAutoRunReachableGraceAndOnlineUnready`、`TestMicrosandboxAutoRunOfflineGraceIntegrationInDB`、`TestMicrosandboxAutoAssignReconnectStaleEpochNotAdmitted`（`internal/engine`） | 名额调度/离线宽限 | 受控 `now`：`graceStart+2m` 返回 `""`、`graceStart+2m+1ms` 返回超时原因；`graceStart=max(QueueEnteredAt, 离线机 offlineSince)` 不计入之前排队时长；B 在线未就绪及心跳更新不影响起算与 2m 边界；宽限内 B 恢复就绪返回 `""`（有容量即 `autoAssignPlan` 承接，满载由既有桶继续排队）；A 重连仅 `online_seq` 递增未重报时仍不判就绪/不分配；DB 层超宽限经 `PromoteQueuedRunsWithAuto` 落 `failed/unstarted`、`RunEventFailed`、冻结 `SandboxSnapshot` 驱动仍为 `microsandbox` | 已验证 | 复用既有 2s claim loop/`PromoteQueuedRunsAsync`，无新增计时器 |
| AC-20 | `TestMicrosandboxAutoRunReachableAllOnlineUnreadyFailsImmediatelyAndDequeueSkipsUnready`（`internal/engine`） | 名额调度 | 部分在线未就绪而仍有其他就绪机时不失败、不误分到未就绪机（未就绪机释放名额保持 `queued`）；全部候选在线且均未就绪时下一次 `promoteQueuedRuns` 立即落 `failed/unstarted` 和 `RunEventFailed`（入队仅毫秒级，不等 2 分钟），快照驱动不变 | 已验证 | `offline` 为空且无 `readyOnline` 分支 |
| AC-21 | `TestFixedMicrosandboxPromotionRecheckFailureFreesQueueTurn`、`TestFixedPromotionCancelConcurrencyDoesNotDoubleStart`（`internal/repo`）；`TestMySQLFixedMicrosandboxPromotionRecheckAndCancelCAS`（`internal/repo`，真实 MySQL 8.0） | 名额调度 | 桶仍满未轮到时固定 MSB 行保持 `queued` 不误杀；释放占用后轮到即置 `failed/unstarted`、写含原因的 `RunEventFailed`、`ExecutionRunnerID` 仍为 A（不换机、无宽限）、`OccupiedRuns` 不含它，紧随的排队任务同轮晋升；`OnAutoRunFailed` 恰好一次；MySQL 跨连接并发取消与晋升后结果收敛且无重复占名额 | 已验证（SQLite + MySQL 8.0） | 复查读取在事务外预计算避免嵌套连接死锁（D8） |
| AC-22 | `TestHTTPMicrosandboxQueuedCancelNeverPromotes`（`internal/httpapi`）；`TestFixedPromotionCancelConcurrencyDoesNotDoubleStart`、`TestMySQLFixedMicrosandboxPromotionRecheckAndCancelCAS`（`internal/repo`）；`TestMicrosandboxElasticCancelVsPromoteConcurrency`（`internal/engine`） | 名额调度/取消 | 固定桶与 `project-auto` 桶排队 MSB 运行经 `POST /api/runs/:id/cancel` 均 200 并落 `cancelled/unstarted`；释放全部占用名额并多次晋升后仍为 `cancelled`、无 `run.started` 事件、`OccupiedRuns` 不含它；取消与晋升并发 CAS 安全 | 已验证（含 MySQL 并发） | 完全复用原 `CancelQueuedRun`/`Engine.Cancel` |
| AC-23 | `TestMicrosandboxStartAC23NoFallbackAcrossThreeSources`（`internal/engine`）；`TestHTTPMicrosandboxAdmissionBypassesPreflight`（`internal/httpapi`）；`TestConversationMicrosandboxAdmissionOpenAndReuse`（`internal/httpapi`）；FR-005 迁移测试 `assistant_microsandbox_auto_select_test.go` | 选型保留/准入 | 显式指定、有效仓库首选（模型调用 0）、Agent 模型选定（模型调用恰好 1 次）三种来源在目标无就绪且 Docker 候选存在时全部拒绝、不新增 run/排队行；Microsandbox 资产 `driver` 不变、仓库 `PreferredSandboxID` 与个人 `WorkspaceDriver` 偏好不变；对话新建拒绝后不创建降级 Docker run | 已验证 | 对话既有资产变更保护在偏好测试中同步断言 |
| AC-24 | `TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity`（选型期间回调置 A 为当前周期 `ready`）、`TestMicrosandboxStartAC23NoFallbackAcrossThreeSources`（固定机恢复 ready 后同参数放行）、`TestConversationMicrosandboxAdmissionOpenAndReuse`（对话恢复后按原 MSB2 打开）（`internal/engine` / `internal/httpapi`） | 选型/准入 | 选型时未就绪，准入前获得同 `OnlineSeq` 当前周期有效就绪报告后，按原选定的 MSB 资产 ID、驱动与原约束机器 A（或授权范围内就绪机）继续 | 已验证 | 固定机不跨到 B，自动分配仅用授权内就绪机 |

### NFR-001～NFR-005 与 Q1～Q14 核对结果

| 约束 | 核对结果 | 证据/说明 |
| --- | --- | --- |
| NFR-001 复用已有报告与调度节奏，零新增同步 Doctor/模型/采集/轮询 | 已满足 | 准入全为内存谓词 + 既有 repo 主键/批量只读查询；预检测试断言 `SelectSOPSandbox` 调用 0；复用既有 `promoteQueuedRuns`（2s claim loop）与 `PromoteQueuedRunsAsync` |
| NFR-002 服务端独立准入；权限/不扩大范围/不泄露 | 已满足 | 启动/派发/出队/对话绑定写库前均服务端重判；`autoAssignCandidates`/`CanUseRunner`/`canAssignProjectRun` 授权未改；单机诊断经 `detailAllowed`（`CanUseRunner`/`CanUseConversationRunner`）门控；池错误不点名节点；文案仅 FR-004 固定模板无凭据/env |
| NFR-003 预检只供当次展示；运行中不中断；失败/取消/并发不重复启动、不丢修改、不永久占名额 | 已满足 | 对话在写 checkpoint/绑定/建 run 前返回错误；Retry 在状态变更前返回；晋升沿用桶锁+`status='queued' AND revision=?` CAS，固定失败与取消并发测试及 MySQL 跨连接测试通过；无任何扫描终止运行实例逻辑 |
| NFR-004 统一轻量准入接口，三驱动分别实现；原交互零新增 | 已满足 | `sandboxDriverAdmission` 单方法接口 + 3 个 struct 实现，只返回 `allowed/reason`；权限、选型、排序、并发与排队仍归原流程；复用 `Blocker`/`Warnings`、HTTP `error` JSON、MCP `isError:true`、运行事件与详情、取消接口 |
| NFR-005 最小改动与复用约束 | 已满足 | 仅 10 个指定生产 Go 文件变更；`selectSOPSandbox`/`selectSOPSandboxForTargets`/`prepareAutoAssign` 签名未变，`candidateSupportsSandbox` 对 MSB 仍 `true`；FR-005 纯选型测试断言一行未改；未新增队列/计时器/轮询/路由/字段/状态/事件/SQL |
| Q1～Q14 | 已满足 | 全部 MSB 选型统一准入（Q1）；直接复用 `MicrosandboxEffectiveReady`（Q2）；对话不占 LOOP 额度（Q3）；自动分配限原授权范围沿用负载（Q4）；沿用原名额/队列/取消并出队复查（Q5）；不采物理内存（Q6）；预检未确定仅警告、确定无就绪阻塞（Q7）；Docker 离线/排队机制上补 MSB 校验，固定出队不跨机不加宽限（Q8）；统一轻量接口（Q9）；运行中复用不重查、重启/恢复重查（Q10/Q11）；诊断复用 FR-004 且按权限展示（Q12）；交互零新增（Q13）；AC-19 在线未就绪 B 不影响计时、2m 边界含等于（Q14） |

---

## 对抗性代码审核记录（Standards / Spec 双轴并行 + 修复迭代）

- 审查提交基线：`fixed point = 9ff24981dee8b2102c702ec2894b968005d99218`；审查第一轮覆盖提交 `d0f1146`（修复提交 `a346e05` 在其后）。
- 审查方式：两个独立 `general-purpose` sub-agent 并行审查（互不共享结论），分别按 `AGENTS.md`/`CONTRIBUTING.md` + Fowler smell 基线（Standards 轴）与 `requirement.md` 全部 AC/NFR（Spec 轴）执行，各自运行了针对性 `go vet` 和包内定向测试（未跑全量套件、未改生产代码，Spec 代理写的 2 个临时复现测试验证后已删除）。

### Standards 轴报告汇总

- 结论：无硬性仓库规范违规（生产文件恰为计划 10 个；未给 `Store` 加方法；repo 方法均在 `RunsRepo`；handler 归属未变；无迁移/seed/新状态类型；Docker/Native 原谓词与时机保留；事务内无嵌套 DB 连接查询，`OnAutoRunFailed` 在事务提交后调用）。`go vet ./internal/engine ./internal/repo ./internal/httpapi` 通过；定向 `Admission|Auto`、`Microsandbox|Admission|Reachable|Preflight`、`ConversationWorkspace|Retry`、`AutoAssign|CloudPool`、`Microsandbox|Preflight|WorkspaceOpen` 测试均 ok。
- 发现 2 条判断性 minor（无 blocker/major）：
  1. **已修复**：每次 `PromoteQueuedRunsWithAuto` 对所有非弹性桶（含纯 Docker/Native 满员桶）无条件全列 `Find` + `runFromRow` 反序列化计算 `fixedFail`，且多带了 `quota_bucket IS NULL` 分支，增加每 2s 调度循环开销。修复（commit `a346e05`）：仅在桶当前非满员时预计算（`limit/occupied` 只读检查）；`fixedQueueFailures` 严格对齐 `admissionBuckets` 条件并用 `Select` 限定 `id, kind, quota_bucket, quota_exempt, execution_context, snapshot` 必要列。验证：`go test ./internal/repo -run 'Admission|Auto|Fixed'` ok，MySQL 全包复跑 ok。
  2. **保留签名**：`CheckMicrosandboxRunnerStart(projectID, userID, ...)` 形参 `projectID/userID` 未在函数体内直接使用（门控由调用方 `detailAllowed` 决定）。该签名是 `plan.md` 1.3 明确指定的契约，保留未改。

### Spec 轴报告汇总与处置（对抗式验收核对）

- 发现 3 条（1 blocker + 2 minor）：

1. **[blocker，已修复] AC-15/16/18/23：`prepareAutoAssign` 先按 `platformAdded` 把所有 `shared=false` 平台节点随机去重为 1 个代表，MSB 就绪过滤在去重后进行。** 当池内 P1 未就绪、P2 就绪且 `platformAutoCandidates` 随机代表抽中 P1（或本机伪候选）时，即使 P2 就绪有空额也会误报“无 Microsandbox 就绪机器”拒绝启动（审查代理实测 20 次误拒 12 次）。
   - 处理（TDD）：新增 `TestMicrosandboxAutoAssignPoolNodesNotCollapsedBeforeReadiness`（RED：iteration 0 即误拒）→ 修复 `admitMicrosandboxRunStart` 在 `autoAssign` 分支改用桶去重前的 `generalAutoAssignCandidates` 全量原授权通用候选，逐台实时 `repo.Runner` 重读并过滤 MSB 就绪后，再对非共享候选做 `platform` 桶单代表去重（GREEN：连续 30 次随机全部成功且只选就绪 P2；P2 就绪但 `platform` 桶满时正确入队 `queued`）。同时通过原 `Microsandbox|Sandbox|AutoAssign|Preflight` 全量回归。
2. **[minor，保留 plan 指定公式并说明依据] AC-19/Q14：`offline` 集合内所有离线兼容机的 `runnerOfflineSince` 取最大值，从未就绪机随后离线理论上可把 `graceStart` 推后。** 处置依据：① `plan.md` 5.2 与 `design.md` D9 明确指定 `offline` 收集所有通过 `planAutoAssignCandidate` 的离线候选并取 `max`；② Q8 明确要求“完全沿用现有 Docker 离线处理机制，仅补充 Microsandbox 就绪校验”，原 Docker `checkAutoRunReachable` 同样对全部离线兼容机取 `max`；③ AC-19 首段与 Q14 定义的“不能阻止、重置或延长计时”的对象是**在线但一直未就绪的机器**（“B 仅保持在线”“在线但一直未就绪的机器”），代码对在线未就绪机既不放入 `offline` 也不置 `readyOnline`，Q14 场景已被精确 2m/`+1ms` 与心跳测试覆盖。为避免违背上游定稿算法，未自行发明基于报告 epoch 偏移的额外离线机分类规则。
3. **[minor，保留 D8 事务边界并说明依据] AC-21：固定行 `fixedFail` 在桶锁事务外预计算，从预计算到事务内轮到该行之间存在极短状态窗口（机器在窗口内恢复或失格而 `run.revision` 不变）。** 处置依据：① `plan.md` 5.4 与 `design.md` D8 明令“严禁在 `promoteBucket` 事务内调用 `e.repo.Runner` 或另开 DB 连接查询”，原因是 SQLite 单连接测试外层桶锁事务内另开连接查询会死锁/忙等并破坏锁顺序；② 预计算紧邻 `promoteBucket`（同一 `PromoteQueuedRunsWithAuto` 循环内、间隔毫秒级），且 `fixedQueueFailures` 本身在事务外即时读取 `repo.Runner`（不是用旧启动快照），失败后也不会误启动，命中与否均由 `status='queued' AND revision=?` CAS 保护，NFR-003 的“不重复启动、不永久占名额”硬不变量不受影响。MySQL `READ COMMITTED` 跨连接取消/晋升 CAS 测试通过。

### 对抗式边界自审补充（自查已执行）

- **缓存过期对抗**：模型选型期间目标机报告变化 → 启动 `autoAssign` 与固定机准入均重新 `repo.Runner` 读取，不信 `candidates` 缓存快照（AC-24 测试锁定）。
- **桶代表坍缩对抗**：多平台节点同属 `platform` 桶但 MSB 就绪状态不同 → 先在桶去重前做 MSB 就绪过滤（blocker 修复测试 30 次随机循环锁定）。
- **越权诊断泄露对抗**：非属主用户、未共享项目成员、Viewer 不获得单机 FR-004 Doctor/Docker 详情；池预检 blocker 不含节点 ID/名称。
- **预检与直启不一致对抗**：预检通过后再失格、跳过预检直 POST 均服务端拒绝且零 run 落库（AC-13 测试锁定）。
- **并发取消/晋升对抗**：固定队列和弹性队列都验证了取消与晋升交错后不出现“已取消又启动”或名额残留（SQLite + 真实 MySQL 8.0）。

### 功能影响范围

#### 直接变更的功能
- Microsandbox LOOP 预检（`/api/runs/preflight`、`/api/issues/:id/dispatch-preflight`）：已确定 MSB 无就绪阻塞、多候选风险警告、满载排队警告 —— 已验证（引擎 + HTTP 测试）。
- Microsandbox LOOP 首次启动与需求派发（`/api/runs`、`/api/issues/:id/dispatch` → `StartWithRepositories`）：固定 A 只查 A、项目自动仅就绪候选参与既有名额/排队、平台池按原范围就绪节点分配 —— 已验证。
- 平台机器池实际绑定（`bindPoolRunner`）与 LOOP 显式 `Retry`：池绑定仅落 MSB 就绪节点；Retry 在原机未就绪时不改变运行状态 —— 已验证（单测层；真实执行环境启动属 FR-007/008）。
- 队列出队与可达性检查（`PromoteQueuedRunsWithAuto` 回调）：MSB 计划仅匹配就绪桶目标；在线未就绪/离线宽限/固定出队复查按 AC-18～AC-21 执行 —— 已验证（SQLite + MySQL 8.0）。
- 对话 `workbench_workspace_open` / `bindConversationWorkspace` / 引擎恢复重建 / 定时任务会话入口：新建与重启/恢复按绑定机准入，运行中复用不重查，失败保留原绑定/快照/未提交文件 —— 已验证到绑定与恢复准入层（不触发真实 VM）。

#### 可能受影响的关联功能
- Docker / Native 的 LOOP 启动、预检、池绑定、排队与晋升、对话工作区复用/恢复、Retry：生产路径均保留非 MSB 原分支；通过既有全量回归验证（Docker/Native 相关测试全部通过，仅 12 个基线环境失败项与本次无关）；MySQL 名额全包通过。
- FR-005 Microsandbox 选型：纯选型断言（候选、偏好优先级、仓库首选冲突、排序、模型调用次数与超时回退、冻结资产）原样未改并全部通过；跨层端到端断言按计划迁移并在 `ready` 下保留全部冻结快照/事件断言。
- 未验证的关联环节（明确标注）：真实 Microsandbox 虚拟机启动、镜像构建/导入、运行中进程管理属 FR-007/FR-008，本基线运行时对 `microsandbox` fail-closed，相关端到端 VM 运行未验证、也未将其报错计入任何验收结论。

---

## 交付边界与待验证事项

1. **验证到准入与调度结果为止**：本节点只验证选型保留、驱动准入、机器/池绑定、名额获取/排队、出队拦截或晋升、取消落库与事件展示。区分了“选型（FR-005）—准入（FR-006）—获得名额（既有调度）—真实虚拟机启动（FR-007/FR-008）”四层。
2. **不采集物理内存（Q6）**：未采集宿主机剩余内存、未做容量预测；物理/虚拟化内存不足导致的运行失败由原 PRD 移交后的 **FR-008** 负责，镜像构建与导入由 **FR-007** 负责。
3. **运行时驱动未实现错误未充当证据**：当前基线 `internal/runtime` 尚未构造真实 Microsandbox 沙箱（fail-closed）；本报告所有测试断言均落在准入、落库状态、名额、事件、绑定与快照层面，**没有任何一条 AC 证据引用运行时 `unsupported driver "microsandbox"` 错误**。
4. **待真机联调（非阻塞外部环境项，如实单列）**：
   - 原生 Apple Silicon macOS（darwin/arm64）真机上的 Runner/msb 上线周期探测与 Microsandbox 启动端到端联调（本期 darwin/arm64 证据为 `MicrosandboxPlatformSupported` 平台矩阵 + 真实 repo `OnlineSeq` 报告持久化与 `MicrosandboxEffectiveReady` 链路自动化测试）。
   - Linux 真机 Runner（≥0.14.0）+ 真实 `msb doctor` / Docker 守护进程联动的探测上报与 VM 运行（同属 FR-007/FR-008 联调阶段）。
5. **基线环境测试受阻项（与 FR-006 无关，已基线复证）**：本机 `git`（`index.lock` 行为/远端引用错误）与容器内无头浏览器环境导致全量 `go test -p=16 ./...` 中 12 个用例失败，已在干净基线 `9ff2498` 逐一复现同样失败；未将这些失败写成通过，也未跳过或删除任何测试。本机无 `make` 可执行文件，已直接执行 Makefile 内原始命令；Docker 可用的前提下 MySQL 8.0 全包 `internal/repo` 测试已实际执行并通过（两次全包 + 新增跨连接 CAS 单测）。
