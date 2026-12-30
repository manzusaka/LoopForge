# FR-005 独立代码评审报告 · 对话与 LOOP 的 Agent 自动选型支持 Microsandbox

- 平台工作项：`loop-forge-fr-005-microsandbox-auto-selection`
- 评审节点：全栈开发 LOOP-独立评审（独立于 implement 与测试验证节点；本报告所有结论均来自本节点实际执行与源码核验，未采信上游结论或测试声明）
- 评审日期：2026-12-30

## 1. 评审模式与范围

| 项 | 值 |
| --- | --- |
| 评审模式 | `delegation`（`loop-code-review-delegate` 技能；OCR 负责文件范围与规则解析，本节点逐文件分析、核验与报告） |
| OCR CLI | `open-code-review v1.15.6`（环境未预装 `ocr`，按技能故障规则在运行器 `runtime/bin` 下用户级安装，未改动系统全局配置） |
| 仓库 | `LoopForge`（`github:manzusaka/LoopForge`），检出路径 `./LoopForge` |
| 工作分支 / PR 目标 | `feature/requirement-9-20261230-1039` → `dev` |
| 评审范围 | range 模式 `--from b5bc9e8c --to HEAD`；`merge_base = b5bc9e8cd0b2fc8c99fc8904890739835e3de9f1`（= `origin/dev`，含 FR-003 PR #10） |
| 被评审 HEAD | `6d8c0082`（3 个提交：`4a0844df feat` → `f3f605b4 test` → `6d8c0082 docs`） |
| 工作区状态 | 评审开始与结束时 `git status --short` 均为空（0 行）；本节点未修改、提交或推送任何仓库文件 |
| `loop-review` 技能 | 当前会话未挂载该技能，Standards / Spec 两维度由本节点直接对照 `AGENTS.md` 与需求 SPEC 逐项检查（见 §5、§6） |

业务背景来源（传给 OCR 的 `--background`，摘要自 `FR-005-Microsandbox-v0.3.md` / `requirement.md`）：Microsandbox 作为独立驱动参与对话与 LOOP 的沙箱自动选型；就绪状态（就绪/未就绪/缺失/过期）不得影响候选资格、排序与默认值；不得误用 Native 兼容检查过滤或拒绝 Microsandbox；LOOP 自动模式显式绑定优先、仓库唯一有效首选直接采用不调模型、无首选走候选/模型/工具链/兜底且不读个人偏好；两个 preflight 接口不调选型模型、不锁定结果；已有效选中后不因未就绪重新选型或静默降级并保留原机器约束与调度范围，选中后交 FR-006 准入；NFR：保留 15s 模型超时与调用条件、不新增选型模型请求或实时就绪探测、不泄露 env/凭据/Dockerfile 正文、底层运行时对 microsandbox 保持 fail-closed；Docker/native 行为回归一致。设计约定仅修改 3 个生产文件。

## 2. 文件覆盖清单

OCR `delegate preview` 输出 `total_files = 6`，其中 `reviewable_count = 3`、`excluded_count = 3`。

| # | 路径 | 状态 | +/- | OCR 分类 | 本节点处置 |
| --- | --- | --- | --- | --- | --- |
| 1 | `internal/engine/sop_sandbox.go` | modified | +11/−3 | reviewable | **reviewed** |
| 2 | `internal/engine/runner_auto_assign.go` | modified | +5/−0 | reviewable | **reviewed** |
| 3 | `internal/engine/cloud_pool.go` | modified | +3/−1 | reviewable | **reviewed** |
| 4 | `internal/engine/sop_sandbox_microsandbox_test.go` | added | +676/−0 | excluded (`default_path`: 测试文件) | **reviewed**（OCR 默认排除，但为核验 AC 证据真实性，本节点按技能"跟随证据"原则阅读了关键段落并独立执行；见 §4.3） |
| 5 | `internal/httpapi/assistant_microsandbox_auto_select_test.go` | added | +726/−0 | excluded (`default_path`: 测试文件) | **reviewed**（同上） |
| 6 | `docs/spec/issue-9/implementation.md` | added | +154/−0 | excluded (`unsupported_ext`: Markdown) | **reviewed**（核对 commit 引用与占位残留；见 §4.4） |

