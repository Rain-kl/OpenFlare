---
name: "of-new-api"
description: "Wavelet 项目专用：当新增或修改自定义业务 API、新增业务路由、新增 service 层核心逻辑时必须使用。本技能指导包职责划分、推荐文件结构、路由解耦、Swagger 文档生成与质量门禁验证。"
---

# 新增业务 API 开发与路由注册规范

本技能是 Wavelet 项目接口开发与路由注册的唯一指导规范。在开发任何新接口前，请严格按照本指南进行架构决策与路由注册。

---

## 核心路由准则与防线 (Routing Governance & Guardrails)

Wavelet 后端路由采用了**严格的框架层与业务层隔离机制**。请牢记以下开发原则：

1. **路由器与业务解耦**：
   - `internal/router/router.go` 只负责顶层引擎配置与委派，**禁止直接挂载业务 Handler**：
     - `internal/router/root/root.go`、`default.go`（公开文件服务、robots.txt、Swagger）、`frontend.go`（前端静态服务）
     - `internal/router/v1/v1.go`（V1 分发层协调器）
     - `internal/router/v1/admin.go`（系统管理员端管理接口）
     - `internal/router/v1/user.go`（普通用户端基础接口、OAuth 及公开接口）
     - `internal/router/v1/openflare_console.go`（OpenFlare 控制台管理接口）
     - `internal/router/v1/openflare_edge.go`（Agent / Relay / Tunnel 边缘节点协议接口）
2. **新业务路由放置原则**：
   - 已有域接口扩充：在对应的领域路由文件（如 `internal/router/v1/admin.go`、`user.go`、`openflare_console.go`）中挂载，**不要**堆砌进 `router.go` 或 `v1.go`。
   - 全新独立域 / 根路径特殊路由：在 `internal/router/v1/<domain>.go`（或 `internal/router/root/<domain>.go`）新建独立注册文件与 `register<Domain>Routes(...)` 函数，并在 `v1.go`（或 `root.go`）中调用。

---

## 路由归属判定表 (Where should I register my new API?)

根据接口的**访问路径特征**和**访问身份/限制条件**，决定将新开发的 API 挂载至何处：

| 目标 API 路径特征 | 访问身份/条件限制 | 对应的路由注册入口 |
| :--- | :--- | :--- |
| **`/my-custom-path`** (挂载在根路径下的特殊业务接口) | 按需配置中间件 | `internal/router/root/<domain>.go`，由 `root/root.go` 调用 |
| **`/api/v1/<domain>/...`** (API v1 下的独立新业务域) | 按需配置中间件 | `internal/router/v1/<domain>.go`，由 `v1/v1.go` 调用 |
| **`/api/v1/d/...`** / **`/api/v1/agent/...`** (OpenFlare 控制面/节点协议接口) | 管理员或节点 Token 鉴权 | `v1/openflare_console.go` / `v1/openflare_edge.go` |
| **`/api/v1/admin/...`** (系统管理员管理端接口) | 需要管理员登录 (`admin.LoginAdminRequired()`) | `v1/admin.go` |
| **`/api/v1/user/...`** (普通用户基础接口) | 需要普通用户登录 (`oauth.LoginRequired()`) | `v1/user.go` |
| **`/api/v1/public/...`** (Captcha、Config 等系统公开接口) | 所有人 (无条件 / 公开) | `v1/user.go` |
| **`GET /f/:id`**, **`GET /robots.txt`**, **`GET /swagger/*any`** (系统级根路径接口) | 所有人 (无条件 / 公开) | `root/default.go` |

---

## 两个路由分层示例 (Root vs V1)

### 1. 根路径扩展：`internal/router/root/<domain>.go`

* **适用场景**：适用于需要**直接挂载在主域名根路径下**的特殊业务接口（如第三方 Webhook 回调、短链接重定向等，不需要 `/api/v1` 前缀）。
* **用法示例**：
  在 `internal/router/root/<domain>.go` 中实现，并在 `internal/router/root/root.go` 的 `RegisterRootRoutes` 中调用：
  ```go
  package root

  import (
  	"github.com/Rain-kl/OpenFlare/internal/apps/custom"
  	"github.com/gin-gonic/gin"
  )

  func registerCustomRootRoutes(r *gin.Engine) {
  	// 挂载到根路径下，如 GET /my-custom-webhook
  	r.GET("/my-custom-webhook", custom.HandleRootWebhook)
  }
  ```

### 2. V1 API 扩展：`internal/router/v1/<domain>.go`

