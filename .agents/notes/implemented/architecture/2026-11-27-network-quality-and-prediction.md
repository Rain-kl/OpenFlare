# Agent Note: 网络质量采集、预测与 SmartDNS 自适应调度

Status: implemented

## Problem

SmartDNS 要按访客源 IP、ASN 与实时链路质量选最优边缘节点。这需要一个"质量"数字，而质量本身有三种来源：被动 `TCP_INFO` 采样、主动探测、以及从相似节点推断。三者混在一起时会出现四类错误：

单窗口 24h / 6h 半衰期的 Rollup 让白天低延迟样本在晚高峰权重过高，晚高峰拥塞要数小时才触发切线；`maxRollupSamples = 20000` 的全局上限在多节点场景截断长尾分组；流量切走后备用节点不再产生被动样本，按时间流逝直接调低延迟会让仍拥塞的线路瞬间抢回主流量，一直保留旧惩罚又导致白天恢复后感知不到；固定 3% 的 ECS 灰度会把预算浪费在长期更慢、无恢复潜力的节点上。

## Decision

### 情报数据的存储形态

MMDB 通过 `maxminddb.Open()` 使用只读内存映射按需分页加载（仅内嵌回退字节走 `FromBytes`），BGP 路由与 ASN 元数据在同步阶段编译为只读紧凑二进制索引 `bgptools-index.bin` 并通过 `mmap` 零 Go 堆映射（目录不可写时回退至同格式内存只读切片）；索引包含 `v4Bounds`、`v4Slash24Dir`、按 `(bits, addr, sourceOrder)` 排序的扁平 IPv4/IPv6 前缀表、按 `asn` 升序排列的定长 ASN 表、`asnOrder`（保留全部重复前缀并按 `Hits` 降序、CIDR 文本升序）以及字符串字典与字符串池。所有对外字符串返回均复制为 Go `string`，严禁直接引用 `mmap` 切片以防 `Munmap` 后悬空指针；并发读持有 `Manager.mu.RLock()`（`ExtractASUpstreamProfile` 内部调用无锁 `lookupASUpstreamPaths` 避免不可重入读锁自锁），重载仅在锁外释放未再引用的引用计数 `mmdbHandle` / `mmapHandle`。

`LoadFromDirLazyChanged` 按 `geoip_country` / `geoip_city` / `geoip_asn` / `bgp` / `caida` 各自文件指纹（路径、大小、纳秒级 mtime、inode、manifest SHA-256）独立增量复用未变化句柄或 CAIDA 邻接图；全部未变化时跳过快照切换与 Redis `netintel:reloaded` 广播，避免日同步周期不必要的 CPU、堆与 `ReadFile` 分配峰值。

CAIDA 邻接表按 ASN 保存连续区间，每条有向关系占 4 字节对端 ASN + 1 字节关系编码，查询时才填充公开响应中的 ASN 元数据。加载时解压一次、用临时边记录统计各 ASN 度数、再按原始顺序填充邻接表——**按文件顺序遍历能保留同跳数路径的选择**，实测 traceroute 边仍优先。热更新先构建新快照再原子交换，构建峰值包含旧快照与临时边记录。

在 JP-OCI-A1 的 ARM64 独立进程上用线上同一份数据交替运行三轮：BGP 优化后 NetIntel 回收后常驻堆中位数约 311 → 165 MiB，热更新峰值 RSS 约 936 → 530 MiB，热更新耗时约 4.48 → 3.35 秒；CAIDA 邻接表优化后常驻堆约 469 → 311 MiB，峰值 RSS 约 1,261 → 926 MiB，路径搜索 P95 约 9.25 → 8.02 ms。内置 SmartDNS 处理器在同数据、每版三轮、每轮每种记录类型 2 万次请求（全走缓存未命中）下，A 记录 P95/P99 中位数 38.20/106.68 → 32.72/57.64 µs，AAAA 40.84/116.64 → 35.00/85.68 µs（只测请求处理器，不含套接字传输）。

### SmartDNS 质量快照与分域版本复用

`store` 对实测矩阵（`UpsertOpenFlareNetworkQualityMatrixBatch` / `ReplaceOpenFlareNetworkQualityMatrixSnapshot`）和 AS 拓扑（`UpsertOpenFlareASTopologyEdges`）在事务提交后通过唯一令牌（`<instanceID>:<seq>`）更新 `versionState` 并经 Redis `netquality:matrix_version`、`netquality:topology_version` 及 `db.NewPubSubListener` 跨主控同步（`SyncVersionTokens` 采用独立 `matrixBumpEpoch` / `topologyBumpEpoch` 计数防止丢失并发本地递增，且在 `db.Redis == nil` 时不消耗监听启动守卫）。`QualityProvider` 按矩阵版本、拓扑版本、节点静态元数据（忽略心跳/状态等高频波动字段）与 `netintel.Generation()` 独立缓存并复用条目、拓扑、实时时钟 `Predictor`（各自持递增 `cacheGen` 隔离 L1 预测缓存）及不可变 `CompactQualitySnapshot` 指针；`DNSSnapshotManager` 按指针命中复用 `json.RawMessage`，消除 10 秒快照周期内的重复读库与双倍 JSON 序列化。导出快照继续按节点表查询顺序构建以稳定 `NodeDefaults` 与摘要哈希。

