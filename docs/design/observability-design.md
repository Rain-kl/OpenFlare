# 边缘可观测性与流量统计架构

OpenFlare 可观测性体系围绕 **「边缘只采集原始事实，控制面统一入库与聚合解释」** 构建，由 `openflare-edge` 在数据面采集访问明细、宿主机资源计数、网关连接瞬时状态、被动 `TCP_INFO` 与按需实时运行日志，控制面通过 `internal/repository/logstore` 持久化至可切换的日志主库（ClickHouse 或 PostgreSQL/SQLite）并向看板、Zone 与节点页面提供统一口径的查询聚合。

---

## 1. 三层观测口径与互不对账原则

系统严格隔离三层物理意义不同的指标，前端与 API 不混用口径或互相校验相等性：

| 层级 | 核心问题 | 数据源 | 存储表 / 位置 | 典型产品指标 |
| :--- | :--- | :--- | :--- | :--- |
| **L1 业务交付** | 实际交付了多少内容、服务了多少请求 | `openflare-edge` 每请求生成的 `access_log_batches[].logs[]` | `of_node_access_logs`（CH 含小时物化视图 `of_access_log_hourly`） | 已提供数据（`sum(bytes_sent)`）、接收数据（`sum(request_length)`）、请求数、独立访客（`uniqExact(remote_addr)`）、状态码、Top 域名、WAF 审计与来源地区 |
| **L2 边缘健康** | 代理运行时是否存活、当前建立连接数 | 控制面最近状态 + `edge_health` 瞬时连接读数 | 主库 `of_nodes` 最新状态列（`edge_status`、`edge_message`、`edge_connections`） | 节点健康状态、在线/离线阈值判定、当前已建立连接数 |
| **L3 宿主机容量与主动探测** | 节点硬件利用率、宿主网卡与多点延迟 | `openflare-probe` OS 读数（Komari 对齐）与隔离探测子进程 | `of_node_metric_snapshots`、`of_node_system_profiles`、`of_node_ping_records` | CPU/GPU/内存/Swap/负载/磁盘 IO、宿主机网卡 `net_in`/`net_out`/`net_total_*`、Ping 延迟曲线 |

此外，被动采集的 `tcp_rtt_us`、`tcp_retrans` 与主动诊断结果协同汇入 [网络情报与链路质量感知架构](./network-quality-design.md)（`of_network_quality_samples`）；面向管理员的即时排障通过内存广播通道按需流式输出 `runtime_logs`，不进入分析明细库。

> **口径隔离约束**：「已提供数据」是经代理响应体的 `sum(bytes_sent)`；「宿主机网卡出站」来自 OS 网卡计数器 `net_total_up` 的相邻非负差分；「当前连接数」是瞬时读数。三者分属不同层，**永不做相等性校验**。

---

## 2. 数据流、采集频率与缓冲模型

```mermaid
flowchart TB
  subgraph edge [OpenFlare Edge 节点]
    PROXY["Pingora 数据面<br/>请求完成 → AccessLogBuffer"]
    HOST["HostCollector<br/>(openflare-probe + /proc/self/fd)"]
    LOGS["LiveLogWriter<br/>(仅在订阅时激活过滤)"]
    SPOOL["access-logs.jsonl<br/>(2048 条 / 4 MiB 上限)"]
    SUP["控制面监督环路"]
    PROXY -->|有容量时采样 TCP_INFO<br/>256 条 / 100 ms 批量刷盘| SPOOL
    SPOOL -->|每次心跳提取 ≤1024 条| SUP
    HOST -->|Komari 指标 + 连接数| SUP
    LOGS -->|WebSocket runtime_log_*| SUP
  end

  subgraph server [OpenFlare Server 控制面]
    INGEST["/api/v1/agent/* 心跳 / WS 接收"]
    GEO["NetIntel 补全 ASN / GeoIP + 写入被动质量分桶"]
    REL[("关系库<br/>of_nodes / profiles / health_events")]
    LS[("logstore<br/>ClickHouse 或 PG/SQLite")]
    AGG["统一查询聚合<br/>dashboard / zone / observability"]
    SSE["GET /api/v1/d/nodes/:id/runtime-logs (SSE)"]
  end

  SUP -->|HTTP 心跳 / WS status<br/>默认间隔 3000 ms| INGEST
  INGEST --> REL
  INGEST --> GEO --> LS --> AGG
  SUP -->|实时日志帧| SSE
```

