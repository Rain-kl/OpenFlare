# AGENTS.md

本文件保留需要交给 AI 的工程判断和领域上下文。可以机械判断的规则登记在
`.agents/policy.json`，由 `tools/lint/check_ai_guidance.py` 执行。修改代码后先运行
`make ai-guidance-check`，再按本文件受影响的验证要求运行测试。

## 规则分层

- **可执行规则**：技能入口必须有 `name`/`description` 元数据，仓库内相对链接必须存在，活动 API 契约不得使用已退役的实现名，配置文件变更必须同步示例文件。这些规则由 lint 直接阻断。
- **已有代码门禁**：模块依赖、日志库访问、前端国际化和测试定位器分别由现有 Go 测试或前端脚本阻断，策略文件记录了命令与证据位置。
- **保留上下文**：产品取舍、架构边界、故障调查、迁移风险和验证解释不能由字符串匹配可靠推出，技能文档只保留这些判断所需的内容。

## 工作协议

开始前确认目标、调用链、公共契约、工作区基线和验收条件。优先复用或删除现有实现，修复根因，不为假想需求增加抽象。完成后回读受影响调用链和完整 diff，清理本次变更造成的无引用项，并运行与风险匹配的最小验证。发现会改变数据安全、公共契约或发布边界的歧义时，先向用户确认。

回复用户时首行加入 `[R]`，并说明已完成的验证和用户可复现的关键操作。

## 硬性约束

- 除非用户主动要求, 禁止在config.yaml/.env增加配置.
- 系统配置支持使用config.example.yaml和.env.example, 如增加配置两边需要同步修改
- 前端设计必须兼顾UX, 从产品交互设计师的视角进行设计, 同时参考行业成熟IaaS平台(AWS, Cloudflare)的设计语言. 重点打磨组件排版, 页面设计
- **契约与字段命名解耦**：禁止在数据库字段、配置键名及 HTTP/WebSocket/自动化接口契约中绑死具体底层实现组件名称（例如 `openresty_*`、`pingora_*`），应统一采用表达业务与领域角色的抽象命名（如 `edge_status`、`edge_message`、`edge_connections`、`restart_edge_requested`），避免后续替换或升级底层组件时产生契约包袱。
- 如果你是参与贡献者而非项目管理员, 创建提交PR前务必遵循 CONTRIBUTING.md 

## 开发工作流

以最小必要复杂度完成需求，同一业务职责只保留一套权威实现。先理解、再修改、再简化、最后验证；简单任务按比例执行。

### 1. 编码前
- 确认任务类型、目标行为、应保留行为与验收条件；阅读匹配 Skills、现有实现、调用方、测试与 `git status --short`，记录工作区基线。
- 不凭空假定需求或行为；存在会影响方向、公共契约或数据安全的歧义时先向用户确认。
- 优先直接修改、合并或删除现有实现。替换/删除功能时，识别旧入口、调用方、注册项、配置、类型、组件、文案、依赖与测试的退役范围。
- 以最新 canary 实际存在的功能/契约判断发布状态：未发版直接替换（不留兼容层）；已发布保留必要兼容性，除非用户要求破坏性变更；无法确认不得假定未发版。

### 2. 编码中
- 优先减法式开发；功能替换在同一任务内退役旧实现，禁留双轨逻辑。
- 修复根因，禁叠加特判、多重回退或旁路；同步清理本次变更导致的无引用代码、类型、路由、配置、翻译和依赖（不擅自清理无关历史死代码）。
- 不做需求外扩展或假想抽象；仅在有真实复用、职责边界或复杂度收益时抽公共能力。新文件/模块/依赖须有独立职责。
- 命名清晰、控制流直接、单一状态来源；延续项目既有风格，每处改动可追溯到当前需求。

### 3. 编码后简化与规模审查
- 审查完整 diff 及受影响调用链：**复用**（合并稳定重复逻辑）、**质量**（删无效中间层/无用参数/不可达分支，降嵌套）、**效率**（消除重复遍历/查询/IO/渲染）。搜索旧名称/key 确认已退役；保留必要注释、校验、错误处理与行为语义。
- 默认规模目标：替换/重构/简化 → 手写生产代码净增量 ≤ 0；删除 → 净减少；Bug 修复 → 最小修改；新增 → 最小增量。提交前检查 `git diff --stat`/`--numstat`（区分生产/测试/文档/生成文件）；正增长时须说明不可省略的原因。