| 统计 | 值 |
| --- | --- |
| `total_files` | 6 |
| `reviewed_files` | 6（其中 3 个为 OCR 可评审文件，3 个为排除文件但已由本节点补充核验） |
| `skipped_files` | 0 |
| `coverage_rate` | 100%（可评审文件 3/3；排除文件 3/3 补充核验） |
| 跳过原因 | 无 |

## 3. 发现（按严重度分组）

### Critical
无。

### High
无。

### Medium
无。生产代码未发现正确性、安全性或数据一致性缺陷。

### Low

| # | 位置 | 类别 | 触发条件 | 影响 | 证据 | 修复建议 |
| --- | --- | --- | --- | --- | --- | --- |
| L-1 | `internal/engine/sop_sandbox_microsandbox_test.go:476-479` | test | AC-14 "模型返回他项目私有 Microsandbox ID" 子段 | 该断言仅检查 `err == nil`，未断言返回的 `profile.ID != foreignPriv.ID`。若未来回归导致越权 ID 被写入返回值，该测试仍会通过（断言无判别力）。 | 源码第 477 行 `if _, _, err := ...; err != nil`，返回的 profile 被丢弃。本节点用临时探针（已删除）实证当前生产行为正确：模型候选为 `[generic-docker msb-probe-visible]`（越权 ID 未暴露给模型），返回 `generic-docker`。 | 在该分支增加 `if profile.ID == foreignPriv.ID { t.Fatalf(...) }` 并断言 `profile.ID` 属于模型候选集合；与同函数第 488、500 行删除/撤销共享两段的断言风格保持一致。非阻断。 |
| L-2 | `internal/engine/sop_sandbox_microsandbox_test.go`（整文件） | test | `supported` 闭包的 `case SandboxDriverMicrosandbox: return !profile.Privileged` 分支 | 新增测试未覆盖"特权 Microsandbox 仍被排除/拒绝"这一 FR-005-01 "安全限制继续生效"要求。 | `grep -n Privileged` 在两个新测试文件中均无命中。本节点用临时探针实证：由于 `domain.ValidateSandboxAssets`（`assets.go:274`）与 `ValidateFrozenSandbox`（`assets.go:400`）在写入与冻结两处均拒绝 `Privileged=true` 的 Microsandbox，该分支实为对脏数据行的纵深防御；通过直接改写 `sandboxes.payload` 模拟脏行后，`selectSOPSandbox` 确实将其排除在候选外，且作为仓库首选时在启动与预检两阶段均报错、模型 0 次调用。 | 建议补一条与 L-1 探针等价的回归测试（需绕过 `PutSandbox` 校验直写 payload），以锁定纵深防御行为。非阻断；上游测试验证节点已提出相同建议。 |

## 4. 实际执行的核验

### 4.1 OCR 流程

| 步骤 | 命令 | 结果 |
| --- | --- | --- |
| preview | `ocr delegate preview --format json --from b5bc9e8c --to HEAD --repo . --background '…'` | mode=range，6 文件（3 可评审 / 3 排除） |
| rule | `ocr delegate rule --format json --from b5bc9e8c --to HEAD --repo . <3 个生产文件>` | 1 个规则组（`**/*.go`，Go Review Principles），3 文件共享 |
| diff | `git --no-pager diff --no-ext-diff --no-textconv --no-color b5bc9e8c..HEAD -- <3 文件>` | 已完整读取（+19/−4） |

### 4.2 构建与测试（本节点在源检出上实际执行，Go 1.26.12）

| 检查项 | 命令 | 结果 |
| --- | --- | --- |
| 构建 | `go build ./...` | 通过（exit 0） |
| 静态检查 | `go vet ./...` | 通过（exit 0，0 告警） |
| FR-005 engine 定向（9 个测试） | `go test ./internal/engine/ -run 'TestSOPSandboxMicrosandbox\|TestPrepareAutoAssignMicrosandbox\|TestCloudPoolSelectSOPSandboxMicrosandbox\|TestBindPoolRunnerMicrosandbox' -count=1 -v` | **9/9 PASS**，0 skip；`SingleCandidateAndFallbackOrder` 实测 15.06s（真实 15s 超时回退） |
| FR-005 httpapi 定向（6 个测试） | `go test ./internal/httpapi/ -run 'TestConversationMicrosandbox\|TestAssistantTaskMicrosandbox\|TestSOPSandboxSelectionPromptRedacts\|TestMicrosandboxAutoSelectionRunAndPreflightHTTP' -count=1 -v` | **6/6 PASS**（正则另匹配到既有 FR-003 用例 `TestConversationMicrosandboxSelectionAndLockHTTP`，亦 PASS） |
| Docker/native 回归（AC-17） | `go test ./internal/engine/ -run 'TestAutomaticSOPSandbox\|TestAutoAssign\|TestCloudPool\|TestPool\|TestPreflight\|TestSOP' -count=1` | 通过（22.99s） |

