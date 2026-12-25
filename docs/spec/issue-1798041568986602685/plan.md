# FR-001 配置与选择沙箱 — 开发计划

依据：`docs/spec/requirement.md`（FR-001-AC-01～AC-04）、`docs/spec/design.md`（D1～D8）、人工批准决定。所有代码改动落在 `LoopForge/`（分支 `feature/requirement-1-20261224-0627`），遵守 `LoopForge/AGENTS.md`（不在 `Store` 加领域方法、handler 按领域归属、schema 变更只写 `migrations/` 手动 SQL、代码不做迁移与 seed）。任务按依赖顺序排列：领域层 → 持久化与迁移 → 引擎与接口 → Runner 能力上报 → 两套前端 → 文档 → 验证。

## 1. 领域层：驱动词表与 Docker 同构判定（D1）

- [x] 1.1 在 `internal/domain/assets.go:263-269` 新增常量 `SandboxDriverMicrosandbox = "microsandbox"`；新增纯函数 `SandboxDockerRecipeDriver(driver string) bool`（`docker` 与 `microsandbox` 返回 true），并在函数注释写明"判断驱动是否携带 Dockerfile / 资源上限 / 安全选项时必须调用本函数，不得再写 `== SandboxDriverDocker`"。
- [x] 1.2 修改 `ValidateSandboxAssets`（`assets.go:212-239`）：驱动白名单加入 `microsandbox`；原 `docker := ... == SandboxDriverDocker` 分支改为 `SandboxDockerRecipeDriver`，使 Dockerfile 必填、`ValidateManagedFiles`、`ValidateEnvironmentVariables` 对 Microsandbox 同样生效；新增 `microsandbox && Privileged` → 明确参数错误（中英文文案经 `lang.Text`，与现有文案风格一致）。
- [x] 1.3 修改 `ValidateResourceLimits`（`assets.go:191-208`）与 `SupportsDependencyCache`（`:187-189`）按 `SandboxDockerRecipeDriver` 接受 Microsandbox（依赖缓存仍要求联网、非特权、根文件系统可写）；`SupportsIsolatedCommandGate`（`:184`）保持仅 Docker。
- [x] 1.4 修改 `ConversationSandboxDriver`（`assets.go:274-281`）与 `RunnerSandboxSpec.UnmarshalJSON`（`internal/domain/runner.go:690`）接受 `microsandbox`，避免对话候选与历史快照反序列化拒绝该驱动。
- [x] 1.5 修改 `ValidAssistantWorkspaceDriver`（`internal/domain/assistant_preferences.go:115-121`）接受 `microsandbox`，其余值继续返回参数错误。
- [x] 1.6 在 `internal/domain/assets_test.go` 补充单测：三种驱动的接受/拒绝矩阵（合法 Microsandbox 通过；`privileged=true`、空白 Dockerfile、越界路径、负数资源、非法环境变量分别失败；资源 `0` 省略后通过），并断言 `SupportsIsolatedCommandGate` 对 Microsandbox 为 false。

## 2. 领域层：Runner 兼容判断、快照深拷贝与定时任务字段（D3 / D6 / D7）

- [x] 2.1 在 `internal/domain/runner.go` 的 `RunnerHeartbeat`（`:335-342`）与 `Runner`（`:352-354`）新增 `MicrosandboxAvailable bool`（JSON `microsandboxAvailable`），紧邻 `NativeSandboxAvailable`；新增方法 `Runner.SupportsMicrosandbox() bool`，实现为 `MicrosandboxAvailable && OS == "linux" && Status == "online"`，注释写明旧 Runner 不上报恒为 false。
- [x] 2.2 修改 `domain.RunnerSandbox`（`assets.go:244-255`）：对 `profile.Environment` 与 `Dockerfile.Files` 做 map 逐键拷贝后再放入 `RunnerSandboxSpec` / `DockerfileDefinition`，保留现有"清空 `Description`、`Profile.Dockerfile` 置空"处理；在函数注释写明"今后在 `SandboxProfile` 上新增嵌套字段必须同步在此拷贝"。
- [x] 2.3 在 `internal/domain/sync.go:60-130` 的 `ScheduleJob` 与 `internal/domain/shared_schedule.go` 的 `SharedScheduleVersion` 新增 `SandboxProfileID string \`json:"sandboxProfileId,omitempty"\``；确认 `ScheduleJob` 的 JSON 编解码测试覆盖"旧行无该键 → 空值"。
- [x] 2.4 在 `internal/domain/runner_test.go`（或新建 `runner_microsandbox_test.go`）补 `SupportsMicrosandbox` 矩阵单测：在线+linux+上报 true 为 true；在线未上报、上报 false、离线、非 linux 均为 false。
- [x] 2.5 新建快照隔离单测（放在 `internal/domain/assets_test.go` 或 `internal/engine/runner_sandbox_test.go`）：创建快照后对源 `Environment` 与 `Dockerfile.Files` 做增、删、改，断言快照逐字段不变，并断言两个快照之间不共享同一 map（通过修改一个快照不影响另一个验证）。

