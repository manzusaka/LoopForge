# FR-007 独立测试验证报告 · 从内嵌 Dockerfile 本地构建导入 Microsandbox 镜像

- 需求：FR-007（平台工作项 `issue-1798718024434553677`，P0，SPEC v0.1，含图 1～3 已确认流程图与 Q1～Q13 澄清）
- 被测版本：`feature/requirement-11-20261231-1538` @ **`914f070c45fd9cedd42374720348c1b69c00a7f2`**（第三轮独立评审返工后的最终 HEAD；基线 `origin/dev = 9ff24981`，工作树干净）
- 本轮性质：对 `914f070c` 的**完整独立重跑**。上一版报告针对 `ee6e0e52`，其后独立评审（`docs/spec/review.md`，REWORK）提出 F-1（Medium）与 F-3～F-7，实现节点以 `914f070c` 修复 F-1/F-3/F-4/F-5/F-6。本轮全部结论均基于本节点实际执行，不沿用上游或上一轮结论。
- 验证角色：全栈开发 LOOP-测试验证（独立于实现节点；本节点未修改仓库任何文件，`git status` 干净）
- 验证日期：2027-01-01
- 证据目录：`.agentflow/evidence/r4-914f070c/`（30 个文件 + `SHA256SUMS`）
- **最终结论：部分验证通过（PASS-WITH-BLOCKERS），未发现需上游返工的缺陷。** 单元/集成/模拟层全部通过且零新增回归；第三轮 5 项修复均经本节点逐条与真实子进程层面确认；真实 Docker 构建、真实 `msb load` 失败处理、真实即时清理、真实进程组终止已实测。真实 `msb` 正向导入、三平台实机、VM 启动联验受环境与上游依赖阻塞，未以模拟冒充实测。

---

## 1. 上游产物清单与核对结果

| 产物 | 路径 | SHA-256 核对 | 核对结论 |
| --- | --- | --- | --- |
| requirement.md | `.agentflow/inputs/agent-mxirq69c-37yk/requirementmd.md` | ✅ `d8147d77…` 与任务书一致 | AC-01～22、NFR-001～04、图 1～3 原文齐全；人工补充上下文「把流程图加到需求中」已满足 |
| design.md | `.agentflow/inputs/agent-mxirrfvb-na1o/designmd.md` | ✅ `aec61c9d…` 一致 | D1～D11 决策、ImageConverter 接口契约、CLI 契约、入口链路映射 |
| plan.md | `.agentflow/inputs/agent-my000ieb-87vp/planmd.md` | ✅ `dc6c8d4f…` 一致 | 任务 1.1～8.3；§7 测试矩阵、§8 实机验收边界。`docs/spec/plan.md` 仅勾选状态 `[ ]`→`[x]` 不同，内容无差异 |
| approval ×2 | `.agentflow/inputs/approval-*/decision.md` | ✅ `98fef50e…` 一致 | 人工门禁批准 |
| implementation.md | `.agentflow/inputs/implement/implementationmd.md`（与根目录 `implementation.md`、`docs/spec/implementation.md` 三份 `97a12111…` 完全一致，`cmp` 校验） | ✅ | 含三轮审查记录、AC 证据表、实机记录、受阻项、依赖缺口清单 |
| review.md | `docs/spec/review.md`（工作区根，非 `.agentflow/inputs`） | — | 独立代码评审（范围 `9ff24981..ee6e0e52`）：REWORK，F-1 Medium + F-2～F-7。本轮作为修复验证依据逐项核对 |
| test_case.md | — | — | **不存在**。上游未产出独立用例文件；本节点以 requirement.md 的 AC-01～22 与 plan.md §7 测试矩阵为用例锚点逐项执行，不以缺失产物为已验证 |
| 上一轮 test-report.md | `docs/spec/test-report.md`（针对 `ee6e0e52`，已被本报告覆盖） | — | 其缺陷 D-1 即评审 F-4；本轮在 `914f070c` 上验证已修复 |

**产物间一致性核对**：requirement ↔ design ↔ plan ↔ implementation ↔ review 在以下契约上一致，无矛盾：(a) 公共构建 + 分支转换（Q1/Q11）；(b) 成功/失败/最后取消均即时清理、不保留中间镜像（Q3/Q12/Q13）；(c) 同机同架构同配方复用（Q4）；(d) 一次构建导入共享结果（Q7）；(e) 原运行冻结、新运行最新配置（Q8）；(f) 长期回收归 FR-016（Q9）。

