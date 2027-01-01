# FR-006 测试验证报告 · 对话与 LOOP 的 Microsandbox 调度准入与容量排队

- 节点：全栈开发 LOOP-测试验证
- 日期：2026-12-31
- 需求身份：平台工作项 `issue-1798644295875259549`，SPEC v0.3（Q1～Q14 定稿）
- 被测对象：`./LoopForge` 分支 `feature/requirement-10-20261230-1526`，提交 `a346e05`（实现 `d0f1146` + 审查修复 `a346e05`），fixed point `9ff24981`
- 结论：**通过（含环境既有失败与明确未验证范围，见 §7、§8）**。FR-006 全部 24 条 AC 在准入/调度层均有真实执行的自动化测试证据且全部通过；MySQL 8.0 真实数据库门控全包通过；全量套件 12 个失败均在干净基线独立复现，与本次改动无关。本节点未修改任何生产或测试代码。

---

## 1. 上游产物清单与核对结果

| 产物 | 路径 | sha256（前 16 位） | 字节 | 核对结果 |
| --- | --- | --- | --- | --- |
| requirement.md | `.agentflow/inputs/agent-mxirq69c-37yk/requirementmd.md` | `b7e1177c34e9a4fd` | 33970 | 一致，可读。AC-01～24、NFR-001～005 作为验证依据 |
| design.md | `.agentflow/inputs/agent-mxirrfvb-na1o/designmd.md` | `c8b299bdee8d5ff9` | 136566 | 一致，可读（仅抽查与测试边界相关章节：D6/D8/D9 与「FR-005 既有测试断言边界迁移说明」） |
| plan.md | `.agentflow/inputs/agent-my000ieb-87vp/planmd.md` | `3d04b48e6fa16b43` | 22365 | 一致，可读。7 个步骤的测试命令作为本报告分层命令基线 |
| approval decision ×2 | `.agentflow/inputs/approval-mxirqkiw-6uy5/decision.md`、`approval-mxirrn2e-trg3/decision.md` | `98fef50e2a0cc702` | 58 | 一致：「人工批准继续」 |
| implement.md / implementation.md | `.agentflow/inputs/implement/implement.md`、`implementationmd.md`；工作区副本 `implementation.md`、`docs/spec/implementation.md` | `0d2aa1c1deb0427b` | 47007 | 四份副本 `cmp` 逐字节一致。含 AC 证据表与审查记录 |
| repository-patch | 运行工作区 `./LoopForge`（无存储 diff） | — | — | `git status` 干净；`git diff --stat 9ff2498..HEAD`：25 个文件 +3013/-64（与清单一致） |
| test_case.md / review.md | — | — | — | **不存在**。上游未产出独立测试用例文件；评审记录内嵌于 implementation.md「对抗性代码审核记录」。本报告以 implementation.md 的 AC 证据表为用例索引，并逐条独立执行 |

产物之间未发现矛盾：requirement.md 的 AC 与 plan.md 的测试点、implementation.md 的证据表在范围上一致；implementation.md 声明的 12 个基线失败、`make` 缺失、Docker/MySQL 可用等环境描述与本节点实测相符（见 §6）。

## 2. 独立测试环境

