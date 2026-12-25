# 独立评审报告 — microsandbox-fr-001-配置与选择沙箱-01

- 评审角色：全栈开发LOOP-独立评审（不采信实现者结论，所有证据自行核验）
- 日期：2026-12-25
- 结论：**PASS（无 Critical/High 阻断项）**；1 项 Medium、4 项 Low，均不阻断合入，建议在后续 FR 或顺手修复中处理。

## 1. 评审模式与范围

| 项 | 值 |
| --- | --- |
| 评审模式 | `delegation`（OCR 仅做文件选择与规则解析，逐文件分析由本评审完成） |
| 工具 | `open-code-review v1.15.1 (a4057fb8)`。系统未预装 `ocr`，`npm install -g` 因 npmjs TLS `ECONNRESET` 且全局前缀不可写失败；改用 `--registry=https://registry.npmmirror.com` 安装到本地前缀 `/tmp/ocr-cli`，`ocr --version` 验证可用 |
| 仓库 | `LoopForge`（github:manzusaka/LoopForge），本地 `./LoopForge` |
| 分支 / 范围 | `feature/requirement-1-20261224-0627`，`ocr delegate preview --from main --to HEAD`；merge_base `86bcbcd7`，目标 `860e57bb`（2 个提交：`f97f1aa2 feat(sandbox)`、`860e57bb fix(sandbox)`） |
| 工作区状态 | `git status` 干净，无未提交改动 |
| 业务背景来源 | 需求 `requirement.md`（FR-001-AC-01～AC-04）、`design.md` D1～D8、`plan.md`、实现记录 `implementation.md`、操作员补充上下文（Microsandbox 执行驱动 `internal/runtime/createDriverSandbox` 与命令执行由 FR-002 实现）。背景经 `--background-file /tmp/ocr-bg.md` 传给 OCR（2362 字符，OCR 提示超过建议的 2000 字符，仅影响 OCR 自身参考，不影响文件清单） |

## 2. 覆盖率

| 指标 | 值 |
| --- | --- |
| `total_files` | 62 |
| `reviewable_files`（OCR 可评审） | 46 |
| `reviewed_files` | 46 |
| `skipped_files` | 0 |
| `coverage_rate` | 100%（46/46 可评审文件） |
| OCR 排除文件 | 16（`excluded_count`），未计入已评审：15 个 `*_test.go` / `*.test.jsx` / `*.test.mjs`（`default_path`）与 `design.md`（`unsupported_ext`）。测试文件作为证据被读取并实际执行，见第 6 节 |

### 2.1 逐文件清单（全部 `reviewed`）

