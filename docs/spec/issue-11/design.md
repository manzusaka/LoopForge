# Design: FR-007 从内嵌 Dockerfile 本地构建导入 Microsandbox 镜像

## Context

### 需求与范围依据

- 需求来源：`docs/spec/requirement.md`（SPEC v0.1，sha256 与冻结输入 `d8147d7792e69bc77bf84683067bd808b9bd02111a6dd0845ab1f701185ca857` 一致）及 Q1～Q13 澄清结论。需求文档已包含图 1～图 3 的已确认流程图；本设计在「方案概览」中同时保留原确认文本流程图与对应 Mermaid 图，保证流程图随需求/设计一并评审与交付。
- 业务定位：对话（`workbench_workspace_open`、对话复用 `/api/assistant/tasks`）或 LOOP（`/api/runs`、`/api/issues/:id/dispatch`）在通过准入、确定执行机器并获得所需名额后，需要新建或恢复 Microsandbox 环境且无可复用运行环境时，在执行机器本地按冻结配方准备 Microsandbox 目标镜像；目标镜像引用最终交由 FR-008、FR-012 创建虚拟机。

### 代码基线与依赖缺口核查（2026-12-31 实测）

- 已执行 `git fetch origin dev`，最新远端基线 `origin/dev` 为 `9ff24981dee8b2102c702ec2894b968005d99218`；当前工作分支 `feature/requirement-11-20261231-1538` 与该基线一致，工作区干净。
- **FR-006 未合入**：`origin/dev` 尚无统一 Microsandbox 驱动准入、容量名额排队与启动交接实现。代码中明确留有后续接入标记：
  - `internal/engine/cloud_pool.go:278`（Microsandbox 机器兼容匹配与就绪准入交 FR-006）；
  - `internal/engine/runner_auto_assign.go:127-130`（候选可达性不按 native 过滤 Microsandbox，准入交 FR-006）；
  - `internal/engine/sop_sandbox.go:64-76`（选型只看资产有效性与非特权，目标机器就绪与兼容交 FR-006）。
  - 已有容量/名额机制：平台池或自动分配按 bucket 通过 `TryAdmitRunOnCandidate` 准入（`runner_auto_assign.go:253`），远端任务由 Runner 按自身容量领取（leased）后执行。FR-007 不代实现 FR-006 的统一 Microsandbox 准入/队列，只把准备动作绑定在「现有环境创建边界之前、环境已可复用时跳过」的位置，并预留 FR-006 合入后的挂接契约。
- **FR-008 未合入（Microsandbox 沙箱工厂缺失）**：
  - `internal/runtime/sandbox_manager.go:536-549` 的 `createDriverSandbox` 没有 `microsandbox` 分支，显式返回 `unsupported ... driver "microsandbox"`；
  - `internal/runtime/sandbox_driver_ctor_test.go:85` 的 `TestCreateDriverSandboxMicrosandboxNotImplemented` 断言该 fail-closed 行为；
  - `internal/engine/sop_sandbox_microsandbox_test.go:537` 注释说明运行时在 FR-007/008 前 fail closed。
  - 因此 FR-007 **不得**为打通链路而把 Microsandbox 映射到 Docker/Native/本地进程，也**不得**修改上述 fail-closed 契约（沙箱工厂归 FR-008）。虚拟机启动及 VM 内工具/文件内容核对属于与 FR-008、FR-012 的联合验收，当前基线标记为受阻/待验证。

### 现有可复用能力与约束

1. **执行位置双形态**：LOOP 与对话环境既可能跑在执行机器上的独立 Runner 守护进程（`internal/runner`），也可能跑在平台本机进程（`internal/engine` 调用 `internal/runtime.Manager`）。两条路径最终都落在同一执行机器本地调用 `docker` 与 `msb`；控制面不能替远端执行机器构建。
2. **Docker 构建与缓存（仅 Docker 驱动现有语义）**：
   - `internal/runtime/sandbox_docker.go:1379-1433` `ensureDockerImage`：查本地 tag、`lockDockerImage` 进程内串行、`legacyImage` retag 复用、`prepareDockerfileBuildContext` 落盘上下文、`procwatch.Run` 执行 `docker build` 并经 `WithDockerBuildProgress` 上报步骤。
   - `internal/runtime/sandbox_image_cache.go:56-100`：`dockerImageCacheKey` 对 `Content` 与排序后的 `Files` 做哈希，tag 前缀为 `agentflow-cache-<ns>-`；`acquire` 内有 `isolatedRuntimeImage`（`AGENTFLOW_ISOLATED_IMAGE` 预置镜像直通）、`effectiveIsolatedDockerfile`（内置配方改写）与 `legacyDockerImagePrefix`（`agentflow-img-`）兼容规则。
   - 这些 Docker 专属兼容规则**只能留在 Docker 分支**，Microsandbox 不得复用（AC-04、AC-21、Q5、Q11）。
3. **Runner 侧沙箱获取唯一汇聚点**：`internal/runner/run_sandbox.go:64-109` `Daemon.acquireTaskSandbox` 被以下四类入口共同调用：
   - LOOP 终端/脚本任务 `executeTerminal`（`internal/runner/daemon.go:1039`）与 Agent 节点 `executeInvocation`（`daemon.go:1124`），均经 `acquireExecutionTaskSandbox` → `acquireTaskSandbox`；
   - 对话/LOOP 工作区准备 `prepareRunnerWorkspace`（`internal/runner/workspace_preparation.go:98`）；
   - 对话原生进程环境工厂 `conversationProcess`（`internal/runner/conversation.go:97`）。
   其中共享沙箱分支在 `entry.sandbox != nil`（`run_sandbox.go:100`）时直接复用运行中沙箱，只有 `entry.sandbox == nil` 或非共享分支才调用 `OpenRemoteSandbox` 新建沙箱——天然对应图 1「可直接复用运行中的环境？是 → 继续使用原环境」。
4. **现有取消通道**：
   - LOOP 取消 `/api/runs/:id/cancel` → `Engine.Cancel`（`internal/engine/run_ops.go:52`）→ `RequestRunCancel`、`cancelRunnerTasksForRun`、`Interrupt`。Runner 收到 WS `task.control`（desiredState=cancel）写入 `d.controls[taskID]`（容量 1 的 channel），并由 `keepTaskLease` 续租感知取消（`internal/runner/task_lease.go:40` 取消 task ctx）。注意：在 `acquireTaskSandbox` 阶段尚无 `executeSandboxProcess` 循环消费 `taskControl` channel，且 lease 轮询间隔 `leaseRenewInterval = 30s`（`exec.go:28`），因此准备阶段需直接 select `d.taskControl(taskID)` 实现即时取消。
   - 对话取消：`RunnerWorkspaceOperationPrepare` 属于 `IsCancelableRunnerWorkspaceOperation`（`internal/domain/runner_workspace.go:205`），`CancelWithCaller()` 为 true，调用方 ctx 取消会通过 `workspace.cancel` 取消 Runner 端 `requestCtx`（`internal/runner/control.go:160-167,195-200`）；对话原生进程 `conversationProcess` 的 `factories[0](procCtx, root)`（`internal/runtime/conversation_process.go:640,655`）接收 `procCtx`，「停止」操作执行 `case "stop": proc.cancel()`（`conversation_process.go:355`）直接取消 `procCtx`。
5. **现有进度、错误与重试链路**：
   - 对话构建进度：`runtime.WithDockerBuildProgress`（`internal/runtime/docker_build_progress.go`）→ 远端经 `imageBuildProgress` / `workspace.image_progress` 跨 WS 透传（`internal/httpapi/runner_ws.go:314-333,367-374,779`、`internal/runner/control.go:224-230`），并支持交接进程 NDJSON 流式转发；控制面 `withAssistantDockerBuildProgress`（`internal/httpapi/assistant_workspace_build.go`）转成现有 `session.Notify` 工具进度事件。前端 `chatbot/src/activity.js:543` 对工具名 `workspace_docker_build` 硬编码显示「正在构建 Docker 镜像」，直接复用该工具名会把 Microsandbox 导入误标为 Docker 构建，需小幅泛化（见决策 7）。
   - 对话准备阶段错误面板：`internal/httpapi/assistant_run_view.go:417-459` `workspacePreparationStages` 解析 `workspace.<stage>.<started|progress|completed|failed>` run event。`strings.Cut(rest, ".")` 要求 stage key 不含 `.`；本设计新增 `msb_build` / `msb_import` 两个 key（不改动现有 `clone` / `image` / `preparation`）。
   - LOOP 远端任务事件：任务处于 `leased` 或 `running` 且由租约所属 Runner 上报时，服务端 `runnerTaskEventsIngest`（`internal/httpapi/runners.go:1438-1483`）即接受 `POST /api/runners/tasks/:id/events`；`bridgeRunnerEventsToSink`（`internal/engine/runner_dispatch.go:980-1010`）在等待任务期间把 `Type == "observation"` 事件桥接为 run telemetry/日志。
   - LOOP 失败消息：`runner_dispatch.go:383-401` 取 `final.Error` 并追加 `(exit N)` 后作为节点失败错误；`executeTask`（`internal/runner/daemon.go:868-871`）目前对所有 `Failed` 任务回填 `result.exitCode`（零值即 0，会产生误导性的 `(exit 0)`），本设计需消除该误判。取消状态须映射为 `domain.RunnerTaskCanceled` 才能保留取消结果（当前 `acquireExecutionTaskSandbox` 出错分支一律返回 `Failed`，见 `daemon.go:1041,1126`，需改为取消感知）。
   - 冻结配方与重试：LOOP 运行冻结在 `run.WorkflowSnapshot.SandboxSnapshot`（`internal/domain/workflow.go:230-233`），`workspaceSandboxProfile`（`internal/engine/workspace_preparation.go:16-43`）和 `runnerSandboxSpec`/`TrustedWorkspaceRequest` 均从持久化冻结快照构造 `RunnerSandboxSpec`；`RetryContext`（`internal/engine/run_ops.go:457`）沿用原 run 冻结快照，新 run 在启动时重新冻结最新有效资产。`RunnerSandbox` 会把 Dockerfile 正文/文件放在 `RunnerSandboxSpec.Dockerfile` 并清空 `Profile.Dockerfile`（`internal/domain/assets.go:384-387`），读取时需优先取 `spec.Dockerfile`、回退 `spec.Profile.Dockerfile`。

### 运行时能力探测（本节点实测，与正式验收证据分开）

本节点探测结果仅用于确定 CLI 命令面与暴露环境限制，**不作为 AC 在目标执行机器上的实测通过证据**：

- 本机存在 `msb`（符号链接至 `~/.microsandbox/bin/msb`），版本 `0.8.6`；`msb doctor` 输出 Linux x86_64、`Host setup is ready`（含 `/dev/kvm` 可读写、libkrunfw 存在）。Docker Server `29.10.2`（`linux/amd64`）可用。
- `msb --help` / 子命令 `--help` 实测确认的接口：
  - `msb load`：从 tar 导入镜像；`-i, --input <PATH>` 指定归档文件（省略则从 stdin 读）；`-t, --tag <REF>` 给首个导入镜像追加本地引用；`--materialize layered|flat|all`（省略时使用默认 materialize）。**只导入本地库，命令本身不要求外部镜像仓库中转**。
  - `msb image list --format json`：列出本地已缓存镜像；`-q` 只输出引用（本设计用 JSON 以保留引用元数据）。`msb image inspect <REFERENCE> --format json`：输出本地镜像详情。
  - 注意：`--local` / `--remote` 仅适用于 sandbox/volume/snapshot/context 检查命令，**不能**传给 `msb image list` / `msb image inspect`（实测会报 `error: --local/--remote apply only to ...`）。
  - `msb image remove <REFERENCES>...`：删除本地缓存镜像，`-f` 才会连使用中的沙箱一起强删（本设计**禁用 `-f`**）。
  - `msb run` 的 `--pull` 默认值为 `if-missing`（另有 `always` / `never`）：这意味着若交给 `msb run` 的镜像在本地缺失，运行时默认会尝试去 registry 拉取！FR-008 创建虚拟机时必须使用 `--pull never`（或由 FR-008 确认等价的不外拉保证），与本需求的「本机目标引用可独立解析、不经外部仓库中转」边界对齐，已写入接口契约与实施约束供 FR-008 衔接。
- 本环境限制（如实记录为受阻项）：在本节点 mount namespace 中实际执行 `msb image list --format json`、`msb load -i ... -t ...` 和 `msb image inspect ...` 均立即返回 `error: io error: catalog ancestor / permits path substitution; use a storage root protected from other accounts`（容器沙箱内 `/` 挂载属主为 `nobody` 且只读，触发 msb 存储根祖先安全校验）。因此未在本环境完成真实 `msb load` / 架构报错文本 / inspect JSON 字段名的实测；探测期间创建的临时 Docker 镜像与 `/tmp` 目录均已清理，`git status` 干净。真实导入、独立解析和三类平台验证必须在真实执行机器上执行并单独记录实测证据。

---

## 设计范围与关键决策

### 设计范围

**Goals:**

- 提供位于各驱动分支后的标准镜像转换接口（Q11）：Docker 分支直接返回现有 Docker 镜像引用（行为完全不变），Microsandbox 分支完成架构校验、本机 `msb` 导入、目标验证与即时清理，Native 分支跳过镜像流程。
- 按实例冻结的 Dockerfile 正文与全部上下文文件（相对路径 + 内容）在执行机器本地构建 `linux/amd64` 或 `linux/arm64` 镜像；不使用预置镜像、历史标签改写或普通 Docker 成品替代，可复用 Docker 底层构建层。
- 本机 Microsandbox 目标镜像缓存：同机、同目标架构、同冻结配方（文件列出顺序无关，资产名/说明/环境变量/配额无关）命中即跳过构建与导入；失效或缺失自动重建导入；跨机、跨架构不串用；长期只保留有效目标，受管标识供 FR-016 回收。
- 同机同目标并发共享一次构建与导入：支持跨对话与 LOOP 的加入、各自授权隔离、共享成功/失败扇出、单独取消不影响他人、最后等待者取消立即终止进程组并做与失败相同的清理、已登记目标不被后续取消删除。
- 沿用现有对话进度/错误区域、LOOP run 事件与节点输出、对话「停止」与 `/api/runs/:id/cancel`：如实展示「本地构建镜像」「导入 Microsandbox 镜像」及复用结果；失败给出一致的真实阶段、脱敏原因和退出码（如有）；不启动 VM、不降级切换驱动/机器/已有环境。
- 明确 FR-006（准入/名额后触发）与 FR-008/FR-012（用引用创建虚拟机并核对 VM 内行为）的接入边界与联合验证清单。

**Non-Goals:**

- 不实现 FR-006 的统一驱动准入、容量队列或机器兼容调度；不在保存资产、偏好、选型、预检、排队等名额阶段提前构建或导入（AC-01）。
- 不实现 FR-008 的 Microsandbox 沙箱工厂、`createDriverSandbox` 的 `microsandbox` 分支或虚拟机生命周期，不实现 FR-012 的 VM 内执行衔接；不改 `TestCreateDriverSandboxMicrosandboxNotImplemented` 的 fail-closed 约束。
- 不实现 FR-016 的长期垃圾回收策略与自动清理调度；只提供受管 tag 前缀、不重叠命名和本地账本索引供 FR-016 识别。
- 不长期保留 Docker 中间镜像或导出 tar；构建失败、导入失败、架构不兼容或最后等待者取消后不做「残留中间镜像补导入」。
- 不新增镜像管理页面、专门进度组件、模拟百分比、阶段强制编号、用户配置项或外部镜像中转服务；不修改 FR-005 选型、Docker 预置镜像/兼容/标签规则、Native 行为；无已上线能力移除。
- 不新增 SQL 数据表、迁移或 `repo.Open()` 自愈逻辑（遵守 `LoopForge/AGENTS.md`）。

