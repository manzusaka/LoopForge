## Why

LoopForge 目前支持 Docker 与系统轻量隔离沙箱，但缺少可在 Linux KVM 执行机器上提供独立内核的 Microsandbox 配置与选择能力。本次变更新增规范驱动值 `microsandbox`，复用现有沙箱资产、授权、对话、LOOP、仓库首选、定时任务和运行快照链路，使用户能够按需创建、选择并回显 Microsandbox，同时让自动选型只考虑获授权且目标机器兼容的资产。

本需求覆盖 FR-001「配置与选择沙箱」：

- Microsandbox 沙箱资产及 AI 助手沙箱倾向的配置、校验、保存和回显；
- 项目/个人对话、LOOP、项目仓库首选、普通及共享定时任务中的显式选择；
- 自动选型的授权与在线兼容机器过滤、场景偏好、工具链匹配及 Docker 兜底；
- 对话切换状态约束，以及工作区/LOOP 创建时的完整配置冻结。

边界与非目标：不引入平台内置或全局默认 Microsandbox，不自动迁移既有资产，不支持特权 Microsandbox、Microsandbox Cloud、macOS/Windows 执行。详细就绪诊断、显式选择后的启动准入与排队由 FR-002 负责；Dockerfile 构建导入由 FR-005 负责；工作区交互、端口转发及虚拟机生命周期由 FR-003/004/006 负责。本需求只提供上述能力所需的配置、能力位、选择、绑定与快照契约，不要求在本需求中启动真实 KVM 虚拟机。

需求身份：平台工作项 `issue-1798041568986602685`；来源：本地；外部 ID：无。

## User story

US-001：作为具有沙箱维护权限的用户，我需要创建和更新 Microsandbox 沙箱资产，并在 AI 助手设置中保存 Microsandbox 倾向，以便复用 Dockerfile、工具链、安全与资源配置，同时确保系统不接受空白构建配方、越界上下文或特权配置。
类型：功能新增
场景/约束：复用现有沙箱资产 CRUD 与助手偏好；规范保存值为 `microsandbox`，UI 显示 `Microsandbox`；项目资产与共享资产的维护权限、共享只读规则保持不变；服务端校验是安全边界，前端隐藏或禁用控件不能替代服务端校验。
图片/原型：[FR-001 交互原型包](../../.agentflow/inputs/issue/att-TN6CQBDUV4PVKMJVFTJTYIIJUX-web.zip)，解压后以 `web/index.html` 为入口；沙箱资产及助手偏好扩展见 `web/05-sandbox-config-v2.js`，示例资产见 `web/05-mock-api-v2.js`。
图片说明：Microsandbox 复用 Docker 的 Dockerfile、构建上下文、环境变量、安全和资源配置区；隐藏特权模式，显示轻量虚拟机说明。CPU、内存和存储留空表示未设置，存储能力不支持时由下游执行适配跳过，本需求不改写资产。
验收标准：合法配置可完整保存并回显；空白 Dockerfile、非法构建上下文、非法资源或 `privileged=true` 均失败且原资产不被覆盖；偏好仅接受合法驱动值；系统不自动生成默认 Microsandbox。对应 FR-001-AC-01。

