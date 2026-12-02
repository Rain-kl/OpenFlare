# Compute 发布权威收敛到区域目标（2026-12-02）

## 变更概要

1. **发布权威收口**：`of_compute_targets`（`region_id = 0` 为主区域，`> 0` 为区域节点标签）成为唯一持久化发布权威。移除应用级全局发布状态（`pending_deployment_id`、`active_deployment_id`、`release_sequence`、`executor_node_id`、`placement`、`draining_until`、`reserved_until`）、旧 `prepare`/`activate` 接口、全在线入口前置校验，以及固定选机和 placement 分组逻辑。
2. **迁移接管与退役门禁**：
   - `202612020012_adopt_compute_regional_targets.sql`（SQLite/PostgreSQL）：仅接管 `owner_user_id > 0` 且已绑定现役版本的项目，写入 `of_compute_targets (region_id = 0)` 并回填 `of_compute_replicas (region_id = 0, serving = TRUE)` 与 `retire_at` 排空截止时间；在同一事务内确认全部现役应用均可接管后，才清理遗留 `region_id IS NULL` 的副本行。若归属待确认，修正归属后可重新运行迁移。
   - `202612020013_retire_legacy_compute_release_columns.sql`（SQLite/PostgreSQL）与 `verifyComputeTakeover`：校验不存在未接管的 `active_deployment_id IS NOT NULL` 后删除旧发布列与 `idx_of_compute_deployments_executor`，并将 `of_compute_replicas.region_id` 收紧为 `NOT NULL DEFAULT 0`。
3. **单一事实源推导兼容路由**：`repository.ListComputeRouting(ctx, ownerID, now, rolling)` 由同一套 `of_compute_targets + of_compute_replicas` 推导路由视图；`rolling=false` 为未升级到区域滚动协议的 `a515cf63` Edge 仅返回主区域（`region_id = 0`）中已加载目标版本的副本及对应 `target.Revision`。
4. **撤销与实例对账**：
   - `RevokeComputeProject` 显式校验项目归属并清理该项目全部副本与区域目标（支持按 `region_id` 撤销或全项目撤销）。
   - `ReconcileComputeTargets` 同时服务 `edge_node` 与具备 `ComputeExecutorCapability` 的 `compute_node`，并在 `agent.HeartbeatNode` 对账；每条语句使用独立 `conn.Session(&gorm.Session{})` 避免 GORM 条件串表污染。
5. **UI 与契约精简**：去除应用总览、部署表与域名绑定中对 `active_deployment_id`、`executor_node_id`、`region_id == null` 的依赖；应用概览直接复用 `deployments`、`nodes`、`tags` 展示各区域及实例实际运行版本、滚动同步状态与离线待同步提示。

## 关键注意点

- 复用同一 `*gorm.DB` 实例连续执行多条 `Where` 更新时，必须使用 `Session(&gorm.Session{})` 隔离状态，否则前序表别名或条件会泄漏到后续语句。
- 测试并发写入 `:memory:` SQLite 时需限制 `SetMaxOpenConns(1)`，避免多连接各自打开独立的空内存库。
- `ComputeDeploymentView` 已不再包含 `preparation` 与 `reserved_until`，Swagger 文档与 `frontend/messages/fragments/compute.*.json` 同步清理对应字段与文案。
