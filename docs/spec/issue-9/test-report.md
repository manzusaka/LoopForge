# FR-005 测试验证报告 · 对话与 LOOP 的 Agent 自动选型支持 Microsandbox

- 平台工作项：`loop-forge-fr-005-microsandbox-auto-selection`
- 仓库：LoopForge（`github:manzusaka/LoopForge`），工作分支 `feature/requirement-9-20261230-1039`，被测 HEAD `6d8c0082739985dc06656104a816546d323515f6`，对照基线 `origin/dev = b5bc9e8c`
- 验证节点：全栈开发 LOOP-测试验证（独立于上游 implement 节点；本报告所有结论均来自本节点在隔离环境中的真实执行，未采信上游口头结论）
- 执行日期：2026-12-30
- **最终结论：通过（AC-01～AC-22 全部由真实执行通过；AC-23/AC-24 待 FR-006 联调；真实外部模型调用与真实 VM 启动不在本期验证范围）**

---

## 1. 上游产物清单与核对结果

| 产物 | 路径 | SHA-256 核对 | 可读 | 与其他产物一致性 |
| --- | --- | --- | --- | --- |
| requirement.md | `.agentflow/inputs/run-1798627143086200294--agent-mxirq69c-37yk/requirementmd.md` | `9f11ad55…2e571` ✅ 一致 | ✅ | 与任务书内联需求、工作区 `FR-005-Microsandbox-v0.3.md`（同版本 v0.3）内容一致；AC-01～24、NFR-001～004 完整 |
| design.md | `…--agent-mxirrfvb-na1o/designmd.md` | `ada974c9…42e9f0` ✅ 一致 | ✅ | 含接口契约表、AC-01～24 验收矩阵与 NFR 验证方式；与需求范围一致，明确"仅改 3 个生产文件" |
| plan.md | `…--agent-my000ieb-87vp/planmd.md` | `c9655a77…17ceb` ✅ 一致 | ✅ | 6 步计划，测试设计（第 3、4、5 节）与 design.md 验证矩阵一致 |
| approval decision ×2 | `…--approval-mxirqkiw-6uy5/decision.md`、`…--approval-mxirrn2e-trg3/decision.md` | `98fef50e…9915` ✅ 两者相同 | ✅ | 均为"Approved by a human gate / 人工批准继续" |
| implementation.md（implement 交付） | `…--implement/implement.md` 与 `…--implement/implementationmd.md` | `dc821295…d41e7` ✅ 两者相同 | ✅ | 自述 15 个新增测试、3 个生产文件改动、RED→GREEN、双轴评审；与 git diff 实际一致（见 §3.2） |
| repository-patch | 无完整 diff，以工作区为准 | — | — | `git diff --stat b5bc9e8c...HEAD` = 6 文件 +1575/−4，与上游摘要完全一致 |

**缺失产物说明（不构成阻塞）**：
- 上游**未提供独立 `test_case.md`**：本报告以 design.md「AC-01～AC-24 独立验收矩阵」与 plan.md 第 3～5 节的测试设计作为用例依据，并逐项映射到实际测试函数。
- 上游**未提供独立 `review.md`**：评审结论仅嵌于 implementation.md 的 `## Standards` / `## Spec` 小节（双轴评审、2 项必须修复的测试证据问题已修复）。本节点未将这部分作为"已验证"采信，而是通过 §3.3 RED 校验与 §3.4 独立探针自行复核测试证据的真实性。
- 未发现产物之间的需求范围、接口契约或测试点矛盾。

## 2. 独立测试环境

