# 边缘计算与云函数设计

## 技术决策

本方案在现有 OpenFlare 仓库内增加函数部署和路由绑定。**函数执行使用独立的可选执行器，默认版 `openflare-edge` 继续承担 TLS、WAF、认证、限流和请求转发。** 所有启用计算路由的 Edge 都能调用执行器，只有明确启用执行的节点才安装运行时和下载函数产物。512 MiB 级节点按纯转发配置交付。

函数执行器与 Pages 共用区域节点发现、私网取件和磁盘配额。执行器优先从同区资源节点取齐已分配版本，再验证完整产物并加载。函数调用按运行时就绪状态路由，保留已就绪版本的固定和排空规则。 [区域取件与 OFC 设计](./ofpd-ofc-design.md#复用到边缘计算) · [缓存框架与一致性](./edge-artifact-cache-framework.md)

执行位置可由管理员指定，或按 CPU 基准、核心数、资源额度和运行时条件匹配。内网执行节点通过现有反向隧道主动出站接入。 [异构调度与内网节点设计](./edge-compute-placement-design.md)

实现选型和原型验收见 [边缘计算与产物分发实现评审](./edge-implementation-review.md)。

| 决策 | 选型 |
| --- | --- |
| 原生函数运行时 | Wasmtime + WASI 0.2 HTTP Component Model。首期采用标准 `wasi:http/proxy` 世界，固定受支持的接口版本和导入清单。 |
| 运行位置 | 首期支持指定执行节点，包括通过反向隧道接入的内网节点。再按资源条件匹配和端到端链路优化调度，部分 Edge 可按需同机运行。 |
| 用户产物 | OpenFlare 专有部署包采用 ZIP 加版本化清单。Wasm Component、Workers 风格 JS bundle 或 OCI 镜像引用使用各自已有的标准。 |
| Workers 迁移 | 当前选型保留 HTTP 函数的开发与发布模式。需要直接复用现有 JS/TS Worker 时，在专用执行节点接入上游 `workerd`，按应用验证兼容性。 |
| 云函数 | HTTP、定时、异步共用项目、不可变版本和执行器。先交付 HTTP，定时和异步接现有 Asynq。需要标准 Node.js、Python 或原生库的函数可走 OCI 或已有 HTTP 服务。 |

## 运行时选型

| 方案 | 适用条件与代价 | 结论 |
| --- | --- | --- |
| **Wasmtime + WASI HTTP** | Rust 可直接嵌入，支持标准 HTTP Component、执行中断和实例资源限制。可在指定节点编译 Wasm，预编译后也可使用省去编译器的执行构建。需要实现出站授权和资源调度。 | 原生主线，首期跑在独立执行器。WASI 0.2 仍有广泛支持，0.3 的异步接口另行评估。 [WASI 0.2](https://wasi.dev/releases/wasi-p2) · [Wasmtime HTTP 实现](https://docs.wasmtime.dev/api/wasmtime_wasi_http/p2/index.html) · [Wasmtime 预编译](https://docs.wasmtime.dev/examples-pre-compiling-wasm.html) |
| **Cloudflare `workerd`** | 适合直接复用 `fetch(request, env, ctx)` 和受支持的 Web API。Cloudflare 托管服务的绑定、存储、调度及兼容行为需逐项验证。Linux 上游预构建版要求 glibc 2.35+、特定 CPU 指令，分发与现有静态 musl Edge 分开。上游明确要求为不可信脚本配置额外的隔离环境。 | 独立的兼容执行后端。若首批应用以迁移 JS/TS Worker 为主，先验证其可运行范围。 [workerd README](https://github.com/cloudflare/workerd) · [Cloudflare Fetch Handler](https://developers.cloudflare.com/workers/runtime-apis/handlers/fetch/) · [Node.js API 支持](https://developers.cloudflare.com/workers/runtime-apis/nodejs/) |
| **Spin** | 提供组件开发、构建和运行工具。适合从现有模板生成样例，核对最终 Component 的 HTTP 世界及导入；依赖 Spin 专用 API 的应用需要适配。将 Spin 运行时直接纳入生产会增加一套应用配置与资源绑定。 | 复用开发工具和样例，OpenFlare 继续负责生产发布。 [Spin 项目](https://github.com/spinframework/spin) |
| **Pulley / 其他轻量 Wasm 引擎** | Pulley 仍需生成 Wasmtime 字节码，解释执行增加 CPU 成本。采用 Wasmi 或 wazero 前，需要证明当前版本能直接承载所选 HTTP Component 契约，计算整个宿主适配的成本。 | 后续作为体积或平台兼容性对照。首期用转发解决弱节点资源问题。 [Pulley 官方说明](https://docs.wasmtime.dev/examples-pulley.html) · [Wasmi](https://github.com/wasmi-labs/wasmi) · [wazero](https://wazero.io/) |
| **OCI 容器 / 现有 HTTP 服务** | 能复用常规框架、依赖和运行环境。运行成本取决于镜像、进程和预热规模。使用固定摘要的 OCI 镜像，交给已有容器平台执行。 | 通用云函数扩展。已有 HTTP 服务可直接作为当前的私网上游，新增容器函数可参照 Functions Framework 的 HTTP 约定。 [OCI Image Specification](https://github.com/opencontainers/image-spec) · [Functions Framework](https://github.com/GoogleCloudPlatform/functions-framework) |

首期以 Rust 作为 Component 示例语言。项目的 Go 控制面继续使用标准 Go。函数侧的 TinyGo 接入以导出的 HTTP 世界和依赖实测为准，标准 Go 的 `GOOS=wasip1` 产物无法直接作为所选的 HTTP Component 上传。JS 转 Component 可单独评估，Cloudflare 代码迁移以 `workerd` 验证结果为准。 [Rust `wasm32-wasip2`](https://doc.rust-lang.org/rustc/platform-support/wasm32-wasip2.html) · [Go WASI](https://go.dev/wiki/WebAssembly#wasi-gooswasip1-port) · [TinyGo WASI](https://tinygo.org/docs/guides/webassembly/wasi/) · [ComponentizeJS](https://github.com/bytecodealliance/ComponentizeJS)

Cloudflare 兼容验收以实际脚本为样本。先验证只依赖 `Request`、`Response` 和基础 `fetch` 的 HTTP Worker，再列出每个应用的 `compatibility_date`、Node API 和服务绑定依赖。KV、D1、R2、Durable Objects、Cron 等需要各自的语义和运行条件，首期契约从 HTTP 开始。

独立执行器直接复用 Wasmtime 的 Component API、`wasmtime-wasi` 和 `wasmtime-wasi-http` 的 P2 宿主实现。锁定同一受支持 Wasmtime 发行线的补丁版本、构建特性和 WIT 版本。CI 可用 `wasm-tools validate` 和 `wasm-tools component wit` 检查结构与导入导出，部署就绪还需通过执行器实际链接和调用探测。默认 `openflare-edge` 的构建矩阵继续验证 Wasmtime 未进入依赖树。 [Wasmtime P2 宿主](https://docs.wasmtime.dev/api/wasmtime_wasi_http/p2/index.html) · [wasm-tools](https://github.com/bytecodealliance/wasm-tools#included-tools)

## 组件职责与请求路径

```mermaid
flowchart LR
    CI[开发机或现有 CI] -->|上传预构建包| Server[OpenFlare Server]
    Server -.->|路由和部署版本| Edge[OpenFlare Edge]
    Server -.->|按节点授权发放函数包| Managed[计算节点上的 OpenFlare Edge]
    Managed -.->|已验证产物| Runner[可选函数执行器]
    User[客户端] --> Edge
    Edge -->|普通请求| Origin[源站或 Pages]
    Edge -->|命中函数路由| Runner
```

| 部位 | 复用的能力与新增职责 |
| --- | --- |
| Go Server | 在 `internal/apps/openflare/` 新增计算业务域，沿用 `apps → repository → model`。负责项目、部署记录、路由绑定、节点分配、发布和回滚。归档沿用文件摄取、授权下载和存储后端。 |
| Pingora Edge | 复用站点匹配、现有 Agent 长连接和 `config_sync v1`。只在命中计算绑定时调用执行器，传递不可变部署 ID。默认制品的依赖树不引入 Wasmtime、V8 或 OCI 运行时。 |
| 执行器 | 在 `edge/` 现有 Cargo 包下增加可选的独立二进制目标，依赖由 feature 控制。执行节点上的现有 Agent 负责产物同步和状态上报；执行器只读取授权产物并报告就绪。首期使用私网 HTTPS 和节点身份认证，同机部署可使用本地套接字。 |
| 控制台和 CLI | 复用 Next.js 控制台及现有 `openflare` CLI。函数项目沿用 Pages 的候选版本、激活、历史和回滚交互。CI 使用上游工具编译后打包，再调用 OpenFlare 上传。 |

复用当前 `edge-v*` 发布流水线，分别构建 amd64 和 arm64 执行器附件。默认安装、自动更新和基础 Docker 镜像仍选择代理制品。管理员在指定节点安装并启用执行器后，Agent 上报运行时版本和可用状态。Docker 部署可按同样边界提供可选执行器镜像。 [Edge 发布流程](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/.github/workflows/build-release-openflare-edge.yml) · [Edge 部署](../deployment/openflare-edge.md)

计算路由在站点认证、WAF、PoW、限流和基础认证之后处理。首期按站点、路径前缀和 HTTP 方法绑定，保留内置路径并拒绝和 Pages API 冲突的绑定。有界 HTTP 请求与响应保持现有防护链已读取的请求体。 [现有请求处理](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/edge/src/proxy/request.rs) · [Pages 架构](./pages-design.md)

已实现的同机调用沿用 Pingora 的 TLS、WAF、访问认证和限流，使用 Unix socket 交付请求。入口在发送前固定部署 ID，清理外部提供的调用标头和站点认证凭据。函数的正常 HTTP 状态码原样转发。发送后发生错误时，该次请求不自动重试。 [Pingora Unix socket 上游](https://github.com/cloudflare/pingora/blob/0.9.1/pingora-core/src/upstreams/peer.rs) · [站点绑定](../guide/automation.md#将站点绑定到计算项目)

共享缓存接入后，符合共享条件的计算路由可在公网 Edge 启用 Pingora HTTP 缓存。缓存查找在检查执行器是否就绪之前进行，键包含部署版本。命中时 Edge 直接响应，未命中或不可共享的请求才调用执行器。身份个性化的响应和有副作用的调用旁路共享缓存。执行器离线时，新鲜命中继续服务。路由允许故障时使用陈旧响应的，按其有效窗口处理。

客户端只访问站点域名。Edge 使用独立的调用连接池，清理客户端提供的内部调用标头，再传入已固定的部署 ID、剩余期限及调用 ID。执行器校验调用方、部署和期限，调用凭据与注册和下载权限分开。入口、Relay、Connector 和执行器按实际读取的字节执行请求与响应上限，并限制并发缓冲总量。无可用执行器、未就绪或队列满返回 `503`，超时返回 `504`，宿主调用失败或函数异常返回 `502`。函数正常生成的状态码原样返回。

**计算调用单独关闭自动重试和重定向。** Edge 复用已锁定的 `reqwest`，使用 `retry::never()` 和 `redirect::Policy::none()`。只有确认请求尚未发出，或收到执行器在准入时明确拒绝该次尝试的内部结果，才允许切备。该结果需认证并绑定调用 ID、尝试及目标实例，由执行器宿主生成，与函数的 HTTP 响应分开。普通 `5xx`、转发断链或响应超时无法确认执行状态，入口返回失败及调用 ID 并结束该次同步调用。异步入队由路由或调用方在提交前明确选择。转发各跳采用相同的重试边界，期限覆盖连接、排队、读取和结果返回。 [reqwest 重试设置](https://docs.rs/reqwest/0.12.28/reqwest/struct.ClientBuilder.html#method.retry) · [禁用重试](https://docs.rs/reqwest/0.12.28/reqwest/retry/fn.never.html) · [HTTP 重试语义](https://www.rfc-editor.org/rfc/rfc9110.html#section-9.2.2) · [内网隧道转发](./edge-compute-placement-design.md#复用-tunnel-的边界)

## OpenFlare 函数部署包

首期每包包含 `openflare.json` 和一个 Wasm Component。清单记录格式版本、运行时、入口文件及其中各个产物的大小和 SHA-256。部署 ID、归属、路由、节点分配、密钥和调用策略由控制面分别管理。后续可在同一清单版本体系中增加 JS ESM bundle 或带 digest 的 OCI 引用，执行器各自消费对应产物。

```json
{
  "schema_version": 1,
  "runtime": "wasi-http@0.2",
  "entry": "handler.wasm",
  "files": {
    "handler.wasm": {
      "size": 12345,
      "sha256": "<64 位十六进制摘要>"
    }
  }
}
```

构建在开发机或现有 CI 完成。Server 校验归档边界、文件名、压缩及解压大小、摘要和运行时，再通过 `upload.Ingest` 的 `PolicyCreate` 创建私有产物和不可变部署记录。本机执行器按授权的 ZIP 摘要读取并校验部署包，编译 Component 并实例化成功后才开放调用 socket。计算节点自动取件后，将使用有界的临时空间暂存 ZIP，加载完成后回收。 [Pages 摄取实现](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/internal/apps/openflare/pages/helpers.go) · [归档检查](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/internal/openflare/pagesarchive/inspect.go)

现有 `openflare` CLI 提供离线打包和检查。输出 ZIP 根目录仅包含 `openflare.json` 和一个 `.wasm` 文件，整个 ZIP 与解压后的组件各限 `8 MiB`。CLI 复用函数包解析器验证清单、成员字节数、Component 格式头和 SHA-256。部署就绪由执行器实际加载并探测确认。 [CLI 打包命令](../guide/automation.md#5-生成边缘函数部署包)

原始 Wasm 是主产物。指定执行节点在发布准备阶段限量编译和验证，调用时复用已编译 Component。若实测需要 AOT，平台受信构建端生成并签发 `.cwasm`，绑定原始 Wasm 摘要、AOT 文件摘要、目标架构与 CPU 特征、Wasmtime 版本及引擎配置。加载端在调用反序列化前检查来源和兼容性。内容摘要提供完整性，构建来源通过受信签名验证。用户上传物只走 Wasm 验证路径。AOT 的原生代码映射仍须在实际服务沙箱和目标 Linux 制品下验证。 [Wasmtime 预编译](https://docs.wasmtime.dev/examples-pre-compiling-wasm.html) · [Component 反序列化安全约束](https://docs.wasmtime.dev/api/wasmtime/component/struct.Component.html#method.deserialize)

## 配置同步与发布

首版控制面提供项目、不可变部署和准备记录。管理员上传私有部署包并指定现有 Edge 节点。启用执行器的节点从 `compute.v1` 接收候选及现役分配。Agent 领取尝试编号后将有界的部署 ZIP 交给独立执行器，按部署 ID 和摘要检查已加载版本并上报就绪。候选版本准备期间继续为现役版本续租。主控检查当前准备意图及就绪租约后更新现役指针。站点快照仅绑定项目 ID，入口按最后应用的现役分配及有效租约选取本机版本。调用授权从就绪上报开始计时，最多保留 `25 秒`，低于主控 `30 秒` 的租约窗口。 [发布接口与操作顺序](../guide/automation.md#6-准备和激活边缘函数部署)

`sites.v1` 继续下发共享站点快照。计算采用独立的 `compute.v1` 清单资源，通过现有 Agent 下发基于站点 ID 的绑定、节点对应的模式及部署版本。纯转发节点只收到路由和执行位置。指定执行节点额外收到已分配产物的摘要和授权下载引用，二进制文件走单独的流式接口。保留现有站点快照和配置应用状态，在节点遥测中增加计算代理能力、本机执行器能力和计算部署就绪状态。 [配置资源提供器](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/internal/apps/openflare/agent/config_sync.go) · [Edge 站点应用链路](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/edge/src/control/site_sync.rs)

控制面区分项目、部署和路由绑定。部署记录产物摘要、运行时和发布状态。绑定记录站点身份、匹配条件、现役部署和当前发布意图。节点就绪记录按部署和节点上报，控制面据此计算执行端点集合。一次发布或回滚先登记待激活部署及其修订号。准备任务只登记产物及执行器就绪结果。激活事务重新核对绑定当前的发布意图和就绪条件，再一并更新现役版本与发布序号。被更新意图取代的任务结果仍可复用，只有当前意图可切换现役。

1. **准备。** 上传后创建候选版本。计算节点拉取并校验，有限并行地编译、预加载和验证调用能力。失败时上报节点、部署和失败阶段，线上版本继续服务。
2. **激活。** 每个目标区域先达到配置的就绪门槛，再发布绑定与部署版本。Edge 在本地原子切换计算路由表，调用携带明确的部署 ID。执行器同时保有新旧版本，有界排空旧请求。节点只能在活跃站点与绑定所引用的身份匹配时启用；站点更新和函数失败各自记录。
3. **回滚。** 登记新的发布意图，将路由切回仍就绪的上一版本，切换时推进发布序号。若旧产物已回收，先重新准备。按活跃、回滚、预加载和在途引用判断回收资格。入口节点仍可能调用旧版本时，等应用确认或旧授权到期后再释放其运行资源。
4. **撤销。** 移除绑定或执行授权以发布明确的空配置或移除记录表达。配置提供器暂时失败或清单缺项时保留上次可用配置。对必须快速失效的调用授权使用有有效期的授权及可达时主动撤销，失联时的生效上限由有效期决定。

`compute.v1` 独立于站点快照，旧 Edge 也可能继续接收同一域名的请求。开通计算路由前，要核对所有能承接该域名的入口均支持计算协议，或先将旧节点移出入口。专用函数域名的默认上游配置为拒绝服务，同域名的计算子路径也要验证在旧节点或绑定未应用时不会落入能处理该路径的现有源站。这两项检查应成为激活条件，尤其是鉴权和写入类路径。

## 资源与隔离

`openflare-compute` 可用 `compute-executor` 构建特性单独生成。在权限为 `0700` 的目录内开放 `0600` Unix socket。版本管理模式用独立 socket 准备、查询和回收版本，调用按明确的部署 ID 固定已加载组件。默认最多驻留四个版本，串行编译候选版，现役版可以同时处理请求。各版本复用进程内的 Wasmtime Engine、导入链接器和 epoch 定时线程。每次请求创建独立的 Wasmtime Store，最多分配一个 `32 MiB` 线性内存。请求和响应各限 `1 MiB`，由 fuel、epoch 和宿主异步超时共同限制执行。并发默认 `4`，从读取请求体前占用一个槽，直到响应缓冲写入 Unix socket 或连接关闭。容量用完时立即返回 `503`。默认 Edge 构建的依赖树不包含 Wasmtime。 [本地构建与试跑](../deployment/openflare-edge.md#本地验证边缘函数执行器)

| 节点模式 | 磁盘与内存开销 | 部署条件 |
| --- | --- | --- |
| 关闭计算 | 现有代理路径与制品 | 站点没有计算绑定。 |
| 仅转发 | 路由条目、共享连接池和受限请求缓冲。函数包、编译产物和执行进程均留在计算节点。 | 小内存节点的默认模式。单节点部署也可复用已有的外部 HTTP 上游。 |
| 指定节点执行 | 可选执行器、该节点负责的函数产物及限定大小的内存缓存。可与入口 Edge 独立布点。 | 管理员显式分配，在 x86-64 和 ARM64 各自验收。启用前按实际空闲资源和业务负载压测。 |

执行器使用独立的 systemd 服务或容器、服务身份和 cgroup，明确限制 `MemoryMax`、CPU、进程数及磁盘预算。现有 `openflare-edge` 的 `MemoryDenyWriteExecute=true`、Agent 凭据、TLS 私钥和状态目录留在代理服务边界内。执行器用独立目录读取已验证的产物。受信任的团队代码先试点；开放不可信代码上传前，独立验收进程级隔离、网络策略和宿主资源保护，`workerd` 按上游要求使用适合的安全沙箱。 [现有 Edge 安装服务](https://github.com/Rain-kl/OpenFlare/blob/6fe3ad6edcabb7c49cab1239543a54bec745bae4/scripts/install-openflare-edge.sh) · [systemd 执行环境](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html) · [workerd 隔离说明](https://github.com/cloudflare/workerd#warning-workerd-is-not-a-hardened-sandbox)

一个执行器复用 Wasmtime Engine 和已编译组件，请求独立创建 Store 和实例。复用 Tokio 的有界队列、信号量及取消机制，按节点和函数设并发与等待上限。以 `StoreLimits` 限制实例资源，以 epoch 中断持续运行的 Wasm。前者的线性内存限制按单个线性内存计算，进程峰值还要涵盖多个内存、宿主分配、编译和 I/O 缓冲。执行器服务的 cgroup 提供进程总量边界。后台编译与前台调用使用各自的准入额度。 [Wasmtime Store 限制](https://docs.wasmtime.dev/api/wasmtime/struct.StoreLimitsBuilder.html) · [Tokio 信号量](https://docs.rs/tokio/latest/tokio/sync/struct.Semaphore.html)

宿主 I/O 使用可取消的异步实现，调用、发送及收取结果共用期限。epoch 和 fuel 约束 Wasm 执行，宿主调用需要独立的超时和取消。Fuel 计的是引擎执行单位，部署界面将其与实测 CPU 时间区分。磁盘预算涵盖活跃版本、回滚版本和临时导入空间，磁盘不足时保留活跃版本并拒收新候选。热路径只读取已加载产物。 [中断与宿主调用](https://docs.wasmtime.dev/api/wasmtime/struct.Config.html#interaction-with-blocking-host-calls)

首期默认关闭函数出站、宿主文件系统映射和进程环境继承。出站接口采用显式拒绝的宿主实现，拒绝未经批准的导入，处理器只拿到业务需要的请求数据。若开放管理员授权的上游绑定，通过 Wasmtime 的 HTTP 宿主挂钩检查目标、重定向和连接地址。入口认证 Cookie、Agent token 与调用认证材料留在宿主侧。函数密钥明文只在获准的执行器注入，发布描述与快照保存引用，日志仅保留脱敏元数据。日志记录调用 ID、部署、执行位置、时间、退出原因和资源使用，沿用现有指标和运行日志通道。 [WASI HTTP 宿主挂钩](https://docs.wasmtime.dev/api/wasmtime_wasi_http/trait.WasiHttpHooks.html) · [OpenFlare Edge 安全模型](./pingora-edge-design.md) · [边缘可观测性](./observability-design.md) · [WASI HTTP 世界](https://github.com/WebAssembly/wasi-http/blob/main/proxy.md)

## 交付顺序与验收

### Linux 运行时原型

2026 年 11 月 29 日，在同一台 arm64 宿主上，使用 `1 vCPU / 512 MiB` 的 Linux 容器验证 Wasmtime `51.0.0` 和 workerd `1.20261129.1`。容器以非特权用户运行，根文件系统只读，网络限于容器内回环。样例返回请求路径和查询参数，由同一 HTTP 连接顺序发送 200 个请求。冷启动计时从启动进程到首次正确响应，热态延迟包含本机 TCP、HTTP 及样例执行。

| 执行器 | 环境 | 二进制 | 首次响应 | 首次响应后 RSS | 200 次请求后的 RSS | 热态 p50 / p95 / p99 |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Wasmtime | Linux arm64 容器 | 64.9 MiB | 78.2 ms | 29.4 MiB | 29.4 MiB | 0.050 / 0.070 / 0.142 ms |
| Wasmtime | arm64 宿主上的 Linux amd64 容器 | 65.8 MiB | 612.1 ms | 52.0 MiB | 52.0 MiB | 0.131 / 0.180 / 0.338 ms |
| workerd | Linux arm64 容器 | 151.4 MiB | 81.5 ms | 53.4 MiB | 55.4 MiB | 0.048 / 0.079 / 0.178 ms |

Wasmtime 样例由 Rust `1.95.0` 编译至 `wasm32-wasip2`，使用 `wasip2` `1.0.4` 导出 `wasi:http/proxy`。样例携带 Rust 标准库所用的 `wasi:cli/environment` 导入，运行 `wasmtime serve` 时需显式开启 `-S cli=y`。本次关闭编译磁盘缓存、环境继承与网络继承，限制线性内存为 `16 MiB`，Wasm 执行超时为 `1` 秒。实际执行器须按导入清单提供最小权限，校验发布包时覆盖标准库所引入的接口。

workerd 样例验证 `fetch`、`URL` 和 `Response`，兼容日期为 `2026-11-29`。表中两组原生 arm64 数据只用于选择原型方向，amd64 容器数据只验证二进制兼容。执行器发布仍需在原生 amd64 和代表性 Linux 节点测并发、HTTP 包体限制、实际隔离和 CoreMark 得分。生产迁移另用实际 Worker 核对服务绑定和 Node.js 依赖。 [Wasmtime 51.0.0 制品](https://github.com/bytecodealliance/wasmtime/releases/tag/v51.0.0) · [workerd ARM64 制品](https://www.npmjs.com/package/@cloudflare/workerd-linux-arm64/v/1.20261129.1)

### 分阶段交付

| 阶段 | 交付内容 | 验收依据 |
| --- | --- | --- |
| 0. 运行时验证 | 在现有 Rust 工具链验证一个 Rust HTTP Component，采用独立进程和实际 systemd 或容器配置。另选一个真实 JS Worker 测 `workerd` 兼容性，为是否优先迁移 JS 提供依据。 | 记录两种 Linux 架构的执行器与安装包大小、空闲和负载 RSS、内存峰值、冷编译与热调用延迟、临时及稳定磁盘占用。保留原始 Edge 基线。 |
| 1. HTTP 远程执行 | 一个发布链路、一种本地可构建的 Wasm 产物、函数路由、按版本调用、回滚和状态可见。 | 512 MiB 级节点验证代理制品依赖、无函数产物写入、无执行器进程及同负载下的代理延迟。对比直连执行器与经 Edge 转发的 p50/p95/p99，并测队列满、超时、执行器退出时普通路由的延迟、错误率和可用性。 |
| 2. 区域或同机部署 | 多个指定节点，同一版本就绪后切换，视数据决定是否启用同机和 AOT。 | 在目标真实节点比较跨节点往返与同机开销。验证控制面断链、发布失败、更新并发、磁盘不足和回滚期间的版本一致性，资源不足的节点保持纯转发。 |
| 3. 云函数触发与兼容 | HTTP 发布稳定后，通过现有 Asynq 和 `internal/platform/bootstrap` 接定时和异步触发，再按业务需求接 `workerd` 或 OCI。 | 异步事件固化目标版本和业务调用 ID，按至少一次投递设计。队列去重用于降低重复调度，执行状态和结果按业务 ID 幂等更新。会写外部系统的任务必须提供幂等语义才能自动重试不明确的执行结果。 [Asynq 保证](https://github.com/hibiken/asynq) · [队列去重](https://github.com/hibiken/asynq/wiki/Unique-Tasks) |

第一轮资源设置可从每个执行器同时运行 2 个请求、单请求线性内存 16 MiB、请求及响应各 1 MiB、包体 8 MiB 起测。按样例和业务调整，线性内存包括于进程总预算。512 MiB 级节点的主要验收条件是无 Wasmtime/V8 依赖增量、无函数包落盘、无执行进程，以及与代理基线比较的实测结果。吞吐、内存和延迟门槛在第 0 阶段用现网代表机型、实际 WAF 和 TLS 配置、相同负载测出后确认。
