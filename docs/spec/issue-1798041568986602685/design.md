## Context

动机见 `requirement.md`（FR-001-AC-01～AC-04）。本设计只决定"如何在 LoopForge 现有代码上落地 `microsandbox`"，并已逐项核对当前工作分支 `feature/requirement-1-20261224-0627` 的源码。

影响方案的现状：

- **驱动词表集中在一处，但分支散落多处。** 可保存驱动常量在 `internal/domain/assets.go:263-269`（`local` 不可保存，`seatbelt`/`bwrap` 是 native 的解析值）。`ValidateSandboxAssets`（`assets.go:212-239`）是保存时的驱动白名单；`ValidateResourceLimits`（`:191-208`）、`SupportsDependencyCache`（`:187-189`）、`ConversationSandboxDriver`（`:274-281`）都只认 `docker`。
- **`PutSandbox` 先归一化再校验。** `internal/repo/catalog.go:573-600` 调用 `normalizeSandboxProfile`（`:1246-1262`），后者对非 Docker 资产直接清掉 `Dockerfile`、`Privileged`、`DependencyCache`。如果只扩展 `ValidateSandboxAssets`，`privileged=true` 会被静默改成 `false` 后保存，违反 AC-01。
- **资产没有专用列。** `sandboxes` 表只有 `id/name/payload`（`internal/repo/models.go:219-225`），Dockerfile、环境变量、安全与资源字段全部在 JSON payload 内。`assistant_preferences.workspace_driver` 是 `varchar(16)`（`models.go:631`），`microsandbox` 12 字符可存。
- **Runner 只上报 native 能力。** `Runner.NativeSandboxAvailable`（`internal/domain/runner.go:354`）、`RunnerHeartbeat`（`:335-342`）、`runners.native_sandbox_available`（`models.go:550`）是现成的能力位模式，可照样新增。Runner 在线由注册/心跳置 `online`，`MarkOfflineRunners` 按 90 秒阈值扫为离线（`internal/httpapi/runners.go:85,164-180`，`internal/repo/runners.go:550-558`）。
- **多处把"非 Docker"当成 native。** `candidateSupportsSandbox`（`internal/engine/runner_auto_assign.go:126-135`）、`selectSOPSandbox` 的 `supported`（`internal/engine/sop_sandbox.go:62-67`）、预检（`internal/engine/run_preflight.go:220-230`）、对话候选（`internal/httpapi/assistant_workspace_open.go:89-96`）都是 Docker / 其余即 native 的二分。新增驱动若不改为显式三分，Microsandbox 会被当作 native 放行或被 native 探测误判。
- **对话沙箱切换已有事务与锁。** `PUT /api/assistant/sessions/:id/sandbox` → `sessionSandbox`（`internal/httpapi/assistant_sandbox.go:11-52`）→ `updateAssistantWorkspaceSettings`（`internal/repo/assistant_sandbox.go:58-81`），锁顺序 session → generation，拒绝共享会话、`RunID != ""` 的任务会话与 running generation。但 `sessionSandbox` 目前直接拒绝 `ProjectID == ""` 的个人对话。
- **授权候选已有统一入口。** `CatalogRepo.ConversationSandbox / ConversationSandboxes`（`internal/repo/conversation_sandbox.go:23-63`）实现"本项目或共享"规则，被对话、LOOP 选型与仓库首选共用。
- **自动选型分两条路径。** LOOP 走 `selectSOPSandboxForTargets`（`internal/engine/sop_sandbox.go:89-157`）：仓库首选优先且**强制**（不可用即报错，`:94-100`），否则取授权候选、按 `rank`（`:106-117`，`generic-docker` 恒在最前）排序后交给 Agent 选择，模型结果在 `:142-157` 复检。对话走 `conversationSandboxChoices`（`assistant_workspace_open.go:87-115`），只应用个人 `WorkspaceDriver` 倾向。工具链匹配完全交给模型，候选只暴露 ID/Name/Driver/Toolchain/Project（`sop_sandbox.go:33-39`）。
- **快照是浅拷贝。** `domain.RunnerSandbox`（`assets.go:244-255`）直接复用 `profile.Environment` 与 `Dockerfile.Files` 两个 map。当前因为 `Sandbox()` 每次重新 JSON 解码、Run 落库后即独立，所以没有暴露问题，但没有显式隔离。
- **定时任务没有沙箱字段。** `domain.ScheduleJob`（`internal/domain/sync.go:60-130`）与 `SharedScheduleVersion` 都没有 `sandboxProfileId`；AI 定时任务创建的 `assistantTask`（`internal/httpapi/assistant_schedule.go:126-133`）不带沙箱，LOOP 定时任务完全跟随流程设置。共享发布预览已有 `Type: "sandbox"` 的 blocker 类型（`internal/repo/shared_schedule_assets.go:265-280`），运行期也有 `validateSharedScheduleWorkflow` 的沙箱可见性校验（`internal/engine/shared_schedule_assets.go:14-34`）。
- **前端没有统一的驱动注册表。** `web/app/assets.js:356-364` 的 `sandboxDriverOption` 会把未知驱动折叠成 `docker`；`chatbot/src/SandboxPicker.jsx:7-49` 用 `SANDBOX_KINDS` 排序实现"分组"，目前只有 Docker/native 两类；`SelectMenu` 已支持 `option.section` 分组标题（`chatbot/src/ui.jsx:615-634`）但未被使用。根 `design.md:89` 规定顶栏沙箱图标语义（容器 = Docker，盾牌 = 系统轻量隔离）。

约束：遵守 `AGENTS.md`（不往 `Store` 加领域方法、handler 按领域归属、代码不做迁移与 seed、schema 变更写 `migrations/` 手动 SQL）。FR-002/003/004/005/006 的边界见 Non-Goals。

## Goals / Non-Goals

**Goals:**