US-002：作为项目成员或个人对话用户，我需要在对话、LOOP、项目仓库首选和定时任务中选择获授权的 Microsandbox，并看到一致的分组、图标、名称及已选值，以便明确控制后续运行环境；失效、越权或锁定状态下的选择不得被静默替换。
类型：功能新增
场景/约束：项目入口仅允许本项目或共享资产，个人无项目对话仅允许共享资产；项目/个人普通对话的首发草稿与已有会话切换都必须经服务端校验。任务对话、共享会话及生成中的普通对话不可切换；LOOP 支持固定资产或「由 Agent 选择」；定时任务的空覆盖保持旧行为。
图片/原型：同一[交互原型包](../../.agentflow/inputs/issue/att-TN6CQBDUV4PVKMJVFTJTYIIJUX-web.zip)；对话选择器见 `web/05-conversation-workspace-v2.js`，LOOP 设置见 `web/index.html` 的「流程全局设置」，仓库首选及定时任务回显见 `web/05-loop-preflight-settings-v2.js`。
图片说明：对话沙箱菜单第一项固定为「由 Agent 选择」，其余资产按 Microsandbox、Docker、系统轻量隔离分组，保留搜索、失效项禁用和键盘操作；执行机器顶栏同步显示当前沙箱。原型中的不兼容启动报错、构建和排队画面不属于本需求验收。
验收标准：各入口保存并回显同一资产引用；个人对话无法选用项目私有资产；无权或已删除引用按现有错误处理；显式 Microsandbox 不因机器不兼容而自动降级；共享定时任务发布后固定所引用版本。对应 FR-001-AC-02。

US-003：作为使用「由 Agent 选择」的用户，我需要系统先排除无权限、离线或不兼容机器上的 Microsandbox 候选，再结合 LOOP 仓库首选、个人沙箱倾向和任务工具链选择环境，以便自动选型既符合任务需要，也不会选中当前无法使用的资产。
类型：功能新增
场景/约束：普通对话使用会话绑定 Runner；平台本机执行路径使用同语义只读能力探测；LOOP 使用固定 Runner、平台本机路径或当前获授权目标池。Microsandbox 只有在目标范围内至少一台在线机器明确上报兼容能力时才可进入自动候选；旧 Runner 未上报视为不支持。仓库首选无权或已删除仍按引用错误处理，不与“资产有效但机器不兼容”的自动回退混淆。
图片/原型：同一[交互原型包](../../.agentflow/inputs/issue/att-TN6CQBDUV4PVKMJVFTJTYIIJUX-web.zip)；自动选型与前置剔除的演示见 `web/05-loop-preflight-settings-v2.js` 和 `web/05-mock-api-v2.js`，对话「由 Agent 选择」说明见 `web/05-conversation-workspace-v2.js`。
图片说明：原型中的完整预检诊断仅用于说明选型结果。本需求验收的是候选过滤与选择原因，不验收详细诊断页、容量排队或虚拟机启动。
验收标准：不兼容 Microsandbox 在 Agent 匹配前即被过滤；有效仓库首选和个人倾向按场景生效；首选仅因机器不兼容时可回退并记录原因；无有效偏好、仓库首选或工具链匹配时选择 `generic-docker`；模型不得返回候选外资产。对应 FR-001-AC-03。

US-004：作为查看对话工作区或 LOOP 历史运行的用户，我需要每次运行冻结当时实际选择的完整沙箱配置，并让后续下拉切换、源资产或流程修改只影响新工作区/运行，以便历史环境可审计且不会因共享数据引用而漂移。
类型：功能新增
场景/约束：对话切换沿用会话与生成状态的事务锁及锁内复检；工作区和 LOOP 复用统一运行创建与快照路径。快照必须包含实际资产 ID、driver、工具链、Dockerfile 内容与文件、环境变量、安全及资源配置，并对所有嵌套 map/后续嵌套配置做独立深拷贝；沙箱资产 ID 与运行实例 ID 不得混用。
图片/原型：同一[交互原型包](../../.agentflow/inputs/issue/att-TN6CQBDUV4PVKMJVFTJTYIIJUX-web.zip)；历史运行中的实际沙箱与冻结提示见 `web/05-mock-api-v2.js`，工作区运行信息见 `web/05-loop-run-workspace-v2.js`。
图片说明：原型展示历史运行所使用的沙箱身份；本需求以持久化快照及源配置变更后的历史不变性为验收重点，不以 UI 文案代替数据校验。
验收标准：空闲普通会话只允许更新后续选择；任务/共享/生成中会话由服务端拒绝；历史快照在源 Environment 或 Dockerfile.Files 修改后逐字段不变，新运行才读取新版本；敏感环境变量不进入日志、指标或 Agent 候选。对应 FR-001-AC-04。

