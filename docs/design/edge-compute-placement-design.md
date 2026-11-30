# 异构边缘计算调度与内网节点接入

## 架构决策

**公网 Edge 接入请求，OpenFlare Server 决定部署范围，入口 Edge 在已就绪范围内选择节点和链路。** 内网节点只执行分配的计算任务。它通过 `openflared` 主动连接公网 Relay，并向主控同步部署和就绪状态。Edge 完成 TLS、WAF、认证和限流后先查符合路由规则的 HTTP 缓存，必须执行的请求再走获准的私网直连或现有 Tunnel。单个内网节点即可部署，调用超时由路由设置。

运行时、调度与传输的依赖选型见 [边缘计算与产物分发实现评审](./edge-implementation-review.md)。

| 决策 | 负责方 | 依据 |
| --- | --- | --- |
| 部署到哪里 | Go Server 控制面 | 指定节点或资源约束、运行时兼容、信任组、可分配容量和副本数 |
| 从哪里找包 | 计算节点 | 已分配部署的摘要和资源源站，复用区域取件与 OFC |
| 此次调用送到哪里 | 发起请求的 Edge 或异步 Worker | 同一版本已就绪的节点、有效调用授权、排队和端到端链路 |
| 此次调用能否入队 | 目标执行器 | 本机原子预留、并发许可、当前容量及剩余期限 |

```mermaid
flowchart LR
    Client[客户端] --> Edge[公网 OpenFlare Edge]
    Server[OpenFlare Server] -.->|版本和就绪部署表| Edge
    Runner[内网节点及 Agent] -.->|主动出站同步和状态上报| Server
    Connector[内网 openflared] -.->|主动建立长连接| A[Relay A]
    Connector -.->|备用长连接| B[Relay B]
    Edge -->|需要执行的计算请求| A
    Edge -.->|提交前切备| B
    A --> Connector
    B --> Connector
    Connector -->|固定内网目标| Runner
```

内网节点沿用现有仓库、发布和注册体系。安装可选执行器、仅出站的 Agent 能力和 `openflared`，内网路由器无需开放入站端口。首版支持现有制品矩阵中的 Linux amd64 和 arm64。内网主机可按用户管理的可用时段或维护状态停止接收新任务；已下线节点保留部署配置。Relay 走网络传输，Server 负责配置、登记和发布。函数产物及较大输入复用授权取件，绕开调用热路径。 [现有隧道设计](./tunnel-design.md) · [产物缓存框架](./edge-artifact-cache-framework.md)