### 关键决策

| 决策 | 理由与取舍 | 备选方案 | 风险与应对 |
| --- | --- | --- | --- |
| D1. 标准镜像准备与转换层放在 `internal/runtime`，公共构建内核 + 驱动分支 `ImageConverter`；执行位置严格在目标执行机器本机 | `engine`（本机执行）与 `runner`（远端执行机）都依赖 `internal/runtime`，而 `runtime` 不依赖二者，无循环依赖；`dockerImageCache`、`prepareDockerfileBuildContext`、`procwatch`、`WithDockerBuildProgress` 均在此包内，复用度最高。远端执行机的构建/导入全部发生在 Runner 进程所在主机，绝不在控制面执行 | 放在 `internal/engine` 由控制面构建后传给 Runner（违背「执行机器本地、无外部中转」且大镜像传输慢）；放在 `internal/runner`（本机引擎执行无法复用且 `runner` 反向依赖不便） | 若错误地在 engine 本机路径对远端 run 触发准备，会在控制面误构建：用 `defaultExecutionRunner(run) == ""` / `foreignWorkspaceBind` 显式守卫本机分支，远端只由 Runner 侧触发 |
| D2. Docker 分支通过适配器复用现有 `dockerImageCache.acquire`，不改 Docker 行为；Microsandbox 独立目标 tag 与独立缓存 | AC-21 要求预置镜像（`isolatedRuntimeImage`）、`effectiveIsolatedDockerfile` 改写、`legacyImage` retag、历史标签和缓存行为完全不变；让 Docker 分支转换器直接返回既有 `acquire` 产出的引用即可零风险满足「Docker 直接返回原引用」。Microsandbox 目标 tag 用 `agentflow-msb-img-<key32>:latest`（前缀不与 `agentflow-cache-`、`agentflow-img-`、`agentflow-tmp-` 重叠），中间 tag 用每次唯一的 `agentflow-msb-tmp-<rand32>:latest` | 让 Docker 也走「公共构建出临时 tag 再转换」，再为它保留缓存逻辑（会把临时清理和双 tag 逻辑侵入 Docker 热路径，回归风险高） | 提取公共构建内核时若改动 `ensureDockerImage` 行为会误伤 Docker：采用「保留原函数签名与默认参数，仅抽取纯构建步骤 helper，Docker 原路径逐行回归」并跑现有 Docker 测试与 AC-21 回归 |
| D3. 目标 key = `H("msb-image-v1", targetPlatform, Content 原文, 按路径排序的 Files 路径与内容)`（长度前缀编码 SHA-256，取前 32 hex）；目标平台固定为 `linux/amd64`（linux/amd64 主机）或 `linux/arm64`（linux/arm64 与 darwin/arm64 主机） | 正文与所有路径/内容参与哈希且 NUL/长度前缀定界，满足 AC-10（改正文、增删文件、改路径、改内容均不命中）；不含 `ID`/`Name`/环境变量/配额且 `Files` 先排序，满足 AC-09（名称、说明、env、配额、列出顺序不同仍复用）；原文不改写满足 AC-04；key 含目标平台且 tag 只存于本机 msb 库，满足 AC-03、AC-11（跨架构/跨机器不命中） | 复用 `dockerImageDigest`（8 字节摘要且不含目标平台，且其调用方默认套 `effectiveIsolatedDockerfile`）或把机器 ID 写入 key（tag 含机器 ID 不利于同机跨进程识别且平台已在 msb 本机库天然隔离） | Dockerfile `Content` 理论上可能含特殊分隔符，采用 `len:value` 长度前缀而非裸拼接消除歧义；碰撞概率 128 bit 可忽略 |
| D4. 目标缓存真源是本机 Microsandbox 运行时镜像库，不建中央/本地 SQL 表；`<root>/.locks/msb-images/` 只存 flock 与非权威 JSON 索引 | 中央 DB 记录会与本机 msb 实际镜像漂移（机器重装、手工删除、跨机不可见），违背 AC-11/AC-12 与 SSOT；每次命中都用 `msb image list --format json` 确认本地存在，必要时 `msb image inspect` 核对 arch。JSON 索引（`ref/platform/createdAt/managedBy`）只作 FR-016 与审计线索，缺失时可随时由 msb 实际状态重建，永不作为命中依据 | 新增 `sandbox_image_caches` DB 表记录 runner_id+digest（引入迁移、跨机清理与失效同步问题） | 本地 msb 镜像被外部删除导致索引过期：命中路径始终以实时 msb 查询为准，发现缺失只忽略/清理本平台索引文件（不删不明镜像），重新构建导入（AC-12） |
| D5. Microsandbox 公共构建：临时独立构建目录 + 原文上下文 + `docker build --platform <targetPlatform>`，不查 `dockerImageCache` 成品、不走预置/legacy retag，但允许 BuildKit 复用底层构建缓存层 | 满足 AC-02/AC-04（只含冻结正文与上下文相对路径文件、不套内置 Dockerfile 规则）与 Q1/Q5（共用构建代码、可复用底层构建层）。临时目录放在 `<root>/.locks/msb-images/build-<rand>/context`（0700）：既不在任何用户/对话工作区内（AC-09、AC-22 不动工作区与未提交修改），又避开 `Manager.removeMatching` 对 `<root>` 下非 `.locks` 目录的清扫（`sandbox_manager.go:338`）。上下文复用 `domain.ValidateSandboxBuildContext` / `ValidateRelativeFilePath` 和 `writeManagedFile`（基于安全 root 句柄与临时 inode rename 防路径逃逸/硬链接篡改） | 复用 `prepareDockerfileBuildContext` 直接写进某次调用的 workspace：多请求共享同一构建时工作区相互污染，且不同对话/LOOP 工作区生命周期不同 | 大上下文写盘失败或磁盘不足：在共享 worker 内统一报错为「本地构建镜像」阶段准备上下文失败并 `defer` 清理整个 `build-<rand>` 目录 |
| D6. Microsandbox 转换接口：导入前 `docker image inspect` 核对 arch（快速明确报错）+ `docker save -o` + `msb load -i <tar> -t <targetRef>` + 本地 list/inspect 验证 → 立即清理本次中间产物 → 再次独立解析验证 → 写索引并返回引用 | 先核对构建产物 `Os/Architecture` 是否等于目标平台，在导入前就拦截「ARM64 收到仅 amd64 镜像」（AC-06 停止后续导入/登记），并给出实际与目标架构；同时把 msb load/inspect 自身的架构错误归一为架构错误，满足「优先使用运行时已有可靠校验」的语义且不依赖单一未验证错误文本。用显式导出 tar 文件使 `docker save` 与 `msb load` 阶段边界清晰（导出被终止时绝不会进入 load），导出 tar 与上下文同在 `build-<rand>` 目录内一次删除 | `docker save <ref> \| msb load -t` 流式管道（少落一个 tar 文件，但管道两端取消/部分消费时导入半成品边界模糊，也不对应流程图中的「导出文件」清理项）；仅靠 msb load 自身报架构错（在 0.8.6 本环境未能实测其报错时机与文本） | 大镜像 tar 临时占盘：放本机运行时状态盘并监控失败清理；`msb image list` 是纯本地查询用于确认本地存在后再 `inspect`，避免 `inspect` 对缺失 ref 触发隐式远端 pull（在目标 msb 版本实测确认该行为，若 confirm `inspect` 只查本地也保持此顺序无副作用） |
| D7. 进程内按 `targetKey` 引用计数单飞 + 磁盘 `flock(LOCK_EX)` 跨进程互斥与锁内二次缓存检查；等待者各自 `ctx` 等待，最后等待者离开才取消共享 `sharedCtx` | 同一 Runner 进程内 LOOP 任务与对话请求天然共处一个进程（本机平台执行同理），进程内 map 即可合并大多数并发（AC-13）；flock 防止同机多个平台/Runner 进程并发首建同一目标。worker 运行在 `context.WithCancel(context.Background())` 派生的独立 ctx（不带首发起人的凭据/身份 ctx value），只接收显式注册的进度回调。每个等待者 `select` 自身 `ctx.Done()` 与 `taskControl` 取消信号（LOOP）和 `entry.done`，单独取消立即退出且不中断共享任务（AC-17）；仅当 `waiters` 归零才 `cancel(sharedCtx)`，触发 `procwatch` 的进程组杀死并进入统一清理（AC-18/19） | 直接用每个请求自己的 ctx 跑共享任务（发起人一取消就把其他人的构建杀掉，违背 AC-17）；只依赖 `lockDockerImage` 串行让后来者各自重建（失败或超时后会各自重建，不满足一次构建导入） | 清理命令绝不能使用已取消的 `sharedCtx` 或已退出的 `callerCtx`：清理统一使用 `context.WithTimeout(context.Background(), 2*time.Minute)` 有界新 ctx 执行，保证取消/失败后 `docker image rm` 与文件删除确实能跑完 |
| D8. 共享准备进度用「按等待者注册的广播回调表」扇出，不依赖单一 context value observer | `DockerBuildProgressObserver(ctx)` 是 ctx 单值回调：若共享 worker 只捕获发起人的 observer，后加入的请求收不到任何进度，且发起人取消后回调还会被其 ctx 取消逻辑屏蔽。每个等待者加入时在 entry 上注册自己的进度/阶段 sink 并分配 listener ID，退出（无论成功、失败、取消）都注销；worker 在每个真实阶段边界向当前仍在线的所有 listener 发送 `WorkspaceImageBuildProgress` / 阶段事件 | 只给发起人发进度或轮询共享状态（后者引入无依据模拟百分比或复杂轮询，违背 AC-15/NFR-004） | 慢 listener 阻塞构建：listener 约定只做非阻塞内存回调/带锁发送（现有 WS/NDJSON 发送链均有缓冲或非阻塞保护），worker 内加 `SerializeObserver`/互斥串行调用，注销与发送在同一小锁内完成避免发到已取消会话 |
| D9. 接入点放在「沙箱新建前」而非 HTTP handler 里：`runner` 侧放 `Daemon.acquireTaskSandbox` 的新建分支，`engine` 本机侧放 `acquireRunEnvironment` / `acquireConversationEnvironment` 的 `runEnvs` 未命中分支 | 四类入口（`workbench_workspace_open` 的 Prepare、`conversation_process` 工厂、`executeTerminal`、`executeInvocation`）全部汇聚到 `acquireTaskSandbox`，一处接入即覆盖对话/助手任务/LOOP 直接运行/需求派发，且 `entry.sandbox != nil` 直接复用原沙箱不触发准备（精确满足 AC-01 和图 1）。同时这些位置都在控制面准入与名额分配之后。保存/偏好/选型/预检/排队代码路径零改动 | 分别改 `runs.go` / `issues.go` / `assistant_tasks.go` / `workbench_workspace_open` 四个 HTTP handler（在准入/名额前就可能触发，且无法覆盖同机其他工作区准备入口） | `workbench_workspace_open` 准备期失败会走 `rollbackConversationWorkspaceBinding` 回滚绑定并返回一致错误（现有行为保留）；FR-006 合入后若其准入点位于 `acquireTaskSandbox` 之后或另设交接点，实施时须核对调用栈确保准备点仍在 FR-006 准入/名额之后（列入实施约束首查项） |
| D10. 进度与错误复用 `WorkspaceImageBuildProgress`（新增可选 `Tool` 字段）与 `observation` 任务事件，结构化 `MicrosandboxImageError` 统一各端文案；`execResult` 增加显式退出码标记且取消返回 `RunnerTaskCanceled` | 新增可选 JSON 字段对 WS/NDJSON/旧进程兼容（旧代码忽略未知字段）。Microsandbox 进度用 `Tool: "workspace_image_prepare"`，`Step` 为「本地构建镜像」「导入 Microsandbox 镜像」或复用提示，`chatbot/src/activity.js` 只为该 key 加一行 `face("workflow", "正在准备沙箱镜像", "已准备沙箱镜像", ...)` 文案映射（复用现有 `ActivityTrace` 组件与 `detail` 展示，不新增组件、不强制编号、无模拟百分比）。Docker 分支不带 `Tool`，继续走 `workspace_docker_build`，完全不显示导入/转换提示（AC-21）。远端 LOOP 准备期通过 `d.client.SendEvents` 发送 `observation` 事件（leased 即被接收并桥接进 run telemetry/logs），本机 LOOP 通过 `e.observe`/`AppendRunEvent` 写事件；失败时同一 `MicrosandboxImageError.Error()` 文本进入 `CompleteRequest.Error`（经 `final.Error` 展示于节点输出）和对话错误区域/run event（`workspace.msb_build.failed` / `workspace.msb_import.failed` 进入 `workspacePreparationProblems`） | 新建专用 Microsandbox 进度协议与前端面板（违背 Q6/AC-15）；在 `execResult` 上不改代码导致失败默认报 `(exit 0)` 或取消被记成失败 | `exitCode(err)` 对非 `exec.ExitError` 返回 `-1`：给 `execResult` 增加 `hasExitCode bool`（或 `*int` 语义），仅真实子进程退出码设置 `ExitCode` 指针，`MicrosandboxImageError` 内部自带 `ExitCode/HasExitCode` 统一格式化一次，避免重复追加 `(exit N)`；取消错误映射为 `RunnerTaskCanceled` 且不伪造 exit code |
| D11. 清理范围最小化：`docker image rm <本次随机 tag>`（不带 `-f`）、`msb image remove <本次新建且未登记的半成品 ref>`（不带 `-f`）、只删 `build-<rand>` 自有临时目录；严禁 prune 与强删 | 每次构建的 tag 含加密随机数且只属于本次 worker，即使构建中途失败被打上 tag，`docker image rm <tag>` 也只移除这一个 tag；多标签指向同一 image 时 Docker 只 untag 不删其他标签镜像，天然满足 AC-22。`msb image remove` 不带 `-f` 时若镜像正被沙箱使用会失败而不会被强删；且仅在能确认是本次新导入且尚未验证登记时才调用，对归属不明或原有镜像绝不动 | `docker rmi -f <imageID>` 或 `docker system prune`（会误删多标签镜像、用户镜像、普通 Docker 成品或构建缓存，明确违反 AC-22） | 清理命令本身失败：按 NFR-003 汇总 `cleanupErr`，记录/上报脱敏的清理异常告警（含残留 tag 名与脱敏原因），不误报「已清理」，不扩大删除范围、不重试强删；目标未通过全部验证时不登记。正常路径先完成清理再做 msb 独立解析复核并写索引 |

### 未决问题

