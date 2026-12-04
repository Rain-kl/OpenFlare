# 站点与源站表模型隔离

`Zone`、`ZoneDomain`、`Origin` 与 `ProxyRoute` 的 GORM 表模型和映射已收进 `internal/controlplane/site/internal/store`（`zone_record.go`、`origin_record.go`、`proxy_route_record.go`）。`internal/controlplane/site` 对外仅暴露不含 ORM 标签与 `TableName()` 的读取和写入结构，旧 `internal/model/openflare_{zone,origin,proxy_route}.go` 已移除。

`OriginProxyRoute` 投影同步移除已从 `of_proxy_routes` 退役的 `Domain` 字段，避免查询依赖 `Select("*")` 绕过不存在列。旧建表与跨表迁移测试改用 `internal/testhelper/testdb/fixtures` 夹具包，并保留公开 HTTP 接口的 Swagger 类型定义。
