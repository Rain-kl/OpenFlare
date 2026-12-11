# Agent Note: Valkey 持久化边界与 Cap 状态归属

Status: implemented

## Problem

控制面的队列、OAuth 状态、瞬时缓存与 Cap（反自动化挑战）都放在 Redis/Valkey 上，而"Redis 丢了会怎样"从未被回答。三个具体失效被复现：

**Cap 重放**。旧设计用 Redis `GETDEL` 签发与消费挑战。broker 为空时会拒绝，但**恢复出的陈旧签发标记能让已消费的挑战复活**；`redeem-token` 的消费边界同样会被回滚击穿。

**任务与外部副作用不可重建**。Redis 持有 Asynq 的排队任务，但 SQL 里的任务执行行不构成完整的持久队列重建；重启后排队/在途任务丢失，外部副作用可能已发生却无记录。

**磁盘压力直接杀进程**。健康检查把"磁盘空间低于阈值"当作需要 `SIGTERM` 的信号，而 AOF 在未刷盘时退出可能返回 0——已确认的写入会丢。

## Decision

### Cap 状态归关系库

生产默认 Manager 用**一个 SQL 拥有的带过期时间令牌存储**，不用 Redis，也不退回进程内存。迁移 `202612070001` 加 key / value / 索引化过期时间；**不存明文验证 bearer**。`INSERT` 拒绝键冲突；`DELETE RETURNING` 在主库以独立提交事务执行，提交失败不能授权调用方；**嵌套调用方事务被拒绝**，避免回滚让已消费的凭证复活。

签发时按过期索引删除最多 256 条过期记录；过期记录不可消费。这只约束清理工作量，**不约束存活请求数或数据库磁盘总量**，正常数据库维护仍然必需。

升级后 broker 签发的既有凭证**故意全部失效**，不做导入、不做不安全回退。恢复主库本身是另一个恢复边界，需要使恢复出的 Cap 状态失效。

### Valkey 恢复只服务专用实例

可选 Compose overlay 限定为**专用的、可重建的 standalone broker**（DB 0，一个 fused server）。`all --recover-valkey` 显式启用对账与运行时观测；普通角色不读无前缀标记。缺失执行记录的外部结果是未知的，**不得自动重放**。

任务子系统拥有"缺失执行"的对账职责：专用 broker 恢复标记触发 fused server 协同停机，然后在对账完成、消费者启动之前恢复。`compare-and-delete` 只在数据库更新后确认同一标记。

### 启动就绪与信号

原 PostgreSQL 初始化在第一次 GORM 自动 ping 失败时就退出。改为**构造一次连接池 + 共享的、受 context 约束的就绪门**，PostgreSQL 与 Redis 共用；配置的副本池共享 PostgreSQL 预算，就绪后才传给 dbresolver。迁移、bootstrap 与消费者的顺序不变。

**迁移与 bootstrap 使用阻塞式数据库操作，不响应取消的进程 context**。因此 SIGINT/SIGTERM 取消只在这三步完成之后注册：在此之前，普通 OS `SIGTERM` 会停掉卡在 PostgreSQL DDL 锁上的进程；在此之后，服务取消触发优雅停机。**不要在不可中断的迁移期间屏蔽 SIGTERM**。

Asynq 生命周期：`Start` 不安装原先由 `Run` 提供的信号处理。专用 `SIGTSTP` 处理调用一次 `Stop()` 停止出队、保留 worker 存活，同时仍允许 `SIGINT`/`SIGTERM` 通过共享 service context 走 `Shutdown()`。SIGTSTP 注册与测试只放在显式 Unix-tagged 文件里，其他平台返回 nil channel 并保留 context 驱动的优雅停机。

### 磁盘压力不杀进程

活跃 Valkey **不得仅因空闲磁盘低于阈值就被强制 `SIGTERM`**：AOF 可能以退出码 0 退出而未刷盘已确认写入。冷启动仍等待保留额度，健康检查在恢复前持续报告低空间。只有**明确的校验和/签名/格式错误**才符合自动隔离条件——通用 AOF 短读消息可能是 I/O 错误，不能当损坏。

