# FR-004 Microsandbox 就绪探测与状态展示 — 独立代码评审报告

- 评审模式：`delegation`（OCR CLI 选择文件与规则，宿主 Agent 逐文件分析）
- 工作项：`loop-forge-fr-004-microsandbox-readiness`（PRD v0.2 · FR-004 · P0）
- 仓库：`LoopForge`（github:manzusaka/LoopForge），本地目录 `./LoopForge`
- 评审范围：range 模式 `--from dev`（merge-base `a2e927e`）→ `HEAD` = `402e6b4`（含首次实现提交 `2aae2df` 与审查修复提交 `402e6b4`），分支 `feature/requirement-3-20261229-0612`
- 业务背景来源：节点任务书（Q1–Q18 最终澄清、AC-01～AC-11）、`.agentflow/inputs/agent-mxirrfvb-na1o/designmd.md`（D3/D8/NFR-003、UC-1/UC-7）、`implement/implementationmd.md`、`agent-my6tqqnw-gwps/test-reportmd.md`，以及人工补充上下文「design.md 中 minRunnerVersion 使用 0.14.0」（已采信：`config.DefaultMicrosandboxMinRunnerVersion = "0.14.0"`，`daemon.go` 的 `runnerVersion` 指向该常量，既有 `RunnerVersionDefaultSelection`/`RunnerVersionPrivilegedSandbox`/`RunnerVersionDockerExit` 等常量未改动）
- OCR 工具：`@alibaba-group/open-code-review` v1.15.5。宿主 PATH 中无 `ocr`，按技能故障规则安装：全局 npm 前缀与 `$HOME` 只读，改装到工作区 `.agentflow/runtime/ocr/`（`--prefix` 本地安装），`ocr delegate preview --format json --from dev` 与 `ocr delegate rule --format json --from dev <22 个文件>` 均成功（`schema_version "1"`，`mode: range`）
- 评审日期：2026-12-29

## 1. 覆盖率

| 指标 | 值 |
| --- | --- |
| `total_files`（preview） | 38 |
| `reviewable_files` | 22 |
| `reviewed_files` | 22 |
| `skipped_files` | 0 |
| `coverage_rate`（可评审文件） | 100% |
| OCR 排除文件 | 16（`docs/microsandbox-readiness-verification.md`：`unsupported_ext`；15 个 `*_test.go`：`default_path`）。排除文件不计入已评审，但测试文件被作为证据读取（见 §4） |

### 1.1 逐文件清单（path, status → 结论）

| # | 文件 | 状态 | 结论 |
| --- | --- | --- | --- |
| 1 | `cmd/agentflow/main.go` | modified | reviewed |
| 2 | `internal/config/microsandbox.go` | added | reviewed |
| 3 | `internal/domain/runner.go` | modified | reviewed |
| 4 | `internal/domain/runner_microsandbox.go` | added | reviewed |
| 5 | `internal/engine/engine.go` | modified | reviewed |
| 6 | `internal/engine/microsandbox_readiness.go` | added | reviewed |
| 7 | `internal/engine/run_control.go` | modified | reviewed |
| 8 | `internal/httpapi/runner_microsandbox.go` | added | reviewed |
| 9 | `internal/httpapi/runners.go` | modified | reviewed |
| 10 | `internal/msbprobe/parse.go` | added | reviewed |
| 11 | `internal/msbprobe/probe.go` | added | reviewed |
| 12 | `internal/msbprobe/scheduler.go` | added | reviewed |
| 13 | `internal/repo/engine_instances.go` | modified | reviewed |
| 14 | `internal/repo/models.go` | modified | reviewed |
| 15 | `internal/repo/runner_microsandbox.go` | added | reviewed |
| 16 | `internal/repo/runners.go` | modified | reviewed |
| 17 | `internal/runner/client.go` | modified | reviewed |
| 18 | `internal/runner/daemon.go` | modified | reviewed |
| 19 | `migrations/058_microsandbox_readiness.sql` | added | reviewed |
| 20 | `web/app/runners.js` | modified | reviewed |
| 21 | `web/product-v4.css` | modified | reviewed |
| 22 | `webtest/tests/runner-microsandbox.test.mjs` | added | reviewed |