## Capabilities

### New Capabilities

- `sandbox/microsandbox-asset-configuration`：新增 Microsandbox 资产配置、校验、回显及 AI 助手驱动倾向，验收组为 FR-001-AC-01。
- `sandbox/authorized-sandbox-selection`：新增对话、LOOP、仓库首选和定时任务中的授权显式选择、状态约束与一致回显，验收组为 FR-001-AC-02。
- `sandbox/compatibility-aware-auto-selection`：新增 Runner/本机能力过滤及基于场景偏好、工具链的自动选型，验收组为 FR-001-AC-03。
- `sandbox/immutable-run-selection`：新增 Microsandbox 的运行选择锁定与完整深拷贝快照，验收组为 FR-001-AC-04。

### Modified Capabilities

无。现有 Docker、native、自动选择和失效引用行为必须保持兼容；为支持上述新能力而扩展现有接口字段、驱动枚举和前端选项，不单独视为既有 spec 能力的行为修改。

## ADDED Requirements

### Requirement: FR-001-AC-01 Microsandbox 资产配置与偏好

#### Scenario: 创建并完整回显非特权 Microsandbox 资产
- **当** 具有沙箱维护权限的用户填写 ID、名称、项目归属、`driver=microsandbox`、工具链、非空白 Dockerfile、合法构建上下文、环境变量、`readOnlyRootFS`、`dependencyCache`、`networkDisabled` 以及合法 CPU/内存/存储配置，且 `privileged=false`
- **操作** 保存沙箱资产 → 重新打开该资产详情
- **那么** 系统保存成功并以 `Microsandbox` 显示该驱动
- **并且** 重新读取的上述配置与提交值一致，归一化过程不得清除 Dockerfile、构建上下文、环境变量、安全或资源字段

#### Scenario: 复用 Docker 配置分支但不允许特权
- **当** 用户在沙箱表单中将 Docker 切换为 Microsandbox
- **操作** 查看配置表单 → 提交 `privileged=true` 的请求（包括绕过前端直接调用 API）
- **那么** 表单隐藏并清除特权状态，但保留 Dockerfile、构建上下文、环境变量、安全与资源配置控件
- **并且** 服务端返回明确参数错误且不写入资产，不能静默把 true 改为 false 后保存

#### Scenario: Microsandbox 的 Dockerfile 为纯空白
- **当** 用户创建或更新 Microsandbox，且 `dockerfile.content` 为空或仅包含空白字符
- **操作** 提交保存
- **那么** 系统返回参数错误，前端提示必须填写内嵌 Dockerfile 并聚焦对应字段
- **并且** 新建时不产生资产，更新时原资产保持不变

#### Scenario: 构建上下文包含越界或非法路径
- **当** Microsandbox 的 `dockerfile.files` 包含 `..`、反斜杠或其他不符合受管相对路径规则的键
- **操作** 提交保存
- **那么** 系统复用现有构建上下文校验并拒绝请求
- **并且** 不发生任何资产写入，原资产不被部分更新

#### Scenario: 更新请求的资源或环境配置非法
- **当** 已存在 Microsandbox 资产，用户提交负数、超出既有合法范围的资源值，或非法环境变量配置
- **操作** 提交整资产更新
- **那么** 系统按既有资源与环境规则返回参数错误
- **并且** 原资产的 driver、Dockerfile、环境变量、安全和资源配置均保持原值

#### Scenario: 资源未设置与存储能力说明
- **当** 用户将 CPU、内存或存储留空，或以数值 0 表示未设置
- **操作** 保存并重新读取 Microsandbox 资产
- **那么** 系统按现有 `int64 + omitempty` 约定保存，不伪造固定虚拟机规格
- **并且** 表单说明存储上限在运行环境不支持时由下游跳过，保存过程不得因此删除或改写其他配置

