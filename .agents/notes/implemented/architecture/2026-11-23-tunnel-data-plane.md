# Agent Note: Tunnel 数据面：Rathole 内嵌与 Edge 单端口接入

Status: implemented

## Problem

旧隧道子系统是 Go 包装的 FRP（`frps` / `frpc`），独立进程、独立配置格式、独立节点类型。它带来三个问题：控制面要维护 `tunnel_relay` / `tunnel_client` 两类节点与整套 FRP 表；数据面多一个进程，故障域与 Edge 不同；FRP 的鉴权与 CIDR 策略无法复用 Edge 已有的节点令牌与证书体系。

## Decision

### 清空重来，不做 FRP 兼容

删除 `cmd/relay`、`cmd/flared`、`internal/edge/{common,relay,flared}`、`pkg/wsclient`、`internal/apps/openflare/{flared,relay}` 与旧 FRP 表结构，重新设计 6 张规范化表（`w_tunnel_relay_pools`、`w_tunnel_relays`、`w_tunnels`、`w_tunnel_connectors`、`w_tunnel_attachments`、`w_tunnel_services`），迁移内清理 `w_nodes` 中的 `tunnel_relay` / `tunnel_client` 行，避免存量实例升级后留下孤儿行破坏启动或路由。

### Rust 内嵌 rathole

`components/tunnel/` 是独立 Cargo workspace（`common`、`relay`、`flared`），以库 crate + `hot-reload` watcher 的方式进程内嵌入 `rathole`。三个踩过的坑写在实现里：

- **配置热更新必须原地重写**。`rathole::config_watcher` 监听被跟踪 TOML 文件的 inode 上的 `notify::EventKind::Modify(_)`；原子 temp+rename 会换 inode 并让 inotify watch 失效。运行时更新因此必须在 `0600` 下截断并原地重写同一文件（`write_file_in_place_0600`）。
- **IPv4-mapped IPv6 绕过 CIDR**。`cidr::check_ip` 必须先 `to_canonical()` 解映射，再判 `allowed_cidrs` / `blocked_cidrs`，否则 `::ffff:169.254.169.254` 可以绕过 SSRF 黑名单。
- **身份复用与 systemd 就绪**。`RelayIdentity` / `ConnectorIdentity` 持久化 `source_token_sha256`，token 未轮换时 `--token-file` 重启或双槽 exec 不重复调 `/api/v1/relay/register`。`Type=notify` 配 `notify_systemd_ready()`（`READY=1` 走 `NOTIFY_SOCKET`）与 `SIGTERM` 处理。

### Edge 单端口接入

Edge 用现有 Agent 配置同步开启单个 TCP Noise 接入端口（新建 Pingora Edge 默认 `19944/TCP`）。`openflare-relay` 直接持有该公网 `0.0.0.0:{port}` 监听并按连接异步终止 `Noise_NK_25519_ChaChaPoly_BLAKE2s`（并发握手信号量上限 128，握手与首帧超时各 5 秒），再将合法的 `rathole` `Hello` 连接转发至本机回环 TCP `rathole` 实例（`relay-tcp.toml`，`transport.type = "tcp"`，`openflare-relay` 不再启用 `rathole` 的 `noise` feature）。

该单端口以首 4 字节显式区分探测与隧道流量：`OFPB` 返回 `OFOK` 作为一等公民探测（经 `tunnel-ingress-probe-v1` / `probe_supported` 能力协商启用，未声明该能力的旧 Edge 自动回退旧握手探测以保持滚动升级兼容）；旧客户端握手后 0 字节正常断开也按 `legacy_probes` 静音处理。启动写入 `relay-tcp.toml` 时自动清理旧版 `relay-noise.toml`，切换不同端口失败时保留既有监听，握手与首帧读取均响应关闭信号；探测、扫描握手失败、非法首帧与过载拒绝分别记入 `NoiseIngressMetrics`，在 `TunnelIngress` 中每 5 分钟仅于增量非零时输出一条 `info!` 汇总（明细为 `debug!`，过载告警以单调时钟 `Instant` 限频 30 秒输出 `warn!`，转发时在 `debug!` 记录 `peer_addr` 与回环源端口对应关系），仅真正的监听绑定或本机后端连接故障记录 `error!`。Edge 本机就绪检查（`TunnelIngress`）校验 `RatholeRelayManager` 内部任务存活与 Linux 上 `rathole` 回环端口 `internal_addr` 监听状态，不再每隔 5 秒向本机端口发起回环 Noise 握手，`openflare-edge` 因此移除 `openflare-rathole-client` 依赖。