### 2.1 采集与发送机制

| 环节 | 机制与默认参数 | 说明 |
| :--- | :--- | :--- |
| **访问明细（L1）** | `AccessLogBuffer`（上限 `2048` 条 / `16 MiB` 内存信号量）按 `256` 条或 `100 ms` 刷写至 `$STATE_DIR/access-logs.jsonl`（带 `flock`，`0600`，上限 `2048` 条 / `4 MiB`） | 心跳每次提取最多 `1024` 条上报，仅凭主控明确返回的数据库回执移除对应批次；队列满时跳过非关键 `TCP_INFO` 采样并按丢弃计数保护转发主链路 |
| **节点连接计数（L2）** | 基于 `/proc/self/fd` 统计当前进程处于 `connected` 状态的套接字数量 | 直接写回主库 `of_nodes` 最新状态；历史 `of_node_edge_health` 时序表已移除 |
| **主机容量（L3）** | 经 `openflare_probe::ProbeCollector` 读取 OS 读数（Komari 模型），按每次心跳节拍上报 | `net_total_up` / `net_total_down` 与 `disk_*_bytes` 上报累计原值；控制面计算相邻非负差分（若差值 `< 0` 视作重启清零，当段记 `0`） |
| **离线补传** | `buffered[]` 按采集时间窗暂存断网期间的 `host_metrics`、`edge_health` 与 `access_logs` 事实批次 | 默认保留窗口约 `60` 分钟（`observability_replay_minutes`），恢复连接后沿同一入库逻辑回放 |
| **心跳与离线判定** | 默认心跳间隔 `3000 ms`（`agent_heartbeat_interval`）；连续 `60000 ms` 未收到有效心跳标记为离线（`node_offline_threshold`） | WebSocket 连接正常时复用同一 `NodePayload` 结构上报 `status` 消息，不重复发起 HTTP 心跳 |

Edge 为进入代理处理的每个外部请求生成独立的 128 位随机标识。磁盘记录的 `log.request_id` 和新版心跳的 `access_log_batches[].logs[].request_id` 使用相同的 32 位小写十六进制字符串。上游重试、未确认日志重传和进程重启后的重读沿用该标识。客户端的 `X-Request-ID` 不参与生成。后台缓存刷新不另记访问日志。

`started_at_unix_us` 是请求进入代理的时间，`logged_at_unix_us` 是结束记录的时间，两者均为 UTC Unix 微秒，重传不会刷新。主控按结束时间写入 `logged_at`。仅上报秒值的旧节点继续按秒记录；若微秒和秒字段冲突，保留秒字段。两者都缺失或超出日志库范围时，用主控接收时间。开始时间未上报时保持未知，耗时仍按单调时钟计算。

`peer_addr` 是与节点建立连接的对端地址。只有对端属于配置的可信代理网段，且 `CF-Connecting-IP` 是有效 IP，节点才把该值记入 `remote_addr` 并设置 `forwarded_client_ip=true`。其余请求按连接对端记录客户端地址。提前重定向和本地响应也采用同一规则。旧记录没有 `peer_addr` 时，来源方式未知。