**实现与计划的一处有意偏差（已在实现记录说明，本节点核对合理）**：plan 4.1 原计划写 `<key32>.json` 索引；门禁返工后改为「以实时 `msb image list/inspect` 为唯一命中真源、受管标识为 `agentflow-msb-img-` tag 前缀、不写任何旁路 JSON」。该偏差更严格地满足 AC-12/NFR-003，且实现记录有 RED→GREEN 证据。本轮实测确认成功/失败路径 `.locks/msb-images/` 下均无 `.json`/`build-*` 残留。

---

## 2. 独立测试环境

| 项 | 值（`00-env.txt`） |
| --- | --- |
| 宿主 | Linux `7.3.9-300.fc45.x86_64`，x86_64，容器 mount namespace |
| Go | `go1.26.12 linux/amd64` |
| Docker | Server `29.10.2` amd64，本机 daemon 可用；测试前本地镜像 6 个 tag |
| Microsandbox CLI | `msb 0.8.6` |
| Node / npm | `v24.24.0` / `11.21.3` |
| 不可用工具 | `make`、`gcc`、`clang`（→ `make test`/`make coverage-go` 原命令与 `go test -race` 受阻，见 §9） |
| 隔离方式 | 独立 `GOCACHE=…/.agentflow/gocache-testverify`（不触碰宿主默认缓存）；证据目录独立于上一轮（`r4-914f070c/`）；基线对照使用 `git worktree add --detach …/.agentflow/baseline-9ff24981 9ff24981`（仓库非 shallow；基线 worktree 内 `chatbot/node_modules` 临时软链到主检出并用项目 `vite build` 生成 `web/native-chat` 嵌入产物以通过编译；测后 `worktree remove --force` + `prune`） |
| 未修改项 | 未改执行器全局配置、未改 `~/.microsandbox`、未写入宿主绝对路径、未提交或推送任何代码 |
| 生产连接 | 无。全部为本地进程与本机 Docker daemon |

### 2.1 关键环境阻塞的独立复核

`msb image list --format json` → `error: io error: catalog ancestor / permits path substitution; use a storage root protected from other accounts`（exit 1，`00-env.txt` 末行）。与实现记录、上一轮报告、评审 F-2 一致。这是宿主 `/` 属主触发的 msb 存储根保护，会话级无法绕过，必须由平台提供非受限挂载的机器。

---

## 3. 测试范围与策略

1. **构建与静态检查**：`go build ./...`、`go vet`（5 个变更包）。
2. **FR-007 相关用例逐条**：5 包 `-v` 执行，取每条 PASS 证据（含第三轮新增 F-1/F-3/F-4/F-6 用例）。
3. **真实子进程实测（非 mock）**：`RUN_REAL_DOCKER_CHECK=1` 真实 `docker build` → `docker save` → 真实 `msb load`；独立于测试断言用前后 `docker image ls` 快照 diff 验证清理；提取真实阶段序列验证 F-4。
4. **并发/取消压力**：MSB 核心 `-count=20`，并发/取消子集 `-count=50`（作为 `-race` 受阻的替代证据）。
5. **基线对照回归**：5 包全量在分支与干净 `9ff24981` worktree 上各跑一次，逐项比对失败集合。
6. **相邻需求面回归**：FR-005 选型/预检、FR-006 准入面、Docker 预置/legacy/缓存、`createDriverSandbox` fail-closed。
7. **前端**：`cd chatbot && npx vitest run`。
8. **生产代码静态审计**：删除命令 argv（无 `-f`/prune）、`msb image list` 无 `--local/--remote`、子进程 env 白名单、Runner 版本常量、无 migrations/repo/新配置项、F-1 `incompleteStage` 与 F-5 注释落实。

---

## 4. 实际执行命令与退出码

工作目录 `LoopForge/`，`GOCACHE` 指向独立缓存。退出码直接取自 shell 并写入日志末行 `EXIT_CODE=`，未经管道掩盖。

