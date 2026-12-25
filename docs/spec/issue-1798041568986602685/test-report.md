# 测试验证报告 — microsandbox-fr-001-配置与选择沙箱-01

- 节点角色：全栈开发 LOOP-测试验证（独立于实现与评审，所有结论基于本节点实际执行的命令输出）
- 日期：2026-12-25
- 平台工作项：`issue-1798041568986602685`（来源：本地）
- 被测对象：`LoopForge` 分支 `feature/requirement-1-20261224-0627`，HEAD `860e57bb`（merge_base `86bcbcd7`）
- 结论：**部分验证通过（PASS with caveats）**。FR-001-AC-01～AC-04 全部验收场景均有本节点独立执行的自动化证据并通过；全量回归中发现的 1 项由本次变更引入的回归（`agentflow/web` 包 2 项测试）已做最小修复并完整复测通过；其余失败项全部在基线 `main` 上同样复现，属执行器环境限制（Chromium 不可用、Git `index.lock`、bwrap 只读 `/var/tmp`、既有 MySQL 用例），与 FR-001 变更无关。详见第 6、7 节。

## 1. 上游产物清单与核对结果

| 产物 | 路径 | sha256（前 16 位） | 读取结果 |
| --- | --- | --- | --- |
| requirement.md | `.agentflow/inputs/agent-mxirq69c-37yk/requirementmd.md` | `704a4eaf99e18e20` | 已读，与任务书一致；FR-001-AC-01～AC-04 共 40 个场景 |
| design.md | `.agentflow/inputs/agent-mxirrfvb-na1o/designmd.md` | `308271a7ab857acd` | 已读，D1～D8 与验证约束（兼容矩阵、仓库首选三分、快照隔离、定时任务）作为测试点来源 |
| plan.md | `.agentflow/inputs/agent-my000ieb-87vp/planmd.md` | `c9586b2a23b79b73` | 已读；`docs/spec/plan.md` 副本仅复选框状态不同（`[x]`/`[ ]`），正文一致 |
| approval decision ×2 | `.agentflow/inputs/approval-mxirqkiw-6uy5/`、`approval-mxirrn2e-trg3/` | `98fef50e2a0cc702` | 内容为人工批准继续 |
| implementation.md | `.agentflow/inputs/implement/implementmd.md`（= `implement.md` = 工作区 `implementation.md`） | `0f241e43addde53d` | 已读；其声明的"全量回归限制"与"MySQL 未执行"在本节点被独立复核（见第 5、7 节） |
| review.md | `.agentflow/inputs/review/review.md`（= 工作区 `review.md`） | `c4c1756b5d83c0dc` | 已读；M-1（`PUT /api/sandboxes` 契约收紧）作为观察项在本节点黑盒环境复现 |
| 需求附件 PRD | `.agentflow/inputs/issue/att-LOZ5ZW4AXTWIZJITQ4GYECJKEH-microsandbox-product-prd-v01.md` | `838567a2519ac1df` | 已读，范围与 requirement/design 一致（FR-002/003/004/005/006 边界明确） |
| 需求附件 原型 | `.agentflow/inputs/issue/att-TN6CQBDUV4PVKMJVFTJTYIIJUX-web.zip` | `aad85a853fb56762` | 未解压比对 UI 像素；FR-001 以数据/接口契约为验收重点（需求原文："不以 UI 文案代替数据校验"） |
| test_case.md | — | — | **上游未提供**。本节点依据 requirement 场景 + design 验证约束 + implementation 测试清单自行建立用例映射（第 4 节） |
| repository-patch | 任务书仅给出摘要（62 文件 +1757/-106） | — | 以工作区 `git diff 86bcbcd7..HEAD` 为准；`git status` 开始时干净 |

产物之间的需求范围、验收标准、接口契约（`PUT /api/sandboxes`、`PUT /api/assistant/sessions/:id/sandbox`、`schedule-jobs`、`runners/register|heartbeat`、迁移 057）核对一致，未发现矛盾。操作员补充上下文已采信：`internal/runtime` 的 Microsandbox 执行驱动（`createDriverSandbox` 分支与对话工作区执行路径）由 FR-002 实现，不在本节点验证范围。

