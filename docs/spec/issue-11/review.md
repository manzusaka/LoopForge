# FR-007 独立代码评审报告（第四轮）· 从内嵌 Dockerfile 本地构建导入 Microsandbox 镜像

- 评审角色：全栈开发 LOOP · 独立评审（仅评审，不修改代码、不提交、不推送）
- 评审日期：2027-01-01
- 被评修订：`feature/requirement-11-20261231-1538` @ **`914f070c45fd9cedd42374720348c1b69c00a7f2`**（HEAD）
- 结论：**PASS（代码评审通过；无 Critical/High/Medium 新缺陷）**。第三轮评审的 F-1（Medium）与 F-3/F-4/F-5/F-6 经本节点逐条核验已有效修复。真实 `msb` 正向导入闭环、三平台实机、FR-006/008/012 联验仍受环境/上游阻塞（见 §7），**这些项目未经实测，不以模拟结果冒充**，发布前必须补齐。
- 本报告为本节点独立撰写，不沿用实现者或测试节点的结论；所有「已验证」项均为本节点实际执行。

## 1. 评审模式与范围

| 项目 | 值 |
|---|---|
| 评审模式 | `delegation`（`ocr delegate preview` / `ocr delegate rule`，OCR v1.15.7，宿主 Agent 逐文件分析） |
| 仓库 | LoopForge（`github:manzusaka/LoopForge`），本地目录 `./LoopForge`，工作树干净 |
| 范围模式 | range：`--from dev --to HEAD`，merge-base `9ff24981dee8b2102c702ec2894b968005d99218` |
| 实际范围 | `9ff24981..914f070c`，5 个提交：`90bd58f1` feat、`61765a89`/`ee6e0e52`/`914f070c` 三轮评审修复、`7659ac70` refactor；36 文件 +5986/−26 |
| 业务背景来源 | 任务书内嵌需求 FR-007 SPEC v0.1（AC-01～22、NFR-001～04、图 1～3、Q1～Q13）；上游 `plan.md`、`test-report.md`（针对 `914f070c`）；上一轮 `docs/spec/review.md`（针对 `ee6e0e52`，作为修复核验依据）；仓库 `AGENTS.md`；人工补充上下文「把流程图加到需求中」（需求已含图 1～3，`requirement.md` sha256 与任务书一致） |
| OCR 规则 | `chatbot/*`：JS/React 规则（严格相等、Hooks、XSS、异步错误处理）；Go 文件：Go Review Principles（错误/并发/上下文/锁/安全边界） |
| `loop-review` 技能 | 当前 Agent 未挂载；Standards/Spec 两维直接对照 `AGENTS.md` 与需求规格逐项检查（§5、§6） |

OCR preview：`total_files=36`，`reviewable_count=23`，`excluded_count=13`（全部为 `*_test.go`，`exclude_reason=default_path`）。两步命令使用相同 `--from dev --to HEAD`。

## 2. 文件覆盖清单

- `total_files`：36
- `reviewed_files`：23（全部 OCR 可评审文件）
- `skipped_files`：0
- `coverage_rate`：23 / 23 可评审文件 = **100%**（按 OCR 全部 36 文件计 23/36 = 64%，其余 13 个为 OCR 默认路径过滤的测试文件，本节点作为证据上下文额外阅读，不计入 reviewed）