命中路由的请求会把 `site_match` 随日志一起保存，包含 `route_id`、`release_sequence` 和 `payload_checksum`。这三个字段来自处理请求时的配置快照。即使同一域名随后换了站点，重传也保留原来的记录。未命中路由或旧日志缺少该信息时，站点归属未知。主控只为已认证的正常边缘节点核对站点。每批先从主库读取当前发布版本，检查快照摘要，再按精确域名优先、通配符仅匹配一级的顺序核对路由。请求 ID 缺失、版本已替换、域名归属有歧义或校验失败时，仍收下访问日志，站点留空。三种日志库一起保存核对通过的路由编号、发布序号和摘要。站点记录仅供调查，不授予租户访问权限，也不从节点所有者推断租户。

有 WAF 审计的访问记录还会携带 `detections.events[]`。每条保留的规则命中分配一个 `event_id`，无规则的审计决定单独记一条。事件随所属请求一起重传，不重复携带报文。主审计对应的事件排在前面，顺序不代表时间线。处置结果以 `waf.action` 为准，观察命中不增加拦截请求数。

单次检测最多保留 16 条规则命中，单请求最多汇集 32 条事件。超出上限时设置 `detections.truncated`；流程节点 ID 超过 128 字节时，该项留空并标记截断。旧节点和旧磁盘记录可以省略请求 ID 和检测事件。磁盘外层 `id` 只用于确认和移除记录。主控已将有效请求 ID、开始时间（Unix 微秒）、连接对端与地址来源写入三种日志库。请求 ID 可用于精确查询，原有数值 ID 仍用于切库分页。旧记录缺字段时以空串或零表示未知，不根据耗时推算开始时间。

主控将带有有效请求 ID 且主审计为观察或拦截的检测记录存入独立的 `of_request_security_events` 表。重复、格式错误或超过数量限制的事件会被忽略，主表的 `detections_truncated` 标明证据缺口。`detection_count` 记录实际保留的条数。检测事件不包含请求头、正文或规则消息。旧日志不补造事件。

按事件 ID 定位时，先查事件索引，最多返回两个候选；多个候选视作歧义。取到请求 ID 后仍须按调用者权限查询请求。列表和流量汇总只查请求表，精确查询与切库导出再按父记录 ID 批量读取子项，核对节点、时间、请求 ID、数量与顺序。

SQLite 和 PostgreSQL 在同一事务内写入请求、事件和小时汇总。ClickHouse 先批量写事件，再写请求并触发小时汇总。两次写入不是同一事务；发生中断或结果未知时，须先对账，不可直接重放。切库在清空目标前检查来源的孤立事件、缺失证据和重复标识。事件沿用请求的访问日志保留期。

#### 受控请求详情（Edge 采集协议）

新写入的摘要只含路径，不带查询参数和旧版 WAF 请求预览。已冻结的历史批次仍按原字节重传。可选详情使用独立的 `access_log_details`，按本次心跳的批次 ID 和请求 ID 关联。摘要只记录采集状态 `detail_state`：旧版缺失，`disabled` 未开启，`not_observed` 未观察，`over_limit` 超出预算，`collected` 已生成投影。最后一种状态不代表附件已经写入；缺少相应附件时应显示详情不可用，不能伪装成关闭或请求无正文。

默认关闭。仅在节点收到主控心跳的 `access_detail_scope=security_v1` 短期授权时，才对拦截或观察命中的请求生成投影。管理员先在系统参数中设置 `request_detail_retention_days`（1 至 30 天，默认 3 天），再将 `request_detail_capture_enabled` 设为 `true`。仅管理员会话可修改；演示模式不会授权。只有声明固定批次协议的已认证 Pingora Edge 才能收到许可（空数组也可续期）。主控每次心跳在已有 200 毫秒预算内最多分配 40 毫秒，从主库一次读取开关和期限；失败就不授权，仍可处理摘要。缺少或无法识别的授权、凭据撤销及授权到期均会停采。最长授权 30 秒，附件在内存中最多保留 30 秒供选取，过期不发送，随既有周期清扫。最多 8 个并发投影、128 份待发附件，每次心跳最多选取 32 份，附件数组编码后不超过 256 KiB。只尝试随原批次发送一次；超限、断连或节点重启可能丢失详情，不改变固定批次的摘要、哈希或回执条件。

