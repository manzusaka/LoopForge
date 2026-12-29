# FR-004 执行机器 Microsandbox 就绪探测与状态展示 — 独立测试验证报告（test-report.md）

- 平台工作项：`loop-forge-fr-004-microsandbox-readiness`
- 被测对象：LoopForge 仓库工作分支 `feature/requirement-3-20261229-0612`，HEAD `402e6b4`（基线 `dev` / `a2e927e`），接收时工作区干净
- 测试节点：全栈开发 LOOP-测试验证（独立于上游 implement 节点，所有结论均基于本节点在执行器上真实执行的命令与退出码）
- 测试日期：2026-12-29
- 证据目录：`docs/spec/test-evidence/`（本报告同级）

## 0. 最终结论（摘要）

**结论：通过（pass），附 1 项测试代码缺陷已最小修复并复测通过；另有若干环境受阻项与基线既有失败，均与本次改动无关，如实列于第 7、8 节。**

- 需求 AC-01～AC-11 的自动化用例（Go 单元/集成、HTTP 黑盒、jsdom 前端）在本节点独立环境全部复跑通过；真机（Linux x86_64 + msb 0.8.6/0.8.7 + Docker 29.10.2）探测证据复现通过。
- 本节点额外编写的 9 条独立 HTTP 黑盒用例（服务端复核伪造 `pass`、旧 `probedAt` 拒绝、外部 token 报告不入库、平台跨节点不拼接、`/dev/kvm` 字面量保留、未知项保持 `unknown`、原因码白名单、访问隔离、非对象载荷 400）全部通过。
- 发现并修复 1 项**测试代码缺陷**（非产品缺陷）：`internal/repo/runner_microsandbox_test.go` 中 `TestMySQLRunnerMicrosandboxJSONAndLocking` 末尾断言在构造报告与断言时分别调用 `time.Now()`，导致该 MySQL 用例在真实 MySQL 8.0 上必然失败（修复前 2/2 失败，修复后 2/2 通过；SQLite 全包仍绿）。该修复为未提交的工作区改动（见第 6 节）。
- 环境受阻（非缺陷）：无 gcc/libc 头文件 → `-race` 无法执行；无 Chromium → 2 个浏览器基线用例失败；宿主 Git 中文本地化 / git index.lock → 1 个 engine 基线用例失败；`windows/amd64` 的 `agentflow-runner` 交叉编译因基线 `gitwork`/`preview` Unix syscall 失败。以上均在基线 `a2e927e` 同环境复现相同失败。
- MySQL 共享单库全量 `./internal/repo/` 另有 7 个 admission/evolution/analytics/gitssh 并发用例失败，在基线 `a2e927e` + 全新 MySQL 容器复现**完全相同**的 7 个失败，确认为基线既有问题。

## 1. 上游产物清单与核对结果

| 产物 | 路径 | sha256 核对 | 读取结果 | 作为验证依据的用法 |
| --- | --- | --- | --- | --- |
| requirement.md（36162 B） | `.agentflow/inputs/agent-mxirq69c-37yk/requirementmd.md` | `aa195dba…93adb` 一致 | 已完整读取 | 需求范围、Q1–Q18 规则、AC-01～AC-11 验收场景 |
| design.md（117608 B） | `.agentflow/inputs/agent-mxirrfvb-na1o/designmd.md` | `52a813c1…cc11b` 一致 | 已读取接口契约（JSON 结构、原因码表、注册/心跳/列表/default 扩展）、`msb doctor` 解析细则、Docker 检测算法、Q/AC → 测试落点表、实施约束 | 接口契约与测试点核对的权威依据 |
| plan.md（24281 B） | `.agentflow/inputs/agent-my000ieb-87vp/planmd.md` | `98647572…8198` 一致 | 已完整读取 | 验证命令（`make test`、`go vet`、交叉编译、`make test-mysql`、覆盖率门禁 84.8%/85%）与 AC 测试点 |
| approval-mxirqkiw-6uy5/decision.md | `.agentflow/inputs/approval-mxirqkiw-6uy5/decision.md` | `98fef50e…49915` 一致 | 已读取（人工批准继续） | — |
| approval-mxirrn2e-trg3/decision.md + human-context.md | `.agentflow/inputs/approval-mxirrn2e-trg3/` | `a69731b3…` / `34af4e19…` 一致 | 已读取（人工批准继续；补充：`minRunnerVersion` 使用 `0.14.0`） | 阈值契约核对 |
| implement/implement.md（24461 B） | `.agentflow/inputs/implement/implement.md` | `9cdd153a…8271` 一致 | 已读取 | 上游实现摘要 |
| implement/implementation.md（20968 B） | `.agentflow/inputs/implement/implementationmd.md` | `fce6574b…79f4` 一致 | 已完整读取 | 上游自述测试命令与结果，作为本节点复跑清单 |
| implement / repository-patch | 工作区 `./LoopForge`（未存全量 diff） | 以 `git status`/`git log` 核对：HEAD `402e6b4`，接收时干净 | 通过 `git diff a2e927e..HEAD` 读取 38 个文件变更 | 被测代码 |
| 仓库内验证记录 | `LoopForge/docs/microsandbox-readiness-verification.md` | — | 已读取 | 版本依据（0.14.0 / 0.8.7）与上游 AC 矩阵，用于逐项复跑对照 |

