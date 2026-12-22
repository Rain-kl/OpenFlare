# Agent Note: 合并 v3.5.0 及之前的历史数据库迁移脚本

Status: implemented

## Problem

`internal/infra/persistence/migrator/goose/` 在 `v3.5.0` 之前积累了 70 个 PostgreSQL/SQLite 迁移文件（`202606050001`–`202608070002`）和 14 个 ClickHouse 迁移文件（`202606190001`–`202607180005`），其中包含大量早已退役或被后续修改覆盖的建表、改名、删列与数据搬迁历史。全新库初始化需要顺序执行全部历史脚本，维护者检索最终表结构与默认种子也必须跨几十个文件拼接。

## Decision

1. **按 `v3.5.0` 终态合并并复用既有终态版本号**：
   - PostgreSQL 与 SQLite 将 `202606050001`–`202608070002`（70 个文件）合并为两个文件，继续遵守 DDL 与 DML 分离约束：
     - `202608070001_baseline_v3_5_0_schema.sql`：36 张表、29 个 PostgreSQL 序列/标识列及全部索引与约束，不硬编码 `public.` schema 前缀，以便非默认 `search_path` 测试与部署运行。
     - `202608070002_baseline_v3_5_0_seed.sql`：`w_users`、`w_templates`、`w_schedules`、`w_upload_stats`、`w_system_configs` 的 `v3.5.0` 终态初始化数据。
   - ClickHouse 将 `202606190001`–`202607180005`（14 个文件）合并为 `202607180005_baseline_v3_5_0_schema.sql`（8 张基表与 2 个物化视图）。
   - `202608080001` 及之后的 PostgreSQL/SQLite 迁移与 `202611200008` 及之后的 ClickHouse 迁移保持不变。
2. **保留历史序列名、`w_schedules` 既有 ID 与 PostgreSQL 12–18 兼容性**：
   - PostgreSQL 基线保留历史序列名（如 `access_tokens_id_seq`、`schedules_id_seq`、`templates_id_seq`），使 `pg_get_serial_sequence` 与既有行为一致；省略 PostgreSQL 18 专有的 `CONSTRAINT ... NOT NULL` 命名语法，保持低版本 PostgreSQL 兼容。
   - `w_schedules` 基线 seed 显式保留历史 ID `1, 101–105` 并同步序列，因为后续 `202610070002_add_cloudflare_custom_target.sql` 使用 `id = 105` 与 `ON CONFLICT (id) DO NOTHING`，若改用自增从 100 起算会改变既有终态。
3. **显式拒绝低于 `v3.5.0` 的旧库直接启动迁移**：
   - `migrator.runRelationalMigrations` 在 `previousVersion > 0 && previousVersion < 202608070001` 时直接报错并提示先升级至 `v3.5.0`；移除已不可达的 `maybeImportZoneDomains` 启动窗口逻辑（保留 `ImportZoneLegacyTx` 供既有测试与集成测试调用）。
   - `migrator.runClickHouseMigrations` 在 `previousVersion > 0 && previousVersion < 202607180005` 时同理直接报错。

## Alternatives considered

- **使用新的基线版本号（如 `202608070003`）**：新版本号能避免覆盖旧文件名，但既有 `v3.5.0+` 数据库的 `goose_db_version` 不包含该记录，标准 Goose 会因缺口版本或重复执行基线 DDL/DML 而报错或污染线上数据。复用终态版本号 `202608070001`/`202608070002` 与 `202607180005` 后，`v3.5.0+` 数据库升级时会直接跳过基线，只执行后续增量迁移。
- **把基线 seed 中的 `w_schedules` 改为不指定 `id`**：虽然更贴近新增迁移规范，但 `202610070002_add_cloudflare_custom_target.sql` 硬编码了 `id = 105` 且依赖 `of_pages_source_scan` 占位的既有行为，改写 ID 会让合并后的 `HEAD` 数据库多出 `of_cloudflare_failover_check`，破坏前后等价性。
- **在 PostgreSQL 基线中保留 `pg_dump` 18 输出的 `CONSTRAINT ... NOT NULL`**：虽然能让 PG 18 目录名称完全一致，但 PG 17 及更早版本不支持该语法，会破坏兼容性；仅省略该命名约束后，表结构、类型、可空性与全部主/唯一约束完全一致。

## Consequences

- **收益**：PostgreSQL 与 SQLite 各减少 68 个迁移文件（211 → 143），ClickHouse 减少 13 个迁移文件（43 → 30）；新库初始化无需反复创建再删除历史表和列，且 `v3.5.0` 及以上版本升级路径完全无感。
- **代价与约束**：低于 `v3.5.0` 的旧数据库无法直接跨版本升级至当前版本，必须先升级到 `v3.5.0` 后再继续升级；启动守卫会在迁移前显式阻断并给出提示。
- **验证证据**：已通过 SQLite、PostgreSQL 18.6 与 ClickHouse 25.3.14.14 实库对比合并前后在 `v3.5.0` 与 `HEAD` 两个节点的表结构、列定义、默认值、可空性、约束、索引、序列、物化视图与种子数据；合并前 `sqlite_v350` 中 `of_proxy_routes` 空序列条目为历史重建残留（等价于缺失），`HEAD` 中 `of_access_hour_store.origin` 为 `202612120011` 随机生成的 UUID，其余无差异。同时验证了基线 `Up -> Down -> Up`（含 PostgreSQL 非 `public` schema）、从真实 `v3.5.0` git tag 库升级至 `HEAD`，以及 `migrator`（含 PG/CH 集成测试）、`controlplane`、`security`、`tests/integration` 与 `make ai-guidance-check`。
