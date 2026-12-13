# Agent Note: Edge 心跳只接收有数据库回执的批次

Status: implemented

## Problem

旧心跳既能向无回执队列推送日志，又能发送固定批次。前者无法区分重试与两条相同请求，主控还要为它常驻一条容量一万行的队列。即使没有配置变化，心跳响应也会重复序列化 Edge 从未读取的节点数据库记录。

## Decision

注册与心跳双向校验 `schema_version=3`。注册只返回版本、节点标识、名称和 `agent_token`。心跳身份来自认证上下文。状态、说明及[连接数](../feature/2026-11-25-node-live-logs-and-status-events.md)在顶层各传一次。请求 [Compute 路由](../feature/2026-11-29-compute-release-pipeline.md)只返回滚动视图；配置快照版本与上报协议版本分别管理。

每次上报必须有 `access_log_batches`，注册和空闲心跳传空数组。旧的 `access_logs`、`buffered` 在入口只用于拒绝无回执或混合请求。Edge 核实响应版本，再根据本次发送的批次与[数据库回执](../architecture/2026-12-12-log-history.md)的交集清理原盘。原始批次对象参与摘要计算，升级不得改写未确认批次中的字段、顺序或时间精度。

Edge 的 `performance.v1` 只在规范化策略上补入节点的 `ofc_peer_port`。迁移 `202612010005` 已删除 `cache_capacity_mib`，不要再用单对象上限推算缓存总量。资源摘要按实际 JSON 计算，Edge 按解码后的策略判断是否需要重载。

Go 的 JSON 解码器传给 `UnmarshalJSON` 的是已通过语法检查的单个值。`http_method` 和 `detail_state` 共用 `accessMarker`：普通字符串直接去引号，带转义的字符串仍由标准库解码，非字符串记为未知。方法按原始 JSON 限 64 字节，限内非空自定义方法归为 `OTHER`。采集状态只接收四个既定值。两者归一化均不改变原始批次的回执摘要，见 `TestAccessBatchMarkerTokens`。

详情附件单独解码。主控逐条检查大小、批次和请求标识，按白名单生成投影，不保留原始 JSON 副本。每条附件独立取值，缺字段时不能沿用上一条的请求标识。重复标识作废；整组超过 32 条或 256 KiB 时丢弃附件，摘要和回执照常处理。

主控截断日志文本时按 Unicode 码点计数，每个非法 UTF-8 字节仍单独替换。有效前缀也要复制：路径去掉查询串后只是原字符串的切片，直接保存会让异步写入队列连同已丢弃的查询串一起保留。

每条访问日志只解析一次客户端地址。GeoIP 使用解析得到的 IP，网络质量与对端校验使用规范文本。只有对端与客户端上报的原文相同时才复用解析结果；落库的 `RemoteAddr` 仍保留原始地址和端口，仅去首尾空白。

## Alternatives considered

保留两条入库队列允许逐节点慢慢升级，但没有批次 ID 的投递一旦中断就无法可靠补发。给旧日志按内容补 ID 又会把两个相同请求误合并。保留双路径与统一切版的运维要求冲突。

## Consequences

必须提前给所有节点准备同一批次的安装包，先摘流排空无回执旧队列，再同步启用新主控和节点。旧心跳会被拒绝，不能用它下发跨协议升级任务。保留节点身份与两份原始缓冲文件，切换和回滚顺序见[升级与维护](../../../../docs/deployment/upgrade.md#edge-上报协议-v3)。

以 `049c53fb` 的 Go JSON 响应为基线，固定一条配置资源、3 秒心跳与普通在线节点。70 条/次（约 200 万请求/天，1 张回执）时，响应从 1267 降至 310 字节，编码分配从 1408 降至 448 B/op。1024 条/次（4 张回执）时从 1372 降至 415 字节。数字只覆盖这组响应 JSON，不代表整条链路或主控容量。

跨版本回归使用基线 Edge 的 70、700、1024 条冻结记录。新版 Edge 在收到版本不匹配的回执后保留原批次，重启后重传；SQLite 与 PostgreSQL 17 分别只写入原条数。日常回归见 `TestAgentFlaredProtocol`、`TestAccessBatchHeartbeat` 和 Edge 的 `only_explicit_receipts_for_sent_batches_release_logs`。
