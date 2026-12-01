# AGENTS.md

## 开发工作流（所有代码任务必须执行）

以最小必要复杂度完成需求，同一业务职责只保留一套权威实现。先理解、再修改、再简化、最后验证；简单任务按比例执行，不额外创建计划或审查文档。

### 1. 编码前：明确目标与最简方案

- 判断任务属于新增、替换、删除、修复、等价重构或性能优化；明确目标行为、应保留行为与可验证的验收条件。复杂任务给出简短步骤及各步验证方式。
- 阅读匹配任务的项目 Skills、现有实现、调用方、测试与 `git status --short`；沿实际调用链定位职责归属，确认现有公共能力和局部惯例，记录本次改动前的工作区基线。
- 不凭空假定需求、接口或运行时行为。先通过代码、测试和文档消除疑问；仍存在会影响实现方向、公共契约或数据安全的歧义时，说明关键假设与取舍，必要时向用户确认。
- 先判断能否直接修改、合并或删除现有实现。若更简单的方案能满足同一验收条件，采用更简单的方案；不把局部需求扩大成全项目重构。
- 替换或删除功能时，识别旧入口、实现、调用方、注册项、配置、类型、前端组件、文案、依赖及测试的退役范围，区分共享部分与废弃部分。
- 以最新 canary 中实际存在的功能、契约及数据结构判断发布状态，而非仅凭文件是否存在。未发版功能直接替换，不保留历史兼容层或迁移路径；已发布功能保留实际需要的兼容性，除非用户明确要求破坏性变更。无法确认发布状态时不得假定未发版。
- 将目标转化为可验证结果：修复 Bug 优先复现故障并验证修复；新增校验覆盖合法和非法输入；等价重构确认前后行为一致。按任务风险选择测试或其他可重复验证方式。

### 2. 编码中：减法式开发与精确修改

- 优先删除、合并、直接修改、复用现有实现，再考虑新增。功能替换须在同一任务内退役旧实现，禁止保留仅为过渡而存在的新旧双轨逻辑。
- 修复根因，禁止用叠加特判、多重回退、旁路实现掩盖旧逻辑问题。确有业务语义不同的分支、协议兼容或容错需求时，才保留独立实现。
- 同步清理本次变更导致的无引用函数、类型、接口、组件、状态、路由、注册项、配置、翻译条目、导入和依赖。删除前检查动态注册、公开契约及共享引用；与任务无关的历史死代码仅记录，不擅自清理。
- 不实现需求之外的功能，不为假想的扩展场景预留配置、插件接口或抽象层。仅在有真实复用、职责边界或复杂度收益时抽取公共能力、引入接口或使用设计模式；禁止无实际价值的包装器、转发函数、工厂与适配器。
- 新文件、新模块、新依赖必须有独立职责和必要性；能在现有职责边界内自然完成的改动不另起炉灶。拆分文件以改善内聚性为目的，不能只是转移复杂度。
- 使用清晰命名、直接控制流与单一状态来源。减少层层调用、参数转发、重复转换与派生状态，避免复杂表达式、嵌套三元运算和为了短小而合并不同职责。
- 延续项目既有风格与技术规范。每处改动都应能追溯到当前需求；不顺手重构无关代码、修改注释或格式，不擅自改变公共契约、权限边界和未要求调整的行为。

### 3. 编码后：强制简化审查

实现完成且提交前，直接审查本次完整 diff 及其受影响调用链，从以下三个维度发现并修复问题，不能只列出建议就结束任务：

| 维度 | 审查与处理 |
| :--- | :--- |
| 复用 | 查找已有同职责实现与工具；消除重复计算、校验、查询、状态和业务规则；稳定的共同逻辑才合并，避免为表面相似的代码引入复杂抽象。 |
| 质量 | 去除无效中间层、无用参数、临时变量与不可达分支；降低嵌套、缩短调用链、明确数据流和职责；保留解释非显然设计意图的注释。 |
| 效率 | 消除重复遍历、查询、分配、序列化、IO、异步等待及不必要的渲染；只做收益明确且不改变目标行为的优化，不引入推测性缓存或并发机制。 |