| 组（OCR 规则） | 文件 | 状态 |
| --- | --- | --- |
| Go | `internal/domain/assets.go` | reviewed |
| Go | `internal/domain/assistant.go` | reviewed |
| Go | `internal/domain/assistant_preferences.go` | reviewed |
| Go | `internal/domain/observability.go` | reviewed |
| Go | `internal/domain/runner.go` | reviewed |
| Go | `internal/domain/shared_schedule.go` | reviewed |
| Go | `internal/domain/sync.go` | reviewed |
| Go | `internal/engine/cloud_pool.go` | reviewed |
| Go | `internal/engine/engine.go` | reviewed |
| Go | `internal/engine/microsandbox.go` | reviewed |
| Go | `internal/engine/run_preflight.go` | reviewed |
| Go | `internal/engine/run_start.go` | reviewed |
| Go | `internal/engine/runner_auto_assign.go` | reviewed |
| Go | `internal/engine/sop_sandbox.go` | reviewed |
| Go | `internal/httpapi/assistant_sandbox.go` | reviewed |
| Go | `internal/httpapi/assistant_schedule.go` | reviewed |
| Go | `internal/httpapi/assistant_schedule_assets.go` | reviewed |
| Go | `internal/httpapi/assistant_tasks.go` | reviewed |
| Go | `internal/httpapi/assistant_workspace_open.go` | reviewed |
| Go | `internal/httpapi/dispatch.go` | reviewed |
| Go | `internal/httpapi/runners.go` | reviewed |
| Go | `internal/httpapi/schedule.go` | reviewed |
| Go | `internal/httpapi/shared_schedules.go` | reviewed |
| Go | `internal/repo/catalog.go` | reviewed |
| Go | `internal/repo/conversation_sandbox.go` | reviewed |
| Go | `internal/repo/models.go` | reviewed |
| Go | `internal/repo/runners.go` | reviewed |
| Go | `internal/repo/shared_schedule_assets.go` | reviewed |
| Go | `internal/repo/shared_schedules.go` | reviewed |
| Go | `internal/runner/client.go` | reviewed |
| Go | `internal/runner/daemon.go` | reviewed |
| Go | `internal/runtime/microsandbox.go` | reviewed |
| SQL | `migrations/057_runner_microsandbox_capability.sql` | reviewed |
| 前端 | `chatbot/src/SandboxPicker.jsx` | reviewed |
| JSON | `chatbot/src/harness-icon-definitions.json` | reviewed |
| YAML | `docs/api/openapi.yaml` | reviewed |
| 前端 | `web/app/assets.js` | reviewed |
| 前端 | `web/app/assistant-settings.js` | reviewed |
| 前端 | `web/app/repo_drawer.js` | reviewed |
| 前端 | `web/app/sops.js` | reviewed |
| 前端 | `web/app/sync-schedule.js` | reviewed |
| 前端 | `web/i18n-en.js` | reviewed |
| 前端 | `web/index.html` | reviewed |
| 前端 | `webtest/tests/assets-agents.test.mjs` | reviewed |
| 前端 | `webtest/tests/projects-repos.test.mjs` | reviewed |
| 前端 | `webtest/tests/sync-schedule.test.mjs` | reviewed |

## 3. 发现（按严重度）

### Critical

无。

### High

无。

### Medium

#### M-1 `PutSandbox` 对原始输入先校验，收紧了 `PUT /api/sandboxes` 的既有契约

- 位置：`internal/repo/catalog.go:587-589`（新增 `domain.ValidateSandboxAssets(v)` 位于 `normalizeSandboxProfile` 之前），关联 `internal/repo/catalog.go:1253-1260` 与 `internal/domain/assets.go:229-232`
- 类别：bug（API 契约回归）/ maintainability
- 触发条件：调用方提交 `driver=native`（或 seatbelt/bwrap/local）且请求体同时带有非空 `dockerfile` 或 `dependencyCache=true`——即直接复用完整资产对象切换驱动的 API 调用。
- 前后行为：
  - 之前：`normalizeSandboxProfile` 的注释与逻辑明确“切换驱动时丢弃另一种配方而不是让保存失败”，`dockerfile`、`dependencyCache`、`privileged` 被静默清理后保存成功。
  - 现在：原始输入先经 `ValidateSandboxAssets`，`!dockerRecipe && v.Dockerfile != nil` 返回“只有 Docker 或 Microsandbox 沙箱可以配置 Dockerfile”，`dependencyCache && !SupportsDependencyCache()` 返回“依赖下载缓存需要…Docker 或 Microsandbox 沙箱”，请求以 400 失败。
- 影响：Web 表单 `saveAsset`（`web/app/assets.js:922-935`）按驱动构造干净载荷，不受影响；仓库内 `PutSandbox` 的生产调用（`httpapi/catalog.go:1069`、`assistant_acceptance.go:171`、`repo/opentest.go`）也不触发。受影响的是绕过前端、直接以完整对象切换驱动的 API 调用方。`normalizeSandboxProfile` 中“switching drivers drops the other one instead of failing the save”的注释与现状矛盾。
- 证据：源码阅读（上述行号）；`go test ./internal/repo -run Microsandbox` 与既有 repo 全量测试通过，说明仓库内无依赖旧行为的调用。
- 修复建议：二选一并保持“失败请求不写入”的保证——(a) 仅对 `microsandbox` 相关约束（`privileged=true`、空白 Dockerfile）在归一化前校验，其余沿用归一化后校验（归一化后校验同样不会写入）；或 (b) 保留现状但更新 `normalizeSandboxProfile` 注释并在 OpenAPI `PUT /api/sandboxes` 说明“非 Docker 同构驱动携带 dockerfile 将被拒绝”。本评审倾向 (a)，与 AC-01“复用 Docker 配置分支”的兼容性目标一致。

