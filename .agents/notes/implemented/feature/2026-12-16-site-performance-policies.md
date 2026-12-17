# Agent Note: 站点级性能策略与按参数稀疏继承

Status: implemented

## Problem

节点级 `performance.v1` 策略把工作线程、OFC 存储配额与请求级参数（最大重试次数、回源超时、TLS 校验、上游 ALPN、分布式缓存、缓存锁及单对象上限）绑定在同一张表里。同一节点上的多个站点源站特性不同时，调整单站超时或关闭 `verify_cert` 会连带修改整台节点的基线；同时 `gzip_enabled`、`gzip_level` 与 `gzip_min_length` 最初硬编码在 Edge 快照编译中，无法按节点或站点独立配置。此外，即使按站点拆出基础覆盖，同一站点下仍可能同时存在普通静态/API 路由与 SSE 或大模型流式接口（如 `POST /v1/` 或 `text/event-stream` 响应），需要按请求或响应特征分别调整响应头/响应体超时、下游刷新、Gzip 压缩与缓存策略。

## Decision

### 存储与稀疏覆盖契约

站点策略持久化在 `of_site_performance_policies`（`id`、`name`、`settings_json`），代理规则通过 `of_proxy_routes.performance_policy_id`（默认 `0`）关联策略；`site_id` 即 `of_proxy_routes.id`，`policy_id = 0` 表示逐项继承节点策略。

`performance.Parameters` 补齐 `gzip_enabled`（布尔，默认 `true`）、`gzip_level`（整数，默认 `5`，`1–9`）与 `gzip_min_length`（整数，默认 `1024`，`0–16777216`）。`performance.SiteParameters` 限定以下 16 个请求级字段作为站点基础可覆盖全集，启动期、监听套接字、连接池容量、HTTP/2 帧窗口与 OFC 容量仅允许在节点策略配置：

- `upstream`：`max_retries`（`1–16`）、`connection_timeout`、`total_connection_timeout`、`read_timeout`、`write_timeout`、`idle_timeout`、`verify_cert`、`verify_hostname`、`upstream_alpn`
- `cache`：`cache_distributed_enabled`、`cache_max_object_mib`、`cache_lock_wait_timeout`、`cache_max_lock_retries`
- `compression`：`gzip_enabled`、`gzip_level`、`gzip_min_length`

在站点基础覆盖之外，`settings.rules` 支持按优先级由高到低配置最多 32 条条件规则，每条规则为 `{phase: "request" | "response", match: {...}, settings: {...}}`：

- **匹配条件（AND 组合）**：每条规则至少包含 1 个条件与 1 个参数覆盖；`path` 与 `path_prefix` 须以 `/` 开头、不含查询参数（`?`）与片段（`#`）且二者互斥；`method` 须为全大写请求方法；`header_name` 与 `header_value` 为请求头精确匹配且必须成对出现；`content_type`（支持 `type/*` 通配、匹配时忽略分号参数与大小写）与 `status`（`200–599` 整数）仅允许出现在 `response` 阶段。
- **两阶段参数边界与默认回退**：请求阶段（`performance.RuleParameters`，共 23 项）除可覆盖全部 16 个 `SiteParameters` 外，新增 `response_header_timeout`（`0–86400`，元数据基线 `30`）、`response_body_timeout`（`0–86400`，元数据基线 `30`）、`downstream_write_timeout`（`0–86400`，元数据基线 `60`）、`cache_bypass`（默认 `false`，**完全跳过缓存读写**）、`cache_no_store`（默认 `false`，**仅禁止写入缓存**）、`upstream_identity`（默认 `false`）与 `flush_immediately`（默认 `false`，**拆开批次逐块写出，不保证源站压缩器刷新或每个 Token 独立发包**）。其中 `response_header_timeout` 与 `response_body_timeout` 未显式覆盖时都沿用当前有效的 `read_timeout`，`downstream_write_timeout` 未覆盖时沿用客户端协议默认。响应阶段（`performance.ResponseParameters`，共 7 项）由于上游响应头已返回，仅允许覆盖 `gzip_enabled`、`gzip_level`、`gzip_min_length`、`response_body_timeout`、`downstream_write_timeout`、`cache_no_store` 与 `flush_immediately`。
- **预设即普通规则**：控制台预设按钮**仅在规则列表为空时可用**，控制面校验与 Edge 运行时不设预设类型或代码特判——「通用流式传输」生成 1 条 `response` 规则（`content_type = text/event-stream`，设 `gzip_enabled: false`、`cache_no_store: true`、`flush_immediately: true`、`response_body_timeout: 90`）；「大模型 API 优化」按**先请求后响应**顺序生成 2 条规则（第 1 条 `request` 匹配 `method = POST` 且 `path_prefix = /v1/` 设 `response_header_timeout: 180`、`write_timeout: 60`，第 2 条为上述流式响应规则；`POST /v1/` 前缀内的非流式请求也会命中第 1 条请求超时规则）。