| 项目 | 配置 |
| --- | --- |
| 执行器 | Linux `x86_64`（Fedora kernel 7.3.9），非 git 仓库的运行工作区 |
| Go 工具链 | `go1.26.12 linux/amd64`（go.mod 要求 ≥1.26.12，`GOTOOLCHAIN=auto`） |
| 独立缓存 | `GOCACHE=/tmp/fr006-test/gocache`、`GOMODCACHE=/tmp/fr006-test/gomodcache`（全新空目录，首次运行重新下载全部模块，不依赖开发者本机缓存） |
| 前端嵌入资产 | `web/native-chat`、`chatbot/node_modules` 为 `.gitignore` 忽略的构建产物，上游已构建；本节点直接复用（未重新构建前端，前端不在本次改动范围内）。基线 worktree 复制同一份资产以保证可比 |
| 数据库（SQLite） | 测试内置 `repo.OpenTest()` 临时库，无需外部服务 |
| 数据库（MySQL 8.0 门控） | 独立 Docker 容器 `fr006-verify-mysql`（镜像 `mysql:8.0` → 实际 `8.0.46`，`REPEATABLE-READ`），绑定 `127.0.0.1:33307`（避免与 Makefile 默认 33306 冲突），临时 root 口令仅用于该一次性容器，测试后已删除；日志中 DSN 已脱敏 |
| 未安装工具 | `make`（直接执行 Makefile 内等价原始命令）；C 编译器（`gcc/cc/clang` 均缺失 → `-race` 不可用，见 §8） |
| 隔离性 | 不连接生产、不修改执行器全局配置、未推送远端、未创建 PR；仓库工作树测试前后均为 0 修改 |
| 基线对照 | `git worktree add --detach /tmp/fr006-test/baseline 9ff2498`（fixed point），用于独立复现失败；测后已移除 |

## 3. 测试范围

**覆盖**：FR-006-01～05 全部 AC-01～AC-24（准入/选型保留/名额调度/池绑定/对话工作区状态/取消层）；NFR-001～005 的可自动化部分；FR-005 选型断言回归；Docker/Native 原路径回归；`go vet`、`go build`、全量 `go test ./...`；MySQL 8.0 真实库门控全包。

**不覆盖（按需求边界）**：真实 Microsandbox 虚拟机启动、镜像构建/导入、宿主机内存不足失败（FR-007/FR-008）；原生 Apple Silicon macOS 真机与真实 `msb doctor`/Runner 联调（见 §8）。

**变更范围审计（NFR-005）**：`git diff 9ff2498..HEAD -- . ':!*_test.go'` → 恰为计划列出的 10 个 Go 文件（743+/42-）；`migrations/`、`web/`、`chatbot/`、`*.sql` 零改动；生产 diff 中未新增 HTTP 路由、`RunEvent*` 常量、状态类型或配置项（唯一新增的状态字符串是 CAS 更新到既有值 `status='failed'`/`admission_state='unstarted'`）；测试文件未新增 `t.Skip`。

## 4. 实际执行命令与退出码

全部在 `./LoopForge` 下执行，`GOCACHE`/`GOMODCACHE` 按上表。日志保存于 `docs/spec/evidence/NN-*.log`。

