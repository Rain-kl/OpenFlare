# AGENTS.md

## Skills（匹配任务时必读）

| Skill | 何时使用 |
| :--- | :--- |
| `of-new-api` | 业务 API、Handler、服务层、路由注册 |
| `of-new-async-task` | Asynq 任务、定时任务、TaskHandler、任务元数据 |
| `of-new-setting` | 系统/业务/公开设置、`/admin/system`、`/admin/settings` |
| `of-database-migration` | 表结构、goose 迁移（PG/SQLite/ClickHouse）、seed |
| `of-logstore` | 日志/分析用途表、`internal/repository/logstore`、切换日志主库、PG/SQLite 回落 |
| `of-clickhouse-batchwriter` | CH 批量写入、batchwriter、分析表 flush/背压 |
| `of-file-upload` | 上传/摄取、`upload.Ingest`、文件访问、`w_uploads` |
| `of-cache-framework` | 业务缓存（RAM/Redis/DB）、失效、多节点同步 |
| `of-push-notification` | 通知推送事件、统一触发器、带推送的业务 |
| `of-release-guide` | Version Bump 双语提交信息（中英文以 `---` 分隔） |
| `shadcn` | 添加/修改/组合 shadcn/ui 组件 |
| `Humanizer` | 系统文案, 文档编写, 前端提示任何文字性的增删改查 |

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

信封：`{ "error_msg": "", "data": ... }`。成功 `error_msg` 空、`data` 为载荷；失败 `data` 为 `null`。分页：`data: { total, results }`。

**成功**（始终 HTTP 200）：

```go
c.JSON(http.StatusOK, response.OK(data))
c.JSON(http.StatusOK, response.OKNil())
```

**失败**：仅用 `response.Abort*`（挂 `c.Errors` 并 `Abort`，由 `ErrorHandlerMiddleware` 统一写出并记 OTel）,阅读/internal/shared/response/abort.go使用已有函数

中间件同规则（`oauth.LoginRequired` → Unauthorized；`admin.LoginAdminRequired` → NotFound；`cap.VerifyMiddleware` → Unauthorized）。

- 用户可见错误：模块内 `errs.go` 的 camelCase 字符串常量；禁止向客户端暴露驱动错误/堆栈。
- `response.Err` 仅供中间件构造 JSON，业务禁止用于 `c.JSON`。

**禁止**：`c.JSON(200, response.Err(...))`；Handler 直接 `c.JSON(4xx/5xx, response.Err(...))`；手写 `gin.H` 错误体；在 `logics.go` 里 `Abort*`。

Swagger：`@Success 200` 用具体类型或 `response.Any`；每个可能 Abort 状态声明 `@Failure`。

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
- 单文件 > ~600 行或状态过重时拆至邻近 `components/`；目录拆分参考 `/admin/database`。多路由共享同一页面骨架（如 `responses` 编辑器/预览）时应抽取共享视图组件并用配置驱动，**禁止**整页复制样板代码。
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
