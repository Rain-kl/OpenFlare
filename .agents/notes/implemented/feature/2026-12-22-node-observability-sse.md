# Agent Note: 边缘节点「节点观察」群组健康视图与 SSE 实时推送

Status: implemented

## Problem

既有节点监控能力分散在 `/nodes` 列表（单页最新快照）、`/nodes/detail`（单节点详情）与首页看板（全站总览）三处，见[探测与节点可观测性](./2026-11-24-probe-and-node-observability.md)。运维人员无法在一个视图内横向比较全部边缘节点的**在线率、非 5xx 请求成功率、实时 RPS、平均与 P95 响应延迟以及主机资源异常水位**。此外，若新页面采用浏览器定时轮询，会产生重复的鉴权与并发请求开销，也不符合看板既有的 SSE 推送范式。

## Decision

### 服务端 SSE 推送与生命周期

在 `/api/v1/d/nodes` 下新增两个管理员会话鉴权的 SSE 端点，统一复用 `httpx.EventStream(c)` 与 `streamObservabilityUpdates`：

- `GET /api/v1/d/nodes/observability/events`：推送 `observability` 事件（`FleetObservabilityView`），支持 `range`（`1h|6h|24h|7d|30d`，默认 `24h`）与 `geo`（按节点地理位置精确筛选），并按 `range + geo` 维护 5 秒、有界 64 条的短期缓存以防多标签页放大查询。
- `GET /api/v1/d/nodes/:id/observability/events`：供右侧单节点观察抽屉实时订阅，推送 `node-observability` 事件，直接复用既有 `GetObservability`。

两条流均遵循看板 SSE 契约：首帧立即发送 `heartbeat` 与初始快照（初始读取失败在建流前通过 `handleLogicError` 返回 HTTP 4xx/5xx），后续每 10 秒推送一次、每 15 秒心跳、最长存活 5 分钟后结束，由浏览器 `EventSource` 重连复验管理员会话。流中单次查询失败发送 `stream-error` 并保留客户端上一份快照。前端在 `document.hidden` 或关闭「实时推送」开关时主动断开连接；暂停后打开单节点抽屉仍允许一次 `GET /:id/observability` 拉取首帧，不做定时轮询。

### 三库日志聚合与 P95 语义

不新增数据库表或迁移，全部复用 `of_node_access_logs` 与 `of_node_metric_snapshots`：

- `AccessLogStore.NodePerformanceBuckets` 按 `(node_id, bucket_epoch)` 返回请求数、4xx/5xx 计数与延迟/TCP RTT 的 `SUM` 与有效样本计数，保证群组与单节点均值均为加权精确值，避免均值再平均的偏差。
- `AccessLogStore.LatencyQuantiles` 返回整体、分桶与分节点 P95：ClickHouse 用 `quantileTDigest(0.95)`，PostgreSQL 用 `percentile_cont(0.95) WITHIN GROUP`，SQLite 在 `maxSQLiteQuantileRows=20000` 上限内取正样本并在 Go 内做线性插值（与 PostgreSQL `percentile_cont` 同公式）。当 `geo` 筛选激活时，全局 P95 字段置 `nil`（界面显示 `—`），避免误导为全局值。后续节点观察的延迟主展示与告警口径已切换为边缘与回源网络 RTT，见 [节点观察延迟指标切换为边缘与回源网络 RTT](../bug-fix/2026-12-22-node-observability-network-rtt.md)。
- `ObservabilityStore.NodeMetricBuckets` 返回分节点分桶采样存在性与 CPU/内存/磁盘比率累计（仅统计 `ram_total > 0` / `disk_total > 0` 行），同时驱动集群平均水位曲线与单节点 24–30 段在线率条。`untracked`（节点创建前）与 `quarantined`（隔离维护时段）不计入离线率。
- `uptime_traffic` 与 `uptime_segments`、`trends` 按下标对齐。每个节点复用请求聚合结果填入每段的请求数和 5xx 数，空档补零，RPS 迷你图也读取同一序列。在线率仍只看心跳，避免回源失败拉低在线率。在线时按该段的请求成功率阈值着色，悬停显示样本数，低流量也能定位短时故障。整行健康分级保留原有的最小请求量限制。
- 「当前 RPS」独立取近 5 分钟窗口请求量计算，避免在 `24h/7d/30d` 视图下被长周期平均摊平。
- 节点健康状态（`health_state` / `issue_tags` / 顶部异常横幅）中的错误率与网络 RTT 判定独立取最近 1 小时滚动窗口（`fleetHealthLookback = time.Hour`），不跟随展示范围拉长，避免故障修复后在 `24h`/`7d`/`30d` 视图下持续显示严重或警告；在线率时间条、KPI 与表格中的成功率、5xx 计数和 RTT 仍反映所选 `range`。

### 控制台独占边界

`/nodes/observability/events` 与 `/:id/observability/events` 均为面向 Web 界面的长连接聚合流，不开放至 MCP / CLI；自动化侧已由 `openflare_node_list`（`include_health=true`）与 `openflare_node_metrics` 覆盖，并已登记于 [MCP / CLI 支持清单](../../../../docs/reference/mcp-cli-support.md)。

## Alternatives considered

**前端每 10 秒轮询 REST 接口**。实现直观且无长连接代理超时顾虑，但多标签页会产生重复建连与定时请求，且与首页看板 SSE 范式割裂；最终采用复用 `httpx.EventStream` 的 SSE 推送，并通过 5 秒缓存和后台断开降低开销。

**同时保留 `/nodes/observability` 一次性 GET 与 `/events` 流**。多出一套重复入口与维护成本；首帧已由 SSE 立即推送，仅在用户主动暂停实时流后打开单节点抽屉时复用既有的 `GET /nodes/:id/observability`。

**对 SQLite 返回 `MAX` 近似 P95**。会将单次毛刺夸大为 P95，误导运维判断；最终改为有界采样线性插值，兼顾开发态一致性与内存安全。

## Consequences

收益：运维可在单页实时定位掉线、5xx 飙升、延迟劣化与资源异常节点；全站统一走 SSE 推送且切后台零开销；零数据库迁移，复用现有 ClickHouse/PostgreSQL/SQLite 双实现抽象。

代价：增加两条长连接流与 3 个 logstore 聚合方法；在 `geo` 筛选下 `summary.p95_request_time_ms` 暂为 `null`（`model.OpenFlareAccessLogQuery` 尚未引入 `NodeIDs` 切片过滤）。

验证：`logstore` 单测覆盖 SQLite 聚合/P95 插值与 ClickHouse SQL 形状；`openflare/node` 单测覆盖窗口解析、健康分类、SSE 周期推送与参数校验；前端 vitest 覆盖 SSE 首帧渲染、资源快捷筛选、空筛选态、实时抽屉订阅、开关断连与首帧失败重连。
