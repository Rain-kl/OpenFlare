# SmartDNS 系统架构设计

OpenFlare SmartDNS 结合控制面多源网络质量矩阵、节点负载容量、视觉化 JDM 调度规则引擎以及支持 EDNS0 Client Subnet（ECS）的权威 DNS 数据面，为多边缘节点与外部指向域名提供低延迟、支持多区域感知与过载保护的智能解析服务。

---

## 1. 总体拓扑与防腐边界

* **控制面与数据面解耦**：SmartDNS 控制面（`internal/apps/openflare/smartdns`）与独立 Rust 权威服务端（`components/dns/`）均不直接读取 `netquality` 或 `pkg/netintel` 的底层表结构，而是统一经由防腐契约 `internal/apps/openflare/qualityapi.Provider` 获取预测结果与 `CompactQualitySnapshot`；Rust 侧对应定义为 `components/dns/src/quality.rs::QualityOracle`。包依赖隔离由 `internal/apps/openflare/smartdns/imports_test.go` 在单测中强制检查。
* **快照编译与离线容灾**：
  * 发布模块的 `DNSSnapshotManager` 从节点模块读取 Edge 地址、状态、标签和容量，再从可观测模块读取最近五分钟的负载。快照一并包含已启用策略、SmartDNS 域名路由和紧凑质量快照 `CompactQualitySnapshot`，以 `DNSSnapshotEnvelope` 发布版本和强 `ETag`。解析时排除离线或隔离节点。
  * 每次导出质量快照时，主控只读取一次节点列表和实测质量矩阵。预测器使用同一批数据，快照保留查询顺序。
  * 节点、策略或指向变更触发 250 ms 防抖重建。发布内容改变后通过 `/api/v1/dns-agent/ws` 推送 `dns:snapshot_changed`，通知实例用 ETag 拉取。默认每 10 秒检查一次快照；
  * 独立 `openflare-dns` 实例将最近一次有效快照持久化至 `--cache-dir/last-snapshot.bin`，控制面短暂不可达时仍可持续响应权威查询。

---

## 2. 权威解析数据面 (`openflare-dns`)

SmartDNS 仅保留 **独立 Rust 高性能实例 (`openflare-dns`)** 作为唯一权威解析与选点求值实现，控制面不再内嵌 Go DNS 服务：

* **网络监听与协议合规（`components/dns/src/server.rs`）**：基于 `hickory-server`，在 Unix 平台按工作线程数创建多路 `SO_REUSEPORT` UDP Socket 与 TCP 监听器，权威应答 `A`、`AAAA`、`CNAME`、`NS`、`SOA`；对非受控权威域返回 `REFUSED`，无对应记录类型返回携带 `SOA` 的 `NODATA`。
* **EDNS0 ECS、RRL 与 L1 缓存**。独立 Rust 实例的每份快照都有独立的 L1 应答缓存。请求通过来源限流后，实例按域名、记录类型、标准化客户端前缀和 ECS 来源前缀长度查找 A、AAAA、CNAME 应答。命中时直接返回记录，未命中时再检查权威范围并匹配策略。含客户端 IP/CIDR 或时段条件的策略不写入应答缓存。IP/CIDR 只检查 ECS 已提供的地址位数，作用域结合该策略的最长匹配前缀与请求的 ECS 长度计算。分支空应答的 SOA 负缓存 TTL 为 `0`。
* **JDM 求值**。控制面从流程图编译 JDM 条件及动作。JDM 内的 `smartdns_request` 提供字符串参数、时区、ECS 作用域和节点池，由 Rust 实例填入求值上下文。独立实例在阻塞线程池中运行 `zen-engine` 的 `!Send` 求值。求值失败返回 `SERVFAIL`。
* **远程自更新与双模式运行**：`openflare-dns` 支持静态配置、心跳携带 `UpdateReceipt` 以及在托管环境下接收远程升级指令（`update.rs`）平滑切换版本。

---

### 地址和应答类型

Edge 在心跳里上报网卡地址及本机 HTTP、HTTPS 监听覆盖的地址族。控制面复用 `of_node_system_profiles` 和节点能力字段，按族选择 `of_nodes.ipv4_override`、`ipv6_override` 或自动值。自动值必须有本地监听，手动值允许使用 NAT 入口。两族共享节点 ID 和容量。主控无需 IPv6，也不会发起公网入站验证。

可视化动作 `target_cname` 编译为 `smartdns_request.pools` 中的 `cname`。校验沿连线回溯到输入，检查每层首个匹配分支及之前的条件，避免别名随 `qtype` 或 `client.ip_family` 变化。策略、分组和快照校验会检查接入名、成员域名和已知别名之间的循环。委派根域保留 NS、SOA。

权威实例通过控制连接和快照请求的 `X-DNS-Features: cname` 声明支持。当前控制面必须能确认所有未隔离实例均支持，才允许启用或改绑含别名的策略。停用策略可保存并在新版实例试算。旧实例拉取含别名的快照会收到 HTTP 409，继续使用原快照。多主控部署需要保证负责变更的主控能看到全部相关实例的控制连接。

