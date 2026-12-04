# OpenFlare 边缘计算设计

用户在主控导入编译好的 Wasm HTTP 应用，选择运行位置并发布。域名接入 OpenFlare 后，任一获准的公网 Edge 都可将请求送到现役版本。控制台参照 Workers 的概览、部署、指标和域名操作，沿用 OpenFlare 的站点、节点与 Pages 发布交互。应用市场在后续接入同一部署入口。

## 组件职责

| 组件 | 职责 |
| --- | --- |
| Master | 管理项目、部署产物、域名绑定和副本分配。同步现役版本、可达实例及运行指标。 |
| Edge | 接入、TLS、站点规则、WAF、限流和 HTTP 缓存。根据本地快照和链路观测选择同版本的执行路径。 |
| Compute | 独立的 `openflare-compute` 进程和 Cargo 包。拉取、验证和准备分配给本机的部署。由 Wasmtime 执行 WASI HTTP 0.2 Component，上报资源和就绪状态。 |
| Relay | 复用已有 Relay Gateway 与 Rathole Noise 传输为需要兜底的内网 Compute 提供可达性。Compute 直接与 Relay 建立 Noise 会话，不经由常规 `openflared` Tunnel。 |

Compute 负责 HTTP 应用托管。应用自行决定怎么处理业务请求、排队、重试、返回结果和持久化数据。独立包复用独立 Compute 心跳与中继协商协议，内网节点只需运行 `openflare-compute`。同机模式支持两种方式：由 `openflare-compute` 上报同机 Unix socket 供主机指纹一致的 Edge 自动调用，或由 Edge Agent 管理本机的 Compute。纯代理 Edge 的构建和安装无需 Wasmtime。 [本机构建](../deployment/openflare-edge.md#本地验证边缘函数执行器) · [内网部署](../guide/automation.md#让内网计算节点准备部署)

应用、执行节点以及接收计算路由的 Edge 使用同一所属用户。不同区域的同用户 Edge 可通过已验证的 Mesh 路径转发。固定执行节点、自动放置、包下载许可和路由发布均核对归属。

## 用户请求路线

```mermaid
flowchart LR
    User[客户端] --> DNS[DNS]
    DNS --> Edge[公网 Edge]
    Edge --> Rules[TLS / 站点匹配 / WAF / 限流]
    Rules --> Pages[Pages 路由]
    Rules --> Version[Compute 现役版本]
    Pages --> OFPD[OFPD 寻址]
    OFPD --> OFC[本机 OFC / 近邻 Edge / 权威源]
    Version --> Cache[站点启用时查询版本化 HTTP 缓存]
    Cache -->|未命中或旁路| Access[统一服务访问]
    Access -->|优先级1 Unix socket| Local[同机 Compute]
    Access -->|优先级2 直连 HTTP/HTTPS| Direct[公网/私网 Compute]
    Access -->|优先级3 中继穿透| Relay
    Relay -->|Noise 会话| Private[内网 Compute]
```

站点绑定逻辑服务 ID。Edge 从本地快照确定现役部署，再从该部署的就绪实例中选择路径。路径取决于实例可达性、近期首字节延迟、在途负载及链路质量。Master 负责分配和授权，从用户的逐请求链路移除。发送前连接失败可以选择同版本的备用路径。请求一旦送出，超时或断链直接结束本次转发。应用正常返回的 HTTP 状态码透传。

统一服务访问层复用 Pingora 上游机制。每条路径都定位到确定的部署和实例。接入本机 Edge 的 Compute 可以由远端入口经 Edge 互联转发。Edge 互联负责 QUIC 会话、节点认证、链路图与路径校验。Compute 在这层之上定义调用协议，校验部署权限和执行器的就绪状态。Tunnel 沿用 Relay 和 Noise 链路，转发授权针对服务和版本。 [计算放置与内网链路](./edge-compute-placement-design.md)

同机 socket、认证 HTTPS 直连和内网 Tunnel 共用现役版本和副本目录。Edge 认证直连节点的 TLS 证书，Compute 校验绑定目标节点、部署和有效期的授权。直连证书可以由 Edge 信任的公共或私有 CA 签发。主控为同时接入直连与 Tunnel 的副本发布两类路径，Edge 在远端路径间复用探测、选择与发送前切备。 [配置直连](../guide/automation.md#接入可直连的计算节点)

现役部署与就绪实例分开同步。站点显式开启缓存后，Edge 使用完整 URI、站点、现役部署、发布序号和 `Vary` 查询缓存。只保存应用明确标为公开且有效期为正的响应。当前版本存在新鲜命中时，执行器下线期间仍可响应。 [HTTP 缓存设计](./edge-cache-design.md)

## 部署与发布

控制面由 Compute 模块维护部署目标、准备修订和副本就绪租约。Edge 与独立 Compute 心跳都在保存节点状态后调用同一调度入口。发布模块从同一数据库快照读取站点绑定、节点资格和 Compute 部署状态。仅支持主区域语义的 Edge 接收主区域目标及该版本的就绪副本。支持滚动发布的 Edge 按区域接收目标，以及该区域内仍可服务的副本及其实际版本。 [控制面迁移计划](./control-plane-architecture-migration-plan.md#阶段-1--迁移站点到-compute-的完整链路)

部署接口接受上传的 `.wasm`、公网 HTTPS 直链或 GitHub Release 资产。三种入口共用文件摄取和校验。原始 Wasm 封装成部署 ZIP，已有 ZIP 可直接导入。部署记录保存来源和产物摘要，发布和回滚读取已经保存的不可变产物。 [部署接口](../guide/automation.md#6-准备和激活边缘函数部署)

部署 ZIP 由 `openflare.json` 和一个 `handler.wasm` 组成。清单固定运行时 `wasi-http@0.2`，记录组件入口、字节数和 SHA-256。现有 ZIP 和组件上限各为 `8 MiB`。节点先校验再编译和准备。已驻留的 Wasm 是执行器资源，生命周期由部署分配管理。 [打包与上传](../guide/automation.md#5-生成边缘函数部署包)

1. **准备。** 指定节点或按 CoreMark、核心数、内存、磁盘、线路组与运行时筛选。Master 事务预留所需副本。Compute 拉取产物、编译并验证实例化，然后续租就绪状态。
2. **发布。** 达到就绪门槛后更新现役指针及发布序号。Edge 为每个进入的数据请求固定版本。新版本准备失败时，当前版本继续接收流量。
3. **回滚。** 从部署历史选择目标版本。有可用实例即可切换，需重新准备时沿用发布流程。正在执行的请求保留原版本。首期生产流量指向单一现役版本。

控制台的「边缘计算」提供应用列表，以及概览、部署、域名和指标四个标签页。概览显示现役版本、域名数、就绪副本和节点资源。部署页支持三种导入来源、指定节点或按资源放置，以及准备和发布历史版本。域名页沿用站点绑定。指标页可按部署版本、执行节点和时间筛选 Wasmtime 执行数据，包括执行次数、运行时失败、取消、平均 CPU 时间与平均执行耗时。CPU 时间累加 Wasm 执行 Future 每次轮询的线程 CPU 时间，耗时则包含执行等待。执行器按部署聚合，随节点心跳批量上报。Edge 流量区继续显示绑定域名的请求数、响应流量和 HTTP 状态码，缓存命中只计入 Edge 流量。

## 运行资源与隔离

Compute 在权限为 `0700` 的目录提供独立的控制和调用 Unix socket。执行进程复用 Wasmtime Engine 及已编译的组件，每次请求创建独立 Store。当前默认并发为 `4`，最多同时驻留四个版本，请求和响应各限 `1 MiB`。请求体和响应体分块流过 Edge、Tunnel 与执行器。执行器从收到请求到完成响应流的期限为 `1` 秒。发送响应头后如果执行中断，响应流以错误结束。Wasm 指令和执行时间由 fuel 与 epoch 约束，进程总量由部署环境限制。执行器首版关闭宿主文件系统映射和应用 HTTP 出站。 [Wasmtime 实例化](https://docs.wasmtime.dev/examples-fast-instantiation.html) · [Linux cgroup](https://docs.kernel.org/admin-guide/cgroup-v2.html)

## 开发主线与验收

| 主线 | 实施任务 | 验收 |
| --- | --- | --- |
| 公网 Edge 互联及寻路 | 管理连接额度、探测和双端确认图谱。复用已确认路径和延迟观测。服务访问统一本机、认证直连与 Tunnel。 | 入口在首选路径失效时切往同版本可达路径。断链后的取块回到备用节点或权威源。 |
| OFC 与 OFPD | 完成带版本校验的批量缺页、冷热准入、预热和扩散。按站点接入 Pingora 公共 HTTP 缓存。 | 冷读不等待整包，重复缺页合并回源。在低额度节点上比较首字节、尾延迟和回源字节。 |
| Wasmtime 应用托管 | 支持独立包、三个产物来源、节点条件与副本、版本管理、域名和指标。 | 从不同公网 Edge 访问同机、公网和内网实例，发布第二版后回滚，并在控制台确认版本、节点和请求指标。 |