| # | 命令 | 退出码 | 结果 |
| --- | --- | --- | --- |
| 01 | `go vet ./internal/engine ./internal/repo ./internal/httpapi` | 0 | 无告警 |
| 02 | `go test ./internal/engine -run 'TestMicrosandboxDriverAdmission\|TestDockerAndNativeDriverAdmission' -count=1 -v` | 0 | 2 顶层 / 19 子用例全部 PASS |
| 03 | `go test ./internal/engine -run 'Microsandbox\|Sandbox\|AutoAssign' -count=1` | 0 | ok 23.3s（FR-005 选型回归） |
| 04 | `go test ./internal/engine -run Preflight -count=1 -v` | 0 | 11 PASS |
| 05 | `go test ./internal/httpapi -run Preflight -count=1 -v` | 0 | 9 PASS |
| 06 | `go test ./internal/repo -count=1 -timeout=4m -v`（SQLite） | 0 | 501 PASS / 0 FAIL / 64 SKIP（MySQL 门控） |
| 07 | `go test ./internal/engine -count=1 -timeout=4m -v` | 1 | 766 PASS / **1 FAIL**（基线既有，见 §6）/ 3 SKIP（Docker 门控） |
| 08 | 基线 `9ff2498`：`go test ./internal/engine -run TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock -count=1 -v` | 1 | **同样 FAIL** → 确认基线既有 |
| 09 | `go test ./internal/httpapi -count=1 -timeout=6m -v` | 1 | 1750 PASS / **2 FAIL**（浏览器，基线既有）/ 21 SKIP（18 MySQL + 3 Docker 门控） |
| 10 | 基线 `9ff2498`：`go test ./internal/httpapi -run 'TestMainBotBrowserStartsAndDrivesRunBrowser\|TestBrowserStreamPushesFramesAndRunsCommands' -count=1 -v` | 1 | **两条同样 FAIL** → 确认基线既有 |
| 11 | `AGENTFLOW_TEST_MYSQL_DSN=<脱敏> go test -p=1 ./internal/repo/ -count=1 -timeout=180s -v`（MySQL 8.0.46，`make test-mysql` 等价） | 0 | **558 PASS / 0 FAIL** / 7 SKIP（迁移/分析类，与 FR-006 无关），153.3s |
| 12 | `go test ./internal/engine -run 'Microsandbox\|BindPoolRunner\|Reachable\|CloudPool\|Retry' -count=1 -v` | 0 | 70 PASS（含全部 FR-006 引擎用例） |
| 13 | `go test ./internal/httpapi -run 'Microsandbox\|WorkspaceOpen\|Conversation' -count=1 -v` | 0 | 41 PASS |
| 14 | `go test ./internal/repo -run 'Admission\|Auto\|Fixed\|Microsandbox' -count=1 -v` | 0 | 全部 PASS |
| 15 | `go test -p=16 ./... -count=1 -timeout=4m`（`make test` 等价） | 1 | 31 包 ok；5 包共 **12 个 FAIL**，全部基线既有 |
| 16 | 基线 `9ff2498`：`go test ./internal/gitwork ./internal/runtime ./internal/runner -run '<9 个失败用例>' -count=1` | 1 | **9 条同样 FAIL** → 12/12 全部基线复现 |
| 17/18 | `go test -race ...`（repo 与 engine 并发用例） | 2 | **无法执行**：`-race requires cgo`，执行器无 C 编译器（见 §8） |
| 19 | `go build ./...`；`go vet ./...` | 0 / 0 | 全模块编译与静态检查通过 |

## 5. 用例执行结果（AC-01～AC-24）

验证层级口径：① 选型（FR-005）② 准入（FR-006）③ 名额调度/池绑定（既有）④ 对话工作区状态。所有用例均真实执行，证据状态「已验证」= 本节点实际运行通过。测试函数名后括号内为证据日志编号。

