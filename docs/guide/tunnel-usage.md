# 内网穿透隧道

内网连接器 `openflared` 主动接入所属区域的 Edge，将 HTTP、WebSocket、TCP 和 UDP 请求转给内网服务。

## 查看网络拓扑和诊断计算路径

侧栏「网络拓扑」汇总主控、Edge、计算实例和隧道连接器。主控连线表示近期心跳。QUIC 链路需要两端确认同一会话，隧道连线来自有效的 Edge 附着。选择计算实例并指定入口 Edge，可以主动探测同机 Unix Socket。异机 Edge 路径在拓扑中显示已验证的接入会话、Mesh 链路和调用观测。

## 1. 启用 Edge 内网穿透

进入「节点 → Edge 详情 → 内网穿透」配置连接器使用的 TCP Noise 端口。主区域允许连接该用户的全部有效接入 Edge，子区域只允许匹配区域标签的 Edge。

设置的 Noise 端口不得与该节点已启用的 TCP L4 服务冲突；若需迁移旧中继上的存量服务，请参见 [迁移独立内网穿透中继](../deployment/relay.md)。

## 2. 创建隧道并启动连接器

1. 在「内网穿透」创建隧道，选择区域并设置连接数（`n` 条稳定会话）及目标地址策略。
2. 复制 `oftok1_` 引导令牌，按 [部署 OpenFlared](../deployment/openflared.md) 在内网主机启动支持 Edge 接入（`tunnel-ingress-v1` 能力）的 `openflared`。
3. 在隧道详情的「可接入的 Edge」查看所属区域候选，确认连接器在线，再查看主连接与备用连接。
   - 连接器维持 `n` 条已验证的稳定 `rathole` 会话，同时每轮仅对 `m=1` 个候选 Edge 执行短 Noise 握手测 RTT（`probe_noise`，不建立业务会话、不占用稳定会话槽位）；指定给 L4 服务的 Edge 会强制保留在探测与稳定连接集合中，不会被 RTT Top-K 淘汰。
   - 主连接默认每 60 秒复核一次，仅当备用链路延迟明显更优（低 `>= 25%` 且 `>= 15ms`）时才切换；若当前主连接失联或未通过 Edge 控制面验证，则会立即切换到已验证的备用连接。

![内网穿透隧道架构与在线隧道列表](../assets/images/tunnel-architecture.png)

## 3. 发布服务

- **L7 HTTP / WebSocket 站点**：在 **代理路由** 中将回源模式设为 **内网穿透隧道**，选择隧道并填写内网目标 URL（如 `http://127.0.0.1:8080`；自签 HTTPS 可启用 `insecure_skip_verify`）。
- **L4 TCP / UDP 服务**：在隧道详情点击 **添加 L4 服务**，选择协议、监听 Edge、公网服务端口和私网目标地址（如 `127.0.0.1:22`），保存后通过 `<Edge 公网 IP>:<监听端口>` 访问。系统会检查目标 Edge 在线与端口监听就绪状态、可用公网接入地址，以及与 Noise 端口、OFC Peer UDP 端口和其他 L4 服务的端口冲突。

## 运维与排错

| 操作 / 现象 | 说明与处理方式 |
| :--- | :--- |
| 多连接器双活 | 在多台内网主机使用同一隧道令牌运行多个 `openflared` 实例，故障时自动接管 |
| 隔离与轮换令牌 | 在隧道详情点击 **Quarantine** 立即吊销凭证阻断流量；点击 **Release Quarantine** 签发新令牌 |
| 连接器始终离线 | 排查至 Server URL 与 Edge Noise 单端口的出站连通性，确认存在匹配区域、非隔离、在线监听的 Edge；确认连接器已升级支持 `tunnel-ingress-v1` |
| 访问返回 `403` / `502` | `403` 检查目标 IP 及域名解析是否命中 Allowed/Blocked CIDR 限制；`502` 检查 `openflared` 网络命名空间能否连通目标端口或需开启 `insecure_skip_verify` |
| L4 服务保存或监听失败 | 确认目标 Edge 在线且已实际监听 Noise 端口、具备可用公网 IP，且服务端口未与 Noise 端口、OFC Peer UDP 端口或其他 L4 服务冲突，并在主机与云防火墙放行对应端口 |

协议细节参见 [内网穿透架构设计](../design/tunnel-design.md)。