**缺失/不存在的产物**：本次运行未提供独立的 `test_case.md`、`review.md`（评审结论内嵌于 implementation.md 第 7 节“双轴并行审查与对抗修复”）。测试用例以 design.md「AC-01～AC-11 测试落点速查」+ requirement.md 验收场景为依据，未把缺失产物当作已验证。

**产物间一致性核对**：

| 核对项 | 结果 |
| --- | --- |
| 人工补充 `minRunnerVersion = 0.14.0` ↔ design D8/U2 ↔ `internal/config/microsandbox.go` `DefaultMicrosandboxMinRunnerVersion = "0.14.0"` ↔ `internal/runner/daemon.go` `runnerVersion` 指向该常量 | 一致 |
| `minMsbVersion = 0.8.7`（非原型 `0.15.0`、非本机 `0.8.6`）↔ design U1 ↔ config 默认 ↔ 前端无硬编码 `0.15.0`（`grep` 为空） | 一致；本节点独立下载官方 v0.8.7 发行包并 `sha256sum -c` 通过（见 3.4） |
| JSON 契约字段名（`microsandboxProbe{intervalSeconds,timeoutSeconds,minRunnerVersion,minMsbVersion,probeToken}`、`runner.msb`、`platformRunner.msb`、`microsandboxAutoAssign{enabled,readyCount,personalSharedCount,platformContribution}`、`minMicrosandboxRunnerVersion`/`minMicrosandboxMsbVersion`） ↔ 本节点 HTTP 黑盒实测响应 | 一致 |
| 既有 `RunnerVersion*` 常量不被提高 ↔ `TestRunnerVersionConstantsUnchanged` | 通过 |
| 上游 implementation.md 声称 `TestMySQLRunnerMicrosandboxJSONAndLocking` 在 MySQL 8.0 通过 | **本节点不可复现**：该用例断言缺陷导致必然失败（见第 6 节），已修复后通过。上游自述与实测不符，但属测试代码问题，不影响产品行为 |

## 2. 独立测试环境

| 项 | 配置 |
| --- | --- |
| 执行器 | Linux x86_64（Fedora 内核 `7.3.9-300.fc45.x86_64`），8 vCPU，19 GB 内存，`/tmp` tmpfs 9.6 GB |
| Go | `go1.26.12 linux/amd64`（与 `go.mod` 一致）；**隔离构建缓存** `GOCACHE=/tmp/agentflow-verify/gocache`（全新空缓存，首轮 `go build ./...` 退出码 0，51.7 s） |
| Node / Web | Node `v24.24.0`、npm `11.21.3`；`webtest` 执行 `npm ci --include=dev --no-audit --no-fund`（退出码 0）后运行 `npm test` / `npm run coverage` |
| Docker | Docker `29.10.2`（本机 `unix:///var/run/docker.sock`），buildx `v0.39.1`；仅用于 MySQL 一次性容器与真实 Docker 探测，未修改执行器全局配置 |
| MySQL | 官方 `mysql:8.0` 一次性容器，独立容器名与端口（`agentflow-verify-mysql` 33316 / `-mysql2` 33317 / `-mysql3` 33318），DSN 仅绑定 `127.0.0.1`，测试后 `docker rm -f` 清理（已确认 0 残留） |
| msb | 宿主 `msb 0.8.6`（`/home/oldflame-jm/.local/bin/msb`）；官方 `v0.8.7` 发行包下载至隔离空目录 `/tmp/agentflow-verify/msb-dl`，解压至 `/tmp/agentflow-verify/msb-v087`，使用隔离 `MSB_HOME=/tmp/agentflow-verify/msb-home-08{6,7}`，未替换宿主二进制、未执行安装脚本 |
| `/dev/kvm` | 存在（`crw-rw-rw-`），`msb doctor` 报告 `KVM access read/write` |
| 基线对照 | `git worktree add --detach /tmp/agentflow-verify/baseline a2e927e`（补入 gitignore 的 `web/native-chat/` 构建产物以便编译） |
| 未修改项 | 未修改执行器全局配置、未连接任何生产/外部数据库、未推送、未创建 PR |
| 环境限制（如实） | 无 `gcc`/`cc`、无 `/usr/include/stdio.h`（`-race` 受阻）；无 `make`（直接执行 Makefile 等价命令）；无 Chromium（浏览器基线用例失败）；`LANG=zh_CN.UTF-8`（Git 中文输出导致 gitwork 基线用例失败）；无 arm64 实机、无法剥离 `/dev/kvm` 权限、无 macOS/Windows 实机 |

