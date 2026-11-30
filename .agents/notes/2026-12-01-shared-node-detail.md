# 边缘节点与计算实例详情

- 两类节点复用详情页框架和 `NodeHostResources`。Agent 已使用同一个 Probe 采集器，主控将快照写入 `of_node_metric_snapshots` 并按 `node_id` 查询。计算执行容量仍来自节点详情，按部署聚合的计算指标使用独立数据。
- Edge 的 `proxy` 页签展示代理状态、请求和健康事件。旧链接的 `tab=manage` 仍可进入代理页，`tab=dashboard` 仍可进入概览。Ping 图使用独立探测记录，保留在 Edge 概览。
- Edge 的 `settings` 页签依次展示证书下发审计、运行消息、边缘节点部署和节点操作。页签底部采用 Pages 设置页的危险区域样式，由单个区块承载强制同步、紧急隔离和删除。编辑、更新、重启和刷新在详情页顶部。