补充：工作区存在 1 处未提交改动（`internal/repo/runner_microsandbox_test.go`，测试节点对 `TestMySQLRunnerMicrosandboxJSONAndLocking` 的 3 行修复：把两次 `time.Now()` 合并为一次 `finalProbedAt`）。该文件属 OCR 排除范围、不在 `dev..HEAD` 内，但已人工阅读：修法正确、无副作用，SQLite 全包复测通过（§4）。建议上游/平台将其纳入分支（当前仅停留在工作区，未提交）。

## 2. 发现（按严重度）

### Critical
无。

### High
无。

### Medium

**M-1 服务端对已持久化的 `probedAt` 没有任何最大年龄约束，探测循环停摆时旧的成功结果会无限期参与就绪计数**
- 位置：`internal/repo/runner_microsandbox.go:49-67`（`applyMicrosandboxHeartbeat` 只校验 token 与 `probedAt` 单调不回退、相同 JSON 跳过写入）；`internal/domain/runner_microsandbox.go:417-447`（`EvaluateNodeMicrosandbox` 不读取当前时间）
- 类别：correctness / robustustness（设计层面的鲁棒性缺口，非需求违例）
- 触发条件：Runner 进程心跳正常但 `msbprobe.Scheduler` 循环停止产出新结果（例如未来改动引入死锁、`CommandRunner` 被替换为阻塞实现、或客户端被篡改持续重放同一份缓存报告）
- 前后行为：新功能，无「前」行为可对比。现状：同一份 `ready=true`、`probedAt=T0` 的报告可随每次心跳重发，服务端视为有效直到下一次 token 轮换（重注册/重启/离线恢复）。Q12 明确允许「重复发送缓存不得改变探测时间」，因此这是设计接受的行为；但从本节点向 FR-006 提供的 `MicrosandboxNodesForProject` 候选契约看，一个探测停摆的节点仍会被判为可用候选。
- 影响评估：现实触发概率低——心跳与探测循环同进程同生命周期，`runOnce` 有 `recover`，每条子命令都受 context 超时约束，`Run` 循环本身无可 panic 路径。因此评为 Medium 而非 High，不阻断。
- 证据：源码阅读（上述行号）；`internal/repo/runner_microsandbox_test.go` 中「重复心跳 probedAt 不变」用例证明了重复缓存会被接受，但没有「过期缓存应降级」的用例。
- 修复建议：在 `EvaluateNodeMicrosandbox` 中增加可选的「最大报告年龄」参数（例如 `k × interval`，k≥3），超过则 `state=not_ready`、`reasonCode=no_valid_result`、`awaitingReprobe=true`；平台节点（`platformMicrosandboxEntries`）同样适用。需与产品确认阈值后再实现，避免与 Q12 冲突。

### Low

**L-1 `InstanceID` 先脱敏后被原始值覆盖，脱敏形同虚设**
- 位置：`internal/httpapi/runners.go:990-995`（`clean := SanitizeMicrosandboxReport(...)` 之后 `clean.InstanceID = input.InstanceID`）；`internal/repo/runner_microsandbox.go:53-55`（同样模式）
- 类别：security / maintainability
- 触发条件：Runner（已通过 session 鉴权）在心跳体中提交任意长度/字符的 `instanceId`
- 影响：持久化到 `runners.microsandbox_report` JSON 列中的 `instanceId` 为未清洗的客户端原值；该字段不进入 `Msb` 视图且 `MicrosandboxReport` 为 `json:"-"`，当前无外泄路径，故仅 Low。但「先清洗再覆盖」的写法容易在后续维护中误以为字段已安全。
- 建议：两处统一改为先 `sanitizeTokenField(input.InstanceID, 64)` 再赋值，或直接删除覆盖（`SanitizeMicrosandboxReport` 已保留合法 `instanceId`）。

