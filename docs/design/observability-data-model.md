# OpenFlare Edge 上报协议与观测数据模型

本文档定义 `openflare-edge` 与控制面之间的 `NodePayload` HTTP 心跳上报契约、归一化入库流水线，以及 ClickHouse 与 PostgreSQL/SQLite（经 `internal/repository/logstore`）的表结构模型。传输分层与采集频次参见 [边缘可观测性与流量统计架构](./observability-design.md)。

---

## 1. 分层写入总览

```text
NodePayload (schema_version=3, engine="pingora")
  ├─ access_log_batches[].logs[]            ─▶ access_deliveries ─▶ of_node_access_logs ─▶ of_access_log_hourly（本库小时）
  │                                        └─▶ TCP_INFO + NetIntel ─▶ netquality.passive ─▶ of_network_quality_samples
  ├─ host_metrics                            ─▶ logstore.Observability ─▶ of_node_metric_snapshots ─▶ of_node_capacity_samples ─▶ of_node_capacity_hours
  ├─ edge_connections + edge_status + edge_message ─▶ 主库 of_nodes 最新态（of_node_edge_health 已移除）
  ├─ profile                                 ─▶ 主库 of_node_system_profiles（硬件清单 upsert）
  └─ health_events[]                         ─▶ 主库健康事件表（不进入分析明细库）
```

独立控制通道同时承载主动探测与 DNS 监控写入：

* 边缘探测任务结果（WebSocket `ping_result` / `POST /api/v1/agent/ping/result`）→ `of_node_ping_records`（任务定义在 `of_ping_tasks`）；
* SmartDNS 心跳与嵌入式 DNS 统计 → `of_dns_metric_snapshots`（via `logstore.Observability.InsertDNSMetricSnapshot`）。

---

## 2. 上报数据结构 (`internal/openflare/protocol/agent.go`)

### 2.1 顶层 `NodePayload`