`performance.NormalizeSite` 仅校验并序列化输入 map 中显式出现的键与规则内的 `settings`：缺省键不写入 `settings_json`，从而在运行期单独继承节点策略；显式传入的 `false` 与 `0` 必须保留在 `settings` 中作为有效覆盖，禁止按 Go 零值裁剪。更新接口采用同结构 `{name, settings}` 完整替换，因此取消某个参数的覆盖或移除规则只需在新 `settings` 中省略对应项。

### 控制台接口与批量分配事务

站点策略接口挂载在 `/api/v1/d/site-performance-policies`，仅限管理员 Web 控制台调用，不开放给自动化令牌或 MCP/CLI（参见[自动化契约](2026-11-21-automation-contract.md)）：

- `GET /api/v1/d/site-performance-policies`：在读快照事务中返回 `{policies, sites: [{id, site_name, policy_id}], parameters, rule_parameters, response_parameters}`（包含已禁用站点）。
- `POST /api/v1/d/site-performance-policies` 与 `POST /:id/update`：校验 `name`（1–100 字符）与非空 `settings`（至少传 `{}` 对象），调用 `performance.NormalizeSite` 后创建或完整替换。
- `POST /:id/delete`：单事务删除策略行并将 `of_proxy_routes` 中原绑定该策略的 `performance_policy_id` 全部置 `0`。
- `POST /assign`：接收 `{policy_id, site_ids}`，仅修改所选 `site_ids` 的绑定（`policy_id = 0` 表示解除绑定）。非零 `policy_id` 在事务内对目标策略加行锁（`FOR UPDATE`）以防与并发删除交错，随后按 `WHERE id IN site_ids` 更新并校验 `RowsAffected == len(site_ids)`；若 `policy_id` 不存在、`site_ids` 为空、含重复项或包含不存在的站点 ID，整批事务回滚并由 `abortPolicyError` 映射为 HTTP `400` / `404`。
- **规则详情与前端交互**：代理规则详情的「性能策略」页签独立调用 `GET` / `POST /assign` 读写并保存当前规则绑定，不经由路由全量更新接口；站点策略列表的批量分配弹窗提供「分配站点」与「已分配站点」（`policy_id = 0` 批量解除）双页签。
- **发布唤醒**：所有 `/api/v1/d` 下的写接口均经 `wakeAfterWrite` 中间件在 HTTP 2xx 响应后调用 `publication.RequestRefresh()`；同时 Goose 迁移在 `of_site_performance_policies` 上建立 `dirty_edge_site_performance` 触发器，修改已绑定策略的 `settings_json` 时递增 `of_edge_snapshot_state.source_revision`，确保刷新循环重编并下发最新的 `sites.v1`。

### 下发合并、节点上限与边界约束