- 新增规范驱动值 `microsandbox`：资产可创建、校验、保存、回显，强制非特权，配置结构与 Docker 同构，UI 显示 `Microsandbox`。
- AI 助手"倾向的沙箱"接受并回显 `microsandbox`，非法值被拒绝且不覆盖旧值。
- 对话（项目/个人）、LOOP、项目仓库首选、普通与共享定时任务都能显式选择获授权的 Microsandbox，并一致回显；失效、越权、锁定状态下的选择不被静默替换或降级。
- 自动选型在进入 Agent 匹配前，先按授权与"目标范围内在线且明确上报兼容"的机器过滤 Microsandbox；再依次应用仓库首选、个人倾向与工具链匹配；无信号时回退 `generic-docker`。
- 工作区与 LOOP 运行创建时冻结实际选中资产的完整配置（含嵌套 map 的独立深拷贝），历史运行不随源资产、下拉切换或流程修改漂移。
- Docker、native、`generic-docker` 兜底与既有失效引用错误语义保持不变。

**Non-Goals:**

- 不实现 Microsandbox 的实际执行：Runner 侧虚拟机创建、镜像构建导入（FR-005）、端口转发与工作区交互（FR-003/004）、虚拟机生命周期与快照恢复（FR-006）。
- 不实现详细就绪诊断、显式选择后的启动准入错误文案与排队（FR-002）；本设计只保证"不静默降级"与保守过滤。
- 不提供平台内置或全局默认 Microsandbox，不迁移既有 Docker/native 资产，不支持特权、Microsandbox Cloud、macOS/Windows 执行。
- 不更换前端技术栈，不新建 `/api/microsandboxes` 之类的平行接口，不引入新的执行机器授权模型。
- 不重构 `internal/runtime` 中与命令绑定、MCP、浏览器、Git 凭据相关的 Docker 字面量分支（它们属于执行阶段，Microsandbox 执行接入时处理）。

## Decisions

### D1. 单一规范值 + "Docker 同构配方"判定函数，不建平行模型

在 `internal/domain/assets.go` 增加 `SandboxDriverMicrosandbox = "microsandbox"`，并增加 `SandboxDockerRecipeDriver(driver string) bool`（Docker 与 Microsandbox 均为 true）。所有"该驱动是否携带 Dockerfile / 资源上限 / 安全选项"的判断改为调用该函数，而不是再比较一次 `== docker`。

- `ValidateSandboxAssets`：白名单加入 `microsandbox`；Dockerfile 必填、`ValidateManagedFiles`、`ValidateEnvironmentVariables` 对两种驱动同样生效；新增 `microsandbox && Privileged` → 明确参数错误。
- `ValidateResourceLimits`、`SupportsDependencyCache`：按 Docker 同构规则接受 Microsandbox（依赖缓存仍要求联网、非特权、根文件系统可写）。
- `ConversationSandboxDriver`、`RunnerSandboxSpec.UnmarshalJSON`（`runner.go:690`）接受 `microsandbox`，否则对话候选与历史快照反序列化会拒绝它。
- `SupportsIsolatedCommandGate` 保持仅 Docker：它依赖在 Docker 容器内跑 `--network none` 门禁，Microsandbox 没有对应实现。

资源"未设置"沿用 `int64 + omitempty`，`0` 即未设置，不伪造虚拟机规格；存储上限在执行环境不支持时的跳过属于 FR-002/005。

**备选**：新建 `MicrosandboxProfile` 与独立表/接口。会复制权限、共享、引用、快照与选型逻辑，且与需求"复用 Docker 配置分支"相悖，拒绝。

### D2. 校验前移到归一化之前，失败零写入

调整 `CatalogRepo.PutSandbox`（`internal/repo/catalog.go:573-600`）的顺序为：**对原始输入调用 `ValidateSandboxAssets` → `normalizeSandboxProfile` → 再次 `ValidateSandboxAssets`** → upsert。`normalizeSandboxProfile` 的"非 Docker 清配方"分支改为"非 Docker 同构驱动清配方"，Microsandbox 保留 Dockerfile、环境变量、安全与资源字段。

这样 `privileged=true` 在第一步即被拒绝并返回参数错误，不会出现"归一化改成 false 后保存成功"。整资产 `PUT` 没有部分更新路径，校验失败即原资产不变。

HTTP 层（`internal/httpapi/catalog.go:1025-1072` 的 `sandboxes` PUT）不改协议：继续直接解码 `domain.SandboxProfile`，`400` 文案沿用 `apperr` 参数错误。

### D3. 持久化只新增一列：Runner 的 Microsandbox 能力位

资产、流程、仓库、定时任务、共享版本都存 JSON payload，新增字段或取值不需要 DDL。唯一需要 DDL 的是 Runner 能力：

- `domain.Runner` 增加 `MicrosandboxAvailable bool`（JSON `microsandboxAvailable`），`RunnerHeartbeat` 同步增加；`runnerRow`、`runnerWriteValues`、`RunnerHeartbeat`、`runnerFromRow` 同步映射到 `runners.microsandbox_available`。
- `runnerRegister`（`httpapi/runners.go:847-882`）与 `runnerHeartbeat`（`:955-975`）接受可选字段，缺省为 `false`，不因旧 Runner 缺字段而拒绝请求。
- Runner daemon 在注册与心跳（`internal/runner/daemon.go:371,510`）上报 `runtime.MicrosandboxAvailable()`。
- 平台本机执行路径（无 Runner ID）：在 `internal/runtime` 新增只读探测 `MicrosandboxAvailable()`，与 `DockerReady()`/`NativeSandboxAvailable()` 同风格（带短缓存、只读、失败即 false）。**本需求只定义探测 seam 与"通过/不通过"语义，不在平台侧伪造 Runner 记录。**

兼容判断统一封装为 `Runner.SupportsMicrosandbox()`：`MicrosandboxAvailable && OS == linux && Status == online`。旧 Runner 不上报即 `false`。

迁移脚本 `migrations/057_runner_microsandbox_capability.sql`，沿用仓库现有的 `information_schema + PREPARE` 幂等风格，只加列、不回填、不改历史数据。

### D4. 显式选择统一经 `ConversationSandbox` 校验；个人对话只放行共享资产

所有显式入口保存时都走 `CatalogRepo.ConversationSandbox(projectID, id)`（`internal/repo/conversation_sandbox.go`），该函数已实现"本项目或共享"授权并拒绝无 Dockerfile 的 Docker。本设计补两点：

