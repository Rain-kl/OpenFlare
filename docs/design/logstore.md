# 日志存储解耦

OpenFlare 将所有追加写、可按时间保留清理的分析与观测表统一收拢于 `internal/repository/logstore` 抽象层。启用 ClickHouse 时写入高性能列式库，未启用时由业务主库（PostgreSQL 或 SQLite）完整承接读写、实时聚合与清理，并支持在不丢失源数据的前提下在线切换日志主库。

字段语义与完整表结构参见 [OpenFlare Edge 上报协议与观测数据模型](./observability-data-model.md)；本文约定存储边界与切换协议。

---

## 1. 目标与选型边界

* **ClickHouse 可选**：不启用 ClickHouse 时，PostgreSQL（或关闭主库时的 SQLite）完整承接写入、查询、聚合与过期清理。
* **上层不碰底层分析库**：`internal/apps/*` 与 `internal/controlplane/*` 只调用 `internal/repository/logstore`。`db.ChConn`、`db.ChDB` 与原生 ClickHouse 批量读写仅限 `logstore` 内部使用。
* **在线切库**：「数据管理 → 功能区」中的「日志库迁移」（`of_log_db_switch`）支持在主库与 ClickHouse 之间分页搬迁并原子切换 `log_database`。

---

## 2. 日志表准入标准与当前域

同时满足以下四项条件的数据表才进入 `logstore`：

* 以追加写入为主，极少执行单行更新；
* 按时间范围查询或聚合，可按保留天数过期删除；
* 在关闭 ClickHouse 后仍必须可写、可查；
* 不参与站点、节点、证书等核心资源的事务一致性。

Zone、节点、配置版本、任务执行记录与上传元数据必须走各自业务模块的业务主库持久化（各控制面模块私有 `internal/store` 或平台存储），严禁放入日志库。当前已接入的日志域与物理表（`internal/repository/logstore/logstore.go`）：

| 域 | 接口 | 物理表 |
| :--- | :--- | :--- |
| 节点访问日志 | `AccessLogStore` | `of_node_access_logs` |
| 节点可观测、延迟探测、网络质量、DNS 与 Compute 指标 | `ObservabilityStore` | `of_node_metric_snapshots`、`of_node_ping_records`、`of_network_quality_samples`、`of_dns_metric_snapshots`、`of_compute_metric_snapshots` |
| 用户访问审计 | `UserAccessLogStore` | `w_user_access_logs` |

访问小时在三库均持久化，查询合并本地小时与切库保留的外来来源。

### ClickHouse 访问日志和审计迁移

升级时先停止写入该 ClickHouse 库的旧版控制面和后台任务，再启动一个新版实例。首次启动会复制 `of_node_access_logs` 和 `w_user_access_logs` 到同库中带 `__before_202612110100` 后缀的备份表，两份备份的行数均与原表一致后，分别从在线表读取原始记录，转换为 UTC 微秒并写入新结构。每张表写完后原子替换，核对行数后重新连接小时视图，避免重复计数。其余五张原始表和两张小时汇总表保留。后续启动沿用新写入的数据。

替换期间需要容纳新旧两份数据的空间。已运行旧版 `202612110100` 的实例不会重复执行迁移。若旧明细只在备份表中，请先核对在线表、备份和保留策略，避免自动恢复已过期或已删除的记录。

PostgreSQL 原地扩大访问日志请求耗时和 TCP RTT 的列宽，保留原有记录。SQLite 的 `INTEGER` 已能接收这两个字段的完整范围。

### 访问日志和用户审计时间

节点访问日志和用户访问审计在 Go 中统一按 UTC 处理写入、范围查询和清理。审计日报也按 UTC 生成日期标签。仓储按驱动和列精度绑定参数，范围条件直接比较时间列。

SQLite 在首次升级时分批读取旧时间，按原偏移转换成 UTC，再用驱动写回，保留历史小数秒精度。新写入统一到微秒。旧访问或审计记录包含微秒以下的时间信息时，切库预检会拒绝有损复制。

---

## 3. 分层架构

| 层级 | 路径 | 职责 |
| :--- | :--- | :--- |
| 抽象门面 | `internal/repository/logstore` | 接口定义与 `Active` / `BuildForMigration`，按 `log_database` 选择后端 |
| ClickHouse 实现 | `logstore/clickhouse_store.go`、`logstore/ch_*.go` | 原生 `PrepareBatch` / `Append` / `Send` 批量写及聚合 SQL |
| 业务主库实现 | `logstore/postgres_store.go` | PostgreSQL（高频表按月范围分区）与 SQLite（普通表 + 索引）共享 GORM 查询逻辑 |
| 分析实体模型 | `internal/model/analytics` | 结构体映射与批量 SQL 定义，无 IO |
| 异步入队与背压 | `openflare/logwriter`、`risk_control` + `batchwriter` | `FlushFunc` 调用 `logstore.Active`；节点日志与可观测通过 hooks 异步刷新 |
| 依赖守卫 | `logstore/imports_test.go` | 禁止 `apps` 层直接导入 ClickHouse 驱动、`migrator` 或内部连接句柄 |

`log_database` 仅存在两种合法状态：**跟随业务主库**（`postgres` 或 `sqlite`）或 **`clickhouse`**；`log_database` 与 `log_db_migration` 为受保护配置键，不允许通过常规设置接口直接修改。启动阶段若检测到 `log_database=clickhouse` 但未启用 ClickHouse，控制面将拒绝启动。

---

## 4. 在线切库协议 (`of_log_db_switch`)

打开「数据管理 → 功能区 → 日志库迁移」，核对当前日志库、可用的目标库及保留天数，点击「启动迁移」并确认。等待执行和迁移期间，页面会自动刷新状态。最近一次迁移的结果显示在功能区，详细记录位于「任务管理 → 任务日志」。

1. 校验目标库合法且不同于当前 `log_database`。
2. 写入 `log_db_migration=migrating`，等待持有写锁的批次提交。冻结期间拒绝新的写入，未落库的队列不属于本次快照。
3. 检查七张源表的 ID 是否为唯一的正整数且在有符号 64 位范围内，检查访问和审计时间能否无损复制。分别核对两端的访问小时来源、容量样本和计数器边界。互相冲突的历史会中止迁移，保留目标数据。
4. 若目标为 PostgreSQL，先预建对应月份分区。清空目标库的七张明细表，按 ID 升序分页复制。访问明细导入时跳过计数，已有小时历史单独转移并读回核对。
5. 校验通过后才更新 `log_database` 并清除迁移标记。关系库目标的明细、汇总和配置更新处于同一事务。ClickHouse 目标没有跨表回滚，失败时目标可能只写入部分数据，原库继续使用，排除原因后可从原库重试。

---

## 5. 新增日志表接入约定

* **三方言列名一致**：在 `internal/infra/persistence/migrator/goose/{clickhouse,postgres,sqlite}` 以 PostgreSQL 为准对齐业务列、默认值与可空性。Snowflake ID 使用正的有符号 64 位整数范围，各引擎使用自身的索引和排序键。
* **高频表分区规划**：ClickHouse 使用 `MergeTree` 与 `toYYYYMM`，原始日志和容量小时由应用清理，访问小时使用 90 天 TTL；PostgreSQL 使用 `PARTITION BY RANGE(时间列)` 并在主键中包含分区键；SQLite 使用普通表加组合索引。
* **PostgreSQL 历史分区清理**：月份后缀只用于识别托管分区；删除前同时检查目录中的实际范围终点。老版本按会话时区创建的分区可能覆盖下一个 UTC 月初，清理会保留这个区间，空分区也一样。预建分区会识别其他 schema 中仍挂载的月份，但只清理本 schema 同属主、无外部依赖且未启用行级策略的普通叶分区。归档分区和嵌套日分区保留。实际删除前重新锁定并验证分区，保留同期刚提交的写入；若外层事务使用可重复读等固定快照，只保留候选分区，不做整表删除。
* **禁止旁路写入**：异步写入必须通过独立 `batchwriter` 并经 `logstore.Active` 落盘，切换任务 `copy*` 与定期清理（`cleanup.go`）须同步覆盖新表。

运行时配置见 [配置项参考 · 日志存储](../reference/configuration.md#8-日志存储log-database)。

## 访问小时：首次升级和切库

**首次升级须安排维护窗口。** 先暂停接收新日志，等所有控制面 API、后台 worker 的日志队列排空并停止这些旧进程。确定没有待执行或正在执行的日志切库任务，并确认 `log_db_migration` 为空。备份关系主库与 ClickHouse，包括小时表、物化视图定义和目标库保留的数据。仅启动一个新版迁移进程。ClickHouse 升级账号需要能查看授权与行策略（`SHOW ACCESS`），并完整读取相关表。存在影响这些表的行过滤、单独列权限或可能截断结果的查询设置时，迁移会停止。请勿让旧 worker 在此次结构升级过程中执行切库，也不要通过还原单个表来回滚整组变更。

迁移读取关系库当时仍保留的访问明细以建立旧基线，无法恢复升级前已经清理的 SQL 明细。ClickHouse 直接保留已有的小时行。启用服务前，在每个数据库运行 `SELECT slot, origin FROM of_access_hour_store`：每库应仅一行，`slot=1`，库之间的来源标识各不相同。可用 `SELECT node_id, hour_sec, host, request_count FROM of_access_hour_contributions` 核对一个已知小时，再恢复新版进程和上报。旧视图被修改、历史数值超出共同范围或预检不通过时，保留备份及原设置，先查清差异；不要强行修改迁移版本或重建视图。

每个 UTC 小时从桶起点起保留 90 天，清除原始日志不改变有效的小时计数。切库复制明细时不触发新的小时计数；之后合并可验证的来源快照，并核对源、目标两边原有的保留记录。反向切库时，不会把先前导出的本库流量再次累加。若两个库在同一节点、主机、小时都有升级前来源不明的历史，或者使用了同库复制品作为两个独立来源，切库会在清理目标前退出。这时请保留两个库，由管理员核实哪一份是权威数据；不要以请求数相等作为去重依据。


## 节点容量小时与数据核验

三种库都从 `of_node_capacity_hours` 读取 30 天内的容量趋势。SQLite 和 PostgreSQL 在写明细的同一事务中批量写入统计所需的采样字段。ClickHouse 由物化视图提取这些字段。Go 后台任务空闲时每 10 秒检查一次，按节点和 UTC 小时计算 CPU、内存均值以及网络、磁盘计数器的非负增量。延迟采样还会触发后续受影响小时的重算。批量导入后的趋势会随后台处理进度更新。

未携带样本 ID 的旧节点可能在同一秒上报多次。主控按节点、采样时刻和容量指标去重。不同观测分别计入 CPU 和内存均值。对于同一时刻的网络与磁盘累计值，各方向分别取最大值，再计算与相邻时刻的增量。同一秒内的计数器复位顺序无法从旧数据还原。

升级主控后，未发布的小时会自动补算，无需清空明细或修改数据库。若同一节点、同一时刻的相同显式 ID 对应不同数据，主控会保留待处理记录，至少等一分钟再重试该小时，其他节点继续更新。

升级时，ClickHouse 先保存旧容量报表当时的结果，再核实原始样本和已计入的历史，逐列对比新表与快照。验证成功后断开旧容量视图，旧表沿用原有 TTL。已丢失逐条明细的旧小时沿用原来的极值口径。迁移中断时保持停写，排除错误后重新启动同一个版本，等待校验完成。回退旧程序前应恢复同一时点的整套备份。

切库时，控制面临时目录需要容纳两端仍在保留期内的容量样本和报告索引。单次索引约以 4 GiB 为限，空间不足时在清空目标前退出。核验时可选取同一节点、同一完整小时，对照切换前后的请求数、收发字节、CPU 和内存均值，并检查该小时的访问日志和用户审计详情。独立访客数和状态码分布仍依赖保留的原始明细。