### 三层数据源，各自隔离

**网络情报**（`pkg/netintel` + `internal/apps/openflare/netintel`）：整合 GeoIP/ASN MMDB 与 `bgp.tools` 路由表/AS 标签（运行期可选 CAIDA AS Relationships），提供无锁原子的 IP/ASN/前缀/AS 邻接查询与 Redis 广播热重载。

**被动采集**（`internal/apps/openflare/netquality`）：Edge 在下游日志采样路径仅于有界队列尚有容量时读 Linux `TCP_INFO` 与 TLS 握手耗时；控制面无锁识别 `client_asn` 并经 1 分钟内存分桶异步落盘（`of_network_quality_samples`），由 `of_netquality_rollup` 融合被动 TCP、主动 Traceroute 与 AS 路径先验生成 `of_network_quality_matrix`。

**主动探测**（`shared/probe` + `edge` + `internal/apps/openflare/nettools`）：所有主动探测隔离在 `openflare-edge probe-worker` 独立操作系统子进程内，通过有界 NDJSON 管道与 `ProbeSupervisor` 通信，崩溃/超时自动恢复。子进程设 `PR_SET_PDEATHSIG`、`PR_SET_DUMPABLE=0`、`RLIMIT_CORE=0` 与 `nice +10`，日志强制走 `stderr` 以保证 `stdout` 是纯净 IPC 通道。

### 多维键与三层时间窗

样本与矩阵引入 `client_region`、`ip_family` 与两级 `aggregation_level`（`region` 对高地域跨度白名单国家保留省/州粒度，`country` 统一兜底）。用 `LogHistogram64`（64 对数分桶，相对误差 < 8%）与 Bottom-64 `PrefixSketch` 取代有偏分位数平均与固定 `1.0:0.7` 跨协议混权；用时间戳排序 EWMA 与球面三角向量质心取代算术平均。

`streamAndAccumulateRollupGroups` 用 `(captured_at DESC, id DESC)` 键集分页流式消费最近 24h 样本（每页 5,000、上限 100,000），兼容 PostgreSQL、SQLite 与 ClickHouse `logstore`：每页读取后即刻反序递推 EWMA（`ewmaStreamAccum` 在 O(1) 空间内代数等价于正序加权递推）、单次解码 `LogHistogram64` 与 `PrefixSketch` 并累加 10 分钟即时窗、45 分钟短期窗（20 分钟半衰期）与 24 小时基线窗（6 小时半衰期），以及基于 `tcp_min_rtt_ms` / `geo_base_rtt_ms` 的无拥塞预测 `predicted_rtt_ms`；`RunRollup` 与上一轮实测矩阵逐字段比对（时间指针统一截断至 UTC 微秒，同步对齐 `resolveRecoveryState` 的新样本判断），仅将真正发生变化的行传入 `ReplaceOpenFlareNetworkQualityMatrixSnapshot`，未变化的陈旧行跳过 UPSERT 以避免放大数据库写放大；清理边界改按 `last_observed_at`（`NULL` 回退 `updated_at`）计算精确 7 天留存，仅在发生写入或清理时递增 `rollupGeneration`。

网络质量和网络工具测试共用 `testhelper.SetupNetworkQualityDB`。SQLite 按文本比较矩阵行的时间戳和 UTC 清理边界；`upsertNetworkQualityMatrixTx` 在写入前复制并截断可选 `*time.Time` 至 UTC 微秒。测试库的 GORM 自动时间戳要和生产一样使用 UTC，否则宿主机时区偏移可能导致过期样本清理偏差。

### 四态状态机

`quality_state` ∈ {`healthy`, `degraded`, `recovering`, `stale`}：

- 即时/短期窗满足劣化阈值立即转 `degraded`，`effective_rtt_ms` 立刻切到当前实测；
- 超过 60 分钟无新观测转 `stale`，保留已受损延迟、只按 2 小时半衰期衰减 `confidence`；
- 受损节点重新获得正常观测时，**仅当 `last_observed_at` 相对上一轮推进且连续 2 个新鲜窗恢复**，才由 `recovering` 转 `healthy` 并切换 `effective_rtt_ms`。

`computeDynamicP95Weight` 按 `sample_count >= 10` 与 `distinct_prefix_count` 在 `[0, 0.35]` 平滑缩放尾部权重，避免小样本偶发高延迟误判整条线路；Go 与 Rust 两端评分统一消费 `p95_weight`。

### 价值导向 ECS 探索

控制面在每个客户端切片内，只为在线且预测有竞争力（`predicted_rtt_ms <= best * 1.5 + 30ms`）的 `recovering` / `stale` / 冷却到期 `degraded` 节点赋予 `explore_priority ∈ (0, 1]`；收到充足近期样本且未恢复的节点在 15 分钟冷却期内自动刹车为 0。