### Git、文档与 Changelog

- **提交与推送**：每完成一个功能点或修复须提交 commit，遵循 `<type>(<scope>): <subject>`；**除非用户明确提及“推送”，默认严禁 `git push`**。禁止纯格式化、临时调试等无意义提交。
- **工作区安全**：仅提交本次任务明确修改的文件（严禁 `git add .` / `git commit -a`）；严禁还原或覆盖工作区其他施工中文件。若无关施工文件导致全局测试失败，仅跑本次相关测试并告知跳过原因。
- **Agent Note**：涉及技术选型、架构重构、核心改动或踩坑复盘时，需使用 of-write-notes skills 来生成笔记并提交。
- **文档与 Changelog**：功能变更同步更新**中文文档**（更新 `.md` 后无需跑文档站构建测试）。代码/配置变更写入 `docs/changelog/index.md` 的 `[Unreleased]`（合并同类项、中文完整句说明用户可感知的效果、不含敏感信息；纯文档/格式化/无关重构不写）。

## Skills（匹配任务时必读）

| Skill | 适用场景 |
| :--- | :--- |
| `of-new-api` | 业务 API、Handler、服务层、路由注册 |
| `of-api-design-principles` | API 契约设计、命名/分页/错误语义 |
| `of-new-async-task` | Asynq 任务、定时任务、TaskHandler、任务元数据 |
| `of-new-setting` | 系统/业务/公开设置、`/admin/system`、`/admin/settings` |
| `of-database-migration` | 表结构、goose 迁移 |
| `of-logstore` | 日志/分析用途表 |
| `of-clickhouse-batchwriter` | CH 批量写入、batchwriter、分析表 flush/背压 |
| `of-file-upload` | 上传/摄取、文件访问 |
| `of-cache-framework` | 业务缓存（RAM/Redis/DB）、失效、多节点同步 |
| `of-push-notification` | 通知推送事件、统一触发器、带推送的业务 |
| `of-release-guide` | Version Bump |
| `of-write-notes` | 进行功能开发设计修改时留下的面向 Agents 的笔记 |
| `product-design` + `ui-design` | 开发任何前端界面必读（先 `product-design` 后 `ui-design`） |
| `Humanizer` | 系统文案、文档编写、前端提示等文字变更 |

---



## 后端规范

### 分层与数据库
- **模块化单体规范**：控制面核心业务模块放在 `internal/controlplane/<业务模块>`，包依赖关系受 `internal/controlplane/architecture_test.go` 的有向无环图（DAG）约束：
  - 包根暴露用例接口与最小读取投影（无 `gorm` 标签与 `TableName()`），**严禁**将 `*gorm.DB`、`gorm.DB`、`gorm/clause` 或 ORM 实体作为跨模块公开接口。
  - 模块私有持久化与 GORM 表模型（`*Row` / `TableName()`）隔离在模块自己的 `internal/store` 内，由 Go 的 `internal` 规则阻断外部直接读写；`internal/controlplane/...` 与 `internal/apps/openflare/...` 在 `internal/store` 之外**严禁**调用 `db.DB(`、导入 `gorm.io/gorm/clause`、暴露 `gorm.DB` 或定义 `TableName() string`。
  - 跨模块必须共享同一关系型事务时，统一通过 `internal/infra/persistence` 提供的 `db.WithinTx(ctx, fn)` 传播上下文事务，禁止手传 `*gorm.DB`。
  - 全局业务仓储根包 `internal/repository` 已退役，禁止生产包导入。`internal/controlplane/architecture_test.go` 与 `internal/repository/logstore/imports_test.go` 守卫模块边界、日志存储访问及 `infra/persistence` 子包引用。