## 3. 测试范围与执行记录（命令、退出码、结果）

所有命令在 `./LoopForge` 工作目录执行，除特别说明外均设置 `GOCACHE=/tmp/agentflow-verify/gocache`。完整日志见 `docs/spec/test-evidence/`。

### 3.1 定向 Go 测试（按包独立执行，`-count=1 -p=2 -timeout=10m`）

| 包 | 退出码 | 耗时 | 结果 |
| --- | --- | --- | --- |
| `./internal/domain/...` | 0 | 3 s | ok |
| `./internal/config/...` | 0 | 0 s | ok |
| `./internal/msbprobe/...` | 0 | 1 s | ok |
| `./internal/repo/...`（SQLite） | 0 | 25 s | ok |
| `./internal/runner/...` | 1 | 104 s | 仅 `TestRunnerStartsPanelBrowserInRunSandbox` 失败（Chromium 不可用，基线同错） |
| `./internal/engine/...` | 1 | 100 s | 仅 `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` 失败（git index.lock，基线同错） |
| `./internal/httpapi/...`（干净工作区复跑） | 1 | 240 s | 仅 `TestMainBotBrowserStartsAndDrivesRunBrowser` 失败（Chromium 不可用，基线同错） |
| `./web/...` | 0 | 13 s | ok |

> 说明：`internal/httpapi` 首轮因本节点临时测试文件编译错误（见第 5 节）中断，已删除临时文件后在干净工作区复跑，上表为复跑结果。

### 3.2 真机探测证据（`MSBPROBE_REAL_CHECK=1`）

命令：`MSBPROBE_REAL_CHECK=1 MSBPROBE_V087_DIR=/tmp/agentflow-verify/msb-v087 go test ./internal/msbprobe/ -run TestRealHostProbeEvidence -count=1 -v` → **退出码 0，PASS（1.25 s）**

| 轮次 | 场景 | 实测结果 |
| --- | --- | --- |
| 1 | 宿主 PATH `msb 0.8.6` vs 阈值 0.8.7 | `ready=false`，`kvm=pass`，`runtime=fail/msb_version_low`（“msb 版本 0.8.6 低于最低兼容版本 0.8.7”），`dockerBuild=pass`，`runnerVersion=pass`，545 ms |
| 2 | PATH 前置官方 0.8.7（等价升级后下一轮自动探测） | `msbVersion=0.8.7`，四项 `pass`，`ready=true`，`serverState=ready`，492 ms |
| 3 | `DOCKER_HOST=tcp://127.0.0.1:2376` | `dockerBuild=fail/docker_remote_only`，`ready=false`，reason 不含远端地址，8 ms |

副作用核对：`docker image ls -q` 前后集合哈希一致（`IMAGES_UNCHANGED`）；全程无 `--fix`/`--sandbox`/`--all`/`--format`。

### 3.3 只读设计期命令复跑（人工核对）

| 命令 | 结果 |
| --- | --- |
| `msb 0.8.7 --version` / `msb 0.8.7 doctor`（隔离 MSB_HOME） | `msb 0.8.7`；doctor 退出码 0，`✓ msb`、`✓ libkrunfw`、`✓ CPU virt`、`✓ KVM device`、`✓ KVM access read/write`、`✓ KVM APICv`、`✓ Host setup is ready.`，另有 `warn:`/`→` 信息行（解析器须跳过） |
| `msb 0.8.6 doctor` | 退出码 0，KVM 全 `✓` |
| `msb 0.8.6 doctor --format json` | 退出码 2：`error: the following required arguments were not provided: <--sandbox <SANDBOX>|SANDBOX|--all>`（证实必须用无参 `doctor` 文本解析） |
| `docker context inspect --format '{{.Endpoints.docker.Host}}'` | `unix:///var/run/docker.sock` |
| `docker info --format '{{.ServerVersion}}|{{.OSType}}|{{.Driver}}'` | `29.10.2|linux|overlayfs` |
| `docker buildx build --call=check --progress=plain -o type=oci,dest=/dev/null -`（stdin `FROM scratch`） | 退出码 0，输出含 `exporting to oci image format` / `sending tarball done` / `Check complete, no warnings found.`，0.15 s，`docker image ls` 无新增 |