| # | (path, status) | 结果 | 备注 |
|---|---|---|---|
| 1 | `chatbot/src/activity.js` (M) | reviewed | 新增 `workspace_image_prepare` 文案映射，严格相等，无 Hooks/XSS 面 |
| 2 | `chatbot/tests/activity.test.mjs` (M) | reviewed | 新增 1 用例，断言 Docker 标签不被 MSB 文案替换 |
| 3 | `internal/domain/runner.go` (M) | reviewed | `RunnerVersionMicrosandboxImagePrep="0.15.0"`；`SupportsMicrosandboxImagePrep` 仅门控镜像准备，不影响 FR-005 选型 |
| 4 | `internal/domain/runner_workspace.go` (M) | reviewed | `prepare_image` 操作；`Tool` 字段；`WorkspaceErrorImagePrepare`；可取消白名单 |
| 5 | `internal/engine/conversation_workspace.go` (M) | reviewed | Prepare 改走 `requestWorkspacePrepareRPC` |
| 6 | `internal/engine/microsandbox_image.go` (A) | reviewed | 桥接、事件队列、`incompleteStage()`（F-1 修复）、三处入口；见 L-1 |
| 7 | `internal/engine/node_execute.go` (M) | reviewed | `executeNode` 在 `acquireRunEnvironment` 前调用 `ensureMicrosandboxImageBeforeEnvironment` |
| 8 | `internal/engine/run_environment.go` (M) | reviewed | 本地 MSB 准备挂接（仅 `defaultExecutionRunner==""`） |
| 9 | `internal/engine/workspace_checkpoint_transport.go` (M) | reviewed | `prepare_image` 白名单；HTTP 回退桥接进度（F-6 修复）；见 L-4 |
| 10 | `internal/engine/workspace_preparation.go` (M) | reviewed | 对话环境准备挂接；`remoteWorkspacePreparation` 的 Prepare 走桥接 |
| 11 | `internal/httpapi/assistant_process.go` (M) | reviewed | `conversationExecutor` 接入进度桥接 |
| 12 | `internal/httpapi/assistant_run_view.go` (M) | reviewed | 新增 `msb_build`/`msb_import` 阶段名 |
| 13 | `internal/httpapi/assistant_workspace_build.go` (M) | reviewed | 按 `update.Tool` 选择工具标签，空值保留 Docker 标签 |
| 14 | `internal/runner/daemon.go` (M) | reviewed | 版本 0.15.0；`omitExitCode`；`sandboxAcquireErrorResult` |
| 15 | `internal/runner/exec.go` (M) | reviewed | `omitExitCode` 字段 |
| 16 | `internal/runner/microsandbox_image.go` (A) | reviewed | `prepare_image` RPC 处理；结构化 Code/stage payload |
| 17 | `internal/runner/run_sandbox.go` (M) | reviewed | 沙箱获取前准备镜像（含 shared 分支，持 `entry.mu`） |
| 18 | `internal/runner/workspace.go` (M) | reviewed | `prepare_image` 在工作区检查前分流 |
| 19 | `internal/runner/workspace_preparation.go` (M) | reviewed | Prepare 失败时结构化镜像错误 |
| 20 | `internal/runtime/sandbox_docker.go` (M) | reviewed | 公共构建抽取；`buildDockerImageWithContext`；见 L-2 |
| 21 | `internal/runtime/sandbox_image_converter.go` (A) | reviewed | 架构校验、导入、验证、清理、脱敏；F-2 解析器未改 |
| 22 | `internal/runtime/sandbox_manager.go` (M) | reviewed | `Manager.PrepareMicrosandboxImage` 懒单例，不占 `slots` |
| 23 | `internal/runtime/sandbox_microsandbox_image.go` (A) | reviewed | 目标标识、缓存真源、singleflight、F-3 修复循环、取消 |

被排除（作为上下文阅读）：`internal/domain/microsandbox_image_prep_test.go`、`internal/engine/{microsandbox_image,msb_fake_cli,msb_review_fix}_test.go`、`internal/httpapi/assistant_microsandbox_image_test.go`、`internal/runner/{microsandbox_image,microsandbox_test,msb_review_fix}_test.go`、`internal/runtime/{msb_review_fix,sandbox_image_converter,sandbox_microsandbox_image,sandbox_msb_extra,sandbox_msb_real_docker}_test.go`。

## 3. 第三轮评审项核验（本节点独立核对）

