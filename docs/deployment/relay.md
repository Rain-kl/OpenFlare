# 迁移独立内网穿透中继

新部署在「节点 → Edge 详情 → 内网穿透」启用 TCP Noise 接入。内网仍运行 [OpenFlared](./openflared.md)。

升级已有 Tunnel 时，先更新 Edge 和连接器，保留原令牌与状态目录。在 Tunnel 设置中选择区域。在现有 TCP/UDP 服务中提前选择接管 Edge，并保持原访问 IP 和服务端口可路由。用原域名、令牌和 TCP/UDP 地址验证后，再停止旧中继。

```bash
sudo systemctl disable --now openflare-relay
```

旧 systemd 服务可运行 `scripts/uninstall-openflare-relay.sh` 移除。旧 Docker 实例可先停止容器，验收完成后再清理。