| 问题 | 影响或阻塞项 | 决策方 | 状态 |
| --- | --- | --- | --- |
| 目标执行机器上 Microsandbox 运行时的生产准入版本（本节点实测为 `0.8.6`）下，`msb image list --format json` / `msb image inspect --format json` 的精确 JSON 结构、引用规范化写法（是否带 `:latest`）以及 `msb load` 对架构不兼容的具体报错行为 | 影响 `ImagePrepareResult` 验证器的 JSON 解析 fixture 与架构错误透传细节；不阻塞整体架构（list 确认本地存在 + 导入前 docker arch 强校验 + 宽松 JSON 字段提取已给出兜底方案），但真实导入、独立解析与架构报错文本必须以目标版本实测为准 | 全栈开发（实现期在真实执行机采集真实 JSON 作为单测 fixture）+ 测试验证 | 待实测确认（本节点沙箱内 `msb` 因 `/` 属主检查无法读写本地库，已标记环境受阻） |
| FR-006 统一 Microsandbox 准入、容量名额交接何时合入 `dev`（当前最新 `origin/dev` 仍为 `9ff24981`） | 阻塞「FR-006 准入通过且获得名额后才触发」及跨项目/跨机器准入隔离的端到端实测；不阻塞准备器、转换接口、缓存、并发与取消的单测/集成实现。实现阶段同步 `dev` 时须先复查其合入位置并校准挂接点（见 D9） | FR-006 负责人 / 平台维护者 | 阻塞对应联合验收项（AC-01 端到端准入时序、AC-03/AC-08/AC-11 跨机器准入联调），FR-007 本体可先行实现 |
| FR-008 Microsandbox 沙箱工厂与 FR-012 VM 内执行衔接尚未实现（`createDriverSandbox` 对 `microsandbox` 返回 unsupported） | 阻塞用交付的目标引用创建虚拟机、在 VM 内核对工具执行与 Dockerfile `COPY` 上下文文件内容；也阻塞「失败不启动 VM、不切换到其他环境」的全链路负向断言中 VM 侧部分（当前可通过「未调用 VM 工厂 mock」验证）。另需 FR-008 保证创建 VM 时 `msb run --pull never`（或等价不外拉），否则本地目标意外缺失时 `msb run` 默认 `if-missing` 会去 registry 拉取 | FR-008、FR-012 负责人 | 阻塞虚拟机联合验收（AC-05/AC-06/AC-16 与 VM 联动部分）；FR-007 保持 `createDriverSandbox` fail-closed 不变 |
| 三类真实执行机器（Linux x86_64、Linux ARM64、原生 Apple Silicon macOS）及运行时导入实测环境由谁提供 | AC-03、AC-05、AC-08、AC-11、AC-15～19、AC-22 的真实环境独立验收证据；缺少实机证据时必须按需求标记「受阻」，不得以模拟结果冒充实测 | 测试验证负责人 / 平台环境提供方 | 待环境确认（设计阶段仅有本节点 `msb 0.8.6` help/doctor 探测，非实机导入证据） |

---

## 方案概览

### 总体结构

FR-007 拆为三层职责（与现有 `engine` / `runner` → `runtime` → `domain` 依赖方向一致）：

1. **触发与适配层**（`internal/runner` 与 `internal/engine`）：
   - 识别 `driver == microsandbox`；Native 跳过，Docker 继续走原有路径。
   - 在「已有可复用沙箱/环境检查」之后、「调用 `OpenRemoteSandbox` / `AcquireRunIn` 创建新环境」之前调用镜像准备服务。
   - 把调用方已有的进度通道（对话 `session.Notify` 工具进度、run events、LOOP task events）绑定到本次等待者的进度监听器上；把取消信号（`callerCtx` + LOOP `taskControl` 取消）绑定到本次等待者。
2. **公共构建与并发协调层**（`internal/runtime`，Microsandbox 目标协调器）：
   - 计算目标平台与配方 key、目标引用 `agentflow-msb-img-<key32>:latest`。
   - 先查本机 msb 目标镜像是否有效命中；命中只发复用结果并立即返回。
   - 未命中则加入/创建 `targetKey` 对应的共享准备任务（引用计数 + 独立 `sharedCtx` + 进度广播表），共享 worker 内再取磁盘 flock 并二次检查缓存。
   - 真正构建时创建隔离临时构建目录与每次唯一的中间 Docker tag，调用公共构建 helper 执行 `docker build --platform ...`。
3. **驱动分支转换层**（`internal/runtime`，标准 `ImageConverter` 接口）：
   - Docker 分支转换器：适配现有 `dockerImageCache.acquire`，直接返回 Docker 镜像引用（不经 Microsandbox 临时 tag 与导入流程，保留全部 Docker 规则）。
   - Microsandbox 分支转换器：架构校验 → `docker save` → `msb load` → 本地验证 → 即时清理中间引用/导出文件/临时目录 → 运行时独立解析复核 → 写本地索引并返回目标引用；任何失败/取消走统一失败清理与脱敏错误构造。

### 已确认流程图（保留需求确认原文与 Mermaid 表达）

以下图 1～图 3 与 `docs/spec/requirement.md` 中人工确认的流程一致（满足「把流程图加到需求中」的补充要求；需求文件中原图保持原样未删改）。

#### 图 1　公共构建与各驱动分支转换（Q1、Q5、Q10、Q11）

原确认文本：

```text
通过 FR-006 准入，确定执行机器并获得所需名额
  ↓
可直接复用运行中的环境？
  ├─ 是 → 继续使用原环境
  └─ 否 → 读取冻结配置
           ├─ Native → 沿用现有流程，跳过镜像准备
           └─ 镜像型驱动 → 检查该驱动的本机目标镜像
                ├─ 有效命中 → 直接交付目标镜像引用
                └─ 未命中 → 公共 Docker 镜像构建
                     ↓
                   按驱动分发
                     ├─ Docker 分支
                     │    └─ 标准转换接口 → 直接返回 Docker 镜像引用
                     └─ Microsandbox 分支
                          └─ 标准转换接口 → 架构校验、本地导入与验证（图 2）
  ↓
取得有效目标镜像引用后，交给相应驱动创建容器或虚拟机
```

Mermaid 视图（灰底虚线部分为 FR-006/FR-008 边界，不属于 FR-007 实现）：

```mermaid
flowchart TD
    A["通过 FR-006 准入，确定执行机器并获得所需名额"] --> B{"可直接复用运行中的环境？"}
    B -->|"是"| Z0["继续使用原环境（不准备镜像）"]
    B -->|"否"| C["读取冻结配置 SandboxSnapshot / RunnerSandboxSpec"]
    C -->|"Native"| N["沿用现有流程，跳过镜像准备"]
    C -->|"Docker 驱动"| D{"检查 Docker 本机目标镜像/预置规则"}
    D -->|"有效命中"| DR["Docker 分支：交付原 Docker 镜像引用"]
    D -->|"未命中"| DB["公共 Docker 构建能力（按 Docker 规则）"]
    DB --> DR
    C -->|"Microsandbox 驱动"| M["Microsandbox 分支：核实本机受管目标镜像（图 2）"]
    M -->|"有效命中（仅报复用）"| MR["交付 Microsandbox 目标引用"]
    M -->|"未命中/失效"| MB["公共 Docker 构建（冻结原文+上下文，独立临时 tag）"]
    MB --> MC["Microsandbox 标准转换接口：架构校验、本地导入与验证（图 2）"]
    MC --> MR
    DR --> E["交给驱动创建容器或虚拟机（FR-008/FR-012 边界）"]
    MR --> E
```

#### 图 2　Microsandbox 缓存、导入与清理（Q2～Q6、Q8～Q10、Q12）

原确认文本：

```text
核实本机同架构、同冻结配方的受管目标镜像
  ├─ 目标有效 → 直接复用，跳过构建和导入
  └─ 未命中或已确认失效 → 同一目标合并并发请求（图 3）
       ↓
     本地构建镜像
       ├─ 失败 → 停止，不进入导入阶段 → 失败清理
       └─ 成功 → Microsandbox 转换接口校验架构
            ├─ 不兼容 → 报告架构错误 → 失败清理
            └─ 兼容 → 导入本机 Microsandbox 并验证目标
                 ├─ 导入或验证失败 → 失败清理
                 └─ 成功 → 立即清理专属 Docker 中间引用、导出文件和临时目录
                      ↓
                    运行时能独立解析目标引用？
                      ├─ 否 → 失败清理
                      └─ 是 → 登记有效目标缓存，交付目标引用

失败清理 → 移除本次专属中间引用、导入半成品及临时文件
         → 不登记缓存，不启动虚拟机，报告失败阶段和脱敏原因
         → 下次请求未命中有效目标时，重新构建并导入
```

Mermaid 视图：

```mermaid
flowchart TD
    S["核实本机同架构、同冻结配方的受管目标镜像（msb 本地 list + arch 校验）"] --> C{"目标有效？"}
    C -->|"是"| H["直接复用：报告复用结果，跳过构建和导入"]
    C -->|"未命中或已确认失效（只排除索引，不乱删镜像）"| J["同一 targetKey 合并并发请求（图 3）"]
    J --> B["本地构建镜像：临时独立 context + 唯一中间 tag，docker build --platform"]
    B -->|"失败（构建失败即停，不进导入）"| F["失败清理"]
    B -->|"成功"| A["Microsandbox 转换接口校验架构（docker image inspect Os/Architecture）"]
    A -->|"不兼容（报实际与目标架构）"| F
    A -->|"兼容（linux/amd64 或 linux/arm64）"| L["导出 tar 并 msb load -i tar -t targetRef 导入本机"]
    L -->|"导入失败或被取消"| F
    L -->|"成功"| V1["本地验证目标（msb list/inspect）"]
    V1 -->|"验证失败"| F
    V1 -->|"通过"| CL["立即清理专属中间 tag、导出 tar 和临时构建目录（新有界 cleanup ctx）"]
    CL --> V2{"运行时能独立解析目标引用（再次查 msb 本地库）？"}
    V2 -->|"否"| F
    V2 -->|"是"| REG["登记有效目标（原子写本地 JSON 索引）并交付目标引用"]
    F["失败/取消清理：docker image rm 本次随机中间 tag（无 -f）；仅本次新导入且未验证半成品安全移除；删除 build-rand 临时目录"] --> OUT["不登记缓存、不启动虚拟机、保留取消状态或报告阶段+脱敏原因(+exit code)；下次未命中重新构建并导入"]
```

#### 图 3　并发准备与取消（Q7、Q13）

原确认文本：

```text
对话或 LOOP 请求分别通过授权检查，同一目标缓存未命中
  ↓
是否已有相同目标的准备任务？
  ├─ 否 → 发起一次共享准备
  └─ 是 → 加入已有任务
  ↓
等待共享结果
  ├─ 准备成功 → 所有仍在等待的请求取得同一有效引用
  ├─ 准备失败 → 向等待者返回同一阶段的失败结果，不各自重建
  └─ 某个请求取消 → 该请求立即退出等待，后续不再启动
       ↓
     还有其他请求等待？
       ├─ 是 → 共享准备继续，保留共用产物
       └─ 否 → 终止进行中的构建或导入
                ↓
              按图 2 清理未完成产物，保留取消状态
```

Mermaid 视图：

```mermaid
flowchart TD
    Q["对话或 LOOP 请求分别通过授权检查，同一 targetKey 缓存未命中"] --> M{"in-flight 是否已有相同目标准备任务？"}
    M -->|"否"| NEW["创建共享 entry（refCount=1，独立 sharedCtx）并启动 worker"]
    M -->|"是（后加入者）"| JOIN["加入已有 entry：refCount++，注册本请求专属进度 listener"]
    NEW --> W["等待共享结果（各自 select callerCtx/取消信号 与 entry.done）"]
    JOIN --> W
    W -->|"准备成功"| OK["所有仍在等待的请求取得同一有效引用，注销 listener"]
    W -->|"准备失败"| ERR["向当时仍在等待的请求返回同一 MicrosandboxImageError（同阶段/原因/退出码），不各自重建；map 先删除 entry 再 close(done)"]
    W -->|"某请求取消（先发起或后加入规则相同）"| LEAVE["注销本请求 listener、refCount--，立即返回取消，后续不再启动"]
    LEAVE --> R{"refCount 是否还有等待者？"}
    R -->|"是"| CONT["共享准备继续，共用产物保留给其他等待者"]
    R -->|"否（最后一个请求离开）"| KILL["cancel(sharedCtx)：procwatch killGroup 终止 docker build / docker save / msb load"]
    KILL --> CL["worker defer 按图 2 用全新有界 cleanup ctx 清理未完成产物；保留取消状态；已验证并登记的目标不删"]
```

### 关键流程时序说明

1. **缓存命中（正常复用）**：计算 key/targetRef → `msb image list --format json` 找到 targetRef → `msb image inspect`（或 arch 校验）确认可用 → 向本次请求的进度 listener 发一次 `Tool=workspace_image_prepare, Step="复用 Microsandbox 镜像（跳过构建与导入）"` 并立即结束（Done）→ 返回 `{ImageRef: targetRef, Reused: true}`。不执行 `docker build`、`docker save`、`msb load`，不写临时构建目录。
2. **共享准备成功（含后加入者）**：
   - Worker 抢到 flock 后先二次查缓存（可能已被另一进程建好）→ 建 `build-<rand>/context`（仅 Dockerfile + Files，路径与内容来自冻结 `DockerfileDefinition`）→ 发「本地构建镜像」阶段开始/步骤 → `procwatch.Run` 跑 `docker build --platform linux/<arch> -t agentflow-msb-tmp-<rand>:latest <contextDir>`。
   - 构建成功后记录 `ImageID`（`docker image inspect --format {{.Id}}`）→ 转入 Microsandbox 转换器 → 发「导入 Microsandbox 镜像」阶段开始 → 先做 arch 检查 → `docker save -o <tmpDir>/image.tar <tmpTag>` → `msb load -i <tmpDir>/image.tar -t <targetRef>` → 本地 list/inspect 初验。
   - 初验通过 → 立即用独立 cleanup ctx 删除 `<tmpTag>`（`docker image rm`）、导出 tar 与整个 `build-<rand>` 目录 → 再次查 msb 本地库独立解析 targetRef 并核对 arch → 原子写 `<root>/.locks/msb-images/<key32>.json` → worker 在锁内删除 `inflight[key]`、填好 `result`、close `done`。所有仍在等待的请求收到同一个 `ImageRef`。
3. **失败与共享失败**：
   - `docker build` 失败：不进入转换器，按子阶段（仍在基础镜像/metadata 阶段 → `base_pull`，已进入后续指令步骤 → `instruction`）与退出码构造 `MicrosandboxImageError`，清理临时资源，所有等待者收到同一个错误实例内容（文案完全一致），不写索引。
   - 转换（架构/导出/导入/验证/独立解析）失败：停止后续步骤，做失败清理（额外仅在确认本次新建半成品且未被引用时使用不带 `-f` 的 `msb image remove`），不登记缓存；map 中 entry 已先移除，下一个新请求可立即重新完整构建+导入（不从残留中间镜像续传，`docker build` 自身允许命中 BuildKit 层缓存）。
4. **取消**：
   - 任意一个等待者取消：其 `select` 命中取消分支，立即在锁内移除自己的 listener、`waiters--`，若 `waiters > 0` 直接返回 `context.Canceled`（上层映射为对话停止/LOOP `RunnerTaskCanceled`），不碰共享进程与任何文件。
   - 最后一个等待者取消：`waiters` 变 0 时调用 `entry.cancel()` → `procwatch` 感知 ctx 取消并通过进程组信号终止子进程（`cmd.WaitDelay` 兜底）→ worker 的 `defer cleanup()` 用全新超时 cleanup ctx 清理本次随机中间 tag、导出 tar、`build-<rand>` 目录和未验证导入半成品 → worker 不写索引、不发布成功目标。最后离开的调用方保留取消状态。
   - 目标已经完成验证与登记（写入共享结果并关闭 `done` 之后）再发生的取消：只影响已退出等待的调用方自身，不触发任何镜像删除。

---

## 组件与依赖