### 4.3 RED 校验（证明新测试具有判别力）

将 3 个生产文件临时回退到基线 `b5bc9e8c`（`git checkout b5bc9e8c -- <3 files>`），重跑 FR-005 定向测试，再 `git checkout <HEAD> -- <3 files>` 恢复。

| 范围 | 基线生产代码上的结果 | 说明 |
| --- | --- | --- |
| engine 9 个 | **8 FAIL / 1 PASS** | 失败的 8 个正是 FR-005 修复的缺陷（MSB 被 native 过滤、仓库首选报错、池绑定空等超时）。`SingleCandidateAndFallbackOrder` 在基线通过属预期：它直接注入 `supported` 闭包，而 `selectSOPSandboxForTargets` 主体本就未改动。 |
| httpapi 6 个 | **1 FAIL / 5 PASS** | 仅 HTTP 集成用例（经 engine 选型）失败；5 个对话用例在基线通过属预期：对话侧复用 FR-003、零生产改动。 |

恢复后 `git status --short` 为 0 行，HEAD 仍为 `6d8c0082`。**结论：新增测试在未修复代码上确实失败，不是恒真断言。**

### 4.4 独立探针（临时文件 `zz_review_probe_test.go`，验证后已删除，不属于 PR）

| 探针 | 目的 | 结果 |
| --- | --- | --- |
| P1 | 严格化 AC-14：模型返回他项目私有 MSB ID 时，返回 profile 必须是可见候选且 ≠ 越权 ID；越权 ID 不得出现在模型候选中 | **PASS**：候选 `[generic-docker msb-probe-visible]`，返回 `generic-docker` |
| P2 | FR-005-01 安全限制：特权 Microsandbox 不进入候选；作为仓库首选时启动/预检均报错且模型 0 次 | **PASS**（需直写 `sandboxes.payload` 模拟脏行；`PutSandbox` 本身即拒绝 `Privileged=true` 的 MSB） |

### 4.5 源码语义核验（直接可检查的事实）

| 核验点 | 结论 | 位置 |
| --- | --- | --- |
| `supported` 的 Microsandbox 分支独立于 `nativeAvailable` / `dockerAvailable` | ✅ 不受 Native 能力判断影响（AC-06） | `sop_sandbox.go:62-73` |
| `bind` 条件 `!NativeSandboxDriver(driver)`：Microsandbox 与 Docker 均直接 `return true`，不改写 `ec.ExecutionRunnerID` | ✅ 保留原机器约束与调度范围（AC-08/09/12） | `sop_sandbox.go:74-93` |
| `NativeSandboxDriver` 仅对 `native/seatbelt/bwrap` 返回 true | ✅ `microsandbox` 不在其中 | `domain/assets.go:371-377` |
| `selectSOPSandboxForTargets` 主体零改动：模型调用条件 `!preflight && len(choices) > 1 && e.SelectSOPSandbox != nil` 与 `15*time.Second` 超时原样保留 | ✅ NFR-001；preflight 不调模型（AC-13） | `sop_sandbox.go:130-135`（diff 未触及） |
| 落库前实时重查 `e.repo.ConversationSandbox(ec.ProjectID, choice.ID)` 并再次 `supported`/`bind` | ✅ AC-14 服务端复核；越权/失效 ID 被 `continue` 跳过 |
| `candidateSupportsSandbox` 对 Microsandbox 入口返回 `true`，Docker/native 分支逐字未变 | ✅ AC-09 自动分配；通用在线/仓库/凭据条件仍由 `autoAssignCandidates`/`planAutoAssignCandidate` 校验 | `runner_auto_assign.go:126-140` |
| `bindPoolRunner` 过滤条件由 `!= Docker` 收紧为 `NativeSandboxDriver(...)`；`poolRunnerCapable` 的平台归属/label/在线/输出能力通用门槛对所有池机器继续生效 | ✅ AC-09 机器池；仅移除 native 能力过滤，未绕过执行安全限制 | `cloud_pool.go:276-284`, `129-143` |
| 其余 `Driver == Docker` 比较（`run_preflight.go:298`、`runner_dispatch.go:196`）为 Docker 专属逻辑；运行器能力检查已用 `NativeSandboxDriver` | ✅ Microsandbox 不被误判 | 已逐处阅读 |
| `requireRunnerSandboxVersion` 的 CPU/内存限额运行器版本门槛与驱动无关 | ✅ "已有校验继续生效" | `runner_dispatch.go:165-174` |
| 生产 diff 未新增 `DockerReady` / `MicrosandboxEffectiveReady` / `SupportsNativeSandbox` / 探测调用 | ✅ NFR-001、NFR-004 | diff 全文核对 |
| 底层运行时 fail-closed 边界 | `internal/runtime` 零改动（diff 未触及），上游 `TestOpenRemoteSandboxRejectsUnknownDriver` 等用例未被修改 | ✅ NFR-003 |
| `docs/spec/issue-9/implementation.md` 引用的 commit SHA（`b5bc9e8c`、`4a0844df`、`f3f605b4`）均真实存在；无占位残留（第 132 行的"待填写"是描述已修复的历史问题） | ✅ | `git log b5bc9e8c..HEAD` |