| # | 用途 | 命令 | 退出码 | 结果 | 证据 |
| --- | --- | --- | --- | --- | --- |
| 1 | 全量编译 | `go build ./...` | 0 | 通过 | `01-build.log` |
| 2 | 静态检查 | `go vet ./internal/domain ./internal/runtime ./internal/runner ./internal/engine ./internal/httpapi` | 0 | 通过 | `02-vet.log` |
| 3 | MSB 核心 20 轮 | `go test ./internal/runtime -run 'TestMSB\|TestMicrosandbox\|TestDockerBranchAcquire\|TestRedactMicrosandbox' -count=20 -timeout=240s` | 0 | ok | `04-msb-core-x20.log` |
| 4 | **真实 Docker+msb 探针 + 真实进程组终止** | `RUN_REAL_DOCKER_CHECK=1 go test ./internal/runtime -run 'TestRealDockerBuildAndMSBLoadCleanupProbe\|TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel' -count=1 -v -timeout=180s` | 0 | 2 PASS | `05-real-docker-probe.log`、`05-docker-images-after.txt` |
| 5 | 分支 5 包全量 | `go test -p=3 ./internal/domain ./internal/runtime ./internal/runner ./internal/engine ./internal/httpapi -count=1 -timeout=10m` | **1** | 10 项失败，全部为基线预置失败（§5） | `07-branch-5pkgs.log`、`07-branch-failures.txt` |
| 6 | chatbot | `cd chatbot && npx vitest run` | 0 | **67 文件 / 715 用例全部通过** | `08-chatbot.log` |
| 7 | 基线对照 runtime | 基线 worktree：`go test ./internal/runtime -run 'TestRestoreProjectAgentGitIndex\|TestProjectAgentGitIndex\|TestBwrapUsesCanonical…' -count=1 -v` | 1 | 同 6 项失败 | `09-baseline-runtime.log` |
| 8 | 基线对照 engine | `go test ./internal/engine -run TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock -count=1 -v` | 1 | 同 1 项失败 | `09-baseline-engine.log` |
| 9 | 基线对照 runner | `go test ./internal/runner -run TestRunnerStartsPanelBrowserInRunSandbox -count=1 -v`（先 `vite build` exit 0） | 1 | 同 1 项失败（`Chromium 不可用`） | `09-baseline-runner.log`、`09-baseline-chatbot-build.log` |
| 10 | 基线对照 httpapi | `go test ./internal/httpapi -run 'TestMainBotBrowserStartsAndDrivesRunBrowser\|TestBrowserStreamPushesFramesAndRunsCommands' -count=1 -v` | 1 | 同 2 项失败（`Chromium 不可用`） | `09-baseline-httpapi.log` |
| 11 | FR-007 runtime 逐条 | `go test ./internal/runtime -run '<FR-007 正则>' -count=1 -v` | 0 | **39 PASS / 0 FAIL / 1 SKIP**（opt-in 实机探针，已由 #4 单独执行 PASS） | `10-fr007-runtime-verbose.log` |
| 12 | FR-007 domain/runner/engine/httpapi 逐条 | `go test ./internal/<pkg> -run '<FR-007 正则>' -count=1 -v` | 0 ×4 | **16 + 15 + 26 + 24 = 81 PASS / 0 FAIL / 0 SKIP** | `10-fr007-{domain,runner,engine,httpapi}-verbose.log` |
| 13 | 并发/取消 50 轮 | `go test ./internal/runtime -run 'TestMSBPreparerConcurrent\|…IndividualCancellation\|…LastWaiterCancel\|…SharedFailure\|…CrossInstanceFlock\|TestMSBListenerNoConcurrent\|TestMSBPrepareJoinerSkips\|TestMSBFreshBuildEmitsSingle' -count=50 -timeout=10m` | 0 | ok | `11-concurrency-x50.log` |
| 14 | FR-005/006 面 + 选型 | `go test ./internal/engine -run 'SopSandbox\|Microsandbox\|RunnerAutoAssign\|CloudPool\|Preflight\|Select\|SupportsMicrosandbox\|ClassifyMicrosandbox' -v` | 0 | 32 PASS | `12-fr005-006-surface.log` |
| 15 | domain FR-005 | `go test ./internal/domain -run 'Microsandbox\|RunnerVersion\|ClassifyMicrosandbox' -v` | 0 | 17 PASS | `12-domain-fr005.log` |
| 16 | Docker 回归 | `go test ./internal/runtime -run 'TestDocker\|TestEnsureDockerImage\|TestCreateDriverSandbox\|TestLegacy\|TestPreset\|TestImageCache' -v` | 0 | 49 PASS / 0 FAIL / 14 SKIP（预置 opt-in 冒烟，§5.3） | `12-docker-regression.log` |
| 17 | 生产代码静态审计 | grep argv/env/常量/边界（§6.3） | — | 符合 | `13-static-audit.txt` |
| — | `make test` / `make coverage-go` | 未执行 | — | 环境无 `make`；#5 即 `test:` 目标的 `-p=3/-timeout=10m` 放宽版（`-p=16 -timeout=4m` 下 httpapi 约 270s 必然超时，上游已证实） | — |
| — | `go test -race` | 未执行 | — | 无 C 编译器（上游与上一轮均已实证 `cgo: C compiler "gcc" not found`）；以 #3/#13 多轮压测替代，**不等价于竞态检测** | — |