**L-2 自动分配就绪计数在 httpapi 与 engine 各有一份实现**
- 位置：`internal/httpapi/runner_microsandbox.go:42-64`（`microsandboxAutoAssignSummary` 自行遍历 `RunnersForUser`）vs `internal/engine/microsandbox_readiness.go:193-233`（`MicrosandboxNodesForProject`）
- 类别：maintainability
- 影响：两处口径目前一致（`CanUseInProject && online && ready`，不看负载），但 FR-005/006 接入 `MicrosandboxNodesForProject` 后若口径演进（例如强制池排除规则只在 engine 侧实现），页面汇总与调度候选可能分叉。
- 建议：`runnerDefault` 改为调用 `h.engine.MicrosandboxNodesForProject`（或在 domain 抽一个共享的计数纯函数），保留单一口径。

**L-3 平台卡片在「范围内没有任何平台节点」时文案显示为「均离线」**
- 位置：`internal/domain/runner_microsandbox.go:559-563`（`AggregatePlatformMicrosandbox` 在 `nodes` 为空时固定返回 `platform_offline` + 「平台执行节点均离线，贡献 0 台」）
- 触发条件：项目开启强制云端池（`pool.Required && serves`）但尚未配置任何池 Runner；此时 `liveWorkersForScope` 返回 nil、池列表为空。
- 影响：状态值（`offline`/贡献 0）正确，仅原因文案与事实不符（应为「无可用平台节点」）。Q18 仅规定「全部离线显示离线」，不构成违例。

**L-4 新注册 Runner 的首个心跳必然触发一次多余的 token 轮换**
- 位置：`internal/repo/runner_microsandbox.go:28`（`offlineRecovery := row.Status != online || row.LastSeenAt == nil || ...`）；`RegisterRunner` 新建行时 `status=offline`、`last_seen_at=NULL`
- 影响：注册响应下发的 token T1 不会被采用，首个心跳即轮换为 T2，使首次就绪推迟一个心跳周期（≤30s）。行为仍满足 Q17，属可观察的时序冗余。

**L-5 启动阶段会连续执行两轮探测**
- 位置：`internal/runner/daemon.go:312`（`go d.msbScheduler().Run(ctx)` 启动即探测）与 `daemon.go:479`（`ensureRegistered` 复用会话时再次 `Trigger()`）；`registerLocked` 在 token 变化时第三次触发
- 影响：进程启动时多跑一次 `msb doctor` 与 `buildx --call=check`（本机实测约 0.2–1s），无正确性问题。

**L-6 `SanitizeReasonText` 对紧随标点的单段 Unix 路径不生效；前端 `msbSafeTip` 缺少 `unix://` scheme**
- 位置：`internal/domain/runner_microsandbox.go:188-189`（`multiUnixPathPattern` 需 ≥2 段，`unixPathPattern` 要求 `/` 位于行首或空白/括号/等号/冒号之后）；`web/app/runners.js` `msbSafeTip`
- 触发条件：原因文本中出现形如 `,/root`、`，/tmp` 的片段，或 `unix:///var/run/docker.sock`
- 影响：当前所有 `Reason` 均为固定模板或白名单组件名（`probe.go`/`parse.go` 不回传 doctor 原始行），脱敏器仅是纵深防御，故 Low。多段路径、`../` 穿越与 `/dev/kvm` 占位符处理均已覆盖（测试含 `/dev/kvm/../../etc/passwd` 用例）。

**L-7 离线 Runner 的 `runnerVersion` 检查项取自客户端历史报告，未按服务端阈值重算**
- 位置：`internal/domain/runner_microsandbox.go:405-410`（离线分支 `st.Checks = clean.Checks` 后未像在线分支那样 `st.Checks.RunnerVersion = rvCheck`）
- 影响：仅影响离线机器悬停明细中 Runner 段的显示（例如服务端提高阈值后离线机器仍显示旧的「达标」），不计入计数。