### Low

#### L-1 对话工作区驱动不支持的错误文案过时

- 位置：`internal/httpapi/assistant_workspace_open.go:552`
- 类别：documentation / style
- 说明：文案仍为“对话工作区只支持 Docker 或 native 沙箱”，而 `ConversationSandboxDriver` 已接受 `microsandbox`。仅在历史快照携带其他驱动时触发，影响面小。建议改为“Docker、Microsandbox 或 native”，与 `internal/repo/conversation_sandbox.go:37` 一致。

#### L-2 目标池模式下 Microsandbox 兼容判断重复查询

- 位置：`internal/engine/sop_sandbox.go:56-61`、`:167-177`、`:166-170`
- 类别：performance
- 说明：云池非固定路径下，`microsandboxAvailable` 闭包每次调用都执行 `e.eligiblePoolRunners(poolLabel)`；`supported()` 在候选过滤与模型结果复检循环中对每个候选各调用一次。native 分支只在函数开头取一次 runner。候选数量通常个位数，实际影响有限，但可在 `selectSOPSandbox` 内缓存一次池列表。另：仓库首选因 `bind()` 失败（仓库凭据/仓库能力不满足）也记录为“不兼容当前执行机器，已回退”，原因文案略不精确。

#### L-3 定时任务沙箱空选项文案在切换任务类型后不更新

- 位置：`web/app/sync-schedule.js:643`
- 类别：maintainability
- 说明：空选项标签按 `fillScheduleJobForm` 调用时的 `jobKind` 一次性生成为“由 Agent 选择”或“跟随 LOOP 的设置”；用户在弹窗内切换 AI/LOOP 类型后标签不变。后端对空值的语义（AI 自动选择 / LOOP 跟随流程）不受影响。建议在 `syncScheduleJobKind()` 中同步刷新首个选项文本。

#### L-4 本机 Microsandbox 探测在持锁期间执行外部命令

- 位置：`internal/runtime/microsandbox.go:22-30`、`:33-48`
- 类别：performance
- 说明：`MicrosandboxAvailable()` 持有包级互斥锁运行 `msb --version`（最长 2s）与 `DockerReady()`；并发调用方串行等待，最坏约 2s。30 秒缓存使该成本 rarely 发生，且与仓库内 `DockerReady()` 的短缓存风格一致，故仅作提示；若未来在请求热路径频繁调用，可改为 `singleflight` 或双检缓存。

## 4. 重大行为变化（独立于缺陷列表）

