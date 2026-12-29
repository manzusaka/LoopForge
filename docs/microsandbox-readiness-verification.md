# FR-004 Microsandbox 就绪探测与状态展示验证记录

工作项：`loop-forge-fr-004-microsandbox-readiness`　基线：`dev` (`a2e927e`)　分支：`feature/requirement-3-20261229-0612`

## 1. 版本选择依据

### Runner 最低版本 `minRunnerVersion = 0.14.0`

- 基线 `internal/domain/runner.go` 最新既有能力常量为 `RunnerVersionDockerExit = "0.13.8"`。
- 本特性首次在 Runner 二进制中引入 `internal/msbprobe` 与注册/心跳 `microsandbox`/`instanceId` 上报，并将 `internal/runner/daemon.go` 的 `runnerVersion` 指向新常量 `domain.RunnerVersionMicrosandbox = "0.14.0"`（设计候选值经人工上下文确认采用 `0.14.0`）。
- 独立服务端配置 `AGENTFLOW_MICROSANDBOX_MIN_RUNNER_VERSION` 可覆盖默认值，注册与心跳响应 `microsandboxProbe.minRunnerVersion` 与 `/api/runners/default` 的 `minMicrosandboxRunnerVersion` 同源下发。
- 既有 `RunnerVersionDefaultSelection`（`0.8.0`）、`RunnerVersionPrivilegedSandbox`（`0.13.2`）、`RunnerVersionDockerSandboxLimits`（`0.12.6`）等常量与 Docker/轻量隔离/Agent CLI 刷新逻辑完全未修改（单测断言常量不变）。

### Microsandbox `msb` 最低兼容版本 `minMsbVersion = 0.8.7`

**结论**：`domain.MicrosandboxMinMsbVersion = "0.8.7"`（非原型示例 `0.15.0`，也非本机预装示例 `0.8.6`）。

兼容性验证过程与证据（在真实 Linux x86_64 宿主机执行，不改动宿主机已安装的 `msb`）：

1. **正式发行版核对**：查询上游正式 release 列表，最新非预发布正式版为 `v0.8.7`，发布时间 `2026-12-19T07:31:55Z`（`v0.9.0-rc.1`/`rc.2` 为预发布，未选作最低正式兼容版本；原型 `0.15.0` 不是 msb 的实际正式版本）。
2. **发行包完整性校验**：下载官方 `microsandbox-linux-x86_64.tar.gz` 与 `checksums.sha256` 到独立空目录 `/tmp/msb-v0.8.7-verify`，`sha256sum -c` 校验通过。解压目录与隔离 `MSB_HOME` 均独立，未执行安装脚本、未覆盖用户 `~/.local/bin/msb`。
3. **宿主 `doctor` 与运行时库验证**：
   - `msb 0.8.7`（`--version` 输出 `msb 0.8.7`）无参 `doctor` 退出码 0，输出（stderr）包含 `✓ msb`、`✓ libkrunfw`、`✓ CPU virt`、`✓ KVM device`、`✓ KVM access`、`✓ KVM APICv`、`✓ Host setup is ready.`。
   - 0.8.7 同时输出非致命提示 `warn: Root clone: copy fallback — reflink unavailable` 与 `→ clone=auto ...` 建议行；`msbprobe` 解析器显式跳过 `•`/`warn:`/`→` 信息行，实测不误判为依赖失败（`TestParseDoctorOutputRealFormat`）。
   - 发行包内 `libkrunfw.so.5.6.1` 的 SHA256 为 `2b7ac057570c7b83ea418ddb88e5b6f1767427c3bf341837cc47123fdc83e161`，与宿主已验证可访问 `/dev/kvm` 的本机 `libkrunfw.so.5.6.1` **完全一致**，证明宿主运行时库 ABI 与本机 KVM 环境兼容。
4. **实现后真实 `Probe` 验证（非模拟）**：见第 3 节 `TestRealHostProbeEvidence` 真机记录。
5. **明确边界**：FR-007 的 Microsandbox 业务虚拟机启动与镜像链路不在本需求范围（仓库当前尚无 Microsandbox 执行驱动）。若后续 FR-007 运行链路验证要求更高 msb 版本，可通过服务端环境变量 `AGENTFLOW_MICROSANDBOX_MIN_MSB_VERSION` 下发调整，Runner 下一次配置同步即生效并立即触发重探，无需改前端。

