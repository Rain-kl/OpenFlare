# Agent Note: 平台版本升级框架与管理员确认

Status: implemented

## Problem

升级钩子（改表、迁移配置、修正历史数据）此前散落在启动流程里，没有"这个版本是否已应用"的持久记录，也没有"是否已经告知管理员"的状态。后果是：重启会重复执行钩子；全新部署会误执行全部历史升级并弹出升级弹窗；多副本同时启动会并发执行同一个版本。

## Decision

### 单表 + 两个布尔状态

`w_app_versions` 只存 `version`、`title`、`summary`、`is_applied`、`applied_at`、`apply_error`、`is_confirmed`、`confirmed_by`、`confirmed_at`，索引建在 `version` 上。DDL 与 DML 分离：`202612100001_create_app_versions.sql` 建表，`202612100002_seed_baseline_app_version.sql` 播种 `4.3.5` 基准记录（`is_applied = TRUE, is_confirmed = TRUE`）。

**不提前在表里混入用户协议或全员同意字段**。未来若要支持隐私许可/使用说明同意，独立建表演进，避免跨层耦合。

### 全新安装的基线识别

`migrator.runRelationalMigrations` 执行 `goose.Up` **之前**读取 `previousVersion == 0` 判定是否全新库；若为全新库，迁移结束后在事务内直接把所有版本置为 `is_applied = TRUE, is_confirmed = TRUE`。这样新部署既不执行历史钩子，也不会弹窗——没有特判分支。

### 执行时机与多进程互斥

Go 版本升级逻辑在 `bootstrap.Init` **之后**、`Serve` / `StartWorker` / `StartScheduler` **之前**执行（`cmd/server/cli` 的 `runUpgradeReconciliation`），确保配置缓存、Redis、任务客户端等平台能力已就绪。

PostgreSQL 用同一物理 `*sql.Conn` 上的 `pg_advisory_lock(791082341)`；SQLite 用单连接 + 进程锁。两者都防止并发重复执行同一版本。

遇到**未声明的未来版本**且当前二进制为稳定正式版时，受 `withinBuildCeiling` 保护跳过；`dev` 与 `-canary` 构建允许应用包内携带的迁移版本。

### 管理员确认收口

待确认升级列表 `GET /api/v1/admin/update/pending-notice`、弹窗确认 `POST /api/v1/admin/update/confirm-notice`、升级历史 `GET /api/v1/admin/update/history` 统一收口在管理员域 `/api/v1/admin/update`。

## Alternatives considered

**每次启动都重跑幂等钩子**。不需要状态表，但"幂等"要求每个钩子自己保证可重入，而改配置、修历史数据这类操作很难真正幂等；显式状态表让"是否已应用"可查询。

**用 schema 版本号推断升级状态**。能省掉一张表，但升级钩子不只是 DDL，还包括数据修正与配置变更，schema 版本无法表达。

**全新安装时跳过全部迁移**。更快，但会漏掉建表；正确的做法是照常迁移，然后统一标记为已应用。

**用分布式锁（Redis）做互斥**。能统一两种方言，但启动阶段 Redis 可能尚未就绪（本流程刻意在 `bootstrap.Init` 之后、`Serve` 之前执行，此时 Redis 已可用，但 PostgreSQL 自身就是需要互斥的资源）；数据库自带的行/咨询锁更贴近"谁在操作这个库"。

## Consequences

收益：重启不重复执行钩子；新部署不误弹窗、不误执行历史升级；多副本不会并发执行同一版本；稳定版二进制不会执行比自己更新的迁移。

代价：升级逻辑必须在 `bootstrap.Init` 之后、服务启动之前执行，这个时序是强约束——提前会让平台能力不可用，推后会让已就绪的服务面对未完成的迁移。

已知边界：`withinBuildCeiling` 让稳定版跳过"未来版本"的钩子，意味着**降级后重新升级时必须确认钩子会被补跑**；`pg_advisory_lock` 的键是硬编码常量，多租户共用一个数据库实例时会互相阻塞（当前部署形态是一实例一库）。