| 上轮项 | 修复位置 | 核验结果 |
|---|---|---|
| **F-1**（Medium，AC-16）镜像阶段全部成功后非镜像失败被记为 `msb_import.failed` | `engine/microsandbox_image.go:97-108` 新增 `incompleteStage()`；`:267-275` 非结构化错误仅在阶段未完成时发射 | **已修复**。源码核对：`buildDone`/`importDone` 均置位时 `incompleteStage()==""`，不发射镜像失败事件；结构化 `WorkspaceErrorImagePrepare` 仍按 payload/进度归因。`TestRequestWorkspacePrepareRPCNoImageFailureAfterImageStagesDoneAC16`、`…IncompleteImageStageGenericErrorAC16` 本节点执行 PASS |
| **F-3**（Low，AC-13/17）加入者继承已取消共享任务 | `runtime/sandbox_microsandbox_image.go:246-298` 重构为「查找→持 `emitMu`→持 `p.mu` 复查 `cancelled`→注册」循环 | **已修复**。逐场景推演：(a) 新建 entry 被他人加入后取消 → 复查命中、`startWorker` 每轮重置后新建；(b) 加入已取消 entry → 同上；(c) 加入已 `finished` entry → 注册后 `done` 已关闭，直接取得结果。锁序仅 `emitMu→p.mu` 一处嵌套，`broadcast`/`leaveEntry` 均不嵌套，无死锁。`TestMSBPrepareJoinerSkipsEntryCancelledBetweenLookupAndRegistration` 30 轮 PASS |
| **F-4**（Low，AC-15）「本地构建镜像」开始事件重复 | `buildAndConvert` 删除预构建 `broadcast`，仅由 `buildDockerImageWithContext` 发射 | **已修复**。真实子进程阶段序列 `[本地构建镜像 导入 Microsandbox 镜像]`（§7） |
| **F-5**（Low）误导性注释 | `ensureMicrosandboxImageBeforeEnvironment` 注释已改为「直接核对目标缓存、不检查运行中沙箱」 | 注释已修订；每节点一次 RPC + 两次 CLI 的冗余本身保留（L-3） |
| **F-6**（Low）HTTP 回退路径不桥接进度 | `workspace_checkpoint_transport.go:230-233` 复用 `bridgeMSBImageProgress` | **已修复**；`TestHandleWorkspaceCheckpointPrepareImageFallbackBridgesProgress` PASS |
| **F-2**（Medium，实测）真实 `msb` JSON 形状 / 正向导入 | 未改（遵循 YAGNI，无实机样本不猜字段） | **仍受阻**，见 §7 B-1/B-3；非 implement 可解 |
| **F-7**（Low）引擎/Runner 状态根不同 | 未改，移交 FR-016 | 维持记录 |

## 4. 发现（按严重度）

### Critical
无。

### High
无。

### Medium
无新缺陷。上轮 F-2（真实 `msb image list/inspect` JSON 形状未采样、正向导入闭环未实测）仍为**发布前必须消除的实测缺口**，但它不是代码缺陷、也不是 implement 节点在当前环境可解的问题，因此不构成本轮返工项；处置见 §7。

### Low

#### L-1 · `prepare_image` 与本地路径中，镜像阶段尚未开始时的非结构化失败被固定标为「导入 Microsandbox 镜像」
- 位置：`internal/engine/microsandbox_image.go:443`（`ensureMicrosandboxImageBeforeEnvironment`）、`:343` + `:172-181`（`prepareLocalMicrosandboxImage` 经 `msbStageKeyForError` 回退到 `failureStage()`）
- 类别：bug / 可维护性（AC-16 阶段归因，与 F-1 同类但影响更小）
- 触发条件：(a) 远端 `prepare_image` RPC 传输层失败（Runner 离线、超时；`response.Code`/`Payload` 为空且未收到任何进度）；(b) `MicrosandboxTargetPlatform` 返回普通错误「当前执行机器平台 … 不支持」；(c) `Manager.PrepareMicrosandboxImage` 的「root is required」普通错误。以上均不是 `*MicrosandboxImageError`，`failureStage()` 在 `stage==""` 时默认返回 `msb_import`。
- 现象：运行事件写入 `workspace.msb_import.failed`，运行详情把失败阶段标为「导入 Microsandbox 镜像」，而消息文本是正确的（如「执行机器 Runner 不可用」）。对比 `requestWorkspacePrepareRPC` 对非结构化错误已改用 `incompleteStage()`，两条路径不一致。
- 证据：源码直接可查（`failureStage()` 第 206-210 行无「未开始」分支）；本节点未做运行时复现。
- 影响：仅阶段标签误导，不影响清理与缓存。建议 `failureStage()` 增加「无阶段开始时返回空、不发射阶段事件或使用通用 `msb_prepare` 键」。