- 搜索旧功能名称、入口、配置 key、类型及引用，确认应退役的实现已清理；编译成功不代表不存在废弃代码。
- 简化必须保持目标行为及未要求变更的输出、错误语义、日志、校验、副作用、数据格式、异步顺序和边界条件。可读性、正确性和既有架构优先于机械减少行数或追求去重；不为简化跨越模块边界。
- 审查范围限于本次改动及退役所必需的依赖链。仅审查任务不得直接修改代码；开发任务则直接完成必要精简，不将清理留给下一次任务。
- 更新行为测试以覆盖新实现及关键回归场景；删除仅服务于已退役行为的测试，保留有效的契约、安全和边界测试。
- 回读修改后的调用路径，验证类型、异步行为和边界条件；若简化后出现行为偏移，纠正后重新验证。

### 4. 代码规模审查门槛

| 任务类型 | 默认目标 |
| :--- | :--- |
| 功能替换、等价重构、简化 | 手写生产代码净增量 ≤ 0 |
| 删除功能 | 完整退役旧职责，生产代码净减少 |
| Bug 修复 | 最小必要修改，避免叠加绕行逻辑 |
| 新增功能 | 最小必要增量，优先复用 |
| 性能优化 | 以可验证的性能收益与维护成本判断 |

- 提交前检查 `git diff --stat`、`git diff --numstat`、`git diff --cached --stat`、`git diff --cached --numstat` 及本次新增的未跟踪文件；相对任务开始时的工作区基线统计自身改动，排除原有变更与暂存/未暂存的重复计数。
- 分别统计手写生产代码、测试、文档、生成文件和锁文件；重命名与移动按实际内容变化评估。净变化 = 新增行数 − 删除行数。
- 功能替换、等价重构或简化的生产代码净增量为正时，必须再次寻找旧实现残留、重复能力、过度抽象和更直接的实现，实际完成可行的精简后重新统计。仍需增长时，说明具体新增行为、必要约束或结构收益及其不可省略的原因。
- 同时关注文件数量、职责数量、调用深度、分支、状态及依赖变化。行数是审查信号，禁止通过压缩格式、删除必要注释、测试、错误处理、安全检查，或将复杂度转移到生成代码来达标。

### 5. 验证、提交与交付

- 按下文测试规则运行与改动范围相匹配的验证，依据验收条件检查结果；失败时定位原因、修复并重验。完成必要的 Swagger、格式化、文档与 Changelog 更新。
- 验证后再次确认 diff、退役范围和提交文件；按 Git 提交规范提交，不卷入无关工作区变更。
- 交付时简要报告实现结果、旧实现退役情况（适用时）、手写生产代码新增/删除/净变化、正增量原因（适用时）、实际验证结果及 commit。无法完成的验证或因真实契约而保留的旧实现须说明具体原因。

## Skills（匹配任务时必读）

| Skill | 何时使用 |
| :--- | :--- |
| `of-new-api` | 业务 API、Handler、服务层、路由注册 |
| `of-api-design-principles` | API 契约设计、命名/分页/错误语义 |
| `of-new-async-task` | Asynq 任务、定时任务、TaskHandler、任务元数据 |
| `of-new-setting` | 系统/业务/公开设置、`/admin/system`、`/admin/settings` |
| `of-database-migration` | 表结构、goose 迁移|
| `of-logstore` | 日志/分析用途表|
| `of-clickhouse-batchwriter` | CH 批量写入、batchwriter、分析表 flush/背压 |
| `of-file-upload` | 上传/摄取、文件访问|
| `of-cache-framework` | 业务缓存（RAM/Redis/DB）、失效、多节点同步 |
| `of-push-notification` | 通知推送事件、统一触发器、带推送的业务 |
| `of-release-guide` | Version Bump|
| `product-design` | 开发前端界面必读|
| `ui-design` | 开发前端界面必读 |
| `Humanizer` | 系统文案、文档编写、前端提示等文字变更 |

## 硬性约束

- 测试临时目录只用 `t.TempDir()`，禁止硬编码相对路径写源码树。
- 根据单次任务工作量动态调整测试力度,不要改个前端或者接口文案就去跑全量测试。其余情况则使用`make code-check`
- API 变更后：`make swagger`；提交前：`make format`。
- 缓存/文件管理复用平台实现，业务包禁止自建缓存目录或旁路存储后端。
- 文件摄取走 `upload.Ingest`（`PolicyCreate` / `PolicyDedupNewRecord` / `PolicyResolveExisting`）；删除走 `upload.Remove` / `upload.RemoveOwned`。禁止业务直接 `repository.CreateUpload` / `SoftDeleteUpload` 或 `db.Create(&model.Upload{})`。
- **分层**：`apps → repository → model`，`repository → infra/persistence`；禁止 `model → repository`。
  - `model`：实体、表名、配置 key、查询 DTO、无 IO 规则。禁止 `db.DB` / Redis / CH；禁止 `import repository`。GORM hook 仅可 mutate 自身字段，禁止在 hook 内再查 DB/缓存。
  - `repository`：唯一持久化入口。apps/logics 禁止为业务 CRUD 直调 `db.DB`（管理端 SQL 控制台、infra 内部等例外保留）。禁止新增 `model.Get/List/Create/...` 类数据访问 API。
- 日志/分析表（节点访问日志、用户访问日志、可观测时序）走 `internal/repository/logstore`，禁止 apps 直连 ClickHouse 驱动或 `db.ChConn`/`db.ChDB`（ClickHouse 日志与分析访问已并入 `logstore`）。判定与接入步骤见 `of-logstore` skill。
- 跨模块集成（任务 Handler、推送事件、域监听、完成钩子）禁止 `init()` 注册；经 `internal/platform/bootstrap` 在 `cmd/server/cli` 入口显式装配。
- 核心业务（如 `oauth`、`user`）禁止直接 import push/custom_events；经 `internal/listener` 发域事件，push 在 bootstrap 订阅。
- 依赖任务/推送注册的测试须显式 `bootstrap.RegisterTasks()` / `RegisterPushDomainEvents()` 等，不依赖 `init()`。
- API 错误必须 `response.Abort*` + `ErrorHandlerMiddleware`；禁止 Handler 直接 `c.JSON(..., response.Err(...))` 或用 HTTP 200 表示失败。
- **前端界面开发强制流程**：遵循下文「界面设计与交互决策」，先 `product-design`，再 `ui-design`。
- 除非用户主动要求, 禁止在config.yaml/.env增加配置.
- 用户需要什么样的安全性是用户自己决定的, 禁止强制要求用户使用某种安全策略(例如连接必须用https), 仅做必要提醒即可.

### 文档与 Changelog

- 内容变更同步**中文文档**。
- 代码/配置变更写入 [`docs/changelog/index.md`](./docs/changelog/index.md) 的 `[Unreleased]`；纯文档变更不写 changelog。
- 不要写无意义提交，例如格式化、临时调试、无关重构、修改CI/CD、文档更新等无关项目主线, 对用户无感知的修改。
- Changelog：合并相近项；不记格式化/调试/无关重构；用户可读完整中文句；说明效果；不编造；不写密钥等敏感信息；空分类可省略。
- 新增md文档不会导致文档站产生错误或警告. 不要在每次更新文档后跑构建测试


## Git 提交规范

每次完成一个功能点开发或修复一个问题后，务必提交 Git commit , 除非用户在对话明确提到"推送"字样,否则默认禁止推送远程仓库。
遵循 Conventional Commits：`<type>(<scope>): <subject>`（例：`feat(auth): support email login`）。
若涉及非琐碎改动（技术选型/架构重构/核心改动/踩坑复盘），必须将对应的 Agent Note（`.agents/notes/...`）与代码同批原子提交。
- **改动范围约束**：仅允许提交自己明确修改的文件，严禁提交非本次任务修改的文件（杜绝盲目 `git add .` 或 `git commit -a` 卷入无关变动）。
- **工作区保护**：严禁随意还原、丢弃或覆盖他人或当前工作区正在施工的文件。
- **测试容错与告知**：若工作区正在施工的文件导致全局测试失败，仅验证本次修改相关的测试用例，跳过受无关施工影响的测试并明确告知跳过原因。

