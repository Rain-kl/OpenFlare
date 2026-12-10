---
name: "of-api-design-principles"
description: "OpenFlare 项目专用：当设计新 HTTP/WebSocket API、评审接口契约、规划资源命名与分页/过滤/错误语义、处理 Edge Agent 或外部自动化 API 兼容性，或设计版本演进方案（如 v1 到 v2 迁移、废弃策略）时必须使用。与 of-new-api 配合：本技能管契约设计与长期演进，of-new-api 管代码目录与路由注册落地。"
---

# OpenFlare API 设计原则与前向演进规范

本技能沉淀 **OpenFlare** 当前的 API 契约基线与面向长期演进的设计原则，作为接口设计评审与新模块规划的唯一设计参考（具体 Go 目录划分与路由文件挂载步骤见 [`of-new-api`](../of-new-api/SKILL.md)）。

---

## 一、与 `of-new-api` 的边界划分

| 技能 | 关注点 | 何时使用 |
| :--- | :--- | :--- |
| **`of-api-design-principles`（本技能）** | URL 语义、域归属、请求/响应 DTO、分页/过滤、错误码、幂等与限流、向后兼容与版本演进 | 设计新接口契约、评审变更是否破坏兼容、规划新域或 v2 演进 |
| [`of-new-api`](../of-new-api/SKILL.md) | `router/root` / `router/v1` 文件组织、`routers.go` / `logics.go` / `errs.go`、Swagger 与质量门禁 | 已经定好契约，准备编写 Go 代码并挂路由 |

---

## 二、OpenFlare 现行 API 契约基线

### 1. API 面与路由域划分

| 路径前缀 | 调用方与定位 | 鉴权与关键中间件 | 路由入口 |
| :--- | :--- | :--- | :--- |
| `/api/v1/d/...` | OpenFlare 控制面核心业务（节点、流量、DNS、SmartDNS、Tunnel、TLS、Pages、Compute 等） | `oauth.LoginRequired()` + `admin.LoginAdminRequired()` + `publication.WakeAfterWrite` | `internal/router/v1/openflare_console.go` 等 |
| `/api/v1/admin/...` | 系统级管理（用户、系统设置、任务、数据库控制台等） | `oauth.LoginRequired()` + `admin.LoginAdminRequired()` | `internal/router/v1/admin.go` |
| `/api/v1/user/...` | 普通登录用户基础接口（OAuth、上传等） | `oauth.LoginRequired()` | `internal/router/v1/user.go` |
| `/api/v1/public/...` | 公开配置、验证码、健康检查等 | 公开（按需限流 / Captcha） | `internal/router/v1/user.go` |
| `/api/v1/agent/...`、`/relay/...`、`/tunnel/...`、`/dns-agent/...` | 边缘节点 / 中继 / 权威 DNS 协议与长连接 | 节点注册凭证（`RegisterAuth`）或节点 Token（`Auth`） | `internal/router/v1/openflare_edge.go` |
| `/api/v1/automation/...` | 外部自动化 / 编程接口 | API Key / Automation 鉴权 | `internal/router/v1/automation.go` |
| 根路径 `/f/:id`、`/swagger/*any`、`/robots.txt` | 静态文件、文档、特定回调 | 公开或独立校验 | `internal/router/root/` |

### 2. 统一响应信封与 HTTP 状态码约定

- **信封格式**（定义于 `internal/shared/response/response.go`）：
  ```json
  // 成功（始终 HTTP 200）
  { "error_msg": "", "data": ... }

  // 失败（由 ErrorHandlerMiddleware 统一写出，HTTP 4xx / 5xx）
  { "error_msg": "camelCaseErrorKey", "data": null }
  ```
- **成功构造**：`c.JSON(http.StatusOK, response.OK(data))` 或 `c.JSON(http.StatusOK, response.OKNil())`。
- **失败构造**：仅调用 `internal/shared/response/abort.go` 中的 `response.Abort*`（400 / 401 / 403 / 404 / 409 / 429 / 500），**禁止**在 Handler 中直接 `c.JSON(..., response.Err(...))` 或用 HTTP 200 返回错误。
- **错误消息规范**：面向用户/前端的错误使用模块内 `errs.go` 定义的 camelCase 字符串常量（配合前端 i18n 映射），禁止泄露数据库驱动错误、SQL 或堆栈。

### 3. 请求绑定、集合路由与分页基线