- 请求头按代理观察到的迭代顺序保留重复项，不保证还原网络字节顺序。最多 128 项、原始名和值加每项 4 字节合计 16 KiB，超过标记 `headers_truncated`。凭据、Cookie 和自定义字段仅保留名称，值为 `null`。仅保留规范化长度、已知媒体类型、受限编码及 DNT 值，单值超过 1 KiB 隐去。
- 正文只复用已观察的完整数据，不额外读取。超过 8 KiB 或截断时标记 `over_limit`。无正文为 `absent`，有正文但未观察为 `not_observed`。只接受未压缩、可解析的 JSON 对象和表单中受限的分页、排序和格式字段；隐去未知内容，无法安全投影时标记 `withheld`，有投影为 `projected`。这些限制是采集预算，不决定数据库的保留期。

日志库迁移 `202612120034` 为三种数据库的访问日志表添加 `detail_state`。旧行默认空字符串，不推断历史请求的采集情况。主控仅对带有效请求 ID 的新版固定批次接收已知状态；`collected` 还要求对应请求有拦截或观察记录。无法识别的状态按未知处理，照常保存摘要。迁移和对账均保留状态，不将附件内容加入回执或提交指纹。

主控只接受与同一次心跳中唯一的安全命中、请求 ID 和固定批次 ID 对应的附件。主控独立校验头名、可见值和正文，重新编码允许的字段，忽略额外属性；同一请求有多份附件则丢弃。整体超过 32 份或 256 KiB 时跳过所有附件。单份投影的 JSON 上限为 24 KiB，未通过校验的附件不影响同批摘要。此处是协议校验，站点授权、落库和查看权限分别判断。

主控仅接受当前策略开启、且按发布清单确认了站点身份的安全命中附件。起点取请求记录时间、批次签发秒、主控接收时间中最早的时刻，期限按每一天 24 小时计算。入队时固定截止时刻，写入时再检查。关闭开关后不再接收新附件，在途的已接受批次仍按原期限处理。调长或调短只影响新接受的附件。

附件只占用主控原有内存预算。剩余空间仅够摘要时，丢弃附件，照常处理摘要。只有首次成功写入摘要的工作协程会在提交后、同一活动库的独立写屏障内尝试批量写一次附件（最多再用一秒），从已写入的请求复制主键及站点身份。附件错配、超期、超时、写入失败或重启均不撤回已提交的摘要。未知结果核对、回执重试和迁移均不补写附件。采集状态为 `collected` 只表示节点曾采集，最终可用性须经授权读取确认。

#### 统一请求检索

管理会话访问 `GET /api/v1/d/access-logs/requests`。列表按请求计数，默认最近一小时，窗口为左闭右开、最多 31 天。支持节点、来源 IP 精确匹配、主机与路径前缀、状态码、方法、WAF 结果、规则及采集状态。`detail_state=available` 仅筛选存在匹配未到期附件行的请求，不能代替内容校验和查看审计。`waf_action=none` 表示没有命中记录，不据此推断已经执行放行。

按 `request_id` 或 `event_id` 查到唯一请求后，服务端核对完整事件序列，按原顺序返回每次命中的 ID、规则和流程信息。先按事件定位时仍会复核全部请求条件；两种 ID 同时给出必须与同一请求相符。未指定时间的纯 ID 查询不受一小时默认窗口影响。只返回请求自身 WAF 决策的有限字段，绝不将它解释为 IP 行为分。旧记录没有 ID 时仍可查看摘要，不生成虚拟身份。

#### 请求方法

