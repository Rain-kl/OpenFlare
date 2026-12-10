# 边缘运行时与资源分发设计

OpenFlare 的数据面由 Edge、DNS、Compute 与 `openflared` 四类进程组成。控制面只下发配置、版本和授权；节点在内存快照上运行，按固定版本处理请求和部署资源。

## 组件职责

| 组件 | 入口与协议 | 运行职责 |
| --- | --- | --- |
| **OpenFlare Edge** | HTTP 默认 `127.0.0.1:8080`，可选 TLS；Mesh 初始 UDP `19943` | TLS 终结、站点匹配、WAF、PoW、认证、限流、缓存、Pages、反代与隧道入口 |
| **OpenFlare DNS** | UDP / TCP `:53`，hickory-server | 权威解析、ECS、RRL、快照热更新、网络质量加权选点 |
| **openflared** | 出站连接 Server 与接入 Edge | 注册连接器、心跳、Noise 会话、内网目标 CIDR 校验 |
| **OpenFlare Compute** | 仅 UDS HTTP | 部署准备、Wasmtime 调用、资源与就绪状态上报 |

Server 的 HTTP 默认端口是 `:3000`。`19944/TCP` 是控制台展示的 Noise 接入端口默认值，接入 Edge 的实际监听由隧道配置决定。

## Edge 请求管线

Edge 在 `handle_request` 中取当前内存快照并匹配站点：

1. 检查离线 TLS 过期状态，按站点策略执行 HTTP → HTTPS 跳转。
2. 检查请求体大小；超过上限返回 `413`。
3. 构造 WAF 上下文与 PoW API，执行 WAF 头预检和有界请求体检测。`openflare-security` 通过独立执行器运行 CRS 检测与 SCEF v2.1 风险评估。
4. WAF `Takeover` 可以直接签发 PoW 挑战；否则在站点认证后按 `pow_required` 决定是否挑战。
5. 执行并发与每 IP 限速、Basic Auth 和站点认证。
6. Pages 路由在本地命中时直接服务；未命中才进入上游选择。
7. 缓存由 Pingora cache hooks 与 OFC 块存储承担；源站错误页在响应 / 失败过滤器中替换正文并保留原始状态码。

![Edge 请求路径选择](../assets/images/design/edge-request-flow.svg)

安全检测的影子模式和主判定分开。主链路被拒绝时不会进入 Pages、缓存或上游阶段。

## 控制同步与冷启动

节点通过心跳 `POST /api/v1/agent/nodes/heartbeat` 获取配置清单，并在 WebSocket 连接后接收 `config_changed` 唤醒。启用 Redis 时唤醒事件跨控制面副本广播；断线后由心跳收敛。

Edge 的 `decode` 校验 SHA-256、契约版本 `4` 和声明能力。`commit` 先预检策略注册表，再把快照写入 `snapshot.previous.json` 与 `snapshot.json`，原子替换 `RwLock` 中的运行状态。冷启动依次尝试 current / previous 快照；HTTPS 私钥默认只在内存中，离线密钥是显式启用能力。

DNS 用 ETag 与版本号拉取权威快照，`ArcSwap` 原子替换解析状态；拉取失败继续使用本地缓存。Compute 的心跳携带 `configSyncVersion`，部署在 UDS `prepare` 阶段校验摘要和代次，编译并实例化成功后才加入可调度集合。

## 资源分发

Pages 与 Compute 共用一套权威资源源站和节点授权模型，但交付语义不同：

- Pages 使用 `.ofpd` 的索引页和 `64 KiB` 逻辑块。Edge 先查本机内存、`.ofc` 磁盘段和本地完整副本，再按预算查同区节点或权威源。
- Compute 使用完整、不可变的部署产物。执行器按摘要拉取、验证、编译并实例化，驻留版本由部署生命周期管理。
- OFC 作为 Edge 通用对象缓存，提供命名空间、版本、区间读、流式填充、提交与失效。Pages 和 Pingora HTTP 缓存共享物理容量，但预算分别核算。

![Wasm 部署与调用流程](../assets/images/design/compute-deploy-flow.svg)

控制面保存部署意图、现役版本和就绪副本。Edge 为每次请求固定部署 ID，再按本机 Unix socket 或接入 Edge 的 Noise 隧道选择路径。Compute 不提供公网直连监听。请求发出后发生断链或超时，直接结束本次调用，不重复执行函数。

## 内网接入

`openflared` 主动向 Server 注册并接收连接指令，随后向所属用户的接入 Edge 建立 Noise 会话。L7 请求由站点入口 Edge 经同用户 QUIC Mesh 转发到接入 Edge；L4 TCP/UDP 业务端口直接监听在接入 Edge。连接器在建立内网连接前对解析出的每个 IP 执行允许 / 阻断 CIDR 校验。

连接器的入站监听使用临时端口，Server 与接入 Edge 之间的控制面连接保持长连。节点移出目录、鉴权撤销或版本不匹配时，Mesh 与 Noise 会话会被关闭或拒绝。

## DNS 运行

DNS 节点在 `0.0.0.0:53` 同时监听 UDP 与 TCP。区外查询返回 `REFUSED`，区内查询按 SOA、NS 和记录集应答。ECS 从 EDNS 客户端子网提取，IPv4 掩码按 `/24`、IPv6 按 `/48` 计；没有 ECS 时按对等地址共享预算。RRL 使用每前缀令牌桶，超限直接拒绝。

解析引擎 `evaluate_and_select` 综合延迟、负载、地域权重和 p95 惩罚，并按 measured region → country → inferred → geo prior 四级回退。质量样本不足时不会把预测结果当作实测值。

## 可观测性

访问日志是业务流量的唯一真相源。Edge 缓冲访问明细并通过心跳上报，Server 统一聚合看板、Zone 统计和告警。节点指标、探测结果与 DNS 指标经 `logstore` 写入分析存储。

## 相关设计

- [系统架构](./architecture.md)
- [控制面架构设计](./control-plane-architecture-design.md)
- [OpenFlare Edge 架构设计](./pingora-edge-design.md)
- [边缘计算设计](./edge-compute-design.md)
- [边缘计算调度与接入设计](./edge-compute-placement-design.md)
- [Pages 与边缘计算资源按需分发设计](./edge-artifact-cache-design.md)
- [OFC 通用与分布式缓存设计](./edge-artifact-cache-framework.md)