* **适用场景**：适用于标准的**业务 API**，挂载在 `/api/v1/...` 前缀下，可按需挂载用户/管理员中间件。
* **用法示例**：
  在 `internal/router/v1/<domain>.go` 中实现，并在 `internal/router/v1/v1.go` 的 `RegisterV1Routes` 中调用：
  ```go
  package v1

  import (
  	"github.com/Rain-kl/OpenFlare/internal/apps/custom"
  	"github.com/gin-gonic/gin"
  )

  func registerCustomRoutes(apiV1Router *gin.RouterGroup) {
  	customRouter := apiV1Router.Group("/custom")
  	{
  		// 挂载到 /api/v1/custom 下，例如：POST /api/v1/custom/action
  		customRouter.POST("/action", custom.DoActionHandler)
  	}
  }
  ```

---

## 建议创建/修改的文件结构 (Recommended Directory Structure)

当新增一套定制的业务接口（例如名为 `custom` 的业务模块）时，建议采用以下标准文件结构：

```text
internal/
├── router/
│   ├── root/
│   │   ├── root.go             # [按需修改] 委派调用根路径模块注册函数
│   │   └── <domain>.go         # [新建/修改] 根路径业务路由注册
│   └── v1/
│       ├── v1.go               # [按需修改] 委派调用 V1 模块注册函数
│       └── <domain>.go         # [新建/修改] V1 业务路由注册
├── controlplane/               # [核心控制面域] 受 architecture_test.go DAG 约束
│   └── <domain>/
│       ├── <usecases>.go       # 包根暴露用例接口与无 gorm 标签/TableName 的读取投影
│       └── internal/store/     # 模块私有持久化与 *Row / TableName() GORM 模型
└── apps/
    ├── openflare/<domain>/     # 控制面 HTTP/Agent 接入与编排，内部 Store 放 internal/store
    └── <domain>/
        ├── routers.go          # HTTP Handlers (Gin)，负责参数绑定、校验与响应
        ├── logics.go           # 业务逻辑层：承载模块内纯 Go 编排，不依赖 *gin.Context
        └── errs.go             # 存放模块特有的业务错误常量定义（可选）
```

---

## 核心开发步骤 (Step-by-Step Flow)

### 步骤 1：数据库定义与迁移
如果自定义功能涉及新表或字段，请参考 [of-database-migration](../of-database-migration/SKILL.md) 技能，在 `internal/infra/persistence/migrator/goose/` 目录下编写迁移文件，在所属模块的 `internal/store` 中定义表模型和持久化操作。控制面接口通过模块包根暴露用例与读取投影。跨模块事务用 `db.WithinTx` 传播上下文。

### 步骤 2：在控制面模块或业务层实现逻辑（`internal/controlplane/*` / `logics.go`）
- **控制面核心域（`internal/controlplane/<domain>/`）**：模块包根暴露接收 `context.Context` 的用例与最小读取投影，表模型与 `db.DB(` 访问收口在 `<domain>/internal/store/`；遵循 `internal/controlplane/architecture_test.go` 的 DAG 约束。
- **应用接入与独立域（`internal/apps/<domain>/logics.go`）**：定义接收 `context.Context` 且不依赖 `*gin.Context` 的函数，易于单元测试与 Worker 复用（参考 `internal/apps/user/logics.go`）。`internal/apps/openflare/...` 在 `internal/store` 之外**禁止**调用 `db.DB(`、导入 `gorm.io/gorm/clause`、暴露 `gorm.DB` 或定义 `TableName() string`。
- **有状态编排**：若需注入外部客户端或配置对象，可定义小型 Service 结构体（**禁止**把 `*gorm.DB` 作为跨模块参数或字段暴露）。
- **跨模块副作用（推送、任务监听、传输唤醒等）**：核心业务与控制面模块通过 `internal/listener` 发射域事件，禁止直接 `import` push 或传输层（`websocket` / `agent`）；装配统一在 `internal/platform/bootstrap` 完成（参见 `of-push-notification` skill）。

### 步骤 3：编写 HTTP Handler (`routers.go`)
在 `internal/apps/<domain>/routers.go`（或控制面接入适配器）中编写 Handler：
- 负责请求参数绑定与校验（复用 `internal/shared/httpx` 或 `ShouldBindJSON` / `ShouldBindQuery`）。
- 负责提取 Session / 用户身份。
- 调用控制面用例或 `logics.go`，并使用 `github.com/Rain-kl/OpenFlare/internal/shared/response` 统一返回响应：
  - 成功时返回：`c.JSON(http.StatusOK, response.OK(data))` 或 `c.JSON(http.StatusOK, response.OKNil())`
  - 失败时使用：`response.AbortBadRequest(c, ...)`、`response.AbortInternal(c, ...)` 等由 `ErrorHandlerMiddleware` 统一输出
- 编写规范的 Swagger 注释（`@Success 200` 与所有 `@Failure`）。

