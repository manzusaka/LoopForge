# FR-006 独立代码评审报告 · Microsandbox 调度准入与容量排队

- 评审角色：全栈开发 LOOP · 独立评审（不采信实现者结论，所有测试均由本节点重新执行）
- 评审模式：`delegation`（OCR CLI 选择文件与规则，本 Agent 逐文件分析）
- 评审日期：2026-12-31
- 结论：**PASS（无 Critical/High 阻断项；6 项 Low 建议，不要求返工）**

## 1. 评审范围与业务背景

| 项目 | 值 |
| --- | --- |
| 仓库 | `LoopForge`（github:manzusaka/LoopForge），本地目录 `./LoopForge` |
| 工作分支 | `feature/requirement-10-20261230-1526` |
| 修订范围 | range 模式：`--from dev`（`dev` = `origin/dev` = 基线 `9ff24981`）→ `HEAD` = `a346e054`；`merge_base` = `9ff24981` |
| 目标提交 | `d0f1146` feat FR-006 + `a346e05` fix（平台池候选去重与固定桶预扫描） |
| 工作区状态 | 干净（`git status` 0 行），无未跟踪改动，评审期间未修改任何文件 |
| 业务背景来源 | 任务书 FR-006 SPEC v0.3（AC-01～24、NFR-001～005、Q1～Q14 定稿）；上游 `requirement.md` / `design.md` / `plan.md` / `test-report.md`；通过 `--background` 传给 OCR 的摘要 |
| 评审规则来源 | OCR 系统规则 `**/*.go`（Go Review Principles）；`loop-review` 技能在本节点**不可用**，Standards/Spec 两个维度由本报告 §4 手工对照 AGENTS.md 与 SPEC 完成 |

业务摘要：FR-005 决定沙箱后，FR-006 判断哪些执行机器可以启动 Microsandbox。复用 FR-004 `MicrosandboxEffectiveReady()`，不新增探测；统一轻量驱动准入接口；对话工作区未就绪即同步拒绝、不排队、不占 LOOP 名额、运行中实例不重查；LOOP 预检在选型确定且无就绪机器时阻塞、待 Agent 选择时仅警告；固定机器不换机不排队，自动分配仅在授权范围内就绪机器中分配；项目自动分配排队沿用 2 分钟离线宽限，全部在线未就绪直接失败；固定机器出队复查原机；不降级到 Docker/Native。

## 2. 文件覆盖清单

OCR `delegate preview --format json --from dev` 输出：`total_files=25`，`reviewable_count=10`，`excluded_count=15`（全部为 `default_path` 排除的 `*_test.go`）。

| 指标 | 值 |
| --- | --- |
| `total_files` | 25 |
| `reviewed_files` | 10 / 10 个可评审文件（生产代码） |
| `skipped_files` | 0 |
| `coverage_rate` | 100%（可评审文件） |
| 排除文件（OCR 默认规则，不计入已评审） | 15 个 `*_test.go`；本节点另行阅读其中与 AC 证据相关的用例作为核验材料（见 §5），但未按生产代码规则逐行评审 |

### 2.1 已评审（reviewed）

| # | (path, status) | 规则组 | 结论 |
| --- | --- | --- | --- |
| 1 | `internal/engine/sandbox_driver_admission.go` (added) | Go | reviewed |
| 2 | `internal/engine/sop_sandbox.go` (modified) | Go | reviewed（纯抽取 `sopSandboxSupportFilter`，行为不变） |
| 3 | `internal/engine/cloud_pool.go` (modified) | Go | reviewed |
| 4 | `internal/engine/run_start.go` (modified) | Go | reviewed |
| 5 | `internal/engine/run_preflight.go` (modified) | Go | reviewed |
| 6 | `internal/engine/runner_auto_assign.go` (modified) | Go | reviewed |
| 7 | `internal/engine/conversation_workspace.go` (modified) | Go | reviewed |
| 8 | `internal/engine/run_ops.go` (modified) | Go | reviewed |
| 9 | `internal/httpapi/assistant_workspace_open.go` (modified) | Go | reviewed |
| 10 | `internal/repo/run_auto_admission.go` (modified) | Go | reviewed |

### 2.2 跳过（skipped）

无。

## 3. 发现（按严重度）

### Critical

无。

### High

无。

### Medium

