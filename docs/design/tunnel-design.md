# 内网穿透隧道设计

逻辑隧道选择所属用户的主区域或一个子区域。主区域覆盖该用户所有已启用且实际监听的 Edge，子区域按区域标签筛选。连接器主动发起 Noise 连接，站点入口通过同一用户的 Edge Mesh 访问接入节点。独立中继迁移步骤见 [迁移独立内网穿透中继](../deployment/relay.md)。

## 请求如何到达内网服务

```mermaid
flowchart LR
    Browser[网站访问者] -->|HTTPS 或 WebSocket| Entry[站点入口 Edge]
    Entry -->|同用户 QUIC Mesh| Ingress[接入 Edge]
    L4[TCP 或 UDP 客户端] -->|业务服务端口| Ingress
    Connector[内网连接器 openflared] -->|单一 TCP Noise 端口| Ingress
    Connector --> Origin[内网目标服务]
    Server[OpenFlare Server] -.->|接入配置和路由| Entry
    Server -.->|区域候选和附着租约| Connector
```

入口和接入是同一台 Edge 时，通过该节点的本机转发地址访问连接器。异机时，站点入口在 Mesh 中找到到接入 Edge 的已授权路径。公网 TCP/UDP 服务在指定的接入 Edge 保留各自的业务端口，连接器仍经同一 Noise 端口建立传输。`openflared` 对内网目标进行 CIDR 校验，目标拒绝时 HTTP 返回 `403`，TCP/UDP 不会向该目标建立转发。

## 主控配置和连接选择

| 数据表 | 职责 |
| --- | --- |
| `of_tunnels` | 保存逻辑隧道、所属用户与区域、令牌、连接数和目标地址策略。 |
| `of_tunnel_connectors` | 保存连接器身份、版本、心跳和在线租约。 |
| `of_tunnel_attachments` | 保存连接器与接入 Edge 的附着、主连接标记及验证状态。 |
| `of_tunnel_services` | 保存 TCP/UDP 服务的监听节点、监听端口和内网目标。 |

1. 连接器使用现有 Tunnel 令牌获取候选 Edge、站点路由和服务配置。主控按区域及监听状态筛选候选。
2. 连接器维持 `n` 条稳定会话，每轮对一个候选做短 Noise 握手探测。承载显式 TCP/UDP 服务的节点保留在附着范围内。
3. 主连接每 60 秒比较一次已验证链路。备用链路显著更好时才切换，主连接失效时立即使用已验证的备用链路。
4. 接入 Edge 检查本机附着，把验证结果随心跳上报。主控只向站点入口下发有效附着。站点入口优先使用本机，其余候选按主连接状态和观测延迟排序。

节点模块提供在线监听节点及其区域归属，隧道模块根据同一用户的有效租约生成路由，发布模块生成 Edge 拉取的 `tunnel-routing.v1` 快照。站点绑定变更会更新受影响隧道的修订并通知连接器。TCP/UDP 服务变更还会唤醒 Edge 拉取接入配置。

同一用户的子区域共用 Mesh，转发仍需要一条当前可用的路径。Mesh 现行拓扑限制每台 Edge 最多四个稳定邻居，单次路由最多三跳。区域候选列表描述连接器可以选择哪些节点，Mesh 链路状态决定入口可以到达哪些接入节点。

## 更新与排错

连接器继续通过心跳与 WebSocket 同步配置，使用 `tunnel-v*` 发布线更新。断开一个接入节点时，已有 TCP 或 WebSocket 连接需要重连。其他入口可以从仍有效的附着接收新请求。管理入口、令牌轮换和检查步骤见 [内网穿透隧道](../guide/tunnel-usage.md)。