## 3. 持久化层：归一化顺序、授权校验与 Runner 能力列（D2 / D3 / D4）

- [x] 3.1 修改 `internal/repo/catalog.go` 的 `PutSandbox`（`:573-600`）顺序为：对原始输入调用 `ValidateSandboxAssets` → `normalizeSandboxProfile` → 再次 `ValidateSandboxAssets` → upsert；任一步失败即返回，不写入。
- [x] 3.2 修改 `normalizeSandboxProfile`（`catalog.go:1246-1262`）的"非 Docker 清配方"分支为"非 Docker 同构驱动清配方"（使用 `SandboxDockerRecipeDriver`），Microsandbox 保留 Dockerfile、环境变量、安全与资源字段。
- [x] 3.3 修改 `internal/repo/conversation_sandbox.go:23` 的 `validateConversationSandbox`：驱动白名单加入 `microsandbox`，其余"本项目或共享"授权规则与"无 Dockerfile 的 Docker 拒绝"保持不变；确认 `ConversationSandbox` / `ConversationSandboxes`（`:14, :55`）签名不变。
- [x] 3.4 新建迁移 `migrations/057_runner_microsandbox_capability.sql`：沿用仓库 `information_schema.COLUMNS` + `PREPARE/EXECUTE` 幂等风格，在表存在且列缺失时执行 `ALTER TABLE runners ADD COLUMN microsandbox_available BOOLEAN NOT NULL DEFAULT FALSE`；只加列，不回填、不改历史数据，文件头注释写明"先执行迁移再部署新平台与 Runner，回滚不删列"。
- [x] 3.5 在 `internal/repo/models.go:550` 的 `runnerRow` 新增 `MicrosandboxAvailable bool \`gorm:"column:microsandbox_available"\``；同步更新 `internal/repo/runners.go` 的 `runnerWriteValues`（`:241` 附近）、`runnerFromRow`（`:349` 附近）、`RunnerHeartbeat` 写入（`:457` 附近），与 `native_sandbox_available` 并列。
- [x] 3.6 在 `internal/repo/sandbox_defaults_test.go` 或新建 `internal/repo/sandbox_microsandbox_test.go` 补 `PutSandbox` 测试：合法 Microsandbox 经 `repo.OpenTest` 保存后重新读取全部字段一致；`privileged=true`、空白 Dockerfile、越界路径分别被拒绝且已有资产保持原值；`validateConversationSandbox` 对 `driver=microsandbox` 通过。
- [x] 3.7 在 `internal/repo/sandbox_migration_mysql_test.go` 补 057 迁移幂等测试（执行两次不报错；升级后所有旧行 `microsandbox_available = 0`），由 `make test-mysql` 覆盖。

## 4. 持久化层：共享定时任务资产图纳入沙箱引用（D7）

- [x] 4.1 修改 `internal/repo/shared_schedule_assets.go:17-31` 的 `sharedScheduleAssets`：当 `ScheduleJob.SandboxProfileID` 非空时追加 `{Type:"sandbox", ID, ProjectID}` 到版本 `Assets`；`ValidateSharedScheduleAssets`（`:115`）复算并比对，不一致时报现有资产不一致错误。
- [x] 4.2 修改 `PreviewSharedSchedulePublish`（`shared_schedule_assets.go:134-325`）：对直接沙箱引用增加检查，资产未共享时追加现有 `Type: "sandbox"` blocker（复用 `:265-280` 的 blocker 结构与文案），不新增 blocker 类型。
- [x] 4.3 修改 `internal/httpapi/schedule.go` 的 `dispatchScheduledRun`（`:481` 附近）：当 `job.SandboxProfileID` 非空时把它放入 `dispatchRequest` 的覆盖字段；确认引擎侧 `internal/engine/run_start.go:196-208` 分支之前能读到该覆盖值。
- [x] 4.4 在 `internal/repo/shared_schedule_test.go` 或同目录新建测试，覆盖：旧版本无 `sandboxProfileId` 时 `Assets` 不含 sandbox；显式引用已共享资产时预览无 blocker 且 `Assets` 固化；引用未共享资产时预览出现 sandbox blocker。

