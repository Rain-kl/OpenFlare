# 迁移独立内网穿透中继

新部署在「节点 → Edge 详情 → 内网穿透」启用 TCP Noise 单端口接入，无需再开启中继网关端口（`8443`）。内网端继续运行 [OpenFlared](./openflared.md)。

## 升级前检查

1. 先升级 Server、目标 `openflare-edge` 和内网 `openflared`，保留原有隧道 ID、引导令牌（`oftok1_`）与状态目录。
2. 仅保留 `tunnel-ingress-v1` 能力的新版 `openflared` 支持连接 Edge 单 Noise 端口（`gateway_port = 0`）；未升级的旧版 `openflared` 仍只能连接保留 `gateway_port` 的旧 Relay，无法接管 Edge 上的区域服务。
3. 在「节点 → Edge 详情 → 内网穿透」确认接管 Edge 具备可用公网接入地址、在线状态，且已实际监听配置的 Noise 端口。

## 存量 TCP / UDP 与站点接管步骤

1. 在隧道配置中切换到目标区域；原隧道 ID、令牌及代理路由中的隧道绑定无需修改。
2. 对每个现役 TCP/UDP 服务指定接管 Edge（`edge_node_id`）。系统会校验目标 Edge 在线监听与端口占用，若与 `TunnelIngressPort`、`OFCPeerListenPort`（UDP）或同节点/同区域浮动服务端口冲突，会直接拒绝保存并提示冲突原因。
3. 按主机 IP 关系完成割接：
   - **不同 IP（并行监听）**：保留服务原有的 `relay_id` 与新 `edge_node_id`。在新 Edge 验证建连后，旧 Relay 会继续并行监听，直到将 DNS、VIP 或负载均衡切换至新 Edge IP，再在服务中清空 `relay_id` 或停用旧 Relay。**回退**：将 DNS/VIP 指回旧 Relay IP（必要时清除服务的 `edge_node_id`）。
   - **同机同 IP（有界短切换）**：软件无法在同一 IP 的相同端口上并行监听。Noise 接入端口需避开旧 Relay 仍在占用的传输端口；Edge 控制面验证通过当前隧道附着后，Server 会立即通过 WebSocket 通知旧 Relay 释放该服务端口，Edge 侧 `rathole` 监听器按最长 1 秒退避重试完成接管。此过程存在 WebSocket 下发与端口重绑导致的短暂中断，并非绝对零中断。**回退**：将服务重新指回旧 Relay（清除 `edge_node_id` 或恢复 `relay_id`）并确认 `openflare-relay` 重新绑定该端口。

## 验收与清理

- 在隧道详情确认已建立预期 `n` 条稳定连接和 `1` 条主连接，故障演练时能在 60 秒主连接复核窗口之外立即切换至已验证备用连接。
- 在 Edge 主机使用 `ss -tulpn` 确认 Noise 端口与 L4 服务端口由 `openflare-edge` 监听，并使用原域名、隧道令牌及 `<Edge IP>:<服务端口>` 验证端到端连通性。
- 全部迁移服务与 Compute 旧中继依赖验证完成后，再停止并清理旧中继：

```bash
sudo systemctl disable --now openflare-relay
```

旧 systemd 服务可运行 `scripts/uninstall-openflare-relay.sh` 移除。旧 Docker 实例可先停止容器，验收完成后再清理。