| 组件 | 职责与数据归属 | 对外能力 | 依赖 | 代码位置 |
| --- | --- | --- | --- | --- |
| Microsandbox 目标准备器（`MicrosandboxImagePreparer`） | 计算配方 key/targetRef；维护本准备器进程内 `inflight map[key]*msbInflight`；持有状态根 `<root>/.locks/msb-images/` 锁文件与非权威 JSON 索引；不拥有用户工作区、运行时 env 或配额 | `Prepare(ctx, ImagePrepareRequest) (ImagePrepareResult, error)`；`TargetKey`/`TargetRef` 纯函数供单测与工具复用 | `msb` CLI（本地库）、`flock`、`context`、进程内 mutex | `internal/runtime/sandbox_microsandbox_image.go`（新增） |
| 标准镜像转换接口与各驱动实现（`ImageConverter` / `dockerTargetConverter` / `microsandboxTargetConverter`） | 转换器不持有跨请求状态；Microsandbox 转换器负责本次构建产物的 arch 校验、导出/导入、验证、本次临时资源清理归属记录 | `Convert(ctx context.Context, in BuiltDockerImage) (TargetImageResult, error)`；Docker 分支适配器 `ResolveDockerTarget` 包装既有缓存引用 | `procwatch`、`docker image inspect/save/rm`、`msb load/image list/image inspect` | `internal/runtime/sandbox_image_converter.go`（新增） |
| 公共 Docker 构建/上下文内核（从现有代码抽取的无状态 helper） | 无状态；按传入的目录、tag 和 platform 写冻结上下文并执行 `docker build`；向注入的进度/observer 汇报阶段 | `buildDockerImageWithContext(ctx, opts BuildRecipeOptions) (BuildRecipeResult, error)`；`writeDockerfileContext(rootDir, dockerfile) (string, error)` | `procwatch`、`domain.ValidateSandboxBuildContext`、`writeManagedFile`、`dockerBuildStep` | `internal/runtime/sandbox_docker.go`（最小重构抽取，保持 `ensureDockerImage` 原行为不变） |
| `Manager` Microsandbox 入口与配置 | `Manager` 持有基于 `m.root` 的 `MicrosandboxImagePreparer`；沿用 `m.slots` 并发信号量只用于沙箱 `Exec` 不用于镜像准备（不新增容量队列） | `Manager.PrepareMicrosandboxImage(ctx, dockerfile) (ImagePrepareResult, error)` | `MicrosandboxImagePreparer` | `internal/runtime/sandbox_manager.go`（新增小方法；`createDriverSandbox` 不改） |
| Runner 侧触发与取消/事件适配 | `Daemon` 懒加载持有 preparer（`root` 取 Runner `DefaultWorkspaceRoot` 绝对路径，兼容 `Daemon{}` 字面量测试）；包装 `taskControl` 取消与 `SendEvents` 进度/失败诊断事件；在 `acquireTaskSandbox` 新建分支调用 | `d.prepareMicrosandboxImageForTask(ctx, task) (string, error)` 内部方法；可注入 fake preparer 供 runner 包单测 | `runtime.MicrosandboxImagePreparer`、`d.client.SendEvents`、`d.taskControl` | `internal/runner/microsandbox_image.go`（新增）、`internal/runner/run_sandbox.go`（仅 `acquireTaskSandbox` 新建前挂钩）、`internal/runner/daemon.go`（两处沙箱获取失败分支改为取消感知 + `execResult` 退出码标记） |
| Engine 本机触发与远端进度/事件桥接 | 本机 `runEnvs` 未命中时调 `e.sandboxes.PrepareMicrosandboxImage`；远端 `remoteWorkspacePreparation` 为 Microsandbox 注入 `WithDockerBuildProgress` 桥：转发既有 observer + 写 `workspace.msb_build.*` / `workspace.msb_import.*` run events；发节点级 `sandbox.image.*` telemetry | `e.prepareLocalMicrosandboxImage(...)`（内部）；`remoteWorkspacePreparation` 内的进度桥 helper | `e.sandboxes`、`e.observe`、`e.AppendRunEvent`、`requestWorkspaceCheckpoint` | `internal/engine/workspace_preparation.go`、`internal/engine/run_environment.go`、`internal/engine/node_execute.go`（复用/补充节点镜像阶段事件） |
| 对话进度工具与助手任务兼容 | `withAssistantDockerBuildProgress` 支持 `update.Tool`（空则默认 `workspace_docker_build`），使 `workspace_image_prepare` 走同一 `session.Notify` 管道；`/api/assistant/tasks` 创建的对话/LOOP 走同一环境准备链路，无需改 handler | `withAssistantDockerBuildProgress`（扩展） | `session.Notify`、`runtime.DockerBuildProgressObserver` | `internal/httpapi/assistant_workspace_build.go`、`internal/httpapi/assistant_process.go`（对话原生进程 RPC ctx 挂上 `withAssistantDockerBuildProgress`） |
| Runner 错误码与进度模型 | 进度模型新增可选 `Tool`；新增 `WorkspaceErrorImagePrepare` 常量供 workspace 响应识别镜像准备失败；`assistant_run_view.go` 的 `workspacePreparationStages` 增加 `msb_build`（本地构建镜像）与 `msb_import`（导入 Microsandbox 镜像） | `WorkspaceImageBuildProgress` JSON 契约；`workspacePreparationProblems` 输出正确阶段名 | `domain` 纯数据结构 | `internal/domain/runner_workspace.go`、`internal/httpapi/assistant_run_view.go` |
| 前端活动流标签映射 | 只给现有 `activityFace` 增加 `workspace_image_prepare` 名称映射，`activityDetail` 沿用已有分支直接显示 `detail`（「本地构建镜像」「导入 Microsandbox 镜像」「复用 Microsandbox 镜像」），不新增组件 | 现有 ActivityTrace 渲染 | `chatbot/src/activity.js` | `chatbot/src/activity.js`（约 543 行处加 2 行分支）+ 对应 vitest 用例 |

---

## 实现方案

### DDD 建模

> 说明：LoopForge 采用分层包结构（`domain` / `repo` / `engine` / `runner` / `runtime` / `httpapi`），并非严格 DDD 分层服务架构。本节用限界上下文视角梳理模型归属，落地上不新建 `application` 抽象层或多余接口层，遵循「沿用项目现有结构、不引入不必要抽象」。

#### 限界上下文与模型归属

```mermaid
flowchart LR
    subgraph ADM["调度与准入上下文（engine，FR-005/FR-006）"]
        R["Run + WorkflowSnapshot.SandboxSnapshot（冻结配方）"]
        P["SandboxProfile（资产/驱动/配额/env）"]
    end
    subgraph IMG["沙箱镜像准备上下文（runtime，FR-007 新增）"]
        K["RecipeTargetKey / TargetImageRef（值对象）"]
        T["SharedImagePreparation（共享任务/引用计数）"]
        CV["ImageConverter（Docker / Microsandbox）"]
        E["MicrosandboxImageError（阶段化错误）"]
    end
    subgraph EX["执行环境上下文（runner / runtime Sandbox）"]
        SB["运行中 Sandbox（Docker 容器 / FR-008 Microsandbox VM）"]
        WS["独立 Workspace（各实例隔离）"]
    end
    R --> K
    P --> K
    K --> T --> CV
    CV -->|"交付目标 ImageRef"| SB
    ADM -->|"已准入/有名额后请求环境"| EX
    EX -.->|"本机有效目标复用"| T
```

| 上下文或组件 | 拥有的概念与数据 | 对外能力 | 依赖 |
| --- | --- | --- | --- |
| 资产与冻结配置上下文（`domain` / `repo`） | `SandboxProfile`、`DockerfileDefinition`（`Content`、`Files`）、`RunnerSandboxSpec`、`Run.WorkflowSnapshot.SandboxSnapshot`、`ValidateSandboxBuildContext`、`MicrosandboxPlatformSupported` | 资产保存校验、快照深拷贝与冻结、路径合法性校验（已有） | 无新增依赖；FR-007 只读快照，不回写资产表 |
| 调度与准入上下文（`engine` / FR-006） | 执行机器绑定（`ExecutionRunnerID`）、准入状态与容量名额、取消请求（`CancelRequested` / `RequestRunCancel`） | 决定执行机器并在名额/准入后触发环境获取；原运行重试沿用冻结快照 | FR-007 不修改其状态机，只在环境创建点被调用（FR-006 合入后核对时序） |
| 镜像准备上下文（`runtime` 新增） | 目标平台、配方 key、目标引用、受管前缀、单飞 entry（`refCount`、`sharedCtx/cancel`、listener 表、`done`、`result/err`）、本次临时目录与中间 tag 归属记录 | 查询/复用本机有效目标、合并并发准备、执行标准转换接口、清理本次临时资源 | `docker` 与 `msb` 本地 CLI、文件系统 flock；不依赖 DB、不依赖 UI |
| 执行环境上下文（`runner` / `runtime` Sandbox） | 运行中沙箱句柄、独立工作区目录、`entry.sandbox` 复用状态、运行时环境变量与资源配额 | `OpenRemoteSandbox` / `AcquireRunIn` 创建沙箱（Microsandbox 工厂由 FR-008 实现）；已有环境直接复用 | 消费 FR-007 交付的目标引用（FR-008 衔接）；FR-007 不持有沙箱句柄 |

#### 领域模型与不变量

| 领域元素 | 类型 | 职责与关键属性 | 不变量或业务规则 |
| --- | --- | --- | --- |
| `TargetImageSpec`（目标镜像标识） | 值对象（不可变） | 字段：`TargetPlatform`（`linux/amd64` 或 `linux/arm64`）、`RecipeHash`（32 hex）、`Ref`（`agentflow-msb-img-<hash>:latest`） | 同 `Content`+同 `Files` 集合（路径与内容一致，与顺序无关）+同 `TargetPlatform` 必得同一值；任一变化必不同；不含资产名/env/配额；不等于 Docker cache tag |
| `BuiltDockerImage`（公共构建产物） | 值对象（一次共享尝试内有效） | `TmpRef`（唯一中间 tag）、`ImageID`（构建后 inspect 得到）、`ContextDir`、`WorkDir`、`Platform` | `TmpRef` 与 `WorkDir` 在本次尝试内唯一且归属本次 worker；`Content`/`Files` 与冻结快照逐字一致；不包含无关工作区文件 |
| `SharedImagePreparation`（共享准备） | 实体（进程内生命周期） | `key`、`ctx`/`cancel`、`waiters`、`listeners map[uint64]...`、`done chan struct{}`、`result`、`err` | 同一时刻同一 `inflight` map 中同一 `key` 只有一个存活 entry；`waiters >= 0`；仅当 `waiters` 从 1 变 0 才调用 `cancel`；entry 完成时先在 mutex 内从 map 删除再 `close(done)`；成功后写索引，失败/取消绝不写成功索引 |
| `ImageConverter` 实现（转换器） | 领域服务（无状态接口） | `Convert(ctx, BuiltDockerImage) (TargetImageResult, error)`：Docker 适配器与 Microsandbox 转换器 | 公共构建层不调用 `msb` 也不做 Microsandbox arch 判断（NFR-004/Q11）；Microsandbox 转换器在 arch 不兼容时不调用 `msb load`；只在独立解析成功后返回可复用 `ImageRef` |
| `MicrosandboxImageError`（阶段化错误） | 值对象/错误类型 | `Stage`（`build`/`arch`/`import`/`cleanup`）、`SubStage`（`base_pull`/`instruction`）、`ExitCode`+`HasExitCode`、`ActualArch`/`TargetArch`、`Reason`（已脱敏截断）、`Err`（unwrap 用） | `Error()` 是纯函数确定性输出，同一共享失败返回给所有等待者的字符串逐字节相等；不含完整 Dockerfile、上下文文件内容、宿主机凭据或环境变量值；取消时不把它包装成失败原因，保留 `context.Canceled` 供上层判定 |

#### 应用用例与事务边界

> 这里的「事务」不是数据库事务，而是文件系统/外部守护进程副作用的一致性边界：整个构建+导入**不追求数据库式回滚**，而是通过「归属明确的临时命名 + defer 幂等清理 + 只发布验证后目标 + 本机 msb 实时复核」保证最终一致性。

| 用例或命令 | 执行顺序 | 事务或一致性边界 | 失败与恢复 |
| --- | --- | --- | --- |
| `PrepareMicrosandboxImage(ctx, req)`（Runner 与 Engine 本机共用入口） | 1. 校验 driver==microsandbox 且快照有 Dockerfile；校验 `MicrosandboxPlatformSupported` 与目标平台。<br>2. 计算 key/targetRef。<br>3. 实时查 msb 本地目标镜像 → 有效则发复用进度并返回（`Reused=true`）。<br>4. 未命中：加锁加入或创建 in-flight entry，注册本调用方进度 listener，`waiters++`。<br>5. `select` 等待 `entry.done` 或调用方取消（含 LOOP `taskControl` 取消信号）。 | 缓存命中判定只认实时 msb 本地库；任何一步都不写 DB。等待者与共享 worker 通过 entry mutex 同步 `waiters/listeners/result/err` | 调用方取消：注销 listener、`waiters--`，`waiters==0` 时 cancel sharedCtx，立即返回 `context.Canceled`（不返回半成品引用）。命中镜像查询中途报错视为未命中进入重建，但若已确认归属的索引存在仅忽略索引 |
| 共享 worker：本地构建（`runSharedBuild` 上半段） | 1. 加 `sharedCtx` 控制的 `<key32>.lock` 排他 flock。<br>2. 拿锁后再次实时查 msb 目标缓存（防跨进程重复构建）→ 命中则直接返回复用结果。<br>3. 创建 `<stateRoot>/build-<rand>/context`（0700）并写入 Dockerfile（0600）与 Files（0644）。<br>4. 广播「本地构建镜像」阶段进度；运行 `docker build --platform ...`。<br>5. 成功后 inspect 记录 `ImageID`。 | flock 临界区覆盖「二次检查 + 构建 + 导入 + 验证 + 清理 + 索引写入」，同一状态根上跨进程串行；`build-<rand>` 目录只属于本 worker | 任意失败或 sharedCtx 取消：不进入转换器；`defer` 统一清理（独立 cleanup ctx）；非取消错误封装为「本地构建镜像」阶段 `MicrosandboxImageError`（区分基础镜像拉取/构建指令、附退出码与脱敏尾部），广播失败结束进度，结果写入 entry 供仍在等待者共享 |
| `MicrosandboxImageConverter.Convert(ctx, built)`（导入、清理与独立验证） | 1. 广播「导入 Microsandbox 镜像」开始（export/load/verify 全程只挂这一阶段，不另造子阶段 UI 编号）。<br>2. `docker image inspect` 取 `Os/Architecture` 并与 `TargetPlatform` 比对。<br>3. `docker save -o <workDir>/image.tar <tmpRef>`。<br>4. `msb load -i <workDir>/image.tar -t <targetRef>`（固定 argv，allowlist env）。<br>5. `msb image list` 确认存在 + `msb image inspect` 校验目标可用/arch。<br>6. 立即清理 `<tmpRef>`、导出 tar、`workDir/context` 等临时产物。<br>7. 再次 `msb image list` + `inspect` 验证运行时独立解析目标引用。<br>8. 原子写 `<key32>.json` 索引，返回 `ImageRef` | 步骤 5 之前目标对后续请求不可见为「已验证缓存」；只有步骤 6、7 全部通过才在步骤 8 写入有效索引并作为共享结果发布。清理命令全部在独立 timeout ctx 上执行 | 步骤 2 arch 不符：返回 `Stage=arch` 错误（含实际/目标架构），跳过步骤 3～5，直接走失败清理（含移除中间 tag，因为 arch 已不兼容所以导入从未发生）。步骤 4～5 失败：失败清理时若确认本次新建了不可用 tag 且无引用，可用不带 `-f` 的 `msb image remove <targetRef>` 清理半成品；失败或归属不明则保留不动。步骤 6 清理异常：不误报清理成功，记录脱敏告警并按失败返回（不登记索引），下次请求因 msb 本地真源存在有效目标可在复核后正常复用。步骤 7 独立解析失败：按失败清理并不登记 |
| 取消清理用例（最后等待者取消触发） | 外部 watcher 触发 `entry.cancel()` → 当前 `procwatch.Run` 杀掉对应进程组并返回 → worker `defer cleanup(ctxWithNewTimeout)` → 清理本 worker 的 `tmpRef`/`workDir` 与本次未验证半成品 → worker 写回取消结果（但不覆盖已取消调用方的状态） | 所有清理动作幂等（tag 不存在/no such image 视为已清理，目录不存在忽略）；清理只针对本 worker 记录的精确随机路径/tag，且尊重共享 entry 生命周期 | 清理超时也仅记录脱敏日志/告警，不重试 force 删除；未写成功索引即不可能被后续缓存查询判为命中（msb 若恰好残留本次同名半成品，下次缓存命中校验若发现不可用/未登记则由后续导入覆盖 tag，从不返回未验证半成品） |