## 5. 引擎层：候选硬过滤与显式三分支（D5）

- [x] 5.1 为引擎候选过滤增加可注入的兼容判断 seam：在 `internal/engine` 增加一个包级或 Engine 级别的函数变量（如 `microsandboxPlatformAvailable func() bool`，默认指向 `runtime.MicrosandboxAvailable`，测试可替换）， Runner 侧直接使用 `domain.Runner.SupportsMicrosandbox()`。
- [x] 5.2 修改 `internal/engine/runner_auto_assign.go:126-135` 的 `candidateSupportsSandbox`：改为显式三分支——Docker 保持原逻辑；`microsandbox` 分支在 `runner.ID == ""` 时要求 `e.executes()` 且本机探测为 true、否则要求 `c.runner.SupportsMicrosandbox()`；native 分支保持原探测，确保 Microsandbox 不落入 `NativeSandboxAvailable`。
- [x] 5.3 修改 `internal/engine/sop_sandbox.go:62-67` 的 `supported` 闭包为显式三分：Docker 保持 `dockerAvailable && !Privileged`；`microsandbox` 按目标范围判断（固定 Runner → `SupportsMicrosandbox()`；平台本机 → 本机探测；目标池 → 至少一台候选 Runner 支持）；native 保持 `nativeAvailable(driver)`。
- [x] 5.4 修改 `internal/engine/run_preflight.go:220-230` 的 `PreflightSOPDefinition`：固定 Runner 分支为 Microsandbox 返回"所选执行机器不支持沙箱"的明确错误（不降级）；平台本机分支为 Microsandbox 使用本机探测并返回对应文案；Docker 与 native 文案不变。
- [x] 5.5 修改 `selectSOPSandboxForTargets`（`sop_sandbox.go:89-157`）的仓库首选处理（`:94-100`）为两类：`ConversationSandbox` 返回错误 → 保持现有错误语义不变；资产有效获授权但 Microsandbox 被 `supported` 过滤 → 从其余候选继续选择，并返回回退原因字符串（只含首选 ID、driver、"不兼容当前执行机器，已回退"）。
- [x] 5.6 让回退原因进入选型来源：在 `selectSOPSandbox`（`:41`）的返回值或 `RunEventSandboxSelected`（`internal/domain/run.go:303`）事件文案与指标标签中加入"仓库首选 <id> 不兼容当前执行机器，已回退"，仅记录 ID、driver、原因，不记录 Dockerfile 或环境变量。
- [x] 5.7 在模型结果复检（`sop_sandbox.go:142-157`）中重新执行 5.3 的 `supported` 判断，拒绝在选型期间变为不兼容的 Microsandbox，并按现有选择失败/兜底路径处理。
- [x] 5.8 修改 `internal/engine/run_start.go:196-208`：在仓库首选与 Agent 选型分支之前先应用 `dispatchRequest` 携带的定时任务 `SandboxProfileID` 覆盖值（有值则按固定选择处理），之后仍统一经 `resolveSandbox` 并在 `:264` 写入 `SandboxSnapshot`；确认 `StartConversationWorkspace`（`internal/engine/chat_workspace.go:13-30`）走同一路径。
- [x] 5.9 扩展 `internal/engine/shared_schedule_assets.go:14` 的 `validateSharedScheduleWorkflow` 与 `internal/httpapi/assistant_schedule_assets.go:39` 的 `validateScheduledAssets`：对 `Assets` 中 `Type:"sandbox"` 的条目校验目标项目可见性，复用现有 `ConversationSandbox`。
- [x] 5.10 在 `internal/engine/sop_sandbox_test.go` 与 `sop_sandbox_repository_test.go` 补测试：兼容矩阵（在线上报兼容 / 在线未上报 / 在线上报 false / 离线 / 非 Linux；本机探测 true / false / 未启用）下断言"不兼容 Microsandbox 从未出现在交给 Agent 的候选列表中"；仓库首选三分（有效兼容 → 选中并记录"命中仓库首选"；有效仅不兼容 → 回退并记录原因、仓库配置不变；`ConversationSandbox` 失败 → 原错误文案）；无信号 → `generic-docker`；模型返回候选外或不兼容 ID → 拒绝采纳。

