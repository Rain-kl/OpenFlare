# Agent Note: 节点探测、指标采集与看板

Status: implemented

## Problem

节点监控需要主机指标、延迟探测、远程执行与首页看板四类数据，它们的采集路径与存储形态完全不同：指标是时序、探测是按任务分组的样本、执行是任务与结果、看板是聚合查询。

早期实现把探测与执行嵌在 Edge 主进程内，一个卡住的 `traceroute` 会占住反向代理线程；指标与探测数据混在业务表里，没有走日志存储的批写与保留链路；首页看板一次性拉全量 JSON，首屏响应体接近 84 KB。

## Decision

### 探测库独立成 crate

`shared/probe`（crate `openflare-probe`）从上游 Komari 监控实现中抽取并现代化为纯 Rust、musl/Alpine 安全的库：零 C 依赖、零全局可变静态（`ProbeCollector` 自持状态）。

修掉上游缺陷：`netlink.rs` 的 off-by-one（`+2` 而非 `+1`，会跳过 `NLMSG_DONE` 头）与未对齐指针转换；增加受限容器的 `/proc/net` 回退与 overlayfs 磁盘回退；ICMP 先用 `SOCK_DGRAM`（Docker/Alpine 下无 root 可用）再回退 `SOCK_RAW`；修裸 IPv6 `host:port` 的 TCP ping；远程执行用 `/bin/bash` 并回退 `/bin/sh`，输出限 256 KiB，`kill_on_drop(true)`。

Edge 以路径依赖使用该库，入站 WebSocket 的 `ping_task` 与 `remote_exec` 分派在有界并发信号量下执行（16 ping / 4 exec）。

### 探测在独立子进程

所有主动探测隔离在 `openflare-edge probe-worker` 子进程内，经有界 NDJSON 管道与 `ProbeSupervisor` 通信。子进程崩溃后重启仍用 `/proc/self/exe` 启动同一二进制的 `probe-worker` 子命令——内核在执行时定位当前运行的文件，因此**自更新后试运行路径消失不会让探测失效**。

### 存储走日志链路

采用 Komari 的扁平时序 `Record` / `PingRecord` 结构放在 `logstore` 内（`of_node_metric_snapshots` 重建、新增 `of_node_ping_records`），覆盖 PostgreSQL、SQLite 与 ClickHouse（`of_node_metric_capacity_hourly` 与 MV 同步重建）。业务表（`of_ping_tasks`、`of_exec_tasks`、`of_exec_task_results`）留在主库，不建物理外键；`of_node_system_profiles` 就地富化。

`ping_records` 经 `logwriter` 批写 + `logstore.CleanupExpired` + `of_log_db_switch`，使数据库切换与保留清理保持无缝。

### 多副本调度

`ping.StartScheduler` 按间隔分组 ticker，**只向本机已连接 WebSocket 的 Agent 下发**（`websocket.IsAgentConnected`），避免多副本 API 实例重复探测；调度重载经 Redis pub/sub（`edge:ping_schedule_reload`）传播。

`exec.RunCommand` 先持久化任务与初始结果行**再**下发 WebSocket 消息，防止快速完成的结果与数据库创建竞争。

### 节点列表

`/nodes` 走 `GET /api/v1/d/nodes/page`，每页 50 条，启用 `include_monitoring`。列表与卡片共用资源条、状态展示、延迟摘要与纵向操作；节点名称下依次独立展示地区与带敏感模糊保护的 IP（列表与卡片不再展示操作系统，见[全站敏感字段声明式模糊与全局显隐控制](./2026-12-14-global-sensitive-visibility.md)），在线节点名称前显示绿点，状态只显示运行健康，离线节点行与卡片置灰。版本列分两行显示 Agent 版本与当前配置版本，字段名仅供辅助技术读取。延迟摘要按同一界限着色（0–120 ms 绿、120–250 ms 橙、> 250 ms 或探测失败红），点击加载节点详情共用的延迟与丢包面板。

分页业务层只对当前页读操作系统名称，并从活动日志库批量读在线节点最近 5 分钟的资源快照；延迟按任务权重选每节点前 3 个已绑定任务，每项按探测间隔读最多 12 条近期样本（ClickHouse 按分组限量，PostgreSQL/SQLite 用窗口排名）。**监控数据读取失败时节点列表与管理操作仍然可用**。搜索沿用服务端字面子串匹配并支持地区与操作系统名称。

### 看板 SSE

控制台首页订阅 `GET /api/v1/d/dashboard/overview/events`，连接沿用管理员会话，分别刷新 `overview` 与 `pressure` 事件；每次刷新并行读两部分，由请求协程写出已完成的事件，单查询失败用 `section-error` 指明部分。连接空闲每 15 秒发心跳，最长保留 5 分钟，浏览器重连时重新鉴权；SSE 写入期限只在写单帧时生效。

看板时间范围（`hours=24`、`72` 或 `168`）统一控制整个总览与请求压力，由「总览」右上角延迟视图切换按钮左侧的范围选择器下发；`hosts` 仅传给请求压力（可重复传 `hosts`），「请求压力」仅保留域名筛选按钮。请求压力按窗口自适应分桶（24 小时 3 分钟、3 天 10 分钟、7 天 15 分钟），每个桶只发 `[请求量, 独立 IP 数]`，桶起始时间由首桶 Unix 秒与步长推导，缺数据的桶仍返回两个零值；排行发 `[名称, 请求量]`。`GET /api/v1/d/dashboard/overview` 与 SSE 总览共用按 `hours` 隔离的短期缓存（24h 30s、72h/168h 60s），`GetAccessLogOverview` 仍继续提供原字段，SSE 总览只发首页使用的分区。

## Alternatives considered

**探测留在 Edge 主进程**。省掉 IPC 与子进程生命周期管理，但一次阻塞的系统调用会直接占住反向代理线程；独立进程让崩溃/超时自动恢复，代价是多一层 NDJSON 协议。

**指标与探测各建一套时序表**。能针对访问模式优化，但会重复实现批写、保留清理与数据库切换；放进 `logstore` 后三者共用一套链路。

**看板继续用 JSON 接口**。实现简单，但 24 小时首屏响应体 83,990 字节，其中绝大部分是页面不用的字段；SSE 只发首页分区后降到 6,233 字节（含帧开销）。

**多副本各自调度探测**。会导致同一任务被 N 个副本各执行一次；只向本机已连接的 Agent 下发，把"谁执行"绑定到"谁持有连接"。

## Consequences

收益：探测崩溃不影响反向代理；自更新后探测子进程仍能启动；指标与探测共用日志批写与保留；首页首屏响应体降到原来的 7.4%。

代价：`probe-worker` 是同一二进制的一个子命令，任何影响 CLI 参数解析的改动都会连带影响探测；NDJSON 管道让探测结果的字段变更需要两端同步。

已知边界：`of_node_metric_snapshots` 是重建而非迁移历史指标，升级会丢历史时序；`fallback_disk_path` 只处理 overlayfs 容器，其他存储形态未覆盖。