1. `validateConversationSandbox` 的驱动白名单加入 `microsandbox`。
2. `sessionSandbox`（`httpapi/assistant_sandbox.go:11-52`）放开 `ProjectID == ""` 的个人对话，但**额外要求 `profile.Shared == true`**。不能只依赖"私有资产 `ProjectID` 非空所以匹配不上"这一偶然事实。

会话切换继续经 `updateAssistantWorkspaceSettings` 的 session → generation 锁内复检；首发草稿与已有会话共用同一校验。显式 ID 不存在、已删除、越权或不是可保存驱动时，沿用现有 `400/403` 文案，**不替换为 `generic-docker`**。

前端：`web/app/repo_drawer.js:130` 的硬编码驱动白名单加入 `microsandbox`；失效首选仍渲染"已不可用 · <id>"选项（`:133`）。

### D5. 自动选型改为"硬过滤 → 场景偏好 → 兜底"三段，过滤在 Agent 之前

**第一段：候选硬过滤（新增，先于一切偏好）。** 对授权候选中的每个 Microsandbox，按执行路径判断是否保留：

| 路径 | 目标范围 | 保留条件 |
| --- | --- |
| 普通对话已绑定 Runner | 会话绑定的那一台 | `runner.SupportsMicrosandbox()` |
| 对话/LOOP 平台本机执行（`RunnerID == ""`） | 平台自身 | 本机执行已启用 且 `runtime.MicrosandboxAvailable()` 为 true |
| LOOP 固定 Runner | 该 Runner | `SupportsMicrosandbox()` |
| LOOP 自动分配目标池 | 当前获授权候选 Runner | 至少一台 `SupportsMicrosandbox()` |

未上报、离线、探测失败或状态未知一律排除。Docker 与 native 候选沿用既有过滤不变。

实现上把现有二分分支改为显式三分：`candidateSupportsSandbox`（`runner_auto_assign.go:126-135`）、`selectSOPSandbox` 的 `supported`（`sop_sandbox.go:62-67`）、`PreflightSOPDefinition`（`run_preflight.go:220-230`）、`conversationSandboxChoices`（`assistant_workspace_open.go:89-96`）。Microsandbox 分支**不得落入 native 探测**。

**第二段：场景偏好。**

- LOOP：`repositorySandboxPreference`（`sop_sandbox.go:161-174`）仍优先。把 `:94-100` 的单一硬错误拆成两类：
  - `ConversationSandbox` 返回错误（已删除、无权、非法驱动、特权）→ 保持现有错误语义，**不是**兼容回退。
  - 资产有效且获授权，但 Microsandbox 因第一段被过滤 → 从其余候选继续选择，并在选型来源中记录"仓库首选 <id> 不兼容当前执行机器，已回退"。该原因进入 `RunEventSandboxSelected` 事件文案与指标标签，只含 ID、driver、原因。
- 普通对话：`conversationSandboxChoices` 现有的 `WorkspaceDriver` 排序改为按真实驱动匹配（`conversationSandboxKind` 不再把 Microsandbox 折叠成 native）。个人倾向只在候选已通过硬过滤后参与排序。

**第三段：兜底与结果复检。** `rank` 保持 `generic-docker` 优先，无仓库首选、无个人倾向、无工具链命中时 Agent 返回空或无效即落到 `generic-docker`。模型返回值继续经 `:142-157` 复检，并在复检中重新执行第一段的兼容判断（防止选择与创建之间机器离线）。

"隐藏选择器"与显式选择"由 Agent 选择"调用同一入口：前者只是不渲染 `SandboxPicker`，不调用 `selectSandbox`，不会清空会话已有选择。

**备选**：只在选型 prompt 里提醒模型避开不兼容资产。模型输出不是安全边界，也无法保证"匹配前剔除"，拒绝。

### D6. 快照深拷贝，历史读取只认快照

`domain.RunnerSandbox` 改为对 `Environment` 与 `Dockerfile.Files` 做 map 拷贝后再放入 `RunnerSandboxSpec` / `DockerfileDefinition`，并保留现有"清空 `Description`、`Profile.Dockerfile` 置空"的处理。今后在 `SandboxProfile` 上新增嵌套字段时，必须同步在该函数中拷贝（在函数注释中写明）。

冻结时机不变：`run_start.go:212` 解析 → `:230-232` 写入实际 `SandboxProfileID` → `:264` 写入 `SandboxSnapshot`，与 Run 同一次持久化。对话工作区经 `StartConversationWorkspace`（`internal/engine/chat_workspace.go:13-30`）走同一 `startWorkflowDefinition`。历史读取已优先使用 `workspaceSandboxProfile`（`workspace_preparation.go:15-33`）与 `WorkflowSnapshot.SandboxSnapshot`，不重新加载源资产，本需求不改这条读取路径，只补测试证明。

### D7. 定时任务增加可空 `sandboxProfileId`，并纳入共享版本资产图

在 `domain.ScheduleJob` 与 `SharedScheduleVersion` 增加 `SandboxProfileID string \`json:"sandboxProfileId,omitempty"\``。

- 保存校验：非空时 `ConversationSandbox(job.ProjectID, id)` 必须成功；空值保持旧行为。
- AI 定时任务：`runScheduleJobPromptResult`（`assistant_schedule.go:87-160`）把 `SandboxProfileID` 复制到 `assistantTask`，由任务创建的 Studio 会话以该固定选择创建（与 `assistant_session.go:495-505`"只有新会话可携带选择"一致）。
- LOOP 定时任务：`dispatchScheduledRun`（`httpapi/schedule.go:481-482`）把覆盖值放入 `dispatchRequest`，引擎在 `run_start.go:196-208` 的分支之前应用：有覆盖值则按固定选择处理（跳过仓库首选与 Agent 选型），之后仍走统一 `resolveSandbox` 与快照冻结。
- 共享发布：`PreviewSharedSchedulePublish`（`shared_schedule_assets.go:134-325`）对直接沙箱引用增加检查——资产必须已共享，否则追加现有 `Type: "sandbox"` blocker；`sharedScheduleAssets`（`:17-31`）把 `{Type:"sandbox", ID, ProjectID}` 固化进版本 `Assets`，`ValidateSharedScheduleAssets` 复算比对。订阅时 `bindSharedSchedule`（`httpapi/shared_schedules.go:228-284`）复制版本中的 `SandboxProfileID`，不读源任务后续修改。运行期 `validateScheduledAssets` 扩展为校验 `sandbox` 类型资产的可见性。