#### Scenario: 共享 Microsandbox 对仅使用者只读
- **当** 当前用户可查看共享 Microsandbox，但没有其维护权限
- **操作** 打开资产详情 → 尝试通过 API 更新或删除该资产
- **那么** 详情可按现有共享查看权限展示，写请求被现有维护授权拒绝
- **并且** 共享资产内容不发生变化

#### Scenario: 保存并同步 AI 助手 Microsandbox 倾向
- **当** 已登录用户将「倾向的沙箱」设为 Microsandbox
- **操作** 保存助手偏好 → 重新读取偏好
- **那么** 系统保存 `workspaceDriver=microsandbox` 并正确回显
- **并且** 已打开的工作台收到偏好更新通知，该倾向不覆盖对话显式选择或任务锁定选择

#### Scenario: 拒绝非法助手驱动值
- **当** 当前用户已有合法助手偏好
- **操作** 提交空值、`docker`、`native`、`microsandbox` 以外的 `workspaceDriver`
- **那么** 系统返回参数错误
- **并且** 原偏好保持不变

#### Scenario: 不引入默认 Microsandbox
- **当** 系统初始化或用户尚未创建任何 Microsandbox 资产
- **操作** 查询沙箱列表并执行无信号自动选型
- **那么** 系统不创建、不 seed、不迁移出任何默认 Microsandbox 资产
- **并且** 内置 `generic-docker` 仍作为既有默认 Docker 资产和自动兜底

### Requirement: FR-001-AC-02 各入口的授权显式选择与回显

#### Scenario: 项目对话选择本项目 Microsandbox
- **当** 项目普通对话处于空闲状态，目标 Microsandbox 属于当前项目且用户有使用权限
- **操作** 在首发草稿或已有会话中选择该资产 → 保存会话选择 → 重新打开对话
- **那么** 服务端校验通过并保存对应 `sandboxProfileId`
- **并且** 沙箱选择器与执行机器顶栏回显同一资产 ID、名称和 Microsandbox 图标

#### Scenario: 项目对话选择共享 Microsandbox
- **当** 目标 Microsandbox 为其他项目共享资产，当前项目普通对话处于空闲状态
- **操作** 选择并保存该共享资产
- **那么** 系统允许本次引用并准确回显
- **并且** 用户仅获得既有使用权限，不因此获得资产维护权限

#### Scenario: 个人无项目对话仅显示并使用共享资产
- **当** 用户打开个人无项目对话，候选中同时存在共享 Microsandbox 和其他项目私有 Microsandbox
- **操作** 打开沙箱选择器 → 选择共享资产 → 尝试直接提交私有资产 ID
- **那么** 选择器仅提供共享资产，共享资产可保存并回显
- **并且** 私有资产请求被服务端拒绝，不能通过绕过菜单建立引用

#### Scenario: 无权、已删除或非法显式引用不被替换
- **当** 用户显式提交的 Microsandbox ID 不存在、已删除、超出当前项目/共享授权范围或不是可保存驱动
- **操作** 在对话、LOOP、仓库首选或定时任务中保存该引用
- **那么** 系统沿用现有参数、权限或可见性错误并拒绝保存
- **并且** 不静默替换为 `generic-docker`、native 或其他资产，原配置不被错误请求覆盖

#### Scenario: 任务对话和共享会话禁止切换
- **当** 会话为任务会话（`RunID` 非空）或共享会话
- **操作** 绕过前端直接提交新的 `sandboxProfileId`
- **那么** 服务端拒绝切换并返回现有冲突或会话类型错误
- **并且** 会话原选择和已有工作区/运行快照均不变

#### Scenario: 普通对话生成期间禁止切换
- **当** 普通项目或个人对话存在 running generation
- **操作** 提交沙箱切换请求
- **那么** 服务端在会话与生成状态锁内复检后拒绝请求
- **并且** 当前生成及原工作区继续使用既有选择，后续会话配置不被部分写入