### 数据库表结构

**无新增或变更 SQL 数据库表，无 migration SQL 脚本，`internal/repo` 与 `repo.Open()` 零改动。**（遵循 `LoopForge/AGENTS.md`：代码不做迁移/seed；同时本需求缓存只对本机有效，不适合集中入库。）

镜像准备在本机文件系统上的持久化数据如下（均位于执行机器本地 `<root>/.locks/msb-images/`，`<root>` 为 Manager root 或 Runner `DefaultWorkspaceRoot` 的绝对路径）：

| 本机文件/目录（非数据库表） | 内容与类型 | 约束与命名规则 | 读写及关联 |
| --- | --- | --- | --- |
| `<key32>.lock`（flock 文件） | 空文件，0600，仅作 `syscall.Flock(LOCK_EX)` 载体 | `key32` 固定为 32 位小写 hex；文件本身不删除（与现有 `dockerImageCache` 锁文件策略一致），不存镜像内容 | `flock(ctx, f, syscall.LOCK_EX)` 支持 context 取消；打开方式 `O_CREATE\|O_RDWR`；同一状态根跨进程互斥 |
| `<key32>.json`（受管目标非权威索引） | JSON 对象：`{"version":1,"key":"<key32>","ref":"agentflow-msb-img-<key32>:latest","platform":"linux/amd64","imageDigest":"...","createdAt":"RFC3339","managedBy":"loopforge-msb-image"}`（0600） | 只在目标验证、临时清理与独立解析复核全部通过后写入；通过 `.tmp-<rand>` 写入后 `os.Rename` 原子替换，避免半文件 | 供 FR-016 识别受管目标与审计查询；**缓存命中不读它做决定**，只读实时 msb 库；删除本索引文件从不触发删除任何不明 msb 镜像 |
| `build-<rand>/`（本次临时工作目录） | `context/`（Dockerfile 0600 + Files 0644，仅冻结配方项）、`image.tar`（`docker save` 导出文件） | 目录权限 0700，basename 严格匹配 `^build-[0-9a-f]{32}$` 且 `filepath.Rel` 校验在 `msb-images` 根下；位于 `.locks` 内不会被 `Manager.removeMatching` 当工作区清理 | 每次共享构建尝试新建一个，worker `defer` 统一 `os.RemoveAll`（成功、失败、取消均执行；无需后台定时清理，异常进程崩溃遗留目录交 FR-016 按同样精确前缀识别回收） |

### 接口与集成契约

#### 1. 内部 Go 接口（`internal/runtime`）

```go
// ImagePrepareRequest 是跨进程/跨包传递的请求，只携带冻结配方与目标平台事实，不携带用户凭据。
type ImagePrepareRequest struct {
    Driver     string                        // domain.SandboxDriverMicrosandbox / "docker" / native
    Dockerfile domain.DockerfileDefinition // 冻结快照的 Dockerfile 正文与 Files（不含无关工作区文件）
}

type ImagePrepareResult struct {
    Driver         string // 实际驱动
    ImageRef       string // microsandbox: agentflow-msb-img-<key32>:latest；docker: 原 Docker 镜像引用；native: ""
    TargetPlatform string // linux/amd64 或 linux/arm64（Microsandbox）
    Reused         bool   // true 表示本机有效目标缓存命中（未执行 build/load）
}

// BuiltDockerImage 是公共构建交给分支转换器的本次构建产物。
type BuiltDockerImage struct {
    TmpRef         string // agentflow-msb-tmp-<rand32>:latest（仅本 worker 拥有）
    ImageID        string // docker image inspect --format {{.Id}} 结果
    WorkDir        string // 本次 build-<rand> 临时目录（含 context 与导出 tar）
    TargetPlatform string // linux/amd64 或 linux/arm64
}

type TargetImageResult struct {
    ImageRef       string
    TargetPlatform string
    Reused         bool
}

// ImageConverter 是各镜像型驱动分支实现的标准转换接口（Q11）。
// Docker 分支不经过 Microsandbox 的临时 tag 转换，而是通过适配器直接返回 dockerImageCache.acquire 的原引用。
type ImageConverter interface {
    Convert(ctx context.Context, built BuiltDockerImage) (TargetImageResult, error)
}

// MicrosandboxImagePreparer 对外方法；并发安全、可跨对话与 LOOP 共享。
func (p *MicrosandboxImagePreparer) Prepare(ctx context.Context, req ImagePrepareRequest) (ImagePrepareResult, error)
```

- `MicrosandboxImageError` 结构（字段与格式化契约）：
  - `Stage`: `"build"` / `"arch"` / `"import"` / `"cleanup"`；`SubStage`: `"base_pull"` / `"instruction"`（仅 `build` 使用）。
  - `ExitCode int`、`HasExitCode bool`；`ActualArch string`、`TargetArch string`；`Reason string`（已脱敏与截断）；内部 `cause error` 实现 `Unwrap()`（保证 `errors.Is(err, context.Canceled)` 可判定取消）。
  - `Error()` 模板（所有展示端共用此字符串）：
    - 基础镜像拉取失败：`本地构建镜像失败（基础镜像拉取）：<脱敏原因>` +（有退出码时）` (exit <N>)`
    - 构建指令失败：`本地构建镜像失败（构建指令）：<脱敏原因>` +（有退出码时）` (exit <N>)`
    - 架构不兼容：`Microsandbox 镜像架构不兼容：实际 <实际OS/架构，如 linux/amd64>，目标 <目标平台>`（架构能取得多少展示多少，缺失时写「未知」）
    - 导入/验证失败：`导入 Microsandbox 镜像失败：<脱敏原因>` +（有退出码时）` (exit <N>)`
    - 临时资源清理异常（正常路径清理失败导致未登记）：`清理 Microsandbox 镜像临时产物失败：<脱敏原因>`（不报告成功）
- `exitCode` 提取规则：仅 `errors.As(err, &exitErr)`（`*exec.ExitError`）且 `ExitCode() >= 0` 时 `HasExitCode = true`；`procwatch` 被信号杀掉且用户未取消导致 `ExitCode() == -1` 时不展示伪 `(exit -1)`，改用 `Reason` 中的 `signal: killed` 等说明。若 Docker BuildKit 在输出里明确给出退出码文本但不暴露 `exec.ExitError`（通常 BuildKit 命令退出码仍是 `docker` CLI 的非 0 exit code，因此 `HasExitCode` 为 true），不做脆弱正则猜测。

#### 2. CLI 契约（固定 argv、不经 shell、不注入凭据）

所有子进程环境变量采用显式白名单（从当前进程环境仅挑 `PATH`、`HOME`、`DOCKER_HOST`、`DOCKER_CONTEXT`、`DOCKER_CONFIG`、`TMPDIR`；`docker build` 额外加 `BUILDKIT_PROGRESS=plain`），**绝不**把 `profile.Environment`、`task.ProjectCredentialEnv`、Git token、`GH_TOKEN`/`OPENAI_API_KEY` 等传给 `docker build`/`docker save`/`msb load` 或通过 `--build-arg` 注入。命令统一经 `exec.CommandContext(ctx, name, args...)` 直接执行 + `procwatch`（自带 `killGroup`、`WaitDelay`）运行：

| 步骤 | argv | 解析/超时/取消要求 |
| --- | --- | --- |
| 本地目标存在性 | `msb image list --format json`（禁止 `--local`） | 读取 stdout（上限如 4 MiB，防异常膨胀）；解析引用集合（兼容顶层数组或 `images` 字段对象、字段名 `ref`/`reference`/`name`/`tags` 的容错提取，实施首日用目标版本真实 JSON 落 fixture）。比对时同时接受 `ref` 与去掉 `:latest` 的等价形式 |
| 目标详情与架构复核 | `msb image inspect <targetRef> --format json`（仅在 list 已确认本地存在后调用） | 检查退出码为 0；宽松解析可选 `architecture`/`Architecture`/`arch` 与 `os`/`Os` 字段；若字段存在则归一化（`x86_64→amd64`、`aarch64→arm64`）并与目标 arch 比对；字段暂缺时不臆造失败，但记录一次脱敏 debug 日志并以导入前 Docker arch 强校验为准，同时在目标运行时实测确认字段位置后收紧解析 |
| 本地构建 | `docker build --platform <targetPlatform> -t <tmpRef> <contextDir>`（`BUILDKIT_PROGRESS=plain`） | 经 `procwatch.Run`，`Stage` 内部用 `"msb_build"`（或本地用 `msb_build`），`Label: "本地构建镜像"`，`Redact` 使用统一脱敏函数，`OnLine` 用 `dockerBuildStep` 追踪当前步骤：`"准备基础镜像"`/`"读取基础镜像信息"`/`"读取 Dockerfile"`/`"传输构建上下文"` 归为前置拉取阶段，首个 Dockerfile 指令步骤（非 FROM 的准备类）出现后标记 `SubStage="instruction"`。向 UI 只发 Step `"本地构建镜像"`（或必要的脱敏内部步骤说明挂在 detail 时也不能泄露 RUN 参数：沿用 `dockerBuildStep` 白名单）。`procwatch` 失败默认消息尾部附带的 `lastLines(tail, 3)` **不直接透传给用户**——返回时丢弃 `procwatch` 自动拼进 message 的多行 tail，改用 `MicrosandboxImageError` 自带脱敏 Reason |
| 构建产物架构 | `docker image inspect --format {{.Os}}/{{.Architecture}} <tmpRef>` | 5 秒短超时（在父 ctx 内），stdout trim；与 `TargetPlatform` 比较，不匹配立即报 `Stage=arch` |
| 镜像 ID | `docker image inspect --format {{.Id}} <tmpRef>` | 构建成功后读取，仅用于核对/日志诊断，不作为对外目标引用交付 |
| 导出归档 | `docker save -o <workDir>/image.tar <tmpRef>` | 经 `procwatch.Run`（killGroup），用户进度仍归在「导入 Microsandbox 镜像」阶段，不单独发「导出」阶段提示 |
| 导入 Microsandbox | `msb load -i <workDir>/image.tar -t <targetRef>`（可选加 `-q` 仅当确认当前 msb 版本支持且不影响退出码，默认不加，按 0.8.6 已确认的 `-i/-t` 两个参数） | 经 `procwatch.Run`（killGroup，`Redact` 脱敏）；若 stderr/exit 文本包含明确架构不匹配特征（如同时出现 amd64 与 arm64 与 mismatch/incompatible），映射为 `Stage=arch` 并附上已取得的目标/实际架构；其余归 `Stage=import` |
| 临时中间 tag 清理 | `docker image rm <tmpRef>`（**禁止 `-f`**） | 在全新 `context.WithTimeout(context.Background(), 2*time.Minute)` 中运行；「No such image」视为成功；其他失败记入 `cleanupErr`，绝不改用 `docker rmi -f <ImageID>` |
| 导入半成品安全移除（仅失败路径且满足归属条件） | `msb image remove <targetRef>`（**禁止 `-f`**） | 条件：本次 `msb load` 至少部分写入且导入/验证失败未登记，且移除前记录并确认不是引用其他未变更的有效受管实例；不带 `-f` 使 msb 自行拒绝移除正被沙箱使用的镜像；返回错误只记脱敏告警，不影响其他资源 |

> 关于失败尾部输出脱敏（NFR-002）：`procwatch` 的 `Options.Redact` 对每行先做脱敏再入 tail；再对最终 `Reason` 做一次敏感模式清洗（URL userinfo 替换为 `***`、Bearer/`ghp_`/`github_pat_`/`sk-` 等 token 模式替换为 `***`、常见 `token|password|secret|api[_-]?key=...` 键值遮蔽），只保留最后最多 5 行、每行最多 300 字符、整体最多 1200 字符，绝不包含 Dockerfile 正文或 `Files` map 序列化内容。真实测试需覆盖「Dockerfile `RUN echo $SECRET` 或构建日志故意打印 token 蜜罐值」的蜜罐测试（参考 `TestMicrosandboxHoneypotNoSecretLeak` 现有风格）。

#### 3. 进度、运行事件与取消集成契约

| 契约 | 调用方 → 提供方 | 输入与输出 | 错误、兼容与安全要求 | 定义或代码位置 |
| --- | --- | --- | --- | --- |
| `WorkspaceImageBuildProgress`（扩展可选 `Tool string`） | 准备器 worker → 各等待者注册的广播 listener → 对话 `session.Notify` 或 Runner WS | 新增 `Tool`：Microsandbox 固定 `"workspace_image_prepare"`，Docker 保持空值；`Step`：构建期发 `"本地构建镜像"`，导入期发 `"导入 Microsandbox 镜像"`，命中时发一次 `"复用 Microsandbox 镜像"` 并发 `{ID, Done:true}`；保留原有 `ID`/`Done`/`Failed` | 纯增量 JSON 字段，旧 Runner/控制面忽略该字段即退回原行为；每个等待者用独立 `buildID`（前缀区分同一共享任务的不同 listener 即可各自独立追踪 `tool`/`toolDone` 配对，避免后加入者收到半个 `Done`） | `internal/domain/runner_workspace.go`、`internal/httpapi/assistant_workspace_build.go` |
| 对话阶段进度与 run event 桥 | `remoteWorkspacePreparation`（远端）/ `prepareLocalEnvironment` 前置镜像准备（本机）→ `AppendRunEvent` 与 `session.Notify` | 阶段开始：`workspace.msb_build.started`（消息「本地构建镜像」）/ `workspace.msb_import.started`（消息「导入 Microsandbox 镜像」）；成功：`...completed`；复用：`workspace.msb_image.reused`（或 telemetry 消息「复用 Microsandbox 镜像」，不触发 `workspacePreparationProblems` 失败也不伪造构建完成）；失败：`workspace.msb_build.failed` 或 `workspace.msb_import.failed`（消息为统一 `MicrosandboxImageError.Error()`） | `workspacePreparationStages` 追加 `{"msb_build", "本地构建镜像"}` 和 `{"msb_import", "导入 Microsandbox 镜像"}`；reused 事件类型不落在 `.failed` 且不属于清理 `failed[stage]` 的干扰项（它清不清失败均可，建议开始/成功语义上用新 key 不影响旧构建失败清理规则）；不发送模拟百分比 | `internal/engine/workspace_preparation.go`、`internal/httpapi/assistant_run_view.go` |
| 远端 LOOP 准备期 task 事件 | Runner 准备包装 → `d.client.SendEvents`（`Type: "observation"`，`TelemetryEvent` JSON）→ `runnerTaskEventsIngest` → `bridgeRunnerEventsToSink` → run telemetry / node log | 阶段开始：`Category:"sandbox", Name:"sandbox.image.building", Phase:"start", Message:"本地构建镜像..."`；进入导入：`Name:"sandbox.image.importing", Phase:"start", Message:"导入 Microsandbox 镜像..."`；就绪/复用：`Name:"sandbox.image.ready", Phase:"finish"`（消息分别写「Microsandbox 镜像已就绪」或「已复用本机 Microsandbox 镜像」，不含未执行步骤）；失败：`Level:"error", Phase:"finish"` 且 `Message` 为统一 `Error()` 文本 | 事件 `Seq` 使用 Runner 本地单调计数（与 `eventBatcher` 不冲突：准备期任务尚未 `StartTask`，引擎侧 bridge 用独立本地 lastEventSeq 按 Seq 顺序读；为避免与后续 `executeSandboxProcess` 的 `eventBatcher` Seq 从 1 重新计数产生去重冲突，准备期事件可用独立 `Type` 或在 `task.Seq` 上确认服务端排序逻辑——**实施方案选型见下方风险说明**：优先复用 `procwatch`+`e.observe` 由控制面桥写 run 事件，Runner 端仅在 `acquireTaskSandbox` 期间通过 HTTP 日志接口或带不冲突高基数的 Seq 段发送，实施时核实 `AppendRunnerTaskEvents` 的 `(task_id, seq)` 唯一约束） | `internal/runner/client.go`、`internal/httpapi/runners.go:1438`、`internal/engine/runner_dispatch.go:980` |
| LOOP 取消与失败状态映射 | `acquireTaskSandbox` 返回 err → `executeTerminal`/`executeInvocation` → `execResult` → `CompleteRequest` | `ctx.Err() != nil` 或 `errors.Is(err, context.Canceled)`（或被 task control 取消）→ `execResult{status: domain.RunnerTaskCanceled, errMsg: "runner stopped"}`；其他准备失败 → `status: Failed`，`errMsg` 为统一 `Error()`（已含 `(exit N)` 当且仅当 `HasExitCode`），`hasExitCode`/`exitCode` 不额外重复填导致双重 `(exit N)` | `executeTask` 里 `if result.status == Failed || Success` 写 `req.ExitCode` 的逻辑改为仅当 `result.hasExitCode` 或 `Success` 时填 `ExitCode` 指针（Success 保留 0），失败消息已由 `Error()` 含 `(exit N)` 时避免 `runner_dispatch.go:391` 再追加一次——统一让 `Error()` 不拼 `(exit N)` 还是由 `CompleteRequest.ExitCode` 拼接需二选一并单测锁定：**选定方案：统一由 `MicrosandboxImageError` 保留结构化 `ExitCode`，`errMsg` 拼接一次 `(exit N)`，同时给 `execResult` 设置 `reportExitCode bool=false`（仅该路径禁用 `daemon.go` 额外 ExitCode 回填），从而 `final.ExitCode == nil`，`runner_dispatch.go` 不会重复追加，对话/运行详情/节点输出三处逐字节一致** | `internal/runner/daemon.go:1041,1126,868`、`internal/runner/exec.go`（`execResult` 定义处）、`internal/engine/runner_dispatch.go:383-401` |