**备选**：不建字段，让用户改关联 LOOP。无法覆盖 AI 定时任务，也满足不了"订阅固定版本回显同一引用"，拒绝。

### D8. 前端：一个驱动展示映射，两个前端各自接入

- `web/app/assets.js`：`sandboxDriverOption` 增加对 `microsandbox` 的识别（不再折叠为 docker）；`sandboxDriverLabel` 返回 `Microsandbox`；隔离方式下拉增加选项；`[data-sandbox-drivers]` 卡片改为 `"docker microsandbox"` 共用；特权开关单独包在 `data-sandbox-drivers="docker"` 容器内，切到 Microsandbox 时隐藏并清除；新增 Microsandbox 说明卡（KVM、Linux、不降级）；`saveAsset` 的 `if(driver==='docker')` 改为同构判定并强制 `privileged:false`，Dockerfile 为空时聚焦字段。
- `web/app/assistant-settings.js:5` 的 `ASSISTANT_WORKSPACE_DRIVERS` 增加 `['microsandbox','Microsandbox']`；保存后沿用 `:875` 的 `postMessage` 通知工作台。
- `web/app/flows.js:6-26`、`sops.js:108-117`：LOOP 固定/自动语义不变，仅扩展驱动识别与运行条件徽标。
- `web/app/sync-schedule.js`：定时任务表单新增"运行沙箱"下拉（首项空 = 跟随原有行为），`fillScheduleJobForm` 回显；共享订阅只读展示版本中引用。
- `chatbot/src/SandboxPicker.jsx`：`SANDBOX_KINDS` 改为 `["microsandbox","docker","native"]`，`conversationSandboxOptions` 用 `SelectMenu` 的 `option.section` 输出分组标题；首项固定"由 Agent 选择"；`sandboxDriverPresentation` 为 Microsandbox 返回独立的轻量虚拟机图标（在 `harness-icon-definitions.json` 中新增，不复用 `sandbox-container`/`sandbox-shield`）。`ExecutionMachinePicker.jsx:57-79` 顶栏自动跟随。
- `web/i18n-en.js` 补齐新增中文文案的英文条目。
- `docs/api/openapi.yaml:5612` 的 driver 枚举加入 `microsandbox`，并补充 privileged 与 Dockerfile 约束说明。

## Risks / Trade-offs

| 风险 / 权衡 | 处置 |
| --- | --- |
| 漏改某处"非 Docker 即 native"分支，导致 Microsandbox 被当作 native 放行或误拒 | 领域层提供 `SandboxDockerRecipeDriver` 与显式驱动比较；对 `internal/engine`、`internal/httpapi` 中 4 处兼容分支集中修改并在 `实施与验证约束` 中列出必测矩阵。执行阶段（`internal/runtime` 命令绑定、MCP、浏览器等）的字面量分支明确不在本次范围，Microsandbox 执行 ctor 缺失时 `createDriverSandbox` 返回 `unsupported driver` 错误而非降级，符合"不静默降级"。 |
| Runner 能力位陈旧（心跳丢失、离线未扫）导致误纳候选 | 兼容判断同时要求 `Status == online` 与明确上报；90 秒离线扫描沿用；模型返回后再次复检。详细原因展示留给 FR-002。 |
| 把个人对话开放给沙箱选择后，可能引用项目私有资产 | `sessionSandbox` 对 `ProjectID == ""` 显式要求 `profile.Shared`，不依赖 ID 匹配的偶然性。 |
| 仓库首选"不兼容可回退"与"失效引用不替换"边界混淆 | 只在 `ConversationSandbox` 成功、但 Microsandbox 被机器兼容过滤掉时回退并记录原因；任何引用错误保持原错误。显式选择永不回退。 |
| 深拷贝增加少量分配 | 只在运行/工作区创建时执行一次，换取快照与源资产的严格隔离。 |
| 定时任务新增字段改变旧任务行为 | 字段 `omitempty`，空值路径与现状完全一致；旧共享版本无该字段时订阅与执行不受影响。 |
| 新增 `runners` 列的发布顺序 | 先执行 057 迁移再部署新平台与 Runner；旧平台忽略新列，旧 Runner 不上报能力不会被自动选中。回滚不删列。 |
| 共享定时任务引用未共享 Microsandbox 导致发布失败 | 沿用现有 blocker 预览机制，在发布前提示用户先共享资产。 |
| 敏感环境变量随完整快照扩散 | 快照访问沿用 Run 权限；Agent 候选、日志、指标与事件只输出 ID/driver/原因。 |

## Stack 实现方案

### DDD 建模

#### 限界上下文与模型归属

```mermaid
flowchart LR
  subgraph catalog[资产与配置上下文]
    Sandbox[SandboxProfile]
    Workflow[WorkflowDefinition]
    Repository[Repository]
    Schedule[ScheduleJob / SharedScheduleVersion]
    Workflow -->|固定引用或自动语义| Sandbox
    Repository -->|preferredSandboxId| Sandbox
    Schedule -->|sandboxProfileId 可空| Sandbox
  end
  subgraph assistant[对话与偏好上下文]
    Pref[AssistantPreferences]
    Session[AssistantSession]
    Pref -->|workspaceDriver 倾向| Session
    Session -->|sandboxProfileId 后续选择| Sandbox
  end
  subgraph runs[运行与工作区上下文]
    Run[Run]
    Snapshot[RunnerSandboxSpec 冻结快照]
    Run -->|来源流程| Workflow
    Run -->|创建时实际选择| Sandbox
    Run -->|不可变深拷贝| Snapshot
  end
  subgraph runners[执行机器上下文]
    Runner[Runner]
  end
  Session -->|创建工作区| Run
  Schedule -->|触发| Run
  Runner -->|在线且 microsandboxAvailable 过滤| Session
  Runner -->|目标范围兼容过滤| Run
```