#### Scenario: 空闲普通对话切换只影响后续工作区
- **当** 普通对话已有历史工作区且当前没有 running generation
- **操作** 从资产 A 切换到 Microsandbox B，或切换为「由 Agent 选择」
- **那么** 系统保存新的后续选择并准确回显
- **并且** 历史工作区与其快照不变，只有下一次创建工作区时才使用新选择

#### Scenario: LOOP 固定 Microsandbox 或保持自动语义
- **当** 用户编辑 LOOP 的运行沙箱环境
- **操作** 选择获授权 Microsandbox 并保存 → 重新打开设置 → 改选「由 Agent 选择」并再次保存
- **那么** 固定模式保存准确 `sandboxProfileId`，重新打开后回显该 Microsandbox
- **并且** 自动模式保存 `autoSelectSandbox=true` 且资产 ID 为空，不把界面临时选中的资产固化为流程配置

#### Scenario: 仓库首选支持 Microsandbox 与失效项提示
- **当** 用户编辑项目仓库，候选包含本项目或共享的非特权 Microsandbox
- **操作** 保存首选 Microsandbox → 重新打开抽屉 → 模拟该引用随后不可用
- **那么** 系统保存并回显 `preferredSandboxId`
- **并且** 引用失效后下拉保留「已不可用」禁用项及原 ID，不静默改成跟随 LOOP 或其他沙箱

#### Scenario: 普通定时任务的可空显式覆盖
- **当** 用户创建或编辑 AI/LOOP 定时任务
- **操作** 选择获授权 Microsandbox 并保存 → 重新打开任务 → 清空沙箱覆盖并保存
- **那么** 非空时保存并回显 `sandboxProfileId`，且该值进入后续执行准备
- **并且** 空值或旧记录缺少该字段时，AI 定时任务保持 Agent 自动选择，LOOP 调度保持跟随流程设置

#### Scenario: 共享定时任务固定发布版本的沙箱引用
- **当** 定时任务显式引用 Microsandbox，用户打开发布预览并发布共享版本
- **操作** 预览并发布 → 订阅该固定版本 → 修改源任务但不再发布 → 查看已订阅任务
- **那么** 直接沙箱引用进入现有共享资产图、预览与权限校验，订阅任务复制并回显发布版本中的同一引用
- **并且** 源任务后续未发布修改不影响已订阅版本；无权资产按现有 blocker/引用规则阻止发布或订阅

#### Scenario: 沙箱选择器分组与既有交互一致
- **当** 用户在有 Microsandbox、Docker、native/兼容 native 别名资产的对话中打开选择器
- **操作** 查看选项 → 输入搜索关键字 → 使用键盘选择资产
- **那么** 第一项固定为「由 Agent 选择」，其余依次按 Microsandbox、Docker、系统轻量隔离分组
- **并且** 搜索、失效项禁用、选中标记和键盘行为保持可用，Microsandbox 使用轻量虚拟机语义图标而非 Docker 或 native 图标

#### Scenario: 显式 Microsandbox 不自动降级
- **当** 用户已显式选择 Microsandbox，但当前执行机器不兼容、离线或未上报能力
- **操作** 保存选择或发起后续运行准备
- **那么** 系统保留该显式资产引用，不改选 Docker 或 native
- **并且** 具体准入错误、就绪诊断或排队由 FR-002 处理，本需求只保证不发生静默降级

### Requirement: FR-001-AC-03 权限与机器兼容感知的自动选型

#### Scenario: Runner 注册与心跳上报最小能力位
- **当** Runner 注册或发送心跳，请求包含可选 `microsandboxAvailable`
- **操作** 平台接收并持久化能力 → 生成自动选型候选
- **那么** 明确上报 true 的 Runner 才可作为 Microsandbox 兼容能力来源，并仍需通过在线状态及该路径其他既有过滤
- **并且** 旧 Runner 缺省、未上报或上报 false 均按不支持处理，不能因此拒绝整个合法心跳

