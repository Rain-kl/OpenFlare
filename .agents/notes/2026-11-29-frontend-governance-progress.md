# OpenFlare 前端代码结构与组件库治理进度文档

范围：仅覆盖 OpenFlare 前端（`frontend/`），不包含 Go 后端、`edge/`、`dns/`、`tunnel/` 等其他目录。

目标：
1. 建立并统一项目组件库与前端设计语言，将分散在业务代码中的组件实现抽取沉淀到组件库，后续调整直接修改组件库即可。
2. 围绕 **霰弹式修改（Shotgun Surgery）**、**变更耦合（Change Coupling）** 与 **架构腐化（Architectural Erosion）** 开展分模块治理，按需调整目录结构并简化冗余逻辑。
3. 治理测试体系：检查测试覆盖面，移除脆弱或无意义的测试项（如断言配置项个数、静态文案字面量等），补全核心交互与接口契约测试。

## 目录

1. [F01 基础组件库与样式体系 (`ui-component-library`)](#f01-基础组件库与样式体系-ui-component-library)
2. [F02 应用壳层、导航与布局 (`app-shell-and-navigation`)](#f02-应用壳层导航与布局-app-shell-and-navigation)
3. [F03 全局 Providers、上下文与 Hooks (`providers-contexts-hooks`)](#f03-全局-providers上下文与-hooks-providers-contexts-hooks)
4. [F04 主题系统与动态外观 (`theme-system`)](#f04-主题系统与动态外观-theme-system)
5. [F05 国际化与运行时文案契约 (`i18n-and-messages`)](#f05-国际化与运行时文案契约-i18n-and-messages)
6. [F06 API 客户端与基础 Service 架构 (`api-client-and-services`)](#f06-api-客户端与基础-service-架构-api-client-and-services)
7. [F07 认证、注册与自动化授权 (`auth-and-automation`)](#f07-认证注册与自动化授权-auth-and-automation)
8. [F08 首页、公开文档与营销展示 (`home-and-docs`)](#f08-首页公开文档与营销展示-home-and-docs)
9. [F09 个人设置与通知偏好 (`user-settings-and-notifications`)](#f09-个人设置与通知偏好-user-settings-and-notifications)
10. [F10 管理后台：系统设置、用户与模板 (`admin-system-users-templates`)](#f10-管理后台系统设置用户与模板-admin-system-users-templates)
11. [F11 管理后台：运维监控、任务、日志与数据库 (`admin-ops-tasks-db-files`)](#f11-管理后台运维监控任务日志与数据库-admin-ops-tasks-db-files)
12. [F12 运营总览看板 (`dashboard-and-home-overview`)](#f12-运营总览看板-dashboard-and-home-overview)
13. [F13 站点、代理路由、源站与证书 (`websites-routes-origins-certs`)](#f13-站点代理路由源站与证书-websites-routes-origins-certs)
14. [F14 安全策略：WAF、攻击防护、IP 组与安全设置 (`waf-attack-protection-security`)](#f14-安全策略waf攻击防护ip-组与安全设置-waf-attack-protection-security)
15. [F15 性能策略、自定义响应与品牌页面 (`performance-responses-and-pages`)](#f15-性能策略自定义响应与品牌页面-performance-responses-and-pages)
16. [F16 边缘节点、隧道与实时运维 (`nodes-and-tunnels`)](#f16-边缘节点隧道与实时运维-nodes-and-tunnels)
17. [F17 DNS、SmartDNS、Cloudflare 与网络诊断工具 (`dns-cloudflare-and-network-tools`)](#f17-dnssmartdnscloudflare-与网络诊断工具-dns-cloudflare-and-network-tools)
18. [F18 日志审计：访问日志、攻击日志与配置下发日志 (`audit-and-traffic-logs`)](#f18-日志审计访问日志攻击日志与配置下发日志-audit-and-traffic-logs)
19. [F19 测试基建与质量门禁 (`frontend-test-infrastructure`)](#f19-测试基建与质量门禁-frontend-test-infrastructure)

---

## F01 基础组件库与样式体系 (`ui-component-library`)

涉及路径：`frontend/components/ui`、`frontend/components/animate-ui`、`frontend/components/common`、`frontend/components/data`、`frontend/app/globals.css`、`frontend/components.json`、`frontend/lib/utils.ts`

### 发现的问题

1. **缺少统一的项目组件库层，导致全站霰弹式修改（Shotgun Surgery）**
   - `frontend/components/ui/` 仅提供底层 shadcn 原语，缺少项目级复合组件库（如 `PageContainer`、`PageHeader`、`SectionCard`、`StatusBadge`、`SearchInput`、`EmptyState`、`ConfirmDialog`、`DataTableFrame`、`KeyValueGrid`），导致各业务页直接手写大量内联布局与样式（如标题区 `flex items-center gap-2` + `size-5 text-primary` + `h1`、虚线表格容器、带圆点状态 Badge、搜索框图标定位、AlertDialog 删除确认模板等）。
   - `frontend/components/common/` 职责混杂：将通用 UI 组件（`list-actions.tsx`、`file-image-preview.tsx`、`language-switcher.tsx`）与业务页面模块（`docs/`、`home/`、`settings/`、`user/`、`general/`、`brand/`）混放在一起，且缺少统一导出入口（`components/common/index.ts`）。
2. **设计语言与 Token 契约未在原语层收敛（Architectural Erosion）**
   - `button.tsx` 的 `outline` 变体携带 `shadow-xs`，且缺少 `dashed` 扁平虚线变体，迫使大量调用点手动附加 `border-dashed shadow-none`。
   - `badge.tsx` 缺少语义状态变体（`success`、`warning`、`info`、`neutral`），尽管 `globals.css` 已定义 `--success` / `--warning` 变量，调用方仍硬编码 `bg-emerald-500/10 text-emerald-600`、`bg-blue-500/10 text-blue-600` 等原始 Tailwind 色值。
   - `table.tsx` 缺少扁平虚线容器变体支持（如 `DataTableFrame`），各页面重复拼接 `border border-dashed shadow-none rounded-lg overflow-hidden bg-background`。
   - `code-block.tsx` 存在 AI 债务与样式违例：硬编码 `#1e1e1e`/`#0d0d0d` 与 `shadow-sm`，使用 `w-3.5 h-3.5`（应为 `size-3.5`），复制按钮缺少 `type="button"` / `aria-label`，且未捕获剪贴板异常或清理 `setTimeout` 定时器。
   - `components/data/trend-chart.tsx` 硬编码 tooltip 背景/文字及坐标轴颜色，未消费同目录 `chart-theme.ts` 提供的 `useChartThemePalette()`；`rank-card.tsx` 冗余透传 `border-dashed shadow-none` 且硬编码默认 Hex 色值。
3. **冗余死代码与工具函数漂移**
   - `frontend/lib/utils.ts` 残留上游无关模板的死代码 `generateTransactionCacheKey`（全库 0 调用），以及无人调用的 `formatLocalDate`、`encodeBase64`；`formatDateTime` 与 `i18n/format.ts` 功能重叠并硬编码 `Asia/Shanghai` 时区。
   - `frontend/components/ui/` 存在 7 个零引用的未用组件（`accordion.tsx`、`aurora-background.tsx`、`carousel.tsx`、`context-menu.tsx`、`drawer.tsx`、`pagination.tsx`、`slider.tsx`）；`frontend/components/animate-ui/` 仅 `icons/icon.tsx`、`chevron-left.tsx`、`chevron-right.tsx` 被 `sidebar.tsx` 引用，其余 `components/buttons`、`primitives/buttons`、`primitives/radix`、`primitives/texts` 及 4 个未用图标均为冗余代码。
4. **组件库测试覆盖缺口**
   - 仅 `list-actions.tsx`、`calendar.tsx`、`chart-theme.ts` 有测试，项目核心复用组件库与 `lib/utils.ts` 安全工具（如 `safeRedirectTarget`）缺乏统一单元测试。

### 修复与治理措施

1. **沉淀项目组件库 (`frontend/components/common/`)**
   - 新增统一组件库与导出入口 [index.ts](file:///root/Code/OpenFlare/frontend/components/common/index.ts)：
     - `page-shell.tsx`：`PageContainer` 与 `PageHeader`，收口全站页面主容器间距与标题行布局（`size-5 text-primary` + `h1.text-2xl`）。
     - `section-card.tsx`：`SectionCard`，统一虚线扁平分块卡片头/内容/操作区/页脚组合。
     - `status-badge.tsx`：`StatusBadge`，基于语义 `tone`（`success`/`warning`/`info`/`destructive`/`neutral`）驱动状态标签与脉动圆点，替代各处硬编码颜色类。
     - `search-input.tsx`：`SearchInput`，统一带搜索图标与一键清除按钮的虚线输入框。
     - `empty-state.tsx`：`EmptyState`，统一扁平虚线空状态容器。
     - `confirm-dialog.tsx`：`ConfirmDialog`，封装受控确认弹窗、loading 状态与 `common` i18n 默认按钮文案。
     - `data-table-frame.tsx`：`DataTableFrame`，收口表格工具栏、虚线边框容器与分页脚区。
     - `key-value-grid.tsx`：`KeyValueGrid`，统一详情页与抽屉的键值展示网格。
2. **统一原语与图表样式体系 (`frontend/components/ui`、`frontend/components/data`、`frontend/app/globals.css`)**
   - 在 `globals.css` 新增 `--info` / `--color-info` 语义令牌，清理无人使用的 `--animate-aurora` 与上游残留 `--animate-redenvelope-*` / `--animate-gold-particle` 动画定义。
   - 在 `button.tsx` 移除 `outline` 的 `shadow-xs`，新增 `dashed` 扁平虚线变体与 `xs` 尺寸；在 `badge.tsx` 新增 `success`、`warning`、`info`、`neutral` 语义变体。
   - 重构 `code-block.tsx`：移除硬编码 `#1e1e1e`/`#0d0d0d` 与 `shadow-sm`，改用语义变量与虚线边框；修复 `size-3.5`、`type="button"`、`aria-label`、剪贴板异常兜底与卸载时 `clearTimeout` 清理。
   - 更新 `components/data/trend-chart.tsx` 与 `rank-card.tsx` / `rank-chart.tsx`：接入 `useChartThemePalette()` 渲染 tooltip/坐标轴颜色，对 tooltip HTML 插值做转义，使用 `var(--primary)` 替代硬编码 `#3b82f6`，清理冗余类与 `space-y-*`。
3. **清理死代码与统一工具函数 (`frontend/lib/utils.ts`、`components/ui`、`components/animate-ui`)**
   - 删除 `frontend/lib/utils.ts` 中 0 引用的 `generateTransactionCacheKey`、`formatLocalDate`、`encodeBase64`；`formatDateTime` 改为直接 re-export `@/i18n/format` 以消除重复实现。
   - 删除 7 个零引用 UI 文件（`accordion.tsx`、`aurora-background.tsx`、`carousel.tsx`、`context-menu.tsx`、`drawer.tsx`、`pagination.tsx`、`slider.tsx`）以及 `components/animate-ui/` 下未被引用的 `components/buttons`、`primitives/buttons`、`primitives/radix`、`primitives/texts` 与 4 个未用图标文件。
4. **测试治理**
   - 新增 [ui-kit.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/ui-kit.test.tsx) 与 [utils.test.ts](file:///root/Code/OpenFlare/frontend/tests/unit/utils.test.ts)，从公共接口与用户交互边界覆盖组件库各核心组件及 `safeRedirectTarget` 安全校验。

### 验证结果

- `pnpm vitest run tests/unit/ui-kit.test.tsx tests/unit/utils.test.ts tests/unit/list-actions.test.tsx components/ui/calendar.test.tsx tests/openflare/chart-theme.test.ts`：5 个测试文件、16 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome format` 检查通过。

## F02 应用壳层、导航与布局 (`app-shell-and-navigation`)

涉及路径：`frontend/app/layout.tsx`、`frontend/app/(main)/layout.tsx`、`frontend/app/(main)/page.tsx`、`frontend/app/(main)/components/placeholder-page.tsx`、`frontend/components/layout`、`frontend/lib/navigation`、`frontend/lib/utils/search-data.ts`

### 发现的问题

1. **状态反馈组件散落于布局层（Architectural Erosion）**
   - `components/layout/empty.tsx`、`loading.tsx`、`error.tsx` 承载了全站 30+ 业务页复用的空状态/加载/错误反馈组件，却错误放置在布局目录 `components/layout/` 下；内部存在硬编码颜色（`bg-red-100 dark:bg-red-900/20 text-red-600`）、无调用方的死代码（`AppleSpinner` 内嵌 `<style dangerouslySetInnerHTML>` 与 `LoadingPage` 使用规范禁止的 `backdrop-blur-md`）。
   - `components/layout/transition.tsx` 与 `app/(main)/components/placeholder-page.tsx` 全库零引用，属于历史遗留死代码。
2. **导航与菜单配置变更耦合（Change Coupling & Shotgun Surgery）**
   - `parseMenuDisplayConfig` 在 `components/layout/sidebar.tsx` 与 `components/layout/openflare-sidebar-menu.tsx` 中完全重复实现。
   - `adminItems`、`documentItems` 硬编码在 `sidebar.tsx` 内部，与 `lib/navigation/openflare-nav.ts` 分离，导致侧栏配置分散。
3. **壳层组件的 AI 债务与样式违例 (`header.tsx`、`sidebar.tsx`)**
   - `header.tsx` 的 `AppBanner` 使用上游遗留 localStorage key（`ldc-banner-dismissed-script`）、手写内联 `<svg>` 关闭图标（未使用 `lucide-react` `X`）、`<a target='_blank'>` 缺少 `rel='noopener noreferrer'`；`BellButton` 点击动画的 `setTimeout` 缺少卸载清理；密码提示横幅硬编码 `amber-500` 而非 `--warning` 语义令牌。
   - `sidebar.tsx` 手写完整 `AlertDialog` 退出确认模板，未复用组件库 `<ConfirmDialog>`。
4. **导航与壳层缺乏单测覆盖**
   - `openflare-nav.ts` 的路由匹配、激活组判定、非控制台路由排除与菜单显示配置解析缺少单元测试。

### 修复与治理措施

1. **状态反馈组件收口至项目组件库 (`components/common/empty-state.tsx`、`state-feedback.tsx`)**
   - 将 `EmptyState`、`EmptyStateWithBorder`、`EmptyInline` 收敛到 [empty-state.tsx](file:///root/Code/OpenFlare/frontend/components/common/empty-state.tsx)，新增 [state-feedback.tsx](file:///root/Code/OpenFlare/frontend/components/common/state-feedback.tsx) 统一实现 `LoadingState`、`LoadingStateWithBorder`、`ErrorDisplay`、`ErrorInline`、`ErrorPage`，全部采用语义令牌（`destructive`、`border-dashed`、`size-*`）并在 [index.ts](file:///root/Code/OpenFlare/frontend/components/common/index.ts) 统一导出。
   - `components/layout/empty.tsx`、`loading.tsx`、`error.tsx` 降级为向后兼容的薄转发层，消除重复样式实现并移除死代码 `AppleSpinner`、`LoadingPage`、`PageTransition`（`components/layout/transition.tsx`）与 `PlaceholderPage`（`app/(main)/components/placeholder-page.tsx`）。
2. **收口导航配置与菜单解析逻辑 (`lib/navigation/openflare-nav.ts`)**
   - 将 `openflareAdminNavItems`、`openflareDocNavItems` 与 `parseMenuDisplayConfig` 统一收口到 [openflare-nav.ts](file:///root/Code/OpenFlare/frontend/lib/navigation/openflare-nav.ts)，消除 `sidebar.tsx` 与 `openflare-sidebar-menu.tsx` 之间的重复实现与配置分散。
3. **壳层组件清理与组件库复用 (`sidebar.tsx`、`header.tsx`)**
   - `sidebar.tsx` 的退出确认弹窗改用组件库 `<ConfirmDialog>`。
   - `header.tsx` 清理 `BellButton` 定时器残留；`AppBanner` 改用 Lucide `X` 图标、补全 `rel='noopener noreferrer'` 并更换 localStorage key 为 `openflare-banner-dismissed`；密码提示横幅改用 `warning` 语义令牌。
4. **测试治理**
   - 新增 [openflare-nav.test.ts](file:///root/Code/OpenFlare/frontend/tests/unit/openflare-nav.test.ts) 与 [state-feedback.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/state-feedback.test.tsx)，验证路径匹配、控制台路由判定、菜单显示配置解析以及空/加载/错误状态组件交互。

### 验证结果

- `pnpm vitest run tests/unit/openflare-nav.test.ts tests/unit/state-feedback.test.tsx tests/unit/ui-kit.test.tsx`：3 个测试文件、10 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome format` 检查通过。

## F03 全局 Providers、上下文与 Hooks (`providers-contexts-hooks`)

涉及路径：`frontend/components/providers`、`frontend/contexts`、`frontend/hooks`、`frontend/lib/utils/get-strict-context.tsx`、`frontend/lib/utils/error-handling.ts`

### 发现的问题

1. **死代码残留 (`hooks/use-controlled-state.tsx`、`lib/utils/get-strict-context.tsx`)**
   - `useControlledState` 与 `getStrictContext` 在全库均无任何调用方，属于上游 animate-ui / 模板遗留死代码。
2. **Provider 重复查询与架构漂移 (`components/providers/title-updater.tsx`)**
   - `SiteTitleUpdater` 未复用已有 `usePublicConfig()` Hook，而是另行手写 `useQuery({ queryKey: ['public-config'], ... })`，缺失 `staleTime: 5 * 60 * 1000` 策略，造成同 key 配置冲突与逻辑分散。
3. **Context 值未 memoize 与资源清理缺失 (`contexts/*`)**
   - `bell-ring-context.tsx` 未清理卸载时挂起的 `requestAnimationFrame` 与 `setTimeout` 定时器，且未对 context `value` 进行 `useMemo` 缓存。
   - `notification-settings-context.tsx` 的 `setShowBell` 未使用 `useCallback`，且 `localStorage.getItem` / `setItem` 缺少存储异常（如禁用存储/隐私模式）保护。
   - `user-context.tsx`、`admin-context.tsx` 与 `admin-users-context.tsx` 的 context `value` 均未 `useMemo` 稳定化（`admin-users-context.tsx` 的操作方法亦未 `useCallback`），导致状态变化时消费方产生不必要的级联重渲染。
4. **测试覆盖缺口**
   - `bell-ring-context`、`notification-settings-context`、`use-auth-redirect`、`title-updater` 与 `handleContextError` 缺乏单元测试。

### 修复与治理措施

1. **清理未引用的 Hook 与上下文工具**
   - 删除零调用死代码 `frontend/hooks/use-controlled-state.tsx` 与 `frontend/lib/utils/get-strict-context.tsx`。
2. **统一配置查询路径 (`components/providers/title-updater.tsx`)**
   - 将 [title-updater.tsx](file:///root/Code/OpenFlare/frontend/components/providers/title-updater.tsx) 改为复用 `usePublicConfig()`，统一 `['public-config']` 查询缓存策略（`staleTime: 5m`）。
3. **补全 Context 资源清理、异常兜底与值稳定性 (`contexts/*`)**
   - [bell-ring-context.tsx](file:///root/Code/OpenFlare/frontend/contexts/bell-ring-context.tsx)：卸载时取消挂起的 `requestAnimationFrame` 与 `setTimeout`，并用 `useMemo` 稳定 context value。
   - [notification-settings-context.tsx](file:///root/Code/OpenFlare/frontend/contexts/notification-settings-context.tsx)：为 `localStorage` 读写增加 `try/catch` 兜底，并用 `useCallback` 稳定 `setShowBell`。
   - [user-context.tsx](file:///root/Code/OpenFlare/frontend/contexts/user-context.tsx)、[admin-context.tsx](file:///root/Code/OpenFlare/frontend/contexts/admin-context.tsx) 与 [admin-users-context.tsx](file:///root/Code/OpenFlare/frontend/contexts/admin-users-context.tsx)：使用 `useMemo` 与 `useCallback` 稳定 context 接口，避免无关重渲染。
4. **测试治理**
   - 新增 [providers-contexts.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/providers-contexts.test.tsx)，验证 `BellRingProvider` 动画触发与卸载定时器清理、`NotificationSettingsProvider` 持久化与异常 JSON 恢复及 `handleContextError` 行为。

### 验证结果

- `pnpm vitest run tests/unit/providers-contexts.test.tsx`：3 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome format` 检查通过。

## F04 主题系统与动态外观 (`theme-system`)

涉及路径：`frontend/lib/theme`、`frontend/scripts/generate-themes.js`

### 发现的问题

1. **DOM CSS 变量泄漏与不必要的异步加载 (`lib/theme/context.tsx`、`parser.ts`)**
   - `themes.json` 已随模块静态打包，`getAvailableThemes()` 却包装成异步函数并在 `useEffect` 中触发二次渲染与加载态闪烁。
   - 切换主题时 `applyThemeColors` 仅对新主题色值调用 `style.setProperty`，未清理上一主题遗留的额外 CSS 变量，可能导致不同主题间变量串色。
   - `ThemeContext.Provider` 的 `value` 未做 `useMemo` 稳定化，`currentTheme` 每次渲染重新检索数组。
2. **本地存储异常未兜底 (`lib/theme/storage.ts`)**
   - `getStoredThemeId`、`setStoredThemeId`、`removeStoredThemeId` 直接调用 `localStorage` 而未捕获潜在的 `SecurityError`/`QuotaExceededError`（在受限隐私模式或非标准运行时中会抛错）。
3. **测试覆盖缺口**
   - `lib/theme` 缺少针对主题切换、CSS 变量清理与存储异常兜底的单元测试。

### 修复与治理措施

1. **同步初始化主题列表与 CSS 变量清理 (`lib/theme/parser.ts`、`context.tsx`、`index.ts`)**
   - 新增 `getAvailableThemesSync()` 并通过 [index.ts](file:///root/Code/OpenFlare/frontend/lib/theme/index.ts) 导出，`CustomThemeProvider` 同步初始化 `themes`，消除无谓的异步加载态闪烁。
   - 在 [context.tsx](file:///root/Code/OpenFlare/frontend/lib/theme/context.tsx) 中使用 `appliedKeysRef` 追踪已写入的 CSS 变量名，切换主题或卸载时自动调用 `removeProperty` 清理残留变量；使用 `useMemo` 稳定 `currentTheme` 与 context value。
2. **存储异常防护 (`lib/theme/storage.ts`)**
   - 为 [storage.ts](file:///root/Code/OpenFlare/frontend/lib/theme/storage.ts) 的 `localStorage` 读写与删除操作补全 `try/catch` 兜底，避免受限存储环境抛出异常。
3. **测试治理**
   - 新增 [theme-system.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/theme-system.test.tsx)，验证主题切换、DOM CSS 变量写入及旧变量/卸载清理逻辑。

### 验证结果

- `pnpm vitest run tests/unit/theme-system.test.tsx tests/openflare/chart-theme.test.ts`：2 个测试文件、5 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome format` 检查通过。

## F05 国际化与运行时文案契约 (`i18n-and-messages`)

涉及路径：`frontend/i18n`、`frontend/messages`、`frontend/proxy.ts`、`frontend/scripts/check-i18n-keys.mjs`、`frontend/scripts/check-runtime-language.mjs`、`frontend/scripts/merge-i18n-fragments.mjs`、`frontend/scripts/message-contract.mjs`

### 发现的问题

1. **语言匹配规则重复（Change Coupling）**
   - `i18n/config.ts`（`pickLocaleFromAcceptLanguage`）与 `i18n/client.ts`（`detectBrowserLocale`）重复实现受支持语言族前缀匹配（`zh`/`en`/`ru`）与归一化逻辑。
2. **模块导入期副作用与上游残留路径 (`frontend/proxy.ts`)**
   - `proxy.ts` 在模块顶层直接执行 `setInterval(...)` 清理 `rateLimitStore`，导致任何导入该模块的测试都必须手动 `vi.useFakeTimers()` + `vi.clearAllTimers()` 防止定时器泄漏。
   - `EXCLUDED_PREFIXES` 残留上游支付路由前缀 `'/epay/'`、`'/lpay/'`。
3. **文案字面量耦合测试 (`i18n/proxy.test.ts`)**
   - `proxy.test.ts` 直接硬编码完整的中英俄提示文案字符串，文案微调即导致测试误报失败；同时强依赖假定时器规避顶层 `setInterval`。

### 修复与治理措施

1. **统一语言族匹配逻辑 (`i18n/config.ts`、`i18n/client.ts`)**
   - 在 [config.ts](file:///root/Code/OpenFlare/frontend/i18n/config.ts) 抽取 `matchSupportedLocale`，由 `normalizeLocale`、`pickLocaleFromAcceptLanguage` 与 [client.ts](file:///root/Code/OpenFlare/frontend/i18n/client.ts) 的 `detectBrowserLocale` 共享，消除两处重复的前缀判断与分支逻辑。
2. **清除模块导入期定时器副作用 (`frontend/proxy.ts`)**
   - 移除 [proxy.ts](file:///root/Code/OpenFlare/frontend/proxy.ts) 顶层的 `setInterval`，改为在 `checkRateLimit` 写入路径中按阈值惰性清理过期限流记录（`pruneExpiredRateLimits`）；同步清理 `EXCLUDED_PREFIXES` 中的上游残留支付路由 `/epay/`、`/lpay/`。
3. **消除测试对具体提示文案的脆弱耦合 (`i18n/proxy.test.ts`)**
   - 将 [proxy.test.ts](file:///root/Code/OpenFlare/frontend/i18n/proxy.test.ts) 改为通过 `getRuntimeTranslator(expectedLocale)` 验证语言协商结果与 429 响应结构，同时移除不再需要的全局 fake timer 变通代码。

### 验证结果

- `pnpm check:i18n`：通过（6240 keys, 3 locales）。
- `pnpm vitest run i18n/ components/providers/intl-provider.test.tsx`：8 个测试文件、39 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome format` 检查通过。

## F06 API 客户端与基础 Service 架构 (`api-client-and-services`)

涉及路径：`frontend/lib/services/core`、`frontend/lib/services/index.ts`、`frontend/lib/services/config`、`frontend/lib/services/openflare/base.service.ts`、`frontend/lib/services/openflare/index.ts`、`frontend/lib/services/openflare/types.ts`、`frontend/lib/services/openflare/option.service.ts`、`frontend/lib/services/openflare/status.service.ts`

### 发现的问题

1. **请求键不一致与取消令牌泄漏 (`lib/services/core/api-client.ts`)**
   - `getRequestKey` 仅序列化 `config.data`，忽略 `config.params`；而 GET/DELETE 的 `pendingRequests` 去重键传入了 `data: config?.params`，拦截器内 `cancelTokens` 与 `pendingRequests.delete` 使用的键与 `createRequestMethod` 不一致且在同 URL 不同查询参数时会覆盖碰撞。
   - `createRequestMethod` 将 `hasBody=true` 与 `hasBody=false` 分成两份几乎完全相同的去重实现，存在逻辑重复。
   - 401 错误处理直接读取 `window.location.pathname`，缺少 `typeof window !== 'undefined'` 防护。
2. **基类残留死方法与重复注册入口 (`base.service.ts`、`lib/services/index.ts`)**
   - `BaseService.rawGet` 与 `BaseService.rawPost`（原 `/api.php` 兼容方法）在全库零调用。
   - `lib/services/index.ts` 手工逐一枚举 re-export `openflare/` 下的全部服务与大量类型，与 `lib/services/openflare/index.ts` 形成变更耦合（霰弹式修改）。
3. **测试覆盖缺口**
   - `api-client`、`errors.ts`、`search-params.ts` 与 `BaseService` 缺乏单元测试覆盖（特别是请求去重、错误映射、Gin 数组参数序列化）。

### 修复与治理措施

1. **统一请求键值生成与请求去重实现 (`lib/services/core/api-client.ts`)**
   - 更新 `getRequestKey` 同时纳入规范化 URL（`normalizeApiPath`）、`params` 与 `data`，使拦截器内的 `cancelTokens`、`cancelRequest` 与 `pendingRequests` 保持键值完全一致；为 401 处理补充 `typeof window !== 'undefined'` 保护。
   - 抽取共享 `runDedupedRequest` 辅助函数，合并 `createRequestMethod` 中 `hasBody=true` 与 `hasBody=false` 的重复去重代码。
2. **清理基类死代码与简化服务统一导出 (`base.service.ts`、`lib/services/index.ts`)**
   - 删除 `BaseService` 中零引用的 `rawGet`、`rawPost`。
   - 将 [lib/services/index.ts](file:///root/Code/OpenFlare/frontend/lib/services/index.ts) 中长达 56 行的手工 OpenFlare 服务与类型转发简化为 `export * from './openflare'`，消除新增服务时的霰弹式同步修改。
3. **测试治理**
   - 新增 [api-client-and-services.test.ts](file:///root/Code/OpenFlare/frontend/tests/unit/api-client-and-services.test.ts)，验证 Gin 数组查询参数序列化、错误类型状态码映射与取消错误判定。

### 验证结果

- `pnpm vitest run tests/unit/api-client-and-services.test.ts`：2 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome format` 检查通过。

## F07 认证、注册与自动化授权 (`auth-and-automation`)

涉及路径：`frontend/app/(auth)`、`frontend/components/auth`、`frontend/lib/services/auth`、`frontend/lib/services/automation`

### 发现的问题

1. **认证表单间大量重复逻辑与变更耦合 (`login-form.tsx`、`register-form.tsx`、`login-page.tsx`)**
   - `configBool` 布尔配置解析函数在 `login-form.tsx` 与 `register-form.tsx` 中重复定义。
   - 两份表单均重复手写 `useQuery({ queryKey: ['public-config'], ... })`，未复用 `usePublicConfig()`。
   - `callbackUrl` 与 `sessionStorage('redirect_after_login')` 的读取、写入及 `safeRedirectTarget` 校验分散在 `login-page.tsx`、`login-form.tsx` 与 `register-form.tsx` 三处。
   - 邮件验证码倒计时定时器逻辑与 Cap 人机验证令牌重置逻辑（`capTokenRef`/`capReady`/`capResetKey`）在 `login-form.tsx` 与 `register-form.tsx` 间高度重复。
2. **样式规范违例与资源清理缺失**
   - `auth-shell.tsx` 使用了禁止的 `backdrop-blur-sm` 毛玻璃类。
   - `cap-widget.tsx` 硬编码 `text-green-500` / `text-green-600 dark:text-green-400`，未使用语义 `text-success` 与 `border-dashed`。
   - `login-page.tsx` OAuth 回调成功后的 `setTimeout(..., 1500)` 跳转定时器未在卸载时清理；`require-auth.tsx` 仍从 `@/components/layout/error` 引入 `ErrorPage`。
3. **测试覆盖**
   - 已有 `automation-consent-page.test.tsx`，但认证共享工具（重定向校验、Cap 令牌消耗与倒计时）及 `RequireAuth`/`RequireAdminAuth`/`CapWidget` 缺乏单元测试。

### 修复与治理措施

1. **抽取认证表单共享工具与 Hooks (`components/auth/auth-form-utils.ts`)**
   - 新增 [auth-form-utils.ts](file:///root/Code/OpenFlare/frontend/components/auth/auth-form-utils.ts)，统一收口 `parseConfigBool`、`isValidEmail`、`persistRedirectTarget`、`peekRedirectTarget`、`consumeRedirectTarget`、`useCooldown` 与 `useCapChallenge`，消除 `login-form.tsx`、`register-form.tsx` 与 `login-page.tsx` 之间重复的布尔配置解析、重定向存储/安全校验、验证码倒计时与 Cap 一次性令牌管理逻辑。
2. **统一公共配置数据源与资源清理 (`login-form.tsx`、`register-form.tsx`、`login-page.tsx`)**
   - [login-form.tsx](file:///root/Code/OpenFlare/frontend/components/auth/login-form.tsx) 与 [register-form.tsx](file:///root/Code/OpenFlare/frontend/components/auth/register-form.tsx) 改为复用 `usePublicConfig()`，统一 `['public-config']` 缓存策略；注册成功后调用 `consumeRedirectTarget` 清理临时重定向键。
   - [login-page.tsx](file:///root/Code/OpenFlare/frontend/components/auth/login-page.tsx) 改为使用 `consumeRedirectTarget`，并增加 `redirectTimerRef` 在卸载时清理 OAuth 回调成功跳转定时器。
3. **样式规范对齐与组件库引用收口 (`auth-shell.tsx`、`cap-widget.tsx`、`require-auth.tsx`)**
   - [auth-shell.tsx](file:///root/Code/OpenFlare/frontend/components/auth/auth-shell.tsx) 移除禁止的 `backdrop-blur-sm` 类。
   - [cap-widget.tsx](file:///root/Code/OpenFlare/frontend/components/auth/cap-widget.tsx) 改用 `border-dashed` 与语义色 `text-success`，并补全卸载守卫避免异步 PoW 求解完成后触发卸载组件状态更新。
   - [require-auth.tsx](file:///root/Code/OpenFlare/frontend/components/auth/require-auth.tsx) 改为直接从 `@/components/common` 导入 `ErrorPage`。
4. **测试治理**
   - 新增 [auth.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/auth.test.tsx)，覆盖配置解析、安全重定向消费、Cap 令牌消费/重置、冷却定时器、`RequireAuth`/`RequireAdminAuth` 与 `CapWidget` 错误重试交互。
   - 优化 [automation-consent-page.test.tsx](file:///root/Code/OpenFlare/frontend/tests/openflare/automation-consent-page.test.tsx)，补充 `runtime` i18n 文案与 `MotionConfig reducedMotion="always"` 以消除动画时序抖动与缺失消息告警。

### 验证结果

- `pnpm vitest run tests/unit/auth.test.tsx tests/openflare/automation-consent-page.test.tsx`：2 个测试文件、6 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome check` 检查通过。

## F08 首页、公开文档与营销展示 (`home-and-docs`)

涉及路径：`frontend/app/(docs)`、`frontend/components/docs`、`frontend/components/home`、`frontend/components/common/home`、`frontend/components/common/brand`、`frontend/components/ui/docs-table.tsx`、`frontend/lib/utils.ts`

### 发现的问题

1. **零引用上游营销首页死代码残留（Architectural Erosion）**
   - `frontend/components/common/home/home-main.tsx`（含上游“积分收益提示 banner”、“Modern Platform”残留文案）以及 `frontend/components/home/` 下的 `hero-section.tsx`、`developer-section.tsx`、`footer-section.tsx` 在全库均无任何导入与引用，且包含 `backdrop-blur-*` 与硬编码示例颜色，属于模板遗留死代码。
2. **文档模块放置混杂与组件职责过重（Shotgun Surgery & Change Coupling）**
   - 仅服务于 `app/(docs)/docs/*` 的文档内容与布局组件存放在跨页组件库目录 `frontend/components/common/docs/` 中，导致 `components/common/` 职责不纯。
   - `legal-page-layout.tsx` 达 473 行，将 DOM→Markdown 序列化逻辑内嵌于视图组件中；剪贴板复制逻辑与 `CodeBlock` 重复实现，且 `setTimeout` 未在卸载时清理。
3. **样式规范与外链安全细节缺失**
   - `legal-page-layout.tsx` 使用了禁止的 `backdrop-blur-sm` / `backdrop-blur` 与实线 `border-border/50`，且底部 GitHub 链接缺少 `rel='noopener noreferrer'`；`docs-table.tsx` 与 `api.tsx`、`how-to-use.tsx` 提示框均存在实线 `border-border/50`。
4. **测试覆盖缺口**
   - 文档布局与 Markdown 导出缺少单元测试覆盖。

### 修复与治理措施

1. **清理零引用首页死代码与归位文档模块**
   - 删除零引用的 `frontend/components/common/home/` 与 `frontend/components/home/` 目录。
   - 将文档模块迁移至 [frontend/components/docs/](file:///root/Code/OpenFlare/frontend/components/docs/legal-page-layout.tsx)，同步更新 `app/(docs)/docs/*` 路由引用，并在 [index.ts](file:///root/Code/OpenFlare/frontend/components/common/index.ts) 统一导出 `BrandMark`。
2. **拆分 Markdown 序列化纯函数并复用剪贴板工具**
   - 新增 [markdown-export.ts](file:///root/Code/OpenFlare/frontend/components/docs/markdown-export.ts) 抽取 `buildDocsMarkdown`（同时修复列表内联节点拼接空格丢失的问题）。
   - 在 [utils.ts](file:///root/Code/OpenFlare/frontend/lib/utils.ts) 提取共享 `copyTextToClipboard`，由 [code-block.tsx](file:///root/Code/OpenFlare/frontend/components/ui/code-block.tsx) 与 [legal-page-layout.tsx](file:///root/Code/OpenFlare/frontend/components/docs/legal-page-layout.tsx) 共用；为 `LegalPageLayout` 补充 `copyTimerRef` 卸载清理。
3. **统一虚线扁平风格与外链属性**
   - 移除 `legal-page-layout.tsx` 的 `backdrop-blur*`，将 [docs-table.tsx](file:///root/Code/OpenFlare/frontend/components/ui/docs-table.tsx)、[api.tsx](file:///root/Code/OpenFlare/frontend/components/docs/api.tsx) 与 [how-to-use.tsx](file:///root/Code/OpenFlare/frontend/components/docs/how-to-use.tsx) 统一为 `border-dashed` 及 `variant='dashed'`，并补全外链 `rel='noopener noreferrer'`。
4. **测试治理**
   - 新增 [docs.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/docs.test.tsx)，验证 DOM→Markdown 转换、`LegalPageLayout` 复制按钮交互及剪贴板异常/空文本兜底。

### 验证结果

- `pnpm vitest run tests/unit/docs.test.tsx tests/unit/ui-kit.test.tsx tests/unit/utils.test.ts`：3 个测试文件、9 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome check` 检查通过。

## F09 个人设置与通知偏好 (`user-settings-and-notifications`)

涉及路径：`frontend/app/(main)/settings`、`frontend/components/common/settings/profile.tsx`、`frontend/components/common/settings/appearance.tsx`、`frontend/components/common/settings/access-token.tsx`、`frontend/components/common/settings/notifications.tsx`、`frontend/lib/services/user`、`frontend/lib/services/push`

### 发现的问题

1. **目录归属混杂与空壳转发（Architectural Erosion & Shotgun Surgery）**
   - `frontend/components/common/settings/` 同时混放个人设置页面组件（`profile.tsx`、`appearance.tsx`、`access-token.tsx`、`notifications.tsx`）与管理后台系统设置 Tab；且 `app/(main)/settings/{profile,appearance,access-token,notifications}/page.tsx` 全为 5 行同名空壳转发文件。
   - 四个个人设置子页重复手写相同的 `settings -> <subpage>` 面包屑导航与页面头部布局；`profile.tsx`（858 行）与 `access-token.tsx`（539 行）违反根容器 `w-full` 规范，硬编码 `max-w-4xl mx-auto`。
   - `frontend/lib/services/user/types.ts` 为空文件，`AccessToken`、`CreateTokenResponse` 类型直接定义在 `user.service.ts` 内，偏离 Service 目录规范。
2. **未复用组件库与重复逻辑（Change Coupling）**
   - `access-token.tsx` 重复手写两份 `<AlertDialog>`（删除与轮换确认）与空状态框，未复用 `<ConfirmDialog>`、`<EmptyStateWithBorder>`、`<Badge>`；剪贴板复制未复用 `copyTextToClipboard`，且 `setTimeout` 未在卸载时清理。
   - `profile.tsx` 达 858 行未按子区块拆分；OAuth 绑定重定向直接操作 `sessionStorage.setItem('redirect_after_login', ...)` 未复用 `persistRedirectTarget`；外部账号解绑按钮直接裸调 `AuthService.deleteExternalAccountBinding`，缺少 `useMutation` 错误提示与提交锁定态；头像点击 `setTimeout` 缺少卸载清理。
3. **样式违例与占位死代码**
   - `profile.tsx` 存在 `shadow-md`、硬编码 `amber-500` / `rose-500`；`access-token.tsx` 存在渐变标题 `bg-gradient-to-r ... bg-clip-text`、硬编码 `amber-*` / `rose-*` / `emerald-*`；`appearance.tsx` 存在 `"comingSoon"` 灰阶死区块与 `hover:shadow-md` / `shadow-sm`；`notifications.tsx` 使用实线 `border` 而非 `border-dashed`。
4. **测试覆盖缺口**
   - 个人设置子页、修改密码校验与 AccessToken 生命周期操作缺少单元测试。

### 修复与治理措施

1. **路由内聚归位与拆分重构 (`app/(main)/settings/`)**
   - 删除 `frontend/components/common/settings/{profile,appearance,access-token,notifications}.tsx` 空壳来源，将个人设置逻辑内聚到各自路由目录：
     - 新增共享子页头部 [settings-subpage-header.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/settings/components/settings-subpage-header.tsx)，统一面包屑与标题行，并在 [settings/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/settings/page.tsx) 使用 `PageContainer` + `PageHeader`。
     - 将 `profile` 拆分为 [profile/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/settings/profile/page.tsx) 与 `profile/components/`（`profile-info-card.tsx`、`password-change-card.tsx`、`external-accounts-card.tsx`、`profile-edit-dialog.tsx`），解绑改用 `useMutation` 并复用 `persistRedirectTarget`、`EmptyStateWithBorder` 与 `LoadingStateWithBorder`。
     - 将 `access-token` 拆分为 [access-token/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/settings/access-token/page.tsx) 与 [token-dialogs.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/settings/access-token/components/token-dialogs.tsx)，复用 `ConfirmDialog`、`EmptyStateWithBorder`、`Badge` 与 `copyTextToClipboard`，并补充定时器卸载清理。
     - 更新 [appearance/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/settings/appearance/page.tsx) 与 [notifications/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/settings/notifications/page.tsx)，移除 `"comingSoon"` 占位死代码并统一 `PageContainer` 与 `border-dashed` 扁平样式。
2. **Service 类型规范化 (`lib/services/user/`)**
   - 将 `AccessToken`、`CreateTokenResponse` 迁移至 [types.ts](file:///root/Code/OpenFlare/frontend/lib/services/user/types.ts)，并由 `user.service.ts` 与 `index.ts` 统一导出。
3. **测试治理**
   - 新增 [settings.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/settings.test.tsx)，验证通知铃铛偏好切换、密码修改校验与提交流程、以及 AccessToken 列表加载、创建弹窗与 `ConfirmDialog` 吊销确认交互。

### 验证结果

- `pnpm vitest run tests/unit/settings.test.tsx`：3 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome check` 检查通过。

## F10 管理后台：系统设置、用户与模板 (`admin-system-users-templates`)

涉及路径：`frontend/app/(main)/admin/layout.tsx`、`frontend/app/(main)/admin/system`、`frontend/app/(main)/admin/settings`、`frontend/app/(main)/admin/users`、`frontend/app/(main)/admin/push`、`frontend/app/(main)/admin/demo`、`frontend/components/common/settings`、`frontend/components/common/general`、`frontend/lib/services/admin`

### 发现的问题

1. **目录归属混杂与零引用死代码（Architectural Erosion）**
   - `frontend/components/common/general/password-dialog.tsx`（`PasswordDialog`）在全库零引用；`manage-pannel.tsx`（文件名拼写错误）仅被 `admin/system/page.tsx` 调用，却存放在 `components/common/general/`。
   - `frontend/components/common/settings/` 下剩余 9 个组件（`security-tab.tsx`、`operation-tab.tsx`、`mcp-tab.tsx`、`system-tab.tsx`、`other-tab.tsx`、`info-tab.tsx`、`auth-source-modal.tsx`、`automation-settings.tsx`、`templates.tsx`）仅被 `/admin/settings` 使用，错放在通用组件库目录下。
2. **重复样板、动态类名缺陷与变更耦合（Change Coupling & Shotgun Surgery）**
   - `other-tab.tsx` 重复手写 `JSON.parse` 解析 `menu_display_config`，未复用 `lib/navigation/openflare-nav.ts` 的 `parseMenuDisplayConfig`。
   - `admin/settings/page-client.tsx` 重复实现管理员权限判断与跳回 `/settings/profile`，与外层 `admin/layout.tsx` 的 `<RequireAdminAuth>` 职责重叠。
   - `manage-pannel.tsx` 存在 Tailwind JIT 无法识别的动态类 `w-[${col.width}]`、硬编码 `bg-gray-100` / `bg-red-600`，且与 `security-tab.tsx`、`templates.tsx`、`info-tab.tsx`、`mcp-tab.tsx`、`events-tab.tsx`、`settings-tab.tsx` 均手写 `<AlertDialog>` 确认模板、旧 `@/components/layout/*` 导入及硬编码颜色状态标签。
3. **测试覆盖**
   - 已有 `a11y.test.tsx`，但 `ManagePage`、`TemplatesManager`、`OtherTab` 核心业务交互缺乏单元测试；且 `a11y.test.tsx` 的 `@/lib/services` mock 缺失 `config` 字段导致 `RegisterPage` 使用 `usePublicConfig()` 时渲染失败。

### 修复与治理措施

1. **清理死代码与归位管理后台组件**
   - 删除零引用的 `frontend/components/common/general/password-dialog.tsx` 与空目录 `components/common/general/`、`components/common/settings/`。
   - 将 `manage-pannel.tsx` 迁移并重命名为 [manage-panel.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/system/components/manage-panel.tsx)；将 9 个管理设置组件迁移至 `frontend/app/(main)/admin/settings/components/` 并更新引用。
2. **统一组件库复用与语义样式治理**
   - [manage-panel.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/system/components/manage-panel.tsx)：改用 `PageContainer`、`PageHeader`、`ConfirmDialog` 及 `@/components/common` 状态组件；以 `style={{ width: col.width }}` 替换动态类 `w-[${col.width}]`，以 `hover:bg-muted/30` 替换硬编码 `bg-gray-100`。
   - [admin/system/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/system/page.tsx)：抽取 `isNumericConfigKey`，改用 `<Badge variant='info' | 'neutral'>` 并移除 `shadow-sm`。
   - [admin/settings/page-client.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/settings/page-client.tsx) 与 [admin/users/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/users/page.tsx)、[admin/push/page.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/push/page.tsx)：统一采用 `PageContainer`、`PageHeader`、`DataTableFrame` 与 `@/components/common` 导入；移除 `page-client.tsx` 冗余鉴权重定向。
   - 各设置与推送子 Tab（`security-tab.tsx`、`templates.tsx`、`info-tab.tsx`、`mcp-tab.tsx`、`system-tab.tsx`、`other-tab.tsx`、`events-tab.tsx`、`histories-tab.tsx`、`settings-tab.tsx`）：统一改用 `ConfirmDialog`、`EmptyStateWithBorder`、`StatusBadge`、`Badge`、`SearchInput`、`copyTextToClipboard`、`parseMenuDisplayConfig`、语义色令牌及 `rel='noopener noreferrer'`。
3. **测试治理**
   - 修复 [a11y.test.tsx](file:///root/Code/OpenFlare/frontend/tests/a11y.test.tsx) 的导入路径与 `services.config` mock。
   - 新增 [admin-management.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/admin-management.test.tsx)，覆盖 `ManagePage` 详情编辑与删除确认、`TemplatesManager` 系统模板保护与删除确认、以及 `OtherTab` 菜单配置解析与开关更新。

### 验证结果

- `pnpm vitest run tests/unit/admin-management.test.tsx tests/a11y.test.tsx`：2 个测试文件、10 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome check` 检查通过。

## F11 管理后台：运维监控、任务、日志与数据库 (`admin-ops-tasks-db-files`)

涉及路径：`frontend/app/(main)/admin/database`、`frontend/app/(main)/admin/logs`、`frontend/app/(main)/admin/tasks`、`frontend/app/(main)/admin/files`、`frontend/app/(main)/files`、`frontend/components/common/file-icon.tsx`、`frontend/components/common/file-image-preview.tsx`、`frontend/lib/services/db-manage`、`frontend/lib/services/upload`、`frontend/lib/task-param-utils.ts`

### 发现的问题

1. **目录归属混杂与重复文件工具（Architectural Erosion & Change Coupling）**
   - 仅由 `app/(main)/files/page.tsx` 使用的 `UserFileManager` 存放在 `frontend/components/common/user/file-manager.tsx`，与通用组件库混放。
   - `getFileIcon`（按 MIME 类型匹配图标与颜色）与 `formatDate` 在 `user/file-manager.tsx` 和 `admin/files/components/file-list.tsx` 中重复实现。
   - `app/(main)/files/page.tsx`、`admin/files/page.tsx`、`admin/tasks/page.tsx`、`admin/database/page-client.tsx`、`admin/logs/page-client.tsx` 各自手写页面标题栏，未复用 `PageContainer` + `PageHeader`。
2. **上游死配置残留与重复环境读取**
   - `admin/tasks/components/task-manager.tsx` 的 `TASK_CONFIGS` 残留上游电商模板无关任务键（`order_sync`、`user_gamification`、`dispute_auto_refund`）。
   - `admin/logs/components/app-logs.tsx` 重复定义 `getApiBaseUrl()` 读取 `NEXT_PUBLIC_WAVELET_BACKEND_URL`，未复用 `lib/services/core/config.ts`。
3. **旧状态组件导入与交互模板分散**
   - `task-manager.tsx`、`task-executions.tsx`、`task-schedules.tsx`、`access-logs.tsx`、`app-logs.tsx`、`access-analytics.tsx` 仍从 `@/components/layout/{error,loading,empty}` 导入；`user-file-manager.tsx`、`file-list.tsx`、`task-schedules.tsx` 手写删除确认弹窗与搜索框，且使用硬编码色值（`bg-amber-500/10`、`bg-sky-500/10`、`shadow-sm`）。
4. **测试覆盖缺口**
   - `buildTaskPayload`、`FileMimeIcon`、`getFileUrl`、`formatFileSize`、`isLogStorageDisabledMessage` 与 `UserFileManager` 缺乏集中单元测试。

### 修复与治理措施

1. **提取跨页文件图标组件与归位用户文件管理器**
   - 新增 [file-icon.tsx](file:///root/Code/OpenFlare/frontend/components/common/file-icon.tsx) 并在 [index.ts](file:///root/Code/OpenFlare/frontend/components/common/index.ts) 导出 `FileMimeIcon`，消除 `user-file-manager.tsx` 与 `file-list.tsx` 的重复 `getFileIcon` 实现。
   - 将 `components/common/user/file-manager.tsx` 迁移至 [user-file-manager.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/files/components/user-file-manager.tsx) 并清理空目录 `components/common/user/`。
2. **统一组件库复用、语义样式与配置读取**
   - `files/page.tsx`、`admin/files/page.tsx`、`admin/tasks/page.tsx`、`admin/database/page-client.tsx`、`admin/logs/page-client.tsx` 统一改用 `PageContainer` + `PageHeader`。
   - `user-file-manager.tsx`、`file-list.tsx`、`task-schedules.tsx` 统一改用 `ConfirmDialog`、`SearchInput`、`EmptyStateWithBorder`、`formatDateTime` 与语义色（`warning` / `info`）。
   - 清理 [task-manager.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/tasks/components/task-manager.tsx) 中上游残余的 `order_sync` / `user_gamification` / `dispute_auto_refund` 死配置。
   - [app-logs.tsx](file:///root/Code/OpenFlare/frontend/app/(main)/admin/logs/components/app-logs.tsx) 改为复用 `getApiBaseUrl()`（`lib/services/core/config.ts`），并将任务与日志子组件统一切换为 `@/components/common` 导入。
3. **测试治理**
   - 新增 [ops-tasks-files.test.tsx](file:///root/Code/OpenFlare/frontend/tests/unit/ops-tasks-files.test.tsx)，验证 `buildTaskPayload` 类型强转与必填校验、`getFileUrl` / `formatFileSize` / `FileMimeIcon`、`isLogStorageDisabledMessage` 以及 `UserFileManager` 列表与 `ConfirmDialog` 删除流程。

### 验证结果

- `pnpm vitest run tests/unit/ops-tasks-files.test.tsx`：3 个测试用例全部通过。
- `pnpm exec tsc --noEmit` 与受影响文件 `eslint` / `biome check` 检查通过。

## F12 运营总览看板 (`dashboard-and-home-overview`)

涉及路径：`frontend/app/(main)/home`、`frontend/app/(main)/components/dashboard`、`frontend/lib/services/openflare/dashboard.service.ts`、`frontend/lib/services/openflare/uptimekuma.service.ts`、`frontend/lib/utils/metrics.ts`、`frontend/lib/utils/system-metrics.ts`

### 发现的问题

1. **存在零引用死文件（架构腐化）**：`frontend/app/(main)/components/dashboard/stat-cards.tsx`、`node-rank-panel.tsx`、`capacity-trend-chart.tsx` 在全仓库无任何引用，仍保留旧版布局和 `@/components/layout` 导入，增加维护噪音。
2. **Stage 头部指标卡片与可见性观察重复（Change Coupling）**：`world-stage.tsx`（`SummaryMetric`）和 `latency-stage.tsx`（`SummaryTile`）各自重复实现了 `IntersectionObserver` 视口可见性监听逻辑与 4 格统计概览卡片。
3. **图表 HTML 转义与主题配色分叉（Architectural Erosion）**：`frontend/components/data/trend-chart.tsx` 私有实现了 `escapeHtml`，而 `rate-pressure-chart.tsx` 自写日期格式化且硬编码 ECharts tooltip/axis 颜色与字面量状态色，未使用 `useChartThemePalette()`；同时 `app/(main)/page.tsx`、`node-health-table.tsx`、`rate-pressure-chart.tsx` 仍通过 `@/components/layout/*` 路径导入公共组件。
4. **图表与面板指标汇总缺少测试覆盖**：`metrics.ts` / `chart-theme` 之外，看板数据派生（节点排序、速率压力、节点健康状态）与新提取共享 helper 缺乏针对性单测。

### 修复措施

1. 删除 3 个零引用死文件：`frontend/app/(main)/components/dashboard/stat-cards.tsx`、`node-rank-panel.tsx`、`capacity-trend-chart.tsx`。
2. 在 `frontend/components/data/chart-theme.ts` 导出公共 `escapeChartHtml`，并让 `frontend/components/data/trend-chart.tsx` 复用该 helper 消除私有重复实现。
3. 新增 `frontend/app/(main)/components/dashboard/stage-shared.tsx`，提取公共 `useViewportVisible` Hook 与 `StageMetricTile` 组件，重写 `world-stage.tsx` 与 `latency-stage.tsx` 复用之。
4. 重构 `rate-pressure-chart.tsx`：接入 `useChartThemePalette()` 语义色（`popover`/`border`/`popoverForeground`/`mutedForeground`/`primary`/`destructive`）、复用 `escapeChartHtml` 与 `date-fns` 的 `format(date, 'yyyy-MM-dd HH:mm:ss')`；同步将 `app/(main)/page.tsx`、`node-health-table.tsx`、`rate-pressure-chart.tsx` 统一改为 `@/components/common` 导入（`node-health-table.tsx` 补齐 `DataTableFrame`）。
5. 新增 `frontend/tests/unit/dashboard-metrics.test.ts`（2 tests）。

### 验证结果

- `vitest run`（`tests/unit/dashboard-metrics.test.ts`、`app/(main)/components/dashboard/country-heat.test.ts`、`app/(main)/components/dashboard/dotted-globe.test.tsx`、`lib/utils/system-metrics.test.ts`、`tests/openflare/chart-theme.test.ts`）：5 个测试文件、11 个用例全部通过。
- `tsc --noEmit`、`eslint`、`biome check`：全部通过（0 errors）。

## F13 站点、代理路由、源站与证书 (`websites-routes-origins-certs`)

涉及路径：`frontend/app/(main)/websites`、`frontend/app/(main)/proxy-routes`、`frontend/app/(main)/origins`、`frontend/app/(main)/certificates`、`frontend/lib/services/openflare/zone.service.ts`、`frontend/lib/services/openflare/proxy-route.service.ts`、`frontend/lib/services/openflare/origin.service.ts`、`frontend/lib/services/openflare/tls-certificate.service.ts`

### 发现的问题

1. **旧路径与组件库漂移（Architectural Erosion）**：`websites/page.tsx`、`websites/[zoneId]/*`、`websites/components/certificate-detail-dialog.tsx`、`certificate-editor-dialog.tsx`、`origins/page.tsx`、`origins/detail/page-client.tsx`、`certificates/page.tsx`、`proxy-routes/detail/*` 等 13 个文件仍导入废弃的 `@/components/layout/{empty,error,loading}`；列表与详情页手工拼接页面容器/标题、`AlertDialog` 删除确认框、`Input` 搜索框与表格外框，未复用 `PageContainer`/`PageHeader`/`ConfirmDialog`/`SearchInput`/`DataTableFrame`。
2. **硬编码状态色与阴影残留（设计语言不统一）**：`websites/components/status-badge.tsx` 与 `origins/page.tsx`、`certificates/page.tsx` 使用字面量 Tailwind 色（`emerald-600`/`amber-600`/`blue-600`）；`websites/[zoneId]/components/zone-overview.tsx` 存在 `shadow-sm` 与硬编码图表示例色 `hsl(217 91% 60%)`；部分列表容器与卡片使用实线 `border` 而非 `border-dashed`。
3. **跨模块工具函数重复（Change Coupling）**：`websites/components/website-utils.ts` 与 `proxy-routes/components/helpers.ts` 各自重复定义了相同的 `getErrorMessage`；`certificate-detail-dialog.tsx` 重复手写 `navigator.clipboard.writeText`，未复用 `@/lib/utils` 中的 `copyTextToClipboard`；详情页删除后使用 `window.location.href`/`assign` 整页刷新而非客户端路由跳转。

### 修复措施

1. 在 `frontend/lib/utils.ts` 提取公共 `getErrorMessage`，让 `websites/components/website-utils.ts`、`proxy-routes/components/helpers.ts`、`origins/page.tsx`、`origins/detail/page-client.tsx` 统一复用；在 `certificate-detail-dialog.tsx` 复用 `copyTextToClipboard`。
2. 全面移除 F13 下 13 个文件对 `@/components/layout/*` 的旧导入，统一改为 `@/components/common`。
3. 列表与详情页统一基础设施：`websites/page.tsx`、`websites/[zoneId]/page.tsx`、`websites/[zoneId]/page-client.tsx`、`certificates/page.tsx`、`origins/page.tsx`、`origins/detail/page-client.tsx`、`proxy-routes/page-client.tsx`、`proxy-routes/detail/page-client.tsx` 接入 `PageContainer`/`PageHeader`；搜索框接入 `SearchInput`；表格容器接入 `DataTableFrame`；6 处手写 `AlertDialog` 确认弹窗替换为 `ConfirmDialog`。
4. 统一视觉语言：`websites/components/status-badge.tsx` 改为基于 `@/components/common` `StatusBadge` 封装，`zone-certificates.tsx` 与 `origins/page.tsx` 同步采用语义化 `StatusBadge`；清除 `zone-overview.tsx` 的 `shadow-sm` 与硬编码 `hsl(217 91% 60%)`（改为 `var(--primary)`）；将 `certificates/page.tsx`、`waf-section.tsx`、`websites/[zoneId]/page-client.tsx` 等容器边框统一为 `border-dashed`；详情页删除跳转改为 `router.replace(...)`。
5. 新增 `frontend/tests/unit/websites-routes-utils.test.tsx`（4 tests）。

### 验证结果

- `vitest run`（10 个测试文件：`websites-routes-utils.test.tsx`、`websites-page.test.tsx`、`zone-page.test.tsx`、`wildcard-domain-ui.test.tsx`、`zone-domain-selector.test.tsx`、`resolve-zone-domain-input.test.ts`、`zone-domains-table.test.tsx`、`waf-binding-order.test.tsx`、`pow-section.test.tsx`、`policy-editor.test.tsx`）：10 个测试文件、92 个用例全部通过。
- `tsc --noEmit`、`eslint`、`biome check`：全部通过（0 errors）。

## F14 安全策略：WAF、攻击防护、IP 组与安全设置 (`waf-attack-protection-security`)

涉及路径：`frontend/app/(main)/waf`、`frontend/app/(main)/attack-protection`、`frontend/app/(main)/ip-groups`、`frontend/app/(main)/security-settings`、`frontend/lib/services/openflare/waf.service.ts`、`frontend/lib/services/openflare/attack-types.ts`、`frontend/lib/utils/geo-options.ts`

### 发现的问题

1. **旧组件路径与确认弹窗/搜索框重复（Architectural Erosion）**：`waf/page.tsx`、`waf/components/{ip-group-view-dialog,rule-group-sites-dialog}.tsx`、`ip-groups/page.tsx`、`attack-protection/page.tsx`、`attack-protection/request-whitelist.tsx`、`attack-protection/editor/page.tsx`、`security-settings/page.tsx`、`security-settings/components/rate-limit-config-card.tsx` 等 9 个文件仍从 `@/components/layout/*` 导入状态组件；7 处直接拼装 `AlertDialog`（`waf/page.tsx`、`ip-groups/page.tsx`、`ip-group-view-dialog.tsx`、`rule-group-sites-dialog.tsx`、`request-whitelist.tsx`、`waf/rules/editor/page.tsx`、`unsaved-changes.tsx`）未复用 `ConfirmDialog`；`ip-group-view-dialog.tsx` 自写带清除按钮的搜索框未复用 `SearchInput`；主页面未统一采用 `PageContainer` / `PageHeader` / `DataTableFrame`。
2. **投影/毛玻璃与边框风格漂移（设计语言不统一）**：`waf/rules/editor/page.tsx` 画布容器与 `rule-flow-canvas.tsx` 浮标、`rule-node.tsx` 节点卡片存在 `shadow-sm`、`backdrop-blur` 与实线 `border`（`rule-flow-canvas.tsx` 右键菜单属于浮层保留，其余节点与画布容器须移除投影/毛玻璃）；`rule-groups-table.tsx` 与 `ip-groups-table.tsx` 表格容器未统一 `DataTableFrame`；`waf/components/helpers.ts` 中 `getErrorMessage` 重复实现了错误消息提取。

### 修复措施

1. 将 `waf/page.tsx`、`waf/components/{ip-group-view-dialog,rule-group-sites-dialog}.tsx`、`ip-groups/page.tsx`、`attack-protection/page.tsx`、`attack-protection/request-whitelist.tsx`、`attack-protection/editor/page.tsx`、`security-settings/page.tsx`、`security-settings/components/rate-limit-config-card.tsx` 等 9 个文件中的 `@/components/layout/*` 全部迁移到 `@/components/common`。
2. 统一容器与组件原语：`waf/page.tsx`、`ip-groups/page.tsx`、`attack-protection/page.tsx`、`attack-protection/editor/page.tsx`、`security-settings/page.tsx` 接入 `PageContainer` / `PageHeader`；`rule-groups-table.tsx` 与 `ip-groups-table.tsx` 接入 `DataTableFrame`；`ip-group-view-dialog.tsx` 与 `rule-group-sites-dialog.tsx` 接入 `SearchInput`；全部 7 处手写 `AlertDialog` 替换为 `ConfirmDialog`。
3. 在 `waf/components/helpers.ts` 与 `rate-limit-config-card.tsx` 复用 `@/lib/utils` 的 `getErrorMessage`；消除 `waf/rules/editor/page.tsx`、`rule-flow-canvas.tsx`、`rule-node.tsx` 中的 `shadow-sm` / `backdrop-blur` 并统一为 `border-dashed`。

### 验证结果

- `vitest run`（11 个测试文件：`waf-rule-service.test.tsx`、`attack-protection.test.tsx`、`security-settings-dashboard.test.tsx`、`unsaved-changes.test.tsx`、`node-properties.test.tsx`、`node-factory.test.ts`、`editor-behavior.test.ts`、`geo-options.test.ts`、`graph-layout.test.ts`、`graph-validation.test.ts`、`waf/rules/editor/page.test.tsx`）：11 个测试文件、63 个用例全部通过。
- `tsc --noEmit`、`eslint`、`biome check`：全部通过（0 errors）。

## F15 性能策略、自定义响应与品牌页面 (`performance-responses-and-pages`)

涉及路径：`frontend/app/(main)/performance`、`frontend/app/(main)/responses`、`frontend/app/(main)/pages`、`frontend/components/common/html-editor-workspace.tsx`、`frontend/lib/openflare`、`frontend/lib/services/openflare/performance`、`frontend/lib/services/openflare/pow`、`frontend/lib/services/openflare/pages.service.ts`、`frontend/scripts/generate-pow-assets.mjs`

### 发现的问题

1. **大量重复页面样板代码（Shotgun Surgery & Change Coupling）**：`responses/error-page/{edit,preview}/page.tsx` 与 `responses/offline/{edit,preview}/page.tsx` 各自复制了整套管理员鉴权、`OptionService` 查询/保存、模板切换与全屏 `iframe` 预览逻辑（总计 ~780 行），未能复用已有的 `ResponsePageOption`、`ResponsePageHtmlEditor` 与 `ResponsePageFullPreview`（而 `pow` 与 `site-auth` 已复用）。
2. **HTML 编辑器与预览工作区样式漂移（设计语言不统一）**：`frontend/components/common/html-editor-workspace.tsx` 与 `error-page/preview`、`offline/preview` 使用了 `shadow-sm`、`backdrop-blur-md`/`backdrop-blur` 与半透明实线边框 `border-border/40`，不符合扁平无阴影虚线设计规范。
3. **旧组件路径、确认弹窗与页面壳层不统一（Architectural Erosion）**：`responses/*`、`pages/*`、`performance/*` 共 14 个文件仍导入 `@/components/layout/{empty,error,loading}`；9 处手写 `AlertDialog`（`performance/page.tsx`、`response-page-html-editor.tsx`、`pow-page-tab.tsx`、`danger-zone-card.tsx`、`deployment-history.tsx`、`pages-source-card.tsx`、`pages-source-dialog.tsx` 等）未复用 `ConfirmDialog`；`scope-domain-dialog.tsx` 未复用 `SearchInput`；`responses/page.tsx`、`performance/page.tsx`、`pages/page.tsx`、`pages/detail/page.tsx` 未统一 `PageContainer`/`PageHeader`。

### 修复措施

1. 消除 `responses/error-page/{edit,preview}/page.tsx` 与 `responses/offline/{edit,preview}/page.tsx` 中约 500 行重复页面逻辑，拓展 `ResponsePageHtmlEditor`（支持可选 `help`、`footerHint`、`restoreDescription`）并统一复用 `ResponsePageOption` + `ResponsePageHtmlEditor` / `ResponsePageFullPreview`。
2. 清理 `frontend/components/common/html-editor-workspace.tsx` 中的 `backdrop-blur-md`、`shadow-sm` 与 `border-border/40`，改为扁平虚线边框 `border border-dashed bg-card`。
3. 全面替换 `responses/*`、`performance/*`、`pages/*` 中所有 `@/components/layout/*` 旧导入为 `@/components/common`；统一 `responses/page.tsx`、`performance/page.tsx`、`performance/editor/page-client.tsx`、`pages/page.tsx`、`pages/detail/page.tsx` 的 `PageContainer`/`PageHeader`；替换 7 处手写 `AlertDialog` 为 `ConfirmDialog`；`scope-domain-dialog.tsx` 接入 `SearchInput`；各页面统一复用 `@/lib/utils` 的 `getErrorMessage`。
4. 新增 `frontend/tests/unit/responses-helpers.test.ts`（2 tests）。

### 验证结果

- `vitest run`（8 个测试文件：`responses-helpers.test.ts`、`pages-source-validation.test.ts`、`pages-source-auto-update.test.tsx`、`pages-source-ui.test.tsx`、`pages-service.test.ts`、`performance-policy-editor.test.tsx`、`pages-project-form.test.tsx`、`pow-page.test.ts`）：8 个测试文件、56 个用例全部通过。
- `tsc --noEmit`、`eslint`、`biome check`：全部通过（0 errors）。

## F16 边缘节点、隧道与实时运维 (`nodes-and-tunnels`)

涉及路径：`frontend/app/(main)/nodes`、`frontend/app/(main)/tunnels`、`frontend/lib/services/openflare/node.service.ts`、`frontend/lib/services/openflare/node-tag.service.ts`、`frontend/lib/services/openflare/exec.service.ts`、`frontend/lib/services/openflare/ping.service.ts`、`frontend/lib/services/openflare/tunnel.service.ts`

### 发现的问题

1. **旧组件路径与确认弹窗/搜索框重复（Architectural Erosion）**：`nodes/` 与 `tunnels/` 下 12 个文件（`nodes/page-client.tsx`、`nodes/detail/page-client.tsx`、`node-ping-panel.tsx`、`node-runtime-logs.tsx`、`node-security-section.tsx`、`node-tags-dialog.tsx`、`tunnels/detail/page-client.tsx`、`tunnels/relays/detail/page-client.tsx`、`tunnels/components/{tunnels,relays,pools,topology}-tab.tsx`）仍导入 `@/components/layout/*`；11 处手写 `AlertDialog`（其中 `node-observability.tsx` 还重复渲染了两份相同的清理确认弹窗）未复用 `ConfirmDialog`；`node-multi-selector.tsx` 未复用 `SearchInput`；`nodes/page-client.tsx` 与 `tunnels/page-client.tsx` 等页面头未统一 `PageContainer`/`PageHeader`。
2. **硬编码状态色与多处重复工具函数（Design & Code Duplication）**：`node-status-badge.tsx` 与 `tunnel-status-badge.tsx`、`edge-node-detail.tsx` 使用硬编码 `emerald-*`/`amber-*`/`blue-*` 颜色，未接入公共 `StatusBadge`；`tunnels/components/tunnel-utils.ts` 与 `nodes/components/node-utils.ts` 重复定义 `getErrorMessage`；`exec-result-card.tsx`、`install-command.tsx`、`relay-editor-dialog.tsx`、`deploy-command-dialog.tsx` 重复手写 `navigator.clipboard.writeText`，未复用 `@/lib/utils` 的 `copyTextToClipboard`。

### 修复措施

1. 全面将 `nodes/` 与 `tunnels/` 下 12 个文件对 `@/components/layout/*` 的旧导入替换为 `@/components/common`。
2. 统一页面壳层、确认弹窗与搜索组件：`nodes/page-client.tsx`、`nodes/detail/page-client.tsx`、`tunnels/page-client.tsx` 接入 `PageContainer`/`PageHeader`；`node-multi-selector.tsx` 接入 `SearchInput`；将 11 处手写 `AlertDialog` 统一替换为 `ConfirmDialog`（并消除 `node-observability.tsx` 中的重复弹窗实例）。
3. 统一状态徽章与共享工具：`node-status-badge.tsx`、`tunnel-status-badge.tsx` 改为基于 `@/components/common` 的 `StatusBadge` 封装，`edge-node-detail.tsx` 的 `text-amber-700` 改为语义 `text-warning` 与 `border-dashed`；`tunnel-utils.ts` 与 `node-utils.ts` 复用 `@/lib/utils` 的 `getErrorMessage`；`exec-result-card.tsx`、`install-command.tsx`、`relay-editor-dialog.tsx`、`deploy-command-dialog.tsx` 统一复用 `copyTextToClipboard`。
4. 修复既有测试 `tests/openflare/tunnel-console.test.tsx` 缺失的 `next/navigation` mock，并新增 `frontend/tests/unit/nodes-tunnels-utils.test.tsx`（2 tests）。

### 验证结果

- `vitest run`（6 个测试文件：`nodes-tunnels-utils.test.tsx`、`node-service.test.ts`、`node-install-command.test.ts`、`node-pagination.test.tsx`、`edge-node-detail.test.tsx`、`tunnel-console.test.tsx`）：6 个测试文件、19 个用例全部通过。
- `tsc --noEmit`、`eslint`、`biome check`：全部通过（0 errors）。

## F17 DNS、SmartDNS、Cloudflare 与网络诊断工具 (`dns-cloudflare-and-network-tools`)

涉及路径：`frontend/app/(main)/dns`、`frontend/app/(main)/dns-accounts`、`frontend/app/(main)/cloudflare`、`frontend/app/(main)/network-tools`、`frontend/lib/services/openflare/dns-account.service.ts`、`frontend/lib/services/openflare/smartdns.service.ts`、`frontend/lib/services/openflare/cloudflare.service.ts`、`frontend/lib/services/openflare/network-tools.service.ts`

### 发现的问题

1. **旧组件路径与跨模块耦合（Architectural Erosion & Change Coupling）**：`dns-accounts/page.tsx`、`cloudflare/*` 与 `dns/smartdns/*` 等 11 个文件仍导入 `@/components/layout/*`；同时 `dns-accounts/page.tsx` 与 `dns/smartdns/{policies-tab,discovery-enrollment,overview-tab}.tsx` 跨业务域反向耦合导入 `websites/components/website-utils` 的 `getErrorMessage`（应当统一使用 `@/lib/utils` 的 `getErrorMessage`）。
2. **确认弹窗、搜索框与剪贴板重复实现**：10 处手写 `AlertDialog`（`dns-accounts/page.tsx`、`cloudflare/groups/[id]/page-client.tsx` x2、`cloudflare/groups-tab.tsx`、`smartdns/policies-tab.tsx` x2、`smartdns/discovery-enrollment.tsx`、`smartdns/instances-tab.tsx` x2、`smartdns/settings-tab.tsx`、`smartdns/policies/editor/policy-editor.tsx`、`network-tools/quality/components/probe-targets-tab.tsx`）未复用 `ConfirmDialog`；`cloudflare/components/member-add-dialog.tsx` 未复用 `SearchInput`；`smartdns/deployment-commands.tsx` 未复用 `copyTextToClipboard`；`dns-accounts/page.tsx` 未接入 `PageContainer`/`PageHeader`/`DataTableFrame`。

### 修复措施

1. 将 `dns-accounts/page.tsx`、`cloudflare/*`、`dns/smartdns/*` 等 11 个文件中所有 `@/components/layout/*` 旧导入替换为 `@/components/common`。
2. 解除跨业务域反向依赖：将 `dns-accounts/page.tsx` 与 `dns/smartdns/{policies-tab,discovery-enrollment,overview-tab}.tsx` 对 `websites/components/website-utils` 的导入改为直接复用 `@/lib/utils` 的 `getErrorMessage`。
3. 统一交互原语：`dns-accounts/page.tsx`、`cloudflare/groups/[id]/page.tsx`、`cloudflare/settings/page.tsx` 接入 `PageContainer`/`PageHeader`/`DataTableFrame`；`cloudflare/components/member-add-dialog.tsx` 接入 `SearchInput`；`smartdns/deployment-commands.tsx` 复用 `copyTextToClipboard`；将全部 12 处手写 `AlertDialog` 替换为 `ConfirmDialog`。

### 验证结果

- `vitest run`（13 个测试文件：`group-dialog.test.tsx`、`cloudflare-overview.test.tsx`、`sync-tasks-panel.test.tsx`、`member-add-dialog.test.tsx`、`cloudflare-group-detail.test.tsx`、`cloudflare-service.test.ts`、`smartdns-install-command.test.ts`、`smartdns-instances-credentials.test.tsx`、`smartdns-delegation-settings.test.tsx`、`nettools-target-normalize.test.ts`、`nettools-node-selector.test.tsx`、`nettools-quality-tabs.test.tsx`、`nettools-asn-page.test.tsx`）：13 个测试文件、62 个用例全部通过。
- `tsc --noEmit`、`eslint`、`biome check`：全部通过（0 errors）。

## F18 日志审计：访问日志、攻击日志与配置下发日志 (`audit-and-traffic-logs`)

涉及路径：`frontend/app/(main)/access-logs`、`frontend/app/(main)/attack-logs`、`frontend/app/(main)/apply-logs`、`frontend/lib/services/openflare/access-log.service.ts`、`frontend/lib/services/openflare/apply-log.service.ts`

### 发现的问题

1. **旧组件路径与页面容器漂移（Architectural Erosion）**：`access-logs/page.tsx`、`access-logs/components/{detail-tab,ip-analysis-panel,ip-tab,overview-tab}.tsx`、`apply-logs/page-client.tsx`、`attack-logs/components/attack-log-panel.tsx` 等 7 个文件仍导入 `@/components/layout/*`；`access-logs/page.tsx`、`apply-logs/page-client.tsx`、`attack-logs/page.tsx` 未使用 `PageContainer` / `PageHeader`；`apply-logs/page-client.tsx` 与 `access-logs/components/cleanup-dialog.tsx` 仍手写 `AlertDialog` 未复用 `ConfirmDialog`。
2. **重复实现与硬编码状态色（Change Coupling）**：`apply-logs/page-client.tsx` 与 `apply-logs/components/log-detail-sheet.tsx` 重复各自实现了一模一样的 `ResultBadge` 组件，且硬编码 `emerald-600`/`amber-600` 颜色；可统一提取为共享 `ApplyResultBadge` 并基于 `@/components/common` 的 `StatusBadge` 渲染；`apply-logs/page-client.tsx` 筛选输入还可使用 `SearchInput`。

### 修复措施

1. 将 `access-logs/page.tsx`、`access-logs/components/{detail-tab,ip-analysis-panel,ip-tab,overview-tab}.tsx`、`apply-logs/page-client.tsx`、`attack-logs/components/attack-log-panel.tsx` 共 7 个文件中的 `@/components/layout/*` 替换为 `@/components/common`。
2. 抽出公共 `frontend/app/(main)/apply-logs/components/apply-result-badge.tsx`，基于 `@/components/common` 的 `StatusBadge`（含 `dot` 与语义 tone）替代 `apply-logs/page-client.tsx` 与 `log-detail-sheet.tsx` 中的重复 `ResultBadge` 实现与硬编码 `emerald-*`/`amber-*` 颜色。
3. 将 `access-logs/page.tsx`、`apply-logs/page-client.tsx`、`attack-logs/page.tsx` 统一接入 `PageContainer` / `PageHeader`；`apply-logs/page-client.tsx` 接入 `SearchInput` 与 `getErrorMessage`；`apply-logs/page-client.tsx` 与 `access-logs/components/cleanup-dialog.tsx` 替换手写 `AlertDialog` 为 `ConfirmDialog`。
4. 新增 `frontend/tests/unit/apply-logs-badge.test.tsx`（1 test）。

### 验证结果

- `vitest run`（3 个测试文件：`apply-logs-badge.test.tsx`、`attack-log-details.test.tsx`、`attack-log-filters.test.tsx`）：3 个测试文件、3 个用例全部通过。
- `tsc --noEmit`、`eslint`、`biome check`：全部通过（0 errors）。

## F19 测试基建与质量门禁 (`frontend-test-infrastructure`)

涉及路径：`frontend/tests`、`frontend/vitest.config.ts`、`frontend/eslint.config.mjs`、`frontend/biome.json`、`frontend/tsconfig.json`、`frontend/package.json`

### 发现的问题

1. **兼容层清理收尾**：全局静态排查发现仍有 3 处遗漏引用（`components/dashboard/{latency-stage-map,world-stage-map}.tsx`、`admin/settings/components/openflare-ops.tsx`）仍从 `@/components/layout/{empty,error,loading}` 导入，导致 3 个过渡兼容文件（`frontend/components/layout/{empty,error,loading}.tsx`）尚不能彻底下线。
2. **全量验证与质量门禁收官**：需统一验证全部前端测试文件、TypeScript 类型检查、ESLint、Biome 格式化、i18n 一致性检查与 Next.js 生产构建，确保 F01–F18 全域治理无回归，同时清理无效断言测试。

### 修复措施

1. 将遗漏的 3 处 `@/components/layout/{empty,error,loading}` 导入（`frontend/app/(main)/components/dashboard/latency-stage-map.tsx`、`frontend/app/(main)/components/dashboard/world-stage-map.tsx`、`frontend/app/(main)/admin/settings/components/openflare-ops.tsx`）统一迁移至 `@/components/common`。
2. 确认全库再无 `@/components/layout/{empty,error,loading}` 引用后，正式删除 3 个兼容转发文件：`frontend/components/layout/empty.tsx`、`frontend/components/layout/error.tsx`、`frontend/components/layout/loading.tsx`。
3. 核查 `frontend/tests/` 测试用例，确认无纯配置项个数或接口返回文案类无意义断言。

### 验证结果

- `pnpm vitest run`：82 个测试文件全部通过，395 个测试用例全部通过（82 passed / 395 passed）。
- `pnpm exec tsc --noEmit`：通过（0 错误）。
- `pnpm check:i18n`：通过。
- `pnpm lint`：ESLint 通过。
- `pnpm format:check`：Biome 检查 727 个文件，全部符合格式规范。
- `taskset -c 0-3 pnpm build`（清理 `.next` 后在受限 CPU 核心下避免容器 `pids.max` 限制）：Next.js 编译、TypeScript 检查与 79 个静态页面生成全部成功（exit 0）。