连接器完成真实 HTTP 探活后，主控才把该 Edge 发布为转发目标。同机请求走回环连接，其他入口复用已验证的 Mesh 链路。

Mesh 流在写业务字节前等待目标确认，因此接入失败可以重试备用路径；发送后交由客户端处理重试或重连。控制面核对区域与节点归属，只有验证成功的附着参与转发。

单端口同时承载 HTTP、WebSocket、TCP 与 UDP：`openflared` 的 TCP/UDP 会话使用同样的服务名、协议与令牌派生；显式配置的 TCP/UDP 服务保留原服务端口。HTTP/WS 转发可在已有流上启动，现有 Relay 监听与进程内字节流共用转发入口。

### 观测

节点详情分别使用 Edge 心跳确认监听状态、拓扑接口读取当前节点的有效租约。每条活跃、已验证、未过期的链路展示所属隧道、连接器、主备角色、探测 RTT 与最近验证时间；延迟分布来自该批链路的快照。

### 候选与主备

新版 `openflared` 每轮探测稳定目标与一个轮换候选，约每 60 秒评估健康主连接，主路径失效时入口立即尝试备用。`n` 条稳定连接是完整验证过的 rathole Noise 会话（由 Edge 控制通道 `http_ingress` 确认）；`m = 1` 的轮换探测只做短 Noise 探测测 RTT（支持 `tunnel-ingress-probe-v1` 时走 `OFPB`/`OFOK` 往返确认），**不承载流量、不占 `n` 槽位**——保持短探测可以避免连接与凭据抖动。`openflared` 与 `openflare-compute` 复用 `ProbeSchedule` 将探测频率与心跳解耦：仅在目标槽位均已激活/已验证时进入 60 秒稳态巡检（不把控制面 HTTP 错误混入探测退避），未建链、半降级、验证失效或失败时按 10s → 20s → 40s → 60s 退避并及时清理失败/移除节点的陈旧 RTT，候选变更、配置强制同步或主路径丢失时立即探测。主备晋升按 60 秒节奏评审，仅在显著更快（≥ 25% 且 ≥ 15 ms）时切换；主连接变为未验证或丢失时立即切到已验证备用。

L4 固定到某台 Edge 的服务（`svc.relay_id >= EDGE_TARGET_BASE`）必须始终进入探测、选择与保留集合，不能被 RTT Top-K 或轮换采样淘汰。

## Alternatives considered

**保留 FRP 并只换包装层**。能复用成熟实现，但 FRP 的配置格式、鉴权模型与 CIDR 策略都无法与 Edge 的节点令牌/证书体系合并，且独立进程的故障域与 Edge 不同——最终仍要维护两套节点与两套表。

**让 Relay 独立进程长期保留，Edge 只做 HTTP**。职责清晰，但 TCP/UDP 服务仍需要一个独立公网进程与一套端口管理；Edge 已经持有公网监听与 Noise 会话，再起一个进程只是重复。

**`m` 个探测连接也占稳定槽位**。能保证"探测即真实链路"，但会让连接与凭据持续抖动；短握手探测只测 RTT、不占槽位，稳定性更高。

**主备切换按单次 RTT 立即执行**。反应快，但一次抖动就会把流量切到更慢的路径；25% 且 15 ms 的双门槛把切换限制在真实改善上。

## Consequences

收益：隧道、Compute 与 Edge 共用一套节点令牌、证书、Noise 会话与端口管理；单端口同时承载 HTTP/WS/TCP/UDP，公网暴露面从多端口收敛为一个；`openflared` 与 Edge 复用主连接的 60 秒复评、时延防抖与失效切换。

代价：rathole 是内嵌库，其 `config_watcher` 的 inode 语义、Noise NK 配置与 CIDR 行为都成为本项目必须理解的细节；单端口意味着 HTTP 与 TCP/UDP 共享同一个 Noise 监听，端口冲突检查必须在写入前串行化（`WithTunnelPortLock`）；`source_token_sha256` 这类身份字段一旦语义变化，systemd 重启行为会连带改变。

验证：PostgreSQL/SQLite 迁移、Go 控制面测试、Rust `components/tunnel` 单测 + 进程内 Noise rathole E2E（18 项）、clippy、前端 `check:i18n` + `tsc` + `eslint` + `vitest`（55 文件 / 311 用例）通过；Linux 冒烟用同一个 `openflared` 在单个 Noise 监听上同时验证 HTTP、TCP 与 UDP，并经第二台 Edge 验证 HTTP Mesh 路径。