> **重要实现校核（RunnerTaskEvent Seq 冲突风险）**：`AppendRunnerTaskEvents` 以 `(task_id, seq)` 去重（见 `internal/repo/runner_event_mysql_test.go:19`），后续 `executeSandboxProcess` 新建的 `eventBatcher` 从低 Seq 开始编号，若准备期占用 Seq 1..k 会导致后续前 k 条执行事件被当作重复丢弃！因此远端 LOOP 准备期**禁止**在 `executeTask` 早期向 `taskID` 发低 Seq 的 `RunnerTaskEvent`。正确且零冲突的做法：
> - 远端 LOOP 在任务派发前由控制面（`engine`）在派发节点任务前先发起环境镜像准备 RPC（或复用/扩展 `remoteWorkspacePreparation` 通道/新增轻量 `RunnerWorkspaceOperationPrepareImage` 控制面操作，复用现有 `image_progress` 回传机制），由控制面直接 `e.observe`/`AppendRunEvent` 写 run telemetry 与节点输出；或
> - Runner 在准备期仅把关键阶段进度与错误放进 `CompleteRequest`（完成时一次性可靠上报 `Error`/`ExitCode` 与日志摘要）以及运行中已有的 workspace 进度 WS 通道，不在 `StartTask` 前向 `runner_task_events` 写低 Seq 行。
> **本设计选定前者**：为 Microsandbox 在远端 LOOP 路径增加一个轻量、幂等（内部走同一 targetKey 单飞与缓存命中，重复调用零构建零导入）的准备工作区 RPC——直接复用现有 `RunnerWorkspaceOperationPrepare` 不合适（它会顺带 checkout/跑准备脚本，不能在无准备脚本时强制触发 checkout 语义变化），因此新增常量 `RunnerWorkspaceOperationPrepareImage = "prepare_image"`（纯镜像准备，不 checkout、不碰用户工作区文件），加入 `IsCancelableRunnerWorkspaceOperation` 使 `CancelWithCaller() == true`（天然支持控制面 `ctx` 取消 → `workspace.cancel` 到 Runner，复用 `control.go` 现成的 `image_progress` 进度回传和取消通道），并走 `requestWorkspaceCheckpoint`（或 `runnerControlHub.request`）已有的进度 observer 传输链。这样：
> 1. 控制面调用方 `ctx` 取消（包括 `/api/runs/:id/cancel` 触发的 `Engine.Cancel` → `Interrupt`/`runControlRequested` 取消 run ctx）会直接经 WS `workspace.cancel` 取消 Runner 端对应等待者——**不依赖 30s lease 轮询，也不占 task event Seq**；
> 2. 进度通过 `WithDockerBuildProgress` / `image_progress` 从 Runner 原路流回控制面，由控制面写 `e.observe`（含 `nodeID` 归属，直接进运行详情与节点输出日志）和 `AppendRunEvent`；
> 3. 对直接由 Runner 领取的非预先准备路径（例如未经过控制面预准备的旧式任务执行）仍在 `acquireTaskSandbox` 内兜底调用同一 preparer（已缓存即瞬时返回，不重复构建），确保任何执行路径都不会漏准备。

这个契约补充让各入口的进度与取消链路都建立在**现有、已验证**的 WS 机制上，避免自造事件序号与轮询。下面对「各入口完整调用链」汇总说明。

#### 4. 各入口完整链路映射（满足修改能力与 AC-01）

| 入口 | 冻结配方来源 | 镜像准备触发点与执行机 | 进度通道 | 取消通道 | 失败/取消展示 |
| --- | --- | --- | --- | --- | --- |
| 对话 `workbench_workspace_open` | `run.WorkflowSnapshot.SandboxSnapshot`（持久化冻结 run） | 工具内部调用 `workbench_workspace_tree` → `mainBotWorkspaceLease` → `MaterializeConversationWorkspace`/`PrepareConversationWorkspace` → `EnsureWorkspaceReady` → `remoteWorkspacePreparation`（新 `PrepareImage` 或 `Prepare` 内准备，见下）或本机 `acquireConversationEnvironment`。Runner 的 `prepareRunnerWorkspace` 内同样在 `acquireTaskSandbox` 前准备（对直接调 `Prepare` 的老入口兜底，二者因 targetKey 单飞/缓存而幂等） | 已有 `withAssistantDockerBuildProgress` + `WithDockerBuildProgress` → `workspace.image_progress` → `session.Notify`（`workspace_image_prepare` 工具项）+ run events | 调用方 turn ctx 取消 → `hub.request` 发送 `workspace.cancel`（因为 `Prepare`/`PrepareImage` 均在 `IsCancelableRunnerWorkspaceOperation` 中）→ Runner `requestCtx` 取消；本机则直接取消 local ctx | `MicrosandboxImageError.Error()` 经工具错误/`conversation_workspace_setup` 返回对话错误区；`workspace.msb_build.failed`/`msb_import.failed` 进入 `workspacePreparationProblems` 一致展示 |
| 对话原生工作区进程启动（handoff 后在工作区续接/打开） | `TrustedWorkspaceRequest` 填充的 `request.Sandbox`（冻结） | Runner `conversationProcess` → `factory(envCtx=procCtx)` → `acquireTaskSandbox` 新建前准备目标镜像（若上面 `PrepareImage` 已做好则此处为毫秒级缓存命中）。本机对话进程若走本机环境工厂同理 | `assistant_process.go` 在发送 `ConversationCLI` RPC 前执行 `ctx = withAssistantDockerBuildProgress(ctx, s)` → `runner_ws.go` 自动开启 `ObserveImageBuild` 和流式回传 | 对话「停止」→ `conversation_process` `op="stop"` → `proc.cancel()` 取消 `procCtx` → factory 等待取消；同时 start RPC 的调用方取消兜底 | `conversationProcess` 将错误写进 `ConversationProcessResult.Err`（`proc.err`）与 `WorkspaceErrorConversationProcess` 响应，错误文本即统一脱敏 `Error()` |
| 对话复用 `/api/assistant/tasks`（含 `PUT` 保存、`/run` 立即运行、定时触发 `runStoredAssistantTask`） | 保存任务只写 `assistant_tasks` 表，不触发准备（AC-01）；实际触发时走其创建的对话会话环境准备链路（同上两条） | `runStoredAssistantTask` 启动对话并进入工作区时走同一环境准备链路（FR-006 准入后） | 复用对话 `session.Notify` 进度与该会话 run events | 复用对话停止/取消入口（任务对话的生成停止/会话取消） | 复用对话错误展示与 `last_error`/`LastError` 既有记录逻辑（记录脱敏后的统一错误文本） |
| LOOP `/api/runs`（直接运行）、`/api/issues/:id/dispatch`（需求派发） | `run.WorkflowSnapshot.SandboxSnapshot`（创建 run 时冻结） | 准入与机器绑定完成后、首次创建环境前：远端由控制面在节点环境准备/派发前调用 `PrepareImage`（在准入后、任务执行前）；本机在 `acquireRunEnvironment`（`runEnvs` 未命中、`AcquireRunIn` 前）调用；Runner 侧 `acquireTaskSandbox` 保留兜底（防漏网且已缓存时零成本） | 控制面 `PrepareImage` 桥接 `e.observe(runID, nodeID, ...)`（`sandbox.image.building`/`sandbox.image.importing`/`sandbox.image.ready` 或 reuse 消息）；本机额外用 `withPreparationProgress` + 显式 `observe` | `/api/runs/:id/cancel` → `Engine.Cancel` → run ctx cancel / `RequestRunCancel` + `e.running[runID]` ctx cancel → 控制面等待 `PrepareImage` 的 ctx 取消 → `workspace.cancel` 到 Runner 取消该等待者；若该 run 是最后等待者则终止构建/导入并清理 | 准备失败直接令当前节点/环境获取失败并写入 `final.Error` 同级错误源（`run` 状态/错误按现有节点失败路径展示 `Error()`，`e.observe` 同步写节点输出），**不调用 `AcquireRunIn`/`OpenRemoteSandbox` 创建 Microsandbox VM**；取消时 run 保留现有取消流程的 `cancelled` 状态，不被误改成失败 |

> **关于控制面 `PrepareImage` 在远端 LOOP 的精确挂接位置**：
> `node_execute.go` 已有 `bindDockerWorkspace`（本机路径）与 `PrepareNodeWorkspace`（工作区准备）。为避免在没有准备脚本时改动 `PrepareNodeWorkspace` 的早退语义，建议为 Microsandbox 在节点环境获取（`acquireRunEnvironment` 调用点之前、`node_execute.go` 中执行节点准备环境的函数处）调用一个 `ensureTargetImageBeforeEnvironment(ctx, run, nodeID, snap)` 方法：
> - 仅当 `profile.Driver == microsandbox` 且环境不是直接复用的已运行沙箱时调用；
> - 远端：`requestWorkspaceCheckpoint(ctx, run, RunnerWorkspaceRequest{Operation: "prepare_image", Sandbox: runnerSandboxSpec, ...})`，ctx 同时挂 `procwatch`/进度桥把回传 `image_progress` 转成 `e.observe(runID, nodeID, ...)` 与 run events；
> - 本机：调用 `e.sandboxes.PrepareMicrosandboxImage(...)`，同样把进度回调转成 `e.observe` 与 `AppendRunEvent`；
> - 实现期具体行号在 `plan.md` 中对照最新 `dev`（含 FR-006 是否合入）校准，原则是「FR-006 准入/名额之后、首个 Microsandbox VM 创建之前，且绝不放在选型/预检/排队函数里」。

### 分层与代码落点

| 层或模块 | 本次职责 | 代码位置 |
| --- | --- | --- |
| Domain（纯模型/校验/常量） | `WorkspaceImageBuildProgress` 增加可选 `Tool`；新增 `RunnerWorkspaceOperationPrepareImage = "prepare_image"` 并加入 `IsCancelableRunnerWorkspaceOperation`；如需新错误码常量加 `WorkspaceErrorImagePrepare = "workspace_image_prepare"`；复用已有 `SandboxDriverMicrosandbox`、`MicrosandboxPlatformSupported`、`ValidateSandboxBuildContext`、`ValidateRelativeFilePath`、`ValidateFrozenSandbox`，不改 `RunnerVersionMicrosandbox`（保持 `0.14.0` 与其测试不变） | `internal/domain/runner_workspace.go`（不改 `runner_microsandbox.go` 的版本常量） |
| Runtime — 公共构建内核抽取（预备性小重构） | 从 `ensureDockerImage` 抽取实际执行 `docker build` 的私有 helper（保留原 `ensureDockerImage` 的查 tag、lock、legacy retag、`dockerBuildWatch` 默认 label 行为完全不变），支持调用方传入 `platform`、额外 progress step 文案覆盖和 `buildContextDir`；从 `prepareDockerfileBuildContext` 抽出在给定 `rootDir` 下写 Dockerfile 与 `Files` 的私有函数（原函数路径与跳过根 `Dockerfile` 逻辑不变） | `internal/runtime/sandbox_docker.go:1342-1433` |
| Runtime — 镜像准备核心（新增） | 目标平台计算、`RecipeKey`/`TargetRef`、本地 msb list/inspect 验证器、进程内 `inflight` 单飞与 listener 广播、引用计数与取消、跨进程 flock 与锁内二次命中、本地临时目录与清理上下文、JSON 索引原子写入 | `internal/runtime/sandbox_microsandbox_image.go`（新增） |
| Runtime — 标准转换接口与 Microsandbox 转换器（新增） | `ImageConverter` 接口、`BuiltDockerImage`、`TargetImageResult`、`DockerTargetConverter`（包装现有 `dockerImageCache.acquire`，保证 AC-21）、`MicrosandboxImageConverter`（arch 校验、`docker save`、`msb load`、本地验证、即时清理、独立解析复核）、`MicrosandboxImageError`、env 白名单与输出脱敏函数 | `internal/runtime/sandbox_image_converter.go`（新增） |
| Runtime — Manager 挂载 | `Manager` 在 `NewManagerWithLimit` 初始化 Microsandbox preparer（与 `m.root` 绑定），暴露 `PrepareMicrosandboxImage`；`OpenRemoteSandbox` 前无需改签名（Runner 侧显式调用准备）；`createDriverSandbox` 保持原样 | `internal/runtime/sandbox_manager.go` |
| Runner — 触发与取消/进度适配（新增小文件） | `Daemon.microsandboxImagePreparer()` 懒加载（复用 `daemon.go:1851` `microsandbox()` 懒加载模式，兼容 `&Daemon{}` 单测字面量；测试可注入 fake preparer 函数字段）；处理 `RunnerWorkspaceOperationPrepareImage` 返回目标 `ImageRef`；`acquireTaskSandbox` 在非共享新建和 `entry.sandbox == nil` 分支对 Microsandbox 先确保目标镜像（兜底层）并传递 `taskControl` 取消 watch 信号；新增 `prepare_image` 请求处理分支 | `internal/runner/microsandbox_image.go`（新增）、`internal/runner/run_sandbox.go:64-109`、`internal/runner/workspace.go:127` 附近（新增 `prepare_image` case 分发）、`internal/runner/workspace_preparation.go`（如需错误 code 映射） |
| Engine — 环境获取前准备与进度/错误桥接 | 本机 `acquireRunEnvironment` / `acquireConversationEnvironment` 在 `e.runEnvs` 未命中且 `profile.Driver == microsandbox` 时先准备目标镜像（拿到 ref 但不改 Docker/Native 逻辑）；远端增加 `ensureTargetImageBeforeEnvironment`（含进度回传写 `e.observe`/`AppendRunEvent`）；`remoteWorkspacePreparation` 支持 Microsandbox 镜像准备进度桥；`workspaceSandboxProfile` 已校验 Microsandbox 配方非空可继续复用 | `internal/engine/run_environment.go:149-210`、`internal/engine/workspace_preparation.go:54-93,125-156,249-273`、`internal/engine/node_execute.go:407-480`（新增并行的 Microsandbox 准备函数，不改 `bindDockerWorkspace` 的 Docker 逻辑） |
| HTTP API — 对话进度与错误面板 | `withAssistantDockerBuildProgress` 使用 `update.Tool`（非空时），无则沿用 `workspace_docker_build`；`assistant_process.go` 对 `ConversationCLI` 请求 ctx 调 `withAssistantDockerBuildProgress(ctx, s)`；`workspacePreparationStages` 增加 `msb_build`/`msb_import` | `internal/httpapi/assistant_workspace_build.go`、`internal/httpapi/assistant_process.go:115-155`、`internal/httpapi/assistant_run_view.go:420-424` |
| 前端 chatbot — 现有活动流文案 | `activityFace` 增加 `workspace_image_prepare` 分支：`face("workflow", "正在准备沙箱镜像", "已准备沙箱镜像", "Preparing sandbox image", "Prepared sandbox image")`；`activityDetail` 无需改动（既有逻辑会展示 `detail` 中的「本地构建镜像」「导入 Microsandbox 镜像」「复用 Microsandbox 镜像」）。不新增组件、不动样式、不加百分比 | `chatbot/src/activity.js:543` 附近及对应单测文件 |
| 测试 | `runtime`：key/缓存命中/失效/架构/导入成功即时清理/独立解析失败/失败与取消清理/并发合并/单独与最后取消/蜜罐脱敏/多标签与归属保护单测（fake command runner 记录每次 argv、可阻塞/模拟输出/注入退出码）；`runner`：接入时机（复用沙箱不触发、Native/Docker 不触发）、取消透传与状态映射；`engine`/`httpapi`：进度事件映射、三处错误文本一致、Docker/Native 回归、重试冻结配方；`chatbot`：`workspace_image_prepare` 文案与 detail 展示 | 同包 `*_test.go`（新增 `sandbox_microsandbox_image_test.go`、`sandbox_image_converter_test.go`，并扩展 runner/engine/httpapi 相关测试） |