FR-007 正则（#11/#12）：`MSB|Microsandbox|PrepareImage|PrepareMicrosandbox|DockerBranchAcquire|RedactMicrosandbox|ParseMSB|RemotePrepare|RequestWorkspacePrepareRPC|LocalPreBuild|SupportsMicrosandboxImagePrep|CreateDriverSandbox`（匹配集同时包含 FR-005 既有 Microsandbox 用例，故总数 120 高于「新增测试文件内的用例数」）。

---

## 5. 回归与基线对照

### 5.1 分支 5 包失败全集（10 项，去重，`07-branch-failures.txt`）

**无一项属于 FR-007 新增测试**（FR-007 匹配集 120 PASS / 0 FAIL，见 #11/#12）。

| 包 | 分支失败 | 干净基线失败 | 新增失败 | 根因（日志实证） |
| --- | --- | --- | --- | --- |
| domain | 0 | — | **0** | — |
| runtime | 6 | 6（同名） | **0** | `git update-index` exit 128 `index.lock 文件已存在`（git 2.56.1 行为差异）×5；bwrap 规范路径差异 ×1 |
| runner | 1 | 1（同名） | **0** | `Chromium 不可用` |
| engine | 1 | 1（同名） | **0** | 同 git index.lock |
| httpapi | 2 | 2（同名） | **0** | `Chromium 不可用` |
| **合计** | **10** | **10** | **0** | |

`diff 07-branch-failures.txt 09-baseline-failures.txt` 为空（`FAILSET_IDENTICAL`）。`panic: test timed out` 计数 0。基线对照方法见 §2；基线 worktree 首次因缺 `web/native-chat` 嵌入产物 `[setup failed]`，补建后复现真实失败，确保对照有效而非编译失败假阳性。

### 5.2 第三轮评审修复项逐条验证（本轮重点）

| 评审项 | 对应用例 | 本轮结果 | 额外实证 |
| --- | --- | --- | --- |
| F-1 镜像阶段全部成功后非镜像失败误报 `msb_import.failed`（Medium，AC-16） | `TestRequestWorkspacePrepareRPCNoImageFailureAfterImageStagesDoneAC16` | PASS | 代码核对：`engine/microsandbox_image.go:98` 新增 `incompleteStage()`，`:267` 仅在阶段未完成时发射；注释明确归因 AC-16 |
| F-1 边界保护（构建中/导入中无 Code 失败精确归因） | `TestRequestWorkspacePrepareRPCIncompleteImageStageGenericErrorAC16` | PASS | — |
| F-3 加入者继承已取消共享任务竞态（AC-13/17） | `TestMSBPrepareJoinerSkipsEntryCancelledBetweenLookupAndRegistration` | PASS，**`-count=50` 压测通过**（#13） | — |
| F-4 「本地构建镜像」开始事件重复（AC-15，上一轮 D-1） | `TestMSBFreshBuildEmitsSingleBuildStartProgressAC15` | PASS | **真实子进程层面确认**：#4 日志 `real stage steps: [本地构建镜像 导入 Microsandbox 镜像]`，不再出现上一轮的 `[本地构建镜像 本地构建镜像 导入 …]` |
| F-5 误导性注释 | — | 已修订 | `ensureMicrosandboxImageBeforeEnvironment` 注释现明确「prepare_image 直接核对目标缓存、不检查运行中沙箱」 |
| F-6 HTTP 回退 `prepare_image` 不桥接进度 | `TestHandleWorkspaceCheckpointPrepareImageFallbackBridgesProgress` | PASS（0.40s，真实 hermetic 子进程夹具） | — |
| F-2 真实 msb JSON 形状 / 正向导入 | — | **仍受阻**（§9 B-1/B-3） | 实现节点未改解析器（遵循 YAGNI），本节点同意不在无实机样本下猜测字段 |
| F-7 引擎/Runner 状态根不同致 flock 不互斥 | — | 记录移交 FR-016 | 最坏多构建一次、结果正确；本节点同意不扩大范围 |

前两轮已修复项（S2 list 失败不删归属未明目标、S3 inspect 失败归 import 阶段、S4 listener 回调屏障、F-2' `Prepare` RPC 零进度结构化 Code/stage 补发）的回归用例在本轮 #11/#12 中全部 PASS。

### 5.3 Docker 回归 14 项 SKIP 说明