| 项 | 配置 |
| --- | --- |
| 隔离方式 | 在执行器任务工作区 `.test-env/LoopForge` 新建 `git clone` 并 checkout 到被测 HEAD `6d8c0082`；**不修改**源检出 `LoopForge/`（验证后 `git status` 仍为 0 变更、HEAD 不变） |
| Go 工具链 | `go1.26.12 linux/amd64`；独立 `GOCACHE`、`GOTMPDIR`、`GOPATH`（模块缓存全新下载，构建缓存冷启动），`GOFLAGS=-buildvcs=false` |
| 前端工具链 | Node `v24.24.0`、npm `11.21.3`；在克隆内执行 `npm --prefix chatbot ci` + `npm run build` 生成 go:embed 所需 `web/native-chat`（exit 0） |
| 数据库 | 既有测试使用内存 SQLite（`repo.OpenTest`），无需外部服务 |
| 环境门控 | 显式 unset `AGENTFLOW_TEST_DOCKER`、`AGENTFLOW_TEST_MYSQL_DSN`、`AGENTFLOW_MYSQL_DSN`、`AGENTFLOW_TEST_NATIVE_PROVIDERS`、`AGENTFLOW_SANDBOX_SMOKE`，与上游基线条件一致，便于对照 |
| 未使用 | 未连接任何生产环境、MySQL、Docker 容器或外部模型服务；未修改执行器全局配置；未启动常驻进程 |
| 环境限制 | 本机无 Chromium/Chrome（`which` 均无），导致 2 个浏览器既有用例失败（见 §4.3）；Docker daemon 可用但按设计 FR-005 验证不依赖真实 VM 启动，未开启 Docker 门控 |

环境脚本原样保存在 `docs/spec/test-evidence/isolated-goenv.sh`。

## 3. 测试范围与方法

### 3.1 被测改动（独立核对）

`git diff b5bc9e8c...HEAD --name-only` 仅 6 个文件：3 个生产文件 + 2 个新增测试文件 + 1 个文档。生产 diff 与 design.md「代码级改动明细」逐条一致：

| 文件 | 改动 |
| --- | --- |
| `internal/engine/sop_sandbox.go` | `supported` 增加 `case SandboxDriverMicrosandbox: return !profile.Privileged`；`bind` 条件由 `!= Docker` 收紧为 `!NativeSandboxDriver(driver)` |
| `internal/engine/runner_auto_assign.go` | `candidateSupportsSandbox` 入口对 Microsandbox 返回 `true` |
| `internal/engine/cloud_pool.go` | `bindPoolRunner` native 过滤条件收紧为 `domain.NativeSandboxDriver(...)` |

静态核查（均通过，见 §5 S1～S7）：生产 diff 未新增任何 `DockerReady`/`MicrosandboxEffectiveReady`/`SupportsNativeSandbox`/探测调用（NFR-001、NFR-004）；`internal/repo/repo.go`、`migrations/`、`go.mod`/`go.sum`、`internal/runtime`、`web/`、`chatbot/`、FR-003 对话/偏好生产文件均无改动（NFR-004、AGENTS.md 分层约束）；`selectSOPSandboxForTargets` 的 `!preflight && len(choices) > 1` 模型调用条件与 `15*time.Second` 超时原样保留（NFR-001）。

### 3.2 上游新增测试执行（15 个函数）

- engine 9 个：`sop_sandbox_microsandbox_test.go`
- httpapi 6 个：`assistant_microsandbox_auto_select_test.go`

### 3.3 RED 校验（证明测试具有判别力，非恒真）

在隔离克隆中仅将 3 个生产文件回退到基线 `b5bc9e8c`，再执行上述 15 个测试，随后恢复到 `6d8c0082`（恢复后 `git status` 干净）。目的：确认新增测试在未修复代码上确实失败，而不是无论如何都通过。

### 3.4 独立探针（本节点补充，仅存在于隔离克隆与证据目录，**不属于 PR**）

审阅上游测试正文后，我发现两处证据可加强之处，并编写 `zz_fr005_verify_probe_test.go` 独立验证：