### 非功能需求设计

| 需求 ID | 质量目标 | 设计响应 | 验证方式 |
| --- | --- | --- | --- |
| NFR-001（性能） | 缓存命中跳过构建和导入；同机同配方同架构首次并发只实际执行一次构建和一次导入；不设无依据耗时承诺；不增加独立任务调度或容量队列 | 缓存查询只有轻量 `msb image list`（必要时 inspect），无外部网络 pull；进程内 `inflight` map 合并 + flock 跨进程合并且锁内二次查缓存；无后台守护调度器、无队列服务、无模拟进度定时器（进度只在真实阶段开始/步骤/完成时发） | fake runner 计数：N 个并发请求（含对话工厂与 LOOP 两类包装）命中同一 key，`docker build` 次数 == 1 且 `msb load` 次数 == 1；完成后新请求命中，`build` 与 `load` 计数增量均为 0。实机验收在三种平台记录实际调用次数与运行时版本，不承诺秒数 |
| NFR-002（安全与隐私） | 沿用资产、项目、机器、工作区授权与相对路径校验；禁止自动注入宿主机凭据/个人令牌/运行时环境变量；日志错误不泄露敏感值、完整配方及上下文文件内容；复用不扩大权限 | 授权仍在原 `bindConversationWorkspace` / `canOpenConversationWorkspace` / run 项目与 Runner 权限检查中完成，缓存不存任何项目私有配置，只共享无状态基础镜像层。`key` 不含 env/配额，实例的 env/配额/工作区仍由原 `SandboxProfile`/实例目录隔离。构建/导入子进程 env 白名单、固定 argv 无 shell；上下文路径三重校验（`ValidateRelativeFilePath`、`ValidateSandboxBuildContext`、安全 root 句柄 `writeManagedFile`）；进度只用 `dockerBuildStep` 白名单步骤名，错误 Reason 多重脱敏并限量截断，绝不写 Dockerfile/Files 内容 | 蜜罐单测：Dockerfile 与 Files 中埋入可识别字符串、构建 stderr/stdout 打印 token/密码，断言 `Error()`、进度回调、run events、JSON 索引、`log` 输出均不含原文/蜜罐值；路径逃逸用例（`../x`、绝对路径、根 `Dockerfile` 冲突）拒绝；跨项目/他人私有沙箱请求沿用现有 403/404 测试回归 |
| NFR-003（可用性与可靠性） | 只发布已验证可用目标；失败或取消后的临时资源和未完成记录不能命中；清理异常保留可追查脱敏信息，不误报成功、不扩大删除范围、不中断其他使用者 | 目标登记与共享成功发布放在「导入验证 + 清理完成 + 独立解析复核」之后；取消/失败结果不写 JSON 索引，map 先删 entry 再唤醒等待者使后续新请求可重试；清理只操作本次随机 tag、精确临时路径和符合严格归属条件的半成品，且全在独立 cleanup ctx 中执行；清理异常汇总并发出脱敏告警/错误，绝不用 `-f` 或 ID 强删 | 故障注入测试：分别在 build、save、load、inspect/独立解析（清理后让 inspect 失败）注入失败与取消，断言 `Prepare` 返回对应错误/取消、无成功索引、下一次请求重新 build+load 次数增加 1；模拟「预置同 image 的第二 Docker tag」「其他任务正在使用的镜像」验证保留；清理命令返回错误时断言结果不谎报清理成功 |
| NFR-004（兼容与可维护性） | 复用现有上下文、Docker 构建、并发、进度与取消能力；架构与导入只在 Microsandbox 分支；保持 FR-005 选型、FR-006 准入、Docker 兼容规则、Native 行为；不新增页面/配置项/外部中转 | 公共代码仅抽取原 Docker 构建执行内核；Docker 分支转换器直接代理现有 `dockerImageCache.acquire`，`isolatedRuntimeImage`、`effectiveIsolatedDockerfile`、`legacyImage` 分支一行不改；Native 在入口直接短路；`createDriverSandbox` 不动；不新增 `AGENTFLOW_*` 配置环境变量（超时只沿用既有 `procwatch` 选项和固定安全上限，不新增用户配置项）；无新增 HTTP 页面路由（新增的内部控制操作 `prepare_image` 走既有 `/internal/runner-workspace` WS 通道，不暴露公网 API） | 运行现有测试：`go test ./internal/runtime/... ./internal/engine/... ./internal/httpapi/... ./internal/runner/... ./internal/domain/...`（重点回归 `sandbox_driver_ctor_test.go`、`sandbox_image_plan_test.go`、`retry_sandbox_test.go`、`sop_sandbox*_test.go`、`assistant_workspace_open_test.go`）+ AC-21 新增 Docker/Native 无额外提示断言 + `npm --prefix chatbot test` |

---

## 需求追踪与实施约束

### 需求追踪与验证

说明：
- 当前为开发方案设计节点，尚未实现代码，因此「已覆盖」指**设计机制与代码落点已覆盖该需求**；「待确认（依赖受阻）」指还需要 FR-006/FR-008 或三类实机环境才能取得端到端/真实运行时证据的项。
- 下表逐项列出 AC-01～AC-22，绝不把 fake runner 单测结果冒充真实环境实测证据。实施与验收阶段需为每条 AC 补「单测证据文件/用例名」与「实测环境（OS/Arch/msb 版本/运行时版本）+ 实测记录或受阻说明」。

| 需求 ID | 设计位置 | 验证方式 | 状态 |
| --- | --- | --- | --- |
| FR-007-01（总体） | 关键决策 D1～D5；用例 `PrepareMicrosandboxImage` 与 `runSharedBuild`；分层 Runtime 构建内核与 Microsandbox 准备器 | `internal/runtime` 构建与配方单测 + 三类执行机器实测 | 已覆盖（设计）；实机证据待实现后采集 |
| AC-01 触发时机 | D9、接口契约第 4 节（各入口链路映射）、图 1：`entry.sandbox != nil` / `e.runEnvs[run.ID]` 复用分支不触发准备；保存/偏好/选型/预检/排队路径零改动 | 单测：分别调用保存沙箱 API、偏好 API、SOP 选型/preflight、排队等待状态（`TryAdmit` 未通过/queued）断言 fake build/load 调用为 0；运行中环境二次打开断言调用为 0；通过后首次需要镜像调用为 1。端到端「FR-006 准入后」时序需 FR-006 联验 | 已覆盖（设计）；FR-006 准入时序端到端部分待确认（FR-006 未合入，依赖受阻） |
| AC-02 完整冻结配方 | D3/D5：只从 `SandboxSnapshot` / `RunnerSandboxSpec.Dockerfile`（优先 `spec.Dockerfile`，回退 legacy `Profile.Dockerfile`）读原文与 Files；独立临时 context 只写这些项；路径校验与 `writeManagedFile` | 单测：冻结实例后修改源沙箱 `Dockerfile.Content` 和 `Files`，准备原实例时断言 fake `docker build` 的 context 目录内文件树与冻结值逐字一致、路径保持相对原路径、无工作区其他文件 | 已覆盖（设计），单测可实现；实机交叉核对随 AC-03 实测 |
| AC-03 三类平台目标平台 | D3/D5：`MicrosandboxTargetPlatform` 映射 linux/amd64→`linux/amd64`、linux/arm64 与 darwin/arm64→`linux/arm64`；`docker build --platform`；本机执行（Runner 机器本地或平台本机）不推 registry | 单测平台映射表；实机在三类机器分别构建并导入带对应基础镜像的配方，检查 `msb` 目标平台为对应 `linux/amd64` 或 `linux/arm64` 且无 push 命令 | 已覆盖（设计）；三平台真实构建导入实测待环境（待确认，若缺机器按规则标受阻） |
| AC-04 不套用 Docker 兼容规则 | D2/D5：Microsandbox 不调 `dockerImageCache.acquire`/`isolatedRuntimeImage`/`effectiveIsolatedDockerfile`/legacy tag；目标 tag 独立 `agentflow-msb-img-` 前缀 | 单测：令配方与 `runtime.IsolatedDockerfile` 完全一致、设置 `AGENTFLOW_ISOLATED_IMAGE`、并预放普通 Docker 缓存 tag/历史 tag，断言 Microsandbox 未命中时仍执行 `docker build`（`build` 计数 +1、`msb load` 计数 +1）且中间引用与目标引用均非预置 tag，原 Docker tag 未改动 | 已覆盖（设计），单测可直接验证 |
| FR-007-02（总体） | D1/D2/D6：`ImageConverter` 接口在分支实现；Docker 适配器直接返回原引用；Microsandbox 转换器负责转换全流程 | 接口契约单测 + Microsandbox 实测 | 已覆盖（设计） |
| AC-05 转换成功与即时清理 | D6/D11、用例 `Convert` 步骤 1～8：导入初验 → 立即清理中间 tag/tar/临时目录 → 再次 `msb` 独立解析复核 → 写索引交付 | 单测：fake runner 断言 `msb load` 成功后才调用 `docker image rm <tmpTag>`，且成功返回前 `tmpTag` 已删除、临时目录不存在、`list/inspect` 复核在 `docker image rm` 之后执行；实机实测 `docker images` 无中间 tag、文件系统无 tar/build 目录，删 Docker 中间产物后 `msb` 仍能 inspect/使用目标引用 | 已覆盖（设计）；本机 `msb` 真实导入实测因沙箱 mount 限制受阻，需真实执行机实测（待确认） |
| AC-06 架构不兼容 | D6：Microsandbox 转换器导入前 `docker image inspect` arch 比对 + msb 自身 arch 报错归一；`MicrosandboxImageError` 展示实际与目标平台 | 单测：构造 `amd64` 构建产物在 `arm64` 目标平台，断言返回 `Stage=arch`、消息同时含 `amd64` 与 `arm64`、不调用 `msb load`、不登记索引、清理中间 tag。实机在 ARM64 机器用 `FROM --platform=linux/amd64` 配方验证真实检查与提示 | 已覆盖（设计），核心分支单测可完整验证；实机交叉验证随 AC-03 实测（待环境确认） |
| AC-07 导入失败后重新构建 | 图 2 失败清理、D11、用例失败恢复：load/验证失败清理临时资源、不登记索引；下次未命中完整重跑 build+load，不续传残留中间镜像；BuildKit 底层缓存允许复用 | 单测：第一次 `msb load` 返回非 0（或 inspect 失败），第二次同配方请求成功 → 断言 `docker build` 实际调用 2 次、`msb load` 实际调用 2 次，第一次临时目录/tar/tag 已清理，失败期间无索引写入 | 已覆盖（设计），单测可直接验证 |
| FR-007-03（总体） | D3/D4/D7/D8：`targetKey`、本机 msb 真源缓存、单飞合并、共享结果扇出 | 并发与缓存单测 + 对话/LOOP 交叉实测 | 已覆盖（设计） |
| AC-08 对话与 LOOP 互相复用 | 同一 `MicrosandboxImagePreparer`（Runner 上同一状态根与同一进程 map；平台本机同一 Manager）+ 稳定 targetRef | 单测：模拟对话准备完成且中间 tag 已清理后，同机同配方 LOOP 请求 → `build`/`load` 计数不增且返回同一 `ImageRef`；反向（LOOP→对话）同样断言。实机在对话与 LOOP 两个入口交叉实测并记录调用次数 | 已覆盖（设计）；对话+LOOP 端到端与实机镜像引用一致性待实机/联合环境验证（待确认） |
| AC-09 不同资产与运行配置 | D3：key 不含名称/说明/env/配额/文件顺序；运行时 env/配额/工作区仍留在各实例 `SandboxProfile`/目录中 | 单测：`DockerfileDefinition` 相同仅 `ID`/`Name` 或 profile `Environment`/`CPUMillicores`/`MemoryMiB`/`StorageMiB` 不同、以及 `Files` 构造顺序不同 → `TargetRef` 相同且只构建导入一次；检查返回结果不携带、不共享其他实例 env/配额/工作区 | 已覆盖（设计），单测可直接验证 |
| AC-10 配方变化 | D3 哈希输入含 Content 与排序后全部路径+内容；新 key 生成新 tag 不触碰旧 tag | 单测：已有配方 A 有效缓存后，分别改正文、加文件、删文件、改文件路径、改文件内容生成 B～F → 各自均不命中 A 的 ref（`build`+1、`load`+1 得到新 ref），且配方 A 的目标 ref 在 msb（fake 本地库）中仍存在且未删 | 已覆盖（设计），单测可直接验证 |
| AC-11 跨机器或跨架构 | D3/D4：缓存真源为各机本地 msb 库（无中心缓存读取）；key 与目标 tag 计算基于本机 `targetPlatform`；入口权限由原检查执行 | 单测：两个不同 `root` 的 preparer（模拟机器 A、B）各自独立缓存，B 不读 A 文件也不命中；同 preparer 上不同目标平台参数 key 不同。实机跨两台同/异架构机器用同配方验证各自本地准备 | 已覆盖（设计）；实机跨机验收待环境（待确认） |
| AC-12 已登记镜像失效 | D4：索引非权威，命中以实时 msb list/inspect 为准；失效只忽略索引不删不明镜像 | 单测：先成功建缓存，再从 fake msb 本地库删掉目标镜像（保留磁盘 `.json` 索引），再次请求 → 判未命中并重新 build+load 生成有效目标；另放归属不明的非受管 tag，断言从不调用 `msb image remove` 删除它 | 已覆盖（设计），单测可直接验证 |
| AC-13 相同配方并发首次准备 | D7/D8：`inflight` map 单飞 + 进度 listener 广播 + flock 内二次命中；完成前不返回 | 单测：`t.Parallel`/barrier 同时发起 16 个同 key 请求（混用模拟对话 ctx 与 LOOP ctx）→ fake `docker build` 次数 == 1、`msb load` 次数 == 1，所有请求收到同一已验证 ref，无一在 load 完成前返回 | 已覆盖（设计），单测（含 `-race`）可直接验证 |
| AC-14 共享准备失败 | D7：`MicrosandboxImageError` 存于 entry 共享给当前等待者；worker 退出先 `delete(inflight, key)` 再 `close(done)` | 单测：N 个请求同时等待一次注定失败的 build（或 load），断言全部收到相同 `Error()` 字符串与 `Stage`，且 build 总次数为 1（非各自重试重建）；随后单独再发一次请求 → 触发新一轮 build（计数变 2）且不被旧失败污染 | 已覆盖（设计），单测可直接验证 |
| FR-007-04（总体） | D10、接口契约第 3 节、分层 HTTP API/chatbot/Engine/Runner | 事件流断言单测 + 三类场景集成测试 | 已覆盖（设计） |
| AC-15 展示实际执行阶段 | D10：`Tool="workspace_image_prepare"`，`Step` 真实阶段文案「本地构建镜像」「导入 Microsandbox 镜像」，缓存命中只发复用提示；`workspace.msb_build.*`/`msb_import.*` 与 `sandbox.image.*` 事件；无编号无百分比 | 单测：捕获 `WithDockerBuildProgress` 回调序列与 run event 序列，断言顺序含且仅含真实执行的阶段；缓存命中时只有复用消息，无 build/import 消息。前端 vitest 断言 `activityDetail` 显示原文 detail | 已覆盖（设计），单测/前端测试可直接验证 |
| AC-16 区分构建与导入失败 | `MicrosandboxImageError`（`SubStage` base_pull vs instruction、`Stage=import`）统一格式化；`procwatch` 自动多行 tail 不透传；退出码仅在有真实 `ExitCode` 时拼一次（`reportExitCode=false` 防重）；失败路径在 `AcquireRunIn`/`OpenRemoteSandbox` 之前返回，不创建沙箱/VM | 单测：分别模拟 `docker build` 在 `FROM` metadata 阶段退出码 7、在 `RUN` 步骤退出码 42、`msb load` 退出码 3；断言对话错误文本、`AppendRunEvent`/`e.observe` 失败事件消息、`runner_dispatch` 得到的节点失败错误消息三者都包含正确阶段名与脱敏原因、退出码仅出现一次且无 `(exit 0)` 误判；fake 沙箱工厂未被调用、未调用 Docker/Native/其他机器 fallback | 已覆盖（设计），单测/集成测试可验证；实机三种故障场景随实机验收记录（待环境确认） |
| AC-17 单独取消共享请求 | D7：各自 `select` 取消信号与 `entry.done`；listener 独立注销；`waiters--` 后仍 >0 不动共享 worker | 单测（`-race`）：两个等待者 A（先发）B（后发），阻塞 fake build 期间分别取消 A（或 B）→ 被取消者在 100ms 内返回 `context.Canceled`（LOOP 包装测试其返回 `RunnerTaskCanceled`），取消后即使共享成功也不返回成功 ref；另一请求正常收到有效 ref，`build`/`load` 计数各仍为 1，进行中未清理临时产物 | 已覆盖（设计），单测可直接验证 |
| AC-18 最后请求在构建期间取消 | D7：最后离开触发 `cancel(sharedCtx)` → `procwatch` killGroup 杀 `docker build` → `defer cleanup` 用独立 cleanup ctx；取消状态映射 | 单测：1 个请求在 fake `docker build` 阻塞时通过对话 ctx 取消（模拟对话停止）和 LOOP taskControl 取消两种入口分别触发 → 子进程 ctx 被取消、worker 进入清理、`msb load` 调用次数为 0、无索引、临时目录/tag 清理调用发生，调用方拿到取消状态；随后新请求重新完整 build+load | 已覆盖（设计）；Runner WS `workspace.cancel` 全链路取消集成测试验证两入口；真实进程组终止随实机测试确认 |
| AC-19 最后请求在导入期间取消 | 同 AC-18，取消发生在 `docker save` 或 `msb load` 阶段；已登记后取消不删目标 | 单测：导入 fake 阻塞时最后请求取消 → `msb load` 进程 ctx 取消、目标不登记、清理本次资源、返回取消；排除阻塞后下次请求重新 build+load。另测共享任务已成功写入 entry 结果并 close `done` 后，某请求随后取消 → 不触发任何 `docker image rm` 或 `msb image remove` 删除目标 ref | 已覆盖（设计），单测与 Runner 集成测试可验证；实机大镜像导入中取消验证随实机记录（待环境确认） |
| AC-20 重试原运行与采用新配置 | 现有冻结机制（`run.WorkflowSnapshot.SandboxSnapshot`、`RunnerSandboxSpec` 来自持久化快照，`RetryContext` 不换快照）+ key 按内容哈希 | 回归测试：用旧 Dockerfile 跑 run 导致准备失败 → 修改源沙箱资产 Dockerfile → 调 `RetryContext` / `/api/runs/:id/retry` 断言传给 preparer 的 `Content`/`Files` 仍为旧冻结值（临时故障排除后可成功）；新建 run → preparer 收到新 Dockerfile 且因 key 不同重新构建导入 | 已覆盖（设计），回归测试可验证 |
| AC-21 其他驱动回归 | D2/D10：Docker 分支直接代理 `dockerImageCache.acquire`，进度 `Tool` 为空（沿用 `workspace_docker_build`），无 `workspace_image_prepare` 与导入事件；Native 直接跳过 | 运行现有 Docker/Native 测试 + 新增断言：内置配方预置 `AGENTFLOW_ISOLATED_IMAGE` 存在时 Docker 直接返回预置 ref 不 build；自定义配方沿用缓存 tag/legacy retag 规则；Docker 全流程不出现「导入 Microsandbox 镜像」或 `workspace_image_prepare` 事件；Native 全程 build/load 调用 0 | 已覆盖（设计），现有回归+新增断言可直接验证 |
| AC-22 清理隔离 | D11：`docker image rm <本次唯一随机 tag>`（无 `-f`）、半成品 `msb image remove`（无 `-f` 且仅归属确认本次新建）、只删自身 `build-<rand>`；绝不调用 `prune`/`rmi -f`/按 ID 强删 | 单测 fake `docker`/`msb` 断言发出的所有删除命令严格匹配允许集合；场景预置：同 image ID 另有 `docker` 沙箱 tag 和用户手工 tag、普通 `agentflow-cache-*` 成品、其他任务镜像、公共构建层、工作区及未提交文件 → 在导入成功、构建失败、转换失败、最后取消四场景下，断言除本次 `agentflow-msb-tmp-<rand>` tag 与自身临时目录外全部原样保留 | 已覆盖（设计），单测可直接验证；实机多标签共存验证随实机记录（待环境确认） |
| NFR-001 | 非功能需求设计表 NFR-001 | 并发调用次数计数单测 + 缓存命中零构建导入实测 | 已覆盖（设计） |
| NFR-002 | 非功能需求设计表 NFR-002 + 接口契约安全约束 | 蜜罐脱敏单测、路径逃逸拒绝测试、env 白名单断言、现有权限测试回归 | 已覆盖（设计） |
| NFR-003 | 非功能需求设计表 NFR-003 + 清理上下文独立决策 | 清理异常/验证失败故障注入单测，确认不登记不误报不扩大删除 | 已覆盖（设计） |
| NFR-004 | 非功能需求设计表 NFR-004 + D1/D2 | 全量相关 Go 包测试 + chatbot vitest + `make coverage-go`（项目 85% 门禁） | 已覆盖（设计） |
| 联合验收：与 FR-008、FR-012 在对话和 LOOP 用目标引用创建虚拟机，VM 内核对工具与 `COPY` 文件内容 | 接口契约第 4 节；`ImagePrepareResult.ImageRef` 交付给 FR-008 环境创建 seam；`msb run --pull never` 约束提示 | 实机在 Linux x86_64 / Linux ARM64 / Apple Silicon macOS 上，对话与 LOOP 各创建 VM，执行工具并核对 Dockerfile `COPY` 的文件内容 | 待确认（当前受阻：FR-008 沙箱工厂未实现、`createDriverSandbox` 明确不支持 microsandbox，FR-006 亦未合入；严禁用 Docker/Native 替代冒充通过） |