- **集合路由注册**：使用 `httpx.RegisterCollection(group, "GET", handler)` 同时兼容带/不带尾斜杠。
- **参数校验复用 `internal/shared/httpx`**：`BindJSON`、`IDParam`、`NamedIDParam`、`PositiveUint32Param`、`PositiveUint64Param`、`OptionalPositiveUint32Query`、`AbortNotFoundIfMissing`。
- **标准列表分页**：常规后台管理列表返回 `data: { total, results }`；查询参数显式限制 `page_size` 上限（防止一次性拉爆内存/数据库），排序字段必须经白名单映射而非拼接用户输入。

### 4. Swagger 契约文档

- 所有 HTTP API 必须维护完整 Swaggo 注释；成功响应使用具体 DTO 或 `response.Any`，并声明所有可能触发的 `@Failure` 状态码。
- 接口签名或 DTO 变更后必须运行 `make swagger`。

---

## 三、前向支持与长期演进原则 (Future-Proofing)

为保证随着 OpenFlare 节点规模扩大、外部自动化接入增多以及未来跨版本迭代，本设计规范长期有效且无需推倒重来，新设计与重构须遵循以下原则：

### 1. 路由风格演进：兼容历史 RPC，新域走向清晰资源语义

- **现状兼容**：现有 `/api/v1/d/...` 下已存在 `/update`、`/update-batch`、`/sync`、`/lookup` 等动作型端点，**禁止**无故改路径破坏既有前端或脚本调用。
- **新域与对外 API 演进**：全新独立域（尤其面向外部调用的 `/api/v1/automation/...` 或未来 `/api/v2/...`）优先采用资源名词复数 + 标准 HTTP 动词语义：
  - 资源集合：`GET /resources`、`POST /resources`
  - 单资源操作：`GET /resources/:id`、`PATCH /resources/:id`、`DELETE /resources/:id`
  - 无法自然映射为 CRUD 的状态机跃迁或运维动作，统一建模为资源子动作：`POST /nodes/:id/drain`、`POST /zones/:id/purge-cache`。
- URL 嵌套不超过两层（如 `/projects/:project_id/deployments`），更深层资源提升为独立顶层资源。

### 2. 严格向后兼容的演化策略（Additive-Only Evolution）

在同一主版本（如 `/api/v1/...`）内演进时，尤其是 **Edge Agent 协议** 与 **Automation 开放接口**：

- **允许（安全变更）**：
  - 在响应 DTO 中新增字段
  - 在请求 DTO 中新增**可选字段**（带向后兼容默认值）
  - 新增枚举值前先确认客户端/边缘节点具备未知值回退能力
- **禁止（破坏性变更，必须升版本或双写过渡）**：
  - 删除或重命名现有 JSON 字段
  - 改变字段类型（如 `int` ↔ `string`、单值 ↔ 数组）
  - 将原先可选的请求字段改为必填
  - 更改现有 `errs.go` 错误码常量名或关键 HTTP 状态码

### 3. 大规模数据集分页双轨演进

| 数据特征 | 分页模式 | 适用场景 |
| :--- | :--- | :--- |
| 中小规模配置/管理列表（需跳页与总数） | Offset 分页：`{ total, results }` | 节点列表、域名、用户、策略规则、任务列表 |
| 高写入时序 / 日志 / 百万级流水 | **Cursor / Keyset 游标分页**：基于索引键如 `(captured_at, id)`，返回 `{ results, next_cursor, has_more }` | 访问日志、可观测指标、网络质量样本（避免深翻页慢查询与全表 `COUNT(*)`） |

### 4. 版本升级与 Edge Agent N-1 兼容窗口

- 仅当发生破坏性契约变更（响应结构重组、认证方式更换、分页结构改变）时，才引入新主版本路径（如 `/api/v2/...`，对应 `internal/router/v2/`）。
- 新旧版本路由**共享下层控制面模块用例（`internal/controlplane/*`）或业务层 `logics.go` / `service.go`**，只在 Handler 与 DTO 适配层做转换，不复制业务逻辑。
- 对已部署在远端的边缘节点（`/api/v1/agent/...`、`/relay/...`、`/dns-agent/...`）：控制面必须保持至少 **N-1 版本的协议兼容**；废弃接口需在响应头或文档中明确迁移窗口，确认节点全部升级后再下线。

### 5. 并发控制、幂等性与多协议扩展

- **并发冲突与幂等**：资源创建或状态冲突返回 `409 Conflict`（`response.AbortConflict`）；高并发配置下发与并发更新优先使用版本号/乐观锁字段防静默覆盖；外部重试敏感接口支持幂等键或自然唯一键去重。
- **限流保护**：登录、公开查询、高成本探测/批处理端点必须配置合理限流，超限统一返回 `429 Too Many Requests`（`response.AbortTooManyRequests`）。
- **面向多协议复用**：所有核心编排留在无 `*gin.Context` 依赖的 `logics.go` / `service.go`（入参 `context.Context`），确保未来新增 WebSocket 推送、SSE 流式输出、gRPC 或 CLI 子命令时可直接复用核心业务。