Edge 在外部请求入口记录原始方法，不使用回源重写后的值。摘要中的 `http_method` 只允许 `GET`、`HEAD`、`POST`、`PUT`、`PATCH`、`DELETE`、`OPTIONS`、`CONNECT`、`TRACE` 和 `OTHER`。扩展方法归入 `OTHER`，旧记录为空，不能从 URL 或审计预览猜测。三库迁移 037 使用相同约束，新代码上线前先完成三库结构更新，未带方法的旧批次保持其校验摘要。

#### 独立详情表与切库边界

三种日志库的 `of_request_details` 均单独保存经过筛选的投影、请求与站点身份、UTC 记录时间和固定到期微秒。普通日志页和迁移摘要不会加载正文。读取方先授权唯一请求，存储层再核对访问日志主键、请求 ID、节点、原站点、发布序号、校验和与记录时间。未知站点、重复行或内容不合规范一律不返回。到期时即使物理行尚未清理，查询也不会取回投影；实际删除不改请求数和检测事件。此表只保存白名单内的数据，数据库静态加密由部署方选择。

切库预检在修改目标前检查两侧。源库或目标库仍有任意详情行（含等待清扫的过期行）时暂停切换。提示分别标明来源、目标以及是否有有效行或过期行。若来源仍有详情，先关闭采集，等待保留期结束并确认系统清理成功。若目标是停用库或恢复库，例行任务不会清理它；即便全部过期也请另选已完成迁移且无遗留数据的干净目标。不要手工清空详情表。此阶段不提供携带详情的在线切换。校验时应确认切换失败后原活动库、目标内容、请求摘要、事件和小时汇总均保持原状。

系统清理默认每日 03:00 执行（以实际计划和服务时区为准）。任务只清理当前激活日志库；即使后来关闭采集，仍按每条详情原定的到期时间处理。操作时间等于到期微秒时视为到期。若计划停用或任务失败，过期内容仍不可读，但会占用存储，需先恢复例行清理并检查成功记录。

#### 详情访问和审计

`GET /api/v1/d/access-logs/{request_id}/detail` 仅供控制台管理员会话使用。拒绝 API 令牌和演示模式；按当前主库重新核对账号是否活跃及其管理员身份。输入仅为 32 位小写十六进制且非零的请求 ID。控制台不通过自动化 API、CLI、MCP 或旧 WAF 预览接口返回新详情。

同一请求 ID 只允许命中一个父请求；没有详情或归属含糊返回 404，已到期且尚未清扫返回 410。查询和用户访问审计使用受切库写屏障保护的同一日志库。审计仅写管理员 ID、请求 ID 所在的固定操作路径、来源地址、时间、方法和判定状态，不带请求头、正文或查看者凭据。审计失败、切库冻结或后端不可用时不返回详情。响应禁止缓存，写审计后再次校验期限，防止等待期间到期。

#### Edge 待确认批次

一次心跳最多读取 1024 条访问日志，优先选择带 WAF 审计的记录。Edge 发送前按每批最多 256 条、原始日志行合计 128 KiB 的目标分组，给站点和地域等补充字段留出空间。单条超过目标时独立成组。主控按处理后的摘要体积检查内存上限，超限不确认。Edge 将各组连同批次 ID 和首次发送时间存入仅属主可读写的 `access-logs.inflight.json`。这是原有 4 MiB 缓冲以外的一份待确认快照，最大规模为一次心跳的记录加批次信息。批次 ID、磁盘条目 ID、请求 ID 和检测事件 ID 互相独立。

批次未确认时，重启、写入新日志或整理原缓冲都不改变其内容。确认后先从原缓冲移除对应条目，确保目录写入磁盘，再更新快照。两步之间宕机只会重试原批次。快照损坏时停止当前日志上报并记录错误，不自动分配新 ID。新版节点通过 `access_log_batches` 投递，每组包括 `batch_id`、`issued_at` 和 `logs`。单次心跳上限为 64 组、共 1024 条。主控从已认证的节点取得身份，在补充站点和地域前对收到的批次 JSON 原文计算 SHA-256。重传时保留相同的内容和字段顺序，不接受客户端提供的摘要。

先升级主控并确认日志写入器已启动，再更新 Edge。新版节点不会向旧主控回退重发 `access_logs`。旧主控缺少回执，节点会保留已发批次，后续新日志仍受缓冲容量限制。

主控仅在 `access_log_receipts` 中返回本次心跳已确认的批次 ID。成功完成心跳、排入队列或收到空回执时都应保留未确认批次。相同节点和批次 ID 更换内容时不确认。每批可以单独确认；另一个批次出现错误不会撤销已确认批次。旧的 `access_logs` 及 `buffered[].access_logs` 仍可独立上报，同一次心跳不能混用两种访问日志格式。

#### 识别旧节点

新版 Edge 即使没有访问日志，也会发送空数组 `access_log_batches: []`。主控在原有 `of_nodes.capabilities_json` 中记录 `access-log-receipts-v1`。升级后第一次心跳就能识别空闲节点；回退为旧节点时移除标记。标记只表示客户端支持协议，不代表队列正常或数据已落盘。

在 SQLite 或 PostgreSQL **主库**查询仍未声明该能力的节点数（含离线、尚未重连或版本未知的节点）：

```sql
SELECT count(*) AS unconfirmed_edge_nodes
FROM of_nodes
WHERE node_type = 'edge_node' AND engine = 'pingora'
  AND COALESCE(capabilities_json, '') NOT LIKE '%"access-log-receipts-v1"%';
```

旧版 `access_logs` 与 `buffered[].access_logs` 走原进程内队列，心跳成功时日志可能仍在内存中。进程中断可能丢失记录，相同内容的重传也可能重复计数。旧记录没有可靠批次身份，不用内容摘要构造替代请求 ID。下线旧接收路径前，先确认所有在役节点完成升级、离线节点均已核实或退役，旧缓冲及进程内队列已排空，且整个回滚观察期内未再收到旧格式。

#### 主控数据库回执

主控在 SQLite 或 PostgreSQL 主库的 `w_access_delivery_receipts` 中，以已认证节点和批次 ID 为主键核对首次投递时间、条数和原始批次摘要。回执不保存请求报文。它和切库锁一样属于主控协调状态，不随日志库切换。相同批次重试只返回已提交结果；摘要、条数或时间冲突时拒绝确认。只有主库已提交的回执可以作为确认依据。

主库兼作日志库时，回执与请求、事件和小时汇总在同一事务中提交。目标为 ClickHouse 时，先读取日志库固定的来源标识，将它、本批请求的数据库行号及补全后摘要的 SHA-256 指纹一起写入主库，再持有切库锁写入日志。来源标识变化时不补签或补写；相同连接地址也可能指向替换后的空库。成功后清除行号，回执才生效。中断、部分写入或结果未知时保留行号，不确认、不直接重放，也不允许开始切库。节点按原编号、原内容重传时，主控先核对认证节点、原始批次摘要、数量和时间。后台核对程序锁定同一条回执，在原物理库上按批次顺序恢复预留行号，先校验生成的摘要指纹，再核对所有预留行号、请求字段、检测事件及所在小时的本地请求数、错误数、发送字节和请求字节。全部吻合才补签回执，不重写请求或事件。没有查到记录、只查到部分记录、事件 ID 冲突、汇总不同或查询失败时均保留待核对状态。空查询结果也可能意味着原写入还没结束，在线消费者不补写缺项。原件丢失、超过重传窗口、站点归属或区域等补充字段出现差异时，不根据当前状态猜测原值。

首次投递时间以批次冻结时间为准，接收窗口为七天，最多容忍节点时钟快五分钟。每日清理只删除距首次投递超过八天的已确认回执。未核对批次不自动清理。回执清理后，超过窗口的原批次不能重新入库。这里的时间窗独立于请求事实和短期详情的保存天数。

#### 离线核对与补缺

以下命令只处理 ClickHouse 未确认批次。仅支持直接连接单台原生服务器、标准表与汇总视图、完整可见的访问明细和事件。集群代理、分片或复制表、行策略、受限视图，以及不能排除旧写入仍在执行的实例均不进行补缺。先让节点原样重传，完整记录由在线核对自动补签。

1. 在主库只读查询 `SELECT node_id, batch_id, issued_at, item_count FROM w_access_delivery_receipts WHERE pending_ids IS NOT NULL;`。在对应节点上保留原始 `access-logs.inflight.json`，通过受控通道复制到维护主机的私有目录，文件权限 `0600`。不要转存到工单或把内容放进参数中。原件不能重新格式化。停止所有主控实例、旧写入者和清理任务，等待服务端写入与变更清空，对主库和日志库做配套备份。
2. 使用与原投递一致的主控版本、配置、站点发布和地域数据运行只读预览。命令按原批次顺序提取日志，不上传文件，也不使用节点本地条目 ID。核对节点、摘要、投影指纹、物理库来源、七天重传窗口及日志保留期限后，仅输出数量和确认指纹。

```sh
openflare-server repair-access-batch --node-id "$node" --batch-id "$batch" --snapshot "$snapshot"
```

3. 检查 `missing_requests_before`、`missing_events_before` 和总量。解读：两者为零只需补签；存在缺项时仅补缺失 ID；全部缺失时先确认旧写入已结束且未做过主动删除。原件缺失、曾主动删除、待核对清单没有投影指纹、来源或汇总冲突、未能确认停写时，都应停止操作。仅当确认允许恢复这些记录，才使用刚才返回的 `fingerprint`：

```sh
openflare-server repair-access-batch --node-id "$node" --batch-id "$batch" --snapshot "$snapshot" \
  --writers-stopped --apply "$fingerprint"
```

4. 提交前重新检查快照指纹、日志库来源与缺项集合，并取得写入互斥锁。程序先补事件，再补请求，已存在的请求不再经过小时物化视图。提交后重新核对请求和事件数量、每行内容，以及受影响小时的本地请求数、错误数和字节合计。全部吻合后才清除待核对标记。成功后复查主库清单并恢复服务，由下一次正常心跳确认释放。完成后按敏感文件管理要求清理维护副本，保留节点自己的原件交由正常回执处理。

退出与回退：预览可随时退出。外部写库无法和主库事务一起回滚；如有中断，继续停写，确认服务端无在途操作后重新预览，不沿用旧指纹。若无法核对，保留待确认标记和原件，由管理员评估成套备份恢复及其对其他数据的影响。不要手工清空回执、强制切库或整批重放。

#### 主控的内存暂存与异步批写

新协议不依赖外部缓存。主控先校验批次，在途批次按节点和批次 ID 去重。内容不同则拒绝，相同也只能返回待确认。其余批次只查主库的持久回执。整次心跳的日志回执查询及补充信息阶段共用 200 ms 上下文预算，到期后其余批次留在节点等待重传。日志写入在独立工作协程中进行，心跳不等待批写。该预算不涵盖节点鉴权或健康状态本身的读写。

主控在生成摘要时去掉 URL 查询参数、片段和 WAF 原始请求预览。每个实例最多暂存 512 批、10,000 条请求、32 MiB 摘要数据，单批最多 8 MiB。字节预算按请求与事件结构、字符串和可选值计算，包含正在写入的批次，不代表整个进程的内存占用。上限、暂存窗口和单批写入超时集中在 `internal/apps/openflare/logwriter/access_worker.go`。单个后台写入器每收齐 4 批或每 150 ms 刷新，按固定批次分别批写与确认，每批数据库操作的上下文预算为 5 秒。日志查询可能稍有延迟，遇到积压还需等待前面的批次写完。