无。

### Low

| # | 位置 | 类别 | 内容 | 触发条件 / 影响 | 建议 |
| --- | --- | --- | --- | --- | --- |
| L1 | `internal/engine/sandbox_driver_admission.go:74-106` | maintainability | `dockerDriverAdmission`、`nativeDriverAdmission` 及 `sandboxDriverAdmission(driver)` 的 Docker/Native 分支在生产代码中**无任何调用点**（仅 `sandboxDriverAdmission(domain.SandboxDriverMicrosandbox)` 被 4 处调用，Docker/Native 实现只被 `sandbox_driver_admission_test.go` 覆盖）。NFR-004 要求“统一接口、各驱动分别实现”在结构上满足，但 Docker/Native 的原有检查仍分散在 `run_preflight.go`、`candidateSupportsSandbox`、`run_start.go` 中，与新实现形成两份并行逻辑。 | 当前无功能影响；风险在于后续若有人切换到统一接口，需确认两份 Docker/Native 判定（本机 Docker/Native 可用性、远程默认支持）保持一致。 | 保持现状可接受（NFR-005 禁止无关重构）；建议在这两个类型上加一行注释说明“本期仅接口占位，Docker/Native 原检查点不变”，或在后续需求中真正收口。 |
| L2 | `internal/engine/sandbox_driver_admission.go:146` | maintainability | `CheckMicrosandboxRunnerStart(projectID string, userID int64, runnerID string, detailAllowed bool)` 的 `projectID`、`userID` 参数在函数体内未使用；权限门控实际由调用方计算 `detailAllowed` 后传入。 | 无功能影响；导出 API 签名暗示其内部做权限判断，易被误用为“传了 userID 就安全”。 | 删除未使用参数，或在注释中明确“权限由调用方通过 `detailAllowed` 提供”。 |
| L3 | `internal/engine/cloud_pool.go:285` | documentation | 注释仍写“仅 native 家族按池内机器 native 能力过滤；Docker 与 Microsandbox 从通用合格池机器分配”，与紧随其后的 `msbPool` 分支（Microsandbox 也按就绪过滤）矛盾。 | 无功能影响，注释误导。 | 更新注释。 |
| L4 | `internal/engine/run_start.go:463` | performance | 平台池 MSB 路径在随机预选机器（`cloudPoolRunner`→`pickPoolRunner`）未就绪时，改绑 `readyPool[0]`（`eligiblePoolRunners` 按 `repo.Runners()` 顺序的首个就绪节点），而非在就绪节点中随机/按负载选择。 | 仅当预选节点未就绪时发生；多个池节点时就绪流量偏向列表首节点。AC-15/AC-16 不要求池内负载排序（原池逻辑也是随机而非负载），影响为轻微倾斜。 | 可改为在 `readyPool` 中 `rand.Intn`，与 `pickPoolRunner` 保持一致；非本期必须。 |
| L5 | `internal/engine/runner_auto_assign.go:400-405` | other | 当项目自动分配的通用候选仅剩本机平台伪目标（`runner.ID==""`，对 Microsandbox 永不就绪）且无离线机器时，失败原因文案为“项目候选执行机器当前均在线但均未通过 Microsandbox 就绪检查”。本机平台并不存在“检查未通过”的状态。 | 用户看到的诊断与实际原因（本机不支持 Microsandbox）略有偏差；不影响调度结果。 | 可对仅本机候选的情况单独给出“平台服务端本机不支持 Microsandbox，请共享就绪机器”文案。 |
| L6 | `internal/repo/run_auto_admission.go:192-216` | performance | `PromoteQueuedRunsWithAuto` 对每个非弹性桶、在桶未满时每次调度节拍都执行一次 `fixedQueueFailures` 的 SELECT（含 `snapshot` JSON 反序列化），即使该桶没有任何 Microsandbox 排队行；`checkFixedRunSandboxReady` 对非 MSB 行立即返回，但读取成本已发生。 | 节拍频率与桶数量同既有调度；每次多一条索引查询。符合 NFR-001（未新增轮询）。 | 可在 SELECT 中增加 `snapshot LIKE '%microsandbox%'` 之类的粗过滤，或在实现说明中记录该成本；非本期必须。 |

## 4. 需求 / Spec 符合性结论（独立对照）