## 6. HTTP 层：会话切换、对话候选与定时任务接口（D4 / D5 / D7）

- [x] 6.1 修改 `internal/httpapi/assistant_sandbox.go:11-52` 的 `sessionSandbox`：放开 `ProjectID == ""` 的个人对话，但额外要求 `profile.Shared == true`，否则返回现有 `403` 文案；项目会话继续经 `ConversationSandbox` 校验；`RunID != ""`、共享会话、running generation 的拒绝逻辑保持不变，仍经 `internal/repo/assistant_sandbox.go:58-81` 的 session → generation 锁顺序。
- [x] 6.2 修改 `internal/httpapi/assistant_workspace_open.go:75-115`：`conversationSandboxKind` 不再把 Microsandbox 折叠成 native；`conversationSandboxChoices` 改为显式三分过滤——会话已绑定 Runner 时用 `runner.SupportsMicrosandbox()`，平台本机路径用 5.1 的 seam；个人 `WorkspaceDriver` 倾向只在过滤后的候选上参与排序与 `prefer` 计算。
- [x] 6.3 修改 `internal/httpapi/runners.go` 的 `runnerRegister`（`:847-882`）与 `runnerHeartbeat`（`:955-975`）请求结构增加可选 `MicrosandboxAvailable bool \`json:"microsandboxAvailable"\``，映射到 `domain.Runner` / `RunnerHeartbeat`；缺字段视为 false，不拒绝旧 Runner 请求。
- [x] 6.4 修改 `internal/httpapi/assistant_schedule.go:87-160` 的 `runScheduleJobPromptResult`，把 `job.SandboxProfileID` 复制到 `assistantTask`，使任务创建的 Studio 会话以该固定选择创建（与 `assistant_session.go:495-505` 的"只有新会话可携带选择"一致）。
- [x] 6.5 修改定时任务保存入口（`internal/httpapi/schedule.go` 的 `POST/PUT /api/schedule-jobs` 与 `internal/httpapi/assistant_schedule.go`）：`sandboxProfileId` 非空时调用 `ConversationSandbox(job.ProjectID, id)`，失败返回现有 `400/403`，不替换为其他资产；空值保持旧行为。
- [x] 6.6 修改 `internal/httpapi/shared_schedules.go:228-284` 的 `bindSharedSchedule`：订阅时复制版本中的 `SandboxProfileID`，不读源任务后续修改。
- [x] 6.7 确认 `internal/httpapi/catalog.go:1025-1072` 的 `PUT /api/sandboxes` 不改协议，继续解码 `domain.SandboxProfile` 并由 3.1 的 `PutSandbox` 返回 `400` 参数错误；确认 `httpapi/catalog.go:93` 的仓库 `preferredSandboxId` 与 `PUT /api/workflows` 的固定 `sandboxProfileId` 经 `ConversationSandbox` 校验后对 Microsandbox 直接生效，无需新增分支。
- [x] 6.8 在 `internal/httpapi/assistant_sandbox_test.go` 补权限与状态矩阵测试（直接调用 HTTP 接口）：项目对话选择本项目 / 共享 Microsandbox 成功并回显；个人对话选择共享资产成功、提交私有资产 ID 被拒绝；不存在或非法驱动 ID 返回 `400/403` 且原会话选择不变；任务会话、共享会话、running generation 分别被拒绝；空闲会话从资产 A 切到 Microsandbox B 后历史工作区快照不变。
- [x] 6.9 在 `internal/httpapi/assistant_sop_sandbox_test.go` 或新建测试补对话候选矩阵：绑定 Runner 在线兼容 / 离线 / 未上报 / 不兼容，以及本机探测 true / false / 未启用，断言不兼容 Microsandbox 不出现在候选中，且 Docker / native 候选不受影响；补 `runners` 注册与心跳缺省 `microsandboxAvailable` 不报错、上报 true 持久化的测试。
- [x] 6.10 在 `internal/httpapi` 的 schedule 相关测试补：旧记录无 `sandboxProfileId` 时 AI 任务走 Agent 自动、LOOP 调度跟随流程；显式保存与回显一致；LOOP 任务带覆盖值时跳过自动选型并冻结快照；订阅复制版本引用且源任务后续修改不影响已订阅任务。