1. **个人（无项目）对话可选沙箱**：`chatbot/src/SandboxPicker.jsx` 删除 `if (!chat.projectId) return null`，`internal/httpapi/assistant_sandbox.go:22-26` 不再拒绝 `ProjectID==""` 的会话；个人会话仅允许 `profile.Shared`（否则 403“个人对话仅可以选择共享的沙箱配置”）。此前所有个人会话的 `PUT /api/assistant/sessions/{id}/sandbox` 均返回 403。调用方若依赖该 403 需注意。
2. **`PUT /api/sandboxes` 原始输入校验收紧**：见 M-1。
3. **构建上下文路径校验对所有驱动生效**：`internal/domain/assets.go:355-358` 新增“键包含反斜杠即拒绝”，Docker 资产同样受影响；已存储的此类资产重新保存将失败（符合 AC-01“复用现有构建上下文校验”，但属于对既有 Docker 资产的更严格约束）。
4. **定时任务显式覆盖进入运行快照**：`internal/engine/run_start.go:188-192` 在选型前把 `ScheduleSandboxProfileID` 固化为 `wf.AutoSelectSandbox=false` + `wf.SandboxProfileID`，随 `WorkflowSnapshot` 持久化。重跑（rerun）该运行时将沿用固定沙箱而不是重新自动选型。`TelemetryContext.ScheduleSandboxProfileID` 标记 `json:"-"`，不进入持久化遥测。
5. **选型来源文案变化**：仓库首选命中改为“使用仓库首选沙箱 <id>（<driver>）”；Microsandbox 首选不兼容时在来源后追加“；仓库首选 <id>（microsandbox）不兼容当前执行机器，已回退”。下游若解析该字符串需同步。
6. **定时任务保存对失效沙箱引用返回 400**：`internal/httpapi/schedule.go:82-90`。已有任务引用的沙箱被删除后，编辑该任务任何字段都会被拒绝，直到清空覆盖；前端以禁用的“已不可用 · <id>”选项保留原值（`web/app/sync-schedule.js:645`），与仓库首选行为一致。
7. **共享定时任务版本固定沙箱引用**：`internal/repo/shared_schedules.go:96-107` 将 `SandboxProfileID` 写入版本并加入 `Assets`（`Type:"sandbox"`）；源任务后续修改不影响已订阅任务；沙箱未共享时发布预览出现 `sandbox` blocker，`sharedScheduleAssets` 直接返回 `ErrSharedScheduleReferences`。
8. **Runner 注册/心跳新增 `microsandboxAvailable`**：缺省为 false，不拒绝旧 Runner 心跳（`internal/httpapi/runners.go:857,881`、`internal/repo/runners.go:242,460`）；`Runner.SupportsMicrosandbox()` 要求 `online && linux && 显式 true`。
9. **多处错误文案由“Docker”改为“Docker 或 Microsandbox”**（`assets.go`、`conversation_sandbox.go`、`run_preflight.go`），对文案做精确匹配的客户端或测试需调整。

## 5. 需求 / Spec 符合性结论

| 验收组 | 结论 | 关键证据（均为本评审读取源码或自行执行测试所得） |
| --- | --- | --- |
| FR-001-AC-01 资产配置与偏好 | 符合 | `ValidateSandboxAssets` 对 `microsandbox` 复用 Dockerfile/`ValidateManagedFiles`/环境变量/资源校验，`privileged=true` 明确报错而非归一化（`assets.go:220-222`）；`normalizeSandboxProfile` 对 Docker 同构驱动保留配方；`ValidAssistantWorkspaceDriver` 接受 `microsandbox`；无 seed/迁移代码（`grep PutSandbox` 生产调用仅 3 处，均非 Microsandbox 默认资产）。测试：`TestValidateSandboxAssets`、`TestPutSandboxMicrosandboxRoundTripAndRejectedUpdateIsAtomic`、`TestValidAssistantWorkspaceDriver`、webtest `Microsandbox reuses the Docker recipe…` 通过 |
| FR-001-AC-02 授权显式选择与回显 | 符合 | 项目/个人会话经 `ConversationSandbox` 校验，个人会话额外要求 `Shared`；`RunID!=""`/共享会话仍 403；`scheduleJobs` 保存经 `ConversationSandbox` 校验且不替换；`bindSharedSchedule` 复制版本引用；前端选择器分组顺序 Microsandbox→Docker→native，首项“由 Agent 选择”，失效项禁用。显式 Microsandbox 在机器不兼容时返回明确错误而不降级（`run_preflight.go:220-234`、`run_start.go:223-230`）。测试：`TestSessionMicrosandboxSelectionAuthorizesPersonalAndLockedConversations`、`TestScheduleJobMicrosandboxOverrideSaveAndValidation`、`TestSharedScheduleSubscriptionKeepsPublishedMicrosandbox`、`TestWorkflowSaveAuthorizesMicrosandboxReference`、chatbot 23 项通过 |
| FR-001-AC-03 兼容感知自动选型 | 符合 | `Runner.SupportsMicrosandbox` 矩阵；本机路径 `engine.microsandboxPlatformAvailable` + `e.executes()`/`LocalExecutionEnabled()` 门控，探测失败保守 false；`selectSOPSandbox`/`candidateSupportsSandbox`/`bindPoolRunner`/`conversationSandboxChoices` 均在 Agent 匹配前过滤，并在模型返回后按实时能力复检；仓库首选仅在 Microsandbox 不兼容时回退并记录原因，`ConversationSandbox` 错误保持原语义；Agent 候选 `SOPSandboxCandidate` 仅含 ID/Name/Driver/Toolchain/Project。测试：engine 9 项、httpapi `TestConversationMicrosandboxChoicesFilterBeforePreference`、`TestConversationAgentCannotSelectFilteredMicrosandbox` 通过 |
| FR-001-AC-04 运行选择锁定与快照 | 符合 | `RunnerSandbox` 对 `Environment` 与 `Dockerfile.Files` 做 map 深拷贝（`assets.go:249-263`）；统一 `resolveSandbox` → `wf.SandboxSnapshot` 写入；会话切换经 `SetAssistantSessionSandbox` 既有锁路径。测试：`TestRunnerSandboxDeepCopiesNestedConfiguration`、`TestScheduledMicrosandboxOverrideFreezesRunSnapshot`、`TestConversationMicrosandboxSnapshotSurvivesSourceAndSelectionChanges` 通过 |

