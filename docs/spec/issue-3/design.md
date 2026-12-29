# Design: 执行机器 Microsandbox 就绪探测与状态展示（FR-004）

- 平台工作项：`loop-forge-fr-004-microsandbox-readiness`
- 仓库：`LoopForge`（基线分支 `dev`，提交 `a2e927e`，工作分支 `feature/requirement-3-20261229-0612`）。下文代码路径均为仓库内相对路径。
- 依据：`docs/spec/requirement.md`（即 Q1–Q18 最终澄清与 AC-01～AC-11）、`microsandbox-product-prd-v0.2.md` FR-004、12 月 29 日紧凑原型 `web/05-execution-runners-v2.js` 与 `web/05-microsandbox-v2.css`。冲突时以 Q1–Q18 最终澄清为准。

## Context

### 代码现状（dev 基线核对结果）

1. **FR-001 已落地资产层驱动枚举，执行与探测尚未落地**：
   - `internal/domain/assets.go` 已有 `SandboxDriverMicrosandbox = "microsandbox"`，配置校验允许 Dockerfile、CPU/内存上限、禁用特权与只读根文件系统；`internal/domain/sandbox_switch.go` 有切换规则；`web/app/assets.js` 有沙箱配置入口。
   - `internal/runtime/`、`internal/engine/` 尚无 Microsandbox 运行时驱动或 `msb` 调用；`Runner` 模型、注册/心跳协议（`domain.RunnerHeartbeat`、`runnerRegister`）均无 Microsandbox 就绪对象。FR-005/FR-006 的自动选型、排队、资源准入尚未接入 Microsandbox。
2. **Runner 注册、心跳与在线判定现状**：
   - 路由同时挂载 `/api/runners/*` 与 `/runners/*`（`internal/httpapi/server.go:700-750`）。`runnerRegister`（`internal/httpapi/runners.go:822`）支持 bootstrap token / 绑定码鉴权，续注册（`renew`）复用 `runner.ID` 并轮换 session token；`runnerHeartbeat`（`:955`）使用 session token 鉴权，请求体为 `domain.RunnerHeartbeat`。
   - Runner 守护进程（`internal/runner/daemon.go`）：`startHeartbeats`（`:466`）默认每 30s（`cfg.HeartbeatInterval`）调用 `heartbeat`（`:504`），HTTP 超时 20s；`registerLocked`（`:353`）与 `reregister`（`:398`）负责注册/重注册。当前 `runnerVersion = domain.RunnerVersionDockerExit = "0.13.8"`（`:1734`）。已有 `wakeHeartbeat` 非阻塞唤醒模式。
   - 在线判定：sweeper 每 15s 调 `MarkOfflineRunners(runnerOfflineThreshold, now)`，`runnerOfflineThreshold = 90s`（`internal/httpapi/runners.go:85-87`）；主动断开走 `MarkRunnerOffline`。这些阈值与任务租约（`runnerTaskLeaseTTL = 120s`）、其他沙箱门槛（如 `RunnerVersionDefaultSelection = "0.8.0"`）、Agent CLI 刷新规则均保持不变。
   - 数据层约束（`AGENTS.md`）：`runnerRow`（`internal/repo/models.go:542`，`runners` 表）归属 `RunnersRepo`；`engineInstanceRow`（`:674`，`engine_instances` 表）归属 `EngineInstancesRepo`；方法不得挂在 `Store` 上。`autoMigrateIncremental`（`internal/repo/automigrate.go`）在启动时仅补齐 `allModels()` 中缺失的表/列/索引；数据/增量 SQL 脚本放 `migrations/NNN_*.sql`（当前最大序号 057，幂等 `information_schema` 写法参考 `053_runner_display_name.sql`）。
   - 权限与脱敏现状：`GET /api/runners`（`runners.go:226-269`）存在**未登录或平台管理员不带 `mine`/`projectId` 直接返回 `PublicRunners(repo.Runners())` 的公开分支**；用户视图走 `RunnersForUser(userID, projectID)` 与 `runnerViewForUser`（非所有者清空 `SharedProjectIDs`、`Labels`、`Runtimes.BinaryPath`）。`RunnersForUser` 中 `CanUseInProject = shared`，其中 `shared = writable && runnerSharedByWritableOwner(...)`：当前用户是未归档项目的可写成员、机器已共享给该项目且机器所有者仍是该项目可写成员。`CanUseRunner(runner, projectID, userID)` 在项目内也使用同一谓词。检查更新接口 `runnerMaintenance`（`internal/httpapi/runner_maintenance.go:14-38`）强制 `runner.OwnerUserID == user.ID`（非所有者 403），且要求 `SupportsCLISettings()`（Runner ≥ `0.10.2`）。前端检查更新按钮仅对非共享（所有者本人）机器渲染（`web/app/runners.js:532`）。
3. **平台执行节点构成（Q9/Q18 的关键现状）**：平台机器在代码上不是一个 `runners` 行，而是三类实际执行后端的聚合（参考 `internal/engine/runner_auto_assign.go:47-65` `platformAutoCandidates` 与 `internal/engine/cloud_pool.go`）：
   - **本地执行节点**：当前进程 `executeRuns == true`（`e.executes()`，即 `localPlatformOnline()` 的本地部分），在自动分配中以 `runner.ID == ""` 的候选表示。当 `pool.Required && pool.serves(projectID)` 时本地节点不参与该项目调度。
   - **独立 worker 进程节点**：`AGENTFLOW_ROLE=worker` 或 `all` 的进程，通过 `EngineInstancesRepo.HeartbeatEngineInstance`（`internal/repo/engine_instances.go:24`）周期写入 `engine_instances`（`instance_id` 默认 `hostname-pid`，`lease_until` 为租约到期时间，默认租约 30s、每 `leaseTTL/3` ≈10s 心跳一次，`StartInstanceHeartbeat` 首次同步写库，见 `internal/engine/run_control.go:167-221`）。进程存活即在线的现有判据为 `lease_until > now`。
   - **云端池 Runner 节点**：`runners` 表中 `OwnerUserID == 0` 且带 `pool.Label` 标签、满足 `poolRunnerCapable`（含 `SupportsReportedOutputs`/`SupportsIntegrate` 等版本检查）的注册 Runner；项目范围由 `cloudPool.serves(projectID)`（`pool.Projects` 含项目 ID 或 `"*"`）决定。它们就是普通的 `Runner` 客户端，走 `/runners/register` 与 `/runners/heartbeat`，只是 `OwnerUserID=0` 不会出现在 `RunnersForUser` 里。
4. **前端与原型现状**：
   - `web/app/runners.js` 的 `refreshRunners`（`:77`）并行请求 `GET /api/runners?projectId=...`（无项目时 `?mine=1`）与 `GET /api/runners/default?projectId=...`；`renderRunnersView` 每 15s 自动刷新（`:610-612` 的 `15000` 定时器）。
   - 个人/共享卡片头部当前第 2 行是 `<small>系统 · 架构 · Runner 版本</small>`（`:529`），紧随其后是 `${runnerLoadHTML(r)}`（`:530`）；平台卡片 `platformRunnerCardHTML`（`:363-382`）标题 `.runner-card-name` 下直接是 `${runnerLoadHTML(runner)}`。
   - `#runnerPoolStatus`（`:455-480`）在 `projectMode === 'auto'` 时显示 `${usable} 台在线机器可用`，现有 `usable` 按 `canUseInProject && !runnerDefaultBlocker(r)` 计算（旧逻辑，本需求不改它，只在其后追加 Microsandbox 汇总）。
   - 12 月 29 日较新紧凑原型（zip 中 `c20d.../web.zip` 的 `05-execution-runners-v2.js`，另一个 `d43e...` 为旧展开块版）要求：紧凑状态行 `.runner-msb-line`、状态色 `--hui-success`/`--hui-warn`/`--hui-muted`、缺失段红色 `--hui-error`、平台行在标题下方负载上方。**原型有两个明确不可照搬的实现**：① `MIN_VERSION = '0.15.0'` 硬编码示例值（Q4 明确不采用）；② 个人/共享卡片通过 DOM 注入 + `byName`（`r.name`）匹配机器（违反 AC-10“同名机器不串用诊断”）。原型数据里的 `msb: {state, kvm, runtime, dockerBuild, runnerOk, summary}` 形状也不足以表达“未探测/未确认”（Q7/Q13），本设计改为显式三态四项明细 + 派生视图，但沿用其行内文案风格、CSS 类名与配色 token（`--hui-*` 均已定义于 `web/app/harness-ui.css`）。

### 设计期真实机器探测记录（只读命令，未改宿主机、未加 `--fix`）

在开发容器宿主机（Linux `x86_64`，Fedora，Docker Engine 29.10.2）实测，作为解析器与 Docker 检测设计依据（**仅设计期命令验证，不替代实现阶段验收证据**）：

| 探测项 | 命令 | 实测结果 | 结论与对设计的约束 |
| --- | --- | --- | --- |
| msb 版本 | `msb --version` | 退出码 0，输出 `msb 0.8.6` | 版本解析兼容 `msb 0.8.6` / `v0.8.6` 形式 |
| 宿主机 doctor | `msb doctor`（不带参数） | 退出码 0，**stdout 为空，报告写在 stderr**；含 `• MSB_HOME /home/.../.microsandbox`（信息行）、`✓ msb ...`、`✓ libkrunfw ...`、`✓ CPU virt vmx`、`✓ KVM device /dev/kvm`、`✓ KVM access read/write`、`✓ KVM APICv ...`、`✓ Host setup is ready.` | 必须同时读取 stdout 和 stderr；解析 `✓`/`✗` 标记与标签；原始 stderr 含宿主机绝对路径（`MSB_HOME`、库路径），**禁止直接回传原文**，只能映射到白名单标签与固定原因码 |
| doctor JSON 参数 | `msb doctor --format json` | 退出码 2，clap 报错缺少 `<--sandbox ...\|--all>` | 0.8.6 的 `--format json` 是“指定沙箱诊断”而非宿主机检查；不得用 `--sandbox`/`--all` 替代宿主机检查（会涉及用户已有沙箱）。宿主机检查用无参 `msb doctor` 文本解析 |
| 本机 Docker 上下文 | `docker context inspect --format '{{.Name}} {{.Endpoints.docker.Host}}'` | `default unix:///var/run/docker.sock` | 有效 endpoint 非 `unix://` 判“仅远程 Docker 可用”不通过 |
| 守护进程状态 | `docker info --format '{{.ServerVersion}} {{.Driver}} {{.OSType}} {{.Architecture}}'` | `29.10.2 overlayfs linux x86_64` | `docker info` 成功即证明守护进程可达且当前执行 UID 有 socket 访问权限；错误文本分类权限不足与未启动 |
| 构建与导出（不落盘） | `printf 'FROM scratch\n' \| timeout 15 docker buildx build --call=check -o type=oci,dest=/dev/null -` | 退出码 0，耗时约 **0.44s**；日志走完 `#1 load build definition`、`#3 exporting to oci image format`、`#3 exporting layers done`（0 层）、`sending tarball done` 与 `Check complete` | `--call=check` 配 `FROM scratch`（内建伪镜像不拉取）+ `-o type=oci,dest=/dev/null` 可实际驱动 BuildKit 会话与 OCI exporter 校验构建/导出链路，**不拉取层、不执行 RUN、不向 docker daemon load 镜像、不写出文件**；满足“不构建测试镜像”约束。构建/导出阶段失败按 buildx `#N ERROR` 所在阶段与 exporter 关键字分类 |

设计期未做（如实记录，留实现阶段补齐）：真实 `/dev/kvm` 权限剥离实验（避免改动共享机设备权限）、arm64 实机（本机为 amd64，arm64 以单测别名/交叉编译覆盖）、macOS/Windows 实机、msb 最低版本全量虚拟机启动兼容性矩阵（受 FR-007 运行链路未落地限制，见未决问题）。

## 设计范围与关键决策

### 设计范围

**Goals:**
1. 提供自托管 Linux Runner 与平台执行节点（本地执行进程、worker 进程、云端池 Runner）**完全复用同一份代码**的四项本地探测：Linux KVM（`/dev/kvm` + 实际执行身份的 `msb doctor` 权限/自检结果）、Microsandbox 运行时（`msb` CLI 存在、`msbVersion` ≥ 服务端下发的 `minMsbVersion`、一次 `msb doctor` 宿主机运行时依赖与健康检查）、本地 Docker 构建与导出能力（本机 `unix://` 守护进程、当前 UID 访问权限、buildx 构建与 OCI 导出链路）、Runner 版本（≥ 服务端下发的 `minRunnerVersion`）。
2. 探测频率、超时集中管理（服务端配置并在注册/心跳响应下发，默认启动/重注册立即探测、60s 周期、单次超时 30s），后台单飞去重执行，**绝不阻塞** 30s 心跳、任务领取与租约续期；常规探测不启动虚拟机、不带 `--fix`、不构建或导出测试镜像文件。
3. 扩展注册与心跳可选字段上报并持久化完整诊断（OS、架构、Runner 版本、msb 实际版本、四项三态结果、总体就绪值、实际探测时间 `probedAt`、脱敏原因码与文本）；重复缓存上报幂等且不改 `probedAt`；取消 300s 宽限期；重启与离线恢复在线后必须重新探测，通过前旧成功不参与计数与调度候选。
4. 服务端独立复核并计算在线、支持与就绪（不信任客户端 `ready` 布尔值），按项目范围聚合平台节点为一张卡片视图（贡献 0/1 台、同一节点诊断、不跨节点拼接、全部离线显示离线），计算项目自动分配开启时的 Microsandbox 就绪机器数（个人及共享授权内机器 + 平台 0/1，满载仍计入，自动分配关闭不追加），同时供 `#/runners` 页面与 FR-005/FR-006 Go 接口消费同一份逐节点判定。
5. 前端在 `web/app/runners.js` 模板内按机器 ID/对象直接渲染紧凑状态行（个人/共享第 3 行、平台标题下负载上方）、四色语义、悬停脱敏原因、旧版升级门槛与有权限者现有检查更新入口（无权限提示联系所有者），无手动重新检测按钮，沿用 15s 刷新与 `lfT` 双语。

**Non-Goals:**
- FR-001 沙箱资产配置（已有基础，本节点不改配置表单与 `sandboxRow`）。
- FR-005 自动选型逻辑（`AutoSelectSandbox` 前置剔除、软偏好、回退）、FR-006 调度准入/排队/容量内存检查的实际接入与报错文案；本节点只提供与页面同源、服务端独立复核的逐节点查询/领域函数供其后续直接调用。
- FR-007 Microsandbox 虚拟机启动、实际业务镜像构建、导入与镜像缓存回收；不实现沙箱执行驱动，也不改动 `internal/engine/runner_auto_assign.go` 既有 Docker/系统轻量隔离候选过滤、容量桶、排队和 2 分钟离线宽限期逻辑。
- 不修改在线判定阈值（90s）、任务租约（120s）、其他沙箱版本门槛、Agent CLI 刷新与更新协议；不新增 WebSocket/SSE/长轮询推送链路；不新增手动“重新检测”按钮或权限管理界面。
- 不在 `engine_instances` 之外新建平台节点注册表，不改平台节点间通信协议为推送模式（worker 沿用既有 `engine_instances` 心跳 upsert，池 Runner 沿用既有 HTTP 心跳）。

### 关键决策

