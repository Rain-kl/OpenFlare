# 内网穿透隧道

通过 **中继池 → 公共中继 (`openflare-relay`) → 隧道与内网连接器 (`openflared`)** 将无公网 IP 的内网 L7 Web 应用或 L4 TCP/UDP 服务安全暴露至公网与边缘节点。

## 查看网络拓扑和诊断计算路径

侧栏「网络拓扑」汇总主控、Edge、计算实例、Relay 和隧道连接器。可按节点类型筛选，或按名称、线路组和地址搜索。拖动节点可调整布局，位置保存在当前浏览器。点击画布空白处或按 Esc 取消选择。切换到「节点列表」可按行检查节点。

- 主控通过 SSE 推送拓扑和链路观测。主控连线表示近期心跳。点击节点或连线会展开已收到的观测。QUIC 链路需要两端确认同一会话。隧道延迟取已验证租约的连接器到 Relay 往返时间；Compute 到 Relay 的穿透延迟来自双端验证的 Noise 会话。
- 从计算实例详情选择「诊断调用路径」，或在拓扑中选择计算实例。指定入口 Edge 后开始探测。它通过已签名的本机 Unix Socket、直连 HTTP(S) 或中继穿透向 Compute 发送 `HEAD` 探测，可在导入 Wasm 之前验证执行器可达性。结果包含实际往返耗时或分类后的失败原因（无候选路径、连接失败、认证失败、执行器未就绪）。
- 「无可用候选路径」表示 Compute 还未上报可用的本机 Unix Socket、直连端点，且没有已建连的中继穿透会话。计算实例仍可上报心跳、加载版本。检查实例启动参数与拓扑接入状态，并核对 [计算节点接入步骤](./automation.md#将内网计算节点接入公网-edge)。

实例级诊断需要支持该探测的 Edge、Compute，以及路径上的 Relay。常规隧道连接器 (`openflared`) 仅用于内网 HTTP/WS 站点和 L4 TCP/UDP 服务；Compute 实例使用自身内置的直连监听与 Relay Noise 接入，不再绑定常规 Tunnel。Edge 和 Relay 的常规地址可使用现有 ICMP 或 TCP 探测。

## 1. 配置中继池

进入 **隧道管理** > **中继池**，检查默认池或新增中继池：

1. 选择 **Preferred Transport**（默认 `auto`，按 `noise` → `websocket` → `tcp` 顺序回退）。
2. 设置 **HA Relay Count**（默认 `2`，生产建议跨可用区部署至少两台公共中继）。
3. 配置 **Allowed / Blocked Target CIDRs**（默认封禁 `169.254.169.254/32` 云元数据网段；Allowed 留空表示允许除 Blocked 外的所有目标）。

## 2. 部署公共中继

1. 进入 **隧道管理** > **中继节点** 点击 **添加中继** 或复制自动发现注册命令，可设置 **Zone Tag** 与同机共置的 **Co-located Edge Node ID**。
2. 按 [部署 Relay](../deployment/relay.md) 在公网主机启动 `openflare-relay`，确认状态变为 **在线**。

在同机 HTTPS 代理后运行 Relay 时，可用 `--gateway-bind-ip 127.0.0.1` 将现有 Gateway 限制在回环接口。HTTPS 代理和 Gateway 的监听端口分别配置。

## 3. 创建隧道并启动连接器

1. 进入 **内网穿透** > **隧道列表** 点击 **创建隧道**，关联中继池、传输偏好及隧道级 **Allowed / Blocked Target CIDRs**。
2. 保存后复制 `oftok1_` 引导令牌，按 [部署 OpenFlared](../deployment/openflared.md) 在内网主机启动 `openflared`。
3. 在隧道列表或详情确认连接器状态为 **在线** 且已建立活跃中继附着（Attachments）。

![内网穿透隧道架构与在线隧道列表](../assets/images/tunnel-architecture.png)

## 4. 发布服务

- **L7 HTTP / WebSocket 站点**：在 **代理路由** 中将回源模式设为 **内网穿透隧道**，选择隧道并填写内网目标 URL（如 `http://127.0.0.1:8080`；自签 HTTPS 可启用 `insecure_skip_verify`）。
- **L4 TCP / UDP 服务**：在隧道详情点击 **添加 L4 服务**，选择协议、中继、公网监听端口（避开 `7443`、`7444`、`8443` 与已占用端口）及私网目标地址（如 `127.0.0.1:22`），保存后通过 `<中继公网 IP>:<监听端口>` 访问。

## 运维与排错

| 操作 / 现象 | 说明与处理方式 |
| :--- | :--- |
| Drain（排空）中继 | 在中继详情点击 **Drain** 停止分配新连接器并促使现存 `openflared` 平滑迁移后再下线维护 |
| 多连接器双活 | 在多台内网主机使用同一隧道令牌运行多个 `openflared` 实例，故障时自动接管 |
| 隔离与轮换令牌 | 在隧道或中继详情点击 **Quarantine** 立即吊销凭证阻断流量；点击 **Release Quarantine** 签发新令牌 |
| 连接器始终离线 | 排查至 Server URL 及中继 `7443`、`7444`、`8443` 的出站连通性，确认池内存在非 Drain/非隔离的在线中继；轮换后需更新 `/var/lib/openflared/bootstrap-token` 并重启 |
| 访问返回 `403` / `502` | `403` 检查目标 IP 及域名解析是否命中 Allowed/Blocked CIDR 限制；`502` 检查 `openflared` 网络命名空间能否连通目标端口或需开启 `insecure_skip_verify` |
| L4 服务保存或监听失败 | 确认端口未与 `7443`、`7444`、`8443` 或其他 L4 服务冲突，并在主机与云防火墙放行对应端口 |

协议细节参见 [内网穿透架构设计](../design/tunnel-design.md)。
