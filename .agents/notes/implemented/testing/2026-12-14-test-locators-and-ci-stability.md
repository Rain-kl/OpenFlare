# Agent Note: 前端测试定位解耦、jsdom 基建与 BatchWriter 测试竞态治理

Status: implemented

## Problem

`Test OpenFlare Server` 流水线连续在微小改动后集成失败，集中暴露了四类根因：

1. **测试通过显示名耦合 UI 文案**：`tests/openflare/attack-protection.test.tsx` 与 `tests/openflare/nettools-node-selector.test.tsx` 直接用显示文本定位组件（如 `getByRole('link', { name: '返回攻击防护' })`、`findByRole('button', { name: /执行探测的边缘节点/ })`、`'全部在线 (2)'`、`getByLabelText('目标地址')`）。`20d2ba427` 精简中英文案后，业务行为毫无变化，但两组测试立即全军覆没。
2. **jsdom 全局 polyfill 缺失与用例顺序耦合**：`frontend/tests/setup.ts` 仅补了 `ResizeObserver`，各测试文件各自在用例或 `beforeEach` 中零散打补丁。`attack-protection.test.tsx` 更将 `HTMLElement.prototype.scrollIntoView ??= vi.fn()` 放在第 1 个用例中段；第 1 个用例提前失败后，第 2 个用例打开 Radix `Select` 时触发未捕获异常 `TypeError: candidate?.scrollIntoView is not a function`，导致 `<SelectItem>` 无法挂载。同时 `Range.prototype.getClientRects` / `getBoundingClientRect` 缺失导致 `@codemirror/view` 在测试日志持续抛出异常。
3. **残缺手写词典与遗漏门禁**：`tests/unit/admin-management.test.tsx` 与 `tests/unit/ops-tasks-files.test.tsx` 手写局部 `messages` 对象，菜单/运行时键新增后产生 `IntlError: MISSING_MESSAGE`；`AGENTS.md` 此前未禁止按显示名定位组件，也未强制修改 `messages/` 时跑全量 `vitest`。
4. **Go 异步测试竞态**：`internal/infra/persistence/batchwriter/writer_test.go` 的 `TestWriterTryEnqueueDropsWhenFull` 与 `TestWriterStatsTracksDrops` 设置 `QueueSize = 1, MaxBatchSize = 10` 并启动后台消费协程后连续调用 `TryEnqueue(1)` 与 `TryEnqueue(2)` 断言后者必被丢弃；调度器一旦在两次入队之间唤醒后台协程取走第 1 条，测试即间歇性失败（`TryEnqueue(2) = true, want false`，实测 50 次复现 4 次，对应 CI 失败 `#49223689135`）。

## Decision

1. **禁止测试通过显示名定位组件并落盘门禁**：
   - 为 `attack-protection` 与 `network-tools` 页面/组件补充稳定 `data-testid`，重写 `attack-protection.test.tsx` 与 `nettools-node-selector.test.tsx` 全部组件定位为 `getByTestId` / `within()` 结构作用域，仅在结构化定位后断言渲染出的业务数据或经 `createTranslator` 解析的词典文本。
   - 新增基于 TypeScript AST 的静态检查脚本 `frontend/scripts/check-test-locators.mjs` 与脚本入口 `pnpm check:test-locators`，接入 `.github/workflows/test-openflare-server.yml` 与 `.github/workflows/eslint.yml`。脚本禁止新增或扩大以下显示名定位：`ByRole(..., { name })`、`ByLabelText`、`ByPlaceholderText`、`ByTitle`、`ByAltText`，以及在 `user.*` / `fireEvent.*` / `.closest()` 中通过 `ByText` 定位交互控件；对尚未迁移的 59 个存量测试文件通过 `frontend/scripts/test-locators-baseline.json` 棘轮锁死上限，只允许减少、禁止新增。
   - 同步更新 `AGENTS.md`：明确禁止在测试中通过显示名定位组件，要求修改 `frontend/messages/`、公共 UI 组件或共享测试基建时必须执行全量 `pnpm vitest run`。