均为**预置**的真实 Docker 冒烟（`TestDockerConversationUserIdentity` 等），由其自身 `AGENTFLOW_DOCKER_CONVERSATION_SMOKE=1` 等 opt-in 环境变量门控跳过，与 FR-007 变更无关、在基线同样 SKIP。Docker 预置镜像/legacy retag/缓存/进度 49 项回归全部 PASS（AC-21 前置保障）。

---

## 6. 真实环境实测（非 mock）

### 6.1 真实 Docker 构建 → 真实 msb 导入失败 → 真实清理（#4）

配方 `FROM scratch` + `COPY ctx/hello.txt /hello.txt`（零外部基础镜像拉取）：

1. 真实 `msb image list` 失败（§2.1）→ 按未命中进入构建。
2. 真实 `docker build --platform linux/amd64 -t agentflow-msb-tmp-<rand32>:latest <ctx>` **成功**（全程 734.7ms）。
3. 真实 `docker image inspect` 架构核对通过、真实 `docker save -o image.tar` 成功。
4. 真实 `msb load -i image.tar -t agentflow-msb-img-…:latest` 失败 → `导入 Microsandbox 镜像失败：error: io error: catalog ancestor / … (exit 1)`，`Stage=import`、`HasExitCode=true`、`ExitCode=1`，`(exit ` 仅 1 次、无 `(exit 0)`。
5. **独立清理核验**：测试前后 `docker image ls` 快照 **逐行 diff 为空**（`DOCKER_IMAGES_UNCHANGED`，6 tag → 6 tag）；`agentflow-msb-*` tag 为 0；`.locks/msb-images/` 无 `build-*`/`.json`。其他本地镜像未被触碰。
6. **真实阶段序列**：`[本地构建镜像 导入 Microsandbox 镜像]`，与图 2 一致、无重复（F-4 实机确认）。
7. 真实 `procwatch` 进程组终止：最后等待者取消后 `sleep 120` 子进程组收到 SIGKILL，临时目录清零（`TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel` PASS）。

### 6.2 第三轮修复在真实子进程层面的可见性

F-1/F-6 的验证依赖 engine 层 hermetic Python 假 `docker`/`msb` 经真实 `Manager`/`procwatch` 子进程执行（非 fake runner），属于「真实子进程 + 假 CLI」层，本报告归入模拟证据但注明其进程真实性。

### 6.3 生产代码静态审计（`13-static-audit.txt`）

- 删除类 argv 仅两处：`msb image remove <targetRef>`（converter:376，且仅在初始 list 成功并确认目标原本不存在时调用）与 `docker image rm <tmpRef>`（converter:528）；**无 `-f`、无 `prune`/`rmi`**。
- `msb image list` 参数中**无 `--local`/`--remote`**。
- 子进程 env 白名单严格为 `PATH, HOME, DOCKER_HOST, DOCKER_CONTEXT, DOCKER_CONFIG, TMPDIR`（+ 仅构建时 `BUILDKIT_PROGRESS=plain`）。
- `createDriverSandbox` 对 `microsandbox` 仍走 `default: unsupported … driver` fail-closed，未映射到 Docker/Native。
- `RunnerVersionMicrosandbox = "0.14.0"` 未变；`RunnerVersionMicrosandboxImagePrep = "0.15.0"` 仅用于镜像准备门控；daemon `runnerVersion` 为 0.15.0。
- diff 中无 `migrations/`、`internal/repo` 变更；`AGENTFLOW_ISOLATED_IMAGE` 仅出现在测试代码（既有变量，非新增配置）。

---

## 7. AC-01～AC-22 逐项验证结果

状态说明：**模拟通过** = fake runner / 单测 / hermetic 假 CLI 经真实子进程实测通过；**实测通过** = 真实 Docker/msb 二进制；**受阻** = 环境或上游依赖缺失，未验证、不以模拟冒充。

