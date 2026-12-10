# 控制面架构设计

OpenFlare Server 的控制面是一个 Go 模块化单体。它保存业务状态、编译配置快照、发布节点清单、接收心跳与应用回报，并通过异步任务处理外部系统同步。节点运行期不连接控制面数据库，只读本地内存快照。

## 运行形态

Server 的入口在 `cmd/server/`。迁移、注册与初始化按固定顺序执行：

1. 执行数据库迁移。
2. 调用 `bootstrap.Register*`：任务 Handler、推送 / 安全 / 隧道域事件、任务监听器。
3. 调用 `bootstrap.Init`：初始化任务客户端、日志库、配置缓存和共享子系统；API 模式额外启动 WebSocket 与刷新循环。

进程模式分为 API、Worker、Scheduler 与融合模式：

| 模式 | 注册内容 |
| --- | --- |
| API | 任务、推送域事件、安全域事件、隧道域事件 |
| Worker | 任务、任务监听器 |
| Scheduler | 任务 |
| 融合模式 | 任务、推送 / 安全 / 隧道域事件、任务监听器 |

`RegisterPushDomainEvents` 必须在 `Init` 前完成，保证事件订阅先于共享子系统启动。

## 分层与模块边界

控制面按业务能力拆分为 `internal/controlplane/<模块>`。包根暴露用例接口和最小读取投影，私有 GORM 表模型与 SQL 放在模块自己的 `internal/store`。`architecture_test.go` 用允许清单约束跨模块依赖，禁止成环，并禁止在包根暴露 `gorm.DB`、`gorm/clause` 或 `TableName()`。

| 模块 | 权威数据与职责 |
| --- | --- |
| `identity` | 用户、会话与登录身份 |
| `site` | `of_zones`、`of_zone_domains`、`of_proxy_routes`、`of_origins` |
| `security` | WAF 规则组、IP 组、白名单、请求白名单与 PoW 策略 |
| `certificate` | `of_tls_certificates`、`of_acme_accounts` 与证书下发记录 |
| `node` | 节点身份、标签、能力、隔离与新鲜度 |
| `nodeops` | 节点运维动作 |
| `tunnel` | 隧道、连接器、附件、业务服务和接入拓扑 |
| `dns` | DNS 账号、多云指向、SmartDNS 策略与实例 |
| `networkquality` | 链路质量样本、矩阵、拓扑边与预测结果 |
| `pages` | 项目、部署、来源、现役指针与 OFPD 发布描述 |
| `compute` | 部署目标、放置、准备修订、副本与就绪租约 |
| `performance` | 节点性能策略与运行时参数 |
| `publication` | 快照格式、摘要、版本提交、清单提供与应用回报 |
| `observability` | 观测查询与分析入口 |
| `orchestrator` | 跨模块组合用例 |

已有 `internal/apps/openflare/` 包承担接入适配与业务编排：HTTP Handler、节点协议、配置同步资源提供者、外部服务适配和复合用例。它们调用控制面模块用例，不直接读写其他模块的私有存储。

跨模块需要共享关系型事务时，通过 `db.WithinTx(ctx, fn)` 在 `context.Context` 中传播事务。典型组合用例是删除隧道时同时清理 Tunnel、Site 与 Certificate 引用；应用回报时在同一事务写日志并更新节点摘要。

## 一次请求的调用链

```text
HTTP / Agent 请求
  → gin Handler（参数绑定）
  → logics / 用例（context.Context）
  → controlplane 模块用例
  → 模块私有 store
  → response.OK / OKNil / Abort*
```

Handler 不处理持久化细节，用例不依赖 `*gin.Context`。失败只通过统一响应层返回，避免把驱动错误或堆栈暴露给客户端。

## 配置发布链路

配置发布把多个业务模块的状态收敛为一个可校验、可回滚边界的快照。PostgreSQL 触发器为站点、安全、证书、Pages 等表维护 `source_revision`；DNS 快照走独立版本线。

![配置发布与生效时序](../assets/images/design/config-release-sequence.svg)

1. **编译。** `buildCurrentConfigBundle` 读取站点路由、PoW、WAF、边缘设置和证书支持文件。
2. **编码。** `renderSnapshotConfig` 生成 payload 并计算 SHA-256，同时验证证书覆盖的域名。
3. **提交。** 发布模块以 CAS 写入新版本，成功后发出配置变更事件。
4. **唤醒。** `EmitAgentConfigChanged` 经 WebSocket 通知节点；启用 Redis 时事件跨控制面副本广播。
5. **发现。** 节点心跳上报 `latest_config_version` 与 `current_version`，从清单中得知需要拉取的资源键和摘要。
6. **拉取。** 节点调用 `GET /api/v1/agent/config/pull?key=<资源键>&sha256=<摘要>`。摘要无效返回 `409`，触发重新读取清单。
7. **应用。** Edge 校验契约版本、能力和策略注册表后原子切换内存快照；DNS 用 ETag 与 `ArcSwap` 替换解析状态；Compute 在 UDS `prepare` 阶段校验摘要和代次。

WebSocket 只负责唤醒，版本真相在主库和清单中。断线节点靠周期心跳收敛。

## 节点协议

| 前缀 | 调用方 | 鉴权 |
| --- | --- | --- |
| `/api/v1/agent/*` | Edge、Compute | `X-Agent-Token` |
| `/api/v1/dns-agent/*` | DNS | `X-DNS-Discovery-Token` / `X-DNS-Token` |
| `/api/v1/tunnel/*` | `openflared` | `X-Tunnel-Token` |

注册路由与常规路由使用不同鉴权中间件。Edge 鉴权会拒绝非 Pingora 客户端和隔离节点；隧道鉴权会同时检查连接器撤销状态。

## 异步任务与域事件

Asynq 负责可重试、可持久化的后台任务。任务 Handler 与元数据在 `task.RegisterAll` 中统一注册，`DispatchTask` 注入 trace 后入队，`ProcessTask` 分发并落执行记录。

域事件是进程内同步扇出，用于把业务变化通知给 WebSocket 推送、安全策略和隧道配置等订阅方。订阅由 `bootstrap.Register*` 显式装配，不使用 `init()` 隐式注册。任务完成事件由推送模块单独订阅。

## 持久化与观测边界

业务主库使用 PostgreSQL，或在关闭 `database.enabled` 时使用 SQLite。迁移由 Goose SQL 管理，不启用 GORM `AutoMigrate`。表之间不建物理外键，关系字段建显式索引。

Redis / Valkey 承担 Asynq 队列、系统缓存和 WebSocket 跨副本广播。访问日志、指标快照和网络质量样本经 `logstore` 落到 ClickHouse 或关系库，控制面模块不直接连接分析存储。

## 相关设计

- [系统架构](./architecture.md)
- [OpenFlare Edge 架构设计](./pingora-edge-design.md)
- [边缘运行时与资源分发设计](./edge-runtime-design.md)
- [边缘计算调度与接入设计](./edge-compute-placement-design.md)
- [日志存储解耦](./logstore.md)