2. **统一 jsdom 测试基建与词典基线**：
   - 在 `frontend/tests/setup.ts` 统一补全 `Element/HTMLElement.prototype.scrollIntoView`、`hasPointerCapture`、`setPointerCapture`、`releasePointerCapture` 与 `Range.prototype.getBoundingClientRect` / `getClientRects`，移除 `attack-protection.test.tsx` 与 `nettools-node-selector.test.tsx` 的局部原型补丁。
   - 让 `admin-management.test.tsx` 与 `ops-tasks-files.test.tsx` 基于 `@/messages/en.json` 展开再叠加测试局部键，消除 `MISSING_MESSAGE`。
3. **消除 `batchwriter` 丢弃测试调度竞态**：
   - 在 `internal/infra/persistence/batchwriter/writer_test.go` 提取共享夹具 `startBlockedDropWriter`，以 `MaxBatchSize = 1` + 通道屏障（`inFlush` / `release`）将消费协程确定性停泊在 `flush()` 内部后再填满 1 槽队列并验证第 2 条被丢弃，建立严格 happens-before 顺序。

4. **隔离大型表单的交互场景**：WAF 目录、性能策略和 SmartDNS 编辑器按独立保存结果拆分用例。只验证最终值时用 `fireEvent.change` 一次输入，键盘导航和弹窗开关仍按实际交互验证。逐字输入会反复渲染整张表单；用例超时后未结束的键盘事件还可能写进下一个用例的输入框。延长全局超时不能解决串扰。

相关约束见[前端组件库与设计语言收敛](../architecture/2026-11-29-frontend-design-system.md)与[构建工具链与 CI 门禁](../process/2026-11-21-build-toolchain-and-ci-gates.md)。

## Alternatives considered

### 仅改测试使用 `zhCN` 词典引用而不引入 `data-testid`
虽然 `getByRole('button', { name: zhCN.xxx })` 能抵抗纯文本改写，但仍与按钮/链接内部 DOM 组合耦合（如 `NodeSelector` 按钮同时渲染标题与 `<Badge>` 计数导致可访问名称拼接变化，或按钮改为纯图标、同页出现多个同名“编辑/保存”操作）；且无法从根本上阻止新测试继续手写显示名。采用 `data-testid` 结构定位并辅以 AST 检查更稳健。

### 一次性全量重写全部 59 个存量测试文件
全仓现有 59 个测试文件含 682 处历史显示名定位（其中 33 个文件含 270 处硬编码中文 `ByRole(..., { name })`）。在单次 CI 修复中顺手改动几十个无关生产页面与测试文件会放大变更面与回归风险；因此沿用[构建工具链与 CI 门禁](../process/2026-11-21-build-toolchain-and-ci-gates.md)的棘轮门禁思路，先清零当前失败与受波及文件并锁死增量，存量按模块分批迁移。

## Consequences

- **收益**：修复 CI 失败的 2 个前端测试文件（含跨用例顺序依赖隐患）与 1 处 Go 并发测试竞态；消除 `ip-groups.test.tsx` 的 CodeMirror `getClientRects` 报错与 `admin-management.test.tsx` 的 `MISSING_MESSAGE` 噪声；新增或修改任何前端测试若引入显示名定位会在 `check:test-locators` 阶段直接被拦截。
- **代价与剩余风险**：59 个存量文件（尤其 33 个硬编码中文文案定位的测试文件）仍记录在 `test-locators-baseline.json` 中；若后续再次修改这些模块对应的中文词典且未按新版 `AGENTS.md` 执行全量 `pnpm vitest run`，对应存量测试仍可能受文案变更影响，需在后续迭代中逐步清零基线。
- **验证**：
  - 前端：`node scripts/generate-pow-assets.mjs --check`、`node scripts/merge-i18n-fragments.mjs`、`pnpm format:check`（843 文件）、`pnpm exec tsc --noEmit --jsx preserve`、`pnpm check:i18n`（7417 keys / 3 locales）、`pnpm check:test-locators`（99 文件，受控基线 59 文件，`attack-protection.test.tsx` 与 `nettools-node-selector.test.tsx` 为 0）、`npx eslint . --max-warnings 0`、`pnpm vitest run`（99 文件 / 505 用例全过，含 `attack-protection.test.tsx` 独立子用例验证）。
  - 后端：`go test -race -count=100 ./internal/infra/persistence/batchwriter`（100/100 通过）。