### 步骤 4：在模块路由注册文件中挂载路由
根据 **路由归属判定表**，在对应的 `internal/router/root/<domain>.go` 或 `internal/router/v1/<domain>.go` 中编写注册代码，将路由路径绑定到步骤 3 中编写的 Handler。

### 步骤 5：判定并按需接入 MCP / CLI 自动化契约
每当在控制面（`/api/v1/d/*` 或系统运维接口）新增接口时，**禁止**默认不做评估或盲目 1:1 镜像暴露，须按以下决策流程处理（详见 `of-api-design-principles` 技能）：

1. **判断是否应当接入 MCP / CLI（硬性要求：`MCP <= CLI`）**：
   - **必须保留在 Web 控制台（禁止接入）**：
     - 违反**闭环凭证原则**：创建/解封后需要向管理员回显一次性接入令牌、安装命令或录入外部明文 API 密钥的接口（如 Node/Tunnel/SmartDNS 实例创建与解封、DNS/Cloudflare 凭据配置）；
     - 破坏性系统维护与底层控制：数据库管理、用户/角色与授权管理、全局 `system_configs`/选项开关、缓存/日志清理、底层任务队列与 Cron 排程编排；
     - 强可视化交互编辑：WAF DAG 规则画布、SmartDNS 树形编辑器、大批量表格勾选编辑。
   - **MCP + CLI（默认标准：`transports` 省略）**：运维终端、CI/CD 脚本与 AI/Agent 共享的高内聚接口；**凡开放给 MCP 的能力必须同步提供 CLI 命令**（必填 `"cli": "<grp> <cmd>"`）。
   - **仅 CLI（`transports: ["cli"]`）**：仅用于确需收紧 Agent 上下文窗口的场景（不暴露给 `/mcp`，仍须填写 `"cli"`）。**禁止声明 `transports: ["mcp"]`**（生成器强制保障 `MCP` 工具数量永远小于等于 `CLI`）。
2. **优先聚合扩展，避免工具爆炸**：
   - 新增「单资源详情 / 健康 / 扩展视图」→ 优先扩展现有 `*_list` 的可选 `query` 参数（如 `node_record_id`、`include_health`、`view`），不要再单独拆 `*_get`；
   - 新增「同资源更新 / 多动作运维」→ 优先合并进 `*_save`（body 中带可选 ID）或强枚举 `action` 的 `*_control` / `*_release` 接口，保持扁平强类型静态 Schema（禁止无类型的 `action + payload: object`）；
   - 新增扩展字段、注解与 Handler 统一落在 `internal/apps/openflare/automation/`，遵循 `@x-automation` 注释契约并填写 `"cli"`；仅收紧 MCP 时显式写 `"transports":["cli"]`。
3. **同步台账文档**：
   - 在 `docs/reference/mcp-cli-support.md` 中新增该控制面接口的支持情况说明（记录已接入 `MCP + CLI` / `仅 CLI`，或说明经评审「保留在 Web 控制台」的原因），便于后续全量覆盖率核查。

---

## API 客户端代码生成（TypeScript / Rust）

- 纳入 `tools/codegen/api-clients.json` 的 tag 下所有未被 `excludePaths` 排除的 HTTP 接口，必须在 Handler 补齐唯一 `@ID`（及准确 `@Param` / `@Success 200`）。
- 契约或注解变更后执行 `make swagger`，同步生成 `frontend/lib/services/generated/` 与 `components/shared/control-api/src/generated/`；严禁手改生成文件。
- 配置规则：WebSocket 路由写入 `excludePaths`；需保留 `ETag` / 304 / Gzip / 流式解码控制的 Rust 接口写入 `rawResponsePaths`。
- 扩面新域：在 `tools/codegen/api-clients.json` 追加一条配置并补齐对应 Handler 的 `@ID`；前端已接入域优先委托 `frontend/lib/services/generated/`（复用 `apiClient`），避免重复手写路径与请求封装。
- 漂移门禁：`make code-check` 会执行 `go run ./tools/codegen/generate-api-clients -check`，发现过期文件会直接报错并提示运行 `make swagger`。

---

## 质量验证门禁 (Quality Gates)

每次新增或修改接口后，必须运行并验证以下各项：
1. **自动授权许可**：`make license`（新增 Go 文件时自动添加许可头）
2. **重新生成 Swagger、自动化契约与 API 客户端**：`make swagger`（生成 `api/swagger/*`、`internal/automationcontract/catalog.json`、`frontend/lib/services/generated/` 与 `components/shared/control-api/src/generated/`）
3. **静态代码及风格检查**：`make code-check`（含 golangci-lint、前端 TS 检查与 `generate-api-clients -check`）
4. **自动化单元测试**：运行相关 `go test`（含 `./internal/automationcontract/... ./internal/apps/openflare/automation/... ./cmd/openflare/...`）确保 100% 通过