- **P1（AC-14 严格化）**：上游 engine 用例在"模型返回他项目私有 MSB ID"时仅断言 `err == nil`，未断言返回的 profile 不是该越权 ID。探针断言返回值是可见候选（内置 Docker 或本项目 MSB）且绝不等于越权 ID，并确认他项目资产未被修改。
- **P2（FR-005-01 安全限制继续生效）**：上游未覆盖"特权（`Privileged=true`）Microsandbox 仍被排除"。探针直写特权 MSB 脏数据后断言：不进入模型候选列表；作为仓库首选时在启动与预检两阶段均报"首选沙箱"错误且模型 0 次调用。

### 3.5 回归与契约

- 三包全量回归：`internal/engine`、`internal/repo`、`internal/httpapi`
- 运行时 fail-closed 契约：`internal/runtime` 两个既有用例
- `go build ./...`、`go vet ./...`
- 前端沙箱相关 `webtest`：上游指定的 4 个文件 + 额外 `runners-microsandbox.test.mjs`
- 既有 Docker/native 回归：由三包全量回归覆盖（AC-17）

## 4. 用例执行结果

### 4.1 AC-01～AC-24 逐项结果（本节点独立执行）

| AC | 归属 | 对应测试函数 | 本节点结果 | 证据日志 |
| --- | --- | --- | --- | --- |
| AC-01 | 对话 | `TestConversationMicrosandboxAutoSelectPreferenceDefaultAndToolchain` | ✅ 通过 | 02 |
| AC-02 | 对话 | 同上 | ✅ 通过（偏好默认选 MSB，`WorkspaceDriver` 不变） | 02 |
| AC-03 | 对话 | `TestConversationMicrosandboxAuthorizationScopeAndRejection` | ✅ 通过 | 02 |
| AC-04 | 对话/定时任务 | `TestAssistantTaskMicrosandboxUsesSaverIdentityAndScope/{project_task,personal_task}` | ✅ 通过（规则级：保存人身份/偏好/范围传递；**未触发外部 LLM CLI**） | 02 |
| AC-05 | 对话 | `…PreferenceDefaultAndToolchain` | ✅ 通过 | 02 |
| AC-06 | 共用 | engine `TestSOPSandboxMicrosandboxReadinessDoesNotAffectCandidatesOrOrder`；httpapi `…AuthorizationScopeAndRejection`（AC-06 段） | ✅ 通过（ready/unready/missing/stale 四态，每态断言真实前置条件，stale 为真实 `online_seq` 跨 epoch） | 01、02 |
| AC-07 | LOOP | `TestSOPSandboxMicrosandboxIgnoresPersonalPreferenceAndNativeCapability` | ✅ 通过（个人偏好 docker 不被读取或修改；`SupportsNativeSandbox(microsandbox)==false` 前提成立） | 01 |
| AC-08 | LOOP | `TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation`；`TestMicrosandboxAutoSelectionRunAndPreflightHTTP` | ✅ 通过（`ExecutionRunnerID` 保持原机器） | 01、02 |
| AC-09 | LOOP | `TestPrepareAutoAssignMicrosandboxUnreadyKeepsGeneralCandidates`、`TestCloudPoolSelectSOPSandboxMicrosandboxKeepsPoolScope`、`TestBindPoolRunnerMicrosandboxIgnoresNativeCompatibility` | ✅ 通过（池绑定 0.11s 完成，不空等 native 超时） | 01 |
| AC-10 | LOOP | `TestSOPSandboxMicrosandboxRepositoryPreferenceAndConflict` | ✅ 通过（四态均直选、模型 0 次） | 01 |
| AC-11 | LOOP | 同上（deleted / invalid-config / foreign-private 子用例）+ HTTP 预检 | ✅ 通过 | 01、02 |
| AC-12 | 共用 | LOOP：Pinned 测试 + HTTP `/api/runs`、`/dispatch`；对话：`TestConversationMicrosandboxExplicitBindingAndFrozenReuse` | ✅ 通过 | 01、02 |
| AC-13 | LOOP | Pinned 测试 + HTTP 两个 preflight 接口 | ✅ 通过（预检模型 0 次、无新 Run、`Blocker==""` 且 `Sandbox` 为 MSB；启动独立选型） | 01、02 |
| AC-14 | 共用 | LOOP：Pinned 测试（删除/撤销共享）+ **本节点探针 P1**；对话：`…AuthorizationScopeAndRejection` | ✅ 通过 | 01、02、05 |
| AC-15 | LOOP | `TestSOPSandboxMicrosandboxSingleCandidateAndFallbackOrder` | ✅ 通过（`selectSOPSandboxForTargets` 层注入 `supported` 覆盖，与 design.md AC-15 补充说明一致） | 01 |
| AC-16 | LOOP | 同上（nil-model / empty / out-of-candidate / 真实 15s 超时） | ✅ 通过（超时回退实测 15.06s） | 01 |
| AC-17 | 共用 | 三包全量回归（既有 `TestAutomaticSOPSandbox…`、`TestAutoAssign…`、`TestCloudPool…` 等均 PASS）+ webtest + 静态 S1 | ✅ 通过（无新增失败、无新增探测调用） | 06、10 |
| AC-18 | 共用 | Pinned 测试（`RunEventSandboxSelected` 含 ID、快照 Driver=microsandbox、Dockerfile 一致）+ HTTP `/api/runs`、`/dispatch` | ✅ 通过 | 01、02 |
| AC-19 | 对话 | `…PreferenceDefaultAndToolchain` | ✅ 通过 | 02 |
| AC-20 | 对话 | `TestConversationMicrosandboxExplicitBindingAndFrozenReuse` | ✅ 通过（冻结 Dockerfile/Environment 不受源资产修改影响） | 02 |
| AC-21 | LOOP | `…RepositoryPreferenceAndConflict` | ✅ 通过（报"首选沙箱不同"+"明确指定沙箱"，模型 0 次） | 01 |
| AC-22 | 共用 | 对话：`…PreferenceDefaultAndToolchain` 末段；LOOP：`…SingleCandidateAndFallbackOrder` | ✅ 通过 | 01、02 |
| AC-23 | FR-006 联调 | — | ⏸ **待验证（FR-006 联调）**。本期仅确认选中结果不被篡改、偏好/仓库配置/工作区未被改写、运行时 fail-closed | 08 |
| AC-24 | FR-006 联调 | — | ⏸ **待验证（FR-006 联调）** | — |