| AC | 测试函数（包） | 层级 | 关键断言（本节点核对测试源码后确认） | 状态 |
| --- | --- | --- | --- | --- |
| AC-01 | `TestMicrosandboxDriverAdmission/supported_platforms_and_version_boundary_pass`[02] | ② | linux amd64/x86_64/arm64/aarch64、darwin arm64/aarch64，版本 ≥0.14.0 且当前周期 Doctor+Docker 双过 → allowed | 已验证（darwin 真机待联调，§8） |
| AC-02 | `.../unsupported_arch,_outdated_or_unknown_version_diagnostics`[02] | ② | Intel/Rosetta/Windows/armv7 报平台不支持；0.13.9 报低于 0.14.0；空/非法版本报「无法识别」且文案**不含** `msb doctor`/`Docker 服务`（测试用 `notContains` 锁定） | 已验证 |
| AC-03 | `.../missing_incomplete_or_stale_epoch_reports...`[02]；`TestMicrosandboxAutoAssignReconnectStaleEpochNotAdmitted`[12] | ② | 无报告 / `CheckedAt=nil` / `online_seq` 变化后旧报告 → 拒绝并提示「本次上线周期」；同池兄弟机就绪不借用 | 已验证 |
| AC-04 | `.../doctor_docker_single_and_double_failure_diagnostics`[02]；`.../CheckMicrosandboxRunnerStart_honors_detail_permission`[02] | ② | Doctor 失败含 `msb doctor` 不含 Docker 文案；Docker 失败含「Docker 服务」「当前用户访问权限」；`detailAllowed=false` 时错误不含 `msb doctor`。生产侧 `assistant_workspace_open.go` L522-576 以 `CanUseConversationRunner` 计算 `detailAllowed` | 已验证 |
| AC-05 | `TestDockerAndNativeDriverAdmission`[02]；`TestConversationMicrosandboxAdmissionOpenAndReuse`[13] | ② | Docker 远程默认 allowed、Native 原谓词不变；同机 MSB 未就绪时 Docker 工作区仍可打开。非 MSB `checkAutoRunReachable` 函数体未改（已读源码 L309-331 确认） | 已验证 |
| AC-06 | `TestConversationMicrosandboxAdmissionOpenAndReuse`[13]；`TestMicrosandboxStartFixedRunnerNeverSwitchesMachine`[12] | ②④ | 绑定 A 未就绪、B 就绪 → `isError:true`；不新建 run、不换 B、`WorkspaceRunID` 不变、旧工作区保留 | 已验证 |
| AC-07 | `TestConversationMicrosandboxLoopCapacityDoesNotLimitConversation`[13] | ③④ | `RunLimit=1` 且 `OccupiedRuns=1` 满载时三类对话打开成功；前后 `OccupiedRuns==1`、`QueuedRuns==0`（测试 L179/L201 断言） | 已验证 |
| AC-08 | `TestConversationMicrosandboxAdmissionOpenAndReuse`[13] | ④ | 打开后报告转失败，复用与切入均 `Reused=true` 同 `runId`；`SandboxSnapshot` 深比较不变 | 已验证 |
| AC-09 | `TestConversationMicrosandboxStoppedAndBorrowedWorkspaceRecheck`[13]；`TestMicrosandboxWorkspaceRebuildAdmissionBlocksUntilRunnerReady`[12] | ②④ | 已停/已回收工作区在未就绪 A 上恢复失败，绑定与快照不变；A 恢复后成功且驱动/资产 ID 不变 | 已验证 |
| AC-10 | `TestPreflightSandboxClassifierDetermination`、`TestPreflightMicrosandboxFixedRunnerBlockerAndRecovery`、`TestPreflightMicrosandboxPreferredAndMultiCandidateWarning`[04]；`TestHTTPPreflightMicrosandboxBlockerAndWarnings`[05] | ①② | 显式/唯一首选/唯一候选未就绪 → `Blocker!=""`、HTTP 200 `blocker`；模型调用 0；runs 不变；恢复后不改参数重检通过 | 已验证 |
| AC-11 | `TestPreflightSandboxClassifierDetermination`、`...PreferredAndMultiCandidateWarning`[04] | ①② | 多候选含 MSB（含 rank 首项为 MSB）`determined=false`；无就绪仅 `Warnings` 含「潜在风险」，`Blocker==""` | 已验证 |
| AC-12 | `TestPreflightMicrosandboxAutoAssignAndPool`[04]；`TestHTTPPreflightMicrosandboxBlockerAndWarnings`[05] | ②③ | 满载时 `Blocker==""`、`Warnings` 含「排队」；预检前后 runs/queued/负载不变 | 已验证 |
| AC-13 | `TestHTTPMicrosandboxAdmissionBypassesPreflight`[13]；`TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation`[04] | ② | 预检后转未就绪 → `POST /api/runs` 非 201 且 runs 不变；直接 dispatch 同样拒绝 | 已验证 |
| AC-14 | `TestMicrosandboxStartFixedRunnerNeverSwitchesMachine`[12]；`TestHTTPMicrosandboxAdmissionBypassesPreflight`[13] | ②③ | 手动指定/需求绑定 A 未就绪 B 就绪 → 拒绝、无 run、不换机；A 就绪后 `ExecutionRunnerID==A` | 已验证 |
| AC-15 | `TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity`、`TestMicrosandboxAutoAssignPoolNodesNotCollapsedBeforeReadiness`[12] | ②③ | A 空闲未就绪/B 就绪有额/C 就绪满载/D 就绪无权 → 仅 B 承接；池节点去重前先过滤就绪（30 次随机） | 已验证 |
| AC-16 | `TestMicrosandboxCloudPoolAdmissionOnlyReadyInScope`、`TestBindPoolRunnerMicrosandboxSkipsUnreadyPoolNode`、`TestPreflightMicrosandboxPoolTargetSummary`[04,12] | ②③ | 池内未就绪节点不排除同池就绪节点；全池无就绪拒绝；汇总文案不点名节点 | 已验证 |
| AC-17 | `TestMicrosandboxLoopRetryAdmissionRechecksOriginalRunnerAndDoesNotInterruptRunning`[12] | ② | 运行中 LOOP 诊断转差不中断；`Retry` 原机未就绪拒绝且状态/Attempt/快照不变 | 已验证 |
| AC-18 | `TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity`、`TestMicrosandboxAutoRunReachableAllOnlineUnreadyFailsImmediatelyAndDequeueSkipsUnready`[12] | ③ | 全就绪满载 → `queued` + `run.queued` 事件；未就绪机释放名额不触发错误绑定 | 已验证 |
| AC-19 | `TestMicrosandboxCheckAutoRunReachableGraceAndOnlineUnready`、`TestMicrosandboxAutoRunOfflineGraceIntegrationInDB`[12] | ③ | 源码确认 `autoAssignOfflineGrace = 2*time.Minute`，判定为 `now.Sub(graceStart) <= grace`（L412）→ **正好 2m 仍在宽限**；测试 L962-978 以受控 `now` 断言 `2m` 返回 `""`、`2m+1ms` 返回失败，且 B 在线未就绪不影响边界；DB 层超宽限落 `failed/unstarted` 且快照驱动仍为 microsandbox | 已验证 |
| AC-20 | `TestMicrosandboxAutoRunReachableAllOnlineUnreadyFailsImmediatelyAndDequeueSkipsUnready`[12] | ③ | 全候选在线且均未就绪 → `offline` 为空分支立即失败，不等 2 分钟（源码 L400-405） | 已验证 |
| AC-21 | `TestFixedMicrosandboxPromotionRecheckFailureFreesQueueTurn`、`TestFixedPromotionCancelConcurrencyDoesNotDoubleStart`[14]；`TestMySQLFixedMicrosandboxPromotionRecheckAndCancelCAS`[11] | ③ | 源码确认 `occupied >= limit` 的 `break`（L368）先于 fixed-fail 处理（L371）→ 桶满不误杀；CAS `id+status='queued'+revision` 置 `failed/unstarted`、不 `occupied++`、不换机。SQLite + **MySQL 8.0 真实库**均通过 | 已验证 |
| AC-22 | `TestHTTPMicrosandboxQueuedCancelNeverPromotes`[13]；`TestMicrosandboxElasticCancelVsPromoteConcurrency`[12]；`TestFixedPromotionCancelConcurrencyDoesNotDoubleStart`[14]；MySQL CAS 用例[11] | ③ | `/api/runs/:id/cancel` 200 → `cancelled/unstarted`；多次晋升仍不启动、不占名额；并发 CAS 安全 | 已验证 |
| AC-23 | `TestMicrosandboxStartAC23NoFallbackAcrossThreeSources`[12]；`TestHTTPMicrosandboxAdmissionBypassesPreflight`[13]；FR-005 迁移用例 `assistant_microsandbox_auto_select_test.go`[09] | ①② | 显式/首选/模型选定三来源在无就绪且 Docker 可用时全部拒绝；资产 driver、仓库首选、个人偏好不变；FR-005 纯选型断言未改[03] | 已验证 |
| AC-24 | `TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity`（选型期间回调置 ready）、`TestMicrosandboxStartAC23NoFallbackAcrossThreeSources`、`TestConversationMicrosandboxAdmissionOpenAndReuse`[12,13] | ①② | 选型时未就绪、准入前取得当前周期报告 → 按原 MSB 资产/原机继续；固定机不跨机 | 已验证 |