| 上下文 | 拥有的概念与数据 | 对外提供的能力 | 依赖的上下文 |
| --- | --- | --- | --- |
| 资产与配置 | `SandboxProfile`、`WorkflowDefinition`、`Repository`、`ScheduleJob`、`SharedScheduleVersion` | 资产 CRUD 与校验、授权候选查询、引用校验、配置读写、共享发布/订阅 | 身份与项目授权；不依赖运行上下文 |
| 对话与偏好 | `AssistantSession`、`AssistantPreferences`、生成状态 | 偏好保存、会话显式切换、对话候选生成、工作区打开编排 | 资产与配置；执行机器（只读兼容判断） |
| 运行与工作区 | `Run`、`WorkflowSnapshot`、`RunnerSandboxSpec` | 实际选择解析、完整冻结、历史绑定 | 资产与配置；执行机器（只读兼容判断） |
| 执行机器 | `Runner`、心跳能力位 | 注册/心跳上报、`SupportsMicrosandbox` 判定 | 无（详细诊断由 FR-002 扩展） |

#### 领域模型与不变量

| 领域元素 | 类型 | 职责 | 关键属性 | 关键不变量 |
| --- | --- | --- | --- | --- |
| `SandboxProfile` | 聚合根 | 定义可授权、可引用的运行环境 | `ID`、`ProjectID`、`Shared`、`Driver`、`Toolchain`、`Dockerfile`、`Environment`、`Privileged`、`ReadOnlyRootFS`、`DependencyCache`、`NetworkDisabled`、`CPUMillicores/MemoryMiB/StorageMiB` | `driver=microsandbox` 时 `Dockerfile.Content` 非空白、`Privileged=false`、构建上下文路径合法；资源 `0` 表示未设置；平台不自动创建 Microsandbox |
| `SandboxDockerfile` | 值对象 | 内嵌构建配方与上下文 | `Content`、`Files` | `Content` 非空白；`Files` 键为受管相对路径 |
| `AssistantPreferences` | 实体 | 个人对话倾向 | `UserID`、`WorkspaceDriver` | `WorkspaceDriver ∈ {"", docker, native, microsandbox}`；不覆盖显式或任务锁定选择 |
| `AssistantSession` | 聚合根 | 对话及其后续工作区选择 | `ProjectID`、`Shared`、`RunID`、`SandboxProfileID`、生成状态 | 共享会话与 `RunID != ""` 不可切换；running generation 不可切换；`ProjectID == ""` 时只能引用 `Shared` 资产 |
| `WorkflowDefinition` | 聚合根 | LOOP 固定/自动运行环境 | `SandboxProfileID`、`AutoSelectSandbox`、`SandboxSnapshot` | 自动模式 `SandboxProfileID` 为空；固定 ID 必须存在；`SandboxSnapshot` 仅出现在 Run 的快照中且创建后不变 |
| `Repository` | 实体 | 仓库首选沙箱 | `ProjectID`、`PreferredSandboxID` | 首选须为本项目或共享的非特权资产；失效时不被静默改写 |
| `ScheduleJob` / `SharedScheduleVersion` | 聚合根 / 不可变版本 | 定时任务的可选显式沙箱 | `ProjectID`、`SandboxProfileID`、`Assets`、`References` | 空值 = 旧行为；非空须获授权；已发布版本的引用不随源任务改变 |
| `Run` | 聚合根 | 工作区或 LOOP 运行 | `WorkflowSnapshot`、`SandboxID` | `SandboxID` 是运行实例 ID，不等于资产 ID；快照内容创建后不被源资产或流程回写 |
| `RunnerSandboxSpec` | 值对象 | 冻结的实际执行配置 | `Profile`、`Dockerfile`、`Requirements` | 嵌套 map 与源资产及彼此不共享；拒绝 `local` 与未知驱动 |
| `Runner` | 实体 | 执行机器及其能力 | `Status`、`OS`、`MicrosandboxAvailable`、`RunnerVersion` | 只有 `online` + `linux` + 明确上报才视为支持 Microsandbox |

#### 应用用例与事务边界

| 命令 | 执行顺序 | 事务边界 | 失败结果 |
| --- | --- | --- | --- |
| 保存 Microsandbox 资产（`PUT /api/sandboxes`） | 认证与维护权限 → 解码 → `ValidateSandboxAssets(原始输入)` → `normalizeSandboxProfile` → 复检 → upsert | 单次 `sandboxes` 行 upsert；所有校验先于写入 | `400` 空白 Dockerfile / 越界路径 / `privileged=true` / 非法资源或环境变量；`403/404` 权限与可见性；原资产不变 |
| 保存助手偏好（`PUT /api/assistant/preferences`） | 认证 → `ValidAssistantWorkspaceDriver` → 其余偏好校验 → upsert → 前端通知工作台 | 单用户偏好行原子更新 | `400` 非法驱动；旧值保留 |
| 切换对话沙箱（`PUT /api/assistant/sessions/:id/sandbox`） | 会话可见性 → `ConversationSandbox`（个人对话要求 `Shared`）→ 事务内锁 session → 拒绝共享/任务会话 → 锁 generation → 拒绝 running → 更新 `SandboxProfileID` | 仅会话设置；不写任何 Run | `400/403` 引用非法或越权；`409` 任务/共享/生成中；历史工作区快照不变 |
| 保存 LOOP / 仓库 / 定时任务引用 | 领域编辑权限 → 引用校验 → 保存 | 各自单行写入 | 沿用现有 `400/403/404`；不替换为其他资产 |
| 对话自动选型并创建工作区 | 读取会话与偏好 → `ConversationSandboxes` → 绑定 Runner 兼容硬过滤 → 倾向排序 / 模型选择 → 复检 → `RunnerSandbox` 深拷贝 → 创建 Run 与快照 | 实际选择、`SandboxSnapshot` 与工作区 Run 一次创建 | 无兼容 Microsandbox 时不进入候选；无候选沿用现有错误；不先选后降级 |
| LOOP 自动选型并创建运行 | 读取流程与仓库 → 授权候选 → 目标范围硬过滤 → 仓库首选（有效则用；仅不兼容则回退并记录）→ Agent 选择 → 复检 → 冻结 → 创建 Run | 实际选择与 Run 原子创建 | 引用错误沿用现有文案；准入与排队归 FR-002 |
| 发布 / 订阅共享定时任务 | 校验直接沙箱引用已共享 → 预览 blocker → 固化版本 `Assets` / 复制到订阅 Job | 沿用现有发布事务与版本冲突控制 | 未共享资产阻止发布或订阅；订阅不读源任务未发布修改 |

