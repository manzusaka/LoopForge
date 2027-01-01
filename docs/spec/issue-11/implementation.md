# Implementation Record

## implement

- review fixed point: `9ff24981dee8b2102c702ec2894b968005d99218`（实现完成前 `HEAD` 未动，首次提交前的基线提交）
- implementation commit（审查前）: `90bd58f1b7c8f8d849a61fb25718114cf41b9cf6`
- 第二轮门禁返工提交: `7659ac70e41461366d7ad151e8d38558381df6c4`（清除 5 项门禁 smell）
- commit（第二轮复审 TDD 修复）: `ee6e0e52f2075bd65e17fcb8d795acf3113915f1`
- 第三轮独立评审 REWORK 修复 commit（当前最终 HEAD）: `914f070c45fd9cedd42374720348c1b69c00a7f2`（round-3 review fixed point 为其父提交 `ee6e0e52f2075bd65e17fcb8d795acf3113915f1`，复审 diff 为 `git diff ee6e0e52...914f070c`）
- code-review: **三轮审查与门禁返工 findings 中属本节点可解决项均已修复并回归通过**。第一轮双轴审查修复 5 项行为/时序问题；第二轮门禁 5 项清理/死代码 smell 全部消除，第二轮双轴复审 2 项发现已修复并说明边界；外部独立评审（`docs/spec/review.md`，OCR delegation，范围 `9ff24981..ee6e0e52`）判定 REWORK 提出 1 项 Medium（F-1 镜像完成后非镜像失败被误记为 `msb_import` 失败）与 4 项可代码修复的 Low 项（F-3 加入者取消继承竞态、F-4 构建开始事件重复、F-5 注释误导、F-6 回退路径缺进度桥接），本轮已全部按 TDD 修复；F-2（真实 msb 存储根权限导致正向导入 JSON 形状未实测）与 F-7（跨进程状态根差异，归 FR-016）如实保留为受阻/移交记录。修复提交后并行 Standards / Spec 双轴子代理复审均为 **pass**（Standards 0 findings；Spec 0 阻断缺陷，逐项确认 F-1/F-3/F-4/F-5/F-6 满足），详见「第三轮独立评审返工与双轴复审」。
- 平台工作项：`issue-1798718024434553677`；工作分支：`feature/requirement-11-20261231-1538`（远端已推送并核对 `git ls-remote` 远端分支 SHA == 本地 HEAD `914f070c45fd9cedd42374720348c1b69c00a7f2`）；PR：**[#13](https://github.com/manzusaka/LoopForge/pull/13)**（`https://github.com/manzusaka/LoopForge/pull/13`，`base: dev`、`head: feature/requirement-11-20261231-1538`；分支推送自动更新该 PR 代码，本节点未执行合并）
- 流程图要求核查：人工补充上下文「把流程图加到需求中」已满足——`docs/spec/requirement.md` 第 52～125 行原文包含已确认图 1～图 3，设计文档同时保留原图与 Mermaid 图，PR 汇总亦附图 1～3 原文流程图。

### 基线同步、依赖缺口与范围边界（任务 1.1）

- `git fetch origin dev` 核查 `origin/dev = 9ff24981dee8b2102c702ec2894b968005d99218`，与本工作分支起点一致（远端工作分支在本节点执行期间尚不存在，本地干净起点即最新 `dev`）。`git ls-remote origin refs/heads/dev` 复核远端 `dev` 未变。
- **FR-006 未合入**：`internal/engine/cloud_pool.go`、`runner_auto_assign.go`、`sop_sandbox.go` 仍为「Microsandbox 兼容匹配与就绪准入交 FR-006」注释。FR-007 未代实现准入/容量队列，仅挂接在现有环境新建边界之前（Runner `acquireTaskSandbox` 新建分支、`prepare_image` 控制面环境边界前、Engine 本机 `runEnvs` 未命中 `AcquireRunIn` 前、Engine 远端节点环境获取前）。AC-01 中「FR-006 统一准入通过并取得名额之后触发」的端到端时序**单列受阻，待 FR-006 联验**。
- **FR-008 未合入**：`internal/runtime/sandbox_manager.go` `createDriverSandbox` 对 `microsandbox` 仍返回 `unsupported ... driver "microsandbox"`；`TestCreateDriverSandboxMicrosandboxNotImplemented` 未改动且通过。FR-007 绝不把 Microsandbox 映射到 Docker/Native/本地进程。用交付引用创建虚拟机、VM 内工具执行与 `COPY` 文件核对**待 FR-008、FR-012 联合验证**。
- 保护红线全部保持：无 `migrations/` 变更、无 `internal/repo` 变更、无新增 `AGENTFLOW_*` 配置环境变量、无公网用户页面路由或专门进度组件、无模拟百分比或阶段编号；Docker 预置镜像/内置改写/`legacyImage` retag/`agentflow-cache-*` 行为与 Native 行为不变；`domain.RunnerVersionMicrosandbox` 保持 `"0.14.0"`，另增 `RunnerVersionMicrosandboxImagePrep = "0.15.0"` 与 `Runner.SupportsMicrosandboxImagePrep()` 专用于运行期镜像准备门控（Runner daemon `runnerVersion` 同步提为 `0.15.0`）。
- 环境限制（如实记录，不冒充实测）：
  - `make` 未安装（`make: 未找到命令`），故按 `Makefile` 中对应底层命令直接执行（`go test ...`、`npm --prefix chatbot ...`、`bash scripts/coverage-go.sh`），下表给出实际执行命令。
  - 宿主无 `gcc`/`clang`，`CGO_ENABLED=1 go test -race` 报 `cgo: C compiler "gcc" not found`，`-race` **无法执行（环境受阻）**；改用非 race 高并发与 20 轮压测、真实 `procwatch` 进程组杀测试补足验证。
  - 容器 mount namespace 内 `msb 0.8.6` 对存储根祖先做安全校验失败，`msb image list` / `msb load` 均返回 `error: io error: catalog ancestor / permits path substitution; use a storage root protected from other accounts`（`/` 挂载属主问题），真实 `msb` 导入与三平台实测在本环境受阻。

### 测试边界复述

以 `requirement.md` 的 AC-01～AC-22 场景与 NFR-001～004 为主锚点，测试放在以下稳定边界：

1. `internal/runtime`：纯函数 `MicrosandboxTargetPlatform` / `MicrosandboxTargetSpec` / `MicrosandboxImageError.Error()` / 脱敏；Microsandbox 分支包内转换器 `microsandboxImageConverter.convert`（Docker 分支不经过转换适配器，沿用既有 `Manager.imageCache.acquire` / `ensureDockerImage` 直接返回原引用）；`MicrosandboxImagePreparer.Prepare` 与 `Manager.PrepareMicrosandboxImage`（通过注入 fake `imageCommandRunner`、可阻塞 fake 与真实 PATH 脚本三类替身观察行为、调用次数、argv/env、清理与取消，不依赖内部 map 状态断言外部语义）。
2. `internal/runner`：`readRunnerWorkspace` 的 `prepare_image` 分支响应/payload/取消语义、`acquireTaskSandbox` 在复用/新建/各驱动下的触发时机与顺序、`sandboxAcquireErrorResult`/`execResult.omitExitCode` 的状态与退出码契约。
3. `internal/engine` 与 `internal/httpapi`：`ensureMicrosandboxImageBeforeEnvironment`、`requestWorkspacePrepareRPC`、本地环境获取前 `prepareLocalMicrosandboxImage`、`HandleWorkspaceCheckpoint` 白名单与持久化冻结配方来源、`withAssistantDockerBuildProgress`、`workspacePreparationProblems`（300 runes 显示上限）与 chatbot `activityFace`/`activityTarget`。

### 迭代过程（各轮 RED → GREEN）

- **增量 1｜任务 1.1–1.4 领域契约与版本门控**：
  - 测试：`internal/domain/microsandbox_image_prep_test.go`（`Tool` 字段 JSON 向后兼容、`prepare_image`/`WorkspaceErrorImagePrepare`/`CancelWithCaller`、`SupportsMicrosandboxImagePrep` 覆盖 `0.14.0` false / `0.15.0` true / `v0.15.0` true / 非支持 OS/Arch false、`RunnerVersionMicrosandbox` 不变）。
  - RED：`go test ./internal/domain -run 'MicrosandboxImageProgress|SupportsMicrosandboxImagePrep'` → 编译失败 `unknown field Tool`、`undefined: RunnerWorkspaceOperationPrepareImage`、`SupportsMicrosandboxImagePrep undefined`。
  - GREEN：实现 domain 字段/常量/方法与 Runner 版本提升（同步更新 `microsandbox_test.go:468` 断言为 `runnerVersion == RunnerVersionMicrosandboxImagePrep`），`go test ./internal/domain ./internal/runtime ./internal/runner -run 'Microsandbox|CreateDriverSandbox|RunnerVersion'` 通过。
- **增量 2｜任务 2.1–2.2 公共上下文写入纯抽取**：
  - `sandbox_docker.go` 抽取 `writeDockerfileContextFile`（`ValidateRelativeFilePath` + `filepath.Rel` 未越界 + `os.MkdirAll` + `writeManagedFile` 安全句柄），`prepareDockerfileBuildContext` 保留原签名、跳过根 `Dockerfile` 与错误顺序不变；`ensureDockerImage` 原签名与流程不动。
  - 验证（纯重构跑现有测试）：`go test ./internal/runtime -run 'Docker|Image|Sandbox' -count=1` → `ok ... 9.730s`。
- **增量 3｜任务 2.3–2.4 纯函数、结构化错误与脱敏**：
  - 新增 `sandbox_microsandbox_image.go` 上半部（`MicrosandboxTargetPlatform`、`TargetImageSpec`/`MicrosandboxTargetSpec`（`"msb-image-v1"` 域分隔 + `len:value` 帧编码 + SHA-256 前 32 hex，目标引用 `agentflow-msb-img-<key32>:latest`，临时引用 `agentflow-msb-tmp-<rand32>:latest`，`MicrosandboxRecipeFromSpec` 优先 `spec.Dockerfile` 回退 `Profile.Dockerfile`））和 `sandbox_image_converter.go`（`MicrosandboxImageError` 5 类模板与 `Unwrap`、`redactMicrosandboxOutput`（URL userinfo/Bearer/ghp_/github_pat_/sk-/键值脱敏，≤5 行、≤300 字符/行、≤1200 总长，后续将长度收敛统一放进 `reasonText()` 保证任何构造方式下总长 <300 runes）、`redactMSBRecipeTokens` 遮蔽配方蜜罐 token、env 白名单）。
  - RED：纯函数测试首跑未定义符号编译失败 → GREEN：`go test ./internal/runtime -run 'TestMicrosandboxTargetPlatform|TestMicrosandboxTargetSpecRecipeHash|TestMicrosandboxImageErrorFormat|TestRedactMicrosandboxOutputAndEnv'` 通过。
- **增量 4｜任务 3.1–3.3 `ImageConverter` 与 Microsandbox 转换器**：
  - 实现 `imageCommandRunner`（真实实现 `Run` 走 `procwatch.Run` 具 killGroup + WaitDelay，`Output` 独立捕获 stdout/stderr 且上限 4 MiB）、`msbLocalVerifier`（list 解析顶层数组或 `images`/`reference`/`ref`/`name`/`tags`/`tag` 形式，接受无 `:latest` 等价引用，list 确认本地存在后才 `inspect`，宽松解析 `architecture`/`Architecture`/`arch`/`os`/`Os` 并归一 `x86_64`/`aarch64`，缺 arch 字段记脱敏日志不臆造失败）、`DockerTargetConverter`（包装 `dockerImageCache.acquire`）与 `MicrosandboxImageConverter.Convert`（导入阶段进度 → 5s 内 `docker image inspect` 核 arch → `docker save -o` → `msb load -i -t`（含 msb 架构不匹配文本归一 `Stage=arch`）→ 本地 list+inspect 初验 → 新 2 分钟 cleanup ctx 立即 `docker image rm <tmpRef>`（无 `-f`，`No such image` 视为成功）并删临时目录 → 独立 list+inspect 复核）。
  - 同时实现公共 `buildDockerImageWithContext`（返回 redacted tail 供错误原因，支持 `--platform`、固定步骤文案、`dockerBuildStep` 白名单回调，且覆盖 ctx 上 `procwatch` observer 为 nil，杜绝 procwatch 原始多行 tail 进入 run events）。
  - RED：fake runner 转换器测试先未定义符号 → GREEN：`TestMicrosandboxConverter*`、`TestMicrosandboxVerifier*`、`TestDockerTargetConverterReturnsOriginalDockerReference`（PATH 脚本验证 Docker 分支零 build/save/msb 调用）通过。
- **增量 5｜任务 4.1–4.5 缓存、单飞、取消与 Manager 挂载**：
  - `MicrosandboxImagePreparer`：状态根 `<root>/.locks/msb-images/`（0700），实时 msb list/inspect 为唯一命中依据；`<key32>.json`（0600，`managedBy: "loopforge-msb-image"`）仅在全部验证与清理通过后经 `.tmp-` + `os.Rename` 原子写入，供 FR-016/审计，永不作为命中依据。进程内 `inflight` 按 `targetKey` 合并、独立 `context.Background()` 派生 `sharedCtx`、按 listener 分配唯一前缀 ID 广播（带 `lastStep` 供后加入者补齐当前阶段）；跨进程 `flock(LOCK_EX)` 锁内二次缓存检查且 flock 在清理完成后释放。等待者 select `ctx.Done()`、`TaskControl`（仅 `RunnerTaskDesiredCancel`）与 `done`：单独取消立即返回 `context.Canceled`，最后等待者离开取消 `sharedCtx` 触发 `procwatch` 杀进程组，worker 用独立 cleanup ctx 幂等清理 `tmpRef`、`build-<rand>`（`filepath.Rel` 直接子目录 + `^build-[0-9a-f]{32}$` 正则校验后才 `os.RemoveAll`）与归属确认的半成品。Manager 挂接 `PrepareMicrosandboxImage` 且不占用 `m.slots`。
  - RED：准备器测试未定义符号 → GREEN（其间发现并修正测试替身/同步点问题，见下）→ 加强压测发现并修正测试对“晚加入者/跨 flock 命中者收到复用而非构建步骤”的过度假设，最终 `-count=20` 压测全部 Microsandbox runtime 测试 exit 0。
  - 其中 `TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel` 使用真实 `procwatch` + PATH shell 脚本（起 `sleep 120` 子进程），验证最后请求取消时进程组被子进程 `SIGKILL`（`/proc/<pid>/stat` 状态为 `Z` 或已回收）且临时目录清零。
- **增量 6｜任务 5.1–5.4 Runner 侧接入与取消/退出码**：
  - 新增 `internal/runner/microsandbox_image.go`：`readRunnerWorkspace` 在最前置阶段（`runnerWorkspaceRoot` 与 `os.Stat` 与 `requestGate` 之前）处理 `prepare_image`，不 checkout、不跑脚本、不要求工作区目录存在；非取消失败 `Code: WorkspaceErrorImagePrepare` + 统一 `Error()`，取消 `Code: WorkspaceErrorCheckoutCanceled`；`acquireTaskSandbox` 仅在非共享新建或 `entry.sandbox == nil` 且驱动为 microsandbox 时，于 `OpenRemoteSandbox` 前调用 preparer 并传 `d.taskControl(task.ID)`；`execResult` 增加 `omitExitCode`（默认 false 保持既有所有行为），`sandboxAcquireErrorResult` 映射取消为 `RunnerTaskCanceled`（`ExitCode` nil），镜像错误保留 `Error()` 原文并省略 `ExitCode`。
  - RED：`internal/runner/microsandbox_image_test.go` 未定义 `prepareMicrosandboxImageFn`/`openRemoteSandboxForTask` 编译失败 → GREEN：定向测试与 `internal/runner/...` 全包测试（除基线已失败 Chromium 测试外）通过。
- **增量 7｜任务 6.1–6.6 Engine / HTTP / chatbot 接入**：
  - `workspace_checkpoint_transport.go` 白名单与 `interactive` 放行 `prepare_image`，operation label 补充；本地分支处理 `prepare_image`；`preparedWorkspaceRequest` 天然使 `RefreshCleanRepositories == false` 且由持久化冻结 run 构造 `request.Sandbox`（非客户端 JSON）。
  - 本机 `acquireRunEnvironment`（`runEnvs` 未命中、本地执行、`profile.Driver == microsandbox`）与 `acquireConversationEnvironment` 在 `AcquireRunIn` 前调用 `prepareLocalMicrosandboxImage`；远端 LOOP 在 `node_execute.go` 环境获取前调用 `ensureMicrosandboxImageBeforeEnvironment`（检查 Runner `SupportsMicrosandboxImagePrep`，失败不 `failNode` 为普通失败当 ctx 已取消）；进度桥接为 `workspace.msb_build.started/completed/failed`、`workspace.msb_import.started/completed/failed`、`workspace.msb_image.reused` run events 与 `e.observe`（`sandbox.image.building/importing/ready`）。
  - `workspace_checkpoint_transport.go` HTTP 入口、HTTP `assistant_workspace_build.go`（`update.Tool` 非空用之，否则默认 `workspace_docker_build`）、`assistant_process.go`（发送 `ConversationCLI` RPC 前挂 `withAssistantDockerBuildProgress`）、`assistant_run_view.go`（追加 `msb_build`/`msb_import` stage）与 `chatbot/src/activity.js`（`workspace_image_prepare` → `face("workflow", "正在准备沙箱镜像", "已准备沙箱镜像", ...)`）完成接入。
  - 测试：engine hermetic Python 状态机 CLI（PATH 假 `docker`/`msb` 经真实 `Manager`/`procwatch` 子进程执行）验证本机准备 → 缓存复用零增量 build/load → 复用 `runEnvs` 零调用 → 导入失败不创建容器且即时清理与 run event 文本一致；AC-20 冻结配方与新 run 新配方分离；HTTP 白名单与冻结 `Sandbox` 覆盖客户端输入；`withAssistantDockerBuildProgress` 与 `workspacePreparationProblems`；chatbot vitest。
  - 过程中发现并修正两个真实测试/实现问题：其一，`TestWorkspacePreparationProblemsMSBStages` 字面量构造超长 `Reason` 暴露 `MicrosandboxImageError.Error()` 未自限长度导致 300 runes 截掉 `(exit N)` → 将脱敏与 220 runes 上界收敛进 `reasonText()`，先观察 RED 后 GREEN；其二，早先一条后台测试命令 `go test ... | grep ...` 的退出码取自 `grep`（无 `pipefail`）误显 exit 0，后续所有验证一律直接写日志文件并记录真实退出码复核。
- **增量 8｜双轴代码审查修复（只跑一轮 review，修复按 TDD）**：
  - 针对 Spec 轴 S1～S5 先写回归测试观察 RED：
    - RED 日志实证：`TestMSBConverterListFailureDoesNotDeleteUnconfirmedTarget` 报 `must not remove target of unknown prior ownership after list failure: [agentflow-msb-img-777...]`；`TestPrepareImageWorkspaceErrorPayloadCarriesStage` 报 error payload 为空；`TestMSBBridgeForwardsToExistingObserver` / `TestConversationRemotePrepareSingleRPCProgressAC15AndAC01` / `TestLocalPreBuildFailureEmitsBuildFailedEventAC16`（实际误发 `workspace.msb_import.failed`）/ `TestRemotePrepareImageErrorUsesPayloadStage` 均失败。
    - GREEN 修复（见下「双轴代码审查与对抗审核」逐项处置）后：
      - `go test ./internal/runtime -run 'TestMSB|TestMicrosandbox|TestDockerTargetConverter|TestRedactMicrosandbox' -count=5` → exit 0；
      - `go test ./internal/runner -run 'TestPrepareImage|TestAcquireTaskSandboxMicrosandbox|TestMicrosandboxSandboxError' -count=3` → exit 0；
      - `go test ./internal/engine -run 'TestMSB|TestEnsureRemoteMicrosandboxImage|TestPrepareImageFailureStages|TestMicrosandbox|TestConversationRemotePrepareSingleRPC' -count=3` → exit 0；
      - `go test ./internal/httpapi -run 'TestWithAssistantDockerBuildProgress|TestWorkspacePreparationProblemsMSB|TestMaterialize|TestAssistantWorkspace' -count=1` → exit 0。
    - 修复后再次执行 5 个修改 Go 包全量测试（`-p=3 -timeout=10m`，直接写文件记录 `EXIT_CODE`）：失败项仅为基线上逐项复现的 12 个环境限制测试，零新增失败（详见「测试情况」）。

---

- **增量 9｜门禁第二轮返工：5 项清理/死代码 smell 全部消除（提交 `7659ac7`）**：
  - 根因与 RED：门禁否决首轮「按设计契约保留 write-only `<key32>.json` 索引、导出 `ImageConverter`/`DockerTargetConverter` 适配器、`converterCleaned`/`cleanupDone` 跨层布尔指针、Daemon 双字段与测试全局变量替身」等取舍。先新增 `TestMSBPreparerNeverFailsOrWritesSidecarIndex`（预先把旧 `<key32>.json` 路径建为非空目录使 `os.Rename` 必失败），在旧代码上观察到 **RED**：已通过全部验证的目标报 `清理 Microsandbox 镜像临时产物失败：... file exists` 而失败。
  - 修复（GREEN）：
    1. **彻底删除 write-only JSON 索引**（`msbImageIndexRecord`/`writeMSBIndexRecord`/`msbManagedByMarker`/仅为索引取 `ImageID` 的 `docker image inspect` 全部删除）。受管标识改为 tag 前缀 `agentflow-msb-img-`（与 Docker 缓存 `agentflow-cache-` 前缀同一模型）+ 实时 `msb image list/inspect` 唯一真源；FR-016 按精确前缀识别受管目标，旁路写盘失败再也不可能让已验证目标失败，也不存在陈旧旁路账本。`TestMSBPreparerNeverFailsOrWritesSidecarIndex` 转 **GREEN**，新增断言成功与失败路径绝不写 `.json` 索引。
    2. **删除未使用的导出接口/适配器/DTO**：删除 `ImageConverter`、`DockerTargetConverter`、`NewDockerTargetConverter`、`BuiltDockerImage`、`TargetImageResult`；Microsandbox 转换器改为包内 `microsandboxImageConverter`（全部字段未导出且字段名小写），方法收敛为 `convert(ctx, tmpRef, workDir) error`（调用方只需要 error 和已知 `targetRef`）。Docker 分支生产路径本就直接走 `imageCache.acquire`（Q11/D2），无适配器包装；原 `TestDockerTargetConverterReturnsOriginalDockerReference` 改写为直接验证生产路径的 `TestDockerBranchAcquireReturnsOriginalPresetReferenceAC21`（断言同样返回预置原引用 `preloaded-isolated:keep` 且零 build/save/msb 调用）。
    3. **中间产物清理单一归属**：抽出唯一清理 helper `cleanupMSBIntermediates`（幂等 `docker image rm <tmpRef>` 无 `-f` + 严格 `build-<32hex>` 路径校验 `removeMSBBuildDir`，空 `workDir` 视为无需清理而非报错）。构建阶段 `buildMSBIntermediate` 在 `!builtOK` 时用独立 2m `cleanupCtx` 清理一次并向上返回错误，成功后移交清理所有权；转换器 `convert` 用函数内局部布尔 `cleanedIntermediates` 保证第 5 步即时清理（满足 AC-05 清理后独立解析顺序）与 defer 兜底互斥执行一次；删除 `converterCleaned`/`cleanupDone`/`intermediatesRun` 跨层指针/标志和 preparer worker 的第三次清理代码块。`cleanupFailedAfterVerify` 仅在第 4 步已验证目标有效而第 5 步 Docker 清理失败时置真，保证不删已验证的有效目标。
    4. **导出结构封装一致**：`buildRecipeOptions` 全部字段改小写（并在增量 10 进一步删掉恒为固定值的 `tool`/`step`/`fixedStep` 等旋钮）；`microsandboxImageConverter` 未导出；剩余导出结构（`ImagePrepareRequest`/`ImagePrepareResult`/`MicrosandboxImageError`）字段类型全为导出/内建类型。顺带清理转换器测试中无意义的 `listAfterRm` 死变量与重复常量别名 `msbImageProgressTool`（统一 `MSBProgressTool`）。
    5. **清理 preparer/daemon 死代码**：合并 preparer 两层薄转发 `buildAndConvertUnderLock`+`convertAndIndex` 为清晰的 `buildAndConvert`/`buildMSBIntermediate`；`Daemon` 删除平行的 `msbImagePrep` 字段与 `msbImagePreparer()` 包装，只保留一个 `prepareMicrosandboxImageFn` 字段由 `prepareMicrosandboxImage` 在 `msbImageMu` 下懒加载为单例 preparer 的绑定方法；删除可变包级全局替身 `openRemoteSandboxForTask` 恢复直接调用 `runtime.OpenRemoteSandbox`（测试改由真实可观察副作用断言顺序与未调用：工作区目录尚未创建 vs 已创建、预置共享 `entry.sandbox`）；删除单次包装 `applyCompleteExitCode`，原内联 `if` 加 `!result.omitExitCode` 回到 `daemon.go` 原位置；测试中对 `prepareRunnerWorkspace` 的覆盖改用真实 `acquireTaskSandbox` 入口与 PATH 假 `msb` 脚本验证懒加载真实缓存命中，不再依赖全局函数补丁。
  - GREEN 验证：`go vet` 5 包 exit 0；`go test ./internal/runner -run 'TestPrepareImage|TestAcquireTaskSandboxMicrosandboxHookPoints|TestMicrosandboxSandboxError|TestDaemonMSBImagePreparer' -count=3` exit 0；`go test ./internal/runtime -run 'TestMSB|TestMicrosandbox|TestDockerBranchAcquire|TestRedactMicrosandbox' -count=20` exit 0；真实 Docker 探针 `TestRealDockerBuildAndMSBLoadCleanupProbe` 与真实进程组杀死测试 exit 0，`docker image ls` 无 `agentflow-msb-*` 残留。

- **增量 10｜第二轮双轴复审修复（review 只跑一轮，修复按 TDD）**：
  - 复审范围：`git diff 9ff24981...7659ac7` 与增量 `git diff 61765a8...7659ac7`，两个独立子代理并行执行（详见下节「第二轮门禁返工与双轴复审」）。
  - **Spec 复审 F1（`docker image inspect` 失败误报为架构不兼容且丢退出码）**：
    - RED：`TestMSBConverterInspectFailureReportsImportStageAndReason`（exit 7 + `cannot connect to docker daemon socket`）在旧代码失败为 `got Microsandbox 镜像架构不兼容：实际 未知，目标 linux/amd64`。
    - GREEN：`microsandboxImageConverter.convert` 中 `archErr != nil` 改返回 `newMSBError(msbImageStageImport, ...)`（当前进度已处于「导入 Microsandbox 镜像」，错误文案与 `.failed` 阶段一致，保留脱敏原因与单次 `(exit 7)`）；真正的 `!sameMSBPlatform`、inspect arch mismatch 与 msb load arch 文本仍返回 `Stage=arch`。测试转 **GREEN**。
  - **Spec 复审 F2（可执行部分：`Prepare` RPC 镜像失败在未被观测到进度时丢 `.failed` run 事件且丢结构化 stage）**：
    - 根因：Runner `prepareRunnerWorkspace` 在 `acquireTaskSandbox` 失败时走通用 `runnerWorkspaceError`，返回 400 空 `Code`/`Payload`，丢掉 `MicrosandboxImageError.Stage` 与取消 Code；Engine `requestWorkspacePrepareRPC` 因 `!st.sawAnyStage()` 直接返回不补发失败事件。
    - RED：`TestPrepareWorkspaceImageFailureCarriesStageCodeAndCancelCode`（旧返回 `Code:"" Status:400`）与 `TestRequestWorkspacePrepareRPCImageFailureWithoutProgressEmitsStageEvent`（期望 1 次 `msb_build.failed` 实得 0）双双失败。
    - GREEN：Runner `prepareRunnerWorkspace` 对 `*runtime.MicrosandboxImageError` 返回 `Status:409, Code:WorkspaceErrorImagePrepare, Payload:{"stage": imgErr.Stage}`，取消返回 `Status:409, Code:WorkspaceErrorCheckoutCanceled`；Engine `requestWorkspacePrepareRPC` 在 `response.Code == WorkspaceErrorImagePrepare` 时即使零进度也按 `msbStageKeyFromPayload` 精确发一次 `.failed` 事件（`bridgeMSBImageProgress` 本身从不发 `.failed`，无重复），而普通 git/checkout 失败（无该 Code 且无进度）仍不发镜像失败事件。两个测试转 **GREEN**，附带「普通 git 失败不触发误报」断言通过。
    - 剩余 HTTP POST 转发限制（非本轮引入、不在本需求扩展传输协议）：Worker 分离部署经 `postWorkspaceRequest` POST `/internal/workspace-checkpoint` 时为单次 JSON 请求-响应（既有 Docker 构建进度走同一通道同样不跨此 HTTP POST 跳实时流式回传），`r.Context()` 不携带 observer，故该 HTTP 转发跳的实时 `.started`/对话步骤流不在 FR-007 内新造流式协议（遵守 NFR-004/Q6 复用现有交互）；失败 run 事件与结构化阶段、错误原因/退出码现在已能通过响应 Code/Payload 在该拓扑下完整保留。
  - **Standards 复审 nit-1（`buildRecipeOptions`/`buildDockerImageWithContext` 旋钮冗余与注释失实）**：纯重构收敛——删除恒为固定值的 `tool`/`step`/`fixedStep` 与仅单值传入的 `env`/`watch` 参数，固定 `MSBStepBuild`/`MSBProgressTool`/watch 字段在函数内一次构造，`onStep` 仅用于 base_pull/instruction 子阶段跟踪，注释改为如实描述 Microsandbox 冻结配方构建。生产行为与原 `fixedStep: true` 路径逐字节等价，跑现有测试直接 **GREEN**。
  - **Standards 复审 nit-2（`TargetImageSpec`/`MicrosandboxTargetPlatform`/`MicrosandboxTargetSpec` 导出、`TaskControl` 的 `json:"-"`）**：保留导出并说明理由——`runtime.MicrosandboxTargetSpec` 被 `internal/engine` 跨包测试直接用于核对冻结配方 ref 隔离（纯函数无副作用、字段全为导出 `string`）；`json:"-"` 防止含 `<-chan string` 的结构被误序列化，属 Go 标准防御写法，非死代码。仅聚焦最终验证见「测试情况」全量回归。

---

## 双轴代码审查与对抗审核

> 本节标题下 Standards/Spec 表格为**第一轮**审查记录（针对 `90bd58f`/`61765a8`），其中 Std-7、S6「按设计契约保留」的结论随后在第二轮门禁被推翻并已按门禁要求移除，最新最终结论见本节末尾「第二轮门禁返工与双轴复审」。

审查 fixed point：`9ff24981dee8b2102c702ec2894b968005d99218`；被审提交：初版 `90bd58f`（diff `git diff 9ff24981...90bd58f`）；修复提交：`61765a8`（review 只执行一轮，两轴并行子代理独立审查，互不污染）。另按节点要求对 `requirement.md` 做了对抗场景推演（蜜罐、多标签共享、list 故障、并发竞态、取消窗口、跨项目配置隔离），下表合并记录两个子代理对抗发现及本节点复核结论。

### Standards

- 子代理验证命令与结果（只读）：`go vet` 对 5 个修改包通过；聚焦 `go test -run`（`internal/runtime`、`runner`、`engine`、`httpapi` 的 Microsandbox/PrepareImage 测试）全部通过。
- **硬违规：0 项**（遵守 `AGENTS.md`：不动 `migrations/`、`internal/repo`、无 `Store`/`Server` 方法新增、handler 方法归属正确、无 `ensureXxx` 迁移自愈；无新 `AGENTFLOW_*` 配置变量、无公网页面路由、`createDriverSandbox` fail-closed 与 `0.14.0` 常量未变；提交信息遵循 Conventional Commits）。
- 判断性 smell 与处置：

| # | 位置 | 问题（标签） | 处置 |
| --- | --- | --- | --- |
| Std-1 | `sandbox_microsandbox_image.go` `listenerID := uint64(0); _ = listenerID` | 死变量残留 | **已删除** |
| Std-2 | `MicrosandboxImageConverter.Runner`、`BuildRecipeOptions.Runner` | 导出字段类型为未导出接口，破坏公开 API 封装；`BuildRecipeOptions` 仅单包单调用方 | **已修复**：`buildRecipeOptions` 整体改为未导出类型且 `runner` 未导出；`MicrosandboxImageConverter.runner` 改为未导出字段 |
| Std-3 | 正常路径清理 defer、`runShared` defer 重复执行 2～3 次 `docker image rm` / `RemoveAll`；ImageID inspect 在 converter 与 preparer 重复 | Duplicated Code | **已修复**：单次清理协调（`converterCleaned` 标记，worker 仅在 converter 未到达时跑 backstop）；删除 converter 内未使用的 ImageID 兜底 inspect（索引诊断值由 preparer 单次 inspect 写入） |
| Std-4 | `runShared` 与 `Prepare` 中未使用的 `removePartialMSB = false` 死赋值；`msbImagePreparer` root 空分支 no-op | 死代码 | **已清理**（`removePartialMSB` 改为清晰语义 `targetAbsentBefore`；root 直接交 `NewMicrosandboxImagePreparer` 内部 `filepath.Abs` 归一） |
| Std-5 | engine `bridgeMSBImageProgress` 重复硬编码中文阶段文案与 `"workspace_image_prepare"` | Primitive Obsession / Shotgun Surgery | **已修复**：在 runtime 导出 SSOT 常量 `MSBProgressTool`、`MSBStepBuild`、`MSBStepImport`、`MSBStepReuse`，runtime 与 engine 共用 |
| Std-6 | engine `prepareLocalMicrosandboxImage` 用 `errors.New(msg)` 丢失 `*MicrosandboxImageError` 包装类型；condvar 自定义队列偏重 | 错误链丢失 / 可简化抽象 | **已修复**：本机路径原样 `return err` 保留类型与 `Unwrap`（远端跨进程只有文本才 `errors.New`）；队列改为 `slice + mutex + cap-1 wake channel` 简化实现 |
| Std-7 | `<key32>.json` 非权威索引无生产代码读取；`DockerTargetConverter` / `ImageConverter` 在 `createDocker` 热路径无调用方 | Speculative Generality / Refused Bequest（启发式判断） | **首轮按设计契约保留，第二轮门禁否决后已全部删除**（首轮理由存档：设计 D4、接口契约与计划 4.1 明确要求写受管标识 JSON 索引供 FR-016 识别与审计（且 AC-12 测试验证索引留存时失效重建），它是非权威账本而非死代码；`ImageConverter` 与各分支实现是需求 `FR-007-02`/Q11 明文要求的标准接口，设计 D2 明确选择不改 `createDocker` 热路径以降低 Docker 回归风险，因此首轮 preparer 内曾以 `var converter ImageConverter` 面向接口调用；第二轮已删除接口/适配器并改真实 `imageCache.acquire` 测试） |

### Spec

- 子代理核查方式：逐项对照 `requirement.md` 的 AC-01～22 与 NFR-001～004 及 diff，运行聚焦测试验证；明确 FR-006/FR-008 外部未合入项不计作 FR-007 代码缺陷。共报告 **5 项确认的行为/并发/时序缺陷 + 1 项低优先级接口接线问题**（另有 1 项外部受阻条件下风险说明）。全部按严重度处置如下：

| # | 严重度 | 对应 AC/NFR | 对抗问题与根因 | 修复与验证（RED → GREEN） | 状态 |
| --- | --- | --- | --- | --- | --- |
| S1 | 高 | AC-15 / AC-08 / Q6 | `bridgeMSBImageProgress` 用 `obs` 覆盖了 `ctx` 上原有 `withAssistantDockerBuildProgress` observer 且未转发 `prevObs`，导致本地 `acquireConversationEnvironment` 与远端 `ensureMicrosandboxImageBeforeEnvironment` 的进度只进 run events/telemetry，进不了对话 `session.Notify` 工具项 | `bridgeMSBImageProgress` 先取 `prevObs := runtime.DockerBuildProgressObserver(ctx)` 并在 `obs` 中转发 `u`；远端对话改经 `requestWorkspacePrepareRPC` 复用单一 `Prepare` RPC 进度流回。`TestMSBBridgeForwardsToExistingObserver` RED→GREEN | **已修复** |
| S2 | 高 | AC-22 / NFR-003 / AC-12 | 转换器开头 `listContains` 报错时将 `preExisted=false`，后续 load/验证失败或最后取消时会 `msb image remove <targetRef>`，可能删除属于其他任务、本来就存在的同名目标 | 改为仅当初始 list **成功且确认目标原本不存在**（`targetAbsentBefore = listErr == nil && !preExisted`）时才允许失败路径 `msb image remove`（仍无 `-f`）；初始 list 失败只记脱敏告警、绝不删目标。`TestMSBConverterListFailureDoesNotDeleteUnconfirmedTarget` 先 RED（实测误删了预置目标）后 GREEN | **已修复** |
| S3 | 中 | AC-16 / 三端一致 | 状态目录/锁/临时上下文写入失败发生在构建进度发出前且 `Stage=build`，engine 因 `st.stage==""` 回退发 `workspace.msb_import.failed`，与错误文案「本地构建镜像失败」矛盾 | 双保险：① 二次缓存未命中确认后、创建临时目录与写上下文前即广播 `本地构建镜像` 阶段进度；② `MicrosandboxImageError` 通过本机 `errors.As` 与远端 `prepare_image` 错误响应 `Payload` 中的 `{"stage": ...}` 结构化传递精确阶段，engine `msbStageKeyForError`/`msbStageKeyFromPayload` 据此选 `.failed` key，不靠字符串解析。3 个回归测试 RED→GREEN | **已修复** |
| S4 | 中 | AC-17 / AC-13 / NFR-004 | ① `Prepare` 在锁外直接调用 `myListener.report(*immediate)` 与 `broadcast` 并发调用同一非线程安全回调；② `broadcast` 先快照后拿 `emitMu`，`leaveEntry` 返回后仍可能收到一次已快照的回调 | 统一锁层级：所有需要 `emitMu` 与 `p.mu` 的路径严格遵循 `emitMu` → `p.mu`（或分阶段互不嵌套），绝不存在反向嵌套。`msbListener` 用指针存 map 并带 `active`（仅由 `emitMu` 保护读写）：`leaveEntry` 先从 map 删除，再在 `emitMu` 内置 `active=false` 形成屏障；`broadcast` 在 `emitMu` 内逐个检查 `l.active` 后才调用。保证 `leaveEntry` 返回后零回调、同一 listener 回调绝不并发。新增 `TestMSBListenerNoConcurrentOrPostReturnCallbacks`（10 轮并发加入/取消/完成重叠）与非 race 压测通过 | **已修复** |
| S5 | 中 | AC-01 / 图 1 / AC-15 | 远端对话 `EnsureWorkspaceReady` 与 `materializeRunnerConversationWorkspace` 在 Runner 检查运行中可复用沙箱之前，就额外发了一次 `prepare_image` RPC；若运行中沙箱还在而目标 tag 被外部删除会触发重建，正常热路径也会多发一次 RPC 和复用事件 | 远端对话统一只走单一 `Prepare` RPC（`remoteWorkspacePreparation(Prepare)` 与 `materializeRunnerConversationWorkspace` 均调 `requestWorkspacePrepareRPC`）：由 Runner `acquireTaskSandbox` 的 `entry.sandbox != nil` 判断先行决定是否准备镜像，缓存命中仅在确实需要准备镜像时报告一次复用；该 `Prepare` 的 `image_progress` 经 WS 回到控制面桥并写 run events + 转发 chat observer。`TestConversationRemotePrepareSingleRPCProgressAC15AndAC01` RED→GREEN（断言仅 1 次 `Prepare`、0 次前置 `prepare_image`，chat 与 run events 均收到真实阶段） | **已修复** |
| S6 | 低 | Q11 / NFR-004 | `ImageConverter` 接口与 `DockerTargetConverter` 未接进生产调用点；`DockerTargetConverter` 释放 retain 过早 | 部分采纳：`MicrosandboxImagePreparer` 改为以 `ImageConverter` 接口类型持有并调用转换器；`DockerTargetConverter` 按设计 D2 明确作为 Docker 分支标准接口适配器保留（`createDocker` 热路径本已走 `dockerImageCache.acquire`，Q11 契约是各分支提供统一转换接口，刻意不改 Docker 热路径以防 AC-21 回归），其 `defer release()` 只释放进程/文件共享锁保留保护（镜像 tag 本身持久保留），补 `var _ ImageConverter` 编译期断言 | **已部分采纳并说明理由** |
| 附注 | 外部条件项 | AC-06 / AC-11 | `msb image inspect` 若完全不含 arch 字段，缓存命中依赖导入前 docker arch 强校验；真实 msb JSON 字段名未能在本机实测 | 符合设计 D6 容错契约；目标 tag 为 `agentflow-msb-img-<含 targetPlatform 的 key>` 专属受管前缀，首次写入前已过 docker arch 校验。实机字段 fixture 校准列入实机受阻清单 | 记录受阻校准项 |

---

### 第二轮门禁返工与双轴复审（门禁反馈闭环与最新最终代码复核）

第二轮门禁上轮反馈原话：*No hard AGENTS.md/CONTRIBUTING/project-rule violations found, but substantive cleanup/dead-code smells warrant rework: write-only index files that can fail verified builds, unused exported converter interface/wrapper, triplicated intermediate cleanup, exported options with unexported field types, and dead code left in preparer/daemon.*

| # | 门禁反馈项 | 最终处置（提交 `7659ac7` 起，最终 HEAD `ee6e0e5`） | 验证证据 |
| --- | --- | --- | --- |
| G1 | write-only index files that can fail verified builds | 删除 `<key32>.json` 与 `.tmp-` 原子写、`msbImageIndexRecord`、`writeMSBIndexRecord` 及专用 ImageID inspect；受管标识改为 `agentflow-msb-img-` tag 前缀 + 实时 msb list/inspect（与 Docker `agentflow-cache-` 前缀同一治理模型，无本地 SQL/JSON 账本） | `TestMSBPreparerNeverFailsOrWritesSidecarIndex` 先在旧代码 RED（rename 冲突致验证成功仍报错）后 GREEN；`TestMSBPreparerSuccessWritesNoSidecarIndexAndNoHoneypotLeak` 断言 stateDir 无任何 `.json`/`.tmp-` 残留 |
| G2 | unused exported converter interface/wrapper | 删除导出 `ImageConverter`/`DockerTargetConverter`/`NewDockerTargetConverter` 与未用 DTO `BuiltDockerImage`/`TargetImageResult`；转换器改未导出 `microsandboxImageConverter.convert(...) error`；Docker 分支保持原生产路径 `imageCache.acquire` 直返原引用 | 全仓 grep 无残留符号；`TestDockerBranchAcquireReturnsOriginalPresetReferenceAC21` 走真实 `m.imageCache.acquire` 通过 |
| G3 | triplicated intermediate cleanup | 唯一 helper `cleanupMSBIntermediates`；构建 `buildMSBIntermediate`（`!builtOK` 时一次 defer）与转换 `microsandboxImageConverter.convert`（函数内局部 `cleanedIntermediates` 互斥第 5 步与 defer）两段所有权移交，零跨结构标志指针 | `TestMicrosandboxConverterSuccessCleansAndIndependentlyResolves`（成功 `docker image rm` 严格 1 次）、`TestMicrosandboxConverterArchMismatchSkipsLoadAndCleansTag`（arch 失败严格 1 次）、`TestMicrosandboxConverterLoadFailureCleansPartialTargetAndIntermediate`（load 失败严格 1 次）、`TestMicrosandboxConverterCleanupErrorNotReportedAsSuccess`（清理失败不重试且保留第 4 步已验证目标）全过 |
| G4 | exported options with unexported field types | `buildRecipeOptions` 整体未导出且字段全小写；`microsandboxImageConverter` 未导出且字段全小写；删除导出 `BuiltDockerImage`/`TargetImageResult`；其余导出结构字段类型均为导出/内建类型 | `go vet` 5 包 exit 0；Standards 复审子代理逐项复核确认该项已消除 |
| G5 | dead code left in preparer/daemon | 合并 preparer `buildAndConvertUnderLock`+`convertAndIndex`；删除 preparer 的 ImageID 冗余 inspect 与 `workDirOut`/`converterCleaned` 指针参数；`Daemon` 只留单一 `prepareMicrosandboxImageFn` 懒加载字段（删 `msbImagePrep`/`msbImagePreparer`）；删 `openRemoteSandboxForTask` 全局可变变量；删单次包装 `applyCompleteExitCode`；删 `msbImageProgressTool` 别名常量与测试 `listAfterRm` 死变量 | `git grep` 确认所有删除符号零引用；runner 全包测试除 1 项基线 Chromium 失败外全过 |

**复审执行方式**：`7659ac7` 提交后按 `code-review.md` 并行派发两个独立 `general-purpose` 子代理（只读约束，互不共享上下文），输入 full diff `git diff 9ff24981...7659ac7` 与 rework diff `git diff 61765a8...7659ac7`、AC-01～22/NFR 原文与 smell baseline。两子代理实际运行：`go vet` 5 包（exit 0）、各包聚焦 Microsandbox/MSB `go test -run`（runtime/runner/engine/httpapi/domain 全部 exit 0）、`npx vitest run tests/activity.test.mjs`（13 passed）；`-race` 因宿主无 `gcc` 无法执行（已核实同环境限制）。

- **Standards 轴结论**：0 项 AGENTS.md/CONTRIBUTING 硬违规（明确核查 `repo.Store` 未加方法、`migrations/`/`internal/repo` 未动、无 `ensureXxx` 自愈、httpapi 无跨域 handler 方法、无新 `AGENTFLOW_*` 变量、Conventional Commits 合规）；5 项门禁反馈逐条确认已消除；`runShared` 的 `p.mu`/`close(entry.done)`/defer `unlockFile` 与锁序 `emitMu→p.mu` 经子代理核查无数据竞争与死锁。2 项 nit 处置见上「增量 10」（旋钮精简已实施；纯函数导出与 `json:"-"` 防御标签说明保留）。
- **Spec 轴结论**：确认 AC-01～05、07～14、17～22 与 NFR-001～004 合规（无 `.json` 索引下 AC-12 仍由实时 msb 真源满足、受管 tag 前缀供 FR-016、`buildMSBIntermediate`→`convert` 所有权移交无漏清/双清、无 `-f` 删除、归属未确认绝不删目标、`prepareMicrosandboxImage` 懒加载有 `msbImageMu` 保护、`omitExitCode` 行为与原先等价、`createDriverSandbox` 保持 fail-closed）。报出的 2 项发现处置：
  1. **inspect 失败误报 arch 丢退出码（确认缺陷）**：已按 TDD 修复（RED→GREEN 见增量 10）。
  2. **分离部署 Worker→API HTTP POST 跳进度/失败事件**：
     - 已修复其中真实缺口——`Prepare` RPC 在镜像失败时缺结构化 `Code`/`stage` 导致零进度下不发 `.failed` run 事件（已通过 `TestPrepareWorkspaceImageFailureCarriesStageCodeAndCancelCode` 与 `TestRequestWorkspacePrepareRPCImageFailureWithoutProgressEmitsStageEvent` RED→GREEN 修复，并保证普通 git/checkout 失败不误发）。
     - 未扩展的部分（明确记录取舍）：Worker 独立进程通过 HTTP POST `/internal/workspace-checkpoint` 调用 API 服务时，`postWorkspaceRequest` 是既有单次 JSON 请求-响应客户端（非流式，仓库内既有 Docker `workspace_docker_build` 构建进度在同一 HTTP POST 跳同样不实时流回 Worker 的 `session.Notify` observer）。FR-007 按 NFR-004/Q6 不新造跨进程流式进度协议或专门组件；单进程/同进程 `WorkspaceCheckpointTransport` 路径（本机与 Runner 直接连当前进程 WS transport 的标准部署）实时进度桥接已有单测覆盖并通过；HTTP POST 转发拓扑下最终错误文本（含真实阶段、脱敏原因、单次退出码）与 `.failed` run 事件（凭结构化 Code/Payload）均完整可达。

---

### 第三轮独立评审返工与双轴复审（`docs/spec/review.md` F-1/F-3/F-4/F-5/F-6 闭环）

**触发与范围**：外部独立评审报告 `docs/spec/review.md` 对 `9ff24981..ee6e0e52`（OCR v1.15.7 delegation，23/23 可评审文件 reviewed）给出 `REWORK`，唯一 Medium 为 F-1，另列 F-3～F-7 Low 建议。本节点按任务书「仅修复失败项」策略，修复 F-1（Medium）与评审明确建议一并处理的 F-3、F-4、F-5、F-6；F-2 与 F-7 不冒充实测或扩大范围。review fixed point = `ee6e0e52f2075bd65e17fcb8d795acf3113915f1`，修复提交 `914f070c45fd9cedd42374720348c1b69c00a7f2`。

| # | 评审项与级别 | 本轮处置 | 代码位置 | TDD / 验证证据 |
| --- | --- | --- | --- | --- |
| F-1 | Medium（AC-15/16）：镜像 build/import 全部成功后，后续非镜像步骤（如 git 克隆认证失败）返回无 `Code`/`Payload` 的 400 错误，`requestWorkspacePrepareRPC` 仍发射 `workspace.msb_import.failed` 与 `sandbox.image.importing` error 遥测 | 新增 `msbStageState.incompleteStage()`（`sawBuild && !buildDone` → `msb_build`；`sawImport && !importDone` → `msb_import`；否则 `""`）；`requestWorkspacePrepareRPC` 对结构化 `Code=WorkspaceErrorImagePrepare` 继续按 payload/进度阶段发射（保留零进度结构化失败补发语义），对其他非结构化错误仅在 `incompleteStage() != ""` 时发射失败事件；删除因此不再使用的 `sawAnyStage()` | `internal/engine/microsandbox_image.go` | RED：`go test ./internal/engine -run TestRequestWorkspacePrepareRPCNoImageFailureAfterImageStagesDoneAC16` 失败 `non-image failure after image stages completed must not emit workspace.msb_import.failed`（Message=`克隆仓库失败：authentication required`）。GREEN：同命令 PASS；伴随用例 `TestRequestWorkspacePrepareRPCIncompleteImageStageGenericErrorAC16`（构建中无 Code 失败发 `msb_build.failed`、导入中无 Code 失败发 `msb_import.failed`）与既有 `TestRequestWorkspacePrepareRPCImageFailureWithoutProgressEmitsStageEvent` 均 PASS |
| F-3 | Low（AC-13/17）：加入者在 `p.inflight` 查到未取消 entry 解锁后、`emitMu` 注册前存在无锁窗口；若最后一个等待者此时取消，加入者会注册到已取消 entry 上并收到 `entry.err == context.Canceled` | `Prepare` 查找/创建 + 注册改为循环：在 `entry.emitMu → p.mu` 下注册 `waiters`/`listener` **之前**复查 `entry.cancelled`；若已取消则释放两锁 `continue`（不 `waiters++`、不注册 listener、不启动孤儿 worker，下一圈重新查找/新建活跃共享任务）。原代码仅先释放 `p.mu` 再取 `emitMu` 的锁序保持不变 | `internal/runtime/sandbox_microsandbox_image.go`（`Prepare`） | RED：`go test ./internal/runtime -run TestMSBPrepareJoinerSkipsEntryCancelledBetweenLookupAndRegistration` 失败 `joiner with live ctx must not inherit cancelled shared task, got err=context canceled`。GREEN：同命令 `-count=20` PASS，取消的首等待者仍收 `context.Canceled`，加入者重试后拿到同一目标 ref |
| F-4 | Low（AC-15）：`buildAndConvert` 在调用 `buildMSBIntermediate` 前先广播一次 `本地构建镜像`，而 `buildDockerImageWithContext` 内部又以同一 `progressID` 广播一次开始，产生重复开始进度（评审实测 `[本地构建镜像 本地构建镜像 导入 Microsandbox 镜像]`） | 删除 `buildAndConvert` 中的预构建 `p.broadcast`，统一由 `buildDockerImageWithContext` 发送一次开始 + 一次 `Done`（保留 `buildProgressID` 传入） | `internal/runtime/sandbox_microsandbox_image.go`（`buildAndConvert`） | RED：`TestMSBFreshBuildEmitsSingleBuildStartProgressAC15` 失败 `expected exactly 1 "本地构建镜像" start progress update, got 2 in [本地构建镜像 本地构建镜像 导入 Microsandbox 镜像]`。GREEN：断言恰好 1 次开始进度，PASS；实机探针阶段序列也变为 `[本地构建镜像 导入 Microsandbox 镜像]` |
| F-5 | Low：远端已有可复用运行环境时 `executeNode` 仍会发一次 `prepare_image` RPC 做目标缓存校验（满足 AC-01 不重复构建/导入实质），注释把 `Prepare` 的「先检查运行沙箱」语义泛化到 `prepare_image` 造成误导 | 保持现有轻量缓存校验行为不扩大改动面，修订 `ensureMicrosandboxImageBeforeEnvironment` 与 `requestWorkspacePrepareRPC` 注释，明确 `prepare_image` 直接核对目标缓存、不检查运行中沙箱、命中只报一次复用 | `internal/engine/microsandbox_image.go` | 注释与代码逐行核对一致；双轴复审确认无误导表述；相邻 AC-01 用例（`TestConversationRemotePrepareSingleRPCProgressAC15AndAC01`、Runner 预置沙箱复用 0 构建测试）通过 |
| F-6 | Low：`HandleWorkspaceCheckpoint` 的本地回退 `prepare_image` 分支直接调 `PrepareMicrosandboxImage(r.Context(), ...)`，未桥接进度 | 在该分支用 `e.bridgeMSBImageProgress(r.Context(), run.ID, "")` 包装 ctx 并在调用后 `q.closeAndDrain()`；`request.Sandbox == nil` 的 `break` 在创建队列之前；桥接器本身不发 `.failed`，避免与调用方 RPC 错误处理重复发 `.failed` | `internal/engine/workspace_checkpoint_transport.go` | RED：`TestHandleWorkspaceCheckpointPrepareImageFallbackBridgesProgress` 失败 `fallback prepare_image must bridge build and import progress to run events, got []`。GREEN：200 响应且 `workspace.msb_build.started` 与 `workspace.msb_import.started` 事件均落库，PASS |
| F-2 | Medium 风险记录（非已确认缺陷，评审明确非 implement 单方可解）：宿主 `msb 0.8.6` 存储根权限错误无法输出真实 `msb image list/inspect` JSON，解析器仍为兼容多形态的启发式 | 未改解析器猜测新字段（遵循 YAGNI 与「仅修复失败项」），保留实机受阻声明，不以模拟冒充实测 | 无代码改动 | 本轮实测 `RUN_REAL_DOCKER_CHECK=1 … TestRealDockerBuildAndMSBLoadCleanupProbe` 仍稳定报 `catalog ancestor / permits path substitution`（`stage=import (exit 1)`），结构化错误与即时清理正常 |
| F-7 | Low：引擎本地路径与 Runner 守护进程根目录不同导致 flock 文件不互斥（最坏多构建一次，结果仍正确） | 按评审建议留待 FR-016 统一治理，本轮不扩大共享状态目录范围 | 无代码改动 | 记录移交 FR-016 |

**本轮 RED → GREEN 迭代记录**：

1. **增量 R3-1（F-1 非镜像失败阶段归因 + 进行中失败边界）**：先写 `TestRequestWorkspacePrepareRPCNoImageFailureAfterImageStagesDoneAC16` 与 `TestRequestWorkspacePrepareRPCIncompleteImageStageGenericErrorAC16`。前者 RED（多发 `workspace.msb_import.failed`），后者在旧代码 PASS（作为边界保护锁定）；最小修改 `incompleteStage` 与分支条件后全部 GREEN。
2. **增量 R3-2（F-3 加入者竞态）**：新增 `TestMSBPrepareJoinerSkipsEntryCancelledBetweenLookupAndRegistration`（用测试持有 `entry.emitMu` 阻塞加入者注册、取消首等待者并轮询确认 `entry.cancelled` 后释放锁，无需向生产代码注入测试 hook）。旧代码稳定 RED（`context canceled`）；实现复查循环后 `-count=20` 连跑 GREEN。同时新增 F-4 测试并观察 RED（2 次开始进度）→ 删 1 行预广播后 GREEN。
3. **增量 R3-3（F-6 回退进度桥接 + F-5 注释）**：新增 `TestHandleWorkspaceCheckpointPrepareImageFallbackBridgesProgress`（真实 hermetic Python `docker`/`msb` 子进程夹具）观察 RED（事件为空）→ 接入 `bridgeMSBImageProgress` + `q.closeAndDrain()` 后 GREEN，随后全包 `Microsandbox` 相关用例回归通过。

**本轮双轴并行代码审查结果（`code-review.md` 流程，只跑一轮）**：

- 审查输入：fixed point `ee6e0e52`，diff `git diff ee6e0e52...914f070c`（commit `914f070c`），两个独立 `general-purpose` 子代理并行、严格只读，互不共享上下文。
- **Standards 轴结论：pass（0 findings，无 blocker/important/nit）**。核查：`Prepare` 循环持锁顺序仅 `emitMu → p.mu`，`leaveEntry`/`broadcast` 不反向持锁取 `emitMu`，无死锁；`continue` 分支未做 `waiters++`/listener 注册且 `entry.cancelled=true` 与从 `p.inflight` 删除及 `entry.cancel()` 在同一 `p.mu` 临界区完成，无 context/waiter 泄漏或同 entry 空转；`initialStep` 回调在 `p.mu` 外、`emitMu` 内，与 `broadcast` 互斥不乱序；`sawAnyStage` 全仓无残留；回退分支不存在跳过 `q.closeAndDrain()` 的 `break`。子代理实跑：`go vet ./internal/engine ./internal/runtime`（exit 0）、runtime 新用例 `-count=10`、engine 相关用例 `-count=5` 均通过。
- **Spec 轴结论：pass（0 阻断缺陷，F-1、F-3、F-4、F-5、F-6 均满足）**。子代理额外核实真实 Runner 链路中构建/导入/架构/清理失败均返回 `*MicrosandboxImageError` 并由 `internal/runner/workspace_preparation.go` 统一打 `Code=WorkspaceErrorImagePrepare` + `Payload`，因此 build `Done` 与 import `started` 之间极窄窗口的真实导入前失败仍走结构化分支精确归因，不会落入非结构化分支漏报；镜像完成后 git/脚本失败无 ImagePrepare `Code`，`incompleteStage()` 为空故不再误报。附非阻断边界说明：`buildMSBIntermediate` 在写 Dockerfile/建目录极早期失败时尚未到 docker build 进度回调，只有 `msb_build.failed` 而没有前置 started（发生概率极低且阶段名 `msb_build` 真实准确，按 AC-15 真实阶段原则可接受）。新测试被确认非重言式或恒真 mock。

**本轮（最终提交 `914f070c`）完整验证命令与真实结果**（工作目录 `LoopForge/`，除 chatbot 外）：

| 验证命令 | 结果 | 说明 |
| --- | --- | --- |
| `go build ./... && go vet ./internal/runtime ./internal/engine ./internal/runner ./internal/httpapi ./internal/domain` | **通过**（exit 0） | 编译与 vet 全过 |
| `go test ./internal/runtime ./internal/engine ./internal/runner ./internal/httpapi ./internal/domain -run 'MSB\|Microsandbox\|PrepareImage\|PrepareMicrosandbox\|DockerBranchAcquire' -count=1` | **通过**（5 包全部 ok，0 FAIL） | 覆盖 FR-007 新增与修改行为（含全部新 TDD 用例及前两轮回归用例） |
| `go test ./internal/runtime -run 'TestMSBPrepareJoinerSkipsEntryCancelledBetweenLookupAndRegistration\|TestMSBListenerNoConcurrentOrPostReturnCallbacks\|TestMSBPreparerConcurrentFirstPrepareSingleflight\|TestMSBFreshBuildEmitsSingleBuildStartProgressAC15' -count=20` | **通过**（exit 0，9.8s） | 并发竞态/单飞/无重叠回调/单次进度 20 轮压测零失败（宿主无 `gcc`，`-race` 不可用未执行） |
| `go test ./internal/runtime -run 'TestDocker\|TestEnsureDockerImage\|TestCreateDriverSandbox\|TestLegacy\|TestPreset\|TestImageCache' -count=1` | **通过**（exit 0，8.6s） | AC-21 Docker 分支与预置/标签/缓存回归 |
| `cd chatbot && npx vitest run` | **通过**（67 文件 / 715 用例全过，exit 0） | 在 `chatbot/` 目录内运行项目测试命令（注：误从仓库根用 `npm --prefix chatbot exec vitest run` 会把 `web/` 227 个文件拉进来跑导致环境失败，已改用正确目录命令复验通过） |
| `go test -p=3 ./internal/domain ./internal/runtime ./internal/runner ./internal/engine ./internal/httpapi -count=1 -timeout=10m` | **失败项严格等于 10 个已知基线环境失败项，0 新增失败、0 超时** | `domain` ok；`runtime` 6 项同名（`TestRestoreProjectAgentGitIndexKeepsAlternatePathLock`/`RemovesStaleIndexLock`/`KeepsLiveIndexLock`、`TestProjectAgentGitIndexWaitsForBriefLiveLock`/`LockWaitStopsOnCancel`、`TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden`）；`runner` 仅 `TestRunnerStartsPanelBrowserInRunSandbox`；`engine` 仅 `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`；`httpapi` 仅 `TestMainBotBrowserStartsAndDrivesRunBrowser`/`TestBrowserStreamPushesFramesAndRunsCommands`（Chromium/node 环境，测试报告 §5.2 已逐项在干净 `9ff24981` worktree 复现同名失败） |
| `RUN_REAL_DOCKER_CHECK=1 go test ./internal/runtime -run 'TestRealDockerBuildAndMSBLoadCleanupProbe\|TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel' -count=1 -v -timeout=180s` | **通过**（exit 0） | 真实 Docker 构建成功；真实 `msb load` 因宿主存储根限制失败，错误精确为 `stage=import (exit 1)`；阶段进度实测为 `[本地构建镜像 导入 Microsandbox 镜像]`（F-4 实机验证无重复）；真实 `procwatch` 进程组取消终止通过 |
| `docker image ls --format '{{.Repository}}:{{.Tag}}' \| grep '^agentflow-msb-' \| wc -l` | **0**（残留中间/目标临时 tag 为 0） | 失败清理实测无 `agentflow-msb-*` 残留 |

---

## AC-01～AC-22 与非功能需求逐项证据表

说明：下表严格区分 **模拟证据**（fake runner、单元测试、PATH/hermetic Python 假 CLI 脚本驱动真实进程但非真实 Docker 镜像库/msb 库）与 **真实环境实测证据**（真实 `docker` / `msb` 二进制与守护进程）。“受阻/待联合验证”不等于失败，按需求边界如实保留，绝不以模拟结果冒充实测或用保留中间镜像变通。

| AC | 场景要点 | 模拟 / 单测证据（均已通过） | 真实环境实测证据 | 结论状态 |
| --- | --- | --- | --- | --- |
| AC-01 触发时机 | 保存/偏好/选型/预检/等名额不触发；准入后需要镜像才准备；可复用运行环境不重复准备 | `TestAcquireTaskSandboxMicrosandboxHookPoints`（复用 `entry.sandbox != nil` 时 preparer 0 次，新建前 1 次）、`TestMicrosandboxLocalPrepareBridgeAndSkipOnCachedEnvironment`（复用 `runEnvs` 时 build/load 不增）、`TestConversationRemotePrepareSingleRPCProgressAC15AndAC01`（远端对话 `Prepare` 走沙箱新建分支）、`TestMSBBridgeIgnoresDockerProgressAC21`。代码结构上保存/偏好/选型/preflight/排队路径零改动（既有 `sop_sandbox_microsandbox_test.go` 等测试通过） | — | **部分模拟通过**；“FR-006 准入与名额后触发”端到端时序 **受阻**（FR-006 未合入，待联验） |
| AC-02 完整冻结配方 | 冻结后改源资产，仍按冻结正文与相对路径内容构建，不含无关工作区文件 | `TestMSBPreparerFrozenRecipeNoWorkspacePollution`（context 快照逐字等于冻结项、无多余文件、用户工作区未提交文件原样保留）、`TestMicrosandboxRetryFrozenVsNewRunRecipeAC20` | 实机 `TestRealDockerBuildAndMSBLoadCleanupProbe` 使用 `COPY ctx/hello.txt` 配方，真实 `docker build` 成功进入导入阶段（该文件参与构建层，构建未报缺文件） | **模拟通过；实机构建验证通过，VM 内文件内容核对待 FR-008/FR-012** |
| AC-03 三类平台目标平台 | linux/amd64 → `linux/amd64`；linux/arm64 与 darwin/arm64 → `linux/arm64`；本机完成不推仓库 | `TestMicrosandboxTargetPlatform` 表测试；`docker build --platform <targetPlatform>` 参数断言（`buildPlatforms`）；全链路无 `push` 命令 | 本机 Linux x86_64 实测 `docker build --platform linux/amd64` 成功；Linux ARM64 与 Apple Silicon macOS 无实机环境 | **amd64 实机构建通过；三类实机完整构建+导入受阻（缺两类机器与 msb 存储根受限）** |
| AC-04 不套用 Docker 兼容规则 | 与内置 Dockerfile 相同、有预置/历史/Docker 缓存 tag 仍独立构建导入 | `TestMSBPreparerDoesNotUseDockerPresetOrCacheRules`（设 `AGENTFLOW_ISOLATED_IMAGE` 且预放预置/`agentflow-img-`/`agentflow-cache-` tag，仍 build/load 各 1 次、target 为 `agentflow-msb-img-`、原 tag 未变） | — | **模拟通过** |
| AC-05 转换成功与即时清理 | 导入后验证、立即清理专属 tmp tag/tar/目录，再次独立解析成功才登记 | `TestMicrosandboxConverterSuccessCleansAndIndependentlyResolves`（验证 `load < docker image rm < independent list>` 顺序，返回前 tmp tag 与 WorkDir 已删）、`TestMSBPreparerSuccessWritesNoSidecarIndexAndNoHoneypotLeak` 与 `TestMSBPreparerNeverFailsOrWritesSidecarIndex`（验证成功与清理、独立复核顺序，不写任何旁路索引文件） | 本环境真实 `msb load` 因 `/` 属主存储根检查失败，无法完成真实导入→清理→独立解析正向闭环；已实测失败路径真实 `docker image rm` 清理彻底（`docker image ls` 无 `agentflow-msb-*` 残留） | **模拟通过；真实 msb 正向导入/独立解析受阻（msb 存储根安全校验）** |
| AC-06 架构不兼容 | 转换接口检查架构；提示实际与目标；不调 load、不登记、不跨架构模拟、失败清理 | `TestMicrosandboxConverterArchMismatchSkipsLoadAndCleansTag`（`linux/amd64` vs `linux/arm64`，错误同时含两者，`msb load`/`docker save` 0 次，tmp tag 已清）、`TestMicrosandboxConverterLoadArchMismatchTextNormalized`、`TestMicrosandboxVerifierListAndInspectContract`（inspect arch 不符 `mismatch=true`） | 本机为 amd64 无 ARM64 实机交叉；`msb load` 自身 arch 报错文本亦因 list/load 存储根失败无法采集 | **模拟通过；ARM64 实机交叉验证受阻** |
| AC-07 导入失败后重新构建 | load/解析失败清理中间产物与半成品，下次完整重跑 build+load，不从残留续传 | `TestMicrosandboxConverterLoadFailureCleansPartialTargetAndIntermediate`、`TestMSBPreparerFailureStagesAC07AndAC16`（三类故障恢复后 build/load 各 +1）、`TestMSBPreparerIndependentResolveFailureRebuildsNextTime` | 真实 `msb load` 失败后实测临时目录、`build-*` 与 Docker tmp tag 全部清理（且无 `.json` 旁路文件）（下次调用无残留中间产物可续传） | **模拟通过；失败清理部分实机验证通过** |
| AC-08 对话与 LOOP 复用 | 对话→LOOP、LOOP→对话同机同配方同一引用且 build/load 不增 | `TestMSBPreparerReuseAcrossCallersAndInvalidation`（正反向各自验证）、`TestMicrosandboxLocalPrepareBridgeAndSkipOnCachedEnvironment`（不同环境获取复用同一 `Manager` preparer） | 实机对话↔LOOP 端到端跨入口需真实 msb 导入，本环境受阻 | **模拟通过；端到端实机交叉复用受阻** |
| AC-09 不同资产与运行配置 | 名称/说明/env/配额/Files 顺序不同复用同一目标；工作区/env/配额隔离 | `TestMicrosandboxTargetSpecRecipeHash`（ID/Name/Description/顺序无关）、`TestMSBPreparerReuseAcrossCallersAndInvalidation`（不同资产元数据复用）、`TestMSBPreparerRecipeChangesAndSpecMapping`（不同 `Environment`/`CPUMillicores` 不影响 key；返回结果只含引用不含 env/配额） | — | **模拟通过** |
| AC-10 配方变化 | 改正文/增删文件/改路径/改内容均不命中旧配方且不破坏旧目标 | `TestMicrosandboxTargetSpecRecipeHash`（5 类变异+编码歧义测试全得不同 key）、`TestMSBPreparerRecipeChangesAndSpecMapping`（新目标新 ref，旧 ref 仍在 fake msb 库） | — | **模拟通过** |
| AC-11 跨机器或跨架构 | 不命中他机或异架构结果 | `TestMSBPreparerCrossMachineAndPlatformIsolation`（不同 root + 各自 msb 库各自本地 build）、`MicrosandboxTargetSpec` 不同 `targetPlatform` 不同 key/ref | 本机仅单台 amd64 Linux 可用 | **模拟通过；实机跨机/跨架构受阻（单机环境）** |
| AC-12 已登记镜像失效 | 本机目标曾被登记/验证过但已确认在运行时缺失或不可用时，不返回失效引用，重新构建并导入，不乱删归属不明镜像 | `TestMSBPreparerReuseAcrossCallersAndInvalidation`（目标曾验证后从 fake msb 库被外部删除、磁盘无旁路索引可依，再次请求判未命中并完整重建；非受管 `user-manual-msb` 从不被 `msb image remove`）+ 审查修复 S2 `TestMSBConverterListFailureDoesNotDeleteUnconfirmedTarget`（list 故障不删归属未明目标） | — | **模拟通过** |
| AC-13 同配方并发首次准备 | 多请求只 1 次 build 和 1 次 load，验证成功后才拿到同一引用 | `TestMSBPreparerConcurrentFirstPrepareSingleflight`（16 并发混 observer/非 observer，build/load 各 1，返回时目标已在 msb 库）、`TestMSBPreparerCrossInstanceFlockDeduplication`（两个独立 preparer 实例经 flock 只建 1 次） | — | **模拟通过**（`-count=20` 压测通过；`-race` 因无 C 编译器受阻未执行） |
| AC-14 共享准备失败 | 等待者收到同一阶段同一失败结果，不各自重建；结束后新请求可重备 | `TestMSBPreparerSharedFailureFansOutAndAllowsNewRetry`（8 等待者 `Error()` 逐字节相同、build 总 1 次、load 0 次；随后新请求 build 变 2 次） | — | **模拟通过** |
| AC-15 展示实际执行阶段 | 依次显示「本地构建镜像」「导入 Microsandbox 镜像」；命中只报复用；无编号/组件/百分比 | `TestMSBPreparerCacheHitReportsOnlyReuseProgressAC15`、`TestMSBPreparerConcurrentFirstPrepareSingleflight`（per-listener 阶段子序列断言）、`TestEnsureRemoteMicrosandboxImageStagesAndReuseAC15`（run events 顺序与 reuse-only）、`TestMSBBridgeForwardsToExistingObserver`、`TestWithAssistantDockerBuildProgressHonorsToolField`、chatbot `activity.test.mjs`（标签与 detail 展示） | 实机真实 `docker build` → 进入转换器失败全过程进度序列实测为 `["本地构建镜像", "导入 Microsandbox 镜像"]`（无伪造阶段） | **模拟通过；本地构建→导入阶段流真实子进程验证通过** |
| AC-16 区分三类失败且三端一致 | 基础镜像拉取/指令/load 失败真实阶段+脱敏原因+一次退出码；失败不启 VM、不降级切换 | `TestMSBPreparerFailureStagesAC07AndAC16`（exit 7/42/3 各自模板与单次 `(exit N)`、无 `(exit 0)`、build 失败 load 0 次）、`TestMicrosandboxLocalFailureNeverAcquiresEnvironment`（`sandboxOpen==0`、`tmpTagRemaining==0`、返回 err 与 run event 逐字相等）、`TestPrepareImageFailureStagesAndTransportWhitelistAC16`、`TestMicrosandboxSandboxErrorResultAndCompleteExitCode`（`ExitCode==nil` 防 `runner_dispatch` 二次拼 `(exit N)`）、`TestWorkspacePreparationProblemsMSBStages`（300 runes 限制下逐字一致）、`TestLocalPreBuildFailureEmitsBuildFailedEventAC16`、`TestPrepareImageWorkspaceErrorPayloadCarriesStage`，复审新增 `TestMSBConverterInspectFailureReportsImportStageAndReason`（inspect 失败不冒充架构错误且保留退出码）与 `TestPrepareWorkspaceImageFailureCarriesStageCodeAndCancelCode`/`TestRequestWorkspacePrepareRPCImageFailureWithoutProgressEmitsStageEvent`（`Prepare` RPC 零进度时凭结构化 Code/stage 精确补发 1 次 `.failed` 且普通 git 失败不误报） | 真实 `msb load` 失败返回 `导入 Microsandbox 镜像失败：error: io error: ... (exit 1)`，`(exit 1)` 仅 1 次、无 `(exit 0)`；真实失败阶段进度为 import | **模拟通过；真实 `msb load` 失败文本/退出码/阶段实测通过；VM 侧“未启动 VM”由代码未调用工厂 + fake 计数佐证，FR-008 联验前列待验证** |
| AC-17 单独取消共享请求 | 先发起或后加入单独取消立即退出，他人继续且不提前删共用产物 | `TestMSBPreparerIndividualCancellationKeepsSharedRunning`（分别取消 A、B 两种位置，100ms 内返回 `context.Canceled`，另一方正常成功且 build/load 各 1，取消时 `dockerRMs` 为 0）、`TestPrepareImageWorkspaceOperationErrorsAndConcurrentCancel`（同 run 两请求不占 gate 互不误杀）、`TestMSBListenerNoConcurrentOrPostReturnCallbacks` + 审查修复 S4 回调屏障 | — | **模拟通过** |
| AC-18 构建中最后请求取消 | 对话「停止」（ctx）与 LOOP 取消（taskControl）分别终止构建、清理、不导入不登记、保留取消，下次重建 | `TestMSBPreparerLastWaiterCancelDuringBuild`（`ctx` 与 `taskControl` 两子用例：返回 `context.Canceled`、load 0 次、索引与 `build-*` 无残留、清理调用发生）、`TestAcquireTaskSandboxMicrosandboxHookPoints`（taskControl → `RunnerTaskCanceled`） | 真实 `procwatch` + PATH 脚本子进程测试 `TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel`：最后取消杀掉 `sleep 120` 子进程进程组并清掉临时目录 | **模拟通过；真实子进程组终止与清理实测通过（脚本模拟 build 进程）；对话停止/取消运行 API 全链路实机受阻于 FR-008** |
| AC-19 导入中最后请求取消 | `save`/`load` 阶段最后取消终止并清理、下次重建；已登记目标后续取消不删 | `TestMSBPreparerLastWaiterCancelDuringImportAndPostSuccess`（`save` 与 `load` 两阶段取消、临时目录/tag 清理、随后完整 build+load 重建、成功后取消 `msbRemoves` 不增） | — | **模拟通过** |
| AC-20 重试冻结与新配置 | 原运行重试沿用冻结配方，新运行用最新有效配置 | `TestMicrosandboxRetryFrozenVsNewRunRecipeAC20`（改库中源资产后原 run 请求仍传 `3.18`/`old`，新 run 传 `3.21`/`new` 且 ref key 不同）+ 既有重试回归测试通过 | — | **模拟通过** |
| AC-21 其他驱动回归 | Docker 直接返回原引用、预置/兼容/历史标签/缓存不变、无导入提示；Native 跳过；不改 FR-005/006 | `TestDockerBranchAcquireReturnsOriginalPresetReferenceAC21`（直接走生产 `m.imageCache.acquire`）、`TestMSBBridgeIgnoresDockerProgressAC21`、`TestWithAssistantDockerBuildProgressHonorsToolField`（空 Tool 默认 `workspace_docker_build`）、`TestAcquireTaskSandboxMicrosandboxHookPoints`（Docker/Native preparer 0 调用）；既有 Docker/Native/选型回归测试在 `runtime`/`engine`/`runner`/`httpapi` 全包运行中除基线预置失败外全部通过；`TestCreateDriverSandboxMicrosandboxNotImplemented` 通过 | Docker 全套既有测试在本机真实 Docker 29.10.2 上运行通过 | **模拟与既有真实 Docker 回归通过** |
| AC-22 清理隔离 | 仅清本次专属受管临时资源；多标签同 image 只 untag 本次引用；保留普通 Docker 成品、用户镜像、其他任务、构建层、工作区与未提交修改；禁止全局清理/强删 | `TestMSBPreparerCleanupScopeIsolationAC22`（success/build_fail/import_fail/cancel 四场景，预置 `agentflow-cache-*`、用户 tag、其他任务 tag 及共享同 imageID 多标签、脏工作区文件；所有 `docker image rm` 目标严格为 `agentflow-msb-tmp-` 前缀，所有 `msb image remove` 为 `agentflow-msb-img-` 前缀，无 `-f`/`rmi`/`prune`）+ S2 归属未确认绝不删目标测试 | 真实 Docker 探测前后 `docker image ls` 确认零 `agentflow-msb-tmp-` 残留、其余本地镜像（nginx/mysql/debian/agentflow-cache 等）原样保留 | **模拟通过 + 真实 Docker untag 隔离实测通过** |

### 非功能需求

| NFR | 证据与结论 |
| --- | --- |
| NFR-001 性能 | 缓存命中只调 `msb image list` + 必要时 `inspect`，跳过 build/save/load；同机同配方并发 build/load 计数严格 1（AC-13 测试断言）；无新增调度器、容量队列、模拟百分比定时器、无新增耗时承诺。`Manager.PrepareMicrosandboxImage` 不占 `m.slots`。 |
| NFR-002 安全与隐私 | 子进程 env 严格白名单（`TestRedactMicrosandboxOutputAndEnv`、`TestMSBPreparerHoneypotAndEnvSecurity` 断言所有 fake 调用 env 键在白名单内且无 `OPENAI_API_KEY`/`GH_TOKEN`）；argv 固定直接 exec 无 shell、无 `--build-arg`；路径三重校验（`ValidateSandboxBuildContext`、`ValidateRelativeFilePath`、`writeManagedFile` 的 `os.Root` 防逃逸，逃逸/根 `Dockerfile` 冲突测试全拒绝且 build 0 次）；错误 Reason 多重 token 脱敏 + recipe 蜜罐 token 遮蔽 + ≤220 runes 限制；进度 `Step` 只用固定阶段文案/`dockerBuildStep` 白名单，procwatch 原始 tail observer 被隔离；索引仅含元数据不含配方/Files 内容（测试断言）；复用不跨工作区/项目配置（返回仅引用，Runner/Engine 权限检查未绕过）。 |
| NFR-003 可用性与可靠性 | 仅「导入初验 + 即时清理 + 清理后独立解析复核」全通过才向等待者发布结果（本机 msb 库为唯一可命中真源，无任何 `.json` 账本文件）；`TestMSBPreparerCleanupFailureNotIndexedNotReportedSuccess` 注入 `docker image rm` 失败验证返回 `Stage=cleanup` 不误报成功且不删已验证目标；清理统一使用新 `context.WithTimeout(context.Background(), 2m)`；取消/失败不写成功索引，map 先删再 `close(done)`；清理告警均脱敏；审查 S2 修复后归属未确认目标绝不删。 |
| NFR-004 兼容与可维护性 | 公共构建内核抽取不改 `ensureDockerImage` 行为；Docker 分支 `DockerTargetConverter` 直接代理既有 `acquire`；架构与导入仅在 Microsandbox 分支；FR-005 选型、`RunnerVersionMicrosandbox=0.14.0`、FR-006 既有准入钩子注释位置与 Native 行为不变；无新 `AGENTFLOW_*` 配置、无新页面/路由；既有回归通过。 |

---

## 真实环境独立验收与部分实机记录

### 本节点实测环境

- 宿主机/内核：`Linux fedora 7.3.9-300.fc45.x86_64 x86_64`（x86_64，容器 mount namespace）
- Docker：Server `29.10.2`（`linux/x86_64`），可用且本机有本地镜像缓存
- Microsandbox CLI：`msb 0.8.6`（`~/.local/bin/msb` → `~/.microsandbox/bin/msb`）
- 可用工具链限制：`go version go1.26.12 linux/amd64` 可用；`make` 不存在；`gcc`/`clang` 不存在（cgo/race 不可用）；Chromium 不可用（浏览器类预置测试失败原因）。

### 已执行的真实子进程实测（非 mock）

命令：`RUN_REAL_DOCKER_CHECK=1 go test ./internal/runtime -run 'TestRealDockerBuildAndMSBLoadCleanupProbe' -count=1 -v -timeout=180s`（`internal/runtime/sandbox_msb_real_docker_test.go` 为 opt-in 测试，普通测试运行自动 skip，不影响离线 CI）

- 配方：`FROM scratch` + `COPY ctx/hello.txt /hello.txt`（内容 `real-frozen-payload-42`，零外部基础镜像网络拉取）。
- 实测过程与结果（全程耗时约 `913.6ms`，整个测试约 `1.05s`）：
  1. 真实 `msb image list` 在本环境直接返回 `error: io error: catalog ancestor / permits path substitution; use a storage root protected from other accounts`（exit 1）→ 按未命中处理进入本地构建。
  2. 真实 `docker build --platform linux/amd64 -t agentflow-msb-tmp-<rand32>:latest <contextDir>` **成功**，进度事件 `step="本地构建镜像"` → `done=true failed=false`。
  3. 进入转换器，进度 `step="导入 Microsandbox 镜像"`（Tool 均为 `workspace_image_prepare`）；真实 `docker image inspect` arch 核对通过、真实 `docker save -o .../image.tar` 成功。
  4. 真实 `msb load -i <tar> -t agentflow-msb-img-...:latest` 失败：返回 `导入 Microsandbox 镜像失败：error: io error: catalog ancestor / permits path substitution; use a storage root protected from other accounts (exit 1)`，`Stage=import`、`HasExitCode=true`、`ExitCode=1`，`(exit` 只出现 1 次，导入进度收尾 `done=true failed=true`。
  5. **真实即时清理核验**：转换失败后通过真实 `docker image ls` 检查，`agentflow-msb-tmp-` 前缀 tag 前后集合完全一致（无残留）；`<root>/.locks/msb-images/` 下无任何 `build-*` 目录与 `.json` 成功索引；手工复核 `docker image ls | grep agentflow-msb` 输出为空。节点原有的普通 Docker 镜像（nginx、mysql、debian、agentflow-cache 等）均未被触碰。
  6. 真实进程组取消实测：`TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel`（真实 `procwatch` 运行 PATH 脚本模拟 build 进程并派生 `sleep 120` 子进程）在 caller ctx 取消后快速返回 `context.Canceled`，`sleep` 子进程进程组收到 SIGKILL（`/proc/<pid>/stat` 为 `Z` 或已退出），临时 `build-*` 目录清零。

### 受阻的实机独立验收项（明确不静默变通）

- **真实 `msb load` 成功导入、导入后清理即时性与运行时独立解析复核（AC-05 实机正向闭环）**：受阻。原因：本节点 mount namespace 中 `/` 属主触发 msb 存储根保护（`catalog ancestor / permits path substitution`），非网络或代码问题；本节点未长期保留任何 Docker 中间镜像或 tar 作为变通。
- **三类平台（Linux x86_64、Linux ARM64、原生 Apple Silicon macOS）完整构建+导入实测（AC-03、AC-06 实机 ARM64）**：受阻。当前仅有 Linux x86_64 环境且其 msb 存储根受限；Linux ARM64 与 macOS Apple Silicon 实机未提供。
- **实机跨机器（AC-11）、对话与 LOOP 实机交叉复用（AC-08）、实机三入口三类故障对比与对话「停止」/`/api/runs/:id/cancel` 导入中大镜像终止（AC-15～19 实机全链路）**：受阻，原因同上（msb 存储根受限 + FR-006/FR-008 未合入）。
- **`msb image list`/`image inspect` 真实 JSON 字段 fixture 校准**：受阻（`msb image list` 无法运行到输出 JSON 阶段）；代码已实现宽松多字段解析与单测容错用例（`TestParseMSBImageListRefsVariants`、`TestMicrosandboxVerifierListAndInspectContract`），需在正常 msb 部署机器上补采真实 JSON fixture 校准。

---

## 依赖缺口与联合验收清单（单列待验证，不用镜像准备成功替代 VM 启动验证）

1. **FR-006（未合入 `origin/dev` = `9ff24981`）**：
   - 缺口：统一 Microsandbox 驱动准入、容量名额排队与启动交接尚未进入 `dev`。
   - 本需求处理：不重复实现准入/队列；按 D9 挂接在环境新建边界之前，预留 FR-006 合入后核对点。
   - 待联合验证：AC-01「FR-006 准入通过且取得所需名额之后才触发构建/导入」端到端时序，以及准入拒绝/等待名额期间跨项目与跨机器隔离时 0 次构建/导入。合入后需核对挂接点仍在 FR-006 名额授予之后、`AcquireRunIn`/`OpenRemoteSandbox`（或 FR-006 VM 交接）之前。
2. **FR-008 与 FR-012（未合入）**：
   - 缺口：`createDriverSandbox` 对 `microsandbox` 保持 fail-closed，虚拟机工厂与 VM 内执行衔接未实现。
   - 本需求处理：严格保持 fail-closed，绝不降级到 Docker/Native/本地进程；仅交付已验证的 `ImageRef`（`agentflow-msb-img-<key32>:latest`）准备结果。
   - 待联合验证（单列）：对话与 LOOP 分别使用该 `ImageRef` 创建虚拟机（FR-008），并在虚拟机内核对工具可执行及 Dockerfile `COPY` 的上下文文件相对路径与内容正确（FR-012）；以及失败/架构不兼容时不启动任何虚拟机。**镜像准备成功不等于虚拟机启动验证通过。**
   - **给 FR-008 的关键衔接约束（安全红线提醒）**：实测 `msb run` 的 `--pull` 默认是 `if-missing`（另有 `always`/`never`）。FR-008 创建虚拟机时必须显式使用 `msb run --pull never`（或等价保证本地目标缺失时立即报错而不外拉），否则本地目标意外缺失时 `msb run` 默认会去外部 registry 拉取，违背「本机目标独立解析、无需外部仓库中转」边界。
3. **FR-016 长期回收边界**：FR-007 只长期保留经验证的 `agentflow-msb-img-<key32>:latest` 目标镜像（tag 前缀 `agentflow-msb-img-` 即受管标识，全部位于各执行机器本地 msb 运行时；`<root>/.locks/msb-images/` 仅存放 `<key32>.lock` flock 文件与构建期间的 `build-<32hex>/` 临时目录，**不写 JSON 账本**）。长期回收失去引用的受管目标（按 `agentflow-msb-img-` 精确前缀经 `msb image list` 枚举并核对非在用实例引用）、进程异常中断遗留的 `agentflow-msb-tmp-` Docker 中间 tag（按该精确前缀经 `docker image ls` 枚举）与 `<root>/.locks/msb-images/build-<32hex>` 目录（按 `^build-[0-9a-f]{32}$` 精确目录名识别）归 FR-016，且必须沿用本实现的精确前缀/目录约束与不带 `-f` 原则。本需求不做长期 GC 调度。
4. **三类实机环境提供**：建议由测试验证负责人在正常非受限挂载的 Linux amd64、Linux arm64、macOS Apple Silicon 机器上重跑 `RUN_REAL_DOCKER_CHECK=1 go test ./internal/runtime -run TestRealDockerBuildAndMSBLoadCleanupProbe -v` 并补全三平台矩阵证据。

---

### 代码变更

> 仓库内变更全部位于 `LoopForge/`，共 5 次提交（`90bd58f` 初版 + `61765a8` 首轮审查修复 + `7659ac7` 门禁返工 + `ee6e0e5` 第二轮复审 TDD 修复 + `914f070c` 第三轮独立评审 F-1/F-3～F-6 修复）。LOOP 报告类产物放在工作区根目录（`docs/spec/implementation.md` 与根目录 `implementation.md`），不混入仓库提交。

| 模块 | 类型 | 文件 | 变更摘要 |
| --- | --- | --- | --- |
| Domain | 修改 | `internal/domain/runner_workspace.go` | `WorkspaceImageBuildProgress` 增可选 `Tool`；新增 `RunnerWorkspaceOperationPrepareImage`（纳入 `IsCancelableRunnerWorkspaceOperation`）与 `WorkspaceErrorImagePrepare` |
| Domain | 修改 | `internal/domain/runner.go` | 新增 `RunnerVersionMicrosandboxImagePrep = "0.15.0"` 与 `Runner.SupportsMicrosandboxImagePrep()`（`RunnerVersionMicrosandbox` 保持 `0.14.0`） |
| Runtime — 公共内核抽取 | 修改 | `internal/runtime/sandbox_docker.go` | 抽取 `writeDockerfileContextFile` 与公共构建 `buildDockerImageWithContext`（未导出 `buildRecipeOptions`）；新增 `writeMicrosandboxBuildContext`；`ensureDockerImage` 行为不变 |
| Runtime — 转换接口与转换器 | 新增 | `internal/runtime/sandbox_image_converter.go` | `ImagePrepareRequest/Result`（含 `TaskControl` 取消通道）、包内未导出 `microsandboxImageConverter.convert`（arch 校验/导出/导入/验证/单一归属即时清理/独立复核）、`cleanupMSBIntermediates` 唯一中间清理 helper、本地 msb list/inspect 验证器、`MicrosandboxImageError`、脱敏与 env 白名单、`imageCommandRunner` 真实实现 |
| Runtime — 目标准备器 | 新增 | `internal/runtime/sandbox_microsandbox_image.go` | 平台映射、`MicrosandboxTargetSpec` 配方 key/ref、listener 广播与单飞、`flock` 二次缓存检查、最后等待者取消清理、`buildAndConvert`/`buildMSBIntermediate` 构建与转换清理所有权移交（无 JSON 索引写入）；第三轮：`Prepare` 加入前在 `emitMu→p.mu` 下复查 `entry.cancelled` 防止继承已取消共享任务（F-3），删除 `buildAndConvert` 重复构建开始广播（F-4） |
| Runtime — Manager 挂载 | 修改 | `internal/runtime/sandbox_manager.go` | `Manager` 懒加载持有绑定 `m.root` 的 preparer，暴露 `PrepareMicrosandboxImage`；`createDriverSandbox` 未改 |
| Runner | 修改 / 新增 | `internal/runner/daemon.go`、`internal/runner/exec.go`、`internal/runner/run_sandbox.go`、`internal/runner/workspace.go`、`internal/runner/workspace_preparation.go`、`internal/runner/microsandbox_image.go`（新增） | `runnerVersion` 升至 `0.15.0`；`execResult.omitExitCode`（`daemon.go` 内联判断省略重复 exit code）；`acquireTaskSandbox` 新建分支兜底准备并传 `taskControl`；`prepare_image` 早分发不 checkout/不占 gate；`sandboxAcquireErrorResult` 取消/错误映射；单一 `prepareMicrosandboxImageFn` 懒加载；`prepareRunnerWorkspace` 镜像失败返回结构化 `Code`/`stage` payload 与取消 Code |
| Engine | 修改 / 新增 | `internal/engine/microsandbox_image.go`（新增）、`internal/engine/workspace_checkpoint_transport.go`、`internal/engine/workspace_preparation.go`、`internal/engine/run_environment.go`、`internal/engine/conversation_workspace.go`、`internal/engine/node_execute.go` | `prepare_image` 传输白名单与 `interactive` 放行；本机环境缓存未命中 `AcquireRunIn` 前准备；远端 LOOP 节点环境前 `prepare_image`；远端对话复用单一 `Prepare` RPC 桥接进度到 run events/`e.observe` 与既有 observer（chat `session.Notify`）；`requestWorkspacePrepareRPC` 在凭 `Code=WorkspaceErrorImagePrepare` 确认镜像失败但零进度时按 payload `stage` 补发精确 `.failed` run 事件 |
| HTTP API | 修改 | `internal/httpapi/assistant_workspace_build.go`、`internal/httpapi/assistant_process.go`、`internal/httpapi/assistant_run_view.go` | `withAssistantDockerBuildProgress` 支持 `update.Tool`；`ConversationCLI` RPC ctx 挂构建进度 observer；`workspacePreparationStages` 增 `msb_build`/`msb_import` |
| chatbot | 修改 | `chatbot/src/activity.js` | `activityFace` 增 `workspace_image_prepare` 映射，复用现有 `ActivityTrace` 与 `activityTarget` detail 展示，无新组件/样式/编号/百分比 |

### 测试情况

测试文件清单（新增测试文件与覆盖行为）：

| 测试文件 | 覆盖行为 | 变更 |
| --- | --- | --- |
| `internal/domain/microsandbox_image_prep_test.go` | `Tool` JSON 兼容、`prepare_image` 可取消与常量、`SupportsMicrosandboxImagePrep` 版本/OS/arch 矩阵与 `0.14.0` 不变 | 新增 |
| `internal/runtime/sandbox_image_converter_test.go` | 平台映射、key 哈希与变异/无歧义、`MicrosandboxImageError` 模板与 unwrap、脱敏与 env 白名单；转换成功即时清理与顺序、arch 拒绝、load 失败清半成品、清理异常不报成功、list/inspect 契约；Docker 分支生产 `imageCache.acquire` 返回预置原引用（`TestDockerBranchAcquireReturnsOriginalPresetReferenceAC21`）；msb arch 文本归一；成功与失败路径 `docker image rm` 严格一次及清理失败保留已验证目标 | 新增 |
| `internal/runtime/sandbox_microsandbox_image_test.go` | 冻结配方与工作区隔离、路径/driver 校验、不用 Docker 预置/缓存、正反向缓存复用与 AC-12 失效、5 类配方变异与 spec 回退、跨机/跨架构隔离、16 并发单飞、8 并发共享失败扇出与重试、A/B 单独取消、构建中最后取消（ctx/taskControl）、导入 save/load 取消与成功后取消保护、AC-22 四场景多标签/脏工作区隔离、蜜罐/env/日志脱敏、真实 `procwatch` 进程组杀死与临时目录清理、三类失败阶段与恢复重建、命中只报复用 | 新增 |
| `internal/runtime/sandbox_msb_extra_test.go` | 跨 preparer 实例 flock 去重、清理失败不误报成功、独立解析失败重建、成功不写旁路 JSON 索引且无 `.tmp-` 残留与蜜罐安全（`TestMSBPreparerSuccessWritesNoSidecarIndexAndNoHoneypotLeak`）、list JSON 多形态容错 | 新增 |
| `internal/runtime/sandbox_msb_real_docker_test.go` | opt-in 真实 Docker `FROM scratch` 构建 + 真实 `msb load`（受限环境失败）+ 真实中间 tag/目录即时清理探针（默认 skip） | 新增 |
| `internal/runtime/msb_review_fix_test.go` | 审查修复：初始 list 失败绝不删归属未确认目标；per-listener 并发重叠与返回后零回调；门禁返工新增 `TestMSBPreparerNeverFailsOrWritesSidecarIndex` 与复审修复 `TestMSBConverterInspectFailureReportsImportStageAndReason`；第三轮新增 F-3 加入者跳过已取消共享任务竞态测试与 F-4 单次构建开始进度测试 | 修改（累计新增后追加） |
| `internal/runner/microsandbox_image_test.go` | `prepare_image` 无 checkout/无需目录/冻结配方优先、错误 code 与取消 code、同 run 并发不互斥；`acquireTaskSandbox` 触发点（非 msb 0 次、预置运行沙箱复用 0 次、新建前准备且失败不开沙箱且成功后才到 `OpenRemoteSandbox` 失败关闭、taskControl 取消，不依赖全局函数补丁）；`ExitCode` 省略与取消状态映射；单一懒加载 `prepareMicrosandboxImage` 经 PATH 假 `msb` 验证真实缓存命中与配方校验；`Prepare` RPC 镜像失败/取消结构化 Code 与 stage payload | 新增 |
| `internal/runner/msb_review_fix_test.go` | `prepare_image` 结构化失败 `Payload` 携带 `stage` | 新增 |
| `internal/runner/microsandbox_test.go` | 既有断言更新为 `runnerVersion == 0.15.0` 且 `RunnerVersionMicrosandbox == 0.14.0` | 修改 |
| `internal/engine/microsandbox_image_test.go` | 远端 `prepare_image` 阶段事件/复用只报复用/0.15.0 Runner 门控/非 msb 跳过；三阶段失败精确文案与 run event 一致、transport 白名单与持久化冻结 spec；hermetic 真实子进程 CLI 本机准备/复用/`runEnvs` 复用 0 构建/导入失败不开容器；AC-20 冻结与新 run 分离；Docker 进度不进 msb 事件 | 新增 |
| `internal/engine/msb_review_fix_test.go` | 桥转发既有 chat observer；远端对话单 `Prepare` RPC 进度与事件桥；构建前失败记 `msb_build.failed`；远端 payload stage 生效；`Prepare` RPC 零进度凭 Code/stage 补发 1 次 `msb_build.failed` 且普通 git 失败不误发；第三轮新增 F-1 镜像完成后非镜像失败不发 `.failed`、进行中无 Code 失败精确发对应阶段失败、F-6 回退 `prepare_image` 进度事件桥接测试 | 修改（累计新增后追加） |
| `internal/engine/msb_fake_cli_test.go` | hermetic Python 假 `docker`/`msb`（flock JSON 状态库）测试夹具 | 新增 |
| `internal/httpapi/assistant_microsandbox_image_test.go` | `withAssistantDockerBuildProgress` 的 `Tool` 透传与 Docker 默认；`workspacePreparationProblems` 两阶段展示/300 runes 内 `(exit N)` 保留/重试清理失败状态 | 新增 |
| `chatbot/tests/activity.test.mjs` | `workspace_image_prepare` face 文案与 `activityTarget` detail 展示；Docker 标签不变 | 修改 |

实际执行的验证命令与真实结果（无 `pipefail` 陷阱：全量均写日志直接记录退出码）：

| 验证命令（工作目录 `LoopForge/`） | 结果 | 说明 |
| --- | --- | --- |
| `go test ./internal/domain -count=1` | **通过**（exit 0） | domain 全包 |
| `go test ./internal/runtime -run 'Docker\|Image\|Sandbox' -count=1` | **通过**（exit 0，9.73s） | 公共抽取后 Docker 既有回归 |
| `go test ./internal/runtime -run 'TestMSB\|TestMicrosandbox\|TestDockerTargetConverter\|TestRedactMicrosandbox' -count=20 -timeout=180s` | **通过**（exit 0） | Microsandbox 核心 20 轮压测零失败 |
| `RUN_REAL_DOCKER_CHECK=1 go test ./internal/runtime -run TestRealDockerBuildAndMSBLoadCleanupProbe -count=1 -v` | **通过**（exit 0） | 真实 Docker 构建+真实 msb load 失败+真实即时清理实测（上文详录） |
| `go test ./internal/runner/... -count=1` | **失败（仅基线预置 1 项）** | 唯一失败 `TestRunnerStartsPanelBrowserInRunSandbox`（Chromium 不可用），已在干净 `9ff24981` stash 后单独复现同样失败 |
| `go test -p=3 ./internal/domain ./internal/runtime ./internal/runner ./internal/engine ./internal/httpapi -count=1 -timeout=10m`（审查修复后最终跑） | **失败项严格等于已证实基线失败集，零新增失败** | `domain` 通过；`runtime` 失败 6 项（`TestRestoreProjectAgentGitIndex*` 3 项、`TestProjectAgentGitIndex*` 2 项、`TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden`）；`runner` 失败 1 项（Chromium）；`engine` 失败 1 项（`TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`）；`httpapi` 失败 2 项（`TestMainBotBrowserStartsAndDrivesRunBrowser`、`TestBrowserStreamPushesFramesAndRunsCommands`）。全部 10 个去重测试项均通过 `git stash -u` 在干净 `9ff24981` 上逐个运行复现同样失败（git 2.56.1 index.lock 行为差异、bwrap 路径差异、Chromium 不可用） |
| `GOCACHE=<默认> go test -p=16 ./... -count=1 -timeout=4m`（对应 `make test`） | **基线环境失败 + `httpapi` 4m 超时截断** | 除上述基线失败项及 `internal/gitwork` 的 `TestCIncludesOutputOnFailure`、`TestDefaultWorkBranchMayStillBeCreated`（也已在基线复现失败）外，其余包（含 `web`、`cmd/...`）均 `ok`；`httpapi` 正常需 ~269s 超 240s 故在 `-timeout=4m` 下于 240.46s 超时（改用 `-timeout=10m` 完整跑完且无超时 panic），已证实。 |
| `make test` / `make coverage-go` 原命令 | **未执行（环境无 `make`）** | `make: 未找到命令`；直接执行其 Makefile 内对应 shell 命令 |
| `CGO_ENABLED=1 go test -race ./internal/runtime ...` | **未执行成功（环境受阻）** | 宿主无 `gcc`/`clang`，cgo 编译报 `cgo: C compiler "gcc" not found`；如实标记 `-race` 受阻 |
| `go vet ./internal/domain ./internal/runtime ./internal/runner ./internal/engine ./internal/httpapi` | **通过**（exit 0） | 含审查修复后代码 |
| `go test ./internal/runtime -run 'TestMSB\|TestMicrosandbox\|TestDockerBranchAcquire\|TestRedactMicrosandbox' -count=20 -timeout=240s`（门禁返工与复审修复后最终代码） | **通过**（exit 0，12.4s） | 含新单次清理计数断言、无索引断言与 inspect 失败阶段断言，20 轮并发压测零失败 |
| `RUN_REAL_DOCKER_CHECK=1 go test ./internal/runtime -run 'TestRealDockerBuildAndMSBLoadCleanupProbe\|TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel' -count=1 -v -timeout=180s`（最终代码） | **通过**（exit 0） | 真实 `docker build` 成功（~0.94s）、真实 `msb load` 失败（存储根 `/` 受限，exit 1，单次 `(exit 1)`）、真实临时 tag/目录清理后 `docker image ls` 无 `agentflow-msb-*` 残留；真实 `procwatch` 进程组 SIGKILL 与清理通过 |
| `go test ./internal/domain ./internal/runtime ./internal/runner ./internal/engine ./internal/httpapi -count=1 -p=3 -timeout=10m`（最终代码 `ee6e0e5` 不缓存全量跑） | **失败项严格等于已证实基线集**：`domain` 通过，四包失败项严格等于 10 个已证实基线项，`EXIT_CODE=1`，**零新增失败、零超时 panic** | 逐项：`runtime` 6 项（`TestRestoreProjectAgentGitIndexKeepsAlternatePathLock`/`RemovesStaleIndexLock`/`KeepsLiveIndexLock`、`TestProjectAgentGitIndexWaitsForBriefLiveLock`/`LockWaitStopsOnCancel`、`TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden`，74.3s）；`runner` 仅 1 项 `TestRunnerStartsPanelBrowserInRunSandbox`（103.4s）；`engine` 仅 1 项 `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`（126.4s）；`httpapi` 2 项 `TestMainBotBrowserStartsAndDrivesRunBrowser`/`TestBrowserStreamPushesFramesAndRunsCommands`（267.96s，日志报错均为 Chromium 不可用）。其中前 8 项（runtime 6 + runner 1 + engine 1）本轮另建干净 `9ff2498` detached worktree 逐个复现 `EXIT=1`；httpapi 2 项浏览器测试上一轮已在干净 `9ff2498` 复现且本轮日志明确为 Chromium 不可用 |
| `npm --prefix chatbot test` | **通过**（exit 0） | 首次并行全量出现 `activity-trace-groups.test.jsx` 1 个 React `act` 时序失败，单文件复跑通过；第二次全量完整运行 **67 个测试文件 / 715 个测试全部通过（exit 0）** |
| `bash scripts/coverage-go.sh`（全仓覆盖率门禁） | 见下方覆盖率说明 | 直接运行脚本会因预置基线测试失败（`go test` 非零）在计算百分比前退出；改用先生成全仓 `-coverpkg=agentflow/internal/...` profile 再传 `--profile` 计算总覆盖率（`scripts/coverage-go.sh` 原生支持 `--profile`） |
| 新增核心文件自身覆盖率（聚焦测试测量） | 全仓插桩 profile 跨包合并口径：`sandbox_image_converter.go` **82.23%**（310/377）、`sandbox_microsandbox_image.go` **88.34%**（250/283）、`internal/runner/microsandbox_image.go` **90.62%**（29/32）、`internal/engine/microsandbox_image.go` **85.71%**（138/161） | 审查基线提交全包覆盖率：converter 79.4%、preparer 85.6%、engine 新文件 84.1%、runner 新文件补测试后提升 |

**全仓插桩覆盖率测量结果（审查修复后提交 `61765a8`）**：

- 执行命令：`go test -p=4 -covermode=set -coverpkg=agentflow/internal/... -coverprofile=/tmp/full-cov.out -count=1 -timeout=10m ./...`（`COV_TEST_EXIT=1`，仅因上述已在基线复现的预置失败测试非零，非编译失败或超时）；随后 `bash scripts/coverage-go.sh --profile /tmp/full-cov.out`（`scripts/coverage-go.sh` 原生支持 `--profile` 跳过测试执行直接对 profile 计算）。
- **结果：`total 113831 stmts, covered 97206, cover 85.3950%`，`SCRIPT_EXIT=0`（`coverage-go.sh` 无 `--min` 默认时不强制失败，但数值高于 Makefile `--min 85` 门禁 85.00% 与 `scripts/coverage-go.min` 的 84.8%）。** `internal/runtime` 包级 82.1%（含大量仅被实机/浏览器调用路径）、`internal/runner` 包级 83.7%。
- 说明：直接执行 `make coverage-go`（即脚本内部不带 `--profile` 跑 `go test`）在本节点环境会因预置基线测试失败（git 2.56.1/Chromium/bwrap）在 `go test` 退出码非零处提前 `exit 1`，无法产出百分比；以上 85.3950% 来自同一合并规则（按块去重、跨包取并集、剔除 `cmd`/`deploy`）计算。
- **最终提交 `ee6e0e5` 更新说明**：`7659ac7`/`ee6e0e5` 为删除死代码 + 定向补测（仓库净代码减少并新增回归测试）。本轮未重跑全仓 `-coverpkg=agentflow/internal/...` profile（上方 85.3950% 明确标注为 `61765a8` 实测原值，不冒充最终提交重测值）；按包级插桩对最终代码核心新增文件的实测 statement 覆盖率为：`sandbox_image_converter.go` **81.47%**（299/367，runtime 全包测试）、`sandbox_microsandbox_image.go` **90.36%**（225/249，runtime 全包测试）、`internal/runner/microsandbox_image.go` **96.77%**（30/31，runner 定向测试）。

### 功能影响范围

#### 直接变更的功能

- **Microsandbox 本地目标镜像准备与转换（新增）**：`MicrosandboxImagePreparer` + 包内 `microsandboxImageConverter` 按冻结配方在本机执行 `docker build --platform` → 架构核对（inspect 自身失败归 import 阶段保留真实原因/退出码，只有真实 arch 不符报 `Stage=arch`） → `docker save` → `msb load` → 本地验证 → 立即清理 Docker 中间产物 → 独立解析复核 → 以受管 tag 前缀 `agentflow-msb-img-` 交付与供后续实时 msb 查询复用（不写任何旁路 JSON 账本）；失败/最后取消按单一归属执行一次清理。验证：上述 runtime 模拟测试与真实 Docker/受限 msb 实测通过；真实 msb 正向导入受环境存储根校验限制标受阻。
- **同机目标缓存与并发合并（新增）**：以实时 msb 本地库为准命中缓存，进程内单飞 + 跨进程 flock 二次检查合并构建/导入；单独取消不影响他人，最后等待者取消终止子进程组并清理。验证：并发/单飞/flock/单独与最后取消模拟测试与真实进程组终止测试通过。
- **Runner `prepare_image` 内部操作与沙箱新建前兜底（新增内部协议操作，无新公网路由）**：Runner 支持经既有 WS 通道执行 `prepare_image`（可随调用方取消、流式回传 `image_progress`），并在 `acquireTaskSandbox` 新建沙箱前对 microsandbox 兜底准备；任务失败/取消 `CompleteRequest` 不伪造 exit code。Runner 版本升至 `0.15.0`（`RunnerVersionMicrosandbox` 不变）。验证：runner 定向测试全通过，全包测试无新增失败。
- **对话与 LOOP 进度/事件/错误展示**：对话 `session.Notify` 工具项使用 `workspace_image_prepare` 标签与阶段 detail，失败面板 `msb_build`/`msb_import` 展示与节点错误一致的 `MicrosandboxImageError.Error()`；远端 LOOP 写 `workspace.msb_*` run events 与 `sandbox.image.*` telemetry。验证：HTTP/engine/chatbot 测试通过；实机 VM 端到端受 FR-008/FR-012 未合入限制待联验。

#### 可能受影响的关联功能

- **Docker 沙箱镜像缓存与构建进度**：共享了抽取后的 `writeDockerfileContextFile` 与 `WorkspaceImageBuildProgress` 结构（新增可选 `omitempty` 字段）。验证：Docker 定向测试与全包 Docker 测试（含真实 Docker 构建/缓存/retag）全部通过；旧 Runner/控制面对未知 JSON 字段忽略，向后兼容。
- **LOOP 任务完成状态与 `CompleteRequest.ExitCode` 回填**：`executeTask` 原内联条件增 `&& !result.omitExitCode`（仅对 `omitExitCode=true` 省略，其他路径逻辑完全等价），`executeTerminal`/`executeInvocation` 在沙箱获取失败分支对取消返回 `RunnerTaskCanceled`（原先一律 `Failed`）。对普通非镜像获取失败保持原消息与 `ExitCode` 行为（有单测锁定）；对 LOOP 任务在沙箱准备期被取消（非仅本需求）原先误标失败现改为取消态，符合语义。验证：runner 全包测试无新增失败。
- **对话原生进程 RPC（`ConversationCLI`）**：`assistant_process.go` 在发送 RPC 前为 ctx 挂上 `withAssistantDockerBuildProgress`，使原生进程准备沙箱时的构建进度可流回对话（对 Docker 原有构建进度同样生效，`Tool` 空仍显示 Docker 工具项；这是正向修复既有原生进程进度断点，但会改变原生进程 Docker 首次构建时对话多出构建进度提示的可观察行为）。验证：`httpapi` 全包测试无新增失败。
- **沙箱工作区准备与对话打开远端路径**：`remoteWorkspacePreparation(Prepare)` 与 `materializeRunnerConversationWorkspace` 在 microsandbox 驱动下给 `Prepare` 的 `requestWorkspaceCheckpoint` 挂上进度观察桥（写 `workspace.msb_*` run events 并转发原 observer）；非 microsandbox 驱动走原函数零变化。Runner `prepareRunnerWorkspace` 仅对镜像错误返回 `Code=workspace_image_prepare`+`stage` payload（409）与对取消返回 `Code=checkout_canceled`（409，与紧随其后的 checkout 取消映射一致）；`runnerWorkspaceBusy` 因 `Code` 非空恒判 false 不会误判忙碌，`runnerWorkspaceResponseError` 对 `workspace_image_prepare` 走默认返回原始 `Error()` 文案。已知边界：Worker→API 分离部署的 HTTP POST 工作区转发为单次 JSON（非流式，既有 Docker 构建进度同样如此），该 HTTP 跳不实时回传中间步骤流，但镜像失败原因/退出码与 `.failed` run 事件已保证完整。验证：runner/engine 全包测试无新增失败。