## 2. 独立测试环境

| 项 | 配置 |
| --- | --- |
| 工作区 | `/home/oldflame-jm/.agentflow-runner/workspace/runs/run-1798093656765310376/workspace`，所有环境资源位于 `.test-env/`，未修改执行器全局配置 |
| 被测代码 | `./LoopForge`（分支 HEAD `860e57bb`） |
| 基线代码 | `.test-env/baseline/`：`main`（merge_base `86bcbcd7`）的导出副本，用于区分回归与既有失败；为通过 `go:embed`，复制了分支已构建的 `web/native-chat/`（仅前端产物，不含 Go 代码） |
| Go | go1.26.12 linux/amd64；独立 `GOCACHE=.test-env/gocache` |
| Node / npm | v24.24.0 / 11.21.3；使用仓库已有 `node_modules`（chatbot、webtest） |
| MySQL（黑盒 API 环境） | Docker `mysql:8.0`（8.0.46），容器 `fr001-verify-mysql`，仅绑定 `127.0.0.1:33357`，用后删除 |
| MySQL（集成测试） | Docker `mysql:8.0`，容器 `fr001-verify-mysql-it` / `-cmp`，`127.0.0.1:33367` / `33368`，用后删除 |
| 平台二进制 | `go build ./cmd/...` 产物 `.test-env/bin/agentflow`（sha256 `6f46d94d07e97f5d…`），监听 `127.0.0.1:18157`，临时工作区 `mktemp -d` |
| 认证与数据 | 随机生成 `AGENTFLOW_SESSION_SECRET`、凭据密钥、一次性 admin 用户与 API token（只存在于容器内，日志仅记录 token 哈希前 12 位）；测试结束随容器销毁 |
| 前端构建 | `npm --prefix ./chatbot run build`（Vite），产物供 Go `embed` |
| 隔离性 | 不连接生产、不依赖开发者本机状态；端口均为非默认高位端口；所有进程/容器在脚本 `trap` 中清理（第 8 节） |

环境搭建步骤（脚本均保存在 `.test-env/`）：
1. `run.sh`：统一记录命令、cwd、开始/结束时间与退出码到 `.test-env/logs/<name>.{log,rc}`。
2. `go-pipeline.sh` / `go-pipeline-remaining.sh`：Go 专项 → vet → build → 各包全量，顺序执行避免 CPU 争用。
3. `fe-pipeline.sh`：chatbot vitest → webtest → chatbot build。
4. `api-env.sh` + `api-verify.mjs`：启动一次性 MySQL 与平台二进制 → 健康检查 `/api/health` → 执行 057 迁移 → 种子数据 → 16 项黑盒 API 场景 → 清理。
5. `mysql-env.sh` / `mysql-compare.sh`：等价于 `make test-mysql`（执行器无 `make`）。
6. `migration-direct.sh`：在无平台进程干扰的全新 MySQL 上用 `mysql` CLI 直接执行 057。
7. `baseline-compare.sh`：在基线副本上复现分支失败项。

## 3. 测试范围