替换 AOF 前，脚本从该 AOF 启动一个私有实例并检查**精确的恢复标记**存在，否则保持 pending 状态并 fail closed。AOF 记录可能保留合法的 `*` 命令前缀但含非法 `$` bulk-length 前缀（Valkey 8 报 `Expected prefix '$', got: '!'`），这类**有界的 RESP 前缀错误**归类为损坏，而"可能的 I/O 错误之后的通用 `is not valid`"继续拒绝。

ENOSPC 注入回归：Edge 侧快照 fsync 的 ENOSPC 曾让一个有效修订永久阻塞（旧 HTTPS 路由仍活跃），现已把磁盘/配额耗尽（含 `serde_json` 写入错误）归类为可重试，校验和与 JSON 错误保持不可重试。

### 可选无持久化模式

`docker/entrypoints/valkey-storage.sh` 只在上游标准/dev Compose 使用。默认 `AOF` 保持原有 `--appendonly yes` 与 `/data` 卷。可选 `MEMORY` 用 `--appendonly no --save "" --dir /dev/shm --maxmemory 2048mb --maxmemory-policy noeviction`（显式正数上限 64–65536 MiB，显式 `0` 才不限）。每次进程启动创建**唯一的空** `/dev/shm/openflare-valkey.XXXXXX` 运行目录，避免官方 entrypoint 递归改属主时遍历其他共享内存文件，也避免复用 tmpfs 目录时加载陈旧 RDB。

**切回 AOF 不安全**：实测中重启 AOF 会让保留卷里的陈旧排队任务复活。没有新数据集与任务/外部副作用对账，不得把 MEMORY 切回 AOF。volatile 与独立的 valkey-lifecycle 恢复 overlay 不兼容。

## Alternatives considered

**Cap 继续用 Redis 原子操作**。性能最好，但 Redis 恢复出的陈旧标记会让已消费挑战复活——这是安全属性，不能靠运维纪律弥补。SQL 的"独立提交事务 + 拒绝嵌套事务"能给出确定的消费语义。

**用 SQL 任务行重建队列**。能让队列"持久"，但外部副作用已经发生的任务重放等于重复执行；正确做法是标记为"结果未知"并对账，而不是重放。

**磁盘满时主动重启 Valkey**。看似"清理现场"，实际会让已确认写入丢失且退出码可能为 0；保持运行 + 健康检查报告才是安全方向。

**默认就用 MEMORY 模式**。省掉磁盘 I/O，但每个重启都会丢掉排队任务与在途状态；默认 AOF，MEMORY 需要显式选择并理解不可回切。

## Consequences

收益：Cap 的消费语义可证明（提交失败不能授权）；Valkey 恢复只发生在专用实例上，且缺失执行不会被重放；磁盘压力不会导致静默丢写；启动顺序与信号注册时机有明确契约。

代价：Cap 从 Redis 移到主库，反自动化挑战的每次签发/消费都走一次数据库往返；MEMORY 模式与恢复 overlay 互斥，运维需要在两者之间选择；`SIGTSTP` 的行为（停止出队但保留 worker）是一个不常见但刻意选择的信号语义。

验证：Valkey 8.0.11 + PostgreSQL 17.7 + 控制面 + 两台 Rust Edge 的完整原生验收 10/10 通过（含延迟 PostgreSQL/Valkey、数据库在线故障、控制面崩溃、两次离线 Edge 重启后经普通心跳/发布收敛，无强制同步）；Cap 回归在恢复陈旧 Redis 挑战/令牌后验证默认 Manager，全新迁移 SQLite 与 disposable PostgreSQL 15.18 均通过，含 32 个并发消费、重复插入拒绝、过期与清理。

已知边界：物理复制拓扑、真实 Docker 镜像构建与电源级持久性均不在夹具范围内；MEMORY 模式的实测只到"旧卷逐字节不变 + 排队任务不复活"，官方容器行为仍需在具备 Docker 环境的主机验证。