注册与 HTTP 心跳（`POST /api/v1/agent/nodes/heartbeat`）双向使用 v3。注册返回 `node_id`、`agent_token` 和 `name`，心跳不再回传整条节点记录。旧版和混合格式会被拒绝，升级前请[统一准备各组件](../changelog/upgrade/v4.4.0.md#edge-上报协议-v3)。

| 字段 | 类型 | 语义 |
| :--- | :--- | :--- |
| `schema_version` | `int` | 协议版本号（当前为 `3`） |
| `name` / `ip` | `string` | 节点名称与上报公网 IP，心跳身份取自认证节点 |
| `version` | `string` | `openflare-edge` 版本号 |
| `current_version` / `latest_config_version` | `string` | 当前正在服务的健康配置修订与最新观测修订 |
| `engine` / `contract_version` / `config_sync_version` | `string` / `int` | 运行引擎（`pingora`）、配置契约版本（`4`）与同步版本（`1`） |
| `edge_update_supported` / `edge_update_ready` | `bool` | 是否具备自更新条件及新版本就绪确认 |
| `last_error` | `string` | 最近一次站点配置同步错误，不混入程序升级结果 |
| `edge_status` / `edge_message` | `string` | 保存边缘网关最新健康态（`healthy` / `unhealthy` / `unknown`）及说明，仅写主库 `of_nodes` |
| `profile` | `*NodeSystemProfile` | Komari 对齐主机静态/硬件画像（`of_node_system_profiles`） |
| `host_metrics` | `*NodeMetricSnapshot` | L3 Komari 对齐主机实时读数与累计计数器 |
| `edge_connections` | `*int64` | 从 `/proc/self/fd` 统计的已连接套接字数 |
| `access_log_batches` | `[]AccessLogBatch` | 必填。注册与空闲心跳传 `[]`，其余按批次传递固定的 `batch_id`、`issued_at` 和 `logs` |
| `access_log_details` | 可选数组 | 短期授权的独立附件，不进入冻结批次，注册时不发送 |
| `health_events` | `[]NodeHealthEvent` | 边缘健康状态变更事件 |

配置同步出错时上报 `sync_error`。升级结果独立上报，可与配置错误同时出现。

| 事件类型 | 级别 | 触发条件 |
| :--- | :--- | :--- |
| `update_failed` | warning | 检查、下载、校验或暂存失败，或试运行前中断 |
| `update_rolled_back` | warning | 试运行失败，原版本已重新就绪 |
| `update_recovery_failed` | critical | 恢复中断或未能恢复原版本，待进程可上报后发送 |

这些事件的 `triggered_at_unix` 固定为本次升级的结束时间。`metadata` 包含字符串 `attempt_id`、`from_version`、`target_version` 和 `running_version`，无法确定的版本留空。成功升级和计划取消不产生告警。

主控无法保存健康事件时，在心跳响应中返回 `retry_health_events=true`。节点保留未确认的升级结果，下次心跳使用相同 ID 和时间重报。心跳成功且未要求重报后，节点将确认状态写入本地，下一次正常心跳不再携带该结果。主控按节点、事件类型和升级 ID 合并重复报告，新的升级尝试单独留痕。心跳省略 `health_events` 时保持原状态，空数组表示所有活跃事件均已恢复。节点观察仅统计活跃事件，节点详情保留历史记录。

### 2.2 `profile`（Komari 对齐硬件画像）

写入主库 `of_node_system_profiles`，包含 `hostname`、`os_name`、`os_version`、`kernel_version`、`architecture`、`cpu_model`、`cpu_cores`、`cpu_physical_cores`、`virtualization`、`gpu_name`、`total_memory_bytes`、`swap_total_bytes`、`total_disk_bytes`、`ipv4`、`ipv6`、`probe_version`、`uptime_seconds` 与 `reported_at_unix`。

### 2.3 `host_metrics`（Komari 对齐主机指标）

所有网卡与磁盘字节字段上报 OS **累计计数器原值**，由控制面计算相邻采样的非负差分（节点重启计数器归零时当段记为 `0`），禁止边缘在本地折算为 24 小时增量或混同业务「已提供数据」：

| 协议字段 | 入库列 (`of_node_metric_snapshots`) | 含义 |
| :--- | :--- | :--- |
| `captured_at_unix` | `captured_at` | 采集时间戳（UTC） |
| `cpu_usage_percent` / `gpu_usage_percent` | `cpu` / `gpu` | 瞬时 CPU / GPU 利用率（%） |
| `memory_used_bytes` / `memory_total_bytes` | `ram` / `ram_total` | 内存当前已用量与总量（字节） |
| `swap_used_bytes` / `swap_total_bytes` | `swap` / `swap_total` | Swap 当前已用量与总量（字节） |
| `load1` / `load5` / `load15` / `temp` | `load` / `load5` / `load15` / `temp` | 1/5/15 分钟系统负载与温度 |
| `storage_used_bytes` / `storage_total_bytes` | `disk` / `disk_total` | 磁盘已用量与总量（字节） |
| `disk_read_bytes` / `disk_write_bytes` | `disk_read_bytes` / `disk_write_bytes` | 磁盘累计读/写字节 |
| `net_in` / `net_out` | `net_in` / `net_out` | 瞬时宿主机网卡入/出速率 |
| `net_total_down` / `net_total_up` | `net_total_down` / `net_total_up` | 宿主机网卡累计接收/发送总字节 |
| `process_count` / `tcp_connections` / `udp_connections` / `uptime_seconds` | `process` / `connections` / `connections_udp` / `uptime` | 系统进程数、TCP/UDP 连接数与运行秒数 |

### 2.4 `edge_connections`（L2 瞬时态）

主控将顶层 `edge_status`、`edge_message` 和 `edge_connections` 写入主库 `of_nodes`。未上报连接数时保留原值，零表示当前没有已连接套接字。

### 2.5 `access_log_batches[].logs[]`（L1 业务明细与被动链路观测）

| 字段 | 类型 | 说明 |
| :--- | :--- | :--- |
| `logged_at_unix` | `int64` | 请求完成时间戳（UTC 秒） |
| `remote_addr` | `string` | 下游客户端 IP（用于 UV 与 NetIntel 查询） |
| `host` | `string` | 请求 Host（用于 Zone 归属） |
| `path` | `string` | 只保留路径，不含查询串和片段。普通记录最多 100 字符，WAF 审计最多 2048 字符 |
| `user_agent` | `string` | User-Agent（入库截断至 `512` 字符） |
| `cache_reason` | `string` | 可选。仅在 `cache_status` 为 `-` 或 `BYPASS` 时记录阻止缓存的原因，如 `path_mismatch`、`set_cookie`、`private`、`response_no_store`、`no_freshness`、`too_large`。主控只接收已知原因码，不保存原始请求头或响应头。旧日志留空。 |
| `cache_status` | `string` | 缓存阶段：`HIT`、`HIT_MESH`、`PAGES_HIT`、`PAGES_MESH`、`PAGES_MISS`、`MISS`、`BYPASS`、`EXPIRED`、`STALE`、`UPDATING`、`REVALIDATED`、`-` |
| `status_code` | `int` | 最终 HTTP 响应状态码 |
| `bytes_sent` | `int64` | 响应体交付字节数（业务口径「已提供数据」） |
| `request_length` | `int64` | 请求头与请求体估算接收字节数（业务口径「接收数据」） |
| `request_time_ms` | `int64` | 请求总耗时（毫秒） |
| `tcp_rtt_us` / `tcp_min_rtt_us` / `tcp_rtt_var_us` | `uint32` | 可选，内核 `TCP_INFO` 平滑 RTT、最小 RTT 与抖动（微秒） |
| `tcp_retrans` / `tcp_segs_out` | `uint32` | 可选，`TCP_INFO` 累计重传数与出向段数（用于被动重传率计算） |
| `tls_handshake_ms` | `uint32` | 可选，TLS 握手耗时（毫秒） |
| `waf` | `*WAFAudit` | 拦截或观察命中的动作与规则摘要，不保存请求预览 |

控制面在 `internal/apps/openflare/agent/observability.go` 中自动补全 `id`（Snowflake UInt64）、`region`（GeoIP）与 `client_asn`（NetIntel），并在 `client_asn > 0 && tcp_rtt_us > 0` 时异步投递至 `netquality.RecordPassiveSampleInput`。

---

## 3. 核心表结构（ClickHouse / 业务主库同构）

> 在 ClickHouse 与 PostgreSQL/SQLite 双端均通过 `internal/infra/persistence/migrator/goose/` 维护同名列；PostgreSQL 对高频明细/指标表按月建立 `PARTITION BY RANGE`，ClickHouse 采用 `MergeTree` / `SummingMergeTree` / `AggregatingMergeTree` 与 `toYYYYMM` 分区及原生 TTL。

### 3.1 `of_node_access_logs`（L1 业务明细，默认 90 天保留）

* **ClickHouse 主键排序**：`ORDER BY (node_id, logged_at, remote_addr, host, path, status_code)`，明细由应用定期清理。
* **核心列**：`id`、`node_id`、`logged_at`、`remote_addr`、`region`、`host`、`path`、`user_agent`、`cache_status`、`cache_reason`、`status_code`、`bytes_sent`、`request_length`、`request_time_ms`、`waf_action`、`waf_audit`、`client_asn`、`tcp_rtt_us`、`created_at`。
* **访问小时（三库）**：`of_access_log_hourly` 按 `(node_id, hour, host)` 汇总请求数、服务端错误数与双向字节数，各数据库均保留 90 天。趋势查询合并本库和已转移的小时来源，详见[日志存储解耦](./logstore.md)。

### 3.2 `of_node_metric_snapshots`（L3 主机快照，默认 30 天保留）

* **ClickHouse 主键排序**：`ORDER BY (node_id, captured_at, id)`，明细由应用定期清理。
* **核心列**：`id`、`node_id`、`captured_at`、`cpu`、`gpu`、`ram`、`ram_total`、`swap`、`swap_total`、`load`、`load5`、`load15`、`temp`、`disk`、`disk_total`、`disk_read_bytes`、`disk_write_bytes`、`net_in`、`net_out`、`net_total_up`、`net_total_down`、`process`、`connections`、`connections_udp`、`uptime`、`created_at`。
* 三库均按节点和 UTC 小时保存 30 天容量统计。Go 从 `of_node_capacity_samples` 读取用于统计的样本，按采样时间和来源 ID 排序，处理重复上报、延迟上报和计数器归零，再将结果写入 `of_node_capacity_hours`。CPU 和内存各自保存总和及有效样本数，内存总量未知的采样仍参与 CPU 计算。旧 ClickHouse 极值汇总作为历史基线保留，详见[升级说明](./logstore.md#节点容量小时与数据核验)。

### 3.3 `of_node_ping_records` 与 `of_dns_metric_snapshots`

* **`of_node_ping_records`**：记录 `id`、`node_id`、`task_id`、`recorded_at`、`value`（毫秒，失败通常为 `-1`）、`created_at`；ClickHouse 按 `(node_id, task_id, recorded_at, id)` 排序，TTL `30 DAY`。
* **`of_dns_metric_snapshots`**：记录 `id`、`instance_id`、`captured_at`、`queries_total`、`queries_success`、`queries_nxdomain`、`queries_servfail`、`queries_ratelimited`、`qps`、`latency_p50_ms`、`latency_p95_ms`、`latency_p99_ms`、`cache_hit_ratio`、`snapshot_version`、`cpu`、`ram_percent`、`created_at`；ClickHouse 按 `(instance_id, captured_at, id)` 排序，TTL `30 DAY`。

### 3.4 `of_network_quality_samples`（网络质量分桶样本，默认 30 天保留）

* **ClickHouse 主键排序**：`ORDER BY (node_id, client_asn, captured_at, id)`，TTL `30 DAY`。
* **核心列**：`id`、`node_id`、`node_asn`、`client_asn`、`client_country`、`client_region`、`ip_family`、`source`（`tcp_passive`/`tcp_active`/`icmp_active`/`traceroute`）、`sample_count`、`rtt_min_ms`、`rtt_p50_ms`、`rtt_p95_ms`、`retrans_rate`、`loss_rate`、`hop_count`、`stats_version`、`rtt_hist`（Base64 `LogHistogram64`）、`prefix_sketch`（`PrefixSketch`）、`distinct_prefix_count`、`client_lat`、`client_lon`、`geo_accuracy_km`、`geo_source`、`captured_at`、`created_at`。

### 3.5 连接数与历史表迁移

节点连接数合并至 `of_nodes.edge_connections`，不再单独建表；旧版边缘与 FRP 观测表已由 Goose 迁移删除，历史表清单与迁移记录见 [更新日志](../changelog/index.md)。