| AC | 本节点证据（均 PASS） | 状态 |
| --- | --- | --- |
| AC-01 触发时机 | `TestAcquireTaskSandboxMicrosandboxHookPoints`、`TestMicrosandboxLocalPrepareBridgeAndSkipOnCachedEnvironment`、`TestConversationRemotePrepareSingleRPCProgressAC15AndAC01`、`TestMSBBridgeIgnoresDockerProgressAC21`；保存/偏好/选型/预检路径零改动（#14 32 PASS） | 模拟通过；**「FR-006 准入+名额后触发」端到端受阻**（dev 基线 `cloud_pool.go` 等仍为「交 FR-006」注释，上游核对属实） |
| AC-02 冻结配方 | `TestMSBPreparerFrozenRecipeNoWorkspacePollution`、`TestMicrosandboxRetryFrozenVsNewRunRecipeAC20`；真实 `COPY ctx/hello.txt` 构建成功 | 模拟通过 + 实机构建通过；VM 内文件核对待 FR-008/012 |
| AC-03 三平台 | `TestMicrosandboxTargetPlatform`；本机 `linux/amd64` 真实构建通过 | **amd64 实测通过；arm64 Linux / Apple Silicon 实机受阻** |
| AC-04 不套用 Docker 规则 | `TestMSBPreparerDoesNotUseDockerPresetOrCacheRules` | 模拟通过 |
| AC-05 导入+即时清理+独立解析 | `TestMicrosandboxConverterSuccessCleansAndIndependentlyResolves`、`TestMSBPreparerSuccessWritesNoSidecarIndexAndNoHoneypotLeak`、`TestMSBPreparerNeverFailsOrWritesSidecarIndex`；实机失败路径清理实测通过（§6.1 第 5 点） | 模拟通过 + 实机清理通过；**实机正向导入闭环受阻** |
| AC-06 架构校验 | `TestMicrosandboxConverterArchMismatchSkipsLoadAndCleansTag`、`TestMSBConverterInspectFailureReportsImportStageAndReason` | 模拟通过；ARM64 实机交叉受阻 |
| AC-07 导入失败重建 | `TestMSBPreparerFailureStagesAC07AndAC16`、`TestMSBPreparerIndependentResolveFailureRebuildsNextTime`；实机失败后零残留可续传 | 模拟通过 + 实机失败清理通过 |
| AC-08 对话↔LOOP 复用 | `TestMSBPreparerReuseAcrossCallersAndInvalidation`、`TestMicrosandboxLocalPrepareBridgeAndSkipOnCachedEnvironment` | 模拟通过；实机端到端受阻 |
| AC-09 元数据无关复用 | `TestMicrosandboxTargetSpecRecipeHash`、`TestMSBPreparerRecipeChangesAndSpecMapping` | 模拟通过 |
| AC-10 配方变更不命中 | `TestMicrosandboxTargetSpecRecipeHash` 5 类变异、`TestMSBPreparerRecipeChangesAndSpecMapping` | 模拟通过 |
| AC-11 跨机/跨架构 | `TestMSBPreparerCrossMachineAndPlatformIsolation` | 模拟通过；实机跨机受阻（单机） |
| AC-12 失效记录排除 | `TestMSBPreparerReuseAcrossCallersAndInvalidation`、`TestMSBConverterListFailureDoesNotDeleteUnconfirmedTarget` | 模拟通过 |
| AC-13 并发单飞 | `TestMSBPreparerConcurrentFirstPrepareSingleflight`（16 并发）、`TestMSBPreparerCrossInstanceFlockDeduplication`，**50 轮压测零失败** | 模拟通过（`-race` 受阻） |
| AC-14 共享失败扇出 | `TestMSBPreparerSharedFailureFansOutAndAllowsNewRetry`，50 轮 | 模拟通过 |
| AC-15 真实阶段展示 | `TestMSBFreshBuildEmitsSingleBuildStartProgressAC15`、`TestMSBPreparerCacheHitReportsOnlyReuseProgressAC15`、`TestEnsureRemoteMicrosandboxImageStagesAndReuseAC15`、`TestMSBBridgeForwardsToExistingObserver`、chatbot `activity.test.mjs`；真实阶段序列 `[本地构建镜像, 导入 Microsandbox 镜像]` 无重复 | 模拟通过 + **实测通过**（F-4 已修复） |
| AC-16 三类失败三端一致 | `TestMSBPreparerFailureStagesAC07AndAC16`（exit 7/42/3）、`TestPrepareImageFailureStagesAndTransportWhitelistAC16`、`TestLocalPreBuildFailureEmitsBuildFailedEventAC16`、`TestPrepareWorkspaceImageFailureCarriesStageCodeAndCancelCode`、`TestRequestWorkspacePrepareRPCImageFailureWithoutProgressEmitsStageEvent`、**`TestRequestWorkspacePrepareRPCNoImageFailureAfterImageStagesDoneAC16`**、**`TestRequestWorkspacePrepareRPCIncompleteImageStageGenericErrorAC16`**；真实 load 失败 `(exit 1)` 恰 1 次 | 模拟通过 + 实机 load 失败文本通过；**F-1 修复确认**；VM「未启动」待 FR-008 |
| AC-17 单独取消 | `TestMSBPreparerIndividualCancellationKeepsSharedRunning`、`TestMSBListenerNoConcurrentOrPostReturnCallbacks`、**`TestMSBPrepareJoinerSkipsEntryCancelledBetweenLookupAndRegistration`**，50 轮 | 模拟通过；**F-3 修复确认** |
| AC-18 构建中最后取消 | `TestMSBPreparerLastWaiterCancelDuringBuild`（ctx 与 taskControl 两入口）；**真实进程组 SIGKILL 实测通过** | 模拟通过 + 实测通过（对话「停止」/API 全链路待 FR-008） |
| AC-19 导入中最后取消 | `TestMSBPreparerLastWaiterCancelDuringImportAndPostSuccess`，50 轮 | 模拟通过 |
| AC-20 冻结重试 vs 新运行 | `TestMicrosandboxRetryFrozenVsNewRunRecipeAC20` | 模拟通过 |
| AC-21 Docker/Native 回归 | `TestDockerBranchAcquireReturnsOriginalPresetReferenceAC21`、`TestMSBBridgeIgnoresDockerProgressAC21`、`TestWithAssistantDockerBuildProgressHonorsToolField`；#14 32 PASS、#15 17 PASS、#16 49 PASS/0 FAIL；`createDriverSandbox` fail-closed（§6.3） | 模拟 + 真实 Docker 回归通过 |
| AC-22 清理隔离 | `TestMSBPreparerCleanupScopeIsolationAC22`（四场景多标签/脏工作区）；argv 审计无 `-f`/prune（§6.3）；实机前后镜像集合 diff 为空 | 模拟通过 + 实测通过 |