**L-8 平台本地/worker 节点的 `RunnerVersion` 固定写为阈值常量**
- 位置：`internal/engine/microsandbox_readiness.go:53`、`:155`
- 影响：平台节点「Runner 版本」项恒为 pass，展示值为 `0.14.0` 而非服务端真实构建版本。对平台进程而言可接受（它本身就是当前代码），但文案上略有误导。

**L-9 `NewMicrosandboxToken` 的兜底分支可预测**
- 位置：`internal/domain/runner_microsandbox.go:581-593`
- 影响：仅当 `crypto/rand.Read` 失败（Linux 上几乎不可能）才使用 `sha256(time|pid|seq)`。信息性提示，无需修改。

## 3. 重大行为变化（独立于缺陷列表）

1. **`RunnersRepo.RunnerHeartbeat` 契约变更**：签名由 `error` 改为 `(probeToken string, err error)`，并在行锁事务（`SELECT … FOR UPDATE`，复用 `lockRunner`）内执行；原 `RowsAffected==0 → ErrRunnerNotFound` 由 `lockRunner` 等价承担。生产调用点 1 处（`httpapi.runnerHeartbeat`）与 9 处测试调用已同步。所有 Runner 每 30s 一次心跳现在额外持有一行锁，单行、无外部命令，对 Q11「不阻塞心跳」无实质影响。
2. **注册/续期一律轮换 probe token 并清空报告**（`httpapi/runnerRegister` + `repo.RegisterRunner`）：Runner 会话续期（`runnerSessionTTL = 30 天`）、重绑定时，Microsandbox 就绪状态会先降为未就绪，待下一轮探测（响应触发立即重探）+ 下一次心跳后恢复。符合 Q17，但用户会在续期时看到一次短暂的状态回落。
3. **Runner 版本号提升**：`internal/runner/daemon.go` `runnerVersion` 由 `0.13.8` 升至 `0.14.0`（`domain.RunnerVersionMicrosandbox`）。既有其他沙箱门槛常量未变。
4. **新增环境变量**：`AGENTFLOW_MICROSANDBOX_PROBE_INTERVAL`（15s–600s，默认 60s）、`_PROBE_TIMEOUT`（5s–120s，默认 30s，且被收敛到 ≤ interval）、`_MIN_RUNNER_VERSION`（默认 0.14.0）、`_MIN_MSB_VERSION`（默认 0.8.7）。非法值仅 `log.Printf` 警告并回退默认（design 允许「报错或回退」二选一）。
5. **数据库新增可空列**：`runners.microsandbox_report JSON NULL`、`runners.microsandbox_probe_token VARCHAR(64) NULL`、`engine_instances.microsandbox_report JSON NULL`。迁移 `058` 幂等（`information_schema` + `PREPARE`），不回填；gorm AutoMigrate 亦会增量补列。回滚 SQL 以注释形式提供。
6. **HTTP 契约扩展**：`POST /runners/register`、`POST /runners/heartbeat` 响应新增 `microsandboxProbe{intervalSeconds,timeoutSeconds,minRunnerVersion,minMsbVersion,probeToken}`（`heartbeatInterval: 30s` 未动）；`GET /api/runners` 每项新增 `msb`；`GET /api/runners/default` 新增 `platformRunner.msb`、`microsandboxAutoAssign{enabled,readyCount,personalSharedCount,platformContribution}`、`minMicrosandboxRunnerVersion`、`minMicrosandboxMsbVersion`。`Runner.MicrosandboxReport`/`MicrosandboxProbeToken` 均为 `json:"-"`，公开分支（未登录/平台管理员无 projectId）不下发 `msb`。
7. **平台进程本地探测**：`cmd/agentflow/main.go` 在 `executeRuns` 时调用 `e.StartMicrosandboxProbe(claimCtx)`；`heartbeatInstance` 每次心跳把内存最新报告写入 `engine_instances`，nil 报告写 NULL 以清除旧成功记录。
8. **前端**：个人/共享卡片在 `<small>` 规格行下、负载行上插入 `.runner-msb-line`；平台卡片在标题下、负载上插入；`#runnerPoolStatus` 仅在项目 `auto` 模式且服务端返回 `microsandboxAutoAssign` 时追加「N 台 Microsandbox 就绪」；卡片 `<article>` 新增 `data-runner-id` 用于按 ID 绑定（避免原型按名称匹配）。无新增按钮，`data-runner-check-update` 入口保留且仅所有者可见。15000ms 刷新定时器未改。