### 3.4 官方 msb 0.8.7 发行包独立核验

- GitHub release `v0.8.7`（`prerelease=false`，发布 `2026-12-19T07:31:55Z`）。
- 下载 `microsandbox-linux-x86_64.tar.gz`（35782138 B）与 `checksums.sha256`；`sha256sum` = `7a7b6914f58bc0806585b128ce99b26088b2572a42be87531ef4424281b42572`，与 checksums 文件一致。
- 包内 `libkrunfw.so.5.6.1` SHA256 `2b7ac057570c7b83ea418ddb88e5b6f1767427c3bf341837cc47123fdc83e161`，与上游验证记录及宿主 0.8.6 所用库一致。

### 3.5 本节点独立 HTTP 黑盒用例（临时文件 `internal/httpapi/zz_fr4_independent_verify_test.go`，已归档至 `docs/spec/test-evidence/` 并从仓库删除）

命令：`go test ./internal/httpapi/ -run 'TestFR4Independent' -count=1 -v` → **退出码 0，9/9 PASS**

| 用例 | 验证点 | 结果 |
| --- | --- | --- |
| `ServerRechecksMsbVersionOverForgedPass` | 客户端上报 runtime=pass 但 `msbVersion=0.8.6`；服务端独立复核为 `msb_version_low`，`not_ready`，`readyCount=0`（Q14/AC-06） | PASS |
| `ServerUsesStoredRunnerVersionNotReport` | 心跳 `version=0.13.8` 与报告 `runnerVersion=0.14.0` 不一致时以落库版本判 `runner_version_low`；升级到 0.14.0 后同 token 报告即就绪（Q4/Q13） | PASS |
| `OlderProbedAtReportIsRejected` | 更旧 `probedAt` 的失败报告被拒绝；相同缓存报告重复 3 次心跳 `probedAt` 不变（Q12/AC-05） | PASS |
| `RegisterWithForeignTokenReportIgnored` | 注册/心跳携带非服务端签发 token 的报告不入库；服务端签发自己的 64 位 token；有效 token + `aarch64` 别名报告归一化为 `arm64` 并就绪（Q1/Q17） | PASS |
| `FullLoadStillReadyAndCounted` | 心跳 `runningTasks=1, maxConcurrency=1` 下仍 `ready` 且计入 `readyCount=1`（Q6/AC-10） | PASS |
| `PlatformDoesNotStitchAcrossNodes` | A 缺 Docker、B 缺 KVM → 平台 `not_ready`、贡献 0，`checks` 不出现 (kvm=ok ∧ docker=ok)；加入合格节点 C → 贡献恰为 1 且诊断四项全 pass；全部离线 → `offline` 且保留 `probedAt`；响应不含节点 ID/名称/instanceId/probeToken（Q18/AC-09） | PASS |
| `ReasonSanitisationKeepsKvmLiteral` | `/dev/kvm` 字面量保留，`/home/alice`、`/var/log`、`ghp_…` 被清除，`token=<值>` 原位脱敏为 `token=[已隐藏]`；空 `msbVersion` + `msb_doctor_timeout` 保持 `unknown` 且 reason 无“缺/未安装”；非白名单原因码归一为 `unknown`（Q5/Q7/Q12） | PASS |
| `AccessIsolation` | 非成员（user 9）列表/默认接口不含项目机器；可写成员（user 2）可见共享机器且无 `probeToken`/`instanceId`/`microsandbox_report`；匿名请求 401（Q18/AC-10） | PASS |
| `RegisterRejectsNonObjectMicrosandbox` | `microsandbox:"not-an-object"` → 400（不落库）；`probedAt` 零值注册 → 报告不入库，达标 Runner 显示 `no_valid_result` 且三项 `unknown`（Q7/Q13） | PASS |

观察记录（非缺陷）：只读 viewer（user 3）对 `GET /api/runners?projectId=` 返回 `[]`，由基线既有 `RunnersForUser`（`runner_sharing.go` 的 `writableRunnerProject` 规则，本次未改动）决定。

### 3.6 静态核对（前端契约）

| 核对 | 结果 |
| --- | --- |
| `web/app/runners.js` 刷新定时器 | `setInterval(...,15000)` 保持（第 761–763 行），无 `EventSource`/`WebSocket` |
| 手动重新检测按钮 | `grep -i "重新检测\|立即检测\|recheck\|data-msb-recheck"` 为空 |
| 原型硬编码 `0.15.0` | 前端 `web/app/*.js`/`*.html` 为空 |
| 现有检查更新入口 | `data-runner-check-update` 保留（2 处） |
| CSS 配色 token | `web/product-v4.css` 新增 `.runner-msb-*` 使用 `--hui-success/warn/error/muted`；`harness-ui.css` 中存在这些 token 定义 |