- **平台业务与剩余模型**：身份与认证由 `internal/controlplane/identity` 管理，上传、通知、模板和自动化会话在业务包的 `internal/store` 持久化。系统设置与任务执行由 `internal/infra/settings` 和 `internal/infra/task` 管理。`internal/model` 仅保留平台共享基础设施模型（配置、上传、推送、任务、模板）、`analytics` 与 `logstore` 遥测结构体（非测试代码禁止调用 `db.DB(`/`db.Redis`）；新增业务表模型放在所属模块的 `internal/store` 内，跨模块测试表夹具放在 `internal/testhelper/testdb/fixtures`。
- **迁移与表设计**：使用 `internal/infra/persistence/migrator/goose/` SQL 迁移，禁止 GORM `AutoMigrate`；不建物理外键，关系字段建显式索引；列默认值与 Go 零值一致。各模块维护自己所拥有表的 SQL 迁移，仍由统一 Goose 入口运行。

### 存储、缓存与日志表
- **缓存与文件**：复用平台实现，业务包禁止自建缓存目录或旁路存储后端。文件摄取统一走 `upload.Ingest`（`PolicyCreate` / `PolicyDedupNewRecord` / `PolicyResolveExisting`），删除走 `upload.Remove` / `RemoveOwned`；写入上传表和上传统计由上传模块负责。
- **日志与分析表**：节点/用户访问日志、可观测时序统一走 `internal/repository/logstore`（控制面仅 `allowedLogstoreModules` 白名单模块允许导入），禁止 `apps` 或控制面模块直连 ClickHouse 驱动、`db.ChConn`/`db.ChDB`，或绕过 `logstore` 访问 `infra/persistence` 内部子包（`batchwriter`、`idgen` 除外，详见 `of-logstore`）。

### 路由、装配与事件解耦
- `router.go` 仅做高层分发，禁止直接挂载业务 Handler。
- **禁 `init()` 隐式注册**：任务 Handler、推送事件、域监听、完成钩子等跨模块集成，统一在 `internal/platform/bootstrap` 定义 `Register*`，并于 `cmd/server/cli/*.go` 显式装配（单测按需显式调用 `bootstrap.RegisterTasks()` / `RegisterPushDomainEvents()`）。
- **初始化顺序**：API/`all` 模式下，`bootstrap.Init` 必须在 `RegisterPushDomainEvents()` **之后**调用。
- **域事件解耦**：核心业务（如 `oauth`、`user`、`internal/controlplane/*`）禁止直接 `import` `push`/`custom_events` 或传输层（`websocket`/`agent`），须经 `internal/listener` 发域事件并由 `internal/platform/bootstrap` 订阅。

### Handler、API 响应与中间件
- **职责分离**：Handler 仅做参数绑定 → 调 logic / 控制面模块用例 → 返回 `response.OK` / `OKNil` / `Abort*`，且必须具备完整 Swagger 注释（`@Success 200` 用具体类型或 `response.Any`，声明所有 `@Failure`）。`logics.go` 与控制面用例接收 `context.Context` 并返回 `(res, error)`，**严禁**依赖 `*gin.Context` 或调用 `Abort*` / `c.JSON`（参考 `internal/apps/user/logics.go`）。
- **API 客户端代码生成**：改动 `tools/codegen/api-clients.json` 所列 tag 的后端契约或扩面新域时，先读 `of-new-api` skill 并运行 `make swagger`；严禁手改 `generated/`（由 `make code-check` 守卫）。
- **响应信封**：统一 `{ "error_msg": "", "data": ... }`，分页 `{ total, results }`（超大数据集可用游标分页）。成功固定 HTTP 200；失败仅允许 `response.Abort*`（见 `/internal/shared/response/abort.go`）+ `errs.go` camelCase 常量 + `ErrorHandlerMiddleware`，严禁暴露底层驱动错误/堆栈、手写 `gin.H` 或 `c.JSON(..., response.Err(...))`。
- **中间件**：全局挂载 `gin.Recovery()`、`otelgin`、日志、session；鉴权错误同守响应规范（`oauth.LoginRequired()` → Unauthorized；`admin.LoginAdminRequired()` → NotFound；`cap.VerifyMiddleware` → Unauthorized）。