---

## 后端

### Handler

- 每个 HTTP API 需完整 Swagger 注释；API 变更后 `make swagger`。
- Handler：绑定 → 调 logic → 映射为 `Abort*` 或 `response.OK`。
- `logics.go`：接受 `context.Context`，返回结果/error；**禁止**依赖 `*gin.Context`、调用 `Abort*` / `c.JSON`。参考 `internal/apps/user/logics.go`。

### API 响应

详见 `of-api-design-principles` skill（契约与演进原则）与 `of-new-api` skill（路由落地）。硬性底线：

- 统一信封 `{ "error_msg": "", "data": ... }`，分页 `{ total, results }`（超大数据集可按需用游标分页）。
- 成功始终 HTTP 200（`response.OK(data)` / `response.OKNil()`）；失败仅用 `response.Abort*`（阅读 `/internal/shared/response/abort.go`）+ `errs.go` camelCase 常量，禁止暴露驱动错误/堆栈。
- 中间件同规则（`oauth.LoginRequired` → Unauthorized；`admin.LoginAdminRequired` → NotFound；`cap.VerifyMiddleware` → Unauthorized）。
- **禁止**：`c.JSON(200, response.Err(...))`；Handler 直接 `c.JSON(4xx/5xx, response.Err(...))`；手写 `gin.H` 错误体；在 `logics.go` 里 `Abort*`。
- Swagger：`@Success 200` 用具体类型或 `response.Any`；每个可能 Abort 状态声明 `@Failure`。

### 日志

- 运行时错误（DB/Redis/第三方/IO）在 Handler 或 logic 边界用 `pkg/logger`（带 `ctx`）记录，再返回安全 Abort/业务错误。
- 吞错、转通用响应、worker 忽略前必须先记日志。
- 禁止 `_ = err` 静默丢弃重要错误；best-effort 可忽略时加简短注释。
- 只在处理/抑制边界记一次，避免重复刷日志。

### 路由与装配

- `router.go` 只做高层分发，禁止直接挂业务 Handler。归属与开发步骤见 `of-new-api` skill。
- 跨模块副作用：在 `bootstrap` 增 `Register*`，于对应 `cmd/server/cli/*.go` 调用（`RegisterAPI` / `RegisterWorker` / `RegisterAll`）。
- API/`all` 模式：`bootstrap.Init` 须在 `RegisterPushDomainEvents()` **之后**调用，保证 `SyncEvents` 同步内置推送元数据。

### 中间件

- 全局：`gin.Recovery()`、`otelgin`、日志、session。
- 登录组：`oauth.LoginRequired()`；管理组：`admin.LoginAdminRequired()`。

### 配置

- 运行时只读 `config.Config`，禁止 `os.Getenv()`。
- 新增配置同步 `config.example.yaml` 与 `internal/infra/config/model.go`。

### 数据库

- 持久化只经 `repository`（或 analytics）；复杂查询不进 Handler；编排在 logics。
- repository 内用 `db.DB(ctx)`（链路追踪）。
- 迁移：`internal/infra/persistence/migrator/goose/` SQL；禁止 GORM AutoMigrate。
- 不建物理外键，关系字段加显式索引。
- 列默认值与 Go 零值（`nil`/`0`/`false`/`""`）一致。

---

## 前端

- Next.js：以 `node_modules/next/dist/docs/` 为准（训练数据可能过时）。
- 示例与视觉基准：`frontend/app/(main)/admin/demo`、`frontend/app/(main)/pages`。

### 界面设计与交互决策（必须使用 `product-design` + `ui-design`）