### 3.7 Batch A：基线确认、`go vet`、交叉编译、Web 测试、MySQL

| 步骤 | 退出码 | 结果 |
| --- | --- | --- |
| `go vet ./internal/... ./cmd/...` | 0 | 无输出 |
| 交叉编译 `internal/msbprobe`：linux/amd64、linux/arm64、darwin/arm64、darwin/amd64、windows/amd64 | 0 / 0 / 0 / 0 / 0 | 全部通过 |
| 交叉编译 `cmd/agentflow-runner`：linux/amd64、linux/arm64、darwin/arm64、darwin/amd64 | 0 / 0 / 0 / 0 | 通过 |
| 交叉编译 `cmd/agentflow-runner` windows/amd64 | 1 | 仅基线 `internal/preview/archive.go`（`syscall.Stat_t`）与 `internal/gitwork/*`（`syscall.Flock`、`unix.Linkat` 等）报错；日志中 `msbprobe` 出现 0 次 |
| `webtest npm ci` | 0 | — |
| `webtest npm test` | 0（327 s） | **745 tests：744 pass、0 fail、1 skipped**；FR-004 五条用例（AC-01/AC-11、AC-08、AC-10、AC-07/AC-11、Q7 unparseable）均 ✔ |
| `webtest npm run coverage` | 0（635 s） | **Lines 86.18%（37688/43730）≥ 85%** |
| MySQL：`go test -p=1 ./internal/repo/ -run 'TestMySQLRunnerMicrosandboxJSONAndLocking\|TestMySQLRunnerSharing'` | 1 | `TestMySQLRunnerSharing…` 通过；`TestMySQLRunnerMicrosandboxJSONAndLocking` 失败（测试断言缺陷，见第 6 节） |
| MySQL：全量 `go test -p=1 ./internal/repo/`（共享单库） | 1（134 s） | 8 个失败：1 个上述 FR-004 用例 + 7 个基线共享库用例 |
| 基线 `a2e927e` + 全新 MySQL 容器 全量 `./internal/repo/` | 1 | **完全相同的 7 个**基线用例失败（`TestEvolutionQueueMySQLConcurrentAdmission`、`TestMySQLAutoAssignAdmissionConcurrentAcrossTargets`、`TestMySQLConversationWorkspacesDoNotHoldSOPSlots`、`TestMySQLGitSSHCredentialLifecycle`、`TestMySQLPlatformRunAdmissionConcurrentAcrossStores`、`TestMySQLProjectRunAdmissionStartedOutcomesAndFIFO`、`TestMySQLReadsObserveExternalChangesWithoutReload`） |
| 迁移 `migrations/058_microsandbox_readiness.sql` 在已建表库上执行 2 次 | 0 / 0 | 幂等；`information_schema` 核对 `runners.microsandbox_report json`、`runners.microsandbox_probe_token varchar(64)`、`engine_instances.microsandbox_report json` 存在 |
| 基线 `a2e927e` runner `TestRunnerStartsPanelBrowserInRunSandbox` | 1 | 同样失败（Chromium） |
| 基线 `a2e927e` engine `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` | 1 | 同样失败 |

### 3.8 Batch B：基线 httpapi 确认、全量 `make test` 等价命令、Go 覆盖率门禁

| 步骤 | 退出码 | 结果 |
| --- | --- | --- |
| 基线 `a2e927e` httpapi `TestMainBotBrowserStartsAndDrivesRunBrowser` | 1 | 同样失败（Chromium） |
| 全量 `go test -p=16 ./... -count=1 -timeout=4m`（Makefile `make test` 等价） | 1（250 s） | **31 个包 ok，5 个包失败共 11 个用例**，全部为基线环境项：`internal/runner`（Chromium 1）、`internal/httpapi`（Chromium 1；且在 8 核 `-p=16` 争用下触及单包 4 分钟超时 `panic: test timed out after 4m0s`，串行复跑 240 s 内完成且仅剩该 Chromium 用例）、`internal/engine`（git index.lock 1）、`internal/runtime`（git index.lock 5 + bwrap 1）、`internal/gitwork`（Git 中文本地化输出 2）。无 FR-004 相关用例失败 |
| 串行复跑 `./internal/runtime/`、`./internal/gitwork/` | 1 / 1 | 分别仅上述 6 + 2 个基线用例失败 |
| 基线 `a2e927e` 串行复跑 `./internal/runtime/`、`./internal/gitwork/` | 1 / 1 | **完全相同的 6 + 2 个用例失败** |
| `go test -p=4 -count=1 -timeout=4m -covermode=set -coverprofile=go.out -coverpkg=agentflow/internal/... ./...` | 1（294 s） | 失败集合与上面 11 个基线用例完全相同（无新增） |
| `bash scripts/coverage-go.sh --profile go.out --min 84.8` | 0 | **全仓语句覆盖率 84.996% ≥ 84.8%**；`msbprobe` 87.9%、`domain` 94.7%、`config` 92.2%、`repo` 86.9%、`engine` 86.6%、`httpapi` 83.5%、`runner` 81.9% |