### 日志、配置与测试
- **日志**：DB/Redis/第三方/IO 等运行时错误在 Handler 或 logic 抑制边界用 `pkg/logger`（带 `ctx`）仅记录一次，吞错或转通用响应前必记日志；禁止 `_ = err` 静默丢弃重要错误（best-effort 忽略须加注释）。
- **配置**：运行时只读 `config.Config`，禁止 `os.Getenv()`；获准新增配置时同步更新 `config.example.yaml`、`.env.example` 与 `internal/infra/config/model.go`。
- **测试**：临时目录只用 `t.TempDir()`，禁止硬编码相对路径写源码树；SQLite 与 PostgreSQL 双库迁移/一致性回归复用 `internal/testhelper/testdb`（`ForEachMigratedDB` / `fixtures`）。并发测试必须使用同步屏障（如 channel / `WaitGroup`）建立确定的 happens-before 顺序，禁止与后台消费协程竞态或依赖脆弱时间窗口。禁止编写提交表面的,无用单元测试,例如属性赋值,组件文字等.

---

## 前端规范

- **参考基准**：Next.js API 以 `node_modules/next/dist/docs/` 为准；界面与代码结构对齐 `frontend/app/(main)/admin/demo`、`admin/users`、`pages`、`admin/database`。

### 界面结构与交互决策（先 `product-design` 后 `ui-design`，冲突时以本节为准）
1. **路由形态**：顶层核心资源用**独立一级页**；同实体并行视角用 **Tab 页签**（每个 Tab 拆独立文件，`page.tsx` 只管 Tabs 状态，禁止同名空壳转发）；复杂配置/规则编辑器/深度详情用**二级页面**（`detail`/`editor`/`preview`/`[id]`，支持刷新直达与返回）。单文件超 ~600 行或职责过重时拆至邻近 `components/`；多路由共享骨架须抽配置驱动组件，禁止整页复制。
2. **交互容器**：高频单字段启停用行内操作（`ListActionSwitch`）；不可逆危险确认或 ≤5 项字段快速操作用 `Dialog` / `ConfirmDialog`（严禁弹窗套弹窗，可逆常规操作不滥用确认框）；需保留列表上下文的中等详情/筛选用 `Sheet`；多区块重度编排用独立页。
3. **层级与密度**：每视图仅突出一个主 CTA；首屏列表仅放标识、状态（`StatusBadge`）、核心指标与操作，长文本/原始载荷/低频字段收进详情或 `KeyValueGrid`。**拒绝卡片墙**——结构化数据用 `DataTableFrame`（数字/ID 加 `tabular-nums` 或 `font-mono`），简单集合用紧凑列表，时序观测用 ECharts。全局/阈值/凭据配置归入 `/admin/settings`、`/admin/system` 或各域 `settings`。
4. **状态闭环**：工具栏固定「左标题/筛选、右主按钮」；完整覆盖 `LoadingState*`、`EmptyState*`/`EmptyInline`（区分「无数据」与「筛选无结果」）、`ErrorDisplay`/`ErrorInline`/`ErrorPage`，完成后按 `ui-design` 的 `Audit` 与 `Break` 自检。

### 组件目录与复用
- 优先从 `@/components/common` 导入通用组件（`PageContainer`、`PageHeader`、`SectionCard`、状态组件、`ConfirmDialog`、`DataTableFrame`、`SearchInput`、`StatusBadge`、`KeyValueGrid`、`ListActions*`、`FileMimeIcon`、`FileImagePreview`、`BrandMark`、`LanguageSwitcher`）。**禁止**在业务页手写 `<AlertDialog>` 确认框、带清除搜索框或圆点/硬编码状态标签。
- **目录边界**：跨页通用放 `components/common/`，应用壳层/全局导航放 `components/layout/`，shadcn 原语放 `components/ui/`，图表放 `components/data/`，单路由专属放邻近 `components/`（禁止跨业务域反向导入内部组件，禁止留零引用组件或 `"comingSoon"` 占位）。

### 视觉令牌与扁平虚线风格
- **页面壳层**：根容器用全宽 `PageContainer`（禁止页面级 `max-w-*` 限宽）；标题用 `PageHeader`（`lucide-react` 图标 `size-5 text-primary` 直接放置，禁套背景框；`h1` 为 `text-2xl font-semibold tracking-tight`）。图标统一用 `lucide-react` 的 `size-*`。
- **虚线无阴影**：语义色走 `globals.css` 变量，变体不足时在 `components/ui/` 扩展（如 `Button` 的 `dashed`/`xs`、`Badge` 的 `success`/`warning`/`info`/`neutral`）。`<Card>`、`<SectionCard>`、`<DataTableFrame>` 及自定义容器统一 `border border-dashed` 且无阴影。
- **样式红线**：严禁在业务 `className` 或图表中硬编码色值/渐变文字；严禁给非浮层容器加 `shadow-*`、`backdrop-blur-*` 或实线立体边框（`Dialog`/`Sheet`/`Popover`/菜单等浮层除外）。
- **图表**：统一用 `frontend/components/data/chart-theme.ts` 的 `useChartThemePalette()` 取色，tooltip HTML 必须经 `escapeChartHtml()` 转义。