| 决策 | 理由与取舍 | 备选方案 | 风险与应对 |
| --- | --- | --- | --- |
| D1 探测落在新叶子包 `internal/msbprobe`，Runner daemon 与 `engine` 本地/worker 节点共同调用 | 包只依赖标准库与 `internal/domain`，不 import `internal/runner` 或 `internal/engine`，彻底避免循环依赖；同一实现保证 Q9“相同探测”，自托管与平台节点不会出现两套规则漂移 | 放在 `internal/runner` 由 `engine` 反向引用（重依赖、易形成包耦合）；服务端远程执行探测（违背 Q9 本地探测与执行身份要求） | 风险：包内误用平台专有 syscall 导致交叉编译失败。应对：仅用 `os`/`os/exec`/`context`/`strings` 等跨平台 API，CI 验证 `GOOS=linux/darwin/windows` 构建 |
| D2 KVM 与 msb 运行时用**一次**无参 `msb doctor` 复用判定；同时保留 `os.Stat("/dev/kvm")` 存在性快速分类 | Q10 要求一次 doctor 同时查 KVM 与运行时、以执行任务实际身份运行。Runner 进程本身即任务执行身份（不 sudo、不切用户），直接 `exec.CommandContext` 运行 `msb doctor`（禁 `--fix`、禁 `--sandbox`/`--all`/`--format`）；`os.Stat("/dev/kvm")` 单独给出“设备缺失”的确定原因码 `kvm_missing`，doctor 无权限/访问失败给出 `kvm_permission`，即使 `/dev/kvm` 存在也不会误判通过 | 分别跑 `/dev/kvm` 读写测试 + `msb doctor`（两次打开设备且自定义打开语义可能与 libkrun 不一致）；`msb doctor --format json`（实测 0.8.6 不支持宿主机模式，退出 2） | 风险：不同 msb 版本 doctor 文案/输出流略有差异。应对：同时读 stdout+stderr；解析以标签关键字（`KVM`、`libkrunfw`、`CPU virt`、`msb`）+ `✓`/`✗`/`✘`/`×`/`!`/`⚠` 前缀 + `Host setup is ready` 汇总行为主；无法识别任何检查行判 `unknown`（`msb_doctor_unparseable`）而非“未安装”；用录制的 0.8.6 真实输出与故障样本做表驱动单测 |
| D3 本地 Docker 用“上下文 endpoint 校验 + `docker info` + buildx `--call=check`（`FROM scratch`、输出到 `/dev/null`）”验证，不构建测试镜像 | 实测 0.44s 内完成且驱动了真实 BuildKit 会话与 OCI exporter（`sending tarball done`），验证本地守护进程、当前 UID socket 权限、构建与导出能力，满足 Q3 与 NFR-001“常规探测不构建测试镜像/不产出镜像文件” | 每次心跳 `docker build` 测试镜像（明确违规、污染缓存与磁盘）；仅 `docker version`（无法证明 buildx 构建与导出能力，且可能连的是远程 context） | 风险：`--call=check` 语义随 buildx 版本变化。应对：固定同时传 `--call=check` 与 `-o type=oci,dest=/dev/null`、`--progress=plain`，超时可配置（含在单次探测总预算内）；分类失败原因 `docker_build_unavailable` / `docker_export_unavailable`；实现期在目标环境复测 `docker images` 前后无新增镜像作为验收证据 |
| D4 就绪结果用“三态检查项（`pass`/`fail`/`unknown`）+ 稳定 `code` + 固定模板脱敏文本”建模；`Msb` 为服务端派生视图，原始上报不落 JSON 外发 | Q7/AC-08 要求“未探测不误报未安装/通过”，Q12/NFR-002 要求脱敏。三态是“检查项状态”而非独立整机状态，整机只有就绪/未就绪（及已有的不支持/离线展示态）。`code` 让前端用 `lfT` 输出中英双语文案，`reason` 用固定模板拼接安全值（版本号、白名单组件名），**绝不包含原始 stderr/stdout 片段** | 只存 `bool` 四项（丢失未确认与失败区分，违反 Q7）；直接存 stderr 脱敏正则（正则漏路径或 token 风险高，且难以双语） | 风险：服务端/Runner 版本不一致时 `code` 未覆盖。应对：前端未知 `code` 回退到服务端已二次脱敏的 `reason`；服务端入库前再次执行 `SanitizeMicrosandboxReport`（截断、去路径、去凭据）双保险 |
| D5 用“服务端 `probeToken`（`runners`）+ 进程内缓存覆盖（`engine_instances`）”实现 Q17 重新上线失效与 Q12 `probedAt` 幂等 | 避免用客户端时钟 `probedAt` 与服务端 `now` 比较导致时钟偏移误判：注册（含 renew）、检测到 Runner `instanceId`（每次进程启动新生成的 UUID）变化、或 `offline→online`（含心跳间隔超过 90s 但 sweeper 尚未置离线）时，服务端轮换 `microsandbox_probe_token`；只持久化 `report.ProbeToken == 当前token` 且 `probedAt` 非零且不早于已存值的结果。重复携带同一缓存结果时不改 `probed_at`、JSON 字节未变则跳过该列更新。`probedAt` 由 Runner 在探测完成时打 UTC 时间戳 | 比较 `probedAt >= onlineAt`（跨机器时钟偏移会误判新探测为旧数据）；单纯信任心跳里 `ready`（违反 US-004 与服务端独立复核） | 风险：Runner 重启后旧进程心跳乱序到达覆盖新 token 报告。应对：心跳鉴权用 session token，旧进程 session 在注册时已被轮换（旧进程若持旧 token 已 401；若新 token 轮换但同 session 下仅当 `instanceId` 匹配当前行 `instanceId` 时才接受携带该 token 的报告——同一 token 只发给持当前 session 的最新响应，且心跳更新条件加 `microsandbox_probe_token = expectedToken` 的条件更新或在事务/行锁内校验） |
| D6 平台卡聚合抽成纯函数，候选节点集合与现有 `platformAutoCandidates` 调度范围对齐：云端池 Runner（按 label + `pool.serves(projectID)`）+ 本地执行节点（`e.executes() && !(pool.Required && pool.serves)`）+ `engine_instances` 活 worker 节点（按 `instance_id` 去重，排除已被本地节点代表的自身） | Q18 要求按当前项目可调度范围逐台判定、任意一台独立四项全过即贡献 1、禁止拼接、全部离线显示离线。用与调度候选一致的范围口径，保证卡片就绪与后续 FR-006 可调度节点不矛盾；纯函数方便 AC-09 全组合单测 | 把所有平台节点“任一条件取并集”拼出虚拟就绪节点（明确被 AC-09 禁止）；把平台卡拆成多张卡（违反 Q18） | 风险：本地 `e.executes()` 与 `engine_instances` 中本进程行重复计为两台（虽不影响 0/1 贡献，但可能影响代表诊断）。应对：统一用内部稳定键（池 Runner 用 `runner.ID`，本地/worker 用 `instanceID`）合并去重，本地节点优先读本进程内存最新探测缓存 |
| D7 个人/共享就绪计数复用服务端 `RunnersForUser(userID, projectID)` + `CanUseInProject` 口径，由 `GET /api/runners/default` 直接返回权威 `microsandboxAutoAssign` 汇总 | 与 `autoAssignCandidates` 和 `CanUseRunner` 的“本人在该项目可用”口径完全一致（本人拥有的机器若未共享给项目，`CanUseInProject=false` 不计入；他人共享机器需项目可写且所有者仍有写权限），服务端去重 `runner.ID`、判在线与 `Msb.Ready`、忽略负载。前端只展示 `readyCount`，不在浏览器重算权限，消除同名/权限绕过问题 | 前端用 `state.runners.filter(...)` 自行计数（viewer/同名/跨项目缓存时易出错，且服务端无法保证 FR-006 一致）；把未共享的本人个人机器也算入项目汇总（超出项目可用范围，违反 AC-10“不在项目范围内的机器不计”） | 风险：旧页面缓存与 `/api/runners` 列表数据非同一毫秒。应对：两者都在同一 `refreshRunners` 的 `Promise.all` 内返回，且计数权威值只在 `/api/runners/default` 计算一次，15s 轮询后同步刷新卡片与汇总 |
| D8 两个独立版本阈值都由服务端配置并下发：`minRunnerVersion`（Runner 门槛，默认候选首发版本 `0.14.0`）与 `minMsbVersion`（msb 最低兼容版本） | Q4 与 Q14 明确要求互相独立：Runner 版本门槛沿用 `domain` 版本常量 + 服务端下发（新增 `RunnerVersionMicrosandbox` 常量并把 `daemon.go` 的 `runnerVersion` 升级到新版本，不动 `RunnerVersionDefaultSelection`、`RunnerVersionPrivilegedSandbox` 等既有常量）；`minMsbVersion` 低于门槛归 `runtime` 项失败 `msb_version_low`。下发通道复用注册响应与心跳响应（默认 30s 内生效），前端阈值走 `/api/runners/default` | 写死在前端或 Runner 二进制中（违反 Q4/Q14“服务端提供阈值”，调阈值需重新发版客户端）；复用现有 `minRunnerVersion`（那是默认机器选择门槛 `0.8.0`，语义不同） | 风险：把原型 `0.15.0` 或本机 `0.8.6` 误当契约。应对：测试全部传入显式阈值；文档与代码注释写明数值来源；`minMsbVersion` 默认值必须经兼容性验证后填入（见未决问题 U1），服务端配置为空时启动告警并拒绝把运行时判为 `pass`（fail-closed 或强制校验配置合法，具体见接口契约） |
| D9 worker/本地平台节点通过既有 `engine_instances` 心跳落库诊断，不新增内部 HTTP 轮询接口 | `StartInstanceHeartbeat` 已是 10s（默认）一次的现有平台节点 DB 通信机制（Q15“沿用现有平台节点通信机制”），`StartInstanceHeartbeat` 启动即同步首跳。worker 每次心跳携带进程内缓存报告（首次探测完成前缓存为 nil → 写 NULL 自动清掉旧行成功记录），离线按现有 `lease_until > now` 判定；本进程即本地执行节点时同时直读内存缓存 | API 服务端定时向各 worker `ControlURL` 发 HTTP 拉取（增加内部端点与超时治理、同步阻塞聚合风险，违背 NFR-001“不逐节点发起同步远程调用”）；API 进程里为别的宿主机模拟探测（结果错误） | 风险：worker 时钟与 API 时钟偏差影响 `probedAt` 展示。应对：判定逻辑只用报告存在性与三态/版本字段，不做跨节点时间比较，排序仅作展示 tie-break（同值按内部 key 字典序保证确定性） |

### 未决问题

| 问题 | 影响或阻塞项 | 决策方 | 状态 |
| --- | --- | --- | --- |
| U1 `minMsbVersion`（msb 最低兼容版本）的具体默认数值与验证依据 | Q14 禁止直接采用原型示例或本机示例值；数值不定不影响协议字段、三态判定与 UI 实现，但**影响服务端生产默认常量/配置发布值**（未配置时不得放行未验证版本） | 沙箱运行时 / Runner 研发负责人（需兼容性测试证据） | 待实现阶段用目标 msb 正式版本完成宿主 doctor、依赖与目标运行时兼容性验证后，写入 `domain` 默认常量及 `migrations`/发布说明中的版本依据记录；配置项 `AGENTFLOW_MICROSANDBOX_MIN_MSB_VERSION` 已预留，测试全部显式注入 |
| U2 `minRunnerVersion` 的最终正式发布号（设计默认候选 `0.14.0`） | 本需求首个携带探测代码的 Runner 正式发布版本号决定默认 `minRunnerVersion` 与 `daemon.go` 的 `runnerVersion` 升级值；若发布前其他特性先占用 `0.14.0`，需顺延 | 发布负责人 / Runner 研发负责人 | 候选 `0.14.0`（当前 dev 最新常量为 `0.13.8`，次版本递增合理，远小于原型示例 `0.15.0` 的硬编码约束且无其他沙箱门槛联动）；发布前按实际版本号确认，`AGENTFLOW_MICROSANDBOX_MIN_RUNNER_VERSION` 可配置覆盖 |
| U3 PRD 引用的 `05-execution-runners-implementation-v2.md` 不在 12 月 29 日两个 `web.zip` 附件内 | 两个 zip 仅含 `web/` 目录文件；不影响界面规则，因为 Q1–Q18、AC-01～AC-11 与紧凑版 `05-execution-runners-v2.js`/`05-microsandbox-v2.css` 已明确位置、配色与文案，且任务书声明冲突以最终澄清为准 | 产品 / 设计负责人（如需补充附件） | 已知悉、不阻塞；按最终澄清与紧凑原型执行，视觉走查时对照 `index.html#/runners` |

## 方案概览

整体沿用现有「Runner daemon → HTTP 注册/心跳 → `RunnersRepo` / `EngineInstancesRepo` 持久化 → 服务端领域纯函数判定与聚合 → `GET /api/runners` + `GET /api/runners/default` → 页面 15s 轮询」链路，不引入新表、新推送通道或远程同步探测：

```mermaid
flowchart LR
  subgraph Probe["执行节点本地（同一 internal/msbprobe）"]
    S["Scheduler 单飞后台循环<br/>启动/重注册/token变化立即触发 + 默认60s周期<br/>单次总超时默认30s"] --> P["Probe 并行两支路<br/>A: Stat /dev/kvm + msb --version + msb doctor（禁--fix）<br/>B: docker context/host + docker info + buildx --call=check -o oci,/dev/null<br/>+ 本地 Runner 版本比对"]
  end

  P -->|缓存最新报告，probedAt 固定为探测完成时刻| D["Runner Daemon<br/>30s 心跳 / 注册携带 microsandbox + instanceId"]
  P -->|进程内原子缓存| W["Worker/本地 Engine<br/>既有 engine_instances 心跳 upsert"]

  D -->|POST /runners/register、/runners/heartbeat<br/>响应下发 microsandboxProbe 配置与 token| RAPI["runnersHandlers<br/>runnerRegister / runnerHeartbeat"]
  RAPI --> RR[("runners 表<br/>microsandbox_report JSON<br/>microsandbox_probe_token")]
  W -->|HeartbeatEngineInstance<br/>每 leaseTTL/3（默认约10s）| ER[("engine_instances 表<br/>microsandbox_report JSON<br/>lease_until")]

  RR --> EVAL["domain 纯函数判定<br/>OS/架构 → probeToken/instanceId → 四项复核<br/>服务端重算 runnerVersion / minMsbVersion / OS / 在线"]
  ER --> EVAL
  MEM["engine 本地内存缓存"] --> EVAL

  EVAL --> AGG["服务端聚合<br/>单节点 Msb 视图 + 平台聚合视图（单节点诊断/0或1贡献）<br/>+ 自动分配 microsandboxAutoAssign 汇总"]
  POOL["cloudPool 范围与池 Runner"] --> AGG

  AGG --> API1["GET /api/runners?projectId=<br/>各卡片 runner.msb（按 ID 渲染）"]
  AGG --> API2["GET /api/runners/default?projectId=<br/>platformRunner.msb + microsandboxAutoAssign + 阈值"]
  API1 --> UI["#/runners 前端 renderRunnersView<br/>15s 轮询，lfT 双语，无重新检测按钮"]
  API2 --> UI
  EVAL -.同源 Go 查询契约.-> DOWN["FR-005 / FR-006 后续消费接口<br/>（本节点仅提供查询函数，不改选型/准入流程）"]
```

关键流程时序（以自托管 Runner 为例）：

```mermaid
sequenceDiagram
  participant D as Runner Daemon (msbprobe Scheduler)
  participant S as HTTP /runners/*
  participant DB as MySQL (RunnersRepo)
  participant U as 前端 (#/runners 15s 轮询)

  Note over D: 进程启动生成新 instanceId，立即异步探测（不等探测完成再注册）
  D->>S: POST /runners/register（带 instanceId，microsandbox 可空）
  S->>DB: 写 runner，轮换 microsandbox_probe_token=T1，报告置空（清掉重启前旧成功）
  S-->>D: runnerId, sessionToken, microsandboxProbe{interval:60s, timeout:30s, minRunnerVersion, minMsbVersion, probeToken:T1}
  D->>D: 保存 T1，立即触发/复用进行中的探测；每 60s 周期再探
  Note over D: 探测完成写入缓存，记录本次 probedAt；全程不阻塞心跳 goroutine
  loop 默认每 30s 心跳
    D->>S: POST /runners/heartbeat {microsandbox: 仅当缓存 token==T1 时携带}
    S->>DB: 条件持久化：token 匹配且 probedAt 不回退；重复结果不改 probedAt；返回当前 T1
    S-->>D: ok, microsandboxProbe{..., probeToken:T1}
  end
  U->>S: GET /api/runners?projectId=P + GET /api/runners/default?projectId=P（15s）
  S-->>U: runner.msb（服务端复核）+ platformRunner.msb + microsandboxAutoAssign
```

离线/重启/失败恢复规则概览：
- **立即撤销（Q16）**：收到新 token 下 `probedAt` 更新的失败/超时/不可解析报告 → 立即持久化 → 下一次读取即为未就绪，无 300s 等待。不触碰正在运行的任务与租约。
- **缓存重复上报（Q12）**：`probedAt` 与已存报告相同且内容未变 → 不改报告列、`probedAt` 不变，只照常更新 `last_seen_at` 等既有心跳字段。
- **重启或恢复在线（Q17/AC-07）**：注册、心跳 `instanceId` 变化、或上次状态非 online / `last_seen_at` 距今 > 90s 时服务端轮换 token → 旧报告 token 失配 → `ready=false` 且 `awaitingReprobe=true`（卡片展示未就绪及“等待重启/上线后新一轮探测确认”，历史 `probedAt` 保留展示）；Runner 从响应发现 token 变化立即触发新探测，下一轮心跳上报。
- **离线（Q6）**：沿用 90s 心跳超时（sweeper 15s 标记 offline）或主动 `disconnect`；离线期间保留最后一次报告供卡片展示历史诊断与离线标识，但 `Msb.Ready` 恒为 `false`、汇总与候选立即排除；负载（满载）不影响在线判定与 `Msb.Ready`。