## 4. 实际执行的核验

| 核验项 | 命令 / 方式 | 结果 |
| --- | --- | --- |
| OCR preview / rule | `ocr delegate preview --format json --from dev`；`ocr delegate rule --format json --from dev <22 files>` | 成功；22 可评审 / 16 排除；规则组：Go(18)、SQL(1)、JS/MJS(2)、default CSS(1) |
| 编译 | `go build ./...`（隔离 `GOCACHE`） | exit 0 |
| 静态检查 | `go vet` 覆盖 cmd/config/domain/msbprobe/repo/engine/httpapi/runner | exit 0，无输出 |
| 格式 | `gofmt -l` 于全部变更 `.go` | 无输出 |
| 定向单测（独立于实现者声明重跑） | `go test ./internal/domain/... ./internal/config/... ./internal/msbprobe/... ./internal/repo/... -count=1` | 全部 `ok`（repo 20.9s） |
| 集成单测 | `go test ./internal/engine -run Microsandbox`；`./internal/httpapi -run 'Microsandbox\|CodebuddyDefaults'`；`./internal/runner -run 'Microsandbox\|Daemon'` | 全部 `ok` |
| 前端单测 | `node --test tests/runner-microsandbox.test.mjs tests/i18n-runners.test.mjs` | 14/14 通过 |
| Docker 构建导出命令真实性 | 本机（Docker 29.10.2，unix socket）执行 `printf 'FROM scratch\n' \| docker buildx build --call=check --progress=plain -o type=oci,dest=/dev/null -` | exit 0；日志出现 `#3 exporting to oci image format`、`sending tarball done`、`Check complete, no warnings found.` —— 证实 `--call=check` 与 `-o type=oci` 同时生效，确实驱动 OCI exporter（Q3 构建与导出能力检测成立，且无镜像落盘） |
| `msb doctor` 输出格式 | 阅读 `internal/msbprobe/parse_test.go` 真实样本（`✓ KVM access read/write`、`✓ Host setup is ready.`、`warn:`/`→` 信息行）与 `docs/microsandbox-readiness-verification.md` | 解析器分支与真实格式一致；KVM 通过需显式 `KVM access` 行或 `HostReady && RuntimeOK`，权限失败归 `kvm_permission` |
| 工作区未提交测试修复 | 阅读 diff + 上述 repo 包测试 | 修复正确，SQLite 路径通过；MySQL 路径本环境未复跑（无 MySQL 容器，沿用测试节点「修复后 2/2 通过」记录并在此如实标注为未经本节点复现） |

### 限制
- 未执行 `go test -race`（宿主无 gcc，与测试节点记录一致）。
- 未重跑全量 `go test ./...` 与 `webtest` 全量 745 用例（测试节点已记录；本节点只重跑与本变更直接相关的包与用例）。
- 未在真实 Runner 进程上跑「注册 → 探测 → 心跳 → 页面」端到端链路；`TestRealHostProbeEvidence` 需 `MSBPROBE_REAL_CHECK=1` 与隔离的 0.8.7 目录，本节点未重跑。
- 源码阅读只能证明可直接检查的事实；§2 中 M-1 的触发条件为推演，未做运行时复现。

## 5. 需求 / Spec 符合性结论