开发任何带前端界面的功能，**必须**按「先 `product-design` 定结构与交互 → 再 `ui-design`（`product-ui` / `Build` / `Audit` / `Break`）落地与验证」两阶段执行，重点解决以下六类问题（若与 `ui-design` 通用规则有差异，视觉令牌、虚线无阴影及组件复用以本节后续规则为准）：

1. **页面结构（独立页面 vs Tab vs 二级页面）**
   - **独立一级页面**：具备独立导航入口、独立核心任务目标、且需要稳定可分享 URL 的顶层资源列表或工作台（如 `/nodes`、`/websites`、`/waf`、`/admin/users`）。
   - **Tab 页签**：同一路由、同一核心实体或工作区内的并行视角切换与平级分类（如详情页内的概览/配置/监控/日志，或同域设置的分组）；切换 Tab 不得丢失当前实体上下文，且每个 Tab 须独立拆文件。
   - **二级页面（`detail` / `editor` / `preview` / `[id]`）**：承载单实体的深度详情、多区块复杂配置、规则/代码/模板编辑器或独立预览页（如 `nodes/detail`、`waf/rules/editor`、`responses/*/edit`）；须支持刷新直达与明确返回路径。
2. **交互容器（行内编辑 vs 弹窗 vs 抽屉 vs 独立编辑页）**
   - 遵循 `product-design` `inline-before-modal`（先内联、后浮层）与 `no-nested-modals`（严禁弹窗套弹窗）：
   - **行内编辑 / 开关**：列表中高频、单字段、即时生效的轻量操作（如 `ListActionSwitch` 启停、内联筛选栏、局部展开详情）。
   - **弹窗（`Dialog` / `ConfirmDialog`）**：需要立即聚焦的短决策——不可逆或高风险操作确认（统一使用 `ConfirmDialog`；可逆常规操作优先直接执行并提供反馈，不滥用确认弹窗），或字段很少（通常不超过 5 项）的快速新建/重命名/绑定。
   - **抽屉（`Sheet`）**：需要在**保留背后列表或主视图上下文**的同时查看中等复杂度详情、侧边筛选或局部编辑的场景。
   - **独立编辑页**：多区块表单、脚本/JSON/规则编排、含实时预览与分步校验，或需要浏览器历史与独立 URL 承载的重量级编辑任务。
3. **信息层级（首屏突出 vs 详情收口）**
   - 遵循 `product-design` `one-primary-action` 与 `ui-design` 信息清晰原则：每个视图只突出一个主行动（CTA）。
   - **列表/首屏突出**：仅展示识别标志（名称/域名/IP）、运行与健康状态（`StatusBadge`）、关键指标/配额及高频操作，通过主次字重与 `foreground`/`muted-foreground` 拉开层级。
   - **收进详情/抽屉/次级区块**：长文本、完整 ID 与审计时间、原始 JSON/日志载荷、低频高级参数与诊断字段；用 `KeyValueGrid` 或二级详情展示，避免撑高列表行或干扰主视线。
4. **信息密度（表格、紧凑列表、趋势图优先，拒绝卡片墙）**
   - 遵循 `ui-design` `product-ui` 原则，优先保证数据扫描效率与克制留白，**禁止**为凑布局把数据拆成满屏大卡片网格（仅当卡片本身是独立交互单元或逻辑分区时使用 `<Card>` / `<SectionCard>`）：
   - **表格（`DataTableFrame`）**：多字段结构化对比、分页检索、排序与行内操作的首选；数字与 ID 列使用 `tabular-nums` 或 `font-mono`。
   - **紧凑列表**：字段较少、结构略异构或只需单行摘要加右侧操作区的集合，采用紧凑列表项。
   - **趋势图（ECharts + `useChartThemePalette`）**：流量、延迟、命中率、拦截量等随时间变化的连续观测数据优先用时序趋势图；汇总数值用精简指标条承接。
