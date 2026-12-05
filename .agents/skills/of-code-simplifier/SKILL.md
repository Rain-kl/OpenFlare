---
name: "of-code-simplifier"
description: "OpenFlare 项目专用：在不改变既有行为的前提下，对近期修改或指定范围的 Go 后端与 Next.js/TypeScript 前端代码做可读性精简、降嵌套、去重与分层对齐；严格服从 AGENTS.md 硬性约束，不做破坏边界或误删防护的过度简化。"
---

# OpenFlare 代码精简指南

目标是让**近期改动**或**显式指定范围**的代码更清晰、直观、易维护，同时**100% 保持既有功能、接口契约、错误语义与性能特征不变**。

## 核心原则

1. **保持行为等价**：只改“怎么实现”，不改“做什么”。不擅自改变返回码、字段结构、默认值、排序或边界校验。
2. **优先显式可读，而非过度紧凑**：宁可写清楚的 `if/else`、`switch` 与早返回，也不要炫技式单行表达式或深层三元嵌套。
3. **局部收敛，不扩散无关重构**：只精简本次改动或指定模块，不顺手大改无关文件。
4. **绝不以“简化”之名破坏项目规范**：以下边界禁止删减或绕过：
   - 分层边界（`router` → 接入适配 / 控制面模块用例 → 模块私有 `internal/store`；日志与分析走 `internal/repository/logstore`；模块外禁止 `db.DB(`、`gorm.DB` 导出、`gorm/clause` 或 `TableName()`）
   - 日志与错误边界（禁止用 `_ = err` 吞掉重要错误；只在一个处理边界记一次日志）
   - 前端运行时安全守卫（`localStorage`/`sessionStorage` `try/catch`、`typeof window !== 'undefined'`、`useEffect` 定时器清理）

---

## Go 后端精简规范

- **降嵌套与早返回**：用 guard clause 尽早处理错误和边界条件，避免多层 `if err == nil { ... }`。
- **消除重复胶水代码**：
  - HTTP 参数绑定、ID 解析与错误映射优先复用 `internal/shared/httpx`（如 `BindJSON`、`IDParam`、`NamedIDParam`、`PositiveUint32Param`、`AbortNotFoundIfMissing`、`AbortBadRequestOnError`）与 `internal/shared/response`（`OK`、`OKNil`、`Abort*`）。
  - 同包内重复出现 3 次以上或跨函数耦合的校验/转换提取为单职责私有 helper，保持函数短小。
- **不跨层凑代码**：不要为了“少建函数”把业务逻辑、事务编排或 SQL 塞回 `routers.go`，也不要把纯逻辑函数硬绑死 `*gin.Context`。
- **并发与资源清理**：保留明确的 `context.Context` 传递与 `defer` 关闭逻辑，不删减错误检查。

## 前端 (Next.js / React / TypeScript) 精简规范

- **先复用现有公共组件与工具**：
  - 确认弹窗用 `ConfirmDialog`，带清除搜索用 `SearchInput`，状态标签用 `StatusBadge`，行内操作用 `ListActions` / `ListActionButton` / `ListActionSwitch`。
  - 工具函数统一用 `frontend/lib/utils.ts`（`getErrorMessage`、`copyTextToClipboard`、`safeRedirectTarget`、`formatDateTime`）与 `usePublicConfig()`、`getApiBaseUrl()`。
- **简化 JSX 与状态流**：
  - 消除重复的条件分支、无意义的中间状态同步（能由 props/query 直接派生就不用 `useEffect` + `useState`）。
  - 提取超过 ~600 行页面中的内聚子视图至邻近 `components/`，避免巨型组件。
- **保留必须的稳定性与安全写法**：保持 `Context.Provider` 的 `useMemo`、`useCallback`、卸载清理与箭头函数包装静态 Service 调用（`(p) => XxxService.create(p)`）。

---

## 执行流程

1. **锁定范围**：确认近期修改的 diff 或用户指定的目标文件。
2. **识别坏味道**：查找深层嵌套、重复片段、多余中间变量、过度抽象包装、未复用已有 `httpx` / `common` 组件的地方。
3. **小步重构并核对规范**：对照 [`AGENTS.md`](../../../AGENTS.md) 确认未引入分层违规、吞错或文案硬编码。
4. **按改动粒度验证**：
   - Go 改动：运行对应包 `go test`；API 变更后 `make swagger`；收尾 `make code-check` / `make format`。
   - 前端改动：运行相关 `vitest` / `pnpm exec tsc --noEmit` / `pnpm lint` / `pnpm format:check`。