#### L-2 · `convert()` 的 `docker save` / `msb load` 未清除 ctx 中的 procwatch 观察者，与公共构建路径不对称
- 位置：`internal/runtime/sandbox_image_converter.go:1399`、`:1410`；对照 `sandbox_docker.go:1608`（`buildDockerImageWithContext` 显式 `procwatch.WithObserver(ctx, nil)`）
- 类别：maintainability / NFR-002 防御
- 事实：`convert` 直接把调用方 ctx 传给 `cmd.Run`。若未来某个调用路径在 `PrepareMicrosandboxImage` 之前附带了 procwatch 观察者（如 `withPreparationProgress`），`msb load` 的原始行会以 `workspace.msb_import.progress` 写入运行事件，且 `docker save` 完成会先写一条 `workspace.msb_import.completed`（早于真正导入），与桥接事件重复/乱序。
- 当前生产调用路径（`acquireRunEnvironment`/`acquireConversationEnvironment`/`prepare_image` RPC）在 Prepare 前均未附带 procwatch 观察者，因此为**潜在**问题而非现网缺陷。建议同样 `ctx = procwatch.WithObserver(ctx, nil)`。

#### L-3 ·（沿 F-5）远端机器已有可复用运行环境时，每个节点仍发起一次 `prepare_image` RPC 与两次 `msb` CLI 调用
- 位置：`internal/engine/node_execute.go:696-699`
- 事实：`executeNode` 无条件调用 `ensureMicrosandboxImageBeforeEnvironment`，Runner 侧 `msb image list` + `inspect` 各一次。满足 AC-01「不重复构建/导入」的实质，只是每节点固定开销。可在 FR-016 或性能需求出现时再评估。

#### L-4 · HTTP 回退路径的 `prepare_image` 失败不携带 `payload.stage`
- 位置：`internal/engine/workspace_checkpoint_transport.go:233-243`
- 事实：Runner 路径（`runner/microsandbox_image.go:539-543`）在 `MicrosandboxImageError` 时写入 `{"stage":…}` payload，HTTP 回退路径只设 `Code`。调用方 `msbStageKeyFromPayload` 回退到进度推断，结果通常一致；仅两处实现不对称。

#### L-5 ·（沿 F-7）引擎进程与 Runner 进程的 `.locks/msb-images` 根不同，跨进程 flock 不互斥
- 最坏多构建一次、结果正确；已记录移交 FR-016，本轮不扩大范围。

## 5. 重大行为变化（独立于缺陷）

1. **Runner 最低版本 0.15.0 才能准备 Microsandbox 镜像**（`domain/runner.go:220`、`runner/daemon.go:1848`）。旧 Runner 上的 Microsandbox 任务在 `ensureMicrosandboxImageBeforeEnvironment` 直接失败并提示升级；`SupportMicrosandbox()`（FR-005 选型）仍按 0.14.0 判定，因此选型不会误把任务派给无法准备镜像的机器之外的额外影响。需在发布说明中明示「已注册 Runner 升级前无法执行 Microsandbox 任务」。
2. **沙箱获取阶段任务 ctx 取消的结果状态由 `failed` 改为 `canceled`**（`runner/daemon.go:1043`、`:1128` → `sandboxAcquireErrorResult`，适用所有驱动）。之前为 `RunnerTaskFailed: create runner sandbox: context canceled`，现在与 `exec.go:193-196` 执行阶段一致为 `RunnerTaskCanceled: runner stopped`。引擎 `runner_dispatch.go:395/598` 对 canceled 已有处理；行为更一致，但属跨驱动变化。
3. **镜像准备失败时 `CompleteRequest.ExitCode` 不再单独携带**（`omitExitCode`）。错误文本已含 `(exit N)`，避免 `(exit N) (exit N)`；若存在依赖结构化 `ExitCode` 字段的外部消费方需知悉。
4. **Docker 构建上下文文件写入根由工作区改为上下文根目录**（`sandbox_docker.go:1356-1369`、`:1390`），并新增 `ValidateRelativeFilePath` 校验。语义更严格，Docker 回归 49 项通过（AC-21）。
5. **对话执行器所有 `conversationExecutor` 调用现在都会转发 Docker 构建进度**（`assistant_process.go:181`）；Docker 分支因 `Tool` 为空仍显示「正在构建 Docker 镜像」（`TestMSBBridgeIgnoresDockerProgressAC21`、`TestWithAssistantDockerBuildProgressHonorsToolField` PASS）。

## 6. 工程标准与需求符合性