NFR 结果：NFR-001 ✅（模型调用计数 + 真实 15s 超时 + 静态 S1/S5）；NFR-002 ✅（engine `TestSOPSandboxMicrosandboxSelectionPrivacyAndFailClosedBoundary`、httpapi `TestSOPSandboxSelectionPromptRedactsAndOmitsSandboxSecrets`，含白名单键断言与前置条件）；NFR-003 ✅（兜底顺序 + `OpenRemoteSandbox` 对 microsandbox 返回 `unsupported runner sandbox driver "microsandbox"`）；NFR-004 ✅（静态 S2～S4、S6 + webtest）。

### 4.2 上游新增测试 + 本节点探针：15 + 2 全部通过

| 范围 | 结果 | 退出码 | 耗时 |
| --- | --- | --- | --- |
| engine 9 个 FR-005 测试 | 9 PASS / 0 FAIL / 0 SKIP | 0 | 15.56s（含 15.06s 超时用例） |
| httpapi 6 个 FR-005 测试（regex 另匹配到既有 FR-003 用例 `TestConversationMicrosandboxSelectionAndLockHTTP`，亦 PASS） | 6 PASS / 0 FAIL / 0 SKIP | 0 | 0.47s |
| 本节点探针 P1、P2 | 2 PASS | 0 | 0.16s |

### 4.3 RED 校验结果（生产文件回退到基线 `b5bc9e8c`）

| 范围 | 结果 | 退出码 | 说明 |
| --- | --- | --- | --- |
| engine 9 个 | **8 FAIL**、1 PASS | 1 | `SingleCandidateAndFallbackOrder` 在基线通过属预期：它直接注入 `supported` 闭包，而 `selectSOPSandboxForTargets` 主体本就未改动 |
| httpapi 6 个 | **1 FAIL**、5 PASS | 1 | 仅 HTTP 集成用例（经 engine 选型）失败；5 个对话用例在基线通过属预期：对话侧复用 FR-003、零生产改动 |