覆盖率说明：上游记录为 85.11%，本节点实测 84.996%，差异来自计时敏感用例在不同负载下的覆盖抖动；两者均高于门禁 84.8%，且 FR-004 直接相关的三个包（`msbprobe`/`domain`/`config`）与上游完全一致。

## 4. 用例执行结果与 AC 对应关系

| AC | 上游测试落点（本节点复跑） | 本节点独立补充 | 结论 |
| --- | --- | --- | --- |
| AC-01 达标/缺依赖/旧版/macOS/Windows/不支持架构/amd64/arm64 | domain `TestSupportedMicrosandboxHost`、`TestEvaluateMicrosandboxRules`；httpapi `TestMicrosandboxHTTPAC01AC08PermissionsAndRedaction`；webtest AC-01 用例 | 黑盒 `RegisterWithForeignTokenReportIgnored`（`aarch64`→`arm64`） | 通过 |
| AC-02 启动 Docker / 升级后自动恢复；升级后仍缺依赖保持未就绪 | 真机 `TestRealHostProbeEvidence` 轮次 1→2（0.8.6 低版本 → 0.8.7 自动恢复）；httpapi `TestMicrosandboxHTTPReadyImmediateRevokeRecoverAndOffline` | 黑盒 `ServerUsesStoredRunnerVersionNotReport`（升级后同 token 报告即恢复） | 通过 |
| AC-03 KVM 缺失 / 设备存在无权限 / msb 缺失 / 版本过低 / 运行时异常 | msbprobe `TestProbeAC03AndAC04Classifications`、`TestParseDoctorFailureGroups`；真机版本过低场景 | 黑盒 `ReasonSanitisationKeepsKvmLiteral`（`kvm_permission` 原因保留 `/dev/kvm`） | 通过（权限不足用 doctor 故障样本注入，未在共享宿主剥离权限） |
| AC-04 Docker 未启动 / 无权限 / 仅远程 / 构建不可用 / 导出不可用 | msbprobe `TestProbeAC03AndAC04Classifications`、`TestDockerEdgeBranches`；真机 `DOCKER_HOST=tcp://` → `docker_remote_only` | — | 通过 |
| AC-05 启动探测 / 60 s 周期 / 30 s 心跳 / 15 s 刷新 / 不阻塞 / 重复上报不改时间 | scheduler `TestSchedulerImmediatePeriodicAndSingleFlight`；runner `TestDaemonSlowProbeDoesNotBlockHeartbeatLoop`；repo `TestRunnerMicrosandboxPersistenceAndTokenRotation`；webtest 定时器 15000 | 黑盒 `OlderProbedAtReportIsRejected`（重复 3 次 `probedAt` 不变）；静态核对 15000 ms | 通过（机制用缩短周期验证；生产默认 60/30/15 由配置与常量断言覆盖） |
| AC-06 超时/失败/不可解析立即撤销（无 300 s 宽限）与恢复 | httpapi `TestMicrosandboxHTTPReadyImmediateRevokeRecoverAndOffline` | 黑盒 `ServerRechecksMsbVersionOverForgedPass`（伪造 pass 立即不计数） | 通过 |
| AC-07 离线保留历史不计数；重启/恢复后未新探测通过前不计数 | repo `TestRunnerMicrosandboxPersistenceAndTokenRotation`、`TestRunnerMicrosandboxConcurrentOldTokenDoesNotOverwrite`；httpapi 同上；webtest AC-07 | 黑盒 `PlatformDoesNotStitchAcrossNodes` 全离线段 | 通过 |
| AC-08 旧版无上报 / 达标无结果 / 非 Linux 文案；检查更新权限；无重检按钮 | httpapi `TestMicrosandboxHTTPAC01AC08PermissionsAndRedaction`（含非所有者 maintenance 403）；webtest AC-08 | 黑盒 `RegisterRejectsNonObjectMicrosandbox`（零 `probedAt` → `no_valid_result`）；静态核对无重检按钮 | 通过 |
| AC-09 平台 0/1/多台贡献 0/1/1、不拼接、范围外不参与、全离线 | domain `TestAggregatePlatformMicrosandbox`；engine `TestPlatformMicrosandboxScopeAndAggregation`、`TestPlatformMicrosandboxPoolRequiredExcludesNonPoolWorkers`；httpapi `TestMicrosandboxHTTPPlatformCardContribution` | 黑盒 `PlatformDoesNotStitchAcrossNodes`（0 → 1 → offline 全链路，含泄露断言） | 通过 |
| AC-10 授权计数、满载计入、auto 关闭不追加、同名不串、权限隔离 | engine `TestMicrosandboxNodesForProjectPermissionsAndConsistency`；httpapi 生命周期用例；webtest AC-10 | 黑盒 `FullLoadStillReadyAndCounted`、`AccessIsolation` | 通过 |
| AC-11 卡片位置/配色/悬停脱敏/无重检按钮；Docker、轻量隔离、共享权限与心跳回归 | webtest AC-01/AC-11、AC-07/AC-11、Q7 用例；`go test ./web/...`；httpapi/engine 既有用例（除基线环境项外全部通过） | 黑盒 `ReasonSanitisationKeepsKvmLiteral`；静态核对 | 通过（浏览器用例为基线环境受阻，见第 7 节） |

