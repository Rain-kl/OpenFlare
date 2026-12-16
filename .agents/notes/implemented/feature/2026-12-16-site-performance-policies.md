# Agent Note: 站点级性能策略与按参数稀疏继承

Status: implemented

## Problem

节点级 `performance.v1` 策略把工作线程、OFC 存储配额与请求级参数（最大重试次数、回源超时、TLS 校验、上游 ALPN、分布式缓存、缓存锁及单对象上限）绑定在同一张表里。同一节点上的多个站点源站特性不同时，调整单站超时或关闭 `verify_cert` 会连带修改整台节点的基线；同时 `gzip_enabled`、`gzip_level` 与 `gzip_min_length` 硬编码在 Edge 快照编译中，无法按节点或站点独立配置。

## Decision

### 存储与稀疏覆盖契约

站点策略持久化在 `of_site_performance_policies`（`id`、`name`、`settings_json`），代理规则通过 `of_proxy_routes.performance_policy_id`（默认 `0`）关联策略；`site_id` 即 `of_proxy_routes.id`，`policy_id = 0` 表示逐项继承节点策略。

`performance.Parameters` 补齐 `gzip_enabled`（布尔，默认 `true`）、`gzip_level`（整数，默认 `5`，`1–9`）与 `gzip_min_length`（整数，默认 `1024`，`0–16777216`）。`performance.SiteParameters` 限定以下 16 个请求级字段作为站点可覆盖全集，启动期、监听套接字、连接池容量、HTTP/2 帧窗口与 OFC 容量仅允许在节点策略配置：

- `upstream`：`max_retries`（`1–16`）、`connection_timeout`、`total_connection_timeout`、`read_timeout`、`write_timeout`、`idle_timeout`、`verify_cert`、`verify_hostname`、`upstream_alpn`
- `cache`：`cache_distributed_enabled`、`cache_max_object_mib`、`cache_lock_wait_timeout`、`cache_max_lock_retries`
- `compression`：`gzip_enabled`、`gzip_level`、`gzip_min_length`

`performance.NormalizeSite` 仅校验并序列化输入 map 中显式出现的键：缺省键不写入 `settings_json`，从而在运行期单独继承节点策略；显式传入的 `false` 与 `0` 必须保留在 `settings` 中作为有效覆盖，禁止按 Go 零值裁剪。更新接口采用同结构 `{name, settings}` 完整替换，因此取消某个参数的覆盖只需在新 `settings` 中省略该键。

### 控制台接口与批量分配事务

站点策略接口挂载在 `/api/v1/d/site-performance-policies`，仅限管理员 Web 控制台调用，不开放给自动化令牌或 MCP/CLI（参见[自动化契约](2026-11-21-automation-contract.md)）：

- `GET /api/v1/d/site-performance-policies`：在读快照事务中返回 `{policies, sites: [{id, site_name, policy_id}], parameters}`（包含已禁用站点）。
- `POST /api/v1/d/site-performance-policies` 与 `POST /:id/update`：校验 `name`（1–100 字符）与非空 `settings`（至少传 `{}` 对象），调用 `performance.NormalizeSite` 后创建或完整替换。
- `POST /:id/delete`：单事务删除策略行并将 `of_proxy_routes` 中原绑定该策略的 `performance_policy_id` 全部置 `0`。
- `POST /assign`：接收 `{policy_id, site_ids}`，仅修改所选 `site_ids` 的绑定（`policy_id = 0` 表示解除绑定）。非零 `policy_id` 在事务内对目标策略加行锁（`FOR UPDATE`）以防与并发删除交错，随后按 `WHERE id IN site_ids` 更新并校验 `RowsAffected == len(site_ids)`；若 `policy_id` 不存在、`site_ids` 为空、含重复项或包含不存在的站点 ID，整批事务回滚并由 `abortPolicyError` 映射为 HTTP `400` / `404`。
- **规则详情与前端交互**：代理规则详情的「性能策略」页签独立调用 `GET` / `POST /assign` 读写并保存当前规则绑定，不经由路由全量更新接口；站点策略列表的批量分配弹窗提供「分配站点」与「已分配站点」（`policy_id = 0` 批量解除）双页签。
- **发布唤醒**：所有 `/api/v1/d` 下的写接口均经 `wakeAfterWrite` 中间件在 HTTP 2xx 响应后调用 `publication.RequestRefresh()`；同时 Goose 迁移在 `of_site_performance_policies` 上建立 `dirty_edge_site_performance` 触发器，修改已绑定策略的 `settings_json` 时递增 `of_edge_snapshot_state.source_revision`，确保刷新循环重编并下发最新的 `sites.v1`。

### 下发合并、节点上限与边界约束

