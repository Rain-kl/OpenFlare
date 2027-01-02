# Agent Note: 基于 Swagger 的 TS / Rust API 客户端代码生成工作流

Status: implemented

## Problem

后端新增或修改接口后，需要分别在前端 TypeScript (`frontend/lib/services/`) 与 Rust 数据面组件 (`components/{edge,dns,compute,tunnel}/`) 手写请求路径、请求/响应实体和信封解包逻辑。这不仅重复开发成本高，而且容易出现字段名、可选性、Header 名称或 URL 漂移；`components/dns`、`components/tunnel/common` 与 `components/shared/compute-call` 各自维护了一套 `ApiEnvelope<T>` / `ApiResponse<T>`。

同时，既有 `tools/codegen/generate-automation-catalog` 已经验证了「`api/swagger/swagger.json` 为唯一契约源 + `-check` 门禁防漂移」的模式，但前端与 Rust 控制面尚未接入该流水线。

## Decision

新增零外部重量级依赖的纯 Go 配置驱动生成器 [tools/codegen/generate-api-clients](../../../../tools/codegen/generate-api-clients/main.go)，与清单 [tools/codegen/api-clients.json](../../../../tools/codegen/api-clients.json) 配合，直接从 `api/swagger/swagger.json` 生成可读、确定性、受 Git 追踪的 TypeScript 与 Rust 客户端代码。

### 核心契约与边界

1. **统一入口与漂移门禁**：`make swagger` 串行执行 `swag init` → `generate-automation-catalog` → `generate-api-clients`；`make code-check` 执行 `generate-api-clients -check`，确保修改后端契约后生成物零漂移。
2. **强制稳定 `@ID`**：纳入 `api-clients.json` 的 tag 下所有未被 `excludePaths` 排除的 HTTP 操作必须声明唯一 `@ID`（`operationId`），缺失或重名立即阻断生成。
3. **原生消化项目信封与命名噪声**：生成器自动解包 `swag` 对 `response.Any{data=...}` 的 `allOf` 包装，清洗 `github_com_Rain-kl_OpenFlare_...` 等包路径前缀，并在同目标发生短名冲突时按末级包名确定性消歧。
4. **TypeScript 侧复用既有 HTTP 层**：生成文件落在 `frontend/lib/services/generated/<name>.ts`，直接调用 `frontend/lib/services/core/api-client.ts`，保留请求去重、取消令牌、`Accept-Language`、401/429 拦截与 Gin 数组参数序列化（`indexes: null`），不另起 `fetch` 或第二套 `axios` 实例。
5. **Rust 侧共享按需裁剪的 path crate**：新增 `components/shared/control-api/`（`edition = "2021"`），统一提供 `ApiEnvelope<T>`，按 Cargo feature（如 `dns-agent`）隔离各控制面域的生成模块，避免将管理端 400+ 接口编入边缘二进制。依赖沿用各组件已有的 `anyhow`/`reqwest 0.12`/`serde`/`serde_json` 版本范围，保持 `tools/lint/check_rust_locks.py` 通过。
6. **Rust 安全默认值与原始响应钩子**：由于 `swag` v1 不保留 Go `*T` / `omitempty` 元数据，Rust 生成实体对所有非 `required` 字段统一生成 `Option<T>` 并附带 `#[serde(default, skip_serializing_if = "Option::is_none")]`（结构体派生 `Default`），避免发送 `""` 或 `0` 破坏 `*time.Time` / `*float64` 解析语义；对需要 `ETag`/304/Gzip 或流式读取的端点（通过 `rawResponsePaths` 或 `type: file` 自动识别），只生成返回 `reqwest::RequestBuilder` 的 `<op>_request` 函数，保留调用方对响应头与正文解码的控制权。

### 首批试点

- **TypeScript**：`openflare-proxy-route`（6 个接口）生成 `frontend/lib/services/generated/proxy-route.ts`；`frontend/lib/services/openflare/proxy-route.service.ts` 全部委托给 `ProxyRouteGeneratedApi`，对外保持 `ProxyRouteService` 契约与现有测试 spy 兼容。
- **Rust**：`openflare-dns-agent`（排除 WebSocket `/api/v1/dns-agent/ws`，对 `/api/v1/dns-agent/snapshot` 生成 `RequestBuilder`）生成 `components/shared/control-api/src/generated/dns_agent.rs`；`components/dns` 接入 `openflare-control-api` 并退役 `components/dns/src/protocol.rs` 中重复手写的 `ApiEnvelope` 与注册/心跳/更新命令结构体。

## Alternatives considered

**`orval` + `swagger2openapi` + `progenitor` 拼装**：虽然三者都是成熟工具，但同时引入 Node 与 Cargo 新工具链及 OpenAPI 2→3 转换层，仍需编写前后处理脚本消化 `swag` 的 `allOf` 信封和超长定义名；`progenitor` 基于 proc-macro 编译期生成，代码不落盘，对 AI 检索、代码审阅和自定义 `ETag`/有界读取都不友好。

**Java `openapi-generator` 全语言一把生成**：额外引入 JVM/Docker 依赖，生成的 Rust 客户端代码模板化严重，难以复用 `frontend/lib/services/core/api-client.ts` 与 Rust 侧特殊响应头处理。

**升级 `swag` v2 直接输出 OpenAPI 3.1**：`gin-swagger v1.6.1` 与现有 `generate-automation-catalog` 仍依赖 `swag v1` 产物格式，为当前问题升级整条 Swagger 链的回归范围过大；待未来有明确 OpenAPI 3.1 需求时再单独评估。

## Consequences

收益：新增或调整接口后只需补齐 `@ID` 并运行 `make swagger`，即可同步得到强类型 TS 客户端与 Rust 协议实体/调用辅助；生成代码全部落盘且简洁可读，AI 与开发者可直接检索、`read_file` 和通过 `-check` 门禁防止契约漂移；扩面新域只需在 `tools/codegen/api-clients.json` 追加一条配置。

代价：需要维护 `tools/codegen/generate-api-clients/`（纯 Go 标准库，含单元测试）；由于 `swag` v1 不输出 `uint64` / `omitempty` 等细节，Rust 非 `required` 整数统一映射为 `Option<i64>`，调用方在构建请求时需要显式 `Some(...)` 并配合 `..Default::default()`，后续可在 Go DTO 补齐 `binding:"required"` 逐步收紧必填字段。