## 7. Runner 与平台本机探测（D3）

- [x] 7.1 在 `internal/runtime` 新增只读探测 `MicrosandboxAvailable() bool`，与 `sandbox_docker.go:129` 的 `DockerReady()` / `sandbox_process.go:137` 的 `NativeSandboxAvailable()` 同风格（短缓存、只读、失败或状态未知即 false，不写任何状态、不伪造 Runner 记录），并新建 `internal/runtime/microsandbox_test.go` 覆盖探测 true / false / 异常路径。
- [x] 7.2 修改 `internal/runner/daemon.go:371` 与 `:510` 的注册与心跳请求，增加 `MicrosandboxAvailable: runtime.MicrosandboxAvailable()`，与 `NativeSandboxAvailable` 并列上报。
- [x] 7.3 确认 `internal/runtime` 中 `createDriverSandbox` 对 Microsandbox 返回 `unsupported driver` 错误而非降级（D 设计"Risks"约束）；不重构命令绑定、MCP、浏览器、Git 凭据相关的 Docker 字面量分支。

## 8. 前端 web/app：资产表单、偏好、LOOP 与定时任务（D8）

- [x] 8.1 修改 `web/app/assets.js:356-357` 的 `sandboxDriverOption` 识别 `microsandbox`（不再折叠为 docker）、`sandboxDriverLabel` 返回 `Microsandbox`；`:401` 的隔离方式下拉增加选项；`:43-44` 的资产卡片按驱动展示 Dockerfile 行数时使用同构判定。
- [x] 8.2 修改 `web/app/assets.js:409` 的 `[data-sandbox-drivers="docker"]` 卡片为 `"docker microsandbox"` 共用；把特权开关单独包进 `data-sandbox-drivers="docker"` 容器，并在 `:360` 的切换逻辑中对 Microsandbox 隐藏并清除 `privileged`；在 `:461` 的 native 卡片旁新增 Microsandbox 说明卡（KVM、Linux、不自动降级）。
- [x] 8.3 修改 `web/app/assets.js:914` 的 `saveAsset`：`if(driver==='docker')` 改为同构判定并对 Microsandbox 强制提交 `privileged:false`；Dockerfile 为空时聚焦对应字段并提示"必须填写内嵌 Dockerfile"。
- [x] 8.4 修改 `web/app/assistant-settings.js:5` 的 `ASSISTANT_WORKSPACE_DRIVERS` 增加 `['microsandbox','Microsandbox']`；保存成功后沿用 `:875` 的 `postMessage` 通知工作台，不改动其他逻辑。
- [x] 8.5 修改 `web/app/flows.js:110-117` 与 `web/app/sops.js` 的驱动识别：在运行条件徽标中为 Microsandbox 增加"需要在线 KVM Linux 执行机器"提示，固定 / 自动语义保持不变。
- [x] 8.6 修改 `web/app/repo_drawer.js:130` 的硬编码驱动白名单加入 `microsandbox`；`:133` 的"已不可用 · <id>"失效首选选项保持渲染，不改成跟随 LOOP。
- [x] 8.7 修改 `web/app/sync-schedule.js`：定时任务表单新增"运行沙箱"下拉（首项空 = 跟随原有行为），`fillScheduleJobForm`（`:598`）回显 `sandboxProfileId`，保存时携带该字段；`web/app/shared-schedules.js:175` 的资产类型映射中确认 `sandbox` 已展示为"沙箱"，订阅只读展示版本中的沙箱引用。
- [x] 8.8 新增文案一律经 `lfT(中文, English)` 内联书写，并在 `web/app/i18n-en.js` 补齐 8.1～8.7 新增条目（`Microsandbox`、说明卡、运行条件徽标、定时任务"运行沙箱"标签），确保 `webtest/tests/i18n-*.test.mjs` 的中文/英文对照检查通过。
- [x] 8.9 在 `webtest/tests` 新增或扩展 `assets-*.test.mjs`、`sync-schedule.test.mjs`、`schedule-references.test.mjs`、`shared-schedules.test.mjs`：断言 `sandboxDriverOption('microsandbox') === 'microsandbox'`、切换到 Microsandbox 时特权开关被隐藏并清空、保存时 `privileged` 固定为 false、定时任务表单首项为空且回显 `sandboxProfileId`、仓库首选下拉包含 `microsandbox` 资产。