### NFR

| NFR | 证据 | 状态 |
| --- | --- | --- |
| NFR-001 | 命中仅 list(+inspect)，build/load 计数严格 1；`PrepareMicrosandboxImage` 不占 `m.slots` | 通过 |
| NFR-002 | env 白名单（§6.3）；`msb image list` 无 `--local/--remote`；`TestMSBPreparerHoneypotAndEnvSecurity`、`TestRedactMicrosandboxOutputAndEnv` PASS | 通过 |
| NFR-003 | 仅 verify+cleanup+re-verify 全通过才发布；`TestMSBPreparerCleanupFailureNotIndexedNotReportedSuccess` PASS；无旁路索引 | 通过 |
| NFR-004 | 公共构建内核复用；架构/导入仅在 Microsandbox 分支；无新配置/页面/迁移；FR-005/006 面 49 项回归通过 | 通过 |

---

## 8. 缺陷与观察

**本轮未发现任何新的缺陷。** 上一轮 D-1（= 评审 F-4）已确认修复。第三轮评审 F-1（Medium）与 F-3/F-6（Low）经本节点逐条验证修复有效。

| ID | 类别 | 描述 | 处置 |
| --- | --- | --- | --- |
| O-1 | 观察（= 评审 F-2） | `parseMSBImageListRefs`/`parseMSBInspectOSArch` 为多形态启发式解析；若真实 msb JSON 为其他形状，`verify` 将恒失败（功能不可用但不会静默命中旧缓存）。本节点同意实现节点「不在无实机样本下猜测字段」的处理 | 需在正常 msb 部署机器补采真实 JSON 固化 fixture（§9 B-3） |
| O-2 | 观察（= 评审 F-7） | 引擎本地路径与 Runner `DefaultWorkspaceRoot` 不同，跨进程 flock 不互斥，最坏多构建一次 | 已记录移交 FR-016 |
| O-3 | 观察 | `isMSBArchMismatchText` 以「同时含两种架构字串 + arch/platform」判定 load 文本为架构不匹配，误判后果仅为错误归到 `arch` 而非 `import`，清理路径相同 | 实机采集到真实 `msb load` 架构报错样本后校准 |

---

## 9. 未验证范围（受阻项，需谁处理）