命中 CNAME 时直接返回目标与 TTL，跳过节点评分。A、AAAA、CNAME 和 HTTPS 等普通查询遵守同一个别名。节点分支仅为 A 和 AAAA 选点，分别使用 IPv4 和 IPv6。查询期间不查库，不代查第三方地址。模拟器与线上共用权威引擎，`qtype` 保存查询类型，`selection.record_type` 表示应答类型，空应答使用 `rcode` 和空答案表示。

## 3. JDM 编排与 4 阶段选点算法

Go 策略模块（`internal/controlplane/dns/smartdns`）负责策略保存、校验与 JDM 编译。Rust 数据面（`components/dns/src/engine.rs`）是唯一执行 JDM 求值与四阶段选点算法的引擎；控制台决策模拟器通过 `/api/v1/dns-agent/ws` 委派在线的 `openflare-dns` 实例执行并返回带 trace 的评分详情。

1. **条件过滤与策略执行**：依据匹配规则的 `filters`（`node_ids`、`countries`、`tags`）筛选在线且未隔离的候选节点，并支持 `smart` 与 `load_balance` 两种主模式。
2. **多维度评分模型**：
   * **`LoadIndex`**：由节点 CPU 利用率（`45%`）、内存利用率（`25%`）与带宽/连接容量占比（`30%`）加权合成；综合负载 `> 0.92` 时标记为过载并移出主候选池。
   * **质量延迟分 `S_lat`**：融合 `effective_rtt_ms`、动态 `p95_weight` 尾延迟罚分与 `loss_rate` 惩罚；Rust 数据面按「实测区域（`region`）→ 实测国家（`country`）→ 同国跨 ASN 回落 → 节点默认先验 / 地理距离基线」快速查表（详见[网络情报与链路质量感知架构](./network-quality-design.md)）。
   * **地理邻近分 `S_geo`**：基于 Haversine 球面距离衰减计算（尺度 `2000 km`）。
   * **标签权重与确定性负载均衡**：开启 `use_tag_weights` 时按节点绑定标签乘数缩放（区间 `[0.25, 4.0]`）；`load_balance` 模式基于客户端前缀、域名与节点 ID 执行确定性加权伪随机排序（`Efraimidis-Spirakis` 风格）。
   * **受限探索预算**：在满足多候选且探测收益条件时，以 `0.5%–3%` 确定性时间桶预算探索次优/待验证节点（保守封顶 TTL `25s`），避免节点因样本冷门永久饥饿。
3. **5% 防抖粘滞保护（Hysteresis）**：对相同决策键在 `10 分钟` 窗口内记录现役节点；若候选最优节点分值相比当前粘滞节点未超过 `1.05×`（`5%` 门限）且现役节点未过载，则保留原节点以抑制 DNS 抖动。
4. **分支回退**。已配置为仅在分支内调度的动作，先从主池返回，主池无可用节点时才从备用池返回。启用过载切换时，两池都剔除 CPU、带宽或连接利用率任一超过 `80%` 的节点。每次应答只使用一个池及其应答数和 TTL。两池耗尽时返回 `NODATA`。既有未启用分支限制的动作保留策略级回退链。

* **热路径无 SQL / 按版本复用与质量关闭降级**：`QualityProvider` 将控制面 `ExportSnapshot`（默认 10 秒轮询）与质量矩阵/AS 拓扑更新解耦——节点在线与负载指标按每次构建实时刷新，实测质量矩阵、`CompactQualitySnapshot` 与 AS 拓扑邻接表分别随多主控共享版本令牌（`netquality:matrix_version` / `netquality:topology_version` 及 Pub/Sub 失效通知）和节点静态地理/ASN 元数据按需重载并复用原对象指针，`DNSSnapshotManager` 同步复用未变更 `CompactQualitySnapshot` 指针的序列化字节以消除每 10 秒的双次全量 JSON 编码。当全局配置 `network_quality_enabled` 为关闭（默认策略）时，`netquality.QualityProvider` 自动回落至 `qualityapi.FallbackProvider`（返回统一的固定先验延迟 `120 ms` / `S_lat = 0.4` 与空的 `CompactQualitySnapshot`）；Go 与 Rust（`openflare-dns`）数据面无需改动评分协议或引入额外分支，各候选节点天然以相同的延迟常量分参与加权，从而实际仅按节点负载 `S_load` 与地理邻近度 `S_geo` 排序选点，同时通过 GeoIP 与国家质心表补充节点与客户端坐标。

---

## 4. 可观测性汇总与存储路由

SmartDNS 模块管理实例注册、令牌、隔离及更新回执。HTTP 层验证请求头并交给实例模块处理，WebSocket 订阅令牌轮换、隔离及删除后的断开通知。

独立 `openflare-dns` 实例通过周期心跳上报 QPS、P50/P95/P99 分位延迟（`hdrhistogram` 16 分片无锁直方图统计）、查询状态计数、缓存命中率、快照版本与 CPU/内存占比；控制面写入 `logstore.Observability.InsertDNSMetricSnapshot`，遵循项目统一双库路由进入 ClickHouse 或 PostgreSQL/SQLite 的 `of_dns_metric_snapshots` 表。