#### Scenario: 平台本机路径使用同语义能力探测
- **当** 对话或 LOOP 使用无 Runner ID 的平台本机执行路径
- **操作** 在自动选型前读取本机 Microsandbox 能力
- **那么** 只有本机执行已启用且只读探测明确通过时才保留 Microsandbox 候选
- **并且** 探测失败或状态未知时保守排除，不伪造远程 Runner 记录

#### Scenario: 普通对话在绑定 Runner 上前置过滤
- **当** 普通对话已绑定 Runner，授权候选同时包含 Docker 与 Microsandbox
- **操作** 分别在 Runner 在线且明确兼容、离线、能力未上报和不兼容时执行自动选型
- **那么** 仅在线且明确兼容时 Microsandbox 进入 Agent 候选，其余情况在 Agent 匹配前被排除
- **并且** 系统不得先选择 Microsandbox 再以机器不兼容为由改绑其他资产

#### Scenario: LOOP 在目标范围内前置过滤
- **当** LOOP 使用固定 Runner、平台本机路径或当前获授权目标池，授权候选包含 Microsandbox
- **操作** 执行自动选型
- **那么** 只有目标范围内至少一台机器在线、明确支持 Microsandbox 且满足该路径其他既有条件时，才保留该候选
- **并且** 全部目标离线、能力未知或不兼容时，Microsandbox 不进入 selector

#### Scenario: LOOP 优先命中有效兼容的仓库首选
- **当** 自动模式 LOOP 的仓库首选为有效、获授权且当前目标机器兼容的 Microsandbox
- **操作** 结合任务工具链执行自动选型
- **那么** 系统优先选择该仓库首选资产
- **并且** 选型来源记录资产 ID、`microsandbox` driver 和命中仓库首选的原因，不记录 Dockerfile 或环境变量值

#### Scenario: 仓库首选仅因机器不兼容时自动回退
- **当** 自动模式 LOOP 的仓库首选 Microsandbox 仍有效且获授权，但当前目标范围内没有在线兼容机器，另有兼容 Docker 候选
- **操作** 执行自动选型
- **那么** 系统从过滤后的其余候选中选择可用环境，不坚持使用当前不可运行的首选
- **并且** 记录“首选不兼容后回退”的原因，且不改写仓库首选配置

#### Scenario: 仓库首选无权或已删除时不按兼容回退处理
- **当** 自动模式 LOOP 的仓库首选引用已删除、无权或非法
- **操作** 执行自动选型
- **那么** 系统沿用现有失效引用错误语义
- **并且** 不把该情况记录为机器不兼容回退，不静默修复仓库配置

#### Scenario: 普通对话参考个人倾向并匹配工具链
- **当** 普通对话为自动选择，用户偏好 `workspaceDriver=microsandbox`，且过滤后存在 Microsandbox 候选
- **操作** 将候选的工具链与任务需求交给现有 Agent 匹配
- **那么** 系统把 Microsandbox 作为个人倾向参与选择，并在工具链匹配时选择相应候选
- **并且** 个人倾向不得越过授权或机器兼容硬过滤，也不得覆盖任务/会话的显式锁定选择

#### Scenario: 无有效信号时回退 generic-docker
- **当** 自动模式没有可用仓库首选、没有个人驱动倾向且没有明确工具链匹配，`generic-docker` 仍可用
- **操作** 执行对话或 LOOP 自动选型
- **那么** 系统选择 `generic-docker`
- **并且** 不自动创建 Microsandbox，不把无信号解释为新 Microsandbox 偏好