节点基线仍由 `performance.v1`（内联 JSON）下发；站点覆盖通过既有 `sites.v1` 快照中的 `routes[].performance` 随路由一起发布与原子切换，不引入独立配置资源键。当启用路由中存在非空 `performance` 字段时，`edgeconfig.Encode` 在 `required_capabilities` 追加 `site-performance-v1`；当任一启用路由的 `performance.rules` 非空时，额外追加 `site-performance-v2`。节点侧（`components/edge/src/config.rs`）维护受支持能力清单，因此启用站点基础覆盖或条件规则前须先升级至支持对应能力标记的 `openflare-edge`。

运行期按参数键合并节点策略、站点基础设置与条件规则结果，并遵守以下刚性约束：

1. **两阶段逐字段优先级**：`request` 阶段与 `response` 阶段各自按 `rules` 数组由高到低顺序匹配，同阶段内最先命中的值逐字段优先（不同字段可由不同命中规则叠加提供）；`response` 阶段命中的字段覆盖 `request` 阶段结果，未命中字段依次回退至站点基础覆盖与节点策略（`response > request > 站点基础 > 节点基线`）。
2. **节点是硬上限**：节点策略中的 `cache_enabled`、`cache_distributed_enabled`（`&=` 与合并）、`cache_max_object_mib`（`min` 上限钳制）、`max_retries`（受节点 `conf.max_retries` 与站点 `attempts` 双重约束）及 OFC 磁盘/内存容量不可被站点策略或条件规则突破；节点总开关关闭时规则无法反向开启缓存，`cache_bypass`（完全跳过缓存读写）与 `cache_no_store`（仅禁止写入）仅作单向收紧。
3. **TLS 联动与独立超时**：`SitePerformance::configure_peer` 基于节点 `upstream_generation` 与有效回源覆写字段计算 `peer.group_key` 并保留最高位（`1 << 63`）给 WebSocket 隔离，确保不同超时或 TLS 校验覆写不会混用连接池；`verify_hostname` 启用时自动确保 `verify_cert = true`（`options.verify_cert = options.verify_hostname || ...`）。`connection_timeout` 与 `total_connection_timeout` 各自独立继承节点策略，建连时任一超时先到达即触发。
4. **作用域隔离**：站点性能策略与条件规则只作用于普通反代（含隧道反代与 Pages API 回源）请求路径；Compute 内部超时/重试与 Pages 块缓存仍保持各自独立策略。
5. **WebSocket 特殊行为保留**：HTTP/1.1 `Upgrade: websocket` 与 `101 Switching Protocols` 处理继续强制使用 `ALPN::H1`、连接池隔离位（`1 << 63`）以及清空回源与下游 `read_timeout`，且跳过 Gzip 压缩与 HTTP 缓存（见 [Edge 运行时、配置同步与性能策略](../architecture/2026-11-20-edge-runtime-and-config-sync.md) 与 [反向代理 HTTP 缓存语义与分布式失效](2026-12-01-http-cache-semantics.md)）。

## Alternatives considered

### 站点策略落盘完整参数副本（与节点策略同构）

优点是 Edge 无需逐键合并，直接按站点策略整包替换上游与缓存参数。缺点是节点策略日后调优时，所有已绑定站点都会把当时未主动调整的参数锁定在创建时刻的旧默认值上，无法实现"每个参数单独继承节点策略"。因此选择仅持久化显式覆盖键的稀疏结构。

### 通过 `config_sync` 新增独立的 `site-performance.v1` 资源

优点是修改站点策略时无需重新编译 `sites.v1`。缺点是站点路由列表与站点策略绑定分属两份独立拉取的资源，新增或编辑路由并同步切换策略时容易产生跨资源修订窗口。`sites.v1` 本身已承载全部启用路由及其缓存/限流策略，将 `routes[].performance` 内联进路由可复用单快照原子切换与发布唤醒链。

### 沿用节点策略 `POST /:id/assign {site_ids}` 全量替换语义