| AC | 实现落点（已核对源码） | 结论 |
| --- | --- | --- |
| AC-01～05 统一就绪判断 | `microsandboxDriverAdmission.evaluate` 直接调用 `domain.MicrosandboxEffectiveReady`，随后按“本机/离线 → 平台不支持 → 版本无法识别 → 版本过低 → 无本周期报告 → Doctor/Docker 失败”顺序给出原因（`sandbox_driver_admission.go:41-71`）。版本无法识别在 Doctor 判断之前返回（AC-02）；报告缺失/`OnlineSeq` 不匹配返回“尚无本次上线周期有效检查结果”（AC-03）；Doctor/Docker 文案复用 `BuildMicrosandboxMessage`（AC-04）；Docker/Native 原检查点未改动（AC-05）。 | 符合 |
| AC-06～09 对话工作区 | `bindConversationWorkspace` 新建前（`assistant_workspace_open.go:510-529`）与停止/回收/借用 LOOP 工作区时（`:552-580`）在写绑定与保存旧快照之前校验；运行中 `LiveWorkspace`/未停止 LOOP 直接复用不重查；`ensureConversationWorkspace` 仅在重建/恢复分支（`conversation_workspace.go:316`）、`restoreCheckpointBeforeExecution` 无快照分支（`:582`）复查；`StartConversationWorkspace` 经 `startWorkflowDefinitionSeeded` 的服务端准入兜底，工作区不占名额（`TestConversationWorkspacesDoNotHoldSOPSlots` 既有）。 | 符合 |
| AC-10～13 预检 | `classifyPreflightSandbox` 区分确定选型（显式/仓库首选/唯一候选）与待 Agent 选择；确定且无就绪 → `Blocker`；待定且含 MSB 候选 → 仅警告；有就绪但 `rankAutoAssignCandidates` 为空 / 桶满或已有排队 → 排队警告；不调用模型、不预占（`applyPreflightMicrosandboxAdmission` 只读）。`run_start.go:267` 对所有顶层 MSB 启动（含 dispatch、evolution replay）在写 run 行之前再次准入（AC-13）。 | 符合 |
| AC-14～17 固定机器与自动分配 | 固定路径只检查 `ec.ExecutionRunnerID`，不换机不排队；自动分配在 `admitMicrosandboxRunStart` 用 `generalAutoAssignCandidates` 重读 live runner 后过滤就绪，再去重平台候选（AC-16）；池路径 `readyMicrosandboxPoolRunners` 逐节点判断；`bindPoolRunner` 对 MSB 池运行：已有工作区进度的在线机器直接保留（AC-17），否则在就绪节点中重选。 | 符合 |
| AC-18～22 容量排队 | `checkMicrosandboxAutoRunReachable`：在线就绪 → 可达；离线 → 从 `max(QueueEnteredAt, runnerOfflineSince)` 起 `<= 2m` 宽限（正好 2 分钟仍在宽限）；在线未就绪既不计可达也不计离线；无离线且无可达 → 立即失败（AC-20）。固定机器：`fixedQueueFailures` 在事务外只读预计算，`promoteBucket` 中 `occupied >= limit` 的 `break` 先于固定失败处理，轮到时以 `id+status+revision` CAS 置 `failed/unstarted`，不 `occupied++`、不换机、`OnAutoRunFailed` 发布（AC-21）。取消与晋升双向 CAS（AC-22，既有机制 + `TestFixedPromotionCancelConcurrencyDoesNotDoubleStart`）。 | 符合 |
| AC-23～24 与 FR-005 联合 | 准入失败直接返回 `apperr.Conflict`，不改 `profile`/快照/偏好；自动分配准入时重读 `repo.Runner` 取得当前周期报告（AC-24）。FR-005 既有测试仅把“未就绪也能启动 MSB”的预期迁移为 FR-006 阻塞预期，选型断言保留（已逐条查看 diff）。 | 符合 |
| NFR-002 诊断权限 | 预检固定路径 `detailAllowed` 由 `OwnerUserID==0 || CanUseRunner` 决定；对话路径由 `CanUseConversationRunner` 决定；池路径只用汇总文案不暴露节点。运行启动/重试/固定出队路径返回的 `verdict.reason` 为 FR-004 固定文案，不含凭据、环境变量或其他项目机器信息。 | 符合 |
| NFR-004/005 最小改动 | 生产 diff 仅 10 个 Go 文件（+743/−42），无迁移、无前端、无新路由/状态类型/配置项；`sop_sandbox.go` 为纯抽取；`prepareAutoAssign` 抽出 `generalAutoAssignCandidates` 后原错误文案与顺序保持一致。 | 符合 |
| AGENTS.md 分层约束 | 未在 `Store` 上新增领域方法；`RunsRepo` 方法均在 `run_auto_admission.go`；httpapi 改动限于 `agentToolGateway` 既有方法体，未跨领域挂方法。 | 符合 |