### 6.1 工程标准（对照 AGENTS.md 与 OCR 规则）
- 分层：无新增 Repo/Store 方法、无迁移、无新配置项；httpapi 改动挂在既有 handler 文件。符合。
- 错误处理：`MicrosandboxImageError.Unwrap` 保留 cause；清理失败以 `Stage: cleanup` 返回失败（NFR-003 不误报成功）；`verify` 失败不吞错。
- 并发：`msbInflight` 的 `waiters/cancelled/finished/listeners/lastStep` 全部在 `p.mu` 下读写；`result/err` 在 `close(done)` 前于锁内写入；监听器 `active` 由 `emitMu` 保护；`broadcast` 回调在 `emitMu` 内串行。未发现数据竞争（静态推断；`-race` 受阻见 §7）。
- 上下文：共享任务 ctx 由 `Background` 派生、仅随「等待者归零」取消；清理使用独立 2 分钟 ctx；`flock` 等待可被共享 ctx 取消。
- 资源：`flockFile` 由 `defer unlockFile`；`limitedCommandBuffer` 上限 4 MiB；`removeMSBBuildDir` 校验 `build-<32hex>` 直系子目录。
- 安全边界：`microsandboxCommandEnv` 白名单 `PATH/HOME/DOCKER_*/TMPDIR`；删除命令仅 `docker image rm <tmpRef>` 与 `msb image remove <targetRef>`（且仅在初始 list 成功并确认目标原不存在时），无 `-f`/prune；`docker save`/`msb load` 均为参数数组；错误原因经正则脱敏 + 配方 token 替换 + 长度截断（NFR-002）。
- 前端：严格相等；文案映射不涉及用户输入。

### 6.2 需求/Spec 逐项结论

| AC | 代码核对结论 | 验证状态（本节点） |
|---|---|---|
| AC-01 触发时机 | 准备仅在 `acquireRunEnvironment`/`acquireConversationEnvironment`/Runner `acquireTaskSandbox`/`executeNode` 边界；保存/偏好/选型/预检零改动 | 模拟通过；「FR-006 准入+名额后」端到端受阻（dev 无 FR-006） |
| AC-02 冻结配方 | `MicrosandboxRecipeFromSpec(run.WorkflowSnapshot.SandboxSnapshot)`；`writeMicrosandboxBuildContext` 仅写正文与排序后的 `Files`，`ValidateSandboxBuildContext` 拒绝根 `Dockerfile` 与路径逃逸 | 模拟 + 真实 `COPY ctx/hello.txt` 构建通过；VM 内核对待 FR-008/012 |
| AC-03 三平台 | `MicrosandboxTargetPlatform`：linux/amd64→amd64、linux/arm64 与 darwin/arm64→arm64；`--platform` 原生构建 | amd64 实测通过；arm64 Linux / Apple Silicon 受阻 |
| AC-04 不套用 Docker 规则 | MSB 路径不经 `dockerImageCache`/预置/标签兼容 | 模拟通过 |
| AC-05 导入+清理+独立解析 | verify→cleanup(Background)→re-verify→返回；实机失败路径镜像集合 diff 为空、`agentflow-msb-*` 为 0 | 实机清理通过；**实机正向导入受阻（F-2）** |
| AC-06 架构校验 | `docker image inspect` 先于 save/load；错误含实际/目标架构；无模拟 | 模拟通过；ARM64 实机受阻 |
| AC-07 失败重建 | 失败清理 tmpRef/工作目录/半成品目标，不续传 | 模拟 + 实机失败清理通过 |
| AC-08～11 缓存键 | `MicrosandboxTargetSpec` 平台+正文+排序路径/内容 len-framing 哈希；排除名称/说明/环境变量/配额 | 模拟通过；实机交叉复用/跨机受阻 |
| AC-12 失效记录 | 以实时 `msb image list/inspect` 为唯一真源；list 失败禁删目标 | 模拟通过 |
| AC-13/14 并发 | 进程内 singleflight + 跨进程 flock + flock 后双检；失败扇出后新请求可重试 | 模拟通过，30 轮压测零失败 |
| AC-15 真实阶段 | 文案来自真实回调；命中仅报「复用」；真实序列无重复 | 模拟 + 实测通过 |
| AC-16 三端一致 | 结构化错误统一格式、含退出码、脱敏；F-1 已修复 | 模拟 + 实机 load 失败文本通过；L-1 为残余低风险 |
| AC-17/18/19 取消 | 单请求取消立即返回；最后等待者取消终止并清理；已发布结果不受影响 | 模拟通过；真实进程组 SIGKILL 实测通过；「停止」/「取消运行」全链路待 FR-008 |
| AC-20 冻结重试 | 重试用 `WorkflowSnapshot.SandboxSnapshot`，新运行读最新 | 模拟通过 |
| AC-21 Docker/Native 回归 | Docker 直接返回原引用；Native 跳过；Docker 回归通过 | 通过 |
| AC-22 清理范围 | 仅移除本次 tmpRef 与确认归属的目标；多标签仅去引用；无全局清理 | 模拟 + 实机通过 |
| NFR-001～004 | 命中跳过构建/转换；env 白名单；仅验证后发布；无新页面/配置/中转 | 符合 |