优点是与 `/api/v1/d/performance-policies/:id/assign` 接口形态一致。缺点是站点数远多于节点数，运维常见操作是勾选几条规则切换策略或批量解除绑定，若要求提交全量站点列表不仅载荷大且并发操作互相覆盖，也无法统一表达解绑为继承节点。改为 `POST /assign {policy_id, site_ids}` 只变更所选站点并以 `0` 解绑。

### 为条件规则单独建表 `of_site_performance_rules`

优点是可在数据库层按 `phase` 或匹配字段独立索引和单独增删单条规则。缺点是规则上限仅 32 条，且始终随所属策略整包加载、校验与随 `sites.v1` 原子发布；拆表会增加迁移与多表事务锁范围，还需额外维护规则排序号与 `dirty_edge_site_performance` 触发器联动。将 `rules` 内联于 `settings_json` 可直接复用 `NormalizeSite` 单事务全量校验与既有快照刷新触发器。

### 在控制面和 Edge 硬编码「流式/大模型」专用模式枚举

优点是配置结构更精简，用户只需选一个开关即可启用流式优化。缺点是内置阈值（例如 `180s` 响应头超时、`90s` 响应体超时、`/v1/` 路径前缀）一旦写死在模式里，遇到 `/api/v1/chat` 或自定义流式路径就无法微调，且控制面与 Edge 需长期背负专用分支。让预设只在前端生成标准 `settings.rules` 条目，运行期只执行通用规则引擎，既保留一键配置体验，也避免后端与节点引入特判。

## Consequences

- **收益**：同一节点上的不同代理规则以及同一站点内的不同接口路径/响应类型可分别覆盖超时、流控、缓存绕过/禁止写入、回源 `identity` 与 Gzip 参数，未覆盖项持续跟随节点基线与热更新；通用流式与大模型 API 预设可直接复用标准规则引擎且可编辑；批量分配、批量解除与删除解绑具备事务原子性。
- **代价与限制**：`NormalizeSite` 仅校验传入键与最多 32 条规则，`connection_timeout` 与 `total_connection_timeout` 仍独立继承并以先到者为准；响应阶段仅支持 7 个后置参数，路径与请求头类条件无法读取查询参数；快照按规则存在与否新增 `site-performance-v2` 能力声明，启用条件规则前须先完成对应版本 Edge 节点升级。
- **验证路径**：
  - Go 控制面：由 `internal/openflare/performance/settings_test.go`（校验 23 项 `RuleParameters`、7 项 `ResponseParameters`、32 条上限、条件互斥与阶段限制）、`internal/apps/openflare/performance/routers_test.go`（接口返回 `rule_parameters` / `response_parameters` 与读写校验）、`internal/openflare/edgeconfig/snapshot_test.go`（`site-performance-v1` 与 `site-performance-v2` 能力声明）与 `tests/integration/performance_policy_test.go` 覆盖。
  - Edge 运行时：由 `components/edge/src/runtime/performance/` 与 `components/edge/src/proxy/`（`upstream.rs`、`responses.rs`、`prebuffer.rs`、`request.rs`）及 `components/edge/tests/site_performance_rules.py` 验证双阶段匹配、逐字段最先命中优先、响应覆盖请求、`response_header_timeout`/`response_body_timeout` 回退至 `read_timeout`、`downstream_write_timeout` 回退协议默认、`cache_bypass` 全跳过与 `cache_no_store` 仅禁写、`flush_immediately` 逐块写出、节点硬上限与 WebSocket 行为保留。
  - 前端控制台：由 `frontend/tests/openflare/performance-policy-editor.test.tsx` 与 `frontend/app/(main)/performance/components/conditional-rules.tsx` 验证 `rule_parameters` / `response_parameters` 消费、规则排序、阶段联动表单以及通用流式与大模型预设仅在空规则列表可用并生成普通规则。