### 列表行内操作
- 统一复用 `ListActions`、`ListActionButton`、`ListActionSwitch`（`scale-75`），参考 `/admin/users`。
- 操作项采用单行紧凑排列（`gap-0.5 whitespace-nowrap`）的**纯图标按钮**（`variant='ghost' size='icon' size-6`，图标 `size-3`），配齐 `Tooltip` 与 `aria-label`（链接附 `sr-only`），危险操作设 `tone='destructive'`。表格操作列 `align='center'`，卡片列表末尾 `align='end'`，可点击行操作区须 `stopPropagation`。**禁止**文字按钮、图标+文字、换行或用 `...` 下拉菜单隐藏常用操作。

### 公共工具、Service 与副作用
- **工具复用**：统一使用 `frontend/lib/utils.ts`（`getErrorMessage`、`copyTextToClipboard`、`safeRedirectTarget`、`formatDateTime`）、`usePublicConfig()`、`parseMenuDisplayConfig`（`openflare-nav.ts`）、`getApiBaseUrl()`；禁止重复封装、在 `<RequireAdminAuth>` 内重复写鉴权跳转，或删除后用 `window.location.href` 刷新（改用 `router.replace`/`push`）。
- **副作用红线**：禁止在模块顶层执行 `setInterval` 等持久副作用（须在读写路径惰性清理，防污染单测导入）。
- **Services**：按 `frontend/lib/services/<name>/{types.ts, <name>.service.ts, index.ts}` 组织（OpenFlare 业务放 `services/openflare/` 并经 `services/index.ts` 注册）；继承 `BaseService`，领域类型放 `types.ts`；已接入域优先复用 `frontend/lib/services/generated/`；传给 `queryFn`/`mutationFn` 用箭头函数保留 `this`。

### 国际化、文案与校验
- **i18n**：基于 `next-intl`（无 URL 前缀），支持 `zh-CN`、`en`、`ru`（默认 `en`）。严禁组件硬编码文案；仅修改 `frontend/messages/fragments/` 下各模块文件，根 JSON 通过 `node scripts/merge-i18n-fragments.mjs` 生成，禁止手改。
- **文案风格**：三语文案同步校对，统一采用正式、客观、克制的专业书面语（英文/俄文禁用 `you've` 等缩写及对话腔），并用 `Humanizer` skill 润色，保持占位符与富文本标签一致。
- **测试定位器**：禁止通过显示名定位组件或控件，统一使用稳定 `data-testid` 或结构化选择器（由 `pnpm check:test-locators` 阻断）。
- **测试基建规范**：jsdom 缺失的全局 DOM API（如 `scrollIntoView`、`hasPointerCapture`、`Range.prototype.getClientRects` 等）统一收口在 `frontend/tests/setup.ts`，严禁在单个 `it()` 用例内临时给全局原型打补丁；测试消息上下文优先基于完整 locale 词典扩展，避免手写残缺 `messages` 引发 `MISSING_MESSAGE`。
- **前端验证**：动画组件测试包裹 `<MotionConfig reducedMotion="always">`，动态文案断言用 `getRuntimeTranslator()` 或 `createTranslator`。在 `frontend/` 下按改动范围执行：`pnpm vitest run <相关测试>`、`pnpm exec tsc --noEmit --jsx preserve`、`pnpm check:i18n`、`pnpm check:test-locators`、`pnpm lint`、`pnpm format:check`；**修改 `frontend/messages/`、公共 UI 组件或共享测试基建时，必须跑全量 `pnpm vitest run`**；涉及路由/构建/公共基建时跑 `pnpm build`（低 `pids.max` 容器用 `taskset -c 0-3 pnpm build`）。