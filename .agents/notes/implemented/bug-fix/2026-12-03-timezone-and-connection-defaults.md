# Agent Note: 时区与连接池两个默认值缺陷

Status: implemented

## Problem

两个都表现为"偶发数据不对"，根因都在默认值。

**SQLite 时间戳**：GORM 把 `time.Time` 按带时区偏移的文本比较。本地时区（如 `+08:00`）写入或查询的 `last_seen_at`、`lease_expires_at` 与 `+00:00` 的 UTC 字符串在字典序上大小判断错误，导致 `ReconcileEdgeTunnelAttachments` 与 OFC 窗口查询失配——表现为隧道附着被误判为过期、OFC 路径窗口为空。

**PostgreSQL 空闲连接**：仅用环境变量启动时 `database.max_idle_conn` 缺省解析为 `0`，传给 `database/sql` 后关闭空闲连接复用。主控处理 Edge 心跳时频繁访问数据库，于是反复建连并执行 SCRAM 认证；生产采样中建连与认证占主控 CPU 样本的 52.4%。

## Decision

**时间统一为 UTC**。`newGORMConfig().NowFunc` 返回 `time.Now().UTC()`，并在心跳写入、OFC 窗口构造以及 `VerifyEdgeTunnelReport` / `ReconcileEdgeTunnelAttachments` / `ListTunnelIngressEdges` / `SaveRuntime` 等边界显式归一化为 `.UTC()`。

**补齐文档已规定的默认值**。配置加载时把 `database.max_idle_conn` 补为 `16`；YAML 与环境变量仍可覆盖，显式设置 `0` 继续关闭复用。回归测试覆盖无配置文件、YAML 显式值与环境变量覆盖三种来源。

## Alternatives considered

**在查询侧统一转换而不是在写入侧归一化**。能避免改 `NowFunc`，但每个查询都要记得加转换，漏一处就是同一个 bug；写入侧归一化 + 边界显式 `.UTC()` 让存储里的值只有一种形态。

**把 SQLite 时间戳改成 Unix 整数**。彻底消除字典序问题，但会改变列类型并需要数据迁移，且与 PostgreSQL 的 `timestamptz` 语义分叉更大。

**把 `max_idle_conn` 默认设为 `-1`（不限）**。能让连接一直复用，但会掩盖连接泄漏；`16` 与文档一致，且允许运维显式设 `0` 关闭复用。

## Consequences

收益：SQLite 与 PostgreSQL 的时间比较语义一致，隧道附着与 OFC 窗口不再出现时区导致的失配；主控不再为每次心跳建连。线上切换前后各采样两分钟：OpenFlare 库新增连接由 3,992 降到 0，主控 CPU 从整机 3.54% 降到 0.87%，共享 PostgreSQL 容器从 12.70% 降到 0.79%；隔离 PostgreSQL 18 上固定 400 次查询的会话数从 400 降到 1。

代价：`NowFunc` 返回 UTC 后，任何依赖"本地时间"的展示必须在读取侧转换（展示层已统一走 `i18n/format`）；`max_idle_conn = 16` 对极小部署可能偏高，但可通过环境变量下调。

已知边界：验证资源收益时必须**同步采样主控与 PostgreSQL 容器的 cgroup CPU**，并记录 `pg_stat_database.sessions` 与事务计数增量——只抽样 PostgreSQL 进程会漏掉快速退出的连接后端；另外每日 08:00 左右（北京时间）的高峰另有来源（1Panel 进程快照与 Dokploy 备份日志对应 `pg_dump` 与压缩任务），评估业务负载时需从样本中单独识别备份时段。

相关：[调度、访问日志与分区的时区边界](../../implemented/bug-fix/2026-12-11-time-zone-boundaries.md) 覆盖的是展示层与分区边界，本条覆盖存储比较与连接池默认值。
