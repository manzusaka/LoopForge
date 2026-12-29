# Implementation Record

- change-name: `loop-forge-fr-004-microsandbox-readiness`
- branch: `feature/requirement-3-20261229-0612`（LoopForge 基线 `dev` / `a2e927e`）
- 测试边界复述：领域层以 `domain` 导出纯函数（支持/归一化、单机与服务端复核、平台聚合、脱敏）和 `config.LoadMicrosandboxConfig` 为边界；探测层以 `msbprobe.Probe`（可注入 CommandRunner/StatFunc/NowFunc）与 `Scheduler`（Latest/Trigger/Run/UpdateConfig）为边界；持久层以 `RunnersRepo`/`EngineInstancesRepo` 公开方法及 SQL（SQLite OpenTest + 独立 MySQL 8.0 容器）为边界；集成层以 HTTP `/runners/register`、`/runners/heartbeat`、`/api/runners`、`/api/runners/default` 和 `Engine.PlatformMicrosandboxNodes` / `Engine.MicrosandboxNodesForProject` 为边界；前端以 jsdom 渲染的卡片 DOM、悬停属性、`#runnerPoolStatus` 为边界。对抗输入（伪造 `ready=true`、错误/旧 `probeToken`、宿主机路径与凭据、同名机器、跨节点条件拼接、重启旧成功记录、超时不解析输出）必须被服务端与前端拦截。

## implement
- review fixed point: `a2e927eee7154d6832f985273f53313257bc76ba`
- commit: `402e6b40ed616eaee52a09d9c944b06a3574394d`（首次实现提交 `2aae2df9e954487652a72d44ab26abc7382f74a4`，审查修复提交 `402e6b40ed616eaee52a09d9c944b06a3574394d`）
- code-review: findings 已修复（Standards 无 AGENTS.md 硬违规，CodeBuddy AuthMode 与 token 兜底 2 项修复；Spec 无阻断，CodeBuddy/强制池 worker 范围/空 msb 版本 unknown 保持 3 项修复；明细见迭代过程 7）

### 迭代过程

1. **领域模型、服务端判定/聚合/脱敏与集中配置（plan 1，AC-01/06/08/09）**：
   - 测试先行观察 RED：`runner_microsandbox_test.go` 与 `config/microsandbox_test.go` 首次运行报 `undefined: SupportedMicrosandboxHost` 等编译失败。
   - 实现 `internal/domain/runner_microsandbox.go`（三态四项 `kvm/runtime/dockerBuild/runnerVersion`，四值 `state=ready/not_ready/unsupported/offline`；忽略客户端 `ready`，独立复核在线、OS/架构别名、双版本阈值、`probeToken`，无 300s 宽限；平台单代表节点选取禁止拼接；`SanitizeReasonText`/`SanitizeMicrosandboxReport` 保留 `/dev/kvm`、剔除路径/`MSB_HOME`/URL userinfo/token、限制 240 rune）及 `internal/config/microsandbox.go`（60s/30s 默认，区间与收敛校验，双阈值默认 `0.14.0`/`0.8.7`）。
   - 过程中解决仓库既有 `domain -> config` 依赖导致的反向 import cycle：`config` 不 import `domain`，默认值常量单点定义于 `config` 并由 `domain` 常量别名引用。补充修复 `awaitingReprobe` 且旧报告全 pass 时 `reasonCode` 不为 `"ok"`（改为 `no_valid_result`）。
   - GREEN：`GOCACHE=/tmp/agentflow-gocache go test ./internal/domain/... ./internal/config/... -count=1` 通过。

