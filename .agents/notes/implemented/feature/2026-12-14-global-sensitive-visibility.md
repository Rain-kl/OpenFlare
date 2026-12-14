# Agent Note: 全站敏感字段声明式模糊与全局显隐控制

Status: implemented

## Problem

控制台此前仅在节点安装命令与 SmartDNS 实例凭据中维护局部 `showSecrets` / `showToken` 状态，其余基础设施 IP（DNS 解析指向 IP、反代上游与源站地址、边缘节点与 Tunnel/DNS/Compute 节点 IP、网络拓扑公网地址）、接入与引导令牌、部署命令以及证书私钥 PEM 均以明文呈现，在录屏或演示环境容易直接暴露。各字段自行维护显隐开关会导致跨弹窗、跨页签状态割裂，也不便于后续界面复用。

同时，边缘节点列表与卡片将地区、IP 与操作系统挤占展示，较长地理位置会在单行内截断节点 IP。

## Decision

建立基于[前端组件库与设计语言](../architecture/2026-11-29-frontend-design-system.md)的声明式全局显隐机制，业务字段只需使用统一组件包裹即可响应顶部开关，不再新增局部显隐逻辑：

1. **无 Provider 依赖的外部状态存储（`frontend/contexts/sensitive-visibility-context.tsx`）**：基于 `useSyncExternalStore` 持久化至 `localStorage`（键 `openflare-sensitive-revealed`，SSR、无存储权限或损坏值一律回退为 `false`），按订阅计数动态挂载 `storage` 事件监听实现跨标签页同步，并在存储异常时保留内存回退态。任意业务页、Portals 浮层及仅挂载 Intl/Query 的组件单测无需额外包裹根 Provider 即可直接订阅。`<SensitiveVisibilityProvider>` 仍保留在 `RootLayout`，将状态同步至 `document.documentElement.dataset.sensitiveRevealed`。
2. **声明式组件与全局开关（`frontend/components/common/sensitive.tsx`，经 `@/components/common` 导出）**：
   - `<Sensitive>` 在隐藏态施加 `blur-xs select-none` 并标记 `data-sensitive-hidden="true"`；空值或纯空白时直接原样渲染未模糊的 `fallback`；支持 `asChild`（Radix `Slot`）以直接作用于表单控件等单节点。
   - **悬停防泄漏约定**：原生 `title` 属性仅在 `revealed === true` 时透传给 DOM，避免表格截断列的浏览器悬停提示在模糊状态下泄露明文。凡对截断敏感内容加 `title` 提示的页面，必须传给 `<Sensitive title={...}>` 而非外层容器。
   - **边框保真约定**：对 `<Input>`、`<Textarea>` 或 `<pre>` 应用模糊时，外层保留清晰无模糊的边框容器，仅对内层文本或去除自身边框的 `asChild` 输入控件施加模糊。
   - `<SensitiveVisibilityToggle>` 挂载于 `SiteHeader` 桌面端与移动端语言切换器（`LanguageSwitcher`）紧邻左侧。
3. **语义边界与旧开关退役**：
   - 必须包裹：DNS 解析指向记录与绑定节点 IP、Cloudflare 分组与成员 IP、SmartDNS 实例公网 IP 与模拟响应节点 IP、反代上游列表及隧道上游地址、源站地址、边缘/Compute/Tunnel 连接器与入口 IP、拓扑节点公网地址、节点/SmartDNS/Tunnel/自动发现的部署命令与令牌、新生成个人访问令牌、证书私钥 PEM。
   - 不得包裹：访客或被测 IP（访问日志、攻击事件、IP 画像、IP 组、SmartDNS 模拟器客户端前缀 `client_prefix`、网络工具探测目标输入与结果）。
   - 退役 `InstallCommand` 与 `SmartDNSDeploymentCommands` 中的局部 `showSecrets` / `showToken` 状态、按钮、`<TOKEN>` 占位替代逻辑及对应的 `showToken` / `hideToken` 国际化键。
   - 通过共享组件 `GroupTargetSummary`（`frontend/app/(main)/cloudflare/components/group-target-summary.tsx`）与判定辅助 `isSensitiveUpstreamRoute`（`frontend/app/(main)/proxy-routes/components/helpers.ts`）统一目标摘要与非项目型上游的判定规则，避免在列表和详情页重复分支逻辑。
4. **边缘节点列表排版调整（`frontend/app/(main)/nodes/components/nodes-table.tsx`）**：列表与卡片中的 `NodeIdentity` 不再显示操作系统名称（`monitoring.system`），仅在第二行展示地理位置，在第三行通过富文本 `nodes.ipLine` 单独展示节点 IP 并由 `<Sensitive>` 包裹。已同步更新[探测与节点可观测性](./2026-11-24-probe-and-node-observability.md)。

## Alternatives considered

- **仅使用 React Context 传递可见状态**：实现简单，但项目大量路由级与组件级 Vitest 测试仅挂载 `NextIntlClientProvider` 与 `QueryClientProvider` 而不经过 `RootLayout`；若离开 Provider 就报错或无法联动，会破坏组件独立测试能力。改用模块级 `useSyncExternalStore` 后，组件在有无 Provider 环境中行为一致。
- **使用全局 CSS 后代选择器 + `data-sensitive-revealed` 属性直接控样式**：可少写几行 JS 读取 hook，但无法阻止外层或元素自身的 `title` 悬停明文泄露，也无法对空值占位 `fallback` 自动跳过模糊。
- **以星号或字符脱敏替代 `blur-xs`**：改变字符宽度会导致表格列宽与命令行换行在切换时剧烈抖动，且明确需要视觉模糊遮罩效果。

## Consequences

- **收益**：后续界面增加敏感字段只需包裹 `<Sensitive>`（或通过 `t.rich` 的 `<sensitive>` 标签），零状态样板代码且全站跨标签页、跨弹窗即时联动。
- **代价与约束**：`blur-xs` 属于展示层遮罩，DOM 文本节点与辅助技术文本仍包含原始值，便于切换显示与页面筛选而不额外引入密文状态管理；数据访问权限边界仍完全由后端会话与 API 鉴权控制。测试模态框组件时若从外部触发显隐，应注意 Radix `Dialog` 打开时会为对话框外兄弟节点添加 `aria-hidden="true"`。

验证：新增 `frontend/tests/unit/sensitive-visibility.test.tsx` 覆盖存储持久化、损坏恢复、跨标签页事件、`asChild`、`title` 防泄露、局部开关退役及对话弹窗联动，并更新 `frontend/tests/openflare/node-pagination.test.tsx` 验证节点列表及卡片不再显示操作系统且 IP 默认处于隐藏态；同步通过 `check:i18n`、`tsc --noEmit`、`eslint`、`biome format:check`、`vitest run` 与 Next.js 生产构建检查。