基线失败形态与 FR-005 修复目标完全对应：Microsandbox 候选被 native 判断过滤导致"expected one model call, got 0"或选中 `generic-docker`；仓库首选 MSB 报"当前执行机器或项目无法使用仓库首选沙箱"；`bindPoolRunner` 空等超时"云端执行池…没有在线的执行机器"。恢复 HEAD 后重新执行全部通过。**结论：新增测试具备判别力。**

### 4.4 全量回归（engine + repo + httpapi）

| 指标 | 本节点 | 上游自述 | 对照 |
| --- | --- | --- | --- |
| 退出码 | 1 | 失败（仅既有） | 一致 |
| `--- PASS`（含子测试） | **4489** | 4487 | 差值 2 = 本节点探针 |
| `--- SKIP` | **115** | 115 | 完全一致 |
| `--- FAIL` | **3** | 3 | 同名，见下 |

3 个失败用例（均为环境问题，**在基线 `b5bc9e8c` 上以相同方式失败**，见日志 11，证明非 FR-005 引入）：

1. `internal/engine` `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` — `git update-index … exit status 128: 无法创建 .git/index.lock: 文件已存在`（执行器 git 环境行为）
2. `internal/httpapi` `TestMainBotBrowserStartsAndDrivesRunBrowser` — "Agent 浏览器启动失败：当前运行环境不支持，或 Chromium 不可用"
3. `internal/httpapi` `TestBrowserStreamPushesFramesAndRunsCommands` — 同上

`internal/repo` 包整体 `ok`（40.98s）。

115 个 SKIP 的门控分布：MySQL DSN（约 55）、Docker（约 29 + `AGENTFLOW_TEST_DOCKER` 5）、browser 3、native 2 等；**FR-005 新增 15 个测试 0 skip**。

### 4.5 其他验证

| 项 | 结果 | 退出码 |
| --- | --- | --- |
| `go build ./...`（冷缓存、全新模块下载） | 通过 | 0（1m28s） |
| `go vet ./...` | 通过，0 告警 | 0 |
| `internal/runtime` `TestCreateDriverSandboxMicrosandboxNotImplemented`、`TestOpenRemoteSandboxRejectsUnknownDriver` | 2 PASS（fail-closed 边界未被绕过） | 0 |
| webtest 上游指定 4 文件 | 26 tests / 26 pass / 0 fail / 0 skip | 0（与上游 26/26 一致） |
| webtest 5 文件（加 `runners-microsandbox.test.mjs`） | 42 / 42 / 0 / 0 | 0 |
| chatbot `npm ci` + `npm run build` | 通过 | 0 / 0 |

## 5. 实际命令及退出码

所有命令在 `.test-env/LoopForge`（隔离克隆）内、`source isolated-goenv.sh` 后执行。日志编号对应 `docs/spec/test-evidence/`。

| # | 用途 | 命令 | 退出码 | 日志 |
| --- | --- | --- | --- | --- |
| E0 | 前端依赖与 embed 资源 | `npm --prefix chatbot ci --include=dev --no-audit --no-fund`；`npm --prefix chatbot run build` | 0；0 | chatbot-npm-ci.log、chatbot-build.log |
| E1 | 构建 | `go build ./...` | 0 | go-build.log |
| E2 | engine FR-005 定向 | `go test ./internal/engine/ -run 'TestSOPSandboxMicrosandbox\|TestPrepareAutoAssignMicrosandbox\|TestCloudPoolSelectSOPSandboxMicrosandbox\|TestBindPoolRunnerMicrosandbox' -count=1 -v` | 0 | 01 |
| E3 | httpapi FR-005 定向 | `go test ./internal/httpapi/ -run 'TestConversationMicrosandbox\|TestAssistantTaskMicrosandbox\|TestSOPSandboxSelectionPromptRedacts\|TestMicrosandboxAutoSelectionRunAndPreflightHTTP' -count=1 -v` | 0 | 02 |
| E4 | RED：回退 3 个生产文件后重跑 E2 | `git checkout b5bc9e8c -- <3 files>` + E2 命令 | 1（预期） | 03 |
| E5 | RED：重跑 E3 | 同上 + E3 命令 | 1（预期） | 04 |
| E6 | 恢复 | `git checkout 6d8c0082 -- <3 files>`；`git status` 干净 | 0 | — |
| E7 | 独立探针 | `go test ./internal/engine/ -run 'TestVerifyProbe' -count=1 -v` | 0 | 05 |
| E8 | 三包全量回归 | `go test ./internal/engine/ ./internal/repo/ ./internal/httpapi/ -count=1 -v` | 1（仅 3 个既有环境失败） | 06 |
| E9 | 静态检查 | `git diff b5bc9e8c...HEAD`（grep 探测调用 / 文件名 / Store、migrations、go.mod / FR-003 文件 / 超时条件） | 均符合预期 | 见 §3.1 |
| E10 | vet | `go vet ./...` | 0 | 07 |
| E11 | 运行时 fail-closed | `go test ./internal/runtime/ -run 'TestCreateDriverSandboxMicrosandbox\|TestOpenRemoteSandboxRejectsUnknownDriver' -count=1 -v` | 0 | 08 |
| E12 | webtest 依赖 | `cd webtest && npm ci --no-audit --no-fund` | 0 | 09 |
| E13 | webtest 5 文件 | `node --test tests/{microsandbox-selection,sop-sandbox-selection,assistant-settings-microsandbox,assets-sandbox-microsandbox,runners-microsandbox}.test.mjs` | 0（42/42） | 10 |
| E14 | webtest 4 文件（对照上游） | 同上去掉 runners 文件 | 0（26/26） | 命令行输出 |
| E15 | 3 个既有失败在基线复现 | `git checkout b5bc9e8c`（移出探针文件、unset `CHROME_PATH`）后定向运行 3 个用例 | 1（3 个均 FAIL，与 HEAD 一致） | 11 |
| E16 | 源检出未改动 | `cd LoopForge && git status --short \| wc -l` → 0；HEAD `6d8c0082` | 0 | — |

## 6. 缺陷与修复复测

- **生产代码缺陷：无。** 三处引擎改动与设计一致，15 + 2 个测试全部通过，Docker/native 回归无新增失败。
- **上游测试证据改进项（非产品缺陷，不要求返工，已由本节点探针独立补齐验证）**：
  1. `sop_sandbox_microsandbox_test.go` AC-14 "foreign-private" 子段仅断言 `err == nil`，未断言返回 profile 不等于越权 ID。探针 P1 已验证实际行为正确（返回可见候选、越权 ID 从未写入）。建议后续将 P1 的严格断言并入上游用例。
  2. 上游未覆盖"特权 Microsandbox 仍被排除/拒绝"。探针 P2 已验证 `supported` 返回 `!profile.Privileged` 与仓库首选拒绝均生效。
- 本节点**未修改**任何仓库文件或 PR 内容（探针文件仅在隔离克隆与证据目录中）。

## 7. 未验证范围与受阻项

| 项 | 状态 | 原因 / 处理 |
| --- | --- | --- |
| AC-23、AC-24 | 待验证（FR-006 联调） | 本期无 FR-006 准入实现；不以"选型成功"或运行时 fail-closed 报错冒充准入联调通过 |
| 真实外部模型 LLM 选型调用 | 未执行 | 环境未提供模型凭据；按 design.md 约束，模型行为用规则级回调 mock 验证（15s 超时为真实 context 计时），报告如实区分 |
| 对话 / LOOP 真实 Microsandbox VM 或容器启动 | 未执行（属 FR-007/008） | 本期验证到冻结的 `waiting` 工作区记录、Run 快照与事件；运行时对 `microsandbox` 保持 fail-closed（已验证） |
| `/api/assistant/tasks` 外部 LLM CLI 执行 | 未执行 | AC-04 验证到保存人身份、偏好与候选范围经生产函数 `saveAssistantTask`/`listDueAssistantTasks` 正确传递 |
| 115 个环境门控 SKIP | 未执行 | 需一次性 MySQL、`AGENTFLOW_TEST_DOCKER=1`、浏览器或 native 环境；与 FR-005 选型逻辑无直接关系，按上游同等条件对照（数量完全一致） |
| 3 个既有失败用例 | 环境受阻 | git `index.lock` 行为与 Chromium 缺失；在基线同样失败，非本次改动引入；需执行器维护者提供可用浏览器/git 环境后由仓库方处理 |
| PR #11 状态 | 未独立核验 | 执行器无 `gh`，本节点未使用凭据绕过；仅确认本地分支 HEAD `6d8c0082` 与上游自述的 PR head 一致 |

## 8. 证据位置

`docs/spec/test-evidence/`（工作区根）：

- `go-build.log`、`chatbot-npm-ci.log`、`chatbot-build.log` — 环境构建
- `01-engine-fr005-targeted.log`、`02-httpapi-fr005-targeted.log` — 15 个 FR-005 测试 PASS（-v）
- `03-RED-engine-baseline-prod.log`、`04-RED-httpapi-baseline-prod.log` — 基线生产代码下的 RED 结果
- `05-verify-probes.log`、`zz_fr005_verify_probe_test.go` — 本节点探针源码与结果
- `06-full-regression-3pkg.log` — 三包全量回归（-v，含每个 PASS/SKIP/FAIL）
- `07-go-vet.log`、`08-runtime-fail-closed.log`、`09-webtest-npm-ci.log`、`10-webtest-sandbox.log`
- `11-baseline-3known-failures.log` — 3 个既有失败在基线 `b5bc9e8c` 复现
- `isolated-goenv.sh` — 隔离 Go 环境变量脚本（无敏感值）

日志中的绝对临时路径已替换为 `<GOTMPDIR>`；日志中出现的 `SECRET_*` 字符串为测试内合成的脱敏断言夹具，非真实凭据。

## 9. 清理结果

- 未启动任何常驻进程、容器或外部服务（`pgrep` 确认无残留 `go test` / `node --test` 进程）。
- 隔离环境 `.test-env/`（克隆、~1.2G 构建缓存、~771M 模块缓存、`webtest/node_modules`）已完整删除；模块缓存只读文件先 `chmod -R u+w` 再删除。
- 保留：`docs/spec/test-evidence/`（约 1.1MB）与本报告。
- 源检出 `LoopForge/` 未被触碰：分支 `feature/requirement-9-20261230-1039`、HEAD `6d8c0082`、工作树干净。

## 10. 最终结论

**通过。** 依据：

1. 被测改动范围与设计完全一致（仅 3 个生产文件），未触碰 FR-003、repo、迁移、依赖、前端与运行时。
2. AC-01～AC-22 全部由本节点在隔离环境中真实执行通过（15 个上游测试 + 2 个独立探针，0 skip），RED 校验证明其中 9 个在未修复代码上确实失败。
3. NFR-001～004 通过（模型调用条件与 15s 超时保留、无新增探测调用、prompt 脱敏与最小元数据、兜底顺序与 fail-closed 边界、Docker/native 回归一致）。
4. 全量回归无新增失败：3 个失败均为执行器环境问题且在基线同样失败；SKIP 115 与基线完全一致。
5. AC-23/AC-24 按需求边界标记为待 FR-006 联调；真实模型调用与真实 VM 启动不在本期范围，已如实标注。

非阻塞建议：将本节点探针 P1（AC-14 严格断言）与 P2（特权 MSB 排除）并入上游测试文件，以进一步增强回归保护。
