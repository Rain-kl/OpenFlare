# 平台版本升级框架与弹窗确认机制设计笔记

- **日期**：2026-12-10
- **涉及模块**：
  - `internal/model/app_version.go`
  - `internal/infra/persistence/migrator/{migrator.go,goose/*/202612100001_create_app_versions.sql,goose/*/202612100002_seed_baseline_app_version.sql}`
  - `internal/platform/upgrade/`、`internal/platform/bootstrap/upgrade_steps.go`、`cmd/server/cli/`
  - `internal/apps/user/version_notices.go`、`internal/apps/admin/updater/version_upgrades.go`
  - `frontend/components/layout/version-notice-modal.tsx`、`frontend/app/(main)/admin/settings/components/version-history-card.tsx`

## 核心设计与踩坑防线

1. **DDL 与 DML 严格分离**：
   - `202612100001_create_app_versions.sql` 仅创建 `w_app_versions` 与 `w_app_version_acks` 表与索引。
   - `202612100002_seed_baseline_app_version.sql` 单独播种 `4.3.5` 基准记录（`is_applied = TRUE, is_confirmed = TRUE`）。
2. **全新安装基线识别（避免新部署误执行升级钩子与误弹窗）**：
   - 在 `migrator.runRelationalMigrations` 执行 `goose.Up` 前读取 `previousVersion == 0` 判定是否全新库；若为全新库，迁移结束后在事务内立即将非 `consent` 行标记为 `is_applied = TRUE, is_confirmed = TRUE`，并将 `consent` 行标记为 `is_applied = TRUE`（保留 `is_confirmed = FALSE` 以便新用户仍能签署协议/使用说明）。这样后续多进程同时启动时也不会出现竞态。
3. **执行时机与多进程互斥锁**：
   - Go 版本升级逻辑在 `bootstrap.Init` 之后、`Serve` / `StartWorker` / `StartScheduler` 之前执行（`cmd/server/cli` `runUpgradeReconciliation`），确保配置缓存、Redis、任务客户端等平台能力已就绪。
   - PostgreSQL 使用同一物理 `*sql.Conn` 上的 `pg_advisory_lock(791082341)`，SQLite 使用单连接 + 进程锁，防止 `api`/`worker`/`scheduler` 或多副本并发执行同一版本。
   - 遇到未声明的未来版本且当前二进制为稳定正式版时，受 `withinBuildCeiling` 保护跳过；`dev` 与 `-canary` 构建允许应用包内携带的迁移版本。
4. **单表全局确认与全员协议/使用说明的统一模型**：
   - `w_app_versions` 保留用户期望的 `version`、`is_applied`、`is_confirmed` 核心字段，同时增加 `notice_kind`（`upgrade|consent|silent`）、`notice_scope`（`admin|all_users`）、`require_consent`、`title`、`summary`、`apply_error`。
   - 新增 `w_app_version_acks(version, user_id, accepted, confirmed_at)` 记录用户级确认审计，既支持“管理员点一次确认后全局关闭升级提示”，也原生支持未来“每个用户必须阅读并勾选同意隐私许可/使用说明后才可继续”的需求。