#### Scenario: Agent 返回候选外或实时不兼容资产
- **当** Agent selector 返回未授权、已离开候选列表、已删除或在选择时变为不兼容的 Microsandbox ID
- **操作** 系统复核返回值并准备创建运行
- **那么** 系统拒绝采纳该返回值并按现有选择失败/兜底路径处理
- **并且** 不创建绑定该越权或不兼容资产的工作区/LOOP 运行

#### Scenario: 隐藏选择器与显式自动选择行为一致
- **当** 用户隐藏对话运行环境选择器，或在选择器中主动选择「由 Agent 选择」
- **操作** 创建后续工作区
- **那么** 两种入口均调用同一自动选型与兼容过滤流程
- **并且** 隐藏入口本身不清空已有显式选择，也不改变历史工作区

### Requirement: FR-001-AC-04 运行选择锁定与不可变完整快照

#### Scenario: 工作区创建时冻结实际 Microsandbox 配置
- **当** 对话自动或显式选定 Microsandbox，并准备创建新工作区
- **操作** 在统一运行创建流程中写入实际资产 ID 与 `WorkflowDefinition.SandboxSnapshot`
- **那么** 工作区 Run 与实际选择、完整快照一次创建成功
- **并且** 快照包含 driver、工具链、Dockerfile 内容与文件、环境变量、安全和资源配置，描述等目录展示字段按既有规则清理

#### Scenario: LOOP 创建时冻结实际 Microsandbox 配置
- **当** 自动或固定模式 LOOP 已确定实际 Microsandbox
- **操作** 创建 LOOP Run
- **那么** 实际 `SandboxProfileID` 与 `WorkflowDefinition.SandboxSnapshot` 在同一运行创建流程中持久化
- **并且** 自动模式不会把选型前候选提前写入流程定义，运行实例 ID 不与沙箱资产 ID 混用

#### Scenario: 快照嵌套配置与源资产完全隔离
- **当** 已从包含 `Environment` 和非空 `Dockerfile.Files` 的 Microsandbox 创建快照
- **操作** 修改源资产 map、删除或新增构建上下文文件 → 读取既有快照
- **那么** 既有快照中的环境变量和文件逐字段保持创建时内容
- **并且** 快照之间及快照与源资产之间不共享可变嵌套 map

#### Scenario: 源资产或流程更新不污染历史运行
- **当** 已存在使用 Microsandbox A 版本 1 的对话工作区或 LOOP 历史运行
- **操作** 将源资产升级为版本 2，并修改流程或会话后续选择 → 查看历史运行 → 创建新运行
- **那么** 历史读取优先使用已冻结快照，仍显示版本 1 的完整配置
- **并且** 只有新工作区/运行获取当时实际选择的版本 2 或其他新资产

#### Scenario: 对话下拉切换不修改历史快照
- **当** 普通对话已有历史工作区且当前允许切换
- **操作** 在 Microsandbox、Docker 与「由 Agent 选择」之间切换 → 读取历史工作区
- **那么** 仅会话后续选择发生变化
- **并且** 历史工作区继续读取原冻结快照，不按当前下拉值重新加载源资产

#### Scenario: 切换与工作区创建发生状态竞争
- **当** 普通对话的沙箱切换请求与新生成/工作区创建并发发生
- **操作** 服务端按既有 session → generation 顺序加锁并在锁内复检状态
- **那么** running generation 已存在时切换被拒绝，未形成 running generation 前仅允许符合既有事务语义的后续选择更新
- **并且** 不出现部分更新、历史 Run 回写或同一工作区混用两份沙箱配置

#### Scenario: 历史与选型观测不泄露敏感配置
- **当** Microsandbox 环境变量包含敏感值，系统执行自动选型、记录运行事件或读取历史
- **操作** 查看 Agent 候选、日志和指标
- **那么** Agent 候选仅包含必要的 ID、名称、driver、toolchain 和项目归属
- **并且** 日志与指标只可记录资产 ID、driver、选型来源和回退原因，不输出 Dockerfile 内容或环境变量敏感值；历史快照访问继续沿用既有权限控制