| # | 未验证项 | 原因 | 需要谁 |
| --- | --- | --- | --- |
| B-1 | AC-05 实机正向闭环：真实 `msb load` 成功 → 即时清理 → 运行时独立解析 → 登记复用；AC-08 实机对话↔LOOP 交叉复用 | 宿主 `/` 属主触发 msb 存储根保护（§2.1），会话级无法绕过 | 平台/基础设施：提供非受限挂载的 Linux 执行机，重跑 `RUN_REAL_DOCKER_CHECK=1 go test ./internal/runtime -run TestRealDockerBuildAndMSBLoadCleanupProbe -v` |
| B-2 | AC-03 三平台（Linux ARM64、Apple Silicon macOS）、AC-06 ARM64 实机交叉、AC-11 跨机 | 仅有单台 amd64 Linux | 提供另两类实机与第二台机器 |
| B-3 | `msb image list/inspect` 真实 JSON 字段 fixture 校准（F-2） | `list` 无法输出 JSON | 在正常 msb 部署机器补采并固化解析器单测 |
| B-4 | AC-01「FR-006 准入通过并获得名额之后触发」端到端时序 | FR-006 未合入 dev | FR-006 合入后联合验证挂接点位于名额授予之后、`AcquireRunIn`/`OpenRemoteSandbox` 之前 |
| B-5 | 用交付引用创建虚拟机、VM 内工具执行与 `COPY` 文件内容核对；失败/架构不兼容时零 VM 启动的实机断言；对话「停止」/`/api/runs/:id/cancel` 全链路取消 | FR-008/FR-012 未合入，`createDriverSandbox` 对 `microsandbox` fail-closed | FR-008/012 联验。**镜像准备成功不能替代 VM 启动验证。** 提醒 FR-008 必须使用 `msb run --pull never`（默认 `if-missing` 会外拉，上游已实测） |
| B-6 | `go test -race` | 无 C 编译器 | CI 或具备 gcc 的机器执行 `go test -race ./internal/runtime/... ./internal/runner/...`；本节点 20×/50× 压测**不等价于**竞态检测 |
| B-7 | `make test` / `make coverage-go` 原命令；全仓覆盖率门禁 | 无 `make`；且脚本内 `go test` 会因基线预置失败提前退出 | 已按等价底层命令执行测试；覆盖率门禁建议 CI 补跑（上游 85.395% 系 `61765a8` 实测，最终提交未重测） |
| B-8 | 14 项预置真实 Docker 冒烟 | opt-in 环境变量未设置（预置，与 FR-007 无关） | 不属于本需求范围 |

---

## 10. 清理结果

- 基线 worktree `.agentflow/baseline-9ff24981`：已删除临时 `chatbot/node_modules` 软链，`git worktree remove --force` + `prune`，`git worktree list` 仅余主检出。
- 残留进程（`sleep 120`/`msb load`/`*.test`）：0；`agentflow-msb-*` Docker 镜像：0；msb VM/容器：0。
- 宿主 Docker 镜像集合测试前后完全一致（`00-docker-images-before.txt` vs `00-docker-images-final.txt` diff 为空）。
- 仓库 `git status`：干净，HEAD 仍为 `914f070c`，分支 `feature/requirement-11-20261231-1538`，本节点未提交任何代码、未推送、未操作 PR #13。
- 独立 `GOCACHE` 目录保留于工作区 `.agentflow/`（runner 沙箱内，不污染宿主）；证据目录 `.agentflow/evidence/r4-914f070c/`（30 文件 + `SHA256SUMS`）保留。

---

## 11. 最终结论

**部分验证通过（PASS-WITH-BLOCKERS）。无阻塞缺陷，无需上游返工。**

- **已验证**：FR-007 匹配用例 120 PASS / 0 FAIL（runtime 39 + domain 16 + runner 15 + engine 26 + httpapi 24），核心并发 20×/50× 压测零失败，chatbot 715/715，FR-005/006/Docker 相邻面 98 项回归零失败；**真实 Docker 构建、真实 `msb load` 失败处理、真实即时清理、真实进程组终止均已实测**；真实阶段序列 `[本地构建镜像, 导入 Microsandbox 镜像]` 无重复。5 包全量 **零新增回归**（10 项失败 10/10 在干净 `9ff24981` 基线复现，根因均为 git 2.56.1 / Chromium / bwrap 环境差异）。
- **第三轮评审修复核对**：F-1（Medium）、F-3、F-4、F-6 对应的 5 个新增用例全部 PASS，F-4 另在真实子进程层面确认，F-5 注释已修订；F-2/F-7 按评审建议保留为受阻/移交项，未扩大范围。
- **未验证**：真实 msb 正向导入闭环与三平台实机（环境阻塞）、FR-006/008/012 联验（上游依赖未合入）、`-race`（无 C 编译器）。全部如实分列于 §9，**未以模拟结果冒充实测**。
- **对上游产物的核对意见**：implementation.md 的 AC 证据表、实机记录、受阻项与依赖缺口清单经本节点独立复现**全部属实**，未发现夸大或冒充；review.md 所列问题在 `914f070c` 上的处置与实现记录一致。