## 7. 本节点实际执行的核验与限制

| 核验 | 结果 |
|---|---|
| `ocr delegate preview/rule --from dev --to HEAD` | 成功，36/23/13 |
| `go build ./...` | exit 0 |
| `go vet`（domain/runtime/runner/engine/httpapi） | exit 0 |
| FR-007 匹配用例（5 包 `-v`） | **122 PASS / 0 FAIL / 1 SKIP**（runtime 41、engine 26、runner 15、httpapi 24、domain 16；SKIP 为 opt-in 实机探针，已单独执行） |
| 并发/取消/singleflight 子集 `-count=30` | ok |
| 实机探针 `RUN_REAL_DOCKER_CHECK=1`（真实 `docker build` → `docker save` → 真实 `msb load` 失败） | PASS：真实阶段 `[本地构建镜像 导入 Microsandbox 镜像]`；结构化 `stage=import exit=1`；前后 `docker image ls` 逐行 diff 为空；`agentflow-msb-*` 为 0；真实 procwatch 进程组 SIGKILL PASS |
| 5 包全量 `-p=3 -timeout=10m` | 10 项失败：runtime 6（git index.lock ×5、bwrap 路径 ×1）、engine 1（index.lock）、runner 1、httpapi 2（Chromium）。**与测试节点在干净 `9ff24981` 基线上复现的集合完全相同**；本节点未再次搭建基线 worktree，基线复现引用测试节点证据；失败用例所在文件均不在本次 diff 内 |
| chatbot `tests/activity.test.mjs` | 13/13 通过（未重跑全量 715） |
| `msb image list --format json` | 仍为 `catalog ancestor / permits path substitution` 错误（msb 0.8.6，宿主存储根保护），无法采样 JSON 形状 |
| `go test -race` | 未执行（宿主无 gcc/cc/clang） |
| 仓库状态 | 评审全程未改动仓库；测试产生的临时目录已自动清理，`git status` 干净；未提交、未推送 |

### 受阻项（需谁处理）

| # | 未验证项 | 需要谁 |
|---|---|---|
| B-1 | AC-05/AC-08 真实 `msb load` 成功 → 即时清理 → 独立解析 → 复用 | 平台提供非受限存储根的 Linux 执行机，重跑实机探针 |
| B-2 | AC-03 Linux ARM64 / Apple Silicon、AC-06 ARM64 交叉、AC-11 跨机 | 提供对应实机 |
| B-3 | `parseMSBImageListRefs`/`parseMSBInspectOSArch` 以真实 JSON 固化 fixture（F-2） | 在 B-1 机器上采样后补单测；若形状不符，`verify` 恒失败 → 功能不可用（不会静默命中旧缓存） |
| B-4 | AC-01 FR-006 准入时序；AC-16/17/18/19 对话「停止」与 `/api/runs/:id/cancel` 全链路；VM 启动联验 | FR-006/008/012 合入后联合验证 |
| B-5 | `-race` | CI 执行 `go test -race ./internal/runtime/... ./internal/runner/... ./internal/engine/...` |

## 8. 结论

- 第三轮评审唯一 Medium（F-1）与 F-3/F-4/F-6 已在 `914f070c` 有效修复，本轮对 23 个可评审文件全量复审未发现新的 Critical/High/Medium 缺陷；5 项 Low 建议择机处理（L-1/L-2 建议在合入前顺手修正，L-3/L-5 可移交 FR-016）。
- 代码评审结论：**PASS**。
- 发布前置条件（非评审可替代）：在可用 msb 环境完成 B-1/B-3 实测；FR-006/008/012 合入后完成 B-4；CI 补 B-5。镜像准备成功不能替代虚拟机启动验证。
