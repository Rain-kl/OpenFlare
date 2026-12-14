# 异构边缘计算调度与内网节点接入

Compute 的调度分为三层：Server 决定部署范围与副本数，Edge 在就绪副本中选择调用路径，执行器用本机资源做最终准入。控制面不承担用户请求的转发，内网节点只执行分配给它的部署。

## 运行拓扑

```mermaid
flowchart LR
    Client[客户端] --> Entry[公网 Edge]
    Server[OpenFlare Server] -.->|部署目标 / 授权 / 现役版本| Entry
    Server -.->|已分配部署| Compute[Compute 执行器]
    Compute -->|心跳 / 容量 / 就绪租约| Server
    Entry -->|本机 Unix socket| Local[同机 Compute]
    Entry -->|Noise 接入会话| Ingress[接入 Edge]
    Ingress --> Connector[openflared]
    Connector --> Private[内网 Compute]
```

Compute 的独立进程只暴露 UDS HTTP，没有公网 TCP 监听。同机 Edge 通过 Unix socket 调用；异机 Compute 主动向所属用户的接入 Edge 建立 Noise 会话，其他入口经 Edge Mesh 转发。两条路径共用同一现役部署和 Ed25519 调用授权。Compute 的公网直连已移除，全部外部调用必须经 Edge 接入，迁移步骤见 [Compute 部署指南](../deployment/openflare-compute.md)。

## 节点能力

Agent 上报 CPU 型号、核心数、架构、内存、磁盘容量和执行器资源上限。Linux 下以进程亲和性、有效 cpuset 和各层 `cpu.max` 的最小值估算 CPU 容量上限，并单独记录物理核心数、小数 CPU 配额和当前空闲程度。

执行器另报单线程 Wasm 基准分、有效 CPU 毫核、可分配内存、产物卷与临时卷余量、调用槽位和驻留版本槽位。样本超过有效期后不参与调度。基准件固定为 CoreMark v1.01、WASI SDK 34.0 与 `wasm32-wasip2`，使用已锁定的 Wasmtime 与 Cranelift；配置、架构或亲和性变化会使结果过期。

| 数据 | 用途 |
| --- | --- |
| 单线程基准分 | 对有最低单核性能要求的项目做准入 |
| 有效核心数与可分配 CPU | 约束运行并发 |
| 可分配内存 | 放置和本机请求准入，包含 Wasm 线性内存、运行时分配和 I/O 缓冲 |
| 产物卷与临时卷余量 | 判断部署包、编译产物和临时空间是否足够 |
| 架构、运行时、AOT 兼容标识、信任组 | 硬条件筛选 |

## 放置与准备

Server 按 Filter → Score → Reserve 顺序工作：

1. **Filter。** 用节点池 / 标签、运行时兼容、信任组、单核基准、核心数、内存与磁盘余量筛选候选。
2. **Score。** 按目标区域、故障域分散和资源余量排序。要求多个副本时优先跨故障域。
3. **Reserve。** 在持久化为候选版本预留版本槽和副本额度；任一必需副本无法预留时回滚整个准备事务。

指定节点模式只在所选集合中放置。节点离线或容量不足时留在原集合等待恢复。按条件匹配模式在当前合格节点中选择有限副本，准备事务锁定候选并复查版本槽。

每个副本保存准备修订、执行尝试、上报序号和就绪租约。预留有效期为 `2` 分钟，过期后停止下载和准备上报。执行器按摘要拉取产物、编译并验证实例化，成功后写入新的就绪租约；执行器重启产生新的进程实例 ID，旧租约不能恢复。达到 `min_ready` 后允许激活，默认要求全部副本就绪。

## 同步的部署信息

控制面保存完整部署意图和放置结果，Edge 只同步授权范围内的精简部署表。资源包、内网地址、CPU 跑分详情与注册凭据不广播给所有节点。

| 信息 | 内容 |
| --- | --- |
| 部署记录 | 项目、不可变部署 ID、产物摘要、运行时版本、放置模式、资源条件、选中节点与状态 |
| 调用表 `compute.v1` | 站点绑定、现役部署 ID、发布序号、已选执行节点和传输引用 |
| 就绪状态 | 部署 ID、节点 ID、执行进程实例和租约截止时间 |
| 链路目录 `tunnel-routing.v1` | 执行节点的隧道 ID、目标标识和获准的接入路径 |

调用表沿用配置清单的摘要、增量拉取和本地原子切换。Edge 校验发布描述、执行器就绪租约、调用授权和网络路径后才选择目标。执行器重启或租约过期会立即移除旧实例。

## 调用路径与准入

Edge 对每次请求固定现役部署和候选顺序，只使用尚未到期的授权：

- **本机 Unix socket。** 主机指纹一致的同机 Edge 直接调用 UDS。
- **Noise 隧道。** 入口 Edge 经同用户 Mesh 到达接入 Edge，再由 Noise Attachment 转发到 `openflared` 和本机执行器。

当前版本存在新鲜 HTTP 缓存命中时，可以由缓存直接响应，无需调用执行器。未命中缓存时进入统一服务访问层，按部署版本、链路观测和执行器容量选择路径。

执行器收到请求后取得本机运行槽位。容量样本只用于排序，实际准入以收到请求时的本机余量为准；槽位耗尽返回 `503`。CPU 与内存过量由独立执行器 cgroup 和 Wasmtime 限制隔断。

## 路径观测

Edge 与 Compute 的真实调用结果汇总到 `of_compute_path_observations`，用于路径排序和故障诊断。诊断状态包括 `no_candidate_paths`、`connection_failed`、`auth_failed` 和 `executor_not_ready`。

路径切换只发生在请求发出之前。DNS、TCP 或 TLS 失败可以尝试下一条授权路径；连接建立失败后重新选择目标。请求一旦送出，断链、超时或普通 `5xx` 都结束本次调用，避免重复执行。

活跃路径可以使用低频轻量探测确认目标部署仍驻留。探测不调用用户函数，结果单独统计；真实调用样本优先用于排序。就绪探测授权只随本机 Unix socket 路径签发；Noise 隧道与 Edge Mesh 路径的就绪状态由附件会话和对端租约反映，不额外签发探测授权。调用授权与探测授权相互独立，路径发现只复用已加载的候选调用密钥。

## 相关设计

- [系统架构](./architecture.md)
- [控制面架构设计](./control-plane-architecture-design.md)
- [边缘运行时与资源分发设计](./edge-runtime-design.md)
- [边缘计算设计](./edge-compute-design.md)
- [内网穿透隧道设计](./tunnel-design.md)
- [网络情报与链路质量感知架构](./network-quality-design.md)