## 5. 本节点对仓库的改动

| 文件 | 改动 | 状态 |
| --- | --- | --- |
| `internal/httpapi/zz_fr4_independent_verify_test.go` | 临时独立黑盒用例（9 条），运行后已删除 | 已归档至 `docs/spec/test-evidence/`，仓库中不存在 |
| `internal/repo/runner_microsandbox_test.go` | 最小修复 1 处测试断言（第 6 节），2 行改动 | **未提交**的工作区改动，供上游/平台决定是否纳入分支 |

未修改任何生产代码；未提交、未推送。

## 6. 缺陷与修复复测

### D-1（测试代码缺陷，低严重度）：MySQL 用例断言使用两次 `time.Now()`，必然失败

- 位置：`internal/repo/runner_microsandbox_test.go` `TestMySQLRunnerMicrosandboxJSONAndLocking` 末尾。
- 现象：报告以 `time.Now().UTC().Add(45*time.Second)` 构造，断言处再次调用 `time.Now().UTC().Add(45*time.Second)` 做 `Equal` 比较；两次 `time.Now()` 纳秒值必然不同，断言恒假。错误信息 `final report mismatch: &{ProbeToken:<64hex> InstanceID:inst-b … Ready:true Checks:{全 pass} ReasonCode:ok …}` 显示**落库报告本身正确**（新 token、`inst-b`、`Ready=true`、四项 pass），仅时间比较失败。
- 复现：真实 `mysql:8.0` 容器，`AGENTFLOW_TEST_MYSQL_DSN` 指向 `127.0.0.1:33317`，`go test -count=1 ./internal/repo/ -run TestMySQLRunnerMicrosandboxJSONAndLocking` 连续 2 次 → 退出码均为 1（`docs/spec/test-evidence/mysql/fr4-before-fix-{1,2}.log`）。该用例在 SQLite 下因 DSN 为空被 Skip，因此上游 SQLite 全绿未暴露此问题；上游 implementation.md 所述“MySQL 通过”在本节点不可复现。
- 影响：仅影响 MySQL 集成测试的可信度；不影响产品行为（持久化与行锁逻辑经断言其余条件与并发段验证正确）。
- 最小修复：在构造报告前捕获 `finalProbedAt := time.Now().UTC().Add(45 * time.Second)`，断言改为 `ProbedAt.Equal(finalProbedAt)`。
- 复测：修复后同容器连续 2 次 → 退出码均为 0（`fr4-after-fix-{1,2}.log`）；SQLite `go test -count=1 ./internal/repo/` → `ok 18.385s`。

未发现产品（生产代码）缺陷。

## 7. 未验证范围与环境受阻项（不计作通过）

