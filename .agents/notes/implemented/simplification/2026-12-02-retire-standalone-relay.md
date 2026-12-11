# Agent Note: 退役独立 Relay 进程

Status: implemented

## Problem

Edge 单端口接管 Tunnel 之后，独立 `openflare-relay` 进程与 Edge 的 Noise 监听功能重叠：两者都能承载连接器的 HTTP/WS/TCP/UDP 转发，但 Relay 多一套节点类型、一套中继池、一套网关地址配置和一套安装更新命令。

更麻烦的是切换期：同一个 `0.0.0.0:port` 无法并行绑定，而 L4 服务的公网地址可能已被 DNS/VIP 指向 Relay；直接删 Relay 会让存量服务断流。

## Decision

### 打包只留连接器

`tunnel-v*` 标签与归档名称不变，包内只含 `openflared`。Edge 与测试继续链接 Rathole 服务端库。移除独立进程入口、镜像与安装更新命令，**保留卸载脚本**供已有服务接管后使用。

### 切换分两种拓扑，各自有回滚

**不同 IP**：保留 `relay_id` 并设置 `edge_node_id`，让 Edge 与 Relay 并行服务；验证 `<Edge IP>:<port>` 后再切 DNS/VIP，最后显式把 `relay_id` 清零。回滚把 DNS/VIP 指回 Relay IP 并清 `edge_node_id`。

**同 IP:port**：无法并行绑定。操作者先验证 Edge Noise 就绪、连接器附着与非重叠 Noise 端口，再显式清零 `relay_id`（`UpdateTunnelService` 触发 `bumpTunnelAndNotify` → WS 唤醒旧 Relay 释放端口 → Edge 绑定），然后测试 `<Edge IP>:<port>`。回滚恢复 `relay_id` 并清 `edge_node_id`，由 `openflare-relay` 重新绑定原端口。

### 显式切换，不做自动推断

删除基于 HTTP 附着的 L4 就绪推断（`relayServesMigratingL4Service`）、自动撤回定时器/扫描与全局 WS 广播。`collectRelayL4Services` 在 `svc.RelayID != 0` 时继续让旧 Relay 服务 L4，只跳过原生区域服务（`tun.RegionID != nil && svc.RelayID == 0`）。

端口冲突检查按 `(owner_user_id, service_type, listen_port)` 范围限定，只查启用且未隔离的隧道；浮动 L4 校验在"两个不同区域共享至少一台 owner Edge"时判定冲突，区域互斥时允许复用 `(protocol, port)`。`WithTunnelPortLock` 在进程内串行化 L4 服务、区域与 `TunnelIngressPort` 的端口预留，闭合 TOCTOU 写竞争，不引入分布式锁。

### Canary 升级的启动门禁

Canary 升级时主控在启动阶段要求已有 Edge 会话；仍用独立 Relay 的 Tunnel 无法满足，主控退出后也无法给 Edge 和连接器下发新配置。`202612020046` 修正为：主控完成退役后再启动。升级清除旧 Relay 附着、固定到旧 Relay 的监听与旧中继池分配的监听，**保留**逻辑隧道、令牌、站点绑定与已配置到 Edge 的监听和会话。

Edge 的 Noise 监听只生成一份 Rathole 配置；验证结果按 Tunnel 或 Compute 实例存入接入目录，Pingora 通过该目录取得本机转发地址。旧 HTTP 网关、备用 TCP/WebSocket 监听与只为独立中继保留的注册协议已删除。

## Alternatives considered

**保留 Relay 作为长期降级路径**。能保证任何情况都有回退，但两套数据面意味着每次隧道相关改动都要验证两遍，且 Relay 的节点类型与中继池会持续污染控制面模型。

**自动检测 L4 就绪后自动切 `relay_id`**。省掉人工步骤，但"Edge 已就绪"与"公网地址已指向 Edge"是两件不同的事，自动清零会让服务在 DNS 尚未切换时断流。切换必须由操作者在正确时机显式触发。

**同 IP:port 用 SO_REUSEPORT 并行绑定**。理论上可行，但两个进程同时接收同一端口的流量会让连接落到错误的后端，且 UDP 会话无法区分归属。

## Consequences

收益：隧道只剩一套数据面，控制面不再需要中继池与独立网关配置；公网暴露面从"多进程多端口"收敛为"Edge 单端口"；打包体积与安装命令同步减少。

代价：切换期操作者必须理解两种拓扑的差异并手工执行清零/恢复；`relay_id` / `edge_node_id` 两个字段在过渡期同时存在，任何读写不一致都会让服务落到错误后端。

**已知上限与重访信号**：本次只退役进程与打包，`of_tunnel_relays`、`of_tunnel_relay_pools`、`of_compute_relay_attachments` 三张表、`Tunnel.PoolID`、`TunnelService.RelayID` 与 `network_group` 列都**故意保留**。原因是 Batch 2 依赖项尚未完成：Compute 的旧 Relay 接入（`EvaluateComputeOnboarding` / `NegotiateComputeRelays` / `computeRelayGatewayJoin` / `applyComputeConnection`）、`/api/v1/relay/*` 路由、`relay_logics.go`，以及 `ListNodesByNetworkGroup`、`ofcGraphColumns`、`smartdns/scoring.go` 的 `filters.network_groups` 等 `network_group` 调用方。**在这些依赖全部迁移到 `OwnerUserID` + `of_node_tags` 之前不得删表删列**；重访信号是上述清单全部清空且现役 Relay 附着数为零。
