# Agent Note: 控制面模块化单体与私有持久化边界

Status: implemented

## Problem

控制面在 2026-11 是"能跑但分不清谁拥有什么"的结构：`internal/repository` 是一个全局仓储根，任何业务包都能直接拿到 `*gorm.DB` 写任意表；`internal/model` 被当成跨模块共享的 ORM 实体池，表名、列名和 GORM 标签跟着每个调用方漂移；`internal/infra/task/utils.go` 在 `init()` 里无条件创建全局 Redis 客户端，测试一导入就实例化；`internal/apps/admin/task/routers.go` 这类文件把校验、调度重载、仓储读写和 HTTP 绑定混在 464 行里。

后果是可验证的：`postgres_store.go` 长到 1,940 行，一个文件同时管连接状态、节点访问日志、月度分区清理和用户日志映射；同一个业务规则（例如"删除项目前检查站点引用"）在多处各写一遍，锁顺序不一致；跨模块事务只能靠手传 `*gorm.DB`，谁传谁不传全凭记忆。模块边界事实上不存在，任何一次改动都可能击穿任意模块。

## Decision

控制面采用模块化单体：业务模块落在 `internal/controlplane/<module>`，包依赖受 `internal/controlplane/architecture_test.go` 的有向无环图（DAG）约束。

**包根只暴露用例接口与最小读取投影**。公开结构体不带 `gorm` 标签、不带 `TableName()`；`*gorm.DB`、`gorm.DB`、`gorm.io/gorm/clause` 和 ORM 实体禁止出现在跨模块公开接口上。

**模块私有持久化隔离在各自的 `internal/store`**。GORM 表模型（`*Row` + `TableName()`）只存在于该目录，靠 Go 的 `internal` 规则阻断外部直接读写；`internal/controlplane/...` 与 `internal/apps/openflare/...` 在 `internal/store` 之外不得调用 `db.DB(`、不得导入 `gorm.io/gorm/clause`、不得暴露 `gorm.DB`、不得定义 `TableName() string`。

**跨模块共享同一关系型事务时走 `db.WithinTx(ctx, fn)`**，事务在 context 里传播，禁止手传 `*gorm.DB`。`internal/infra/persistence/tx.go` 提供 `WithinTx` / `WithoutTx` / `InTx`，`db.DB(ctx)` 自动加入上下文事务。

**全局仓储根 `internal/repository` 退役**，生产包禁止导入。`internal/model` 只保留平台共享基础设施模型（配置、上传、推送、任务、模板）与 `analytics` / `logstore` 遥测结构体。

**跨模块集成显式装配**。任务 Handler、推送事件、域监听、完成钩子统一在 `internal/platform/bootstrap` 定义 `Register*`，在 `cmd/server/cli/*.go` 显式调用；禁止 `init()` 隐式注册。API/`all` 模式下 `bootstrap.Init` 必须在 `RegisterPushDomainEvents()` 之后调用。

**域事件解耦**。核心业务（`oauth`、`user`、`internal/controlplane/*`）不得直接 `import` `push` / `custom_events` 或传输层（`websocket` / `agent`），必须经 `internal/listener` 发域事件，由 `bootstrap` 订阅。

**Handler 只做绑定**。Handler 做参数绑定 → 调 `logics` 或模块用例 → 返回 `response.OK` / `OKNil` / `Abort*`；`logics` 与控制面用例接收 `context.Context`、返回 `(res, error)`，不依赖 `*gin.Context`、不调用 `Abort*` / `c.JSON`。

**迁移只用 goose SQL**，禁止 GORM `AutoMigrate`；不建物理外键，关系字段建显式索引；列默认值与 Go 零值一致。

### 迁移顺序（已全部完成）

阶段 0 固化基线与守卫（`WithinTx`、`internal/testhelper/testdb` 双库夹具、`architecture_test.go` DAG 与 `legacyOpenFlareRepoExceptions` 收紧清单、`TestControlPlaneDualDBBaseline`）。阶段 1 Compute、阶段 2 Pages、阶段 3 站点发布、阶段 4 身份/节点/隧道/SmartDNS/DNS 账号/心跳观测、阶段 5 持久化模型隔离与守卫收紧。每个阶段的验收方式一致：SQLite 与 PostgreSQL 双库跑通、架构守卫通过、本机真实二进制联调（Edge 应用修订、DNS 快照同步、openflared 挂载、Compute 心跳）。

### 守卫清单的边界

`architecture_test.go` 是唯一权威，AGENTS.md 是它的文字说明。两者不一致时以测试为准。`internal/repository/logstore/imports_test.go` 单独守卫日志存储访问与 `infra/persistence` 子包引用。

## Alternatives considered

**直接拆微服务**。模块化拆分能换来独立部署与故障隔离，但当时只有一名维护者、一套 SQLite/PostgreSQL 双库、一个二进制分发，拆分会把跨模块事务变成分布式事务，把"删除项目"这种一致性敏感操作变成跨服务补偿。收益在可见范围内为负。

**保留全局 `internal/repository`，只加 code review 约束**。改动成本最低，但约束无法机械化——正是因为没有守卫，`objectstore/config.go` 才会绕过 repository 直接写 `model.SystemConfig`，`LoadConfig` 与 `Active` 才会各实现一遍 5 秒缓存。没有脚本兜底的纪律等于没有纪律。

**保留 `internal/model` 作为共享实体池**。共享实体能省掉每个模块的投影类型，但表名与列名会随调用方的 GORM 标签漂移，且无法回答"这张表归谁写"。最终只保留平台级共享模型。

**用 GORM `AutoMigrate` 代替 goose**。省掉手写 SQL，但无法表达数据回填、条件迁移和 Down，也无法在双库上做等价验证；`202612020012_adopt_compute_regional_targets.sql` 这类"先确认全部现役应用可接管、再清理遗留行"的事务性迁移根本写不出来。

## Consequences

收益：模块归属可回答、跨模块事务有统一契约、守卫能在 CI 拦住越界；`postgres_store.go` 拆成按域的 8 个文件后，日志存储的 PG/SQLite 与 ClickHouse 两端共享同一套过滤与批写 helper；`init()` 副作用清除后测试不再依赖导入顺序。

代价：每个模块要维护一套投影类型与 `*Row` 映射，同一份数据在边界上有两次类型转换；新增表要先想清楚归属模块，不能再往 `internal/model` 里塞；`architecture_test.go` 的例外清单需要随迁移阶段手工收紧，忘记收紧就退化成纸面规则。

已知缺口：`internal/model` 里仍留有 `logstore` 遥测结构与平台共享模型；测试夹具曾长期散落在各模块，现已收敛到 `internal/testhelper/testdb/fixtures`；守卫只覆盖导入与类型，覆盖不到"某模块绕过用例直接查别人表"这种语义越界。