## 2. 真机诊断与自动恢复证据（Linux x86_64）

机型与工具环境：Linux `x86_64`（Fedora 内核 `7.3.9-300.fc45.x86_64`），Docker Engine `29.10.2`（unix socket `unix:///var/run/docker.sock`），`/dev/kvm` 存在且当前执行身份可读写。执行命令：

```bash
MSBPROBE_REAL_CHECK=1 go test ./internal/msbprobe/ -run TestRealHostProbeEvidence -count=1 -v
```

实测结果（全部通过）：

| 轮次 | 场景 | 实测结果 | 耗时 |
| --- | --- | --- | --- |
| 1 | 宿主默认 PATH（`msb 0.8.6`），服务端最低 msb 阈值 `0.8.7` | `ready=false`、`state=not_ready`；`kvm=pass`（`KVM 设备与访问权限正常`）；`runtime=fail / msb_version_low`（`msb 版本 0.8.6 低于最低兼容版本 0.8.7`）；`dockerBuild=pass`；`runnerVersion=pass`；`probedAt` 为探测完成 UTC 时间 | 943 ms |
| 2 | 将隔离的官方 `msb 0.8.7` 目录前置到 `PATH`（等价于升级 msb 后下一轮自动探测，不改代码、不手动触发重检按钮） | 下一轮探测 `msbVersion=0.8.7`，四项全部 `pass`，`ready=true`、`serverState=ready`、`reason=四项检查全部通过`，立即恢复就绪 | 595 ms |
| 3 | 设置 `DOCKER_HOST=tcp://127.0.0.1:2376`（远程地址） | `dockerBuild=fail / docker_remote_only`，`ready=false`；reason 不含远端地址字符串 | 18 ms |

镜像与宿主机无副作用核对：测试前后分别执行 `docker image ls -q` 比对集合，无新增镜像；`docker buildx build --call=check ... -o type=oci,dest=/dev/null -`（stdin `FROM scratch`）不拉取层、不执行 `RUN`、不 load 镜像、不落盘导出文件。全程未传 `--fix`、`--sandbox`、`--all`、`--format`，未启动任何 VM。

设计期四条只读命令复跑一致性：`msb --version`、`msb doctor`、Docker context endpoint 检查、`docker info` / buildx check 与实现后的 `msbprobe` 结果一致（本机默认 PATH 下 0.8.6 doctor 本身 exit 0 且 KVM 自检通过，因此按 Q14 未把本机示例 `0.8.6` 直接当最低门槛，而选用更高正式版 0.8.7 并验证切换恢复）。

## 3. AC-01～AC-11 自动化测试证据矩阵

全部 `webtest` 套件共 745 项测试（744 通过、0 失败、1 跳过）；`npm run coverage` 行覆盖率 **86.18% ≥ 85%**（通过）。
全量 Go 测试在 `-coverpkg=agentflow/internal/...`（`-p=4`）下执行，失败项仅为第 4 节列出的基线环境测试，无任何新增回归；`scripts/coverage-go.sh` 计算全仓语句覆盖率 **85.11% ≥ 84.8%**（通过），其中 `internal/msbprobe` 87.9%、`internal/domain` 94.7%、`internal/config` 92.2%。