## 组件与依赖

| 组件 | 职责与数据归属 | 对外能力 | 依赖 | 代码位置 |
| --- | --- | --- | --- | --- |
| `msbprobe`（新增叶子包） | 本地四项探测编排、`msb doctor` 文本解析、Docker 本地构建/导出探测、原因脱敏与单飞周期调度；仅内存持有最近一次结果缓存（不拥有 DB 数据） | `Probe(ctx, Config) domain.RunnerMicrosandboxReport`、`Scheduler`（`Latest()`/`Trigger()`/`Run(ctx)`）、`ParseDoctorOutput` 等 | 标准库（`os/exec`、`context`、`sync`、`encoding/json`）、`internal/domain`（类型与版本比较） | `internal/msbprobe/probe.go`、`internal/msbprobe/parse.go`、`internal/msbprobe/scheduler.go`（均新建） |
| Microsandbox 领域模型与判定 | 报告与视图结构、检查项/原因码常量、阈值类型、OS/架构归一化（`amd64`→`x86_64`、`aarch64`→`arm64`）、服务端复核 `EvaluateRunnerMicrosandbox` / `EvaluateNodeMicrosandbox`、平台聚合 `AggregatePlatformMicrosandbox`、原因脱敏 | 纯函数判定与聚合、版本比较（复用/导出 `versionAtLeast`）、默认阈值常量 | `domain.Runner`、`versionAtLeast` | `internal/domain/runner_microsandbox.go`（新建）；`internal/domain/runner.go`（`Runner`、`RunnerHeartbeat`、`PlatformRunnerStatus` 增加字段；新增 `RunnerVersionMicrosandbox`） |
| Runner daemon 接入 | 持有 `instanceId`（启动时随机 UUID）与 `*msbprobe.Scheduler`；注册后立即触发探测；30s 心跳附带当前 token 匹配的最新报告；解析响应中的探测配置与 `probeToken`（token 变化立即非阻塞触发探测）；不得把探测放进 `heartbeat()` 同步路径 | 扩展 `RegisterRequest/Response`、心跳请求/响应携带探测配置与结果；向后兼容缺字段响应 | `internal/msbprobe`、`domain` | `internal/runner/daemon.go`、`internal/runner/client.go` |
| `RunnersRepo` 持久化与注册/心跳判定 | `runners` 新列读写；注册时写入新 `probeToken` 并清理/重置旧报告；心跳时行锁内校验 `probeToken`、`instanceId`、离线恢复、幂等更新 `microsandbox_report`（不改变重复上报的 `probedAt`）；读取映射到 `domain.Runner` | `RegisterRunner`、`RunnerHeartbeat`（返回有效 `probeToken`）、`Runner`/`Runners`（携带内部报告字段） | GORM、`RunnersRepo` 现有 `lockRunner` | `internal/repo/models.go`（`runnerRow`）、`internal/repo/runners.go`、`internal/repo/runner_microsandbox.go`（新建，挂 `RunnersRepo`） |
| `EngineInstancesRepo` worker 诊断持久化 | `engine_instances` 新列 `microsandbox_report` 随既有心跳 upsert 写入/清空；查询在线 worker 行 | `HeartbeatEngineInstance`（扩展）、`LiveEngineInstancesWithMicrosandbox(now)` | GORM | `internal/repo/engine_instances.go`、`internal/repo/models.go`（`engineInstanceRow`） |
| Engine 平台聚合与本地/worker 探测宿主 | `executeRuns` 进程（本地或 worker/all 角色）在启动时运行 `msbprobe.Scheduler`（60s/超时/阈值优先取平台配置 env，因为平台进程不走 Runner HTTP 心跳；阈值与环境变量同一来源）；`heartbeatInstance` 附带内存最新报告；按项目范围计算平台节点观测集合、聚合平台 `msb`；提供 FR-005/FR-006 可复用的项目逐节点 Microsandbox 就绪查询 | `StartMicrosandboxProbe(ctx, cfg)`、`PlatformMicrosandboxNodes(projectID)`（内部键不外泄到公开 HTTP）、`MicrosandboxNodesForProject(projectID, userID)`（Go 消费接口） | `internal/msbprobe`、`domain`、`RunnersRepo`、`EngineInstancesRepo`、既有 `cloudPool` | `internal/engine/microsandbox_readiness.go`（新建，方法挂 `*Engine`）；`internal/engine/run_control.go`（`heartbeatInstance` 带上报告）；`cmd/agentflow/main.go`（`if executeRuns` 启动段启动探测循环，不改 `workerHandler` 路由） |
| HTTP 层组装与阈值配置 | 读取并校验 `AGENTFLOW_MICROSANDBOX_*` 服务端配置；注册/心跳响应下发 `microsandboxProbe` 参数与 token；在鉴权后视图组装 `runner.Msb`；`/api/runners/default` 附加 `platformRunner.msb`、`microsandboxAutoAssign`、两个阈值；公开未登录分支不暴露 `msb` | 既有 `GET /api/runners`、`GET /api/runners/default`、`POST /api/runners/register`、`POST /api/runners/heartbeat`（`/runners/*` 同构复用） | `domain` 判定函数、`engine` 平台聚合、`repo` | `internal/httpapi/runners.go`、`internal/httpapi/runner_microsandbox.go`（新建，`runnersHandlers` 方法及无 receiver 配置 helper，符合 `AGENTS.md`）；路由 `server.go` **不变** |
| 前端展示与刷新 | `runner-msb-line` 紧凑行纯函数渲染（按对象/`runner.id` 绑定，不用名称匹配）；个人/共享插入规格行正下方，平台插入标题下负载上方；四色 token、脱敏悬停 `title`；旧版升级提示按 `ownerUserId===currentUser.id` 区分文案；`#runnerPoolStatus` 仅在 `projectMode==='auto'` 追加服务端 `readyCount`；继续复用 `checkRunnerUpdate` 与 15s timer | 无新增接口/按钮，仅消费扩展后的 JSON | `lfT`、`escapeHTML`、`huiIcon`（复用既有图标）、CSS 变量 `--hui-*` | `web/app/runners.js`、`web/product-v4.css`（`#runnersView` 样式段追加）；`web/index.html` 不变（`product-v4.css` 与 `runners.js` 已被引用） |

## 实现方案

### DDD 建模

沿用现有模块化单体分层（`domain` 纯领域模型与规则、`repo` 持久化、`httpapi`/`engine` 应用编排、`runner` 与 `msbprobe` 本地运行时执行），不引入新数据库聚合表或新领域 Repo。

#### 限界上下文与模型归属

```mermaid
classDiagram
  class Runner {
    +string ID
    +string OS
    +string Arch
    +string RunnerVersion
    +string Status
    +RunnerMicrosandboxReport MicrosandboxReport
    +string MicrosandboxProbeToken
    +MicrosandboxStatus Msb
  }
  class RunnerMicrosandboxReport {
    +string ProbeToken
    +string InstanceID
    +time.Time ProbedAt
    +string OS
    +string Arch
    +string RunnerVersion
    +string MsbVersion
    +bool Ready
    +MicrosandboxChecks Checks
    +string ReasonCode
    +string Reason
  }
  class MicrosandboxCheck {
    +string Status
    +string Code
    +string Reason
  }
  class MicrosandboxChecks {
    +MicrosandboxCheck KVM
    +MicrosandboxCheck Runtime
    +MicrosandboxCheck DockerBuild
    +MicrosandboxCheck RunnerVersion
  }
  class MicrosandboxStatus {
    +string State
    +bool Online
    +bool Ready
    +bool Supported
    +bool Legacy
    +bool AwaitingReprobe
    +string OS
    +string Arch
    +string RunnerVersion
    +string MsbVersion
    +time.Time ProbedAt
    +MicrosandboxChecks Checks
    +string ReasonCode
    +string Reason
    +int Contribution
  }
  class MicrosandboxThresholds {
    +string MinRunnerVersion
    +string MinMsbVersion
  }
  Runner "1" --> "0..1" RunnerMicrosandboxReport
  Runner "1" --> "0..1" MicrosandboxStatus
  RunnerMicrosandboxReport *-- MicrosandboxChecks
  MicrosandboxStatus *-- MicrosandboxChecks
  MicrosandboxChecks *-- MicrosandboxCheck
```

| 上下文或组件 | 拥有的概念与数据 | 对外能力 | 依赖 |
| --- | --- | --- | --- |
| 执行机器领域（`internal/domain`） | `Runner` 扩展字段、`RunnerMicrosandboxReport`、`MicrosandboxCheck(s)`、`MicrosandboxStatus`、`MicrosandboxThresholds`、`RunnerMicrosandboxProbeConfig`（探测间隔/超秒数 + 阈值 + token）；规则：支持范围、版本门槛、就绪复核、平台聚合、脱敏 | 纯函数 `SupportedMicrosandboxHost`、`NormalizeMicrosandboxArch`、`EvaluateNodeMicrosandbox`、`EvaluateRunnerMicrosandbox`、`AggregatePlatformMicrosandbox`、`SanitizeMicrosandboxReport` | 既有 `Runner`、`versionAtLeast` |
| Runner 本地执行上下文（`internal/runner` + `internal/msbprobe`） | 进程级 `instanceId`、探测周期/超时/阈值配置缓存、当前 `probeToken`、最近一次探测缓存（不可变快照） | 本地探测（无 VM、无修复、无镜像落盘）、周期调度与手动内存触发（非 HTTP 触发）、向控制面上报 | `domain`、`os/exec`（`msb`/`docker` CLI） |
| 执行机器持久化上下文（`RunnersRepo` / `EngineInstancesRepo`） | `runners.microsandbox_report`、`runners.microsandbox_probe_token`、`engine_instances.microsandbox_report`；在线与心跳 `last_seen_at`/`lease_until` 归其各自原表字段 | 注册/心跳条件持久化、平台在线 worker 查询；不暴露原始报告到公共 JSON | GORM、domain 类型 |
| 平台执行聚合上下文（`internal/engine`） | `cloudPool` 项目范围与标签、本地执行开关、worker 实例租约；内存中本进程探测缓存 | 平台候选节点观测集合（含在线状态与各自报告）、平台卡聚合视图、FR-005/FR-006 逐节点 Microsandbox 查询 | `domain` 纯函数、`RunnersRepo`、`EngineInstancesRepo` |
| 展示与接入上下文（`httpapi` + `web/app/runners.js`） | 管理 API DTO 中的 `msb` 视图、`microsandboxAutoAssign`、`minMicrosandbox*Version`；页面 `state.platformRunner`、`state.microsandboxAutoAssign` | 鉴权后卡片列表/详情视图、注册与心跳协议适配、紧凑状态行与悬停渲染 | `engine`、`domain`、既有权限 helper |

#### 领域模型与不变量

| 领域元素 | 类型 | 职责与关键属性 | 不变量或业务规则 |
| --- | --- | --- | --- |
| `RunnerMicrosandboxReport` | 值对象（可持久化 JSON） | `probeToken`、`instanceId`、`probedAt`（UTC 非零）、`os`、`arch`、`runnerVersion`、`msbVersion`（可空）、`ready`（客户端自评值）、`checks`（四项三态）、`reasonCode`、`reason`（脱敏摘要） | ① 只描述**同一台节点、同一次探测**在 `probedAt` 完成的结果；② `probedAt` 在重复心跳中不变；③ 不含任何宿主机目录、CLI 路径、`MSB_HOME`、token/密钥；④ `probeToken` 与 `instanceId` 字段对外序列化为 JSON 时允许存在于内部存储列，但在 `Runner` 上的指针字段 `json:"-"` 不直接外发（API 只输出 `Msb` 视图） |
| `MicrosandboxCheck` | 值对象 | `status` ∈ `{"pass","fail","unknown"}`，`code` 原因码（通过为 `"ok"`），`reason` 脱敏文案 | `pass` ⇒ `code="ok"`；`fail`/`unknown` ⇒ `code != "ok"`。`unknown` 表示未探测/无法判定（如 `msb_missing` 时无法运行 doctor 判 KVM 实际权限、非支持系统未执行依赖探测、旧版未上报），**绝不映射为“缺依赖”** |
| 四项键（`checks`） | 固定结构体（非 map，避免键名漂移） | `kvm`（Linux KVM）、`runtime`（Microsandbox 运行时）、`dockerBuild`（本地 Docker 构建与导出）、`runnerVersion`（Runner 版本门槛） | JSON 键固定为 `kvm`、`runtime`、`dockerBuild`、`runnerVersion`；跨节点拼接只在聚合器的**单节点**拷贝内不存在——聚合器绝不把不同节点的 `check` 放进同一个 `MicrosandboxChecks` |
| OS / 架构支持规则（Q1） | 领域服务（纯函数） | `SupportedMicrosandboxHost(osName, arch) (normalizedArch string, ok bool, reasonCode string)` | `strings.ToLower(trim(osName))` 必须为 `linux`；`arch` 归一化：`amd64`/`x86_64` → `x86_64`，`arm64`/`aarch64` → `arm64`（大小写不敏感）；其他一律 `ok=false`。不支持时 `reasonCode` 为 `unsupported_os`（非 Linux 优先）或 `unsupported_arch`，优先于 Runner 升级与缺依赖文案 |
| 服务端就绪不变量（Q6/Q7/Q12/Q16/Q17） | 领域服务 `EvaluateNodeMicrosandbox` | 输入：节点 `os/arch/runnerVersion/online`、已持久化 `report`、当前 `expectedProbeToken`（worker 内存模式可略过 token 检查但必须非空报告）、`thresholds`；输出：`MicrosandboxStatus` | `ready == true` 当且仅当：① `online == true`；② 支持 `linux` + 归一化架构；③ `report != nil && report.ProbedAt` 非零且（启用 token 校验时）`report.ProbeToken == expectedProbeToken`；④ 服务端重算 `versionAtLeast(runnerVersion, thresholds.MinRunnerVersion)` 为真；⑤ 服务端重算 `msbVersion` 非空且 `versionAtLeast(msbVersion, thresholds.MinMsbVersion)` 为真；⑥ `report.checks.kvm/runtime/dockerBuild` 三项 `status` 均为 `"pass"`。**不读取客户端 `report.ready` 作为判定依据，不设任何 300s 宽限** |
| `MicrosandboxStatus`（`Msb` 视图） | 读模型（派生值对象） | `state`：`ready` / `not_ready` / `unsupported` / `offline`；`online`、`ready`、`supported`、`legacy`（在线 Runner 从未有过任何报告且版本低于门槛或旧协议无上报字段）、`awaitingReprobe`；`checks`、`msbVersion`、`runnerVersion`、`probedAt`、`reasonCode`、`reason`、`contribution`（仅平台 0/1） | ① `ready == true` ⇒ `state=="ready" && online==true && supported==true`；② `supported == false` ⇒ `state=="unsupported"`、`ready==false`、`reasonCode` 为系统限制码，四项 `checks` 均为 `unknown`（`code:"not_applicable"`），不显示缺 KVM/msb/Docker/升级（Q13）；③ `online == false` 且 `supported == true` ⇒ `state="offline"`、`ready==false`，保留上次报告的检查项与 `probedAt` 供历史展示；④ `online == true` 且 `report != nil` 但 token 失配（重启/重注册/离线恢复后尚未收到新 token 探测）⇒ `state="not_ready"`、`ready=false`、`awaitingReprobe=true`，四项与 `probedAt` 可展示上次历史值但绝不计为就绪；⑤ 首次无报告但 Runner ≥ 门槛 ⇒ `state="not_ready"`、`reasonCode="no_valid_result"`，KVM/runtime/Docker 为 `unknown`，`runnerVersion` 由服务端算 `pass` |
| 版本阈值常量 | 领域常量 + 服务端配置 | 新增 `RunnerVersionMicrosandbox = "0.14.0"`（候选首发值，见 U2），`domain` 默认 msb 门槛常量在 U1 验证后填写 | 不修改 `RunnerVersionDefaultSelection`、`RunnerVersionPrivilegedSandbox`、`RunnerVersionDockerSandboxLimits`、`RunnerVersionCLISettings` 等任何既有常量值；`daemon.go` `runnerVersion` 改指向 `RunnerVersionMicrosandbox` |
| 脱敏器 `SanitizeMicrosandboxReport` / `SanitizeReasonText` | 领域服务 | 入库前（服务端）与 API 输出前对 `reason` 二次清洗；Runner 侧构造时只生成模板文本 | 白名单安全值：版本字符串必须匹配 `^v?\d+(\.\d+){1,3}([+-][0-9A-Za-z.-]+)?$` 否则替换为“未知”；组件名只用白名单（`libkrunfw`、`CPU virt`、`KVM`、`Docker BuildKit`、`buildx`、`OCI exporter`）。通用清洗删除/替换形如 `/home/...`、`/Users/...`、`/var/...`、`/tmp/...`、`MSB_HOME=...` 的路径片段（**唯一允许保留的设备路径字面量是 Q1/AC-03 明确要求的 `/dev/kvm`**）、URL userinfo、`afr_*`/`ghp_*`/`sk-*` 等 token 样式字符串，控制字符剔除，`reason` 截断至 ≤ 240 字符 |