**NFR 核对**：

| NFR | 结果 | 依据 |
| --- | --- | --- |
| NFR-001 无新增同步探测/模型调用/轮询 | 满足 | 准入接口纯内存（源码注释与实现确认无 DB/模型/命令调用）；预检测试断言模型调用 0；未新增 timer（diff 审计） |
| NFR-002 服务端独立准入、权限、不泄露 | 满足 | AC-13 绕过预检拒绝；`detailAllowed` 门控（AC-04）；池文案不点名节点（AC-16） |
| NFR-003 预检仅供展示、运行中不中断、并发不重复启动/不永久占名额 | 满足 | AC-13/17/21/22；MySQL 跨连接 CAS 通过。`-race` 未能运行（§8），并发证据来自 SQLite+MySQL 实测 |
| NFR-004 统一轻量接口、原交互零新增 | 满足 | `sandboxDriverAdmission` 单方法接口 + 3 实现；diff 无路由/字段/状态/事件/配置新增 |
| NFR-005 最小改动 | 满足 | 生产改动恰为 10 个计划文件；`selectSOPSandbox` 等签名未变；FR-005 纯选型断言未改[03] |

## 6. 缺陷与失败项

### 6.1 FR-006 引入的缺陷

**无。** 全部 FR-006 相关用例（引擎 70、httpapi 41、repo 13、MySQL 门控 1）在本次独立环境全部通过。