## 5. 重大行为变化（独立于缺陷列表）

1. **Microsandbox 启动从“选型即启动”变为“选型后必须通过准入”**（`run_start.go:267-275`）。此前 FR-005 基线允许在绑定机未就绪时创建 MSB 运行（运行时再由 FR-008 失败）；现在首次提交在无就绪目标时同步返回 409，不创建 run 行。影响 `/api/runs`、`/api/issues/:id/dispatch`、对话 `workbench_workspace_open`、evolution replay 等所有经 `startWorkflowDefinitionSeeded` 的入口。这是 SPEC 要求的预期变化。
2. **固定机器队列中的 MSB 运行新增出队复查**（`run_auto_admission.go:188-216, 371-389`）。此前固定队列运行只要名额释放即晋升，离线机器由执行侧等待；现在 MSB 运行在原机未就绪/离线时于轮到名额时被置为 `failed/unstarted` 并记录 `run.failed` 事件。Docker/Native 固定队列行为不变。
3. **平台池绑定等待文案变化**（`cloud_pool.go:304-312`）：池在等待期内无机器时的提示从“没有在线的执行机器，请确认执行机器已启动并在线后重试”改为“没有{在线|Microsandbox 就绪}的执行机器，请确认执行机器已启动并通过检查后重试”。Docker/Native 池运行的超时/等待文案后缀也随之改变（“并在线后重试”→“并通过检查后重试”），属措辞调整，无测试依赖。
4. **对话工作区切换/恢复新增前置校验**：停止的 LOOP 工作区、已回收需要恢复快照的工作区，在接入前会先校验原机 Microsandbox 就绪；失败时不保存旧工作区快照、不改写会话绑定（`assistant_workspace_open.go:567-579` 位于 `checkpoint` 与 `SetAssistantSessionWorkspaceRun` 之前）。
5. **显式 Retry 新增准入**（`run_ops.go:625`）：MSB 运行的显式重试在原机/原池无就绪节点时被拒绝，运行状态与快照不变；设计文档 §5(e) 明确此为约定行为，不属于“逐节点重查”。

## 6. 实际执行的核验与结果

全部在本节点重新执行（Go 1.26.12，Linux amd64），未修改任何生产或测试代码。

| # | 命令 | 结果 |
| --- | --- | --- |
| 1 | `ocr delegate preview --format json --repo ./LoopForge --from dev --background '…'` | 退出 0；mode=range，merge_base=`9ff24981`，25 文件（10 可评审 / 15 测试排除） |
| 2 | `ocr delegate rule --format json --repo ./LoopForge --from dev <10 路径>` | 退出 0；1 个规则组（`**/*.go` Go Review Principles） |
| 3 | OCR 安装 | 环境 initially 无 `ocr`；按技能规则 `npm install -g --prefix <workspace>/.agentflow/tools/ocr @alibaba-group/open-code-review` 安装 v1.15.6（全局 prefix 不可写，改用工作区前缀） |
| 4 | `go build ./...` | 通过 |
| 5 | `go vet ./internal/engine/ ./internal/repo/ ./internal/httpapi/` | 通过 |
| 6 | `gofmt -l <25 个变更 Go 文件>` | 无输出 |
| 7 | `go test ./internal/repo/ -run 'Admission\|AutoAssign\|Promote\|Queue\|Fixed\|Microsandbox' -count=1` | ok |
| 8 | `go test ./internal/engine/ -run 'Microsandbox\|Admission\|AutoAssign\|Preflight\|SOPSandbox\|CloudPool\|Pool\|ConversationWorkspace\|Retry' -count=1` | ok（40s） |
| 9 | `go test ./internal/repo/ -count=1`（全包 SQLite） | ok（24.9s） |
| 10 | `go test ./internal/engine/ -count=1`（全包） | FAIL：仅 `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`（git `index.lock` 已存在） |
| 11 | 基线 `9ff24981` 临时 worktree 复现 #10 同一用例 | 同样 FAIL（相同 `index.lock` 错误）→ 既有环境问题，与本次改动无关 |
| 12 | `go test ./internal/httpapi/ -count=1`（全包） | FAIL：仅 `TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands`（无头浏览器 navigate 失败 / i/o timeout） |
| 13 | 基线 `9ff24981` 临时 worktree（复制 `web/native-chat` 嵌入资产后）复现 #12 两用例 | 同样 FAIL → 既有环境问题，与本次改动无关 |
| 14 | 临时 worktree 清理 | 已 `git worktree remove`，`git worktree list` 仅剩主工作区，`git status` 0 行 |