#### 分层与代码落点

| 层 | 本次职责 | 代码位置 |
| --- | --- | --- |
| Adapter | 资产/偏好/会话/流程/仓库/定时任务 HTTP 入口的字段透传与错误映射；Runner 注册与心跳能力位；两套前端 | `internal/httpapi/{catalog,assistant_preferences,assistant_sandbox,schedule,assistant_schedule,shared_schedules,runners}.go`；`web/app/{assets,assistant-settings,flows,sops,repo_drawer,sync-schedule,shared-schedules}.js`；`chatbot/src/{SandboxPicker,ExecutionMachinePicker}.jsx`、`chatbot/src/ui.jsx` |
| Application | 对话与 LOOP 自动选型的硬过滤与偏好应用、定时任务覆盖传递、切换与快照创建编排 | `internal/httpapi/{assistant_workspace_open,assistant_schedule,schedule}.go`；`internal/engine/{sop_sandbox,runner_auto_assign,run_preflight,run_start}.go` |
| Domain | 驱动词表与同构判定、资产/偏好/引用不变量、Runner 兼容判断、快照深拷贝、定时任务字段 | `internal/domain/{assets,assistant_preferences,runner,workflow,project,sync,shared_schedule}.go` |
| Infrastructure | JSON payload 持久化与归一化顺序、Runner 能力列、daemon 上报、本机探测、手动迁移 | `internal/repo/{catalog,conversation_sandbox,assistant_sandbox,assistant_preferences,runners,models,shared_schedules,shared_schedule_assets}.go`；`internal/runner/daemon.go`；`internal/runtime`（新增 `MicrosandboxAvailable`）；`migrations/057_runner_microsandbox_capability.sql` |

### 数据库表结构

除 `runners` 新增一列外，其余变更均在既有 JSON payload 内，无 DDL。方言沿用项目现有 MySQL 迁移风格。

| 表 | 字段 | 类型 | 主外键、空值与默认值 | 唯一约束、索引或关联 |
| --- | --- | --- | --- | --- |
| `runners` | `microsandbox_available` | BOOLEAN | **新增**；NOT NULL；DEFAULT FALSE；无外键 | 无新增索引；与 `Runner.MicrosandboxAvailable`、心跳 `microsandboxAvailable` 映射 |
| `sandboxes` | `payload` | JSON | 既有列；新增取值 `driver:"microsandbox"`、`privileged:false`；Dockerfile/环境变量/安全/资源字段按既有 `omitempty` | 主键 `id` 不变；无新增索引 |
| `assistant_preferences` | `workspace_driver` | VARCHAR(16) | 既有列；NOT NULL DEFAULT `''`；可保存 `microsandbox` | 主键 `user_id` 不变 |
| `workflows` | `payload` | JSON | 既有列；`sandboxProfileId` 可指向 Microsandbox | 无变更 |
| `repositories` | `payload` | JSON | 既有列；`preferredSandboxId` 可指向 Microsandbox | 无变更 |
| `schedule_jobs` | `payload` | JSON | 既有列；**新增可选** `sandboxProfileId`（`omitempty`，旧行无此键） | 主键与既有索引不变 |
| `shared_schedule_versions` | `payload` | JSON | 既有列；新增可选 `sandboxProfileId`；`assets` 中可含 `{type:"sandbox"}` | 既有 `(shared_task_id, version)` 唯一索引不变 |
| `runs` | `snapshot` | JSON | 既有列；`WorkflowSnapshot.SandboxSnapshot` 保存完整 Microsandbox 配置 | 与 `sandbox_id`（运行实例 ID）严格区分，无外键 |

**迁移 `057_runner_microsandbox_capability.sql`**：使用 `information_schema.COLUMNS` 判断 `runners` 表存在且列缺失时，通过 `PREPARE/EXECUTE` 执行 `ALTER TABLE runners ADD COLUMN microsandbox_available BOOLEAN NOT NULL DEFAULT FALSE`。不回填、不更新任何既有行。SQLite 测试库由既有 gorm AutoMigrate 增量建列。

- **兼容窗口**：先执行迁移再部署新平台；旧平台忽略新列。新平台在缺列环境依赖 AutoMigrate 补列，但正式升级按发布说明执行 SQL。
- **校验**：升级后 `SHOW COLUMNS FROM runners LIKE 'microsandbox_available'` 存在；所有旧行值为 `0`。
- **回滚**：回滚二进制即可，不删列、不改数据。旧二进制无法识别 `driver=microsandbox` 资产，回滚前应确认尚未创建此类资产。

### Module interface 与集成契约