### 6.2 全量套件失败（12 个，全部为环境/基线既有，非本次改动）

| 包 | 失败用例 | 原因 | 基线 `9ff2498` 复现 |
| --- | --- | --- | --- |
| internal/engine | `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` | git `index.lock` 行为差异（本机 git 版本） | 是（日志 08） |
| internal/gitwork | `TestCIncludesOutputOnFailure`、`TestDefaultWorkBranchMayStillBeCreated` | 「不是 Git 仓库」/「无法找到远程引用」（worktree 环境） | 是（日志 16） |
| internal/runtime | `TestRestoreProjectAgentGitIndexKeepsAlternatePathLock`、`...RemovesStaleIndexLock`、`...KeepsLiveIndexLock`、`TestProjectAgentGitIndexWaitsForBriefLiveLock`、`TestProjectAgentGitIndexLockWaitStopsOnCancel` | `index.lock` 已存在 | 是（日志 16） |
| internal/runtime | `TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden` | bwrap 挂载环境差异 | 是（日志 16） |
| internal/httpapi | `TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands` | 容器内无头浏览器环境受限 | 是（日志 10） |
| internal/runner | `TestRunnerStartsPanelBrowserInRunSandbox` | 同上 | 是（日志 16） |

12/12 在独立基线 worktree 上以相同命令复现相同失败，与 implementation.md 声明一致。

### 6.3 跳过用例（均与 FR-006 无关）

- SQLite 运行 64 个 `TestMySQL*` SKIP → 已在 MySQL 8.0 真实库全包运行中实际执行并通过（日志 11）。
- httpapi 18 个 MySQL 门控 SKIP → 需 DSN 的 httpapi 集成测试，本节点未对 httpapi 包启用 MySQL（计划 7.3 仅要求 `internal/repo`）；其中 `TestFR002ConcurrentShareAndUnshareMySQL` 等不属 FR-006。
- `TestConversationWorkspaceOpensBindsAndIsReused`、`TestDeletingConversationRemovesItsWorkspace`、`TestSOPReusesConversationCheckoutInDocker` → 需 `AGENTFLOW_TEST_DOCKER=1` 的真实 Docker-in-Docker 用例，基线既有。
- MySQL 运行剩余 7 个 SKIP（迁移脚本/分析类）→ 与 FR-006 无关。

### 6.4 本节点修复

无。未修改任何生产或测试代码（测试前后 `git status` 均为 0 修改）。

## 7. 环境阻塞项

