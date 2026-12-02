# 退役旧节点线路分组与严格落实 Owner 归属边界

本次变更在保留用户级主区域（`owner_user_id`）与子区域（`kind = 'region'`）及普通节点标签（`kind = 'ordinary'`）模型的前提下，彻底移除旧节点线路分组与未归属共享路径：

1. **数据库与配置清理（202612020040–0041）**：迁移 `0040` 删除 `owner_user_id = 0 AND kind = 'ordinary'` 的历史旧标签及其绑定，剔除 `of_dns_policies` 中的 `filters.network_groups` 并保留其余策略字段与增量 `revision`，同时从系统设置 `ofc_policy` 移除 `fill_groups` / `backbone_links` / `http_groups`；迁移 `0041` 移除 `of_nodes.network_group` 列与 `idx_of_nodes_ofc_group` 索引，并重建 `(owner_user_id, node_id)` 部分索引。
2. **Owner 强隔离（禁止 `owner=0` 成为共享组）**：Mesh、OFC 目录/图谱/预热/代填（`OFCScope`、`ObservedOFCGraph`、骨干能力下发退役）、Pages 分发与源站授权（`ListPagesDelivery`、`ListPagesReadWindows`、`PagesProjectOwnedBy`、`pingoraPagesProjectAllowed`）及冷启动延迟推算（`predictFromSimilarNode` 改为同 `owner_user_id` + 50 km/同 ASN）均拒绝 `owner_user_id = 0` 互相可见或共享。节点列表与详情页明示 `owner_user_id = 0` 的未归属状态与补救指引。
3. **跨模块编译边界**：`internal/repository/openflare_compute_placement.go` 及 Compute 既有测试仍由并行任务清理旧 `network_group` 选路，当前仅在 `model.OpenFlareNode.NetworkGroup` 保留非持久/非序列化的临时编译兼容字段 `json:"-" gorm:"-"`，待 Compute 任务合入后一并删除。