| AC | 覆盖测试（文件 / 函数） | 结果 |
| --- | --- | --- |
| AC-01 达标/缺依赖/旧版/macOS/Windows/不支持架构/amd64 别名/arm64 | `internal/domain/runner_microsandbox_test.go`: `TestSupportedMicrosandboxHost`, `TestEvaluateMicrosandboxRules`; `internal/httpapi/runner_microsandbox_test.go`: `TestMicrosandboxHTTPAC01AC08PermissionsAndRedaction`, `TestRunnerHeartbeatCodebuddyDefaultsToPersonalWithoutStoredAuthMode`（CodeBuddy 默认个人凭证回归保护）; `webtest/tests/runner-microsandbox.test.mjs`: AC-01 用例 | 通过 |
| AC-02 启动 Docker / 升级 msb 或 Runner 后自动恢复、升级后仍缺依赖保持未就绪 | 真机 `TestRealHostProbeEvidence`（0.8.6 版本低 → 切换 0.8.7 自动恢复）；`TestMicrosandboxHTTPReadyImmediateRevokeRecoverAndOffline`（失败→通过恢复计数；伪造 ready=true 无效） | 通过（实机 msb 链路 + HTTP 集成） |
| AC-03 KVM 缺失 / 设备存在无权限 / msb 缺失 / 版本过低 / libkrunfw 异常 | `internal/msbprobe/probe_test.go`: `TestProbeAC03AndAC04Classifications`, `parse_test.go`: `TestParseDoctorFailureGroups`；`/dev/kvm` 字面量保留与路径脱敏由 domain 脱敏测试断言 | 通过 |
| AC-04 Docker 未启动 / 无权限 / 仅远程（DOCKER_HOST 或 ssh context）/ 构建不可用 / 导出不可用 | `internal/msbprobe/probe_test.go`: `TestProbeAC03AndAC04Classifications`；`probe_extra_test.go`: `TestDockerEdgeBranches` | 通过 |
| AC-05 启动立即探测 / 周期 / 默认 60s、30s、15s / 慢探测不阻塞心跳 / 重复上报不改 probedAt | `scheduler_test.go`: `TestSchedulerImmediatePeriodicAndSingleFlight`; `internal/runner/microsandbox_daemon_test.go`: `TestDaemonSlowProbeDoesNotBlockHeartbeatLoop`; `internal/repo/runner_microsandbox_test.go`: `TestRunnerMicrosandboxPersistenceAndTokenRotation`; webtest 检查 15000 timer | 通过 |
| AC-06 超时/失败/不可解析立即撤销（无 300s 宽限）与恢复 | `internal/httpapi/runner_microsandbox_test.go`: `TestMicrosandboxHTTPReadyImmediateRevokeRecoverAndOffline` | 通过 |
| AC-07 离线保留历史不计数；重启 / 离线恢复后未新探测通过前不计数 | `TestRunnerMicrosandboxPersistenceAndTokenRotation`, `TestMicrosandboxHTTPReadyImmediateRevokeRecoverAndOffline`, `TestPlatformMicrosandboxScopeAndAggregation`, webtest AC-07 用例 | 通过 |
| AC-08 旧版无上报 / 达标无结果 / 非 Linux 文案区分；检查更新权限；无额外检测按钮 | `TestMicrosandboxHTTPAC01AC08PermissionsAndRedaction`, `TestRunnerHeartbeatCodebuddyDefaultsToPersonalWithoutStoredAuthMode`（CodeBuddy 默认个人凭证回归保护）；webtest `AC-08 legacy vs qualified no result vs unsupported, upgrade permission and no manual recheck` | 通过 |
| AC-09 平台 0/1/多台贡献 0/1/1，不跨节点拼接，范围外不参与，worker 租约过期排除 | `internal/domain/runner_microsandbox_test.go`: `TestAggregatePlatformMicrosandbox`; `internal/engine/microsandbox_readiness_test.go`: `TestPlatformMicrosandboxScopeAndAggregation`; `TestMicrosandboxHTTPPlatformCardContribution`；`TestPlatformMicrosandboxPoolRequiredExcludesNonPoolWorkers`（强制云端池项目排除非池本地/worker） | 通过 |
| AC-10 个人与共享按授权计数、满载计入、auto 关闭不追加、同名不串诊断、viewer/非成员拒绝 | `internal/engine/microsandbox_readiness_test.go`: `TestMicrosandboxNodesForProjectPermissionsAndConsistency`; `internal/httpapi/runner_microsandbox_test.go`; webtest AC-10 用例 | 通过 |
| AC-11 卡片位置/配色/悬停/脱敏/无重检按钮；Docker、轻量隔离、共享权限与心跳回归 | webtest AC-01/AC-11 与脱敏用例（含 `msb_version_unparseable` 中性未确认段、路径穿越 `/dev/kvm/../../etc/passwd` 清洗）；`go test ./web/...` 通过；非所有者 `runnerMaintenance` 403；心跳/离线判定常量未改 | 通过（宿主环境既有 Chromium/个别 git 锁测试例外见第 4 节） |