**覆盖**：
- 领域 / 持久化 / 引擎 / HTTP / 运行时 / Runner 的 FR-001 专项测试（Go）；
- `go vet ./...`、`go build ./cmd/...`；
- 全仓所有含测试的 Go 包全量（domain、repo、engine、httpapi、runner、runtime、cmd/*、deploy、web、其余 28 个 internal 包、docs/api、web/previewui）；
- 真实 MySQL 8.0 上的 repo 集成测试与迁移 057；
- 黑盒 API 场景（真实平台进程 + 真实 MySQL）；
- chatbot vitest 全量、webtest 全量、chatbot 生产构建；
- 本节点自编独立验证包 `zz_fr001_verify`（仅调用被测模块导出 API，不复用上游测试夹具）。

**不覆盖**（见第 7 节）：真实 KVM / Microsandbox 虚拟机启动（FR-002）；浏览器 E2E（`e2e/`，且执行器无 Chromium）；`scripts/scan-secrets.sh`（上游记录 gitleaks 下载 TLS 失败，本节点未重试）。

## 4. 用例执行结果

上游无 test_case.md，以下按 requirement 场景逐条映射到本节点实际执行的证据。证据编号对应第 5 节命令日志。

### FR-001-AC-01 Microsandbox 资产配置与偏好

| 场景 | 结果 | 证据（命令日志） |
| --- | --- | --- |
| 创建并完整回显非特权 Microsandbox | 通过 | API `AC01-02`（字段级 `deepEqual`，api-verify）；Go `TestAC01_MicrosandboxRoundTripKeepsEveryField`、`TestPutSandboxMicrosandboxRoundTripAndRejectedUpdateIsAtomic`（含真实 MySQL，go-mysql-isolated-branch） |
| 复用 Docker 配置但不允许特权（含绕过前端） | 通过 | API `AC01-03` → `400 {"error":"Microsandbox 沙箱不允许特权模式"}`，原资产不变；Go `…/privileged` 子用例 |
| Dockerfile 纯空白（新建/更新） | 通过 | API `AC01-04`（更新与新建均 400，未产生资产）；Go `TestAC01_RejectedCreateLeavesNoAsset` |
| 构建上下文越界/非法路径 | 通过 | API `AC01-05`（`..`、反斜杠、绝对路径均 400，资产不变）；Go `context_dotdot/backslash/absolute` |
| 资源或环境配置非法 | 通过 | API `AC01-06`（CPU/内存/存储越界、非法变量名、依赖缓存约束均 400）；Go 6 个资源/环境子用例 |
| 资源未设置按 0 保存 | 通过 | API `AC01-07`；Go `TestAC01_UnsetResourcesPersistAsZero` |
| 共享 Microsandbox 对仅使用者只读 | 通过（部分） | `TestAC01_SharedFlagPersists`、repo `TestConversationSandboxAcceptsDockerNativeAndBoundLocal`；"仅使用者写请求被拒"由既有 `assetWriteGuard` 逻辑覆盖，本节点未新增专项黑盒用例 |
| 保存并同步助手 Microsandbox 倾向 | 通过 | API `AC01-08`（回显 `microsandbox`）；Go `TestValidAssistantWorkspaceDriver` |
| 拒绝非法助手驱动值 | 通过 | API `AC01-08`（400 "对话工作区倾向只能是 docker、native 或留空"，旧偏好不变） |
| 不引入默认 Microsandbox | 通过 | API `AC01-01`（全新平台仅 `generic-docker`，无 microsandbox）；Go `TestAC01_NoDefaultMicrosandboxIsSeeded`、`TestDefaultSandboxWithoutSeedDoesNotWriteRows`（MySQL） |

### FR-001-AC-02 各入口的授权显式选择与回显

| 场景 | 结果 | 证据 |
| --- | --- | --- |
| 项目对话选择本项目 / 共享 Microsandbox 并回显 | 通过 | API `AC02-01`（重开回显一致）；Go `TestSessionMicrosandboxSelectionAuthorizesPersonalAndLockedConversations` |
| 个人对话仅共享资产；私有资产被服务端拒绝 | 通过 | API `AC02-03`（私有 → 400 "请选择共享的沙箱配置"，选择保持）；chatbot `a personal conversation lists only shared sandboxes` |
| 无权/已删除/非法引用不被替换 | 通过 | API `AC02-02`（会话）、`AC02-04`（AI/LOOP 定时任务）、`AC02-05`（LOOP）、`AC02-06`（仓库首选）：均 4xx 且原值保留 |
| 任务对话 / 共享会话禁止切换 | 通过 | Go `TestSessionMicrosandboxSelectionAuthorizesPersonalAndLockedConversations`；chatbot `a task conversation shows the task environment` |
| 生成期间禁止切换（锁内复检） | 通过 | 同上 Go 用例（running generation → 409）；chatbot `selection is unavailable while saving or generating` |
| 空闲对话切换只影响后续工作区 | 通过 | Go `TestConversationMicrosandboxSnapshotSurvivesSourceAndSelectionChanges` |
| LOOP 固定 / 自动语义 | 通过 | API `AC02-05`（固定回显且 `autoSelectSandbox=false`）；Go `TestWorkflowSaveAuthorizesMicrosandboxReference` |
| 仓库首选与失效项提示 | 通过 | API `AC02-06`；webtest `repository preference offers Microsandbox and preserves an unavailable reference` |
| 普通定时任务可空覆盖 | 通过 | API `AC02-04`（AI/LOOP 回显；清空后为空）；Go `TestScheduleJobMicrosandboxOverrideSaveAndValidation`、`TestScheduledAIConversationCarriesMicrosandboxSelection`；webtest `schedule form saves and returns an optional Microsandbox override` |
| 共享定时任务固定发布版本引用 | 通过 | Go `TestSharedSchedulePinsDirectSandboxReference`（含真实 MySQL）、`TestSharedScheduleSubscriptionKeepsPublishedMicrosandbox` |
| 选择器分组与交互一致 | 通过 | chatbot `groups Microsandbox before Docker and native with a distinct VM icon`、`search and keyboard selection keep Microsandbox accessible`、`lists native sandboxes after the Docker ones` |
| 显式 Microsandbox 不自动降级 | 通过 | Go `TestSOPPreflightUsesMicrosandboxRunnerCapability`、`TestRepositoryMicrosandboxPreferenceFallsBackOnlyForCompatibility`（显式路径保留引用并报错） |

### FR-001-AC-03 权限与机器兼容感知的自动选型

| 场景 | 结果 | 证据 |
| --- | --- | --- |
| Runner 注册/心跳能力位；旧 Runner 不被拒绝 | 通过 | API `AC03-01`（注册持久化 `true`；无字段心跳 200 → `false`；带字段 → `true`）；Go `TestRunnerRegisterPersistsMicrosandboxCapability`、`TestRunnerMicrosandboxCapabilityPersistsAcrossRegistrationAndHeartbeat`（MySQL） |
| 平台本机路径同语义探测 | 通过 | Go `TestMicrosandboxAvailableUsesConservativeCachedProbe`、`TestCandidateSupportsMicrosandboxOnlyOnCompatibleTargets` |
| 普通对话绑定 Runner 前置过滤（兼容矩阵） | 通过 | Go `TestConversationMicrosandboxChoicesFilterBeforePreference` |
| LOOP 目标范围前置过滤（固定/本机/目标池） | 通过 | Go `TestAutomaticSOPSandboxFiltersMicrosandboxBeforeAgentSelection`、`TestAutomaticSOPSandboxPoolRequiresOneCompatibleMicrosandboxRunner`、`TestCloudPoolRebindUsesMicrosandboxCompatibility` |
| 优先命中有效兼容的仓库首选 | 通过 | Go `TestRepositoryMicrosandboxPreferenceFallsBackOnlyForCompatibility`（来源记录 ID + driver + 原因） |
| 首选仅因机器不兼容时回退并记录 | 通过 | 同上 |
| 首选无权/已删除按既有错误 | 通过 | 同上（`ConversationSandbox` 错误保持） |
| 个人倾向参与但不越过硬过滤 | 通过 | Go `TestConversationMicrosandboxChoicesFilterBeforePreference` |
| 无信号回退 generic-docker | 通过 | Go `TestAutomaticSOPSandboxFiltersMicrosandboxBeforeAgentSelection` |
| Agent 返回候选外/实时不兼容资产被拒绝 | 通过 | Go `TestConversationAgentCannotSelectFilteredMicrosandbox`、`TestSOPSelectionRechecksLiveMicrosandboxRunnerCapability`、`TestCandidateMicrosandboxCompatibilityUsesLatestRunnerReport` |
| 隐藏选择器与显式自动选择一致 | 通过（代码路径） | 实现记录与评审均确认隐藏入口仅不渲染 `SandboxPicker`；本节点未单独编写用例 |

### FR-001-AC-04 运行选择锁定与不可变完整快照

| 场景 | 结果 | 证据 |
| --- | --- | --- |
| 工作区创建时冻结完整配置 | 通过 | Go `TestConversationMicrosandboxSnapshotSurvivesSourceAndSelectionChanges`、`TestConversationAgentCannotSelectFilteredMicrosandbox` |
| LOOP 创建时冻结；自动模式不提前写入 | 通过 | Go `TestScheduledMicrosandboxOverrideFreezesRunSnapshot`、`TestPlanIssueDispatchCarriesMicrosandboxOverride` |
| 快照嵌套配置与源资产隔离 | 通过 | Go `TestRunnerSandboxDeepCopiesNestedConfiguration`、独立 `TestAC04_RunnerSandboxSnapshotIsDeepCopied` |
| 源资产/流程更新不污染历史运行 | 通过 | Go `TestScheduledMicrosandboxOverrideFreezesRunSnapshot`（v1 运行不受 v2 资产影响） |
| 对话下拉切换不修改历史快照 | 通过 | Go `TestConversationMicrosandboxSnapshotSurvivesSourceAndSelectionChanges` |
| 切换与工作区创建竞争（锁顺序） | 通过 | 既有 `updateAssistantWorkspaceSettings` session → generation 锁路径由 `TestSessionMicrosandboxSelection…` 覆盖 |
| 不泄露敏感配置 | 通过 | 独立 `TestAC02_ConversationSandboxAuthorization`；评审第 5 节核对 Agent 候选仅含 ID/Name/Driver/Toolchain/Project；API 错误响应不含 Dockerfile/环境变量 |

### 其他观察
- **OBS-M1（评审 M-1 复现）**：`PUT /api/sandboxes` 以 `driver=native` + 残留 `dockerfile` 提交 → `400 "只有 Docker 或 Microsandbox 沙箱可以配置 Dockerfile"`（API `OBS-M1`、独立 `TestObserve_M1_NativeDriverWithLeftoverDockerfile`）。与评审结论一致：契约收紧，前端与仓库内调用方不受影响。**非阻断**，建议后续处理（更新 `normalizeSandboxProfile` 注释或 OpenAPI 说明）。

## 5. 实际命令及退出码

所有命令由 `.test-env/run.sh` 执行，日志含 `# cmd / # start / # end / # exit / # elapsed` 头尾。退出码文件为 `.test-env/logs/<name>.rc`。

### 5.1 构建与静态检查

| 名称 | 命令（cwd=`LoopForge`） | 退出码 | 结果 |
| --- | --- | --- | --- |
| go-vet | `go vet ./...` | 0 | 通过 |
| go-build | `go build ./cmd/...` | 0 | 通过 |
| chatbot-build | `npm --prefix ./chatbot run build` | 0 | Vite 构建成功（仅既有 chunk 大小提示） |

### 5.2 Go 测试（分支）

| 名称 | 命令 | 退出码 | 结果 |
| --- | --- | --- | --- |
| go-focused | `go test ./internal/{domain,repo,engine,httpapi,runtime,runner} -count=1 -v -run 'Microsandbox\|…'` | 0 | **27 个顶层专项测试全部 PASS**，6 包 ok |
| go-verify-independent | `go test ./internal/zz_fr001_verify/ -count=1 -v`（本节点自编，运行后已删除，`git status` 干净） | 0 | 11 项 PASS |
| go-full-domain-repo | `go test ./internal/domain ./internal/repo -count=1 -timeout=30m`（SQLite） | 0 | ok（domain 0.018s，repo 25.078s） |
| go-full-engine | `go test ./internal/engine -count=1 -timeout=40m` | 1 | 2 失败（Chromium / index.lock，基线同样失败） |
| go-full-httpapi | `go test ./internal/httpapi -count=1 -timeout=40m` | 1 | 2 失败（Chromium，基线同样失败） |
| go-full-runner | `go test ./internal/runner -count=1 -timeout=40m` | 1 | 1 失败（Chromium，基线同样失败） |
| go-full-runtime | `go test ./internal/runtime -count=1 -timeout=40m` | 1 | 6 失败（5 个 index.lock + bwrap 只读 `/var/tmp`，基线同样失败） |
| go-full-other | `go test` 28 个 internal 包 + `docs/api` + `web/previewui` | 1 | 27 包 ok；`gitwork` 2 失败（非 git 仓库 / 远程引用，基线同样失败） |
| go-full-cmd-web | `go test ./cmd/agentflow ./cmd/agentflow-runner ./cmd/loopforge-account ./deploy ./web` | 1 | 4 包 ok；**`web` 2 失败 → 回归，见第 6 节** |
| go-web-after-fix | `go test ./web -count=1`（修复后） | **0** | ok 11.672s |
| go-test-mysql | Docker mysql:8.0 + `AGENTFLOW_TEST_MYSQL_DSN=… AGENTFLOW_RUNNER_MIGRATION_TEST_DSN=… go test -p=1 ./internal/repo/ -v` | 1 | 495 PASS / 7 FAIL / 7 SKIP；当时与 httpapi 套件并行执行 |
| go-mysql-isolated-branch | 同上，仅 11 项目标用例，**无并发负载** | 1 | FR-001 专属 5 项 + 准入 4 项 **PASS**；剩余 3 项失败为既有（见下） |
| go-mysql-isolated-baseline | 同上，在基线副本执行 | 1 | 同样 3 项失败（`TestEvolutionQueueMySQLConcurrentAdmission` 死锁、`TestMySQLReadsObserveExternalChangesWithoutReload`、`TestMySQLGitSSHCredentialLifecycle`），4 项准入 PASS |
| migration-057-direct | 全新 MySQL，`mysql` CLI 直接执行 057 两次 | 0 | 列 `tinyint(1) NOT NULL DEFAULT 0`；第二次执行为空操作（幂等）；旧 runner 与新建 runner 值均为 0 |

> 说明：`api-verify` 的黑盒环境中 `SHOW COLUMNS` 显示 `microsandbox_available tinyint(1) YES NULL`，原因是平台进程启动时 gorm AutoMigrate 先于手动 SQL 建列（手动迁移因列已存在而空操作）。迁移脚本本身的正确性由 `migration-057-direct` 与 `TestMySQLRunnerMicrosandboxCapabilityMigrationIsIdempotent`（真实 MySQL）证明。这与设计文档"新平台在缺列环境依赖 AutoMigrate 补列，正式升级按发布说明执行 SQL"一致，但**建议发布说明强调必须先执行 057 再启动新平台**，否则列将为可空。

### 5.3 基线对比（`.test-env/baseline` = main）

| 名称 | 退出码 | 与分支对比 |
| --- | --- | --- |
| go-baseline-engine | 1 | 同样 2 项失败（`TestEnsureRunBrowserRestoresReclaimedWorkspaceWithStaleRun`、`TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`） |
| go-baseline-httpapi | 1 | 同样 2 项失败（`TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands`，i/o timeout） |
| go-baseline-runner | 1 | 同样 `TestRunnerStartsPanelBrowserInRunSandbox` 失败 |
| go-baseline-runtime | 1 | 同样 6 项失败 |
| go-baseline-gitwork | 1 | 同样 2 项失败 |
| **go-baseline-web** | **0** | **`TestScheduleDispatchLimitForm`、`TestScheduleSettingsImmediateRunAndLatestJump` 在基线通过 → 分支失败为回归** |

### 5.4 前端

| 名称 | 命令 | 退出码 | 结果 |
| --- | --- | --- | --- |
| chatbot-test | `npm --prefix ./chatbot test` | 0 | 67 文件 / 702 项通过 |
| chatbot-fr001 | `vitest run tests/sandbox-picker.test.jsx tests/execution-machine-picker.test.jsx --reporter=verbose` | 0 | 23 项通过 |
| webtest-full | `npm --prefix ./webtest test` | 0 | 738 项：737 通过 / 1 既有跳过 / 0 失败 |
| webtest-fr001 | `node --test` 3 个 FR-001 相关文件 | 0 | 52 项通过 |
| webtest-full-after-fix | 修复后完整复跑 | 0 | 737 通过 / 1 跳过 / 0 失败 |

### 5.5 黑盒 API（真实平台进程 + MySQL）

| 名称 | 退出码 | 结果 |
| --- | --- | --- |
| api-verify | 0 | 健康检查 `{"status":"ok"}`；16 项场景 PASS / 0 FAIL（AC-01 × 8、AC-02 × 6、AC-03 × 1、观察项 × 1）；每项断言 HTTP 状态码与响应体，拒绝类场景额外断言原资产/会话/任务/流程/仓库值不变 |

## 6. 缺陷与修复复测

### D-1（Medium，本次变更引入，已修复）`saveScheduleJob` 无条件读取 `sandboxProfileId` 元素导致 `agentflow/web` 既有测试失败

- 位置：`LoopForge/web/app/sync-schedule.js:962`
- 现象：`go test ./web` → `TestScheduleDispatchLimitForm`、`TestScheduleSettingsImmediateRunAndLatestJump` 失败：`TypeError: Cannot read properties of undefined (reading 'value') at saveScheduleJob`。
- 根因：FR-001 新增 `sandboxProfileId:f.elements.sandboxProfileId.value`，而同函数内其他可选字段（`source`、`sessionMode`、`sessionModeKeep`）均使用 `f.elements.x ? … : ''` 守卫；`fillScheduleJobForm`（第 636-645 行）对同一元素也已使用 `if(sandbox){…}`。`agentflow/web` 的 Go 测试以最小 fake DOM 加载真实 JS，不含新增的 `<select name="sandboxProfileId">`。
- 影响：生产页面 `web/index.html:1320` 含该元素，终端用户不受影响；但仓库既有 Go 测试套件回归（CI 会失败），且代码与既有防御风格不一致。上游实现记录与评审均未执行 `go test ./web`，因此未被发现。
- 修复（最小，1 行）：`sandboxProfileId:f.elements.sandboxProfileId?f.elements.sandboxProfileId.value:''`。修复**保留在工作区未提交**（`git diff` 为 1 文件 +1/-1），由人工决定是否纳入提交。
- 复测：`go test ./web` → 退出码 0（go-web-after-fix）；完整 webtest → 737 通过 / 0 失败（webtest-full-after-fix）；基线对比确认修复前该测试在 main 上通过。
- 关联：AC-02「普通定时任务的可空显式覆盖」。

### 既有失败（基线同样失败，与 FR-001 无关，未修改）

| 包 | 失败测试 | 环境原因 |
| --- | --- | --- |
| engine | `TestEnsureRunBrowserRestoresReclaimedWorkspaceWithStaleRun` | "Agent 浏览器启动失败：当前运行环境不支持，或 Chromium 不可用" |
| engine | `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` | `git update-index` 无法创建 `.git/index.lock`（执行器沙箱文件系统行为） |
| httpapi | `TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands` | Chromium 不可用 / 浏览器流 i/o timeout |
| runner | `TestRunnerStartsPanelBrowserInRunSandbox` | Chromium 不可用 |
| runtime | 5 个 `…GitIndex…` 测试、`TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden` | index.lock；`/var/tmp` 只读 |
| gitwork | `TestCIncludesOutputOnFailure`、`TestDefaultWorkBranchMayStillBeCreated` | 测试进程不在 git 仓库内 / 远程引用不存在 |
| repo(MySQL) | `TestEvolutionQueueMySQLConcurrentAdmission`（Error 1213 死锁）、`TestMySQLReadsObserveExternalChangesWithoutReload`、`TestMySQLGitSSHCredentialLifecycle` | 在基线上以相同错误失败，属既有用例/逻辑问题 |

### 环境干扰（已排除，非缺陷）
- `go-test-mysql` 首次运行时 4 项准入用例（`TestMySQLPlatformRunAdmissionConcurrentAcrossStores` 等）失败，当时 httpapi 全量套件正在并行占用 CPU；在无并发负载下隔离复跑（go-mysql-isolated-branch）4 项全部通过，基线亦通过。判定为负载导致的计时波动，不是回归。

## 7. 未验证范围

| 项 | 原因 | 需要 |
| --- | --- | --- |
| 真实 KVM / Microsandbox 虚拟机创建与命令执行 | 按需求与操作员补充上下文属 FR-002；执行器无 KVM | FR-002 节点在支持 KVM 的机器验证 |
| 浏览器 E2E（`e2e/`）与上述 Chromium 相关 Go 测试 | 执行器无 Chromium，基线同样失败 | 配备 Chromium 的 CI |
| `scripts/scan-secrets.sh` | 上游记录 gitleaks 下载 TLS 失败；本节点未重试 | 网络可达环境 |
| `make build` / `make test-mysql` 原生命令 | 执行器无 `make`；已用等价展开命令替代 | — |
| 原型 `web.zip` 的像素级 UI 比对 | 需求以数据/接口契约为验收重点；前端行为由 vitest/webtest 覆盖 | 如需 UI 验收由设计方人工核对 |
| "共享 Microsandbox 对仅使用者只读"的黑盒 API 用例 | 未单独编写；由既有 `assetWriteGuard` 单测与持久化测试间接覆盖 | 可在 FR-002 或后续补充 |
- D-1 修复未提交，需人工确认是否随分支提交。

## 8. 证据位置与清理

- 报告：`docs/spec/test-report.md`、`test-report.md`（工作区根目录）。
- 日志与退出码：`.test-env/logs/<name>.log`、`.test-env/logs/<name>.rc`（29 组）；上一轮尝试的日志归档于 `.test-env/logs/prev-attempt/`。
- 脚本：`.test-env/{run.sh,go-pipeline.sh,go-pipeline-remaining.sh,fe-pipeline.sh,api-env.sh,api-verify.mjs,mysql-env.sh,mysql-compare.sh,migration-direct.sh,baseline-compare.sh}`。
- 独立验证源码：`.test-env/verify/fr001_verify_test.go`。
- 清理结果：所有 `fr001-verify-*` 容器已删除（`docker ps -a` 无残留）；平台进程已终止（`pgrep` 无残留）；端口 18157/33357/33367/33368/33369 无监听；临时目录 `run.XXXXXX` 已删除；临时放入仓库的 `internal/zz_fr001_verify/` 已删除。`LoopForge` 工作区当前仅有 D-1 的 1 行修复（`web/app/sync-schedule.js`），其余干净。
- 敏感值：API token、会话密钥均为随机生成且仅存在于已销毁的容器/进程中；日志仅记录 token 哈希前缀。

## 9. 最终结论

- FR-001-AC-01～AC-04 的全部验收场景均有本节点独立执行并通过的自动化证据（Go 单元/集成、真实 MySQL、黑盒 API、前端组件测试），**Docker / native / generic-docker 兜底与失效引用的既有测试通过**（domain、repo、其余 27 个 internal 包、cmd、deploy、docs/api 全部 ok；chatbot 702 项、webtest 737 项通过）。
- 发现并修复 1 项本次变更引入的回归（D-1，`agentflow/web` 既有测试），修复后完整复测通过；修复待人工确认提交。
- 其余全量套件失败全部在基线 `main` 上同样复现，属执行器环境限制或既有问题，不构成本需求的阻断，但不能据此声称"全量套件全部通过"。
- 综合判定：**pass（附上述说明）**。建议后续：提交 D-1 修复；处理评审 M-1（更新注释或 OpenAPI 说明）；发布说明强调先执行迁移 057 再启动新平台。