补充说明：

- 按操作员补充上下文，`internal/runtime` 的 Microsandbox 执行驱动（`createDriverSandbox` 的 microsandbox 分支与命令执行）由 FR-002 实现。本需求中显式/自动选择 Microsandbox 的工作区在 FR-002 落地前无法真正执行，但平台不会静默降级（返回“不支持沙箱”错误），符合 AC-02“显式 Microsandbox 不自动降级”的边界约定。
- `AGENTS.md` 约束核对：schema 变更仅为 `migrations/057_*.sql` 手动 SQL（与 056 同风格、幂等、只加列），无启动自愈/seed 代码；`Store` 未新增领域方法；handler 归属未变化；提交信息符合 Conventional Commits。
- 未发现 Dockerfile 内容或环境变量值进入日志、指标或 Agent 候选的路径。

## 6. 实际执行的核验与限制

| 核验 | 结果 |
| --- | --- |
| `ocr delegate preview --format json --from main --to HEAD` | 成功：range 模式，62 文件，46 可评审 / 16 排除 |
| `ocr delegate rule --format json --from main --to HEAD <46 paths>`（与 preview 相同范围参数） | 成功：4 个规则组（前端通用 10 文件、JSON 1、YAML 1、Go 32、SQL 1） |
| `git --no-pager diff 86bcbcd7..HEAD -- <path>` 逐文件读取 | 完成，46/46 |
| `go test ./internal/domain ./internal/repo ./internal/engine ./internal/httpapi ./internal/runtime -run 'Microsandbox\|…' -count=1` | 通过（5 包 ok）；`-v` 确认 engine 9 项、httpapi 10 项、repo 2 项 Microsandbox 测试实际执行并通过 |
| `go vet` 受影响 6 个包 | 通过 |
| `npx vitest run tests/sandbox-picker.test.jsx tests/execution-machine-picker.test.jsx`（chatbot） | 2 文件 23 项通过 |
| `node --test tests/assets-agents.test.mjs tests/projects-repos.test.mjs tests/sync-schedule.test.mjs`（webtest） | 52 项通过，0 失败 |
| MySQL 057 迁移实库测试 | **未执行**（环境无 MySQL 镜像，与实现记录一致）；仅通过源码比对 056 确认语法与幂等结构一致 |
| 全量 Go / webtest / chatbot 套件 | **未在本评审中重复执行**；实现记录中的全量结果（未改动区域的 Chromium / Git index.lock / bwrap 环境失败）未作为本评审证据 |
| 真实 KVM / Microsandbox 执行 | 不在本需求范围（FR-002） |

限制声明：本评审的所有结论基于源码阅读与本节列出的实际命令输出；M-1 与各 Low 项为源码可直达的事实，未做运行时复现。未执行的项目不得视为已验证通过。