## 5. Standards 维度（对照 `AGENTS.md`）

| 规则 | 结论 |
| --- | --- |
| 禁止在 `Store` 上新增领域方法 | ✅ `internal/repo` 零改动 |
| 不做迁移、不做 seed、无 `ensureXxx`/`seedXxx` 自愈逻辑 | ✅ `migrations/`、`repo.go` 零改动 |
| handler 层每领域一个 struct，跨领域显式注入 | ✅ `internal/httpapi` 生产代码零改动 |
| 前端改动先读 `design.md` | 不适用：`web/`、`chatbot/` 源码零改动 |
| 分层依赖不反向、无新增依赖 | ✅ `go.mod`/`go.sum` 未改；`engine` 仅新增对 `domain` 已有函数的调用 |
| 只改必要内容、无死代码/未使用导入 | ✅ 3 个生产文件共 +19/−4，均为最小改动；`gofmt`/`go vet` 通过 |

**Standards 结论：0 项硬性违规。**

## 6. Spec 符合性结论（对照 FR-005 v0.3）

| 需求项 | 结论 | 依据 |
| --- | --- | --- |
| FR-005-01 候选资格与驱动识别 | 符合 | Microsandbox 作为独立驱动参与候选，不按 Native/Docker 处理；不因就绪状态排除或降序；特权/越权/失效仍被拒绝（§4.3、§4.4 P1/P2） |
| FR-005-02 对话自动选型与偏好 | 符合（复用 FR-003，生产代码零改动） | 对话侧 5 个新测试在基线与 HEAD 均通过，证明行为由已合入的 FR-003 提供，未重复开发、未覆盖他人改动 |
| FR-005-03 LOOP 自动选型 | 符合 | 显式绑定优先、仓库唯一有效首选直采不调模型、无首选走候选/模型/工具链/兜底；`selectSOPSandboxForTargets` 主体零改动保证既有规则不变 |
| FR-005-04 预检与准入交接 | 符合 | preflight 不调模型、不锁定；选中后保留资产 ID/驱动/依据/机器约束；未新增探测与准入策略，底层 fail-closed 未被绕过 |
| NFR-001～004 | 符合 | 见 §4.5 |
| AC-01～AC-22 | 本节点独立执行 15 个对应测试全部 PASS，RED 校验确认其判别力；**其中 AC-14 LOOP 侧与特权排除的测试断言可加强（L-1、L-2），生产行为经探针实证正确** |
| AC-23、AC-24（FR-006 联合验收） | **待验证（FR-006 联调）** | 本期无 FR-006 准入实现；FR-005 侧已确认选中结果不被篡改、偏好/仓库配置/工作区不被改写、运行时对 microsandbox fail-closed。不以选型成功代替启动验证。 |