2. **本地探测叶子包 `internal/msbprobe`（plan 2，AC-03/04/05）**：
   - 测试先行观察 RED：`go test ./internal/msbprobe/...` 报 `undefined: CommandSpec`/`Probe`/`ParseDoctorOutput` 等。
   - 实现 `parse.go`（stdout+stderr 合并、去 ANSI、跳过 `•`/`warn:`/`→` 信息行、KVM 与运行时组分离、保留显式失败与超时/乱码 unknown 区分）、`probe.go`（并发两支路、`os.Stat("/dev/kvm")` + `msb --version` + 每轮恰好一次无参 `msb doctor` + 本地 unix endpoint 校验/`docker info`/`buildx version`/`--call=check -o type=oci,dest=/dev/null` stdin `FROM scratch`；非支持系统不启动子进程；无 shell/无 sudo/无 `--fix`）、`scheduler.go`（启动立即探测、周期 ticker、容量 1 非阻塞 Trigger 合并、O(1) 原子快照 Latest、UpdateConfig 重置 ticker 并重探、panic recover 生成 `probe_internal_error`）。
   - GREEN（非 race）：`go test ./internal/msbprobe/... -count=1 -v` 全部通过；`probe_extra_test.go` 补充分支后语句覆盖率 **85.2%**。
   - `-race` 受阻如实记录：宿主无 C 编译器与 libc 头文件（`CGO_ENABLED=0`，`CGO_ENABLED=1` 报 `C compiler "gcc" not found`，无 `/usr/include/stdio.h`）。

3. **数据库列、条件持久化、token 轮换与迁移（plan 3，Q12/Q17，AC-05/07）**：
   - `runnerRow` 增加 `microsandbox_report`(json) / `microsandbox_probe_token`，`engineInstanceRow` 增加 `microsandbox_report`；`runnerFromRow` 反序列化（解析失败安全降级 nil）。新增幂等迁移 `migrations/058_microsandbox_readiness.sql`（`information_schema` + `PREPARE`，含手工回滚注释，不回填）。
   - `RegisterRunner` 同事务写新 token 并置报告 NULL；`PutRunner`/`runnerWriteValues` 不触碰两列；`RunnerHeartbeat` 改为返回 `(probeToken string, err error)`，在行锁事务内判定 `instanceChanged` 与 `offlineRecovery`（90s），仅持久化当前 token 且 `probedAt` 非零且不回退的报告，相同 JSON 跳过列更新；轮换 token 时保留历史 `probedAt`/checks 并同步记住当前 `instanceID` 防止下一跳重复轮换（测试中验证 `stayTok == newTok`）。
   - 同步更新 1 处生产与 9 处测试 `RunnerHeartbeat` 调用点；`EngineInstance` 支持报告字段，nil 首跳写 NULL 清旧成功，新增 `LiveEngineInstancesWithMicrosandbox(now)`。
   - GREEN：`go test ./internal/repo/... -count=1` 全绿（17.9s）。
   - MySQL 验证：宿主无 `make` 二进制，改用 Docker 直接启动一次性 `mysql:8.0` 容器执行 Makefile 等价命令。新增 `TestMySQLRunnerMicrosandboxJSONAndLocking`（真实 JSON 列、16 路混合当前/旧 token 并发心跳、`FOR UPDATE` 轮换）及 `TestMySQLRunnerSharing` 通过。全量 `go test -p=1 ./internal/repo/`（所有 DSN 测试共享同一库）有 7 个 admission/evolution/analytics 并发共享表失败；在基线 `a2e927e` 干净 worktree + 全新 MySQL 容器复现**完全相同的 7 个失败**，确认非本次回归。