| 项 | 原因 | 已采用替代 / 需要谁处理 |
| --- | --- | --- |
| `go test -race`（msbprobe/runner/engine） | 宿主无 C 编译器与 libc 头文件（`C compiler "gcc" not found`） | 以常规并发用例（16 路混合 token 并发心跳、调度器单飞、慢探测心跳）覆盖；需具备 gcc 的 CI 机器补跑 |
| `internal/runner` `TestRunnerStartsPanelBrowserInRunSandbox`、`internal/httpapi` `TestMainBotBrowserStartsAndDrivesRunBrowser` | 宿主无 Chromium | 基线 `a2e927e` 同环境复现相同失败；需安装 Chromium 的环境补跑 |
| `internal/engine` `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock` | 宿主 Git `index.lock` 行为/文案环境差异 | 基线同环境复现相同失败 |
| `cmd/agentflow-runner` windows/amd64 交叉编译 | 基线 `gitwork`/`preview` 使用 Unix 专有 syscall | 基线同错；`internal/msbprobe` 自身 5 目标全部通过 |
| MySQL 全量 `./internal/repo/` 共享单库 7 个并发用例 | 共享库互相污染（admission/evolution/analytics/gitssh） | 基线 + 全新容器复现完全相同 7 个失败，非本次回归 |
| arm64 实机、macOS/Windows 实机、剥离 `/dev/kvm` 权限、真实停止宿主 Docker 守护进程 | 无对应硬件；不得修改共享宿主全局状态 | 以别名单测、`Probe` 非支持系统不启动子进程断言、jsdom、doctor 故障样本注入、`DOCKER_HOST` 远端/不存在 socket 注入覆盖 |
| 生产默认 60 s 周期 / 30 s 心跳 / 15 s 刷新的**真实时长**观察 | 全时长观察需 ≥2 分钟且与缩短周期验证等价 | 机制以缩短周期（25 ms 心跳、40 ms 调度）验证；默认值由 `config` 单测、`microsandboxProbe` 响应断言（60/30）与前端 15000 常量覆盖 |
| 满载状态的真实构造 | 心跳 `runningTasks` 不直接写入 `RunnerLoad` 快照 | 本节点黑盒仅确认负载字段不影响就绪；满载口径由上游 engine 用例覆盖（本次复跑通过） |

## 8. 基线既有失败汇总（均在 `a2e927e` 同环境复现）

1. `internal/runner` `TestRunnerStartsPanelBrowserInRunSandbox`（Chromium）
2. `internal/httpapi` `TestMainBotBrowserStartsAndDrivesRunBrowser`（Chromium）
3. `internal/engine` `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`（git index.lock）
4. `internal/runtime` 6 例：`TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden`、`TestProjectAgentGitIndexLockWaitStopsOnCancel`、`TestProjectAgentGitIndexWaitsForBriefLiveLock`、`TestRestoreProjectAgentGitIndexKeepsAlternatePathLock`、`TestRestoreProjectAgentGitIndexKeepsLiveIndexLock`、`TestRestoreProjectAgentGitIndexRemovesStaleIndexLock`
5. `internal/gitwork` 2 例：`TestCIncludesOutputOnFailure`、`TestDefaultWorkBranchMayStillBeCreated`（Git 中文输出 `致命错误：不是 Git 仓库`）
6. MySQL 共享库 7 例（见 3.7）
7. `windows/amd64` `agentflow-runner` 交叉编译（gitwork/preview）

以上 11 个 Go 用例 + 7 个 MySQL 共享库用例 + 1 个 Windows 交叉编译目标，均在本节点以基线 `a2e927e` 的独立 worktree（及全新 MySQL 容器）同环境复现相同失败，**确认为基线既有问题，不构成本次 FR-004 改动的回归**。

## 9. 清理结果

- MySQL 容器 `agentflow-verify-mysql`、`-mysql2`、`-mysql3`：均已 `docker rm -f`，`docker ps -a` 确认 0 残留。
- 临时测试文件 `internal/httpapi/zz_fr4_independent_verify_test.go`：已从仓库删除，`git status` 仅剩第 5 节所述 1 处测试修复改动。
- `git worktree /tmp/agentflow-verify/baseline`：已执行 `git worktree remove --force`，`git worktree list` 仅剩主工作区。
- `/tmp/agentflow-verify/`（隔离 Go 缓存、msb 0.8.7 隔离目录、隔离 MSB_HOME、日志）：保留至节点结束供复查，不涉及仓库与执行器全局配置。
- 未修改宿主 `msb`、Docker 配置、`/dev/kvm` 权限；`docker image ls` 前后一致。

## 10. 证据位置

- `docs/spec/test-evidence/go-targeted/`：定向 Go 测试各包 summary 与退出码
- `docs/spec/test-evidence/real-host-probe.log`：真机探测三轮 JSON 输出
- `docs/spec/test-evidence/independent-httpapi.log` + `zz_fr4_independent_verify_test.go`：本节点 9 条黑盒用例源码与运行日志
- `docs/spec/test-evidence/batch-a/`：`go vet`、交叉编译、`npm test`、`npm run coverage`、首轮基线对照 summary
- `docs/spec/test-evidence/batch-b/`：基线 httpapi 复核、全量 `go test`、Go 覆盖率门禁
- `docs/spec/test-evidence/mysql/`：MySQL FR-004 用例修复前/后日志、共享库失败清单、基线 MySQL 失败清单、迁移 058 两次执行与列核对