| Interface 或方法 | 调用方与实现方 | 输入、输出与不变量 | 错误与兼容语义 | 实现位置 |
| --- | --- | --- | --- | --- |
| `SandboxDockerRecipeDriver(driver) bool`（新增） | 校验、归一化、候选过滤 → domain | `docker`/`microsandbox` 为 true | 纯函数 | `internal/domain/assets.go` |
| `ValidateSandboxAssets(v)` | `PutSandbox`、HTTP 测试 → domain | 接受 `microsandbox`；要求非空白 Dockerfile、合法上下文与环境变量；`microsandbox && Privileged` 报错 | 返回 `error`；Docker/native 文案不变 | `internal/domain/assets.go:212-239` |
| `CatalogRepo.PutSandbox(v)` | catalog handler → CatalogRepo | 先校验原始输入，再归一化，再复检，最后 upsert | 任一步失败不写入 | `internal/repo/catalog.go:573-600, 1246-1262` |
| `CatalogRepo.ConversationSandbox / ConversationSandboxes` | 对话、LOOP、仓库首选、定时任务 → CatalogRepo | `projectID` 可空；返回本项目或共享资产；接受 `microsandbox` | 不存在/无权/非法驱动返回错误；不替换 ID | `internal/repo/conversation_sandbox.go:23-63` |
| `ValidAssistantWorkspaceDriver(d)` | 偏好 handler → domain | 接受 `""`、`docker`、`native`、`microsandbox` | 非法值 `400` | `internal/domain/assistant_preferences.go:115-121` |
| `Runner.SupportsMicrosandbox()`（新增） | engine、assistant 候选过滤 → domain | `MicrosandboxAvailable && OS=="linux" && Status==online` | 旧 Runner 恒 false | `internal/domain/runner.go` |
| `runtime.MicrosandboxAvailable() bool`（新增） | 平台本机路径候选过滤 → runtime | 只读探测，短缓存；失败或未知为 false | 不写任何状态 | `internal/runtime`（新文件） |
| Runner 注册/心跳 `microsandboxAvailable` | daemon → `runnersHandlers` → `RunnersRepo` | 可选布尔；持久化到 `microsandbox_available` | 缺省 false；不拒绝旧 Runner 心跳 | `internal/runner/daemon.go:371,510`、`internal/httpapi/runners.go:822-975`、`internal/repo/runners.go:193-246,423-476` |
| `selectSOPSandbox(ForTargets)` | `run_start` → Engine | 候选已按目标范围过滤；仓库首选仅在不兼容时回退并返回原因 | 引用错误沿用；模型结果复检 | `internal/engine/sop_sandbox.go:41-157` |
| `conversationSandboxChoices(s)` | 工作区打开 → `assistantHandlers` | 过滤后的候选与倾向 ID | 不兼容 Microsandbox 不出现 | `internal/httpapi/assistant_workspace_open.go:75-115` |
| `domain.RunnerSandbox(profile)` | 工作区/运行创建 → domain | 返回 `*RunnerSandboxSpec`，嵌套 map 独立 | 输入必须已通过校验 | `internal/domain/assets.go:244-255` |
| `ScheduleJob.SandboxProfileID` / `SharedScheduleVersion.SandboxProfileID` | 表单/API → 调度执行准备 | 空为旧行为；非空为已授权显式覆盖 | 旧 JSON 无字段兼容 | `internal/domain/{sync,shared_schedule}.go`、`internal/httpapi/{schedule,assistant_schedule,shared_schedules}.go` |

测试替身：Go 侧用内存 Engine 配置与 `repo.OpenTest`，Runner 兼容矩阵通过构造 `domain.Runner` 覆盖，不需要真实 Runner；前端用现有 fake DOM 与 Vitest。无需 KVM 或镜像构建即可验证 FR-001 契约。

### HTTP Interface 与功能契约

接口前缀 `/api`，沿用现有 JSON 请求/响应、会话 Cookie 认证、CSRF 校验、`apperr` 错误结构与缓存中间件，不新增匿名例外。页面路由：`web/` 承载 `#/sandboxes`、`#/assistant`、`#/flow/:id`、`#/projects/:id`、`#/aiSchedules`；`chatbot/` 承载项目与个人对话。下表路径均相对 `/api`。

共用规则：资产详情中的 Dockerfile/环境变量继续按既有维护/查看权限返回；Agent 候选只含 `id`、`name`、`driver`、`toolchain`、是否本项目；Runner 响应经 `PublicRunner` 排除凭据；任何错误、日志、指标与事件不回显 Dockerfile 内容或环境变量值。

| 方法与路径 | 访问 | 输入 → 成功结果 | 主要失败 |
| --- | --- | --- | --- |
| `GET /sandboxes` | 已认证；`?projectId=` 沿用项目/共享过滤 | 可选 `projectId` → `200` 列表，包含获授权的 `driver=microsandbox` 资产 | `401/403` 沿用认证与项目范围 |
| `PUT /sandboxes` | 既有 `assetWriteGuard` 维护权限；共享资产只读 | 完整 `SandboxProfile` → `200` 创建或更新非特权 Microsandbox，回显全部配置 | `400` Dockerfile 空白 / 上下文路径非法 / `privileged=true` / 资源或环境变量非法；`403` 无维护权限；失败时原资产不变 |
| `DELETE /sandboxes?id=` | 既有维护权限 | 删除未被引用的自建 Microsandbox → `204` | 默认资产、共享资产或被 LOOP 引用时沿用现有拒绝 |
| `GET /assistant/preferences`、`PUT /assistant/preferences` | 当前登录用户 | `workspaceDriver:"microsandbox"` → `200` 保存并回显 | `400` 非法驱动，旧偏好保留 |
| `PUT /assistant/sessions/:id/sandbox` | 会话所有者；普通项目会话或个人非共享会话 | `{sandboxProfileId}` 或空（自动）→ `200` 更新后的会话；个人对话仅接受共享资产 | `400/403` 引用非法、越权或私有；`409` 任务/共享会话或生成中 |
| `PUT /workflows` | 既有 LOOP 编辑权限 | 固定 `sandboxProfileId` 或 `autoSelectSandbox:true` + 空 ID → `200` | `400/403/404` 非法或越权引用 |
| `POST /repositories`、`PUT /repositories` | 既有仓库管理权限 | 可选 `preferredSandboxId` → `200` 回显；省略时保留旧值 | `400` 非本项目/共享或特权沙箱 |
| `POST /schedule-jobs`、`PUT /schedule-jobs` | 既有定时任务编辑权限 | 可选 `sandboxProfileId` → `200` 回显；空值走旧行为 | `400/403` 非法或越权资产 |
| `GET /schedule-jobs/:id/publish-preview`、`POST /schedule-jobs/:id/publish` | 既有发布权限 | 直接引用的 Microsandbox 已共享 → 预览无 blocker、发布成功并在版本 `assets` 中固化 | 未共享资产 → 预览列出 `sandbox` blocker，发布被拒绝 |
| `POST /schedule-jobs`（共享订阅） | 既有订阅权限 | 订阅固定版本 → 新 Job 复制版本中的 `sandboxProfileId` | 资产在目标项目不可见时沿用现有引用错误 |
| `POST /runners/register`、`POST /runners/heartbeat` | 既有 Runner 会话认证 | 可选 `microsandboxAvailable` → 持久化 | 缺字段视为 false，不返回错误 |

