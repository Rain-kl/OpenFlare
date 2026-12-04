# 阶段 0 基线与规则固化记录

- **规划文档**：`docs/design/control-plane-architecture-migration-plan.md`
- **源码基线**：`main`（`096c20bb0cb6a96e992d96351c648613650da862` / `fbceb739d5429065eb3e67539853c6dcea66908c`）
- **组件基线版本**：Server `v4.3.1`、Edge `edge-v1.2.1`、Compute `compute-v0.1.1`、Tunnel `tunnel-v0.2.1`
- **核对日期**：2026-12-04

## 1. `cmd/server` 运行模式与装配矩阵

| 模式 | 注册入口 | 异步任务 | 推送域事件 | 安全/节点域监听 | 任务监听器 | `bootstrap.Init` |
| --- | --- | --- | --- | --- | --- | --- |
| `all` | `bootstrap.RegisterAll` | 是 | 是 | 是 | 是 | `Options{API: true}` |
| `api` | `bootstrap.RegisterAPI` | 是 | 是 | 是 | 否 | `Options{API: true}` |
| `worker` | `bootstrap.RegisterWorker` | 是 | 否 | 否 | 是 | `Options{API: false}` |
| `scheduler` | `bootstrap.RegisterScheduler` | 是 | 否 | 否 | 否 | `Options{API: false}` |

API 模式下 `bootstrap.Init` 启动后台循环：`config_version.StartRefreshLoop`、`node.StartConnectionMonitor`、`logwriter.Init`、`netquality.StartPassiveCollector`（按开关）、`smartdns.StartSnapshotLoop`/`StartEmbeddedRunner`、`ping.StartScheduler` 以及 `websocket` 监听与日志中继。

## 2. 阶段 1 Compute 链路基线

- **写入口与调度入口**：
  - 控制台 `/api/v1/d/compute/*`：项目 CRUD、部署包上传（`upload.Ingest(..., PolicyCreate)`）、区域部署目标 `DeployComputeTarget`、撤销 `RevokeComputeProject`、运行生命周期 `ChangeComputeRuntime`。
  - 心跳调度：Edge 心跳 `agent/logics.go:HeartbeatNode` 与独立 Compute 心跳 `agent/compute.go:computeHeartbeat` 均调用 `ReconcileComputeTargets`。
  - 包生命周期清理：`internal/apps/upload/cleanup.go` 中的 `retireComputePackageBatch` 调用 `ListObsoleteComputePackages` / `DetachObsoleteComputePackageTx` / `HasComputeDeploymentUploadTx` 并联动 `upload.RemoveLockedTx`。
- **SQL 表与锁边界**：
  - 归属表：`of_compute_projects`、`of_compute_deployments`、`of_compute_targets`、`of_compute_target_nodes`、`of_compute_replicas`、`of_compute_edge_attachments`。
  - 观测表：`of_compute_path_observations`（归属 `observability`，由 Edge 心跳与 `nettools` 上报写入、`topology` 查询）、`of_compute_metric_snapshots`（`logstore`）。
  - 跨模块锁序：`proxy_route` 在事务内调 `LockComputeRegionForRouteTx`（`FOR SHARE` `of_compute_projects` → `of_node_tags`）；`DeleteComputeProject` 在项目排他锁内检查 `of_proxy_routes` 引用并联动 `upload.RemoveLockedTx`；SQLite 下通过自更新 dummy 字段升级写锁避免 `SQLITE_BUSY`。
- **协议与能力差异**：
  - `sites.v1`（`ConfigManifest.Resources["sites.v1"]`）携带启用站点及 `compute_project_id` / `compute_region_id` 静态绑定，不内嵌具体副本与调度路径。
  - `compute.v1`（`ConfigManifest.Resources["compute.v1"]` 与 `/api/v1/agent/compute/assignments`）面向具备 `compute_executor_v1` 能力的节点下发期望准备任务；`compute_onboarding.v1` 仅在独立计算节点心跳返回。
  - Edge 计算路由（`compute_releases`、`compute_routes`、`compute_probes`）通过 `HeartbeatResponse` 顶层字段下发；支持 `compute_rolling_supported` 时下发多区域目标及旧/新混合副本版本，否则仅下发主区域（`region_id = 0`）且副本必须匹配目标部署 ID。不管是否已有启用站点绑定或就绪副本，目标指针均作为权威 `ComputeRelease` 输出。

## 3. 阶段 0 护栏与双库基线

- **事务传播**：`internal/infra/persistence/tx.go` 新增 `WithinTx` / `WithoutTx` / `InTx`，`db.DB(ctx)` 自动加入上下文事务，为跨模块原子事务提供不透传 `*gorm.DB` 的统一契约。
- **双库测试基座**：修复 `internal/infra/persistence/migrator/migrator.go` 中 `resyncGooseVersionSequence` 使用 `current_schema()` 以支持隔离 schema 测试；新增 `internal/testhelper/testdb/{postgres.go,dual.go}` 提供 `OpenMigratedPostgres` 与 `ForEachMigratedDB`。
- **架构边界守卫**：
  - `internal/controlplane/architecture_test.go` 强制执行模块 DAG、`internal/store` 持久化隔离、接口不泄露 `gorm.DB` / `gorm/clause` / `db.DB(`，以及 `legacyOpenFlareRepoExceptions` 按阶段收紧清单。
  - `internal/repository/logstore/imports_test.go` 同步覆盖 `./internal/apps/...` 与 `./internal/controlplane/...`。
- **双库验证基线**：`tests/integration/control_plane_baseline_test.go`（`TestControlPlaneDualDBBaseline`）在 SQLite 与 PostgreSQL 完整 Goose 迁移环境下验证站点创建、快照编译、节点心跳、清单拉取与 `apply-logs` 上报状态一致性。