4. **Runner daemon、平台 Engine 与 HTTP 接入（plan 4/5，AC-01/02/06/07/08/09/10）**：
   - `client.go`/`daemon.go`：`RegisterRequest`/`RunnerHeartbeat` 携带 `instanceId` 与当前 token 匹配的 `microsandbox`；进程启动随机 UUID `instanceID`；`Run` 启动 Scheduler 后台循环；注册成功后立即触发/更新 token 并触发重探；`heartbeat` 只读内存快照不阻塞探测；处理响应 `microsandboxProbe`（旧服务端缺失时回退本地默认 60s/30s 与内置阈值），token 变化立即触发重探；`runnerVersion` 更新为 `RunnerVersionMicrosandbox`。针对直接 `&Daemon{}` 字面量构造的旧测试补了惰性初始化 `msbScheduler()` 防 nil panic。
   - `engine`：新增 `microsandbox_readiness.go`，实现 `StartMicrosandboxProbe`、`PlatformMicrosandboxNodes`（池 label+serves、本地 `e.executes()` 且非 Required pool、活 worker 租约过滤、自身去重、范围外排除）与 `MicrosandboxNodesForProject`（可写成员/未归档校验返回 `ErrRunnerProjectDenied`，个人/共享 `CanUseInProject` 去重 + 平台逐节点，`Online && Msb.Ready` 候选口径、不看负载）。`heartbeatInstance` 携带内存缓存，`cmd/agentflow/main.go` 在 `if executeRuns` 启动探测。
   - `httpapi`：注册/心跳响应下发 `microsandboxProbe`（`heartbeatInterval` 原值未动），心跳入库前二次脱敏；`/api/runners` 鉴权分支计算 `runner.msb`（公开早退分支保持 `msb` 缺省）；`/api/runners/default` 计算一次 `platformRunner.msb`、`microsandboxAutoAssign`、`minMicrosandbox*Version`。原始报告与 token 字段均 `json:"-"`。
   - GREEN：`internal/runner` 新增 daemon 慢探测与 token 测试通过（曾因未初始化 `msbSched` 导致旧测试 panic，修复后重跑全包）；`internal/engine` 新增 3 个测试通过；`internal/httpapi` 新增生命周期/脱敏/平台贡献测试及既有 runner 回归测试通过。

5. **前端紧凑行与汇总（plan 6，AC-01/08/10/11）**：
   - `web/app/runners.js` 新增纯函数 `microsandboxReadinessLineHTML(msb, opts)` 与 `msbSafeTip`（前端二次防御清洗路径/token）和 `lfT` 双语文案、`escapeHTML` 转义；个人/共享插到规格 `<small>` 正下方、`runnerLoadHTML` 前；平台插到 `.runner-card-name` 后、`runnerLoadHTML` 前；卡片加 `data-runner-id` 稳定绑定 ID；`#runnerPoolStatus` 在 `auto` 分支追加服务端 `readyCount`；无重新检测按钮、保留 `data-runner-check-update`、15000ms 定时器不变。CSS 追加 `.runner-msb-*` 局部样式使用 `--hui-success/warn/error/muted`。
   - GREEN：`node --test tests/runner-microsandbox.test.mjs tests/i18n-runners.test.mjs` 13/13 通过（首轮 2 个失败为测试夹具缺 `load` 与卡片查找选择器不当，修正夹具与加 `data-runner-id` 后全绿；既有英文 i18n 无残留中文断言通过）。`go test ./web/... -count=1` 通过。

6. **版本阈值验证与真机证据（U1/U2，plan 7）**：
   - 选 `minMsbVersion=0.8.7`：上游最新正式非预发布版（2026-12-19 发布），官方 tarball `sha256sum -c` 通过，独立目录与隔离 MSB_HOME 实测 `msb --version` 与 `msb doctor` exit 0；捆绑 `libkrunfw.so.5.6.1` SHA256 与本机已验证库完全一致。
   - `MSBPROBE_REAL_CHECK=1 go test ./internal/msbprobe/ -run TestRealHostProbeEvidence -count=1 -v` 真机通过：本机 `msb 0.8.6` 对门槛 `0.8.7` 判 `msb_version_low`（KVM/Docker pass，943ms）；PATH 切换至验证过的 `0.8.7` 下一轮即恢复四项全过 `ready=true`（595ms）；`DOCKER_HOST=tcp://...` 判 `docker_remote_only`（18ms）；前后 `docker image ls -q` 无新增镜像。详细记录于仓库 `docs/microsandbox-readiness-verification.md`。