| 阻塞 | 影响 | 处理 |
| --- | --- | --- |
| 无 C 编译器 → `-race` 不可用 | 无法对 CAS/晋升并发路径做竞态检测 | 如实记录；并发正确性证据来自 SQLite + MySQL 8.0 实测 CAS 用例。如需竞态分析需执行器提供 `gcc` |
| 无 `make` | 无法直接 `make test` | 执行 Makefile 内等价原始命令（已在 §4 标注） |
| 无 Apple Silicon macOS 真机 / 无真实 `msb` | AC-01 darwin 平台仅验证平台矩阵 + repo epoch 报告链路 | 待真机联调（§8） |

## 8. 未验证范围

1. **真实 Microsandbox 虚拟机启动、镜像构建与导入、运行时内存/虚拟化资源不足的失败处理** —— 按需求边界归 FR-007/FR-008；本基线 `internal/runtime` 对 `microsandbox` fail-closed，运行时 `unsupported driver "microsandbox"` 错误**未**作为任何 AC 的证据。
2. **原生 Apple Silicon macOS（darwin/arm64）真机** 上的 Runner 上线周期探测与 VM 启动端到端 —— 待真机联调。
3. **Linux 真机 Runner（≥0.14.0）+ 真实 `msb doctor`/Docker 守护进程** 的探测上报联调 —— 待联调。
4. **宿主机物理内存** —— 按 Q6 不采集、不预测，不在本期范围。
5. **httpapi 包的 MySQL 门控集成测试**（18 个）—— 未启用；不属于 FR-006 范围。
6. **`-race` 竞态检测** —— 环境不可用。
7. **前端** —— 本次无前端改动，未重建/未测试 chatbot 与 web 套件。

## 9. 证据位置

- 本报告：`docs/spec/test-report.md`
- 原始日志（已脱敏）：`docs/spec/evidence/01-vet.log` ～ `19-build.log`（19 个文件，约 4.9MB）。关键：`02-admission.log`（AC-01～05 子用例逐条）、`07-engine-full.log`/`09-httpapi-full.log`/`06-repo-full.log`（三包全量 `-v`）、`11-repo-mysql-full.log`（MySQL 8.0 全包）、`15-full-suite.log`（`make test` 等价）、`08/10/16-baseline-*.log`（基线复现）
- 清理结果：MySQL 容器 `fr006-verify-mysql` 已删除（`docker ps -a` 无残留）；基线 worktree `/tmp/fr006-test/baseline` 已 `git worktree remove`；`/tmp/fr006-test/{gocache,gomodcache}` 为本节点独立缓存，不影响仓库与执行器全局配置；仓库工作树干净、未推送。

## 10. 最终结论

**通过。** 依据：
1. FR-006 AC-01～AC-24 对应的全部自动化用例在独立环境真实执行并通过（SQLite 侧 engine 766/httpapi 1750/repo 501 PASS；MySQL 8.0 真实库 repo 558 PASS/0 FAIL，含 `TestMySQLFixedMicrosandboxPromotionRecheckAndCancelCAS`）。
2. 本节点独立阅读核心源码（`sandbox_driver_admission.go`、`checkMicrosandboxAutoRunReachable`、`promoteBucket` CAS、`assistant_workspace_open.go` 权限门控）并核对关键测试断言，确认 AC-04/07/19/20/21/22 的实现与 SPEC 口径一致（含「正好 2 分钟仍在宽限」「桶满不误杀固定行」「在线未就绪机不影响计时」）。
3. 变更范围符合 NFR-005（恰为 10 个生产 Go 文件，零 SQL/前端/路由/状态/事件/配置新增），`go vet ./...`、`go build ./...` 通过，FR-005 纯选型断言未改且通过。
4. 全量套件 12 个失败 100% 在干净基线独立复现，为执行器环境既有问题（git lock、bwrap、无头浏览器），非 FR-006 引入；未将其描述为通过。

未验证范围（§8）均为需求明确移交 FR-007/FR-008 或需真机/编译器的项目，不影响 FR-006「验证到准入与调度结果」的验收边界。