同步更新 `docs/api/openapi.yaml` 的 `SandboxProfile.driver` 枚举与说明。

### 设计模式与代码落点

| 模式 | 解决的实现问题 | 参与角色与代码落点 | 验证方式 |
| --- | --- | --- | --- |
| 策略分支（按驱动显式分派） | Docker 与 Microsandbox 配置同构但特权规则与机器能力不同，避免复制表单/校验，也避免"非 Docker 即 native"的隐式分支 | `SandboxDockerRecipeDriver`、`ValidateSandboxAssets`、`normalizeSandboxProfile`、`candidateSupportsSandbox`、`selectSOPSandbox.supported`、`PreflightSOPDefinition`、`conversationSandboxChoices`、`web/app/assets.js` 的 `saveAsset` | 领域单测覆盖三种驱动的接受/拒绝矩阵；engine 单测证明不兼容 Microsandbox 不进入候选 |
| 端口与适配器（窄能力读模型） | 自动选型只需要"是否兼容"一个布尔，不应依赖 Runner 详细探测或调度 | `Runner.SupportsMicrosandbox`、`runtime.MicrosandboxAvailable`；engine/assistant 通过 domain 与 runtime 包调用 | 用构造的 `domain.Runner` 与注入的探测函数覆盖在线/离线/未上报/不兼容矩阵 |
| 不可变值快照（深拷贝） | 防止源资产、下拉切换或流程编辑通过共享 map 污染历史运行 | `domain.RunnerSandbox`、`run_start.go:264` 冻结、`workspaceSandboxProfile` 读取 | 单测在创建快照后修改源 `Environment` 与 `Dockerfile.Files`，断言快照逐字段不变 |
| 共用展示映射 | 多入口需要一致的名称、图标与分组顺序 | `sandboxDriverPresentation`（chatbot）、`sandboxDriverOption/Label`（web） | 组件测试核对分组顺序、首项、图标与禁用项 |

### 运行与发布实现

- **权限与安全**：资产写入、引用保存、会话切换、发布与订阅全部在服务端授权；`privileged=true` 与会话锁定校验不可通过隐藏控件绕过。共享资产的 Dockerfile 与环境变量不突破既有访问控制。
- **并发与幂等**：会话切换沿用 session → generation `FOR UPDATE` 锁顺序并在锁内复检；实际选择与 `SandboxSnapshot` 随 Run 一次持久化，不存在部分更新。整资产 `PUT` 与共享发布沿用现有语义，不新增启动自愈逻辑。
- **超时与重试**：兼容过滤为本地只读判断，不发起网络请求、不等待机器；LOOP Agent 选择器保留现有 15 秒单次超时与失败兜底。
- **能力采集**：daemon 在注册与每次心跳（默认 30 秒）上报 `microsandboxAvailable`；平台本机路径在候选生成时调用 `runtime.MicrosandboxAvailable()`。
- **配置与部署**：无新增配置项。发布顺序：执行 `migrations/057` → 部署平台 → 部署上报能力的 Runner → 开放资产创建。前端需重新构建并由 Go 服务嵌入。
- **回滚**：回滚二进制，不删列、不改数据；回滚前确认未创建 `microsandbox` 资产。
- **日志与指标**：沿用现有请求日志；选型事件记录资产 ID、driver、来源与回退原因（"仓库首选不兼容后回退"），不记录 Dockerfile 或环境变量。

### 实施与验证约束

1. **顺序依赖**：先改 `internal/domain`（驱动常量、同构判定、校验、偏好白名单、Runner 判断、快照深拷贝、定时任务字段）与 `internal/repo`（`PutSandbox` 顺序、`normalizeSandboxProfile`、`validateConversationSandbox`、Runner 列映射、共享资产图），再改 engine/httpapi 的候选与分支，最后接两套前端。`runners.microsandbox_available` 列与心跳字段是自动选型过滤的前置依赖。
2. **候选过滤 seam**：engine 与 assistant 的候选生成需接受可注入的兼容判断（Runner 对象或探测函数），测试必须断言"不兼容 Microsandbox 从未出现在交给 Agent 的候选列表中"，而不是"选中后报错"。
3. **兼容矩阵（对话与 LOOP 各一遍）**：Runner 在线且上报兼容 / 在线未上报 / 在线上报 false / 离线 / 非 Linux；平台本机路径探测 true / false / 未启用。
4. **仓库首选三分**：有效且兼容 → 选用并记录"命中仓库首选"；有效仅不兼容 → 回退并记录原因，不改仓库配置；`ConversationSandbox` 失败 → 原错误文案。
5. **显式不降级**：会话、LOOP、仓库首选、定时任务中显式 Microsandbox 在机器不兼容时保存成功、引用保留，运行准备阶段返回错误而非改选。
6. **权限矩阵**：项目维护者、仅使用者、共享只读、个人无项目对话、无权用户；状态矩阵：任务会话、共享会话、生成中、空闲。全部通过直接调用 HTTP 接口验证，不依赖前端禁用。
7. **快照测试**：创建快照后修改源资产 `Environment` 与 `Dockerfile.Files`（增、删、改），断言既有快照逐字段不变且两个快照之间不共享 map；工作区与 LOOP Run 各一组。
8. **定时任务**：旧记录无 `sandboxProfileId` → 行为不变；显式保存与回显；AI 任务创建的会话携带固定选择；LOOP 任务覆盖跳过自动选型；发布预览 blocker；订阅复制版本引用且不受源任务后续修改影响。
9. **验证命令**：受影响 Go 包的 `go test ./...`（含 `internal/domain`、`internal/repo`、`internal/engine`、`internal/httpapi`、`internal/runtime`）；`npm --prefix webtest test`；`npm --prefix chatbot test`；`npm --prefix chatbot run build`；`make build`；`make test-mysql` 验证 057 迁移幂等。无法执行的命令须如实记录。
10. **通过条件**：FR-001-AC-01～AC-04 的每个场景都有可重复的自动化证据；Docker、native、`generic-docker` 兜底与失效引用的既有测试全部通过。真实 KVM 启动、镜像构建、排队与虚拟机生命周期不在本次验收内。