| 规则 | 结论 | 依据 |
| --- | --- | --- |
| Q1 仅 Linux x86_64/arm64，识别别名 | 符合 | `SupportedMicrosandboxHost`/`NormalizeMicrosandboxArch`；非支持系统 `Probe` 不启动子进程 |
| Q2 检查 msb CLI/版本/运行时/宿主健康；不启动 VM、不自动修复 | 符合 | `probe.go` 仅 `msb --version`、无参 `msb doctor`、`os.Stat`；无 `--fix`/`--sandbox` |
| Q3 本机 Docker、执行身份、构建与导出；仅 CLI/远程不通过；不构建测试镜像 | 符合 | unix endpoint 校验、`docker info`、`buildx version`、`buildx build --call=check -o type=oci,dest=/dev/null`；本机实测驱动 exporter |
| Q4 Runner 最低版本沿用能力版本管理、服务端提供阈值、不提高其他门槛 | 符合 | `RunnerVersionMicrosandbox=0.14.0`（人工确认）；既有常量未改；阈值经注册/心跳响应与 `/api/runners/default` 下发 |
| Q5 紧凑行位置/配色/文案/悬停/不重复最低版本 | 符合 | `runners.js` 插入点、`data-tone` 配色、`runnerLow` 控制 Runner 段、`title` 经 `msbSafeTip` |
| Q6 离线保留诊断与时间、排除计数、满载不改状态 | 符合 | 离线分支返回历史 `checks/probedAt`；`Ready=false`；计数不看负载 |
| Q7 首次/异常/超时/不可解析均为未就绪且不误报未安装 | 符合 | `unknown` 三态与 `*_timeout`/`*_unparseable` code；前端映射中性段 |
| Q8 全自动、无手动按钮、保留检查更新 | 符合 | 无新增按钮；`data-runner-check-update` 仅 `own(r)` |
| Q9/Q10 每个平台节点与 Runner 同一探测；同一身份 `msb doctor` 复用一次；Docker/Runner 独立 | 符合 | `internal/msbprobe` 被 daemon 与 engine 共用；每轮恰一次 `doctor` |
| Q11 集中频率/超时；不阻塞心跳；在线判定等不变 | 符合 | `config.LoadMicrosandboxConfig`；心跳只读 `Latest()` 快照；90s 离线阈值与租约逻辑未改 |
| Q12 记录实际探测时间并持久化；重复缓存不改时间；15s 刷新；无推送 | 符合 | `probedAt` 单调、相同 JSON 跳过；定时器 15000ms 未动 |
| Q13 旧版无上报展示紧凑行与门槛；无权限提示联系所有者；升级不置就绪；系统限制优先 | 符合 | `legacy` 分支文案、`unsupported` 分支优先、注册清空报告 |
| Q14 msb 独立最低版本归运行时 | 符合 | `MinMsbVersion=0.8.7` 独立校验，`msb_version_low` 归 runtime；依据记录于 `docs/microsandbox-readiness-verification.md` |
| Q15 启动/重注册立即探测、60s 周期、30s 心跳上报 | 符合 | Scheduler 启动即探测、token 变化 `cfgCh` 触发；心跳响应携带配置 |
| Q16 取消 300s 宽限；最新失败立即未就绪；不终止运行 | 符合 | 服务端无任何宽限定时器；`runs`/租约代码零改动（diff 未触及） |
| Q17 重启/重新上线必须重探 | 符合 | 注册轮换 token + 清空报告；心跳内 `instanceChanged`/`offlineRecovery` 轮换；旧 token 报告被拒并标记 `awaitingReprobe` |
| Q18 平台单卡、任意一台满足计 1、不跨节点拼接、自动分配汇总、脱敏 | 符合 | `AggregatePlatformMicrosandbox` 只选取单一代表节点；`Contribution` ∈ {0,1}；`SanitizeReasonText` + 前端二次清洗；敏感字段 `json:"-"` |

**结论**：未发现 Critical/High 阻断问题。1 项 Medium（M-1，设计层面鲁棒性缺口，现实触发概率低，需产品确认是否补充「报告最大年龄」规则）与 9 项 Low 建议均不阻断合入。本节点未修改任何代码、未提交、未推送。