## 4. 已知环境与平台限制（如实记录，不计作通过）

1. **Go `-race` 受阻**：容器宿主 `CGO_ENABLED=0` 且无 C 编译器/`stdio.h`（`/usr/libexec/gcc` 为空目录），`go test -race` 无法链接 `runtime/cgo`（报错 `cgo: C compiler "gcc" not found`）。已用常规并发压测与逻辑断言覆盖调度器单飞和 token 并发，未把 `-race` 标为通过。
2. **基线即存在的环境相关失败（均在基线 `a2e927e` 同环境复跑确认同样失败）**：
   - `internal/runner` `TestRunnerStartsPanelBrowserInRunSandbox` 与 `internal/httpapi` `TestMainBotBrowserStartsAndDrivesRunBrowser`（全包其余用例通过）：宿主无 Chromium，`Agent 浏览器启动失败`。
   - `internal/engine` `TestReconstructedRunEnvironmentCleansStaleAgentGitIndexLock`（全包其余用例通过）：测试预置的 `.git/index.lock` 未被清理。
   - `internal/gitwork` `TestCIncludesOutputOnFailure`、`TestDefaultWorkBranchMayStillBeCreated`：测试断言英文 `fatal`/`not a git repository`，宿主 Git 输出中文本地化错误（`致命错误`）且远端分支报错文案不同。
   - `internal/runtime` `TestRestoreProjectAgentGitIndexKeepsAlternatePathLock`、`RemovesStaleIndexLock`、`KeepsLiveIndexLock`、`TestProjectAgentGitIndexWaitsForBriefLiveLock`、`LockWaitStopsOnCancel`、`TestBwrapUsesCanonicalManagedPathWhenTemporarySymlinkIsHidden`：与宿主 Git index.lock 文案/行为及 bwrap 临时符号链接路径环境相关，基线同错。
   - 说明：并行同时跑 3 套 `go test` 与 2 套完整 jsdom/c8 时曾因资源争用导致 `engine`/`httpapi` 触及单包 4m timeout；改为单包串行后 `engine` 在 96s 内完成且仅剩上述基线环境失败。
3. **Windows 交叉编译 `cmd/agentflow-runner` 基线受阻**：基线 `internal/gitwork` 使用 `syscall.Flock`/`unix.Linkat` 无平台隔离、`internal/preview` 使用 `syscall.Stat_t`，基线 `GOOS=windows go build ./cmd/agentflow-runner` 同样编译失败。新增 `internal/msbprobe` 自身跨平台无专有 syscall，已验证 `linux/amd64`、`linux/arm64`、`darwin/arm64`、`darwin/amd64`、`windows/amd64` 全部交叉编译通过；`agentflow-runner` 的 `linux/amd64`、`linux/arm64`、`darwin/arm64` 三个目标交叉编译通过。
4. **`make` 命令与 `make test-mysql` 全量包共享库干扰**：宿主未安装 `make`（`make: 未找到命令`），已直接执行 Makefile 对应 `go test` 命令。临时启动独立 `mysql:8.0` 容器验证：新增 `TestMySQLRunnerMicrosandboxJSONAndLocking`（真实 JSON 列、`FOR UPDATE` 行锁并发、token 轮换）与 `TestMySQLRunnerSharingPreservesGrantsAndClearsRevokedDefaults` 均通过。`go test -p=1 ./internal/repo/`（`AGENTFLOW_TEST_MYSQL_DSN` 指向同一库）有 7 个 admission/evolution/analytics 并发共享表互相干扰失败，已在基线 `a2e927e` 干净临时 worktree 对全新 MySQL 容器复现**完全相同的 7 个失败**，非本次改动引入。
5. **实机受限项（替代验证已覆盖）**：本机为 Linux x86_64，无 arm64 实机（以 `arm64`/`aarch64` 别名单测与交叉编译覆盖）；不剥离共享机 `/dev/kvm` 权限（权限不足用 `msb doctor` 故障样本注入覆盖）；无 macOS/Windows 实机（以领域纯函数 + `Probe` 非 Linux 不启动子进程断言 + 前端 jsdom 覆盖）。
