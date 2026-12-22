# Agent Note: 节点观察延迟指标切换为边缘与回源网络 RTT

Status: implemented

## Problem

在 [节点观察群组健康视图与 SSE 实时推送](../feature/2026-12-22-node-observability-sse.md) 上线后，健康判定与延迟展示均依赖 `of_node_access_logs.request_time_ms` 的算术均值与 P95。`request_time_ms` 记录的是请求头解析完成至响应彻底结束或连接断开的完整墙钟耗时：WebSocket（`101 Switching Protocols` 会清除上下游 `read_timeout`）、SSE、大文件下载以及大模型推理接口（数秒后才返回首包）都会显著拉高均值，甚至导致 `JP-OCI-A1`（均值 `3397.1 ms` / P95 `17 ms`）与 `US-DMIT`（均值 `37193.6 ms` / P95 `2978 ms`）在 `100%` 在线率与成功率下误报 `latency_high` 警告。

## Decision

节点观察视图与健康告警改为关注两段纯传输层网络 RTT，与业务计算时长及长连接生命周期解耦：

- **用户 → 边缘 RTT**：复用既有的 `of_node_access_logs.tcp_rtt_us`（Linux 下游 socket `TCP_INFO` 平滑 RTT），在三库（ClickHouse / PostgreSQL / SQLite）聚合中补齐均值（`avg_tcp_rtt_ms`）与 P95（`p95_tcp_rtt_ms`）。
- **边缘 → 回源 RTT**：在 Edge `connected_to_upstream` 回调中提取上游 socket 的 `TCP_INFO` `tcpi_rtt`（复用/新建 TCP 连接均采集，重试时覆盖为最终建连上游的值，虚拟或非 inet socket 及无回源请求保持为空），新增字段 `origin_tcp_rtt_us` 贯穿协议、三库迁移（ClickHouse `UInt32` / PostgreSQL `BIGINT` / SQLite `INTEGER`，默认 `0`）、`logstore` 双实现与 `FleetObservabilityView`（`avg_origin_tcp_rtt_ms` / `p95_origin_tcp_rtt_ms`）。
- **告警口径**：`classifyFleetNodeHealth` 不再依据 `avg_request_time_ms` 触发 `latency_high`，改为任一段 RTT 均值超过 `thresholds.latency_warning_ms`（`250.0 ms`）且对应段有效样本数达到 `fleetMinRequestsForRate`（`20`）时触发 `warning`；低流量单次抖动不会误报。
- **向后兼容**：`of_node_access_logs.request_time_ms` 继续落库并在 `/access-logs` 展示，便于排查业务慢接口；因 `FleetObservabilityView` 已随 `v4.4.2` 发布，保留响应中的 `avg_request_time_ms` 与 `p95_request_time_ms` 字段。旧版 Edge 尚未上报 `origin_tcp_rtt_us` 时，界面回源 RTT 自然显示 `—`。

## Alternatives considered

**采集回源响应头耗时（`origin_ttfb_ms`）**。能排除下载和 WebSocket 后半段连接时间，但大模型接口推理 2 秒后才返回响应头，TTFB 依然会被业务耗时污染，不符合观测纯网络链路延迟的目标，故放弃。

**仅排除 `status_code = 101` 后继续使用 `request_time_ms`**。可过滤部分 WebSocket 连接，但无法区分 SSE、`text/event-stream`、流式下载与大模型推理等 `200` 响应，因此改为直接采用内核 `TCP_INFO` RTT。

**仅采集新建回源连接的 TCP+TLS 握手耗时（`origin_connect_ms`）**。可以反映建连开销，但在连接池高复用场景下样本稀疏；`TCP_INFO` RTT 对新建和复用连接均有样本，更适合作为持续观测指标。

## Consequences

收益：消除 WebSocket/SSE 与大模型慢接口引发的延迟均值飙升与误报，同时让运维直接定位瓶颈在「用户→边缘」还是「边缘→源站」链路；保留了 `v4.4.2` API 字段兼容性与 `/access-logs` 排障能力。

代价：新增 `of_node_access_logs.origin_tcp_rtt_us` 列与三库迁移；`origin_tcp_rtt_us` 仅在升级 Edge 且为 Linux inet 上游 socket 时有值，Mesh/Tunnel 虚拟 socket 与缓存命中请求不产出回源 RTT 样本；`LatencyQuantiles` 查询由 1 组扩展为 3 组指标（`request_time_ms`、`tcp_rtt_us`、`origin_tcp_rtt_us`）。