补充：单节点状态 → 卡片展示映射（服务端 `Msb` 字段 + 前端映射一一对应，AC-01/AC-07/AC-08 测试基准）：

| 场景（判定优先级从高到低） | `Msb` 关键字段 | 卡片状态行内容（`lfT` 中文 / 英文同理） | 配色 | 悬停 `title`（均脱敏） |
| --- | --- | --- | --- | --- |
| 非 Linux 或不支持架构（无论新旧版、无论离在线，Q13 系统限制优先） | `state="unsupported"`, `supported=false`, `ready=false` | `Microsandbox（不支持 · 仅限 Linux KVM）` | 中性灰 `--hui-muted`（`data-tone="neutral"`） | `仅支持开启 KVM 的 Linux（x86_64 / arm64）执行机器，当前为 <os>/<arch>；不影响现有 Docker / 系统轻量隔离能力` |
| 离线（含主动断开、90s 未心跳；且系统受支持） | `state="offline"`, `online=false`, `ready=false`，保留上次 `checks`/`msbVersion`/`probedAt`（若曾有报告） | 若曾有报告：`Microsandbox（离线） · <上次 KVM 段> · <msb 段> · <Docker 段>[ · 需 Runner ≥ X]`；若从未有报告：`Microsandbox（离线） · 离线机器不参与就绪计数` | 状态徽标离线用中性灰或既有离线样式（`data-tone="neutral"`）；历史缺失段仍可按 `fail` 标红以保留上次诊断，整体明确标离线 | `机器离线，不计入 Microsandbox 在线就绪数量；上次探测时间：<probedAt 本地化>` + 上次脱敏 `reason` |
| 在线 · 支持系统 · 旧版 Runner 完全未上报（`report==nil` 且 `RunnerVersion < minRunnerVersion` 或明确 `legacy`） | `state="not_ready"`, `legacy=true`, `ready=false`；`kvm/runtime/dockerBuild` 三项 `unknown`（渲染中性 `Linux KVM 未确认` / `msb 未确认` / `Docker 未确认`，`data-state="unknown"` 不用红），Runner 段红 `需 Runner ≥ <min>` | `Microsandbox（未就绪）`（warn）+ 3 个中性未确认段 + 红 `需 Runner ≥ <min>`（有门槛时） | 总体 warn `--hui-warn`；升级段与缺失段 `--hui-error`；`unknown` 段 `--hui-muted` | 所有者可升级：`当前 Runner 未上报 Microsandbox 探测，需升级至 <min> 及以上；在线时可使用右上角「检查更新」（Runner < 0.10.2 请在机器上按原方式升级），升级后须等待新探测通过`；非所有者：`当前 Runner 未上报 Microsandbox 探测，请联系机器所有者升级 Runner 至 <min> 及以上` |
| 在线 · 支持系统 · 已上报但最新失败/超时/不可解析，或达标但尚无有效结果 | `state="not_ready"`, `ready=false`，`reasonCode` 为首项失败/异常码，`checks` 为服务端复核后的四项 | `Microsandbox（未就绪）` + `Linux KVM`（或红 `KVM 权限不足`/`缺 Linux KVM`）+ `msb 0.x.y`（或红 `缺 msb`/`msb 版本过低`/`msb 运行时异常`，unknown 为 `msb 未确认`）+ `Docker 构建`（或红短标签如 `Docker 未启动`/`Docker 权限不足`/`仅远程 Docker`/`Docker 构建不可用`）+ 仅当 Runner 不达标时红 `需 Runner ≥ <min>` | 总体 warn `--hui-warn`；通过段默认文字色；`fail` 段 `--hui-error`；`unknown` 段 `--hui-muted` | 脱敏 `reason`（多缺失项用 `；` 连接），若 `awaitingReprobe` 前拼 `重启/恢复在线后需重新探测确认：` |
| 在线 · 四项全过 | `state="ready"`, `ready=true` | `Microsandbox（已就绪）` + `Linux KVM` + `msb <实际版本>`（如 `msb 0.9.0`）+ `Docker 构建`（**无 Runner 最低版本段**，Q5） | 状态 `--hui-success` 加粗，其余段正常文字色 | `四项检查全部通过；最近探测时间：<probedAt 本地化>（离线或环境异常将自动撤销）` |
| 平台卡特例（`platformRunner.msb`） | `state="ready"`（≥1 合格在线节点）/ `not_ready`（有在线节点但无合格）/ `offline`（范围内无在线平台节点）；`contribution` 为 1/0/0 | 同上行规则；平台行在标题下方负载上方，前缀可带 `<os> · <arch> · `（来自被选中代表节点，无报告时不显示）；`state="offline"` 显示 `Microsandbox（离线）` 或离线保留诊断样式（无节点在线但有历史离线代表报告时按离线规则） | 同上 | 就绪时：`范围内在线平台节点已满足全部四项；展示同一台节点诊断` + 该节点 `probedAt`；未就绪时：代表单台在线节点（无报告则为空）的四项脱敏原因；全离线：`项目可调度范围内平台执行节点均离线，贡献 0 台`（不泄露节点数以外的主机名/路径） |

`platform` 代表节点挑选算法（纯函数内确定）：先过滤出 `online==true` 的节点并各自独立算 `EvaluateNodeMicrosandbox`；若存在 `ready==true` 者，取 `probedAt` 最新（相同则按内部 key 字典序）的那一台作为 `Msb` 四项、`msbVersion`、`probedAt` 的唯一来源，`contribution=1`；若无 `ready` 但有在线节点，取 `probedAt` 最新（无 `probedAt` 排后，再按内部 key）的**同一台在线节点**完整四项作为 `Msb` 展示来源，`state="not_ready"`、`contribution=0`；若无任何在线节点，`state="offline"`、`online=false`、`ready=false`、`contribution=0`（可在 `probedAt`/`reason` 保留范围内最近离线报告的时间供悬停参考，但四项摘要在无报告时不造数）。**任何情况下输出的 `Msb.Checks` 都只来自一台节点。**

#### 应用用例与事务边界

| 用例或命令 | 执行顺序 | 事务或一致性边界 | 失败与恢复 |
| --- | --- | --- | --- |
| UC-1 本地一轮探测（`msbprobe.Probe`） | ① `probedAt` 取本次探测完成时刻（`time.Now().UTC()`）；② 非 `linux` 或架构不支持 → 不启动子进程，直接返回四项 `unknown(not_applicable)`（`runnerVersion` 项仍按本地版本填结果但视图统一为不支持），服务端判 `unsupported`；③ 支持平台内并发跑两支路子 context（受同一 `timeout` 总预算约束）：A 支路 `os.Stat("/dev/kvm")` + `msb --version` + 一次 `msb doctor`，解析 KVM 组与运行时组；B 支路本地 Docker endpoint/`docker info`/`buildx version`/`buildx --call=check -o type=oci,dest=/dev/null`；④ 本地 `runnerVersion` 按下发 `minRunnerVersion` 判定；⑤ 汇总 `reasonCode`（按 KVM → runtime → dockerBuild → runnerVersion 取首个非 pass 项，`reason` 汇总全部未过/未确认项），用固定模板脱敏文本，`ready` 写本地自评值 | 纯内存与外部只读子进程，无 DB 事务；每次探测产出独立不可变结果对象 | 超时、进程异常退出或输出无法解析统一使对应未确认项为 `status="unknown"`（`code` 为 `*_timeout` / `msb_doctor_unparseable` 等，文案写超时/无法解析而不写未安装），已完成且明确的失败项保留 `fail`；总体一律未就绪。Scheduler 内 recover panic 并生成 `probe_internal_error`（`unknown`）报告，不堆积 goroutine |
| UC-2 后台探测调度（`msbprobe.Scheduler`） | 启动 goroutine：立即 `Trigger()`（启动/重注册场景）；`select` 监听 `ticker(interval)`、`triggerCh`（容量 1 非阻塞投递）、`configCh`（阈值/间隔变更则重置 ticker）、`ctx.Done()`；每轮通过原子 `running` CAS 单飞执行 `Probe` | 单进程内存，单 goroutine 串行消费触发信号；`Latest()` 用 `sync.RWMutex`/atomic.Pointer 读不可变快照，O(1) 不阻塞 | 上一轮未完成时到达的 tick 合并为“结束后立即再跑一轮或跳过”——采用跳过重叠（CAS 未获得锁直接丢弃该 tick 但保留周期 ticker），保证不会在慢探测时堆积 goroutine；`interval` 夹在 [15s, 600s] 默认 60s，`timeout` 夹在 [5s, 120s] 默认 30s 且不超过 `interval` |
| UC-3 Runner 注册（含 renew / 重注册） | handler 解析可选 `microsandbox` 与 `instanceId` → 生成新 session token 与新 `probeToken=T_new` → 构造 `Runner`（`MicrosandboxProbeToken=T_new`；`MicrosandboxReport` 统一置 `nil`，遵循 Q15“注册后立即探测、随心跳上报”，使重启/重注册后旧成功记录即刻清空）→ `RegisterRunner` 落库 → 返回 `microsandboxProbe{..., probeToken:T_new}` | 沿用 `RegisterRunner` 单行 insert/update（`owner_user_id` 条件不变）；`microsandbox_report=NULL` 与 `microsandbox_probe_token=T_new` 在同一条 SQL 中更新，原子生效 | 旧 Runner 不带 `instanceId`/`microsandbox`：服务端生成新 token、报告置 `nil`，注册照常成功；带旧缓存且 token 失配：忽略旧报告，不写为就绪；DB 写失败仍返回 500（既有语义，不含探测副作用） |
| UC-4 Runner 心跳持久化（`RunnersRepo.RunnerHeartbeat`） | 开启 DB 事务（或用 `SELECT ... FOR UPDATE` 复用 `lockRunner`）：读取当前行 `status`、`last_seen_at`、`microsandbox_probe_token`、`microsandbox_report` → 计算 `instanceChanged`（入参 `InstanceID` 非空且库内已存报告 `report.InstanceID` 非空且两者不同）或 `offlineRecovery`（原 `status != online` 或 `last_seen_at` 早于 `now-90s`）→ 若变化则生成新 `T_new`（无变化沿用当前 token，空则初始化）→ 判定 `report` 是否可写：`report != nil && report.ProbeToken == currentToken && !report.ProbedAt.IsZero()`，且若库内已有同 token 报告则要求 `report.ProbedAt` 不早于已存 `probedAt`（相等且 JSON 内容一致则跳过该列更新）；写入 `microsandbox_report` / `microsandbox_probe_token`（如需变更）以及原有 `status=online, last_seen_at, runtimes, native_sandbox_available, runner_version, session_expires_at` → 提交后返回有效 `probeToken` | **单行短事务**（现有 `RunnerHeartbeat` 只是单行 update，升级为带行锁单行事务，锁持有期间**不执行任何外部命令/网络请求**，仅 JSON 序列化与字符串比较，毫秒级）；保证 token 校验与报告更新原子性，旧 token 心跳并发到达不会覆盖新 token 报告 | 报告 `probedAt` 过旧/非法、token 不匹配 → 只忽略报告字段（且若 token 因离线恢复刚轮换则响应返回新 token），**心跳本身仍成功并刷新 `last_seen_at`**（绝不因探测异常导致心跳失败或机器误离线）；DB 错误回滚并返回 500（既有语义） |
| UC-5 worker/本地平台节点探测与上报 | `executeRuns` 进程启动时启动 `msbprobe.Scheduler`（平台本地阈值来自同一 `AGENTFLOW_MICROSANDBOX_*` 环境变量默认值；`probeToken` 对 worker 内部固定为进程启动随机 `bootID` 并写入报告）→ `heartbeatInstance`（每 `leaseTTL/3`）把 `Scheduler.Latest()`（nil 时传 nil）放入 `EngineInstance.MicrosandboxReport` → `HeartbeatEngineInstance` upsert `engine_instances`（`microsandbox_report` 列在 `DoUpdates` 列表中，nil 写 `NULL`）→ API 侧聚合时查 `lease_until > now` 行解析报告 | `engine_instances` 单行 upsert（主键 `instance_id`），无跨表事务；首次探测完成前缓存 nil 使重启进程首跳即清掉旧行报告 | 报告序列化失败（结构固定不会发生，防御性跳过本列更新）不影响租约心跳；worker 离线即 `lease_until <= now`，不计入在线节点；重新探测通过并落库后自动恢复贡献 |
| UC-6 页面数据读取与平台/汇总聚合 | `GET /api/runners?projectId=P`：按现有分支鉴权与 `RunnersForUser` → `runnerViewForUser` 脱敏 → 为每个用户可见机器计算 `Msb`（`domain.EvaluateRunnerMicrosandbox`，使用当前阈值）→ 返回；未登录公开分支不填 `Msb`。<br>`GET /api/runners/default?projectId=P`：算 `defaults` 与 `platformRunnerStatus`（内部调用 `engine.PlatformMicrosandboxNodes(P)` + `AggregatePlatformMicrosandbox` 得到 `platform.Msb`）→ 计算 `microsandboxAutoAssign`（`enabled = P!="" && defaults.ProjectRunnerMode=="auto"`；`personalSharedCount` = `RunnersForUser(userID,P)` 中 `ID` 去重后满足 `CanUseInProject && Status=="online" && Msb.Ready` 的数量；`platformContribution = platform.Msb.Contribution`；`readyCount = personalSharedCount + platformContribution`） | 只读查询（`runners` 全表读取沿用 `repo.Runners()` 一次 SQL + `engine_instances` 一次 SQL，无逐节点查询或远程调用）；两次查询间状态可能跨过心跳为最终一致快照（15s 下轮自愈，可接受） | 任何机器无报告不报错；配置阈值非法（如为空）时视为服务端配置错误：Runner 版本/msb 版本项按不通过或安全回退处理并打服务端告警日志（推荐启动配置校验失败拒绝启动或回退到代码默认已验证常量并告警，见契约约束）；汇总绝不为负数，平台贡献恒 ∈ {0,1} |
| UC-7 FR-005 / FR-006 逐节点查询（Go 契约，供下游后续调用） | `Engine.MicrosandboxNodesForProject(projectID string, userID int64) ([]domain.MicrosandboxNodeResult, error)`：校验项目存在、未归档且用户为可写成员（与 `autoAssignCandidates` 一致）→ 分别产出个人/共享机器（`RunnersForUser` + `CanUseInProject`，每行带 `runner.ID` 与 `Msb`）与平台逐节点观测（池 Runner 保留其内部 `runner.ID` 供调度绑定，本地/worker 保留内部 `instanceID` 键） | 只读无事务；每次调用基于最新 DB 快照重新计算（无本地跨调用缓存），天然无 300s 宽限 | 未授权/非项目可写成员统一返回 `nil, repo.ErrRunnerProjectDenied`（`internal/engine` 允许 import `internal/repo`），绝不把未授权节点放进可用集；可用候选条件为 `m.Online && m.Msb.Ready`（负载筛选留给 FR-006 容量准入，本节点不提前剔除满载机器） |

### 数据库表结构

不新建表；只给既有 `runners` 与 `engine_instances` 各增加可空列。`runners` 的 `OS`、`Arch`、`RunnerVersion` 已有列（`os` size:32、`arch` size:32、`runner_version` size:64），在 `Msb` 视图中统一带出，无需重复落库。

| 表 | 字段与类型 | 约束与索引 | 读写及关联 |
| --- | --- | --- | --- |
| `runners`（模型 `runnerRow`） | 新增 `microsandbox_report`：`[]byte`，GORM tag `gorm:"column:microsandbox_report;type:json"`，MySQL `JSON NULL`（SQLite 测试库兼容 JSON 序列化字节）；内容为序列化后的 `domain.RunnerMicrosandboxReport`（含最后一次收到的有效 `probeToken`）。<br>新增 `microsandbox_probe_token`：`string`，GORM tag `gorm:"column:microsandbox_probe_token;size:64"`，MySQL `VARCHAR(64) NULL`（空串/NULL 兼容） | 两列均可空，无默认值约束，无外键；不新增索引（只按既有主键 `id` 或全量小表读取，不按 token 查询）。`allModels()` 已含 `runnerRow`，`autoMigrateIncremental` 启动自动补列 | 写：`RegisterRunner`（每次注册写新 token 与对应报告或 NULL）、`RunnerHeartbeat`（行锁校验后条件更新报告列，token 变化时更新 token 列）；非报告更新路径（`SetRunnerRunLimit`、`SetRunnerRuntimeStatus` 等）不触碰这两列。读：`runnerFromRow` 解析进 `domain.Runner.MicrosandboxReport`（`json:"-"`）与 `MicrosandboxProbeToken`（`json:"-"`）。关联：不依赖 `name` 关联，所有卡片与计数均以 `id` 为键 |
| `engine_instances`（模型 `engineInstanceRow`） | 新增 `microsandbox_report`：`[]byte`，GORM tag `gorm:"column:microsandbox_report;type:json"`，MySQL `JSON NULL`；内容来自本进程 `msbprobe.Scheduler.Latest()` 序列化（进程内自生成 `probeToken` 填进程 boot UUID） | 可空，无默认值，无外键，不新增索引（在线查询已有 `idx_engine_instances_live` 于 `lease_until`）。`allModels()` 已含 `engineInstanceRow` | 写：仅 `EngineInstancesRepo.HeartbeatEngineInstance` 在既有 upsert `DoUpdates` 的 `AssignmentColumns` 中追加 `microsandbox_report`（nil → `NULL`）；`role` 非 `worker`/`all`（如 `api`）进程不写探测缓存即保持 NULL。读：`LiveEngineInstancesWithMicrosandbox(now)` 查询 `lease_until > ? AND role IN ('worker','all')`（沿用 `HasLiveWorker` 的角色条件）用于平台逐节点聚合；该表内容**不直接经 HTTP 外发** |

迁移、兼容与回滚方案：
1. **增量 DDL 双通道与现有项目一致**：代码启动 `repo.Open()` → `autoMigrateIncremental` 自动补缺失列（不改已有列）；同时新增手工 SQL `migrations/058_microsandbox_readiness.sql`，严格仿照 `migrations/053_runner_display_name.sql` 用 `information_schema.columns` 判断 + `PREPARE` 动态执行 `ALTER TABLE`，可重复执行不报错。脚本内容：为 `runners` 加 `microsandbox_report JSON NULL`、`microsandbox_probe_token VARCHAR(64) NULL`；为 `engine_instances` 加 `microsandbox_report JSON NULL`。
2. **回填**：**不做任何历史回填**（尤其绝不回填 `ready=true`）。NULL 表示“未收到有效上报”，自然落入旧版升级提示或未就绪 `no_valid_result` 分支。
3. **滚动升级兼容**：新服务端 + 旧 Runner：旧 Runner 不带新 JSON 字段、忽略响应里新增的 `microsandboxProbe` 对象，注册/心跳完全不变；旧服务端 + 新 Runner：新 Runner 发送额外 JSON 字段，Go `encoding/json` 默认忽略未知字段，响应无 `microsandboxProbe` 时 Runner 使用本地默认 60s/30s 和内置默认阈值，不影响心跳与任务执行。
4. **回滚**：功能代码回滚后，旧二进制完全忽略新增可空列，无需回滚数据库即可继续运行；如运维要求清理列，在停服窗口手工执行 `ALTER TABLE runners DROP COLUMN microsandbox_report, DROP COLUMN microsandbox_probe_token` 与 `ALTER TABLE engine_instances DROP COLUMN microsandbox_report`（不在代码里写自动删列逻辑）。

### 接口与集成契约

所有接口**不新增路由**，只扩展已有 JSON 请求/响应；可选字段缺失即旧协议兼容。以下 JSON 字段名是实现契约。

#### 核心 JSON 结构示例

`domain.RunnerMicrosandboxReport`（内部持久化列 + 注册/心跳请求中的 `microsandbox` 对象）：

```json
{
  "probeToken": "9f0b...64hex（Runner 从服务端响应取得并原样带回）",
  "instanceId": "7b21e3c0-....（Runner 进程启动随机 UUID）",
  "probedAt": "2026-12-29T06:30:12.345Z",
  "os": "linux",
  "arch": "amd64",
  "runnerVersion": "0.14.0",
  "msbVersion": "0.8.6",
  "ready": false,
  "checks": {
    "kvm":          { "status": "pass", "code": "ok", "reason": "KVM 设备与访问权限正常" },
    "runtime":      { "status": "fail", "code": "msb_version_low", "reason": "msb 版本 0.8.6 低于最低兼容版本 <minMsbVersion>" },
    "dockerBuild":  { "status": "pass", "code": "ok", "reason": "本机 Docker 守护进程、构建与导出能力正常" },
    "runnerVersion":{ "status": "pass", "code": "ok", "reason": "Runner 版本满足要求" }
  },
  "reasonCode": "msb_version_low",
  "reason": "msb 版本 0.8.6 低于最低兼容版本 <minMsbVersion>"
}
```

`domain.MicrosandboxStatus`（管理 API 中 `runner.msb` / `platformRunner.msb` 的输出结构；**服务端计算，`probedAt` 原样透传 `report.ProbedAt`，服务端接收时刻绝不覆盖它**）：

```json
{
  "state": "not_ready",
  "online": true,
  "ready": false,
  "supported": true,
  "legacy": false,
  "awaitingReprobe": false,
  "os": "linux",
  "arch": "amd64",
  "runnerVersion": "0.14.0",
  "msbVersion": "0.8.6",
  "probedAt": "2026-12-29T06:30:12.345Z",
  "checks": {
    "kvm":          { "status": "pass", "code": "ok", "reason": "..." },
    "runtime":      { "status": "fail", "code": "msb_version_low", "reason": "..." },
    "dockerBuild":  { "status": "pass", "code": "ok", "reason": "..." },
    "runnerVersion":{ "status": "pass", "code": "ok", "reason": "..." }
  },
  "reasonCode": "msb_version_low",
  "reason": "msb 版本 0.8.6 低于最低兼容版本 ...",
  "contribution": 0
}
```

（`contribution` 只在 `platformRunner.msb` 上有业务意义：平台就绪 1、未就绪 0、离线 0；普通 `runner.msb` 可省略 `omitempty` 或恒为 0，前端不读取普通行的 `contribution`。）

`microsandboxProbe`（注册与心跳响应下发给 Runner 的集中探测配置）：

```json
{
  "intervalSeconds": 60,
  "timeoutSeconds": 30,
  "minRunnerVersion": "0.14.0",
  "minMsbVersion": "<兼容性验证确定的 msb 最低版本>",
  "probeToken": "9f0b...64hex"
}
```

原因码与文案映射（Runner 构造脱敏 `reason` 与前端 `lfT` 映射共用语义，前后端测试覆盖）：

| 检查项 | `code` | `status` | 含义 / 前端中文短标签（完整原因在 `reason` 与悬停） |
| --- | --- | --- | --- |
| 通用 | `ok` | `pass` | 通过 |
| 通用（项） | `not_applicable` | `unknown` | 系统不支持，未执行该项探测（不展示缺依赖） |
| 通用（项） | `unknown` / `probe_internal_error` | `unknown` 或 `fail` | 未知未确认 / 探测内部异常（内部异常整机未就绪，对应项 `unknown` 或 `fail` 以是否确认缺失为准：进程异常退出一律 `unknown` + 原因“探测未完成/异常退出”，**不误报未安装**） |
| 整机摘要 | `no_valid_result` | — | 达标 Runner 尚无有效探测结果（未上报或首次未完成），显示“尚未收到有效探测结果” |
| 整机摘要 | `legacy_runner_no_report` | — | 旧版 Runner 未上报且版本低于门槛，显示升级门槛与权限文案 |
| 整机摘要 | `awaiting_reprobe` | — | token 失效（重启/离线恢复）等待新探测；也可作 `awaitingReprobe` 布尔值 + 前缀文案（本设计用布尔 `awaitingReprobe` 字段，`reasonCode` 保持具体检查失败码或 `no_valid_result`） |
| kvm | `kvm_missing` | `fail` | `/dev/kvm` 不存在 → 红 `缺 Linux KVM`（悬停“缺少 /dev/kvm 虚拟化设备”） |
| kvm | `kvm_permission` | `fail` | `/dev/kvm` 存在但 doctor 报告 KVM access 权限不足 → 红 `KVM 权限不足`（悬停“设备存在，但当前执行身份无 KVM 读写权限”） |
| kvm | `kvm_unavailable` | `fail` | `CPU virt` 不可用、`KVM APICv` 阻断或 doctor KVM 组其他失败 → 红 `KVM 不可用`（附组件级脱敏说明） |
| kvm | `kvm_doctor_unconfirmed` | `unknown` | 设备存在但 `msb` 缺失/异常退出/超时导致 doctor 未能完成 KVM 权限确认 → 中性 `KVM 未确认` |
| runtime | `msb_missing` | `fail` | `exec.LookPath("msb")` 未找到或执行报 ENOENT → 红 `缺 msb` |
| runtime | `msb_version_low` | `fail` | `msbVersion` 解析成功但 < `minMsbVersion`（客户端与服务端均判）→ 红 `msb 版本过低`（**不报缺 msb**） |
| runtime | `msb_runtime_unhealthy` | `fail` | doctor 中 `libkrunfw` 或其他非 KVM 必要运行时依赖/宿主机健康检查行 `✗` 失败 → 红 `msb 运行时异常`（reason 指明白名单组件名如 `libkrunfw`，不含库文件路径） |
| runtime | `msb_version_unparseable` | `unknown`（若 doctor 同时失败则按具体 fail 归类） | `msb --version` 输出无法解析出版本号 → 中性/原因说明“msb 版本无法解析，运行时未确认通过”，总体未就绪 |
| runtime | `msb_doctor_timeout` / `msb_doctor_unparseable` / `msb_doctor_failed` | `unknown`（若输出含明确 KVM/依赖失败行则对应项 `fail`） | 探测超时、doctor 输出无法识别、doctor 非零退出但无可识别失败项 → 对应未确定项 `unknown`，reason 写“自检超时/输出无法解析/自检异常退出（退出码 N）”，**不把未知项写成未安装** |
| dockerBuild | `docker_remote_only` | `fail` | `DOCKER_HOST` 或当前 `docker context` 有效 Host 不是 `unix://`（如 `tcp://` 远端、`ssh://`）→ 红 `仅远程 Docker`（悬停说明需本机 unix socket Docker 守护进程，不显示远端主机地址） |
| dockerBuild | `docker_daemon_stopped` | `fail` | `docker info` 报 `Cannot connect`/`connection refused`/`dial unix ... no such file` 等 → 红 `Docker 未启动` |
| dockerBuild | `docker_permission_denied` | `fail` | `docker info` 报 `permission denied` 访问 socket → 红 `Docker 权限不足`（reason“当前执行身份无 Docker socket 访问权限，请加入 docker 用户组或授权后重试”，不含用户 home 路径） |
| dockerBuild | `docker_cli_missing` | `fail` | 找不到 `docker` CLI → 红 `缺 Docker CLI`（归入 dockerBuild 项） |
| dockerBuild | `docker_build_unavailable` | `fail` | `docker buildx version` 失败，或 check 阶段 `load build definition` / BuildKit 会话 / 构建校验报错 → 红 `Docker 构建不可用` |
| dockerBuild | `docker_export_unavailable` | `fail` | `docker info` 正常且 buildx 可用，但 `--call=check -o type=oci,dest=/dev/null` 在 exporting 阶段报错（非 build definition 阶段）→ 红 `Docker 导出不可用` |
| dockerBuild | `docker_check_timeout` / `docker_probe_timeout` | `unknown` | 构建/导出检查超时，结果未确认 → `status="unknown"`（不写“缺 Docker”），前端渲染中性提示段 `Docker 探测超时`（或 `Docker 构建未确认`），整机 `state="not_ready"`、悬停 reason 明确为超时 |
| runnerVersion | `runner_version_low` | `fail` | 服务端重算 `RunnerVersion < minRunnerVersion` → 红 `需 Runner ≥ <min>` |
| runnerVersion | `ok` | `pass` | 达标（不在状态行显示门槛） |

> 状态与配色的统一收口规则（消除上表歧义）：`check.status` 只有三值——`pass`（正常文字色）、`fail`（明确缺失/权限/配置不达标，红色 `--hui-error`）、`unknown`（未探测/未上报/超时/崩溃/不可解析导致无法确认该项，**中性色 `--hui-muted`** 或 `--hui-warn`，文案为“未确认/超时/未收到上报”，**绝不出现“缺 ××”或“未安装”**）。`Msb.state` 整机状态只有 `ready`（绿）、`not_ready`（warn，含超时/异常/无结果/等待重探）、`unsupported`（中性灰）、`offline`（离线，中性标识 + 上次诊断）。没有“检测中”“检测异常”枚举值；`awaitingReprobe=true` 时 `state` 仍为 `not_ready`。

| 契约 | 调用方 → 提供方 | 输入与输出 | 错误、兼容与安全要求 | 定义或代码位置 |
| --- | --- | --- | --- | --- |
| `POST /runners/register` 与 `POST /api/runners/register`（既有接口扩展） | Runner daemon（含云端池 Runner）→ `runnerRegister` | 请求新增可选 `instanceId`（string）、`microsandbox`（`RunnerMicrosandboxReport`，首次注册可不带）。响应新增 `microsandboxProbe`：`{intervalSeconds:60, timeoutSeconds:30, minRunnerVersion, minMsbVersion, probeToken}`（`heartbeatInterval: 30` 保持不变） | 鉴权、409/401/503 语义完全沿用现有代码；`microsandbox` 解析失败按 decode 失败处理仅限结构类型错误（如非对象），普通探测失败内容本身仍是合法对象可入库。持久化：`microsandbox_probe_token` 写响应返回的 `probeToken`；报告仅接受非零 `probedAt`（且若带 `probeToken` 需为空或等于本次 token——首次注册无 token 时由服务端盖章为该 token），否则写 NULL。不因为未上报探测而拒绝注册 | `internal/httpapi/runners.go` `runnerRegister`；`internal/runner/client.go` `RegisterRequest/RegisterResponse` |
| `POST /runners/heartbeat` 与 `POST /api/runners/heartbeat`（既有接口扩展） | Runner daemon → `runnerHeartbeat` → `RunnersRepo.RunnerHeartbeat` | `domain.RunnerHeartbeat` 新增 `instanceId`（`json:"instanceId,omitempty"`）、`microsandbox`（`json:"microsandbox,omitempty"`）。响应新增 `microsandboxProbe`（结构同上，`probeToken` 为服务端该行当前有效 token） | `RunnerHeartbeat` repo 签名改为 `(probeToken string, err error)`（仅 1 处生产调用，测试同步改）。`domain.RunnerHeartbeat` 上的 `Version` 若非空照旧更新 `runner_version`；计算四项复核时服务端用落库后的 `RunnerVersion` 而非盲信 report 内版本。响应 `runLimit`、`expiresAt`、`serverTime` 与 20s 客户端心跳超时不变。旧版心跳无 `instanceId`/`microsandbox` 正常入库并返回非空 `probeToken` | `internal/httpapi/runners.go` `runnerHeartbeat`；`internal/repo/runners.go` `RunnerHeartbeat`；`internal/domain/runner.go` `RunnerHeartbeat` |
| `GET /api/runners`（既有接口扩展） | 前端 `refreshRunners` / 用户 → `runnersHandlers.runners` | 认证用户分支的每个 `RunnerProjectView` 内嵌 `runner` 字段增加 `msb`（`MicrosandboxStatus`）；顶层仍是数组（原型与现有代码都是直接数组，`state.runners = runners`） | **安全硬约束**：未登录/`!mine && projectID==""` 的公开早退分支（`runners.go:230-239`）返回项中 `msb` 必须为 `nil`（因 repo 只填 `json:"-"` 的原始字段，`Msb` 只在 `runnerViewForUser` 或其后设置，天然满足）。共享非所有者拿到的 `msb` 已脱敏且无路径，且不含 `probeToken`。同名机器各自按 `id` 与各自 `Msb` 返回 | `internal/httpapi/runners.go` `runners` / `runnerViewForUser`；`internal/domain/runner.go` `Runner.Msb` |
| `GET /api/runners/default?projectId=`（既有接口扩展） | 前端 `refreshRunners` → `runnerDefault` | 响应在现有 `runner`、`platformRunner`（`domain.PlatformRunnerStatus` 内嵌 `msb` 字段）之外新增：<br>`minMicrosandboxRunnerVersion`（string）、`minMicrosandboxMsbVersion`（string）、`microsandboxAutoAssign`：`{enabled: bool, readyCount: int, personalSharedCount: int, platformContribution: int}` | 需登录（既有）。`platformRunner.msb` 聚合范围为当前 `projectID` 可调度平台节点；不返回单台池节点列表或节点名/ID/IP/路径，只返回代表单台节点的脱敏 `Msb` 字段（`os/arch/runnerVersion/msbVersion/checks/probedAt/reason`）与 `contribution`（0 或 1）。`microsandboxAutoAssign` 完全服务端计算；`projectID==""` 时 `enabled=false`、`readyCount=0`（或 `platformContribution` 仅供展示，前端无项目非 auto 不追加） | `internal/httpapi/runners.go` `runnerDefault` / `platformRunnerStatus`；`domain.PlatformRunnerStatus` 增加 `Msb *MicrosandboxStatus \`json:"msb,omitempty"\`` |
| 平台管理写接口（`PUT /api/runners/platform/run-limit` 等复用 `platformRunnerStatus` 的返回） | 前端 → `runnersHandlers` | `platformRunner` 同样带 `msb` | 走同一个 `platformRunnerStatus` 组装函数即可一致获得；无需单独改逻辑 | `internal/httpapi/runners.go` |
| 检查更新入口（既有，不改动） | 前端按钮 → `GET/POST /api/runners/:id/maintenance` | 不变 | 所有者且在线可用（服务端强制 `OwnerUserID==user.ID` 否则 403；`SupportsCLISettings` 0.10.2 否则 409 提示本机升级）。本需求在升级按钮上不加“置为就绪”副作用，升级后 Runner 重启 → 新 `instanceId` + token 轮换 → 新探测通过才就绪 | `internal/httpapi/runner_maintenance.go`；`web/app/runners.js` `checkRunnerUpdate` |
| `RunnerMicrosandbox` Go 查询契约（供 FR-005/FR-006 后续调用，本节点实现并单测，不改其调用方流程） | FR-005 选型 / FR-006 准入（engine 内部包）→ `*engine.Engine` 与 `domain` | 新增类型 `domain.MicrosandboxNodeResult`：`{RunnerID string (自托管行 ID 或池 Runner 内部 ID；本地/worker 节点为空串), InstanceID string (本地/worker 实例内部标识), Kind string ("personal"\|"shared"\|"platform_pool"\|"platform_local"\|"platform_worker"), Online bool, Msb MicrosandboxStatus}`；`Msb.Online/Ready/Checks` 与页面同一判定函数。<br>方法：`Engine.MicrosandboxNodesForProject(projectID string, userID int64) ([]domain.MicrosandboxNodeResult, error)`；`domain.EvaluateRunnerMicrosandbox(r Runner, t MicrosandboxThresholds) MicrosandboxStatus` | `projectID` 非空且用户非该项目可写成员（或项目已归档/不存在）时统一返回 `nil, repo.ErrRunnerProjectDenied`，绝不把未授权节点放进结果（`internal/engine` 可直接引用 `internal/repo` 的既有错误值）。**FR-006 可用候选硬过滤条件为 `r.Online && r.Msb.Ready`（不受 `load` 影响），不得使用前端传来的 ready 值**；池 Runner 的 `RunnerID` 仅供后端内部绑定调度使用，HTTP 平台卡响应不含该列表 | `internal/engine/microsandbox_readiness.go`、`internal/domain/runner_microsandbox.go`（新建） |

#### `msb doctor` 文本解析与失败分类细则（实现 `internal/msbprobe/parse.go` 的契约）

输入为一次 `msb doctor` 的 `stdout + "\n" + stderr` 与退出码、错误类型（是否 `context.DeadlineExceeded`）。纯函数、不执行外部命令，方便全量表驱动单测：

1. **上下文超时**：`ctx.Err() == context.DeadlineExceeded`（或命令因 timeout 被 kill）→ 优先判超时分支：若已收集到部分输出且能明确识别某项 `✗`，该项仍可标 `fail`，其余未确认项标 `unknown`（`code="msb_doctor_timeout"`），总体 `ready=false`。
2. **行扫描**：按 `\n` 切分，去 ANSI 颜色控制码（正则 `\x1b\[[0-9;]*m`），去首尾空白。忽略空行。识别三类行：
   - 状态行：首字符（trim 后）为 `✓`（pass）、`✗`/`✘`/`×`（fail）、`!`/`⚠`（warn/注意：除明确说明非致命外，非 0 退出码下保守归入对应检查项异常；`!` 在 exit 0 时不单独判失败，记入脱敏提示或忽略）。
   - 标签提取：去掉前导符号与空白后，按连续空格/制表符切分，第一段为标签关键字（如 `msb`、`libkrunfw`、`CPU`、`KVM` 组的多词标签需用前缀匹配：`"KVM device"`、`"KVM access"`、`"KVM APICv"`、`"CPU virt"`、`"libkrunfw"`、`"msb"`、`"Host setup is ready"`，以及 `"MSB_HOME"`/`"Platform"`/`"Version"`/`"Secret store"` 这些 `•` 信息行直接跳过不判失败）。
   - 汇总行：包含 `"Host setup is ready"`（`✓` 前缀）记 `hostReadyLine=true`。
3. **分组归属**：
   - KVM 组：`CPU virt`、`KVM device`、`KVM access`、`KVM APICv`，以及标签含 `KVM`/`kvm` 的其他行。
   - 运行时组：`msb`、`libkrunfw` 及除上述 KVM 标签、`Platform`/`Version`/`MSB_HOME`/`Secret store` 之外出现的其他 `✗`/`✓` 检查行（未来 msb 新增宿主机依赖项自动纳入运行时组，不会漏检）。
4. **KVM 项判定组合**（Q1 + Q10）：
   - `os.Stat("/dev/kvm")` 返回 `IsNotExist`（或路径不存在错误）→ KVM `fail` / `kvm_missing`，reason“缺少 /dev/kvm 虚拟化设备”。
   - `/dev/kvm` 存在：
     - doctor 有任一 KVM 组 `✗` 行：若标签为 `KVM access` 或原始行（仅内部判断用，不外发）含 `permission`/`denied`/`权限` → `kvm_permission`（“KVM 设备存在但当前执行身份访问权限不足”）；其余 KVM 失败 → `kvm_unavailable`。
     - 无 KVM `✗` 且有 KVM 组 `✓`（特别是 `KVM access` 为 `✓` 或 doctor 整体 `hostReadyLine`）→ KVM `pass`（前提：无权限线索且 doctor 正常结束）。如果 doctor 退出码非 0 但没有任何 KVM 失败行而运行时组有失败 → KVM 可判 `pass`（只要 `KVM access` 行明确为 `✓`；若没有明确 `KVM access` `✓` 行则保守判 KVM `unknown` 以免把未确认项当通过）。
     - doctor 未能产出任何 KVM 组行（如 `msb` 缺失根本没跑 doctor、输出为空或格式完全不认识）→ 若 `/dev/kvm` 存在则 KVM `unknown` / `kvm_doctor_unconfirmed`（“已存在 /dev/kvm，但未完成 KVM 访问权限自检”）。这严格满足 Q7 与 Q10“即使设备存在，自检报告权限不足也须未就绪”，同时不把“未能检测”写成“设备缺失”。
5. **运行时项判定组合**（Q2 + Q14）：
   - `msb` CLI 缺失 → `fail` / `msb_missing`（即使 doctor 未运行，运行时项也是确定缺失）。此时 `msbVersion` 为空，服务端复核也必判运行时不过。
   - `msb --version` 解析失败或版本为 `< minMsbVersion` → `fail` / `msb_version_low`（版本过低用 `msb_version_low`；无法解析用 `msb_version_unparseable` 且 `unknown`），即使 `msb doctor` 全绿也判运行时未过（Q14 硬性要求）。
   - 版本达标后看 doctor：有运行时组 `✗` 行 → `fail` / `msb_runtime_unhealthy`，reason 用白名单组件名拼接（如“运行时组件检查未通过：libkrunfw”）；无运行时 `✗` 且 `hostReadyLine==true`（或所有识别出的检查行均为 `✓` 且 exit 0）→ `pass`；exit 非 0 但无可识别失败行、或没有任何检查行（如输出报错 usage/help 文本）→ `unknown` / `msb_doctor_unparseable`（“msb doctor 输出无法解析或自检未完成”）；doctor 超時且无明确 `✗` → `unknown` / `msb_doctor_timeout`。
6. **CLI 环境一致性**：`msb` 与 `docker` 均用 `exec.LookPath`（继承 Runner 进程的 `PATH` 与实际执行用户 `HOME`/`MSB_HOME`），**不修改 `MSB_HOME`、不注入 `DOCKER_HOST`**（读取环境只为校验是否指向本机 socket）；工作目录设为 `os.TempDir()`（或 Runner 指定 workspace 根，但不能落到某个用户仓库里写文件）；命令不带 shell（`exec.CommandContext(ctx, name, args...)`，无 `sh -c`，避免参数注入）；`msb doctor` 绝不传 `--fix` / `-y`。

#### 本地 Docker 检测算法细则（实现 `internal/msbprobe/probe.go` 的契约）

1. `docker` CLI 找不到 → `docker_cli_missing`（`fail`）。
2. 有效 endpoint 判定：优先读 `os.Getenv("DOCKER_HOST")`（trim 非空）；否则运行 `docker context inspect --format {{.Endpoints.docker.Host}}`（5s 超时）取当前 context Host（失败可再退回默认 `unix:///var/run/docker.sock` 仅当 `DOCKER_CONTEXT` 也为空时；若显式设置了 `DOCKER_CONTEXT` 且 inspect 失败则判 `docker_daemon_stopped` 或 `unknown` 不盲目回退）。若 endpoint 为空默认 `unix:///var/run/docker.sock`；**endpoint scheme 不是 `unix`（`strings.HasPrefix(endpoint, "unix://")` 为假）→ `docker_remote_only`（`fail`）**，且不再对远端地址执行构建检查。不把远端 `tcp://...` 地址写进 `reason`（只写“当前 Docker 上下文指向非本机 unix socket”）。
3. `docker info --format {{.ServerVersion}}|{{.OSType}}|{{.Driver}}`（8s 超时）：非零退出 → 检查 stderr/stdout（仅内存分类，不外发原文）：含 `permission denied`（小写匹配）→ `docker_permission_denied`；含 `cannot connect`、`connection refused`、`no such file or directory`、`dial unix`、`is the docker daemon running` → `docker_daemon_stopped`；其余 → `docker_daemon_stopped` 或 `docker_build_unavailable`（选 `docker_daemon_stopped` 并 reason“无法连接本机 Docker 守护进程或获取状态失败”）。成功但 `ServerVersion` 为空 → `docker_daemon_stopped`。
4. `docker buildx version`（5s 超时）失败 → `docker_build_unavailable`（reason“Docker buildx 构建插件不可用”）。
5. `docker buildx build --call=check --progress=plain -o type=oci,dest=/dev/null -`，`cmd.Stdin = strings.NewReader("FROM scratch\n")`，整体受探测剩余预算约束（上限 15s，若总超时剩余更短则用剩余时间）。退出码非 0 → 查看输出：出现 `exporting` / `exporter` 之后的阶段错误（如含 `exporter`/`exporting to oci`/`sending tarball` 相关错误关键字且无早期 load Dockerfile 错误）→ `docker_export_unavailable`；否则 → `docker_build_unavailable`；因 context 超时 → `docker_check_timeout`（`status="unknown"`）。退出码 0 → `dockerBuild` 为 `pass`。
6. 整个 Docker 子链与 `msb` 子链并发执行（`errgroup` 或 `sync.WaitGroup` + 两个结果槽，无共享可变 map 竞争，跑 `go test -race` 验证）。

### 分层与代码落点

| 层或模块 | 本次职责 | 代码位置 |
| --- | --- | --- |
| 领域层（`internal/domain`） | 新增报告/检查项/视图/阈值类型、原因码常量、`RunnerVersionMicrosandbox` 常量；`Runner`/`RunnerHeartbeat`/`PlatformRunnerStatus` 增加字段（原始报告与 token 字段 `json:"-"`，`Msb` 为 `json:"msb,omitempty"`）；实现支持判定、版本与阈值复核、`EvaluateNodeMicrosandbox`、`EvaluateRunnerMicrosandbox`、`AggregatePlatformMicrosandbox`、`SanitizeMicrosandboxReport`；导出 `VersionAtLeast`（包装内部 `versionAtLeast`）供 `msbprobe` 复用同一版本比较规则 | `internal/domain/runner_microsandbox.go`（新）；`internal/domain/runner.go`（改类型声明） |
| 本地探测包（`internal/msbprobe`） | `Probe` 四项探测（可注入 `commandRunner` 函数与 `statFunc`、`nowFunc` 便于单测，默认实现走真实 `exec.CommandContext`/`os.Stat`）；`msb doctor` 解析与 Docker 分类；`Sanitize` 调用 domain 脱敏；`Scheduler`（单飞、周期 ticker、立即 Trigger、配置热更新） | `internal/msbprobe/probe.go`、`parse.go`、`scheduler.go`（新建） |
| Runner 客户端层（`internal/runner`） | `RegisterRequest`/`RegisterResponse`/`HeartbeatResponse` 增加 `InstanceID`/`Microsandbox`/`MicrosandboxProbe` 字段（心跳请求类型即 `domain.RunnerHeartbeat`）；`Daemon` 增加 `instanceID`（进程启动生成）、`msbSched`、探测配置状态；`Run` 启动 `msbSched.Run` 并在 `ensureRegistered`/`registerLocked` 成功后触发立即探测；`heartbeat` 只从内存快照构造请求并处理响应里的 token 变化触发 `Trigger()`（不在心跳里等待探测）；`runnerVersion` 更新为 `RunnerVersionMicrosandbox` | `internal/runner/client.go`、`internal/runner/daemon.go` |
| Repo 层（`internal/repo`） | `runnerRow`/`engineInstanceRow` 加列；`runnerFromRow` 解析 JSON；`RegisterRunner` 写新 token/报告；`RunnerHeartbeat` 行锁事务内完成 token 轮换、离线恢复检测、`probedAt` 幂等与条件写入并返回 token；`EngineInstance` 加 `MicrosandboxReport`（指针/原始字节），`HeartbeatEngineInstance` upsert 加列；`RunnersRepo` 读取辅助（如需要 `RunnerMicrosandboxState(id)`） | `internal/repo/models.go`、`internal/repo/runners.go`、`internal/repo/runner_microsandbox.go`（新建）、`internal/repo/engine_instances.go` |
| Engine 层（`internal/engine`） | 本地执行/worker 进程探测生命周期与 `heartbeatInstance` 报告附加；按 `cloudPool` 与 `engine_instances` 计算项目可调度平台节点观测集合并调 `AggregatePlatformMicrosandbox`；实现供 FR-005/FR-006 调用的 `MicrosandboxNodesForProject`；通过 `internal/config` 的统一 env 加载函数取得阈值与周期/超时（domain 保持无 `os.Getenv` 纯函数，`httpapi` 与 `engine` 都调用 `config.LoadMicrosandboxConfig()`） | `internal/engine/microsandbox_readiness.go`（新建）；`internal/engine/run_control.go`（`Engine` 加缓存字段/心跳带上报告）；`internal/config/`（如放阈值 env 解析 helper，跟随 `internal/config/endpoints.go` 风格） |
| HTTP handler 层（`internal/httpapi`） | 在 `runnerRegister`/`runnerHeartbeat` 构造配置响应和调用 repo；在 `runners`、`runnerDefault`、`platformRunnerStatus` 组装 `Msb` 与 `microsandboxAutoAssign`；在 `runnerViewForUser` 确保非所有者 `Msb` 已脱敏；公开分支保持 `Msb=nil` | `internal/httpapi/runners.go`、`internal/httpapi/runner_microsandbox.go`（新建）；`internal/httpapi/server.go` 无需改路由 |
| DB SQL 脚本（`migrations/`） | 幂等手工 DDL 脚本，与 `autoMigrateIncremental` 补列结果完全一致 | `migrations/058_microsandbox_readiness.sql`（新建） |
| 启动装配（`cmd/agentflow`） | 在 `executeRuns` 为真时启动平台节点本地 Microsandbox 探测 goroutine（使用与 server 相同的 env 阈值与默认周期），随主 `ctx` 退出 | `cmd/agentflow/main.go`（`main` 中 `if executeRuns` 区域，约 282 行附近） |
| 前端 JS / CSS（`web`） | 新增纯函数 `microsandboxReadinessLineHTML(msb, opts)`（输入 `msb` 视图对象与 `{platform, canManageUpgrade}`，输出 `.runner-msb-line` HTML；所有文案 `lfT` 且 `escapeHTML`）；`platformRunnerCardHTML` 在 `.runner-card-name` 后、`runnerLoadHTML` 前插入；个人/共享卡片在规格 `<small>` 后、`runnerLoadHTML` 前插入（直接在模板字符串内调用，不做事后 DOM `byName` 匹配）；`refreshRunners` 保存 `state.microsandboxAutoAssign` 与两个阈值；`#runnerPoolStatus` 在 `projectMode==='auto'` 分支追加 ` · ${lfT('N 台 Microsandbox 就绪', ...)}`（用服务端 `readyCount`），非 `auto` 不追加；不添加任何重新检测按钮；保留 `data-runner-check-update` 入口及焦点恢复逻辑（新增元素不含可聚焦输入框，避免影响 15s 自动刷新抑制条件） | `web/app/runners.js`、`web/product-v4.css` |
| 测试层 | Go 单测/HTTP 测试/repo 测试/engine 测试、web Go 资源测试、`webtest` jsdom 测试（`loadApp` helper） | `internal/domain/runner_microsandbox_test.go`、`internal/msbprobe/*_test.go`、`internal/runner/microsandbox_daemon_test.go`、`internal/httpapi/runner_microsandbox_test.go`、`internal/repo/runner_microsandbox_test.go`、`internal/engine/microsandbox_readiness_test.go`、`webtest/tests/runner-microsandbox.test.mjs`（新建）；按需微调现有调用 `RunnerHeartbeat` 返回值的相关测试 |

### 非功能需求设计

| 需求 ID | 质量目标 | 设计响应 | 验证方式 |
| --- | --- | --- | --- |
| NFR-001 | 性能与资源隔离：60s 周期、30s 心跳、15s 页面刷新；探测不阻塞心跳/租约/任务；列表与汇总无可感知延迟；不启动 VM、不构建测试镜像 | ① `Scheduler` 独立 goroutine 单飞执行，单次探测总超时默认 30s（<60s 周期），`Latest()` 只读不可变内存快照；② `daemon.heartbeat` 内只做 JSON 组装，30s ticker 与 20s HTTP 超时不改；③ 探测两支路并发，典型 <2s、超时封顶 30s；④ `FROM scratch` + `/dev/null` 不拉层、不 load 镜像、不写文件，无 `--fix`、无沙箱参数；⑤ API 聚合为纯内存 CPU 计算 + 既有 1 次全量 `Runners()` 查询 + 1 次 `engine_instances` 索引范围查询（仅平台卡算一次，不对每个用户机器重复查平台节点——`runnerDefault` 单次请求只算一次平台视图），零远程同步调用；⑥ JSON 内容未变时 `RunnerHeartbeat` 跳过 `microsandbox_report` 列更新，减少 binlog 写放大 | 注入 `sleep 60` 的假 `msb`/`docker`（或阻塞 `commandRunner` 超过一个心跳周期）在 `internal/runner` 测试中断言 30s（测试用缩短间隔如 50ms）心跳按时发出且间隔方差正常；`scheduler_test.go` 断言单飞不叠加 goroutine 且 `probedAt` 反映探测完成时间；对 `/api/runners`、`/api/runners/default` 在 N=200 台 runner 上做基准/耗时断言（纯内存 <50ms 级，不断言硬毫秒阈值以免 CI 抖动，改用 SQL 查询次数计数证明无 N+1/无远程调用） |
| NFR-002 | 安全、权限与隐私：服务端独立复核与权限过滤、原因脱敏、按 ID 绑定、`msb doctor` 用实际执行身份 | ① `EvaluateNodeMicrosandbox` 重算 `ready`、重算 Runner/msb 版本门槛、重算 OS/架构、检查在线与 token，完全忽略 `report.ready`；② 双端固定模板原因 + 服务端入库/输出二次 `SanitizeMicrosandboxReport`；③ `Runner.MicrosandboxReport` 与 `MicrosandboxProbeToken` 标 `json:"-"`，`Msb` 不含 token/节点 ID/路径，`PublicRunner` 不泄露；④ `/api/runners` 未登录公开分支 `msb=nil`；⑤ 平台卡只输出聚合单台代表节点的脱敏四项，不暴露其他池节点/worker 节点信息，`docker_remote_only` 不返回远端地址；⑥ 前端直接模板内嵌数据（以 `id` 绑定的闭包事件或直接对象渲染），禁止 `byName` DOM 回填；⑦ 探测进程不 `sudo`、不改 `MSB_HOME`/环境身份，`exec.CommandContext` 不经 shell | 脱敏单测：构造含 `/home/alice/...`、`MSB_HOME=/root/.microsandbox`、`/tmp/secret`、`token=afr_xxx`、`ghp_...`、`https://user:pass@host` 的输出/原因，断言 `json.Marshal(apiResp)` 不含这些子串且保留 `/dev/kvm` 固定文案（AC-03）；权限 HTTP 测试：非项目成员请求 `?projectId=P` 看不到 P 的共享机器，非所有者调 `runnerMaintenance` 403，未登录请求公开 `/api/runners` 无 `msb` 字段，`MicrosandboxNodesForProject` 对非成员拒绝；同名两台机器 ID 不同各自返回各自诊断 |
| NFR-003 | 可用性与可靠性：无独立异常态、立即撤销/恢复、离线保留、重启重探、重复幂等 | ① 三态检查项 + `not_ready` 整机状态覆盖首无结果/异常/超时/不可解析，`unknown` 与 `fail` 分开；② 无 300s 定时器，最新失败立即持久化即生效；③ `runners` 离线沿用 90s 阈值与 `MarkRunnerOffline` 保留报告字段不清空；④ 注册 / `instanceId` 变化 / 离线恢复（`status!=online` 或心跳间隔超 90s）轮换 `probeToken`，旧报告立即失去 `ready` 资格，`awaitingReprobe=true`；⑤ 报告 `probedAt` 单调不回退、重复 JSON 不重写；⑥ 已有 `running`/`leased` 任务、租约续期与 `ExpireRunnerTasks` 代码零改动，探测失败不触发任何取消 | AC-06 测试：先写四项 pass 报告 → 再报 token 匹配但 `probedAt` 更晚的超时/不可解析报告 → 同一请求事务后立即读 `Msb.Ready=false`、`microsandboxAutoAssign.readyCount` 减 1，再报 pass 立即恢复；`probedAt` 在 3 次相同缓存心跳前后相等；重启模拟（新 `instanceId` 或重新 register）后旧成功不计数直到新 token 报告到达；离线 `runner.Status=offline` 时 `readyCount` 不计且 `probedAt`/checks 仍返回 |
| NFR-004 | 可维护性、向后兼容、其他沙箱不受影响、双语与界面一致 | ① 探测集中在 `internal/msbprobe` 一个包；阈值与频率超时集中在服务端配置下发，env helper 单点定义；② 协议新增字段全部可选，旧 Runner 可注册可心跳、页面显示升级门槛；新 Runner 对旧服务端响应缺 `microsandboxProbe` 用本地默认配置继续跑；③ 不改其他沙箱 `RunnerVersion*` 常量值，`SandboxDriverDocker`/`bwrap`/`seatbelt` 路径（`run_sandbox.go`、`sandbox_switch.go`、`candidateSupportsSandbox`）零修改；④ 所有新增中文文案通过 `lfT(zh, en)`，无裸中文 HTML 字符串（通过现有 i18n 测试检查），样式用 `--hui-*` token，CSS 限定 `.runner-msb-*` 类名不覆盖全局 | 兼容性测试：旧格式 `RegisterRequest`/`RunnerHeartbeat` JSON 字面量（不含新字段）反序列化与接口调用成功；`RunnerVersionDefaultSelection` 等常量值断言不变；Docker/seatbelt/bwrap 沙箱既有测试全绿；`webtest` 运行 `i18n-runners.test.mjs` 与新增 jsdom 用例；`go build ./...` 及 `GOOS=darwin`/`GOOS=windows`/`GOARCH=arm64` 交叉编译 `agentflow-runner` 通过 |

## 需求追踪与实施约束

### 需求追踪与验证

| 需求 ID | 设计位置 | 验证方式 | 状态 |
| --- | --- | --- | --- |
| FR-004 / US-001（管理者查看并排障四项就绪） | 本地四项探测（UC-1、解析细则、Docker 细则）、报告持久化（UC-3/UC-4）、`Msb` 视图与卡片映射表、前端第三行模板 | `internal/domain`、`internal/msbprobe`、`internal/httpapi/runner_microsandbox_test.go` 单测与 HTTP 测试；`webtest/tests/runner-microsandbox.test.mjs` 断言四类状态行文本、配色 `data-*` 与悬停文案 | 已覆盖 |
| FR-004 / US-002（自动分配就绪数量与平台贡献） | UC-6 `microsandboxAutoAssign` 服务端汇总、平台聚合纯函数与 `contribution`、D7 授权口径 | `internal/engine/microsandbox_readiness_test.go` + `internal/httpapi` 测试覆盖平台 0/1/多台、满载计入、离线/未就绪/未授权不计、auto 关闭 `enabled=false`；jsdom 断言 `#runnerPoolStatus` 文案追加/不追加 | 已覆盖 |
| FR-004 / US-003（Runner 与平台节点本地自动探测上报） | `internal/msbprobe` Scheduler、D1/D9、UC-1～UC-5、`cmd/agentflow` 与 daemon 生命周期接入 | `scheduler_test.go` 验证启动立即探测、60s 周期（测试注入小 interval）、单飞与超时；daemon 集成测试验证 30s 心跳与上报字段；`engine` worker 心跳落库测试 | 已覆盖 |
| FR-004 / US-004（FR-005/FR-006 一致逐节点结果） | 服务端独立复核不变量（`EvaluateNodeMicrosandbox`）、`MicrosandboxNodesForProject` 契约与 `MicrosandboxNodeResult` | 测试对比同一 DB 状态下 `GET /api/runners` 的 `msb` 与 `MicrosandboxNodesForProject` 返回的 `Online/Ready/Checks` 完全一致；伪造客户端 `ready:true` 或前端传参不改变服务端结果 | 已覆盖 |
| Q1（Linux x86_64/arm64，amd64 别名，KVM 存在性+权限） | OS/架构规则 `SupportedMicrosandboxHost`、KVM 判定组合（`kvm_missing`/`kvm_permission`） | 表驱动测试覆盖 `linux/amd64`、`linux/x86_64`、`linux/arm64`、`linux/aarch64`、`darwin/*`、`windows/*`、`linux/i386`、`linux/riscv64` 及 `kvm` 四种组合 | 已覆盖 |
| Q2（msb CLI/版本/运行时依赖/宿主机健康；不启 VM 不修复） | D2、`msb doctor` 命令参数约束与解析分组（runtime 组含 `libkrunfw`） | fake `commandRunner` 记录调用 argv，断言从不含 `--fix`、`--sandbox`、`--all`、`--format`、从不启动 VM 子命令；解析故障样本单测 | 已覆盖 |
| Q3（本机 Docker、身份权限、构建导出；非仅 CLI/远程） | D3、本地 Docker 检测算法细则（endpoint `unix://` 校验 + info + buildx check） | fake runner 模拟 context 为 `ssh://`/`tcp://`、权限拒绝、连接拒绝、buildx 缺失、导出报错；本机实测命令复核记录见 Context | 已覆盖 |
| Q4（独立 Runner 最低版本，服务端阈值，不提其他门槛） | D8、`RunnerVersionMicrosandbox`、阈值下发、服务端重算 `versionAtLeast` | 测试断言 `RunnerVersionDefaultSelection` 等旧常量不变；阈值改配后无需改代码即可改变判定；阈值高于 Runner 时 Microsandbox 未就绪而 Docker/native 既有测试通过 | 已覆盖（具体发布号见 U2） |
| Q5（紧凑原型位置、四色、实际 msb 版本、Runner 达标不显门槛、脱敏悬停） | 展示映射表、`web/product-v4.css` `.runner-msb-*` token、模板内插入点 | jsdom 测试断言个人/共享第 2 行 `small` 的下一兄弟节点为 `.runner-msb-line`，平台在 `.runner-card-name` 后 `.runner-load` 前；检查 `data-tone` 与文本；CSS 静态检查使用 `--hui-success/warn/error/muted` | 已覆盖 |
| Q6（离线保留诊断与时间并标识离线、不计数、满载不影响） | 离线不变量与展示映射表、`Msb.Ready` 不受 `load` 影响 | HTTP + jsdom 测试：在线 ready → 标离线后 `ready=false`、`readyCount` 减 1，卡片仍见上次 `probedAt`/检查段与离线字样；满载（load 满 runLimit）仍 `ready=true` 且计入 | 已覆盖 |
| Q7（无结果/异常/超时/不可解析均不另立状态，不误报未安装） | 三态 `pass/fail/unknown`、`state` 四值（无检测中/检测异常）、`unknown` 映射规则 | `probe`/`parse` 测试断言超时/崩溃/乱码输出对应项 `unknown` 且无 `缺` 字样；状态行 DOM `data-msb-state` 枚举集合不含 `probing`/`error` 状态 | 已覆盖 |
| Q8（全自动无手动重检按钮，保留检查更新） | D9/UC 自动链路、前端无新按钮 | jsdom 查询 `#runnersView` 不存在 `data-msb-recheck`/重新检测文本按钮，存在 `data-runner-check-update`（所有者在线时） | 已覆盖 |
| Q9（每个平台实际节点与自托管 Linux Runner 同探测、单节点全过才就绪） | D1 同一 `msbprobe` 包、平台逐节点观测 `PlatformMicrosandboxNodes` | `engine` 测试分别构造 pool Runner / 本地 / worker 不同四项组合，断言逐节点独立求值、无单节点四项全过则平台未就绪 | 已覆盖 |
| Q10（实际身份一次 `msb doctor` 查 KVM+运行时，权限不足未就绪） | D2 单进程直接 `exec.CommandContext`（不 sudo、不改 UID），KVM access 解析优先 | `probe_test.go` 验证一次 `Probe` 只调用一次 `msb doctor`；模拟 `/dev/kvm` 存在但 doctor `✗ KVM access permission denied` → `kvm_permission` fail | 已覆盖 |
| Q11（集中频率超时、探测不阻塞心跳，既有在线/租约/其他沙箱/CLI 不变） | D1/D9、UC-2 后台调度、配置下发 `microsandboxProbe`、不改 sweeper/租约常量 | 慢探测阻塞测试下断言心跳间隔与租约续期正常；`httpapi` 既有 `runners_test.go`、`runner_ws*`、`sandbox_*` 回归通过 | 已覆盖 |
| Q12（记录实际探测时间、完整字段持久化、重复不改时间、15s 前端刷新无推送） | `probedAt` 生成与持久化不变量、UC-4 幂等比较、无新推送路由 | repo 测试：同一缓存发 3 次心跳后 DB `probedAt` 与第一次完全一致，旧 `probedAt` 报告被拒；前端 `runnerRefreshTimer` 仍 15000，不新增 EventSource/WebSocket | 已覆盖 |
| Q13（旧版未上报显门槛与权限提示、升级不直接置就绪、系统不支持优先） | 展示映射表（优先级 1 系统限制、3 旧版未上报）、`legacy` 与 `canManageUpgrade` | jsdom 对比三类卡片（旧版无上报、达标无结果、macOS）文本与颜色；所有者 vs 共享 viewer 悬停文案；模拟点检查更新后未收到新探测前仍 `not_ready` | 已覆盖 |
| Q14（msb 独立最低兼容版本归运行时不过，版本经验证记录依据） | D8 双阈值、`minMsbVersion` 服务端复核、`msb_version_low` 归 runtime、U1 | 测试分别配置不同 `minRunnerVersion` 与 `minMsbVersion` 验证互不干扰；实现文档记录 msb 版本兼容性验证矩阵（见实施约束 C6） | 判定逻辑已覆盖；具体版本数值待确认（U1） |
| Q15（启动/重注册立即探测、60s 后台、30s 心跳上报、沿用平台通信） | UC-2/UC-3/UC-5、worker 既有 `engine_instances` 心跳 | daemon 与 scheduler 测试断言启动/重注册触发 `Trigger()`；worker 测试断言 `StartInstanceHeartbeat` 首跳即更新 `microsandbox_report` 列 | 已覆盖 |
| Q16（取消 300s 宽限期、失败立即撤销、全过即恢复、不主动终止运行） | NFR-003、服务端无宽限定时器、`MicrosandboxNodesForProject` 实时读库 | AC-06 场景测试：pass → 超时/失败/乱码立即 `ready=false` 且计数归零 → 再 pass 立即恢复；断言运行中 `RunnerTask` 状态与租约未因就绪变化被取消 | 已覆盖 |
| Q17（重启/重新上线必须重探，旧成功不计） | D5 token 轮换 + `instanceId` 变化 + `offlineRecovery`、worker 首跳 nil 清空 | repo 测试：写入成功报告后模拟重启（register 或新 `instanceId`）与模拟离线再上线（`last_seen_at` 回拨 120s 或 status=offline）→ 心跳到达即 `ready=false` 且 `awaitingReprobe=true`，新 token 四项 pass 后才恢复 | 已覆盖 |
| Q18（平台一卡、贡献 0/1/1、同节点诊断不拼接、全离线离线、自动分配汇总与最小暴露） | D6/D7、`AggregatePlatformMicrosandbox`、代表节点挑选算法、UC-6 汇总 | `engine` 纯函数与 HTTP 测试：0/1/多台合格在线贡献 0/1/1；两台各缺不同项时 `checks` 来自同一台代表节点且不全 pass；范围外（label 不同或 `pool.Projects` 不含该项目）节点忽略；API JSON 不含池节点 ID/名称/路径 | 已覆盖 |
| AC-01 ～ AC-11 | 上方 Q1–Q18 与各专项映射表 | 见下表逐项测试落点 | 已覆盖（实机受阻项如实记录，见实施约束 C6） |
| NFR-001 ～ NFR-004 | `### 非功能需求设计` 表 | 见该表“验证方式”列及 CI 覆盖率门禁 | 已覆盖 |

AC-01～AC-11 测试落点速查（便于 `plan.md` 与测试任务直接对应）：

| 验收场景 | 必写测试与断言要点 | 主要测试文件 |
| --- | --- | --- |
| AC-01 | 达标 Linux（含 `amd64` 与 `arm64`/`aarch64` 用例）、缺依赖、旧版 Runner、macOS/Windows、`riscv64`/`i386` 的卡片四项、`Msb.state`、短段颜色与计数核对 | `internal/domain/runner_microsandbox_test.go`、`webtest/tests/runner-microsandbox.test.mjs` |
| AC-02 | 假 `docker` 由失败脚本替换为成功脚本（或 fake runner 状态切换）+ Runner 升级模拟后，等待一次探测周期与心跳 → API 与前端 `state` 自动恢复；升级后仍缺依赖保持 `not_ready` 且不缺显示版本门槛 | `internal/httpapi/runner_microsandbox_test.go`、`webtest/tests/runner-microsandbox.test.mjs` |
| AC-03 | KVM 不存在、KVM 存在但 doctor access 无权限、msb 缺失、`msb` 版本低于 `minMsbVersion`（且单独断言阈值非本机 0.8.6/原型值）、`libkrunfw` 异常五种注入分别定位到对应 code | `internal/msbprobe/parse_test.go`、`probe_test.go` |
| AC-04 | daemon 未启动、socket 权限拒绝、context 为远程 `ssh://`/`tcp://`、buildx 构建失败、OCI 导出失败五种注入全部 `ready=false` 且原因码准确 | `internal/msbprobe/probe_test.go` |
| AC-05 | 启动立即探测次数=1、周期 tick（测试用小 interval 验证 tick 机制与配置下发 60s）、默认 30s 心跳请求（既有 `heartbeatInterval` 响应仍为 30s）不被慢探测阻塞、15s 前端 timer 常量不变、重复上报 `probedAt` 不变 | `internal/runner/microsandbox_daemon_test.go`、`internal/repo/runner_microsandbox_test.go`、jsdom fake timer 测试 |
| AC-06 | 先就绪 → 依次注入超时、失败退出、不可解析输出上报 → 每次收到后立即未就绪且计数减少（无时间推进等待）→ 恢复四项通过即重新计数 | `internal/httpapi/runner_microsandbox_test.go` |
| AC-07 | 离线保留 `checks`/`probedAt` 且 `state="offline"`/`ready=false` 不计数；重启或离线恢复后在新 token 探测通过前不计入自动汇总与 `MicrosandboxNodesForProject` 可用候选 | `internal/repo/runner_microsandbox_test.go`、`internal/httpapi/runner_microsandbox_test.go` |
| AC-08 | 旧版无上报 / 达标无有效结果 / 非 Linux 三类文案与中性未确认项对比；owner 可见检查更新、共享非 owner 无按钮且提示联系所有者；无手动重检按钮 | `webtest/tests/runner-microsandbox.test.mjs` |
| AC-09 | 平台合格在线节点 0/1/多台贡献 0/1/1；A 节点只过 KVM、B 节点只过 Docker 时不拼接；范围外（项目不匹配或不同 pool label）合格节点贡献 0；全离线 `state="offline"` | `internal/engine/microsandbox_readiness_test.go` |
| AC-10 | 本人项目内可用个人机器、共享机器、未共享给项目的个人机器（不计）、非成员/viewer、满载仍计入、auto 关闭不追加、同名两台不同 `id` 各自展示各自诊断 | `internal/httpapi/runner_microsandbox_test.go`、jsdom 同名测试 |
| AC-11 | DOM 位置（第三行/平台标题下负载上）、四色 CSS 变量、悬停脱敏无路径/凭据、无新增检测按钮；既有 Docker/bwrap/seatbelt、共享权限、心跳与检查更新测试回归 | `web/product-v4.css`、jsdom、`go test ./internal/httpapi ./internal/runner ./web` |

### 实施约束

以下约束直接影响 `plan.md` 的任务拆分与执行顺序，实施者须遵守：

1. **仓库结构红线（`AGENTS.md`）**：
   - 不在 `Store` 上新增方法；新方法只挂在 `RunnersRepo`（`internal/repo/runner_microsandbox.go`）与 `EngineInstancesRepo`（`internal/repo/engine_instances.go`）上。
   - `repo.Open` 不做数据回填/seed；代码内只允许通过 `runnerRow`/`engineInstanceRow` 模型字段触发 `autoMigrateIncremental` 增量补列。DDL SQL 放 `migrations/058_microsandbox_readiness.sql`（不修改已有 001–057 文件）。测试默认数据用 `repo.OpenTest()`，不在生产代码加测试 seed。
   - HTTP 新文件 `internal/httpapi/runner_microsandbox.go` 只定义 `runnersHandlers` 的方法或包级纯函数 helper，不新建无关 handler struct，不修改 `server.go` 路由表。
2. **推荐实施顺序（依赖先后）**：
   - 步骤 1：`internal/domain` 模型、常量、`versionAtLeast` 导出与纯函数判定/聚合/脱敏 + `internal/config/microsandbox.go` 配置加载（无外部依赖，先定类型契约）。
   - 步骤 2：`internal/msbprobe` 解析器与探测/调度器（依赖 domain 类型与 `VersionAtLeast`），表驱动单测先立住 AC-03/AC-04 分类语义。
   - 步骤 3：`repo` 模型列、`RunnerHeartbeat`/`RegisterRunner` 与 `EngineInstancesRepo` 持久化 + `migrations/058_microsandbox_readiness.sql`（依赖步骤 1 的 report 类型）。
   - 步骤 4：`runner` daemon/client 接入与 `engine` 平台聚合/`MicrosandboxNodesForProject` + `run_control.go`/`cmd/agentflow/main.go` 装配（可并行开发，测试均依赖 1–3）。
   - 步骤 5：`httpapi` 注册/心跳/列表/default 组装与下发（依赖 1、3、4）。
   - 步骤 6：前端 `web/app/runners.js` + `web/product-v4.css` + `webtest` 测试（依赖步骤 5 定好的 JSON 契约；前端开发可用测试 mock 并行启动，但最终联调测试跑真实 handler JSON 结构）。
3. **集中配置项（单点定义于 `internal/config/microsandbox.go`）**：

   | 环境变量 | 默认值 | 说明与校验 |
   | --- | --- | --- |
   | `AGENTFLOW_MICROSANDBOX_MIN_RUNNER_VERSION` | `domain.RunnerVersionMicrosandbox`（候选 `"0.14.0"`，见 U2） | 必须可解析为数字点分版本，非法值启动报错或回退默认并打 error 日志（建议启动 `config` 校验函数返回 error 供测试断言） |
   | `AGENTFLOW_MICROSANDBOX_MIN_MSB_VERSION` | U1 兼容性验证后确定的 `domain.MicrosandboxMinMsbVersion` 常量 | 同上必须合法版本；**禁止留空或填 `0.15.0` 原型示例值作为默认**；若尚未验证完成，常量值由兼容性验证结果填入后再合并 |
   | `AGENTFLOW_MICROSANDBOX_PROBE_INTERVAL` | `60s` | Go duration 字符串；有效区间 `[15s, 600s]`，越界回退 60s 并告警 |
   | `AGENTFLOW_MICROSANDBOX_PROBE_TIMEOUT` | `30s` | Go duration 字符串；有效区间 `[5s, 120s]` 且 `<= interval`（若超过 interval 则收敛为 interval），确保单次探测在下一周期前结束 |

   下发与生效：Runner 在注册响应与每次心跳响应里读取 `microsandboxProbe`；阈值/周期/超时变化时 `Scheduler.UpdateConfig` 重置 ticker 并对版本阈值变化立即触发一次本地复核/重探测（阈值改变导致旧报告版本判定可能变化——服务端 `Evaluate` 每次读取时按当前服务端阈值复核，因此即便 Runner 本地缓存未立刻重跑，API 展示与计数也已经按新阈值正确反映；Runner 下一次 60s 探测刷新四项自评）。

4. **协议与持久化的严格细节（易踩坑点）**：
   - `Runner.MicrosandboxReport`（指针）、`Runner.MicrosandboxProbeToken`、`Runner.MicrosandboxInstanceID`（如内部需要）必须带 `json:"-"`；只有计算后的 `Msb *MicrosandboxStatus` 带 `json:"msb,omitempty"`。平台卡 `platformRunner.msb` 代表节点的 `probeToken` 等内部字段也不能出现在 `MicrosandboxStatus` 结构体里。
   - `RunnersRepo.RunnerHeartbeat` 改签名后需全局搜索 `.RunnerHeartbeat(` 更新调用方（约 1 处生产 + 11 处测试调用）；`RegisterRunner` 的 `runnerWriteValues` 仅供注册/测试 `PutRunner` 路径时，注意 `PutRunner` 保持不覆盖微沙箱两列（在 `PutRunner` 中删除这两个 map key，仅 `RegisterRunner` 写入它们），防止测试或维护写入意外清掉线上报告。
   - `RunnerHeartbeat` 中判定 `offlineRecovery` 的阈值必须直接复用包内常量 `runnerOfflineThreshold`（90s），不要硬编码另一个魔法数字；事务内用 `r.locking(tx)` 锁行（GORM `clause.Locking{Strength: "UPDATE"}`，SQLite 下 `locking` helper 已兼容，参考 `runner_sharing.go:20` 的 `r.locking(tx)`）。
   - 前端 `renderRunnersView` 每 15s 重绘卡片 `innerHTML`：新增行内**不要**放 `<input>` 或需要跨刷新保持内部状态的组件（避免打断 15s 刷新或抢焦点）；悬停用原生 `title`（或现有非阻塞 `data-tip` 但不加 `tabindex=0` 以免触发 `:focus` 抑制逻辑）。所有插入值过 `escapeHTML`。
5. **验证命令与覆盖率门禁（仓库现状实测）**：
   - Go 全量测试：`make test`（即 `GOCACHE=/tmp/agentflow-gocache go test -p=16 ./... -count=1 -timeout=4m`）。本需求定向快测：`GOCACHE=/tmp/agentflow-gocache go test ./internal/domain/... ./internal/msbprobe/... ./internal/runner/... ./internal/repo/... ./internal/httpapi/... ./internal/engine/... ./internal/config/... ./web/... -count=1`。
   - Go 竞态与静态检查：`go vet ./internal/... ./cmd/...`；`go test -race ./internal/msbprobe/... ./internal/runner/... ./internal/engine/...`（验证调度器与缓存无 data race）。
   - 跨平台编译：`GOOS=linux GOARCH=arm64 go build -o /tmp/agentflow-runner-linux-arm64 ./cmd/agentflow-runner`、`GOOS=linux GOARCH=amd64 ...`、`GOOS=darwin GOARCH=arm64 ...`、`GOOS=windows GOARCH=amd64 ...`（验证 D1 跨平台无平台专有 syscall）。
   - MySQL 集成验证（JSON 列与行锁 SQL 在真实 MySQL 方言下的行为）：`make test-mysql`（会启动临时 127.0.0.1 MySQL 容器并自动清理；不要指向任何外部数据库）。重点跑新增 `runners.microsandbox_report` 在 `JSON` 类型列上的写入、读取、并发心跳与旧行 NULL 读取。
   - 覆盖率门禁：CI 脚本 `scripts/coverage-go.sh` 读取 `scripts/coverage-go.min`（当前 **84.8%**），Web 覆盖率 `webtest/coverage-threshold.json` 为 **85%**（lines）。新增包 `internal/msbprobe` 与新领域函数必须配齐表驱动单测，确保整体行覆盖率不跌破门禁。
   - Web 测试：`go test ./web/... -count=1`（`app_bundle_test.go`、`syntax_test.go` 等会校验 `web/app/*.js` 脚本语法与打包加载约定）；`cd webtest && npm ci --include=dev --no-audit --no-fund && npm test`；提交前跑 `npm run coverage` 确认 ≥85%。
6. **真实机器证据与兼容性文档要求（对应研发验证提示）**：
   - 实现阶段必须新建并随代码提交一份验证记录文档（仓库内建议路径 `docs/microsandbox-readiness-verification.md`；LOOP 交付报告若另有要求放对应交付目录，不进仓库根目录污染），包含三部分：
     1. **版本选择依据**：记录 `RunnerVersionMicrosandbox` 对应首个正式支持 Microsandbox 探测的发布版本号与发布时间线；记录 `minMsbVersion` 目标 msb 版本的兼容性验证过程（验证机型 OS/CPU、`msb doctor` 结果、与 FR-007 目标运行链路/构建链路的兼容性结论），明确写出“未采用原型 0.15.0 示例值作为契约”。
     2. **测试证据矩阵**：分别列出 Runner（`internal/runner`、`msbprobe`）、服务端（`repo`/`httpapi`/`engine`/`domain`）、前端（`webtest`）每条 AC（AC-01～AC-11）对应的测试用例名与运行结果（通过/失败原样记录，不伪造）。
     3. **真实机器诊断证据**：在至少一台 Linux x86_64（如条件允许另含 arm64）真实机器上执行启动探测、修复 Docker/升级 Runner 自动恢复、离线标识、重启重探，并运行一次实现后的 `msbprobe`（或 Runner 实际探测日志脱敏版）留存四项原始观测与卡片截图/接口响应摘要；对确实受阻的项目（如本开发机无 arm64 硬件、无法随意剥离 `/dev/kvm` 权限）明确记录“受阻”及采用的替代验证（假 CLI 注入、单测、交叉编译），不得把模拟测试写成实机通过。实现完成后可复跑本设计 Context 中的四条只读命令（`msb doctor` 与 `docker buildx build --call=check ...`）对比一致性，并在测试后验证 `docker image ls` 未产生新的测试镜像。
7. **禁止顺带的越界改动**：不重构 `cloud_pool.go` 的 `poolRunnerCapable` 以放宽现有 LOOP 云端池版本门槛（Microsandbox 的平台范围判定在新增聚合代码内组合 `pool.serves` + label + 自有 Microsandbox 版本/就绪判定即可，避免改变非 Microsandbox 任务既有云端池行为——若 pool label 节点因 Runner 版本未达其他 LOOP 功能门槛而被 `poolRunnerCapable` 排除，则本节点只把通过现有 `poolRunnerCapable` 的池 Runner 纳入平台候选，保证卡片与现有自动分配平台候选口径一致，此口径与 D6/UC-6 已对齐）。