Go 与 Rust 数据面只在 `from_ecs == true` 的查询上启用基于 `(client_prefix, domain, 900s bucket)` 的 SHA-256 确定性探索预算（0.5%–3%），探索结果 TTL 收敛至 ≤ 25s、**跳过 `HysteresisTracker` 写入**，并以 `from_ecs` 隔离 L1 应答缓存。

### 五级预测与离线回测

`pkg/netintel/upstream.go` 提取 AS 上游画像（直接上游、Tier-1、类型、国家、标签）；上游与标签都缺失时明确返回 `Known: false`，只共享 Tier-1 时给低权，避免无依据相似迁移。

分级：`exact_region` → `country_rollup` → `inferred_upstream`（严格同 `network_group` 过滤且阻断 `AnycastConfirmed` 跨泛化）→ `similar_node`（同城 ≤ 50 km 且同组）→ `geo_prior`，配 `pkg/cache/ram` 有界 TTL 缓存与留一法 P80 `ErrorCalibration`。`predictor_eval_test.go` 用六类场景（随机缺口、未见 ASN、跨国未见国家、冷启动同城同组继承、时序划分、同 ASN 异质区域/IPv6）验证显著优于旧 `as_hops*14+12` 估算。

多个请求会共享同一个 `Predictor`。L3 推断只对本次调用的残差和权重原地排序，保留共享矩阵的行序。最近观测时间从有效候选中取最大值，按值复制到结果，不与矩阵行共用时间指针。

### 全局开关

`network_quality_enabled`（business 选项，默认 `"false"`，`visibility=1`）控制整条流水线。关闭时 `netintel.Init` 只注册 Redis `netintel:reloaded` 订阅、跳过 `LoadFromDir`，`netquality.StartPassiveCollector` 不启动；运行时关闭会调 `netintel.Unload(ctx)`（原子快照换空、向副本发 `:unload`、`debug.FreeOSMemory()`）与 `netquality.ReleaseMemory()`。被动采样、`FlushNow`、`RunRollup`、`RunAutoProbe`、`QualityProvider`、`IngestProbeResult` 全部短路。

**诊断工具保留**：`/network-tools/ping`、`/traceroute`、`/dns`、`/network-tools/asn` 仍可用（traceroute 仍写历史，但跳过 `of_as_topology_edges`、退避状态与质量样本），只有 9 条质量/NetIntel/AS 路径路由被中间件拦成 403；`LookupIP` 在卸载后仍返回非 nil 结构（`ASN == 0`、`CountryISO == ""`），由 `ripestat_fallback.go` 按需富化。

**SmartDNS 不感知开关**：关闭时 `QualityProvider` 对每个节点返回统一基线（`EffectiveRTTMs=120`、`S_lat=0.4`），所有节点拿到相同常量后自然只按负载与地理排序，Rust `dns/` 与 `protocol/smartdns.go` 无需任何分支。

## Alternatives considered

**单窗口 + 赢家通吃**。实现最简单，但晚高峰切走滞后、备用节点无样本、小样本误判三个问题无解；三层窗口 + 四态状态机是针对这三个具体失效模式的最小设计。

**用算术平均与固定跨协议权重**。计算便宜，但延迟分布长尾会让平均值失真，IPv4/IPv6 混权会把两条路径折叠成一个数字。

**主动探测在主进程内执行**。省掉 IPC，但一次 `traceroute` 卡住或崩溃就会波及反向代理主线程；独立子进程 + NDJSON 是有明确故障域边界的做法。

**对 ECS 查询按固定 3% 均匀灰度**。简单，但会把预算浪费在明显更慢且无恢复潜力的节点上；价值导向优先级让灰度集中在"可能被误判"的节点。

**关闭质量流水线时在 Rust 侧加分支**。会让两套实现都要理解开关语义；统一基线让 Rust 完全无感，代价是关闭状态下 `S_lat` 是常量而非真实值。

## Consequences

收益：晚高峰拥塞能在 10–45 分钟窗口内触发切线；备用节点通过 `stale`/`recovering` 有明确的恢复路径；关闭质量流水线后控制面内存可真正释放（`netintel` 卸载 + `FreeOSMemory`），而诊断工具与 SmartDNS 排序仍可用。

代价：三层窗口 × 四态状态机 × 五级预测 × 探索优先级叠加后，"为什么这台节点被选中"需要同时看四层状态；`confidence` 衰减刻意不在 `ExportSnapshot` 中按实时 `time.Now()` 二次计算，否则每 10 秒都会触发无关 ETag 变化——这是一个必须记住的约束。

已知边界：`smartdns -> qualityapi` 防腐边界必须保持，禁止在 `smartdns` 直接引用 `netquality` 或 `OpenFlareNetworkQualityMatrix`（由 `smartdns/imports_test.go` 守卫）；探索选中节点绝不能写入 `HysteresisTracker`，否则小比例探测流量会把备用节点粘滞成主节点。
