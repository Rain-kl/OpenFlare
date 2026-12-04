# 阶段 5 持久化模型隔离与架构守卫收紧

`node`、`networkquality`、`nodeops`、`identity` 等控制面领域模型已全部从 `internal/model` 迁出，收归对应 `internal/controlplane/<module>/internal/store`。模块边界仅暴露无 `gorm` 标签与 `TableName()` 的读写结构体或类型别名，数据库查询与写入在私有存储层经 `*Row` 映射往返，避免上层或跨模块依赖触发默认表名/列名漂移；Swagger 文档名称通过 `@name model.<Type>` 与局部别名保持对外契约零差异。

跨模块耦合同步收口：`identity` 接管唯一活跃管理员查询以移除 `node` 对 `w_users` 的跨表访问，`internal/listener` 以轻量 `AdminUserRef` 与 `identity` 解耦，`oauth.CurrentUserID` 使 `compute`/`pages` 路由不再直连 `identity`，`internal/testhelper/testdb/fixtures` 承接迁移与表结构测试夹具。

`internal/controlplane/architecture_test.go` 已同步收紧：禁止 `internal/apps/openflare/...` 在 `internal/store` 之外调用 `db.DB(`、导入 `gorm.io/gorm/clause` 或暴露 `gorm.DB`，并禁止 `internal/controlplane` 与 `internal/apps/openflare` 在 `internal/store` 之外定义 `TableName() string` ORM 方法；`internal/model` 仅保留 `logstore` 遥测结构体与平台共享基础设施表模型。