### 实施约束

以下约束直接影响 `plan.md` 的任务拆分与执行顺序（不是任务清单本身）：

1. **分支与基线**：
   - 从最新 `origin/dev` 建工作分支（当前环境已准备 `feature/requirement-11-20261231-1538`，起点 `9ff24981`）。`plan.md` 执行第 0 步必须重新 `git fetch origin dev` 并检查两点：
     a. `origin/dev` 是否仍指向 `9ff24981` 或已包含新提交，若有则快进/变基同步；
     b. **FR-006 是否已合入**：grep `Microsandbox` 准入、名额与交接逻辑（替换 `cloud_pool.go:278`、`runner_auto_assign.go:128`、`sop_sandbox.go:66` 等注释处的新实现）。若已合入，必须把 Microsandbox 镜像准备调用点严格放在 FR-006 准入通过并获得名额之后、`AcquireRunIn`/`OpenRemoteSandbox`（或 FR-006 的 VM 启动交接）之前，不能沿用未合入基线上的猜测位置；若仍未合入，按需求「处理方案」实现独立的可单测准备服务与上述现有点位挂接，并在交付报告中写明联合验收受阻项。
2. **保护 FR-008 边界与版本常量**：
   - 不修改 `createDriverSandbox` 的 `microsandbox` 不支持返回，不修改 `TestCreateDriverSandboxMicrosandboxNotImplemented`，不把 `microsandbox` 塞入 `NativeSandboxDriver` 或 `dockerSandbox` 路径。
   - 不修改 `domain.RunnerVersionMicrosandbox = "0.14.0"`（`internal/runner/microsandbox_test.go:468` 等断言依赖它）；新增的 `prepare_image` 是走 WS 的工作区操作字符串，按项目既有惯例（新 Runner 先支持、旧 Runner 对未知 operation 走 default 返回不支持/报错）做能力协商：控制面在调用 `prepare_image` 前可优先依赖 `Runner` 版本号新常量（例如新增 `RunnerVersionMicrosandboxImagePrep = "0.15.0"` 并将 `internal/runner/daemon.go:1846` 的 `runnerVersion` 提至 `0.15.0`，同时把 `microsandbox_test.go:468` 断言同步为新常量——这不会改动 `domain.RunnerVersionMicrosandbox` 本身；或在 `Runner` 上新增显式能力字段并在注册/心跳上报）。两种做法任选其一，但必须在 `plan.md` 中写死并同步所有引用 `runnerVersion` 的测试，避免漏改导致编译/测试失败。若选择提升 `runnerVersion`，版本判断 helper `SupportsMicrosandboxImagePrep()` 放进 `internal/domain/runner.go`（符合版本方法集中定义惯例）。
   - 给 Runner 派发 Microsandbox 任务前检查 `runner.SupportsMicrosandboxImagePrep()`（若采用版本方案）可避免把任务派给尚未支持镜像准备的 0.14.0 Runner 而在很晚才报 `unsupported driver`；该检查只针对 **Microsandbox 沙箱的运行期环境准备**，不改变 FR-005 选型/预检候选资格（不影响 `sop_sandbox.go` 的选型规则与 FR-006 域）。
3. **无 SQL、无新增 HTTP 用户面接口、无配置项**：
   - 不碰 `migrations/` 与 `internal/repo`；不新增 `ensureXxx` 自愈函数。
   - `prepare_image` 走既有 Runner WS 控制协议和 `handleRunnerWorkspaceRelay`（`runner_ws.go`）转发链路——实施时必须确认 `workspace_checkpoint_transport.go` 的白名单（第 161 行附近枚举了允许通过 checkpoint transport 的 operation）把 `RunnerWorkspaceOperationPrepareImage` 加进去并纳入 `interactive`/长请求分支，否则 `requestWorkspaceCheckpoint` 会在客户端侧直接拒绝该 operation！这是接入该 RPC 的关键前置检查点。
   - 不新增 `AGENTFLOW_*` 环境配置或 UI 设置项。
4. **实现顺序建议（预备性重构与行为变更分离验证）**：
   - 第一步先做 `sandbox_docker.go` 纯抽取重构（不改行为），跑 `go test ./internal/runtime -run 'Docker|Image|Sandbox' -count=1` 确认 Docker 既有行为零变化，再在其上写 Microsandbox 构建/转换。
   - 第二步实现无 I/O 副作用的纯函数（key/targetRef/平台映射/脱敏/`MicrosandboxImageError.Error()`）及 `msb`/`docker` 命令执行器接口抽象（便于 fake 注入），再实现单飞协调器与清理，最后接 Runner/Engine/HTTP/chatbot。
5. **并发与竞态验证**：
   - 所有单飞、refcount、listener 注册/注销、map 删除与 `close(done)` 的顺序必须在 `go test -race ./internal/runtime/... ./internal/runner/...` 下零竞态通过。
   - 清理路径严禁把可被取消的父 ctx 传给 `exec.CommandContext`；`RemoveAll` 前必须做固定根目录 + `filepath.Rel` + basename 前缀三重检查，绝不跟随 symlink（`build-<rand>` 目录由本进程 `MkdirTemp`/随机 mkdir 创建，不经过用户可写目录）。
6. **进度与错误一致性红线**：
   - `MicrosandboxImageError` 文本只格式化一次，对话错误区、`workspacePreparationProblems`、run event、`e.observe`、LOOP 节点错误都引用同一个字符串结果；禁止各处再包一层不同前缀导致「三处不一致」。
   - 严禁 `(exit 0)` 出现在失败消息上，也严禁取消被当作普通失败渲染。若走 `CompleteRequest.ExitCode` 字段自动拼接路径（`runner_dispatch.go:391`），则 `errMsg` 内不再手工拼 `(exit N)`；若走 `errMsg` 内拼（推荐本设计前述 `reportExitCode=false` 方案），则 `ExitCode` 保持 nil。两种只能选一种，单测必须断言 `strings.Count(msg, "(exit ") == 1`。
7. **覆盖率与测试命令**：
   - 仓库 `Makefile` 规定测试命令为 `GOCACHE=/tmp/agentflow-gocache go test -p=16 ./... -count=1 -timeout=4m`（即 `make test`），并支持单包定向测试；覆盖率门禁见 `make coverage-go`（`scripts/coverage-go.sh --min 85`）——新增代码分支多，必须为正常、失效、各阶段失败、单独取消、最后取消、清理异常、脱敏蜜罐补齐单测，避免拉低包覆盖率。
   - 若改 `chatbot/src/activity.js`，需同步更新/新增 chatbot vitest 用例并执行 `npm --prefix chatbot test`（或 `coverage`）。前端仅加文案分支，不需跑重型 e2e。
8. **验收证据与交付边界**：
   - 验收报告逐项记录 AC-01～AC-22：明确区分「模拟（fake runner / 单测）结果」与「真实环境实测结果」，实机记录操作系统、架构、Docker 版本、msb 版本、目标运行时版本、构建与导入次数、阶段事件流、取消时序、清理前后镜像/tag/目录清单。
   - 真实导入、即时清理后 msb 独立解析、对话↔LOOP 后续复用若因环境或运行时限制证据不足，必须标记「受阻」，**禁止**把中间镜像长期保留作为变通方案。
   - 与 FR-008、FR-012 的 VM 启动、工具执行、Dockerfile `COPY` 文件内容核对单列「待验证（依赖 FR-008/FR-012）」，镜像准备成功不能替代虚拟机启动验证；同时提醒 FR-008 使用 `--pull never` 或等效参数确保本地目标缺失时 fail-fast 而非去外部仓库拉取。
   - 代码完成验收后向 `dev` 发起 PR 并汇总交付，不自动合并。