5. **操作流程（降步骤与三类操作分层）**
   - 遵循 `product-design` `smallest-intervention` 与 `no-redundant-entry`：能由系统推导或使用安全默认值的，不要求用户重复输入或增加多余中间步骤。
   - **日常操作**（启停、刷新、重试、检索、日志排查）：紧贴数据行或视图顶部工具栏，一步直达、即时反馈。
   - **资源管理**（资源增删改查、分组与绑定）：保持「列表检索 → 详情/编辑 → 危险删除（`ConfirmDialog`）」的稳定闭环，不丢失筛选与分页上下文。
   - **系统配置**（全局开关、阈值策略、集成凭据）：归入 `/admin/settings`、`/admin/system` 或各域 `settings` 页面，采用显式保存/重置与变更影响提示，不与日常高频操作混杂。
6. **设计一致性（统一模式与闭环验证）**
   - 同类功能必须复用同一套页面骨架、工具栏槽位顺序（左标题/搜索筛选、右主创建按钮；操作列统一 `ListActions`）、状态展示（`StatusBadge`）及加载/空/错反馈（`LoadingState`、`EmptyState`、`ErrorDisplay`，且区分「尚无数据」与「筛选无结果」两种空状态）。
   - 新增界面前须先对齐基准页面（`admin/demo`、`admin/users`、`pages`、`admin/database`）与 `@/components/common`，禁止为同类场景另起炉灶。
   - 编码完成后须按 `ui-design` `Audit`（核查 `loading`/`empty`/`error`/`disabled` 全状态）与 `Break`（长文本、空数据、单条数据、超大数值、窄屏与暗色模式）完成自检。

### 组件库与目录放置

- **先复用、后沉淀**：跨页通用 UI 统一从 `@/components/common`（`frontend/components/common/index.ts`）导入，优先使用现有项目组件库：
  - 页面壳层：`PageContainer`、`PageHeader`、`SectionCard`
  - 状态反馈：`LoadingState`、`LoadingStateWithBorder`、`EmptyState`、`EmptyStateWithBorder`、`EmptyInline`、`ErrorDisplay`、`ErrorInline`、`ErrorPage`
  - 交互与数据：`ConfirmDialog`、`DataTableFrame`、`SearchInput`、`StatusBadge`、`KeyValueGrid`、`ListActions`、`ListActionButton`、`ListActionSwitch`、`FileMimeIcon`、`FileImagePreview`、`BrandMark`、`LanguageSwitcher`
- **禁止**在业务页重复手写 `<AlertDialog>` 确认弹窗模板（统一用 `ConfirmDialog`）、带清除按钮的搜索框（统一用 `SearchInput`）或手写带圆点/硬编码色值状态标签（统一用 `StatusBadge`）。
- **禁止**将单路由或单一业务域的页面组件/Tab 放入 `frontend/components/common/`，或将通用状态/业务组件放入 `frontend/components/layout/`；也不得保留零引用的模板/占位死代码（如未使用的 `ui/` 原语或 `"comingSoon"` 占位区块）。

| 类型 | 路径 |
|------|------|
| 跨页业务与状态组件 | `frontend/components/common/` |
| 应用壳层与全局导航 | `frontend/components/layout/` |
| shadcn 原语 | `frontend/components/ui/` |
| 图表与数据可视化 | `frontend/components/data/` |
| 路由专属组件 | 邻近 feature 目录下的 `components/` |

### 样式与设计语言

- **语义令牌与变体扩展**：shadcn 用 `variant` + `globals.css` CSS 变量（`primary`、`destructive`、`success`、`warning`、`info`、`muted`、`border`、`card`、`popover`）；变体不足时在 `frontend/components/ui/` 扩展 `variant`（如 `Button` 的 `variant="dashed"` / `size="xs"`、`Badge` 的 `success`/`warning`/`info`/`neutral`）。
- **虚线外框、无阴影扁平设计**：卡片与内容分区直接使用 `<Card>`（`frontend/components/ui/card.tsx` 已默认 `border-dashed shadow-none`）、`<SectionCard>` 或 `<DataTableFrame>`；自定义列表项、空状态、编辑器工作区与分块容器同样使用 `border border-dashed` 且不加阴影。
- **图表配色与安全转义**：ECharts 图表统一通过 `frontend/components/data/chart-theme.ts` 的 `useChartThemePalette()` 获取解析后的 sRGB 色值，tooltip HTML 插值须经 `escapeChartHtml()` 转义。
- **图标与外链**：图标优先用 `lucide-react` 并统一使用 `size-*`（如 `size-3`、`size-4`、`size-5`）；外链 `<a target="_blank">` 必须补全 `rel="noopener noreferrer"`。
- **禁止**：
  - 禁止在业务 `className` 或图表配置中硬编码颜色/背景/渐变文字（如 `bg-emerald-500/10`、`text-amber-600`、`bg-gray-100`、`#1e1e1e`、`hsl(...)`、`bg-gradient-to-r ... bg-clip-text`）。
  - 禁止在卡片、列表项、工作区容器或画布节点上添加 `shadow-xs`/`shadow-sm`/`shadow-md` 等投影、`backdrop-blur-*` 毛玻璃或实线立体边框（`Dialog`、`AlertDialog`、`Sheet`、`Popover`、右键菜单等浮层除外）。
  - 禁止使用 Tailwind JIT 无法静态识别的动态类名（如 `w-[${col.width}]`），动态尺寸请用 `style={{ width }}`。

### 页面结构与模块边界

- 根容器使用 `PageContainer`（全宽 `w-full`、`px-1`、`py-6`/`py-4`），标题行使用 `PageHeader`（Lucide 图标直接放标题容器，`size-5 text-primary`；标题仅 `h1 className="text-2xl font-semibold tracking-tight"`）。**禁止**页面级 `max-w-*` 限宽或给标题图标套背景卡片/边框。
- 多 Tab：各 Tab 独立文件；`page.tsx` 只管 Tabs 状态与触发器；**禁止** `page.tsx` 仅转发同名空壳。
- 单文件约 600 行以上或状态过重时检查职责边界，确有内聚性收益时拆至邻近 `components/`；目录拆分参考 `/admin/database`。多路由共享同一页面骨架（如 `responses` 编辑器/预览）时应抽取共享视图组件并用配置驱动，**禁止**整页复制样板代码。
- **公共能力统一复用，禁止跨业务域反向耦合**：
  - 错误提取用 `getErrorMessage`、剪贴板复制用 `copyTextToClipboard`、重定向校验用 `safeRedirectTarget`、日期格式化用 `formatDateTime`（均在 `frontend/lib/utils.ts`）。
  - 公共配置读取用 `usePublicConfig()`（`frontend/hooks/use-public-config.ts`）；菜单配置与解析用 `frontend/lib/navigation/openflare-nav.ts`（`parseMenuDisplayConfig`）；API 基础地址用 `getApiBaseUrl()`（`frontend/lib/services/core/config.ts`）。
  - **禁止**跨业务目录导入内部工具（如 `dns` 导入 `websites/components/*`）；**禁止**重复手写 `useQuery({ queryKey: ['public-config'], ... })`、重复封装 `getErrorMessage`/`navigator.clipboard.writeText`/`getApiBaseUrl()`，或在有外层 `<RequireAdminAuth>` 布局时重复实现鉴权跳转；**禁止**在详情页删除后使用 `window.location.href` 整页刷新（改用 `router.replace`/`router.push`）。

### 列表与行内操作

- 数据表格、列表项及资源卡片行内操作统一参考 `/admin/users`（`frontend/app/(main)/admin/users/page.tsx`）与 `/admin/demo`，复用 `frontend/components/common/list-actions.tsx`（`ListActions`、`ListActionButton`、`ListActionSwitch`）。
- 行内操作统一使用**纯图标按钮**（`variant='ghost'`、`size='icon'`、`size-6`，图标 `size-3`）并在单行水平紧密排列（`gap-0.5 whitespace-nowrap`）。**禁止**在列表或表格操作列使用纯文本按钮、图标加文字按钮、自动换行按钮组或 `...` 折叠下拉菜单隐藏常用行操作。
- 表格操作列表头与单元格统一 `text-center`（`align='center'`），非表格卡片列表行末尾可右对齐（`align='end'`）；若整行可点击，操作区须启用 `stopPropagation` 防止事件冒泡。
- 每个图标按钮必须通过 `Tooltip` 显示清晰操作说明并具备完整可访问名称（`aria-label`，链接按钮同步附带 `sr-only` 文案）；删除、吊销、解绑等危险操作使用 `tone='destructive'`；启停状态开关统一使用 `ListActionSwitch`（`scale-75`）。

### 运行时安全、上下文与 Hooks

- `Context.Provider` 的 `value` 必须使用 `useMemo` 稳定化，对外回调使用 `useCallback` 稳定化，避免级联重渲染。
- 所有 `setTimeout`、`setInterval`、`requestAnimationFrame` 须在 `useEffect` 清理函数中取消，异步回调更新状态前需有卸载守卫。
- 访问 `localStorage` / `sessionStorage` 必须用 `try/catch` 兜底；访问 `window` / `document` 必须检查 `typeof window !== 'undefined'`。
- **禁止**在模块顶层执行 `setInterval` 等持久副作用（需在读写路径惰性清理，避免污染导入与单测）。

### Services

```text
frontend/lib/services/<name>/
  types.ts
  <name>.service.ts
  index.ts
```

- 继承 `BaseService`，定义 `basePath`，有类型静态方法；领域类型统一放入 `types.ts`（**禁止**留空 `types.ts` 并将类型写在 `.service.ts` 内）。
- OpenFlare 业务服务置于 `frontend/lib/services/openflare/` 并在其 `index.ts` 导出，`frontend/lib/services/index.ts` 通过 `export * from './openflare'` 统一透出并注册到 `services` 对象。
- 回调/`mutationFn`/`queryFn` **禁止**直接传静态方法引用（丢 `this`）；用箭头：`(p) => XxxService.create(p)`。

### 国际化 (i18n)

- 使用 `next-intl`（无 URL locale 前缀 / provider 模式），兼容 `NEXT_STANDALONE_EXPORT`。
- 语言：`zh-CN`、`en`、`ru`；默认 `en`。优先级：cookie `NEXT_LOCALE` → 浏览器语言 → 默认。
- 文案放在 `frontend/messages/fragments`。参考已有代码，按模块拆文件夹，`en.json`、`zh-CN.json` 和 `ru.json` 是通过 `node scripts/merge-i18n-fragments.mjs` 生成的，禁止手动修改。
- 禁止在页面/组件里直接写文案，文案必须支持 i18n。

### 文案规范

- 展示于网站界面、文档页及内置 HTML 模板的所有前端文案须采用**正式、客观、克制的专业书面语**，禁止口语化表达。并且使用 Humanizer Skills 对文案进行审阅和润色，确保文案清晰、自然、专业，避免空话、重复及模板化表达。
- **多语言一致性**：修改文案语义时须同步校对 `zh-CN`、`en`、`ru` 三个 fragment 文件；英文与俄文同样须采用正式产品用语（避免 `you've`、`hasn't` 等非正式缩写及 `Did you know:`、`Try a different term?` 等对话腔），并保持占位符与富文本标签一致。

### 测试与验证

- **应该做**：测试面向公共组件契约、状态流转、安全边界与用户交互；动画组件测试包裹 `<MotionConfig reducedMotion="always">`；运行时文案断言使用 `getRuntimeTranslator()`。
- **禁止做**：禁止编写仅断言配置项个数、静态文案字面量或内部私有实现细节的脆弱测试。
- **校验命令**（在 `frontend/` 下按改动范围执行）：`pnpm vitest run <相关测试>`、`pnpm exec tsc --noEmit`、`pnpm check:i18n`、`pnpm lint`、`pnpm format:check`；涉及路由、构建配置或公共基建变更时执行 `pnpm build`（低 `pids.max` 容器可用 `taskset -c 0-3 pnpm build`）。