节点基线仍由 `performance.v1`（内联 JSON）下发；站点覆盖通过既有 `sites.v1` 快照中的 `routes[].performance` 随路由一起发布与原子切换，不引入独立配置资源键。当且仅当启用路由中存在非空 `performance` 字段时，`edgeconfig.Encode` 在 `required_capabilities` 追加 `site-performance-v1`；节点侧（`components/edge/src/config.rs`）将该能力列入受支持清单，因此启用站点覆盖前须先升级 `openflare-edge`。

运行期按参数键合并节点策略与 `routes[].performance`，并遵守以下刚性约束：

1. **节点是硬上限**：节点策略中的 `cache_enabled`、`cache_distributed_enabled`（`&=` 与合并）、`cache_max_object_mib`（`min` 上限钳制）、`max_retries`（受节点 `conf.max_retries` 与站点 `attempts` 双重约束）及 OFC 磁盘/内存容量不可被站点策略突破；节点总开关关闭时站点无法开启缓存或分布式缓存。
2. **TLS 联动与独立超时**：`SitePerformance::configure_peer` 基于节点 `upstream_generation` 与站点回源覆写字段计算 `peer.group_key` 并保留最高位（`1 << 63`）给 WebSocket 隔离，确保不同站点的超时或 TLS 校验覆写不会混用连接池；`verify_hostname` 启用时自动确保 `verify_cert = true`（`options.verify_cert = options.verify_hostname || ...`）。`connection_timeout` 与 `total_connection_timeout` 各自独立继承节点策略，建连时任一超时先到达即触发。
3. **作用域隔离**：站点性能策略只作用于普通反代（含隧道反代与 Pages API 回源）请求路径；Compute 内部超时/重试与 Pages 块缓存仍保持各自独立策略。
4. **WebSocket 特殊行为保留**：HTTP/1.1 `Upgrade: websocket` 与 `101 Switching Protocols` 处理继续强制使用 `ALPN::H1`、连接池隔离位（`1 << 63`）以及清空回源与下游 `read_timeout`，且跳过 Gzip 压缩与 HTTP 缓存（见 [Edge 运行时、配置同步与性能策略](../architecture/2026-11-20-edge-runtime-and-config-sync.md) 与 [反向代理 HTTP 缓存语义与分布式失效](2026-12-01-http-cache-semantics.md)）。

## Alternatives considered

### 站点策略落盘完整参数副本（与节点策略同构）

优点是 Edge 无需逐键合并，直接按站点策略整包替换上游与缓存参数。缺点是节点策略日后调优时，所有已绑定站点都会把当时未主动调整的参数锁定在创建时刻的旧默认值上，无法实现"每个参数单独继承节点策略"。因此选择仅持久化显式覆盖键的稀疏结构。

### 通过 `config_sync` 新增独立的 `site-performance.v1` 资源

优点是修改站点策略时无需重新编译 `sites.v1`。缺点是站点路由列表与站点策略绑定分属两份独立拉取的资源，新增或编辑路由并同步切换策略时容易产生跨资源修订窗口。`sites.v1` 本身已承载全部启用路由及其缓存/限流策略，将 `routes[].performance` 内联进路由可复用单快照原子切换与发布唤醒链。

### 沿用节点策略 `POST /:id/assign {site_ids}` 全量替换语义

优点是与 `/api/v1/d/performance-policies/:id/assign` 接口形态一致。缺点是站点数远多于节点数，运维常见操作是勾选几条规则切换策略或批量解除绑定，若要求提交全量站点列表不仅载荷大且并发操作互相覆盖，也无法统一表达解绑为继承节点。改为 `POST /assign {policy_id, site_ids}` 只变更所选站点并以 `0` 解绑。

## Consequences

- **收益**：同一节点上的不同代理规则可按需覆盖最大重试次数、超时、TLS 校验、上游 ALPN、分布式缓存、缓存锁、单对象上限与 Gzip 参数，未覆盖参数持续跟随节点基线与热更新；批量分配、批量解除与删除解绑具备事务原子性。
- **代价与限制**：`NormalizeSite` 仅校验传入键，若站点单独覆盖 `connection_timeout` 且大于某节点 `total_connection_timeout`，两项独立继承后以先到达的超时为准；快照新增 `site-performance-v1` 能力声明，启用前须确保节点已完成版本升级。
- **验证覆盖**：Go 侧由 `internal/openflare/performance/settings_test.go`、`internal/apps/openflare/performance/routers_test.go`、`internal/openflare/edgeconfig/snapshot_test.go` 与 `tests/integration/performance_policy_test.go` 验证 16 项稀疏校验、事务回滚与 `sites.v1` 快照下发；Rust 侧由 `components/edge/src/runtime/performance.rs`、`components/edge/src/proxy/upstream.rs` 与 `components/edge/src/proxy/responses.rs` 验证逐项继承、上限钳制、连接池隔离与 WebSocket 保留；前端由 `frontend/tests/openflare/performance-policy-editor.test.tsx` 验证双页签、复制/批量分配/解除与规则详情绑定。