### 6. MCP 与 CLI 自动化契约最佳实践

在 `internal/apps/openflare/automation/` 设计或扩展对外契约（`@x-automation` + `tools/codegen/generate-automation-catalog`）时，必须遵守以下准则（详细清单参见 `docs/reference/mcp-cli-support.md`）：

1. **三层暴露准入判定表（严格约束 `MCP <= CLI`）**：

| 准入级别 | `transports` 配置 | 适用场景与典型特征 | 典型样例 |
| :--- | :--- | :--- | :--- |
| **Web 控制台独占（不接入）** | 不注册 Handler | 违反闭环凭证原则（建改/解封不回显令牌或需输入外部明文密钥）、破坏性清理（删日志/清缓存/删执行审计）、底层系统维护（DB/用户/全局系统选项/Asynq 队列/Cron 排程）、高阶可视化编辑器 | `node create/unquarantine`、`tunnel create`、`waf DAG` 画布 |
| **MCP + CLI（默认标准）** | 默认省略（等价 `["cli","mcp"]`），必填 `"cli":"<grp> <cmd>"` | 运维终端、CI/CD 脚本与 AI/Agent 共享的高内聚核心能力；所有面向 MCP 暴露的操作**必须同时注册 CLI** | `zone/domain/site/origin`、证书、`waf/attack-group/ip-group`、`node/exec/compute/pages`、`tunnels/smartdns/cf`、`performance/ping/nettools`、`admin audit` |
| **仅 CLI（按需收紧 MCP 上下文）** | `"transports":["cli"]`，仍需填 `"cli":"<grp> <cmd>"` | 仅限运维脚本或大载荷长尾操作、无需占用 Agent 上下文窗口时使用；**严禁声明 `["mcp"]`（禁止 `MCP > CLI`）** | 若未来需要把某些 CLI 操作排除出 `/mcp` 时使用（代码生成器自动拦截缺 `"cli"` 配置） |

2. **高内聚设计（拒绝 1:1 Web 接口镜像膨胀）**：
   - **读操作聚合**：用「集合路径 `GET /resources` + 可选 `query` 参数（如 `resource_id`、`view`、`include_health`）」代替同时拆出 `*_list`、`*_get`、`*_health`（注意：`path` 参数在生成器中被强制要求必填，因此 `list + get` 合并必须使用可选 `query` 参数）。
   - **建改聚合与多动作控制**：通过 `POST /resources` 搭配可选 ID 实现 `*_save`（无 ID 创建、有 ID 更新），或使用带强枚举 `action`（如 `deploy|revoke|start|stop|restart`）的 `POST /resources/{id}/control`；局部配置更新与增量绑定合并为原子 `PATCH` 事务（如 `openflare_site_update` 通过 `db.WithinTx` 同时更新路由与代理设置）。
   - **禁止无类型万能袋**：严禁把合并接口做成 `action + payload: object`（无静态类型的自由 JSON 对象），必须声明扁平可读的强类型字段与 `enums`/`pattern`/`minimum` 约束，保证 LLM 工具调用与 CLI 校验都能依赖静态 Schema。
3. **Token 效率与传输容错**：
   - MCP `tools/list` 故意省略 `outputSchema`（`transports.go`）且默认保持简洁描述，避免 Schema 膨胀占满 Agent 上下文。
   - 对参数全部可选的查询接口，保障 MCP 客户端传入 `null` 或省略 `arguments` 时能自动按 `{}` 处理；流式或大文本查询必须提供有界窗口与字节截断保护（如 `runtime-logs` 有界捕获、`exec list` `64 KiB` 上限）。
4. **Scope 与基线台账**：
   - 优先复用既有的 `<domain>:read` / `<domain>:write` Scope，避免随意新增破坏已有 OAuth 同意页/i18n 翻译键的 Scope 名称。
   - 任何控制面新增接口无论是否暴露到 MCP/CLI，都必须在 `docs/reference/mcp-cli-support.md` 留下明确行标注（支持方式或保留控制台原因），保证覆盖率排查可追溯。

---

## 四、设计自检清单

交付或评审接口方案前，可对照 [`assets/api-design-checklist.md`](assets/api-design-checklist.md) 快速过一遍边界、兼容性与性能风险。
