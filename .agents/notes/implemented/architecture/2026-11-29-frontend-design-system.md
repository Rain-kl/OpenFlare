# Agent Note: 前端组件库与设计语言收敛

Status: implemented

## Problem

前端治理前，全站布局与状态表达靠各页面手写内联样式复制：标题区反复出现 `flex items-center gap-2` + `size-5 text-primary` + `h1.text-2xl`，表格容器反复拼 `border border-dashed shadow-none rounded-lg overflow-hidden bg-background`，状态标签硬编码 `bg-emerald-500/10 text-emerald-600`、`bg-blue-500/10 text-blue-600` 这类原始 Tailwind 色值，尽管 `globals.css` 已经定义了 `--success` / `--warning`。

`components/common/` 把通用 UI 组件（`list-actions.tsx`、`file-image-preview.tsx`、`language-switcher.tsx`）和业务页面模块（`docs/`、`home/`、`settings/`、`user/`、`general/`、`brand/`）混放在一起，没有统一导出入口。任何一次视觉调整都要改几十个页面——典型的霰弹式修改。

`components/ui/` 里还躺着 7 个零引用组件（`accordion`、`aurora-background`、`carousel`、`context-menu`、`drawer`、`pagination`、`slider`），`animate-ui/` 下除 3 个图标外全部冗余；`lib/utils.ts` 残留上游模板的 `generateTransactionCacheKey`，`formatDateTime` 与 `i18n/format.ts` 重复实现且硬编码 `Asia/Shanghai`。

## Decision

**建立项目级复合组件库**，落在 `frontend/components/common/`，由 `index.ts` 统一导出：`PageContainer` / `PageHeader`（页面主容器与标题行）、`SectionCard`（虚线扁平分块卡片）、`StatusBadge`（语义 `tone` 驱动状态与脉动圆点）、`SearchInput`、`EmptyState`、`ConfirmDialog`、`DataTableFrame`（工具栏 + 虚线边框 + 分页脚）、`KeyValueGrid`（详情页键值网格）。

**设计令牌在原语层收敛**：`globals.css` 补 `--info` / `--color-info`；`button.tsx` 去掉 `outline` 的 `shadow-xs`、新增 `dashed` 扁平虚线变体与 `xs` 尺寸；`badge.tsx` 新增 `success` / `warning` / `info` / `neutral` 语义变体。业务页面不再直接写原始色值。

**图表主题单一来源**：`components/data/chart-theme.ts` 的 `useChartThemePalette()` 是 tooltip、坐标轴、系列色的唯一来源，`trend-chart` / `rank-card` / `rank-chart` 都必须消费它，禁止硬编码 Hex。

**工具函数单一实现**：`formatDateTime` 直接 re-export `@/i18n/format`，时区由运行时上下文决定，不再硬编码。

**死代码即删**：零引用的 UI 组件、`animate-ui` 未用分支、`lib/utils.ts` 中 0 调用的函数一律物理删除，不保留"以后可能用"的兼容层。

**质量门禁**：`tsc --noEmit`、`eslint --max-warnings 0`、`biome format:check`、`check:i18n`、`vitest run`、生产 `build` 五项必须同时通过；测试只覆盖公共接口与用户交互边界，删除断言配置项个数、静态文案字面量这类脆弱测试。

## Alternatives considered

**继续在 `components/ui/` 里加变体，不建复合组件层**。shadcn 原语层能吸收一部分重复（如 `dashed` 按钮变体），但 `PageHeader`、`DataTableFrame` 这类组合涉及 5–8 个原语的固定搭配，放在原语层会让每个页面仍然重复组合逻辑。复合层是必要的，原语层只负责令牌与变体。

**引入第三方设计系统（Mantine / Ant Design）**。能一次性获得完整组件与主题，但会与现有 shadcn + Tailwind 令牌体系冲突，且需要重写全部页面；治理目标是消除重复而不是更换栈。

**保留未引用组件以备将来**。代价是每次视觉调整都要判断"这个文件要不要跟着改"，且 IDE 全局搜索被噪声污染。删除后需要时从 git 历史取回，成本低于长期维护。

## Consequences

收益：视觉调整从"改几十个页面"变成"改一个组件"；语义 `tone` 取代硬编码色值后，暗色主题与 `--info` 这类新增令牌自动生效；`check:i18n` 覆盖 3 种语言共 6,000+ 键，文案漂移能在 CI 拦住。

代价：复合组件一旦变更会同时影响所有页面，必须保持向后兼容或一次性全量迁移；`DataTableFrame` 这类组件封装了工具栏与分页的组合约定，个别页面需要跳出约定时只能局部覆盖，会重新引入少量重复。

验证：组件库单测（`tests/unit/ui-kit.test.tsx`）与 `utils.test.ts` 从公共接口覆盖核心组件与 `safeRedirectTarget`；最终门禁为 82 个测试文件 / 395 个用例、`tsc` 0 错误、Biome 727 文件合规、Next.js 79 个静态页面构建成功。