7. **双轴并行审查与对抗修复（review 仅一轮，fixed point `a2e927e` → 首提交 `2aae2df`）**：
   - **Standards 报告**：仓库 AGENTS.md 硬标准无违规（无 Store 新方法、无跨领域 receiver、无 seed/回填、行锁内无外部命令、原始报告/token `json:"-"`）。发现非标准缺陷 2 项：① `RunnerHeartbeat` 重写时把 CodeBuddy 无历史 `authMode` 回退值由 `RuntimeAuthPersonal` 误写成 `RuntimeAuthLocal`（回归 Q11/Agent CLI 规则）；② repo `probeToken` 的 `rand.Read` 失败兜底 `hex(时间戳)[:64]` 可预测且存在长度不足切片 panic 风险。建议清理重复 token 函数、冗余 helper、未用参数与死代码。
   - **Spec 对抗报告**：无阻断红线（伪造 `ready:true`、跨 token/重启旧成功、跨节点拼接/贡献>1、平台敏感字段泄露、300s 宽限、doctor 次数与禁用参数均守住）。发现 3 项非阻断遗漏：① 同上述 CodeBuddy AuthMode 回归；② `pool.Required && serves`（强制云端池）项目的平台聚合仍无条件并入非池 worker，导致范围外 worker 贡献就绪（违反 Q18/AC-09 范围口径）；③ `msbVersion` 为空且原 runtime 检查为 `unknown`（如 `msb_doctor_timeout`）时被服务端覆写成 `fail/msb_version_unparseable`，前端无该 code 映射而显示红色“msb 运行时异常”（违反 Q7 未确认不误报）。
   - **TDD RED → GREEN 修复**：
     - 新增回归测试先观察 RED：`TestRunnerHeartbeatCodebuddyDefaultsToPersonalWithoutStoredAuthMode`（实测 `AuthMode:local` 失败）、`TestPlatformMicrosandboxPoolRequiredExcludesNonPoolWorkers`（强制池项目被非池 worker 顶成 `ready contribution=1` 失败）、`TestEvaluateUnknownRuntimeWithEmptyMsbVersionStaysUnknown` + `TestNewMicrosandboxTokenUniqueAndWellFormed`（编译 RED）、webtest `msb version unparseable maps to neutral unknown segment`（渲染 fail 红色失败）。
     - 修复：CodeBuddy 回退还原 `RuntimeAuthPersonal` 并删冗余分支；新增 `domain.NewMicrosandboxToken()`（crypto/rand 32B hex + SHA-256 兜底恒定 64 字符）供 repo/httpapi/engine 三处共用；强制云端池项目跳过非池 worker 观测；空 `msbVersion` 时保留已知 `fail`、其余保持 `unknown`（保留原超时码或 `msb_version_unparseable`），前端显式把 `msb_version_unparseable` 映射为 `unknown` 段；顺带移除 `loadMicrosandboxSettings` 中间人、未用参数与测试死代码，心跳读调度器指针统一走 `msbScheduler()` 锁保护。
     - GREEN：domain/repo/engine/httpapi/runner 新增与相关测试、webtest `runner-microsandbox`+`i18n-runners`（14/14）、`go vet` 全部通过。
   - 另外在自审对抗阶段提前发现并修复：心跳 `instanceId` 变更时拒绝旧 token 报告可能导致后续每跳重复轮换 token（通过更新历史报告副本上的当前 `instanceID` 而保留原 `probedAt`/report token 解决）；直接 `&Daemon{}` 构造旧测试 nil 调度器 panic（惰性初始化）；误向 `platformRunnerSettingsRow` 加列（diff 自查移除）；`/dev/kvm/../../etc/passwd` 占位符后路径穿越绕过脱敏（前后端二次清洗加固并加测试）；全过报告 reason 被 sanitizer 填成“结果未确认”（改为“四项检查全部通过”）。

### 代码变更

| 模块 | 类型 | 文件 | 变更摘要 |
| --- | --- | --- | --- |
| domain | 新增/修改 | `internal/domain/runner_microsandbox.go`、`internal/domain/runner.go` | 报告/三态检查/Msb 视图/阈值/Probe 配置类型、阈值常量与原因码、服务端复核/平台聚合/脱敏纯函数；`Runner`/`RunnerHeartbeat`/`PlatformRunnerStatus` 扩展字段 |
| config | 新增 | `internal/config/microsandbox.go` | `LoadMicrosandboxConfig` 集中读取与校验 `AGENTFLOW_MICROSANDBOX_*` |
| msbprobe | 新增 | `internal/msbprobe/{parse,probe,scheduler}.go` | doctor 解析、四项本地探测编排、单飞后台调度器 |
| repo / 迁移 | 修改/新增 | `internal/repo/{models,runners,engine_instances}.go`、`internal/repo/runner_microsandbox.go`、`migrations/058_microsandbox_readiness.sql` | JSON/token 列、行锁心跳条件写入与 token 轮换、worker 报告心跳 upsert 与活 worker 查询、幂等 DDL |
| runner | 修改 | `internal/runner/client.go`、`internal/runner/daemon.go` | 协议字段、进程 instanceID、Scheduler 生命周期与心跳快照上报、token/阈值同步触发重探、`runnerVersion=0.14.0` |
| engine / 启动 | 修改/新增 | `internal/engine/microsandbox_readiness.go`、`internal/engine/{engine,run_control}.go`、`cmd/agentflow/main.go` | 平台本地/worker 探测生命周期、平台聚合视图、FR-005/FR-006 逐节点查询接口 |
| httpapi | 修改/新增 | `internal/httpapi/{runners,runner_microsandbox}.go` | 注册/心跳下发探测配置与 token、runner.msb/platformRunner.msb/自动分配汇总与阈值、脱敏与最小暴露 |
| web | 修改 | `web/app/runners.js`、`web/product-v4.css` | 紧凑状态行、卡片模板插入、自动分配就绪数追加、`--hui-*` 配色 |
| 文档 | 新增 | `docs/microsandbox-readiness-verification.md` | 版本依据、真机探测证据、AC 矩阵与环境受限项 |

### 测试情况

测试文件与覆盖行为：

| 测试文件 | 覆盖行为 | 变更 |
| --- | --- | --- |
| `internal/domain/runner_microsandbox_test.go` | Q1 别名/不支持系统、伪造 ready、token 失配、离线/旧版/无结果、双版本复核、聚合 0/1/1 不拼接、脱敏与路径穿越、空 msb 版本保持 unknown、常量不变、安全 token | 新增 |
| `internal/config/microsandbox_test.go` | 默认 60s/30s 与阈值、越界回退、timeout 收敛、非法版本回退 | 新增 |
| `internal/msbprobe/parse_test.go` / `probe_test.go` / `probe_extra_test.go` | 真实 doctor 与 0.8.7 warn 行解析、AC-03/AC-04 各失败分类、超时/崩溃/乱码 unknown、一次 doctor 与禁用参数、无子进程非支持主机、Docker 边界分支、Trigger 合并与 panic recover | 新增 |
| `internal/msbprobe/real_host_test.go` | 可选真机证据（`MSBPROBE_REAL_CHECK=1`）：真 msb 0.8.6→0.8.7 自动恢复、DOCKER_HOST 远程拒绝、无新增镜像 | 新增 |
| `internal/repo/runner_microsandbox_test.go` | 重复心跳 probedAt 不变、旧 probedAt/错 token 拒绝、并发旧 token、PutRunner 保留、重启 instanceId/离线恢复/重注册 token 轮换且历史保留、无 token 连跳不抖、MySQL 真 JSON 列与行锁、worker 首跳 nil 清旧报告、CodeBuddy 默认 personal 回归 | 新增 |
| `internal/runner/microsandbox_daemon_test.go` | 注册触发探测与 token 匹配上报、probedAt 原值、响应 token 变化立即重探、慢探测阻塞下心跳循环正常发出、直构 Daemon nil 安全 | 新增 |
| `internal/engine/microsandbox_readiness_test.go` | 池 label/Projects 范围、互补条件不拼接、0/1/多贡献、worker 租约过期、本地内存与自身 worker 去重、下游权限（非成员/viewer/归档）与页面一致、满载/未共享口径、强制池排除非池 worker | 新增 |
| `internal/httpapi/runner_microsandbox_test.go` | 完整心跳→视图→auto 汇总生命周期、无 300s 宽限立即撤销/恢复、离线/恢复重探、旧版/无结果/非支持对比、非所有者 maintenance 403、公开分支无 msb、敏感字段不外发、平台卡单节点代表不泄露池节点名/ID | 新增 |
| `internal/engine/runner_auto_assign_test.go`、`internal/httpapi/repository_ssh_test.go`、`internal/repo/{runner_store_test,runners_cases_test}.go` | `RunnerHeartbeat` 新返回值签名适配 | 修改 |
| `webtest/tests/runner-microsandbox.test.mjs` | AC-01 位置/四色/四段、AC-08 三类文案与 owner/非 owner 升级提示及点击升级不置就绪、AC-10 同名/满载/auto 开关、AC-07 离线历史、AC-11 悬停脱敏与 15000 timer、unparseable 中性段 | 新增 |

