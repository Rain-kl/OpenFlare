# 迁移独立内网穿透中继

新部署在「节点 → Edge 详情 → 内网穿透」启用 TCP Noise 单端口接入，无需再开启中继网关端口（`8443`）。内网端继续运行 [OpenFlared](./openflared.md)。

## 升级前检查

1. 先升级 Server、目标 `openflare-edge` 和内网 `openflared`，保留原有隧道 ID、引导令牌（`oftok1_`）与状态目录。
2. 仅保留 `tunnel-ingress-v1` 能力的新版 `openflared` 支持连接 Edge 单 Noise 端口（`gateway_port = 0`）；未升级的旧版 `openflared` 仍只能连接保留 `gateway_port` 的旧 Relay，无法接管 Edge 上的区域服务。
3. 在「节点 → Edge 详情 → 内网穿透」确认接管 Edge 具备可用公网接入地址、在线状态，且已实际监听配置的 Noise 端口。

## 存量 TCP / UDP 与站点接管步骤

软件不会自动迁移公网 IP，也不会仅凭隧道 HTTP 附着状态自动撤除旧中继的 L4 监听。只要 L4 服务仍保留原 `relay_id`，旧中继就会继续监听并转发该端口，直到运维完成验证并显式清空 `relay_id`。

1. 在隧道配置中切换到目标区域；原隧道 ID、令牌及代理路由中的隧道绑定无需修改。
2. 对每个现役 TCP/UDP 服务校验前置条件并指定接管 Edge（`edge_node_id`）。保存时会加锁校验目标 Edge 在线监听与端口占用；若与 `TunnelIngressPort`、`OFCPeerListenPort`（UDP）、同节点服务或同/重叠区域的浮动 L4 端口冲突，会直接拒绝保存。
3. 按主机与 IP 关系执行显式切点：
   - **不同 IP（先并行验证，再切流量与清旧引用）**：先在服务上配置 `edge_node_id` 并保留 `relay_id`，使新 Edge 与旧中继分别在各自 IP 上监听。通过 `<Edge IP>:<服务端口>` 验证真实 L4 连通性后，将 DNS、VIP 或负载均衡切往新 Edge，再在服务中清空 `relay_id = 0`（或下线旧中继）。**回退**：将 DNS/VIP 指回旧中继 IP（必要时清除服务的 `edge_node_id`）。
   - **同机同 IP（先核对前置条件，再显式切端口）**：同一 IP 的相同端口无法并行监听，Edge 的 Noise 接入端口也需避开旧中继占用的传输端口。先确认目标 Edge 的 Noise 端口在线、连接器已建立稳定附着且防火墙已放行，然后显式清空服务上的 `relay_id = 0`（若此前未保存 `edge_node_id` 则同批设置 `edge_node_id` 并清空 `relay_id`）；Server 会通知旧中继撤除该端口，新 Edge 下发配置并绑定原端口，随后对 `<Edge IP>:<服务端口>` 执行实测验收。**故障恢复与回退**：若 Edge 侧绑定或业务验收失败，将服务的 `relay_id` 恢复为原中继（并视情况清除 `edge_node_id` 或停用新端配置），确认 `openflare-relay` 重新绑定原端口并恢复转发。

## 验收与清理

- 在隧道详情确认已建立预期 `n` 条稳定连接和 `1` 条主连接，故障演练时能在 60 秒主连接复核窗口之外立即切换至已验证备用连接。
- 在 Edge 主机使用 `ss -tulpn` 确认 Noise 端口与 L4 服务端口由 `openflare-edge` 监听，并使用原域名、隧道令牌及 `<Edge IP>:<服务端口>` 验证端到端连通性。
- 全部迁移服务与 Compute 旧中继依赖验证完成后，再停止并清理旧中继：

```bash
sudo systemctl disable --now openflare-relay
```

旧 systemd 服务可运行 `scripts/uninstall-openflare-relay.sh` 移除。旧 Docker 实例可先停止容器，验收完成后再清理。