节点管理可创建 `compute_node`，由 `openflare-edge compute-agent` 用该节点的专属令牌出站同步。控制面只向这类节点返回已分配的计算部署，同一套准备、下载和续租协议继续服务同机执行器。普通 Edge 的站点配置、TLS 私钥和 Pages 取件接口保留 Edge 节点鉴权。 [内网 Agent 配置](../guide/automation.md#让内网计算节点准备部署)

## 节点能力与 CPU 基准

现有 Agent 上报 CPU 型号、核心数、架构、内存和磁盘容量。宿主信息复用 `sysinfo`，执行器另报**自身资源上限和当前余量**。Linux 下以进程亲和性、有效 cpuset 和各层 `cpu.max` 的最小值估算 CPU 容量上限。共享的父组额度仍会被其他进程消耗，在线准入参考本机余量和节流状态。内存容量参考执行服务及父组限制，磁盘则检查产物卷和临时卷的实际可用块及 inode。物理核心数、小数 CPU 配额和当前空闲程度分别记录。 [现有 Agent 指标](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/internal/openflare/protocol/agent.go#L274) · [Linux cgroup v2](https://docs.kernel.org/admin-guide/cgroup-v2.html)

| 数据 | 用途 |
| --- | --- |
| 单线程 Wasm 基准分、测试版本、Wasmtime 执行后端和测量时间 | 当任务有最低单核性能要求时用于准入。以同基准配置的代表节点测出项目阈值。 |
| 有效 CPU 核心数和可分配 CPU | 约束运行并发。典型单线程函数的单次速度主要看单核基准，多核提升同时执行数量。 |
| 可分配内存、运行时固定开销、正在预留的内存 | 用于部署放置和本机请求准入，包含 Wasm 线性内存、运行时分配及 I/O 缓冲。 |
| 产物卷、临时卷的实际可用空间和 inode | 扣除系统保留空间、活跃与回滚产物、预加载及已预留临时空间。 |
| 运行时、架构、AOT 兼容标识、业务信任组 | 作为硬条件。原始 Wasm 可由正确的运行时加载；平台生成的 AOT 文件须与目标架构和运行时配置一致。 |

**CPU 基准首版采用固定版本的单线程 CoreMark 工作负载。** 归档基准件摘要、编译参数及 Wasmtime 配置，在实际执行服务资源上限内测稳定热态，将编译耗时单列。CoreMark 基准结果按上游的两组种子和至少 10 秒的运行要求验证，面板标注具体 Wasm 基准配置。管理员可手动触发，也可在首次加入计算池时触发。前台繁忙时延后，受其它工作负载明显干扰的样本不用于放置。记录 `iterations/s`、有效核心数、样本时间和配置。配置或运行时变更后使结果过期。先用 amd64、arm64 的真实设备验证构建和计时，再启用跑分筛选。 [CoreMark 运行规则](https://github.com/eembc/coremark#run-rules)

基准分用于初始筛选。内存带宽、数据压缩或大量宿主 I/O 等任务，仍需用该部署的真实样本估计运行时间。执行器上线后的计算耗时和排队指标用于在线选路，日常路由无需触发跑分。控制台展示得分的比较范围，避免将不同基准件、引擎配置或执行后端结果混在同一门槛下。

## 部署条件与执行位置

| 类型 | 控制台输入 | 运行方式 |
| --- | --- | --- |
| **指定节点** | 选一台或多台，按需声明主备顺序 | 只在所选集合中放置。节点离线或容量不足时留在原集合等待恢复。启用其他回退节点须在部署策略显式配置。 |
| **按条件匹配** | 节点池或标签、单核跑分下限、有效核心数、可分配内存、产物卷和临时卷空间、运行时兼容、副本数 | 在有资格的节点中选择有限副本，优先选择有资源余量且靠近目标调用区域的节点。要求多个副本时优先跨故障域。 |

两种模式都检查信任组、授权、运行时兼容和资源安全边界。部署表单同时指定**单次调用的 CPU 时间预算、峰值内存、临时空间、最长执行时间和最大并发**。节点资格和单次任务预算分开展示。重型 Wasm 可以指定内网计算池，或设较高单核基准及资源下限，轻量 Edge 只保留入口路由。条件匹配显示每台节点的逐项结果。

控制面按 Filter → Score → Reserve 顺序工作。先用硬条件过滤，再按可分配资源和目标区域排序，并在现有持久化层为候选版本事务预留容量，避免并发发布抢占同一额度。只向计划放置的节点下发准备任务。执行器按摘要拉取、验证和加载，准备失败或预留到期时释放预留。部署达到最小就绪副本数和入口覆盖范围后允许激活。持续不可用或长时间饱和时按策略准备新副本，先就绪再排空旧节点。短暂负载波动主要影响单次路由。预留预算覆盖候选和现役版本短暂并存。 [Kubernetes 调度阶段](https://kubernetes.io/docs/concepts/scheduling-eviction/scheduling-framework/)

执行器在每次入队时原子检查可用槽、CPU、内存和临时空间。若多个 Edge 同时选择一个内网节点，以该节点的本地准入结果为准。拒绝时返回可识别的“尚未启动”，由入口决定是否选择同版本的下一个候选。CPU 及内存过量使用由独立执行器 cgroup 和 Wasmtime 限制隔断。 [Wasmtime 实例限制](https://docs.wasmtime.dev/api/wasmtime/struct.StoreLimitsBuilder.html)

## 同步部署表

主控保存完整的部署意图与放置结果。所有参与调用的 Edge 同步其**授权范围内的精简部署表**，资源包、内网地址、CPU 跑分详情与注册凭据无需广播。部署表和网络路由表组合后可在本地确定取件及调用目标，前台无需逐次查询主控。

| 表或资源 | 关键字段 |
| --- | --- |
| 部署记录 | 项目、不可变部署 ID、产物摘要、运行时版本、放置模式、资源条件、选中节点、状态与失败原因。 |
| 调用表 `compute.v1` 和就绪状态 | 站点和函数绑定、现役部署 ID、单调递增的发布序号、已选执行节点和传输引用。就绪状态绑定部署 ID、节点 ID、执行进程实例和租约截止时间，续租用独立轻量更新。 |
| 链路目录 `tunnel-routing.v1` | 执行节点的 `tunnel_id`、目标标识和已应用对应转发配置的 Relay Gateway 候选。私网直达地址只发给获准且可达的调用方。 |
| 产物清单 | 包摘要、完整权威源和可取件范围。部署版本与包定位由同一受信描述关联。 |

调用表沿用配置清单的摘要、增量拉取和本地原子切换。Edge 同时校验发布描述、执行进程就绪租约、调用授权和网络路径。隧道目标还需要满足下述 Attachment 和转发配置条件，直达目标需要可用的授权路径。执行器重启后使用新的进程实例 ID，上一个进程的就绪状态不得恢复到新实例。就绪续租不推进部署发布序号，入口按部署版本报告已应用状态。瞬时队列和时延由 Edge 本地采样，执行器最后做资源准入。旧版本排空由发布序号和授权窗口控制。 [现有隧道路由编译](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/internal/apps/openflare/tunnel/routing.go#L36) · [计算发布设计](./edge-compute-design.md)

## 内网节点链路与时延目标

### 复用 Tunnel 的边界

当前 Relay、Connector 和执行器已实现专用隧道绑定。Relay 沿用现有 Gateway，通过管理协议接收 `compute_ingress` 服务与验证公钥。Connector 通过既有配置接收同一公钥，并由 `--compute-invoke-socket` 指定同机目标。执行器使用 `--tunnel-id` 和 `--tunnel-call-key` 绑定调用 socket。主控发放绑定、签发授权及入口发现远程部署仍需接入。

三处校验同一份 Ed25519 授权，覆盖隧道 ID、固定部署 ID、入口节点 ID 和 Unix 秒级过期时间。校验时剩余有效期至多 120 秒。一个计算隧道绑定一个执行目标，Connector 直接访问该 Unix socket。验证通过的请求沿 Noise Attachment 传输。Relay 和 Connector 各自最多并发缓冲 8 次调用，按实际字节将请求和结果限制为 1 MiB，读取请求体的期限为 2 秒。连接目标失败时可以在发送前选择其他已授权连接，开始 HTTP 转发后连接断开、超时或普通 `5xx` 均结束本次调用。

**常规 Tunnel 和计算共用 Relay Gateway 的通告端点及请求路径。** 现有 Gateway 直接监听 HTTP，Relay 心跳上报 `gateway_tls=false`。优先用已有反向代理为整个 Gateway 终止 TLS，明文后端只在本机可达，TLS 前置也遵守计算请求的缓冲和重试约束。控制面区分供 Edge 访问的 HTTPS 通告端点和 Relay 实际监听，避免心跳覆盖通告配置。Edge 按通告地址验证证书。已有经认证的加密私网也可承载同一个 Gateway，监听只对该网络开放。 [现有监听实现](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/gateway.rs#L182-L217) · [现有心跳](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/control.rs#L175-L189) · [网关目录编译](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/apps/openflare/tunnel/routing.go#L191-L210)

**Relay 到 Connector 首期使用现有 Noise 传输。** 主控只对计算目标授予 Noise Attachment。Relay 只在 Noise 上注册这类服务，也只把 Noise 地址交给 Gateway。当前 Relay 会在各启用的传输上注册同一个服务，WebSocket 的 TLS 配置为 `false`。计算切备只选择满足加密条件的其他 Relay 或已授权直连路径。 [Relay 服务注册](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/rathole_mgr.rs#L101-L153) · [各传输配置](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/rathole_mgr.rs#L259-L283)

**授权和目标按隧道确定。** 每个内网执行节点有独立的 `tunnel_id`。主控沿现有 Connector 配置下发内部目标绑定，匹配固定目标标识，同机使用回环地址，跨机器使用授权的内网地址并验证 TLS。计算分支只接受精确绑定，匹配失败即拒绝，保留已有 CIDR 校验。Edge 清理访客提供的内部标头。Relay 校验网关密钥后，在选择连接器或读取请求体前，本地验证调用方身份及其带期限的授权，范围覆盖隧道、部署和目标。执行器再次校验调用授权。注册、下载和调用各自授权。内网执行器默认归独立信任组，携带敏感数据或密钥的函数须由部署者明确授权。 [网关鉴权顺序](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/gateway.rs#L253-L289) · [现有目标规则生成](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/apps/openflare/tunnel/protocol_connector.go#L224-L247) · [现有 Connector 路由匹配](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/flared/src/ingress.rs#L107-L135)

**按能力和配置确认开放路径。** 主控只给支持计算转发约束的 Relay 和 Connector 授予计算 Attachment，只向获准 Edge 下发已验证且确认应用所需配置修订的路径。配置确认复用现有心跳。Connector 用 `AppliedRevision` 确认目标映射，Relay 增加按隧道确认已应用的转发策略修订。计算用途和策略随 Attachment 生效，缺少有效策略时计算路径不可用。旧 Relay 或 Connector 即使在线也不承接计算转发，已有普通隧道迁移时先撤销旧 Attachment 并确认旧连接已退出。执行器仍需另行取得部署就绪租约。 [现有心跳字段](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/openflare/protocol/tunnel.go#L81-L103) · [Connector 配置确认](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/openflare/protocol/tunnel.go#L164-L179)

**每一跳执行限额和切备规则。** Relay 与 Connector 当前都先 `collect()` 请求体。两处都要在读取前预留并发缓冲额度，用现有 `http_body_util::Limited` 限制实际读取的字节，额度持有到缓冲释放。复用 `Bytes` 转发，避免额外复制整份请求体。大输入走授权产物引用。计算调用只接收有界 HTTP，拒绝 Upgrade。在确认尚未发出执行请求时可以切换路径。请求可能已送达后，只有执行器认证并针对这次尝试明确回复未接受，入口才可以切备。普通 `5xx`、转发断链和超时不能证明未执行。 [Relay 转发](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/gateway.rs#L291-L316) · [Connector 转发](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/flared/src/ingress.rs#L340-L374) · [HTTP 有界请求体](https://docs.rs/http-body-util/0.1.3/http_body_util/struct.Limited.html) · [HTTP 重试语义](https://www.rfc-editor.org/rfc/rfc9110.html#section-9.2.2)

### 任意入口如何选择 Relay 和执行节点

1. **建立候选路径。** 一个有效 Attachment 即可接入。部署配置多个 Attachment 时，内网连接器沿用现有 `ha_relays` 的就近选择、故障域分散和先建后断。Edge 从满足计算转发条件且已接通执行器的 Relay 中选候选，经授权的私网直连也可参与选择。公网出口地址变化由连接器重连处理。要求全网可调用的部署在激活前检查每个授权入口的可达路径。
2. **测量完整链路。** 从入口通过指定 Relay 请求执行器的轻量探测端点，记录到达同一 runner 的验证结果、首响应耗时、丢失、超时和往返稳定性。普通业务请求补充上下行有效吞吐、执行器排队和计算时间。仅对活跃候选做低频探测并复用现有预算，避免每个 Edge 持续全量探测所有内网节点。只测 Relay 自身健康只能用于初筛。
3. **按预测完成时间路由。** 以固定部署和授权为硬条件，从有预算的路径中按 `链路基础耗时 + 请求传输 + 排队 + 计算 + 结果传输` 排序。交互时延门槛使用相同路径与请求大小档位的端到端实测分位数，各阶段数据用于定位瓶颈。样本少、过期或近期失败时降低置信度，在预算内探测或选择健康副本。内网上行主要影响结果返回，请求上传则受内网下行限制，分别计量。前台调用、探测和后台包下载使用独立限额。出现更好的路径时经过迟滞后切换，新调用使用新路径，已有调用留在原连接上。
4. **在每次调用设期限。** 预留网络、排队和执行预算。发出请求前发现预计超时，可以选另一个已授权的就绪副本。内网节点独占的同步部署在节点不可用时返回 `503`，调用超时返回 `504`。异步队列由调用模式预先明确。两条 Relay 可以容忍中继故障，内网断电、休眠和宽带掉线需另一个独立的执行节点承担。

实际时延目标由节点对而定。例如内网上行有效 `20 Mbit/s` 时，`10 MiB` 响应仅传输就约 `4.2 s`。短请求优先满足路由期限。大输入、长任务或大结果沿用 Asynq，入口提交业务调用 ID 和受限的输入引用，执行节点后台从可用源分块获取数据。任务和结果按业务调用 ID 关联，调度尝试可以有不同的任务 ID。外部写操作是否允许重试由函数的幂等语义决定。 [Asynq 投递保证](https://github.com/hibiken/asynq) · [现有网络质量设计](./network-quality-design.md) · [产物取件设计](./edge-artifact-cache-framework.md)

## 交付顺序与验收

1. **先打通指定内网节点。** 用两台不同区域的公网 Edge 调用一台 NAT 后的执行器，核查请求经实际 Tunnel 到达内网，Server 仅处理控制流量。验证通告的 HTTPS 及 Noise Attachment 实际承载流量。演练中断 Noise、Relay 或 Connector 版本不兼容、策略未应用、目标不匹配和授权过期。并发发送大小未知的慢请求，核对两处转发的缓冲上限。执行成功后中断回包，核对只执行一次，再验证出口 IP 变化与 Relay 切换。
2. **引入资源与部署表。** 以 Linux amd64 服务器和 ARM64 内网设备分别跑固定基准，记录测试耗时、得分和实际运行容量。验证固定配置不越界，活动快照和容量变化不会把重型任务投给弱 Edge。验证多个入口竞争同一节点时，本地并发和内存限额生效。
3. **再完善选路与异步。** 对代表性的公网 Edge 测两条 Relay 的端到端延迟、有效双向吞吐、丢包和 p95/p99。用内网上行拥塞、休眠、中继断开及大请求测试切备和错误范围，确认提交后断链不造成重复执行。上线门槛以每种部署的实测运行时间和链路预算设定。

控制台显示节点资源基准、放置不通过原因、期望和就绪副本、选用 Relay、请求传输时间、排队与执行时间。从同一个调用 ID 可以定位是部署准备、内网线路还是执行容量发生问题。