## 9. 前端 chatbot：分组选择器与顶栏图标（D8）

- [x] 9.1 修改 `chatbot/src/SandboxPicker.jsx:7` 的 `SANDBOX_KINDS` 为 `["microsandbox","docker","native"]`；`:33-36` 的 `conversationSandboxOptions` 改为输出带 `option.section` 的分组项，分组标题依次为"Microsandbox / Docker / 系统轻量隔离"，首项固定"由 Agent 选择"；保留搜索、失效项禁用、选中标记与键盘操作。
- [x] 9.2 修改 `chatbot/src/SandboxPicker.jsx:13` 的 `sandboxDriverPresentation`：为 `microsandbox` 返回独立的轻量虚拟机图标键；在 `chatbot/src/harness-icon-definitions.json` 新增该图标（不复用 `sandbox-container` / `sandbox-shield`），并在 `chatbot/src/harness-icons.css` 中补必要样式。
- [x] 9.3 修改 `chatbot/src/ExecutionMachinePicker.jsx:57-79` 顶栏：通过 `sandboxDriverPresentation` 自动跟随显示 Microsandbox 名称与图标，不新增独立映射。
- [x] 9.4 确认隐藏选择器入口只是不渲染 `SandboxPicker`、不调用 `selectSandbox`，不会清空会话已有显式选择；如现状不符则最小修正。
- [x] 9.5 扩展 `chatbot/tests/sandbox-picker.test.jsx` 与 `execution-machine-picker.test.jsx`：断言分组顺序、首项、Microsandbox 图标键、失效项禁用、搜索与键盘行为。
- [x] 9.6 执行 `npm --prefix chatbot run build` 确认产物可被 Go 服务嵌入。

## 10. API 文档

- [x] 10.1 修改 `docs/api/openapi.yaml:5612` 的 `SandboxProfile.driver` 枚举加入 `microsandbox`，并在 `dockerfile`、`privileged` 字段说明中补充"Microsandbox 必须提供 Dockerfile 且不允许 `privileged=true`"的约束说明。
- [x] 10.2 在 openapi 对应的 `PUT /api/assistant/sessions/{id}/sandbox`、`schedule-jobs` 请求体与 `POST /api/runners/register` / `heartbeat` 请求体中补充可选 `microsandboxAvailable` / `sandboxProfileId` 字段描述。

## 11. 回归验证与交付记录

- [ ] 11.1 运行 `go test ./internal/domain/... ./internal/repo/... ./internal/engine/... ./internal/httpapi/... ./internal/runtime/... ./internal/runner/...`，确认新增测试与 Docker、native、`generic-docker` 兜底、失效引用的既有测试全部通过；无法执行的命令如实记录。
- [x] 11.2 运行 `npm --prefix webtest test` 与 `npm --prefix chatbot test`，确认 8.9 与 9.5 的前端测试通过。
- [ ] 11.3 运行 `make build`（含 `build-chatbot`）确认编译与前端构建通过；运行 `make test-mysql` 验证 057 迁移幂等。
- [x] 11.4 对照 FR-001-AC-01～AC-04 逐场景核对自动化证据覆盖：AC-01 由 1.6 / 3.6 覆盖，AC-02 由 6.8 / 6.10 / 4.4 / 8.9 / 9.5 覆盖，AC-03 由 5.10 / 6.9 / 2.4 覆盖，AC-04 由 2.5 / 5.8 / 6.8 覆盖；列出未被覆盖的场景并补充。
- [x] 11.5 检查 diff：无 `ensure*/migrate*/seed*` 启动自愈逻辑、无 `Store` 新增领域方法、handler 方法归属正确、Agent 候选与日志不含 Dockerfile 内容或环境变量值；按 `Co-Authored-By: Claude Code <noreply@anthropic.com>` 约定提交到工作分支，不合并 main。
