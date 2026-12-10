# 平台版本升级框架与弹窗确认机制设计笔记

- **日期**：2026-12-10
- **涉及模块**：
  - `internal/model/app_version.go`
  - `internal/infra/persistence/migrator/{migrator.go,goose/*/202612100001_create_app_versions.sql,goose/*/202612100002_seed_baseline_app_version.sql}`
  - `internal/platform/upgrade/`、`internal/platform/bootstrap/upgrade_steps.go`、`cmd/server/cli/`
  - `internal/apps/admin/updater/version_upgrades.go`、`internal/router/v1/admin.go`
  - `frontend/components/layout/version-notice-modal.tsx`、`frontend/app/(main)/admin/settings/components/version-history-card.tsx`

## 核心设计与踩坑防线

1. **职责收敛与最小表结构（YAGNI）**：
   - `202612100001_create_app_versions.sql` 仅创建单表 `w_app_versions` 与索引（`version`、`title`、`summary`、`is_applied`、`applied_at`、`apply_error`、`is_confirmed`、`confirmed_by`、`confirmed_at`）。
   - `202612100002_seed_baseline_app_version.sql` 单独播种 `4.3.5` 基准记录（`is_applied = TRUE, is_confirmed = TRUE`），严格保持 DDL 与 DML 分离。
   - 不提前在 `w_app_versions` 混入用户协议或全员同意字段；未来若需支持隐私许可/使用说明同意，再独立建表演进，避免跨层耦合。
2. **全新安装基线识别（避免新部署误执行升级钩子与误弹窗）**：
   - 在 `migrator.runRelationalMigrations` 执行 `goose.Up` 前读取 `previousVersion == 0` 判定是否全新库；若为全新库，迁移结束后在事务内直接将所有版本统一置为 `is_applied = TRUE, is_confirmed = TRUE`，零特判。
3. **执行时机与多进程互斥锁**：
   - Go 版本升级逻辑在 `bootstrap.Init` 之后、`Serve` / `StartWorker` / `StartScheduler` 之前执行（`cmd/server/cli` `runUpgradeReconciliation`），确保配置缓存、Redis、任务客户端等平台能力已就绪。
   - PostgreSQL 使用同一物理 `*sql.Conn` 上的 `pg_advisory_lock(791082341)`，SQLite 使用单连接 + 进程锁，防止并发重复执行同一版本。
   - 遇到未声明的未来版本且当前二进制为稳定正式版时，受 `withinBuildCeiling` 保护跳过；`dev` 与 `-canary` 构建允许应用包内携带的迁移版本。
4. **管理员升级确认收口**：
   - 待确认升级列表（`GET /api/v1/admin/update/pending-notice`）、弹窗确认（`POST /api/v1/admin/update/confirm-notice`）与升级历史（`GET /api/v1/admin/update/history`）统一收口在管理员域 `/api/v1/admin/update`。