验证命令与结果：

| 验证命令 | 结果 | 说明 |
| --- | --- | --- |
| `GOCACHE=/tmp/agentflow-gocache go test ./internal/domain/... ./internal/config/... ./internal/msbprobe/... ./internal/repo/... ./web/... -count=1` | 通过 | 全部包 `ok`（review 修复后实测） |
| `go test ./internal/httpapi -run 'Microsandbox\|Runner\|Sandbox' -count=1` | 通过 | 42.2s 全部通过（覆盖注册/心跳/沙箱/检查更新/脱敏） |
| `go test ./internal/runner -count=1` / `go test ./internal/engine -count=1` / 全量 `go test` | 失败（仅基线环境用例） | 无任一本次新增/改动相关用例失败：runner 仅 Chromium `TestRunnerStartsPanelBrowserInRunSandbox`；engine 仅 `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`；全量 coverprofile 运行另含 gitwork 2、httpapi 1（Chromium）、runtime 6（git lock/bwrap）——全部在基线 `a2e927e` 同环境复现同样失败 |
| `MSBPROBE_REAL_CHECK=1 go test ./internal/msbprobe/ -run TestRealHostProbeEvidence -count=1 -v` | 通过 | 真实 Linux x86_64 宿主 msb 0.8.6 低版本识别、切换验证版 0.8.7 后下一轮恢复全过、DOCKER_HOST 远程拒绝、无新增 Docker 镜像 |
| 一次性 `mysql:8.0` 容器 + `go test ./internal/repo/ -run 'TestMySQLRunnerMicrosandboxJSONAndLocking\|TestMySQLRunnerSharing'` | 通过 | 真实 MySQL JSON 列、并发 16 路混合 token 心跳、FOR UPDATE 行锁与轮换通过；共享单库全量包跑 7 个 admission 并发测试互相污染在基线同样失败 |
| `go vet`（touched packages） | 通过 | 无输出 |
| 交叉编译 `agentflow-runner`：`linux/amd64`、`linux/arm64`、`darwin/arm64` | 通过 | 三个目标二进制生成成功；`windows/amd64` 因基线 `gitwork`/`preview` 的 Unix syscall 无平台隔离失败（基线同错）；新增 `msbprobe` 本身五个目标（含 `windows/amd64`、`darwin/arm64`）交叉编译全部通过 |
| `go test -race ./internal/msbprobe/...` 等 | 未执行（受阻） | 宿主无 gcc 与 libc 头文件（`stdio.h` 不存在），启用 `CGO_ENABLED=1` 报 `C compiler "gcc" not found`，如实标为环境受阻 |
| `cd webtest && npm run coverage`（含 `npm test` 全量） | 通过 | 745 项测试：744 通过、0 失败、1 跳过；行覆盖率 **86.18% ≥ 85%** |
| `go test -p=4 ./... -coverpkg=agentflow/internal/... -coverprofile=...` 后 `bash scripts/coverage-go.sh --profile ... --min 84.8` | 通过（覆盖率门禁） | 全仓语句覆盖率 **85.11% ≥ 84.8%**（脚本 exit 0）；`msbprobe` 87.9%、`domain` 94.7%、`config` 92.2% |

### 功能影响范围

#### 直接变更的功能
- Microsandbox 本地四项探测与后台调度、Runner 注册/心跳扩展上报与服务端持久化、平台节点聚合与自动分配就绪汇总、`#/runners` 卡片紧凑状态行：单元、集成、真机与 jsdom 验证见上。

#### 可能受影响的关联功能
- 既有 Runner 注册/心跳、在线/离线判定、检查更新权限、Docker/轻量隔离、Agent CLI 刷新：未改原阈值与逻辑，运行既有回归套件验证（见测试情况）。
- FR-005 自动选型与 FR-006 调度准入：本节点仅提供 `MicrosandboxNodesForProject` / `MicrosandboxNodeResult` 查询契约，不修改现有选型/排队/准入流程。