### 6.1 阅读核验的关键测试（作为 AC 证据，非逐行评审）

- `TestMicrosandboxCheckAutoRunReachableGraceAndOnlineUnready`：以受控 `now` 断言 `graceStart+2m` 返回 `""`、`+2m+1ms` 返回失败；B 在线未就绪不改变两个边界；B 恢复就绪后即使超过宽限仍可达。
- `TestMicrosandboxAutoRunReachableAllOnlineUnreadyFailsImmediatelyAndDequeueSkipsUnready`：全就绪满载首次提交 `queued` 并带 `run.queued` 事件；未就绪机释放名额既不绑定也不失败；全部在线未就绪在下一次调度即 `failed/unstarted`，快照驱动仍为 microsandbox。
- `TestFixedMicrosandboxPromotionRecheckFailureFreesQueueTurn`：桶满时不提前失败；名额释放后同一节拍内 MSB 行 `failed/unstarted`、不换机、带原因事件、`OnAutoRunFailed` 恰好一次、`OccupiedRuns==1`，Docker 行正常晋升。
- `TestBindPoolRunnerMicrosandboxSkipsUnreadyPoolNode`：池绑定跳过未就绪节点，全部未就绪时返回错误。
- FR-005 既有用例（`assistant_microsandbox_auto_select_test.go`、`sop_sandbox_microsandbox_test.go`、`snapshot_deepcopy_test.go` 等）的改动仅为补齐“绑定机就绪”前提与把“未就绪可启动”预期迁移为 FR-006 拒绝预期；选型/快照/事件断言保留，未发现被删除或弱化的 FR-005 断言，未新增 `t.Skip`。

### 6.2 限制与未验证范围

- **MySQL 门控用例未在本节点执行**（无 MySQL 实例；`TestMySQLFixedMicrosandboxPromotionRecheckAndCancelCAS` 等 18 个用例被跳过）。固定出队 CAS 在 SQLite 上通过；MySQL 下的行为依据上游报告，本节点未独立复现。
- `-race` 未运行（执行器无 C 编译器）。
- 真实 Microsandbox 虚拟机启动、镜像导入、内存/虚拟化资源不足按需求边界归 FR-007/FR-008，本评审未验证也未将其作为证据。
- Apple Silicon macOS 与真实 `msb` 仅能核对平台/版本分类逻辑（`domain.ClassifyMicrosandboxSupport`），无法真机联调。
- 本报告中的“源码观察”均为可直接检查的事实（调用点、分支顺序、CAS 条件），未冒充运行时复现；运行时证据以 §6 实际执行的测试为限。

## 7. 结论

- 文件覆盖：10/10 可评审文件 reviewed，0 skipped，覆盖率 100%；15 个测试文件按 OCR 默认规则排除，已作为证据阅读。
- 缺陷：无 Critical/High；无 Medium；6 项 Low（注释陈旧、未使用参数、Docker/Native 准入实现未接线、池内选择倾斜、文案偏差、每节拍一次额外查询），均不阻断合入，可在后续迭代处理。
- 需求符合性：AC-01～AC-24、NFR-001～005 在准入与调度层均有实现落点与自动化证据；重大行为变化均为 SPEC 预期。
- 测试：本节点独立执行 repo 全包通过、engine/httpapi 全包仅各有既有环境失败（已在基线 `9ff24981` 独立复现）。

**最终结论：PASS**（无阻断项）。