**Spec 结论：生产代码无必须修复项；2 项低严重度测试证据加强建议。**

## 7. 重大行为变化（独立于缺陷列表）

以下为本次改动引入的、调用方/用户可感知的行为变化，均与需求一致，属预期：

1. **LOOP 自动选型候选范围扩大**（`sop_sandbox.go:62-73`）：此前 Microsandbox 资产会因 `nativeAvailable("microsandbox")`（依赖 `Runner.SupportsNativeSandbox`，对非 native 驱动恒为 false）被从候选中滤掉；现在非特权 Microsandbox 恒为合法候选，可被模型选中、作为唯一候选直采、或作为仓库首选直接采用。
2. **LOOP 云端池绑定不再因 Microsandbox 空等超时**（`cloud_pool.go:279`）：此前自动选型选中 Microsandbox 的池运行会以 native 兼容条件寻找池机器，直至 `poolBindWait` 超时并报"云端执行池…没有在线的执行机器"；现在 Microsandbox 与 Docker 一样从通用合格池机器中分配。影响的工作流：云端池中自动选型选中 Microsandbox 的运行现在可以实际绑定到机器并进入后续节点（随后由运行时 fail-closed 拦截，直到 FR-006/007/008 接入）。
3. **项目自动分配与队列可达性**（`runner_auto_assign.go:127-131`）：`prepareAutoAssign`、`autoAssignPlan`、`checkAutoRunReachable` 对 Microsandbox 不再按 native 能力排除候选机器，原先"排队中因无兼容机器而提前报错"的 Microsandbox 运行现在会保留在通用合格机器集合内等待。

**对 Docker / native 用户无可感知变化**：Docker 分支、native `default` 分支、`candidateSupportsSandbox` 的 Docker/native 分支、`bind` 的 native 分支均逐字保留，既有回归套件通过（§4.2）。

## 8. 未执行项与限制

| 项 | 状态 | 说明 |
| --- | --- | --- |
| `loop-review` 技能 | 不可用 | 当前会话未挂载；Standards / Spec 两维度由本节点直接对照检查，未因此减少 OCR 要求覆盖的文件 |
| 全量三包回归（engine + repo + httpapi） | 本节点未重跑全量 | 已重跑与本次改动直接相关的 FR-005 定向 15 个测试与 Docker/native 回归套件（均 PASS）。上游测试验证节点报告全量 `--- FAIL` 3 个（git `index.lock`、Chromium 缺失）在基线 `b5bc9e8c` 上同样失败，属环境问题；本节点未独立复核该全量数字，如实说明 |
| 真实外部模型 LLM 选型调用 | 未执行 | 环境未提供模型凭据；模型行为由规则级回调 mock 验证，15s 超时为真实 context 计时（实测 15.06s） |
| 对话 / LOOP 真实 Microsandbox VM 启动 | 未执行（属 FR-007/008） | 本期验证到冻结的 `waiting` 工作区记录、Run 快照与事件 |
| AC-23、AC-24 | 待验证（FR-006 联调） | 见 §6 |
| PR 状态 | 未核验 | 执行器无 `gh`，本节点未使用凭据；仅确认本地 HEAD `6d8c0082` |

## 9. 评审结论

**PASS（无阻断问题）。**

- 评审模式 `delegation`；范围 `b5bc9e8c..HEAD`（`6d8c0082`）；`total_files=6`、`reviewed_files=6`、`skipped_files=0`、`coverage_rate=100%`。
- 生产代码改动仅 3 个文件（+19/−4），与设计约定完全一致；**Critical 0 / High 0 / Medium 0 / Low 2**（均为测试断言加强建议，非产品缺陷）。
- 15 个 FR-005 测试本节点独立执行全部 PASS；RED 校验证明其中 9 个在未修复代码上确实失败；2 个独立探针实证 AC-14 越权拒绝与特权排除的生产行为正确。
- Docker/native 回归一致，`go build`、`go vet ./...` 通过，未新增探测调用、迁移、Store 方法、依赖或前端改动，底层 fail-closed 边界未被绕过。
- 建议 PR 作者采纳 L-1、L-2 两处测试加强（非合并前置条件）；AC-23/24 在 PR 描述中继续标记为待 FR-006 联调。

本节点未修改任何代码、未提交、未推送。