没有主库连接、队列已满、批写出错或主控重启时，主控不补发成功回执，也不绕到同步写入。节点在后续心跳按原编号和原内容重传。只有持久回执能消除跨实例与重启后的重复提交；超过七天接收窗口的未确认批次需人工核对，不能换新批次 ID 重投。若曾运行旧开发版的外部队列，应先用原版本停止新投递、排空并核实回执，再升级；新版不读取或清空遗留队列。

从 `/metrics` 查看 `writer="access_deliveries"`：`openflare_batchwriter_queue_depth` 包含排队和在写的批数，`openflare_batchwriter_buffered_bytes` 与 `openflare_batchwriter_oldest_milliseconds` 报告暂存字节数及最老批次等待时间。`openflare_batchwriter_dropped_total` 计入拒绝准入次数，`openflare_batchwriter_flush_errors_total` 统计出现失败的刷新轮次，均不代表节点已删除日志。

### 2.2 按需实时运行日志（Runtime Logs）

* **零闲置开销**：`components/edge/src/telemetry/runtime_logs.rs` 注册动态 `tracing` 过滤层，仅当存在活跃订阅者（`has_subscribers() == true`）时才捕获日志行；内部广播缓冲区容量 `128` 行、单行上限 `4096` 字节。
* **WS → SSE 中继**：管理员请求 `GET /api/v1/d/nodes/{id}/runtime-logs` 时，控制面通过 WebSocket 向目标节点下发 `runtime_log_subscribe`（每批最多 `8` 行、节拍 `100 ms`、单次租约 `45s` 并随 SSE `: keepalive` 续租），向前端推流 `ready`、`logs` 与 `closed` 事件；节点进入隔离态或浏览器断开时立即取消订阅。

---

## 3. 聚合口径与多库统一

所有业务流量统计（全局概览看板、Zone 统计与单节点详情）均以 `of_node_access_logs` 为唯一数据源执行统一查询：

* **已提供数据 / 接收数据**：`sum(bytes_sent)` 与 `sum(request_length)`；
* **请求数与错误数**：`count()` 与 `countIf(status_code >= 500)`；
* **独立访客（UV）**：对整窗原始日志执行 `uniqExact(remote_addr)`，**禁止**对小时物化视图行做 UV 求和（`of_access_log_hourly` 基于 `SummingMergeTree` 仅累加可加和字段，不存储 UV）；
* **WAF 审计与缓存结果**：原始入库 `waf_action`、`waf_audit` 与 `cache_status`（`HIT`、`MISS`、`BYPASS`、`EXPIRED`、`STALE`、`UPDATING`、`REVALIDATED`、`-`）；控制面在展示层派生「命中缓存 / 回源 / 未使用缓存」三态标签。

> [!NOTE]
> `NodePayload` 顶层字段 `edge_status`、`edge_message` 与主库列 `of_nodes.edge_connections` 统一承载 OpenFlare Edge（`engine = "pingora"`）的实时运行健康态与当前连接计数。

---

## 4. 代码映射

| 领域 | 路径 |
| :--- | :--- |
| 通信协议与结构体 | `internal/openflare/protocol/agent.go` |
| 节点采集与缓冲 | `components/edge/src/telemetry/access_log.rs`、`components/edge/src/telemetry/host.rs`、`components/edge/src/telemetry/runtime_logs.rs` |
| 控制面接收与 WS 流转 | `internal/apps/openflare/agent/observability.go`、`internal/apps/openflare/node/runtime_logs.go` |
| 日志双库抽象与查询 | `internal/repository/logstore/` |
| 聚合视图与 Zone 统计 | `internal/apps/openflare/observability/analytics.go`、`internal/apps/openflare/zone/stats.go` |

协议完整字段定义与 DDL 参见 [OpenFlare Edge 上报协议与观测数据模型](./observability-data-model.md)，日志双库切换规则参见 [日志存储解耦](./logstore.md)。
