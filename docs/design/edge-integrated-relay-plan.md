# 任务二　Relay 并入 Edge 与单端口接入

方案稿，按 `f1a0c283` 的源码核对。Edge 增加「内网穿透」能力，复用节点身份、心跳、发布和管理入口。连接器使用单一公网接入端口，Edge 之间复用 Mesh，独立 Relay、对外网关端口及中继池在完成接管后退役。区域选择依赖 [任务一](./node-region-tags-plan.md)，接入和主备策略供 [任务三](./compute-rolling-deploy-plan.md) 复用。

## 已实现的接管阶段

在「节点 → Edge 详情 → 内网穿透」设置 TCP 接入端口，填 `0` 停用。等节点显示「已监听」后，在 Tunnel 编辑中选择主区域或区域标签，并运行新版 `openflared`。现有 Tunnel 的令牌、ID 和 HTTP 站点绑定可继续使用。连接器通过单个 TCP Noise 端口接入，其他同用户 Edge 从 Mesh 转发。

内网穿透管理页保留逻辑隧道和拓扑。独立中继、中继池的管理页面和写入接口已撤掉。旧 TCP/UDP 服务的编辑界面会继续显示原监听中继，便于核对接管对象。

主区域查找该用户已监听的 Edge，子区域再按标签过滤。旧 HTTP 中继在兼容期继续服务旧连接器。TCP/UDP 可使用区域内已连接的 Edge，也可指定区域内的监听节点。迁移现有服务时，在服务编辑中选择接管 Edge，再切换 Tunnel 的区域。监听端口、内网目标、Tunnel ID 和令牌继续沿用。要保持原客户端地址，接管 Edge 需使用原服务 IP，或由原地址路由流量至 Edge。Compute 的异机接入已经支持同一端口。

## 当前网关有两个调用方

1. Edge 根据 `tunnel-routing.v1` 里的 `gateway_url` 把站点 HTTP/WS 请求发给 Relay。网关按 Tunnel 找本机健康 Connector，并轮换顺序。关闭公网网关前需要切换站点数据路径并明确主备顺序。 [Edge 转发入口](../../components/edge/src/proxy/upstream.rs#L335) · [健康 Connector 选路](../../components/tunnel/relay/src/gateway.rs#L166)
2. `openflared` 探测网关健康接口和接入端口。Compute 也有同类探测。单端口接管前将探测改到接入端口。 [openflared 发现](../../components/tunnel/flared/src/discovery.rs#L16) · [Compute 发现](../../components/compute/src/relay.rs#L438)

## 目标链路和端口

```mermaid
flowchart LR
    accTitle: Relay 并入 Edge 后的计划链路
    accDescr: 连接器主动连到 Edge 的单一接入端口。站点请求在本机交给中继能力，异机请求走已授权的 Edge Mesh。
    browser["网站访问者"] -->|"HTTP / HTTPS"| entry["入口 Edge"]
    entry -->|"同机进程内转发"| relay["Edge 内置 Relay"]
    entry -->|"现有 QUIC Mesh"| peer["同用户 Edge 内置 Relay"]
    connector["openflared"] -->|"主动连接，同一个 TCP 接入端口"| relay
    connector -->|"HTTP、WS 或 L4"| origin["内网源站"]
```

| 端口 | 完成后的处理 |
| --- | --- |
| 内网穿透连接端口 | 一台启用中继能力的 Edge 只开放一个 TCP 接入监听，建议沿用现有 TCP `7443` 默认值。沿用 `openflared` 主动建立的连接。尚未启用的节点不监听。 |
| 网关转发端口 | 去掉公网 `gateway_port` 和对外 URL。入口与中继同机时在进程内交接，首期可用仅本机可访问的接收端复用现有转发代码。异机转发使用已有 Edge Mesh 的授权链路和独立 Tunnel 流标识。 |
| 旧 WebSocket 接入端口 | 单独的 `ws_port` 退役。阶段 2.1 盘点已使用的 WebSocket、明文 TCP 和出站 HTTP 代理。默认优先沿用已有 Noise 接入。仅在确认存在依赖时，保留同一接入端口上的必要传输能力并用真实代理验证。 |
| 网站和 Mesh 端口 | 网站 HTTP(S) 和已配置的 Edge Mesh QUIC 继续用各自现有监听。单端口指连接器的公网接入口。 |
| 用户显式配置的 L4 服务端口 | 保持原 TCP/UDP 服务地址与端口。诸如数据库直连的 `IP:端口` 本身就是用户服务入口。若要让这类地址也合并成仅一个公网端口，现有原生 TCP/UDP 客户端地址必须变化，因此本方案以保存原 L4 地址为约束。 |

单端口验收以实际监听与客户端连接为准。现有 rathole 为不同传输开启不同监听器，同端口配置会发生绑定冲突。现役连接都能使用 Noise 时采用 Noise 单监听。确需 WebSocket 时验证同一个接入口的 Upgrade。需要旧明文 TCP 时，先验证相同地址上的兼容传输或安排客户端升级。通过在用传输和出站代理测试后再撤旧监听。 [rathole 监听构造](../../components/tunnel/relay/src/rathole_mgr.rs#L267) · [客户端传输配置](../../components/shared/rathole-client/src/lib.rs#L280)

单端口接入的客户端探测已使用配置中的 Noise 公钥完成握手。测试从进程内字节流将 HTTP 请求交给现有转发器，经真实 Noise 连接访问内网源站。该测试无需启动 HTTP 网关监听。连接器实际附着仍以独立服务验证为准。

## 中继运行与区域授权

- 复用 rathole 服务端、宿主服务映射以及现有 Connector 转发逻辑，将独立进程的控制循环接到 Edge Agent。配置和运行状态以 Edge ID 为键。保留中继接入需要的 Noise 密钥，但仅下发到其所属 Edge。Edge 心跳上报实际绑定成功的端口和可转发会话。连接器只有完成认证并形成有效附着后，才被发布为可用路径。
- 主控将 `pool_id` 改为 Tunnel 的所属区域。主区域允许用户的全部有效 Edge 接入，子区域按标签筛选。保留有效的 Tunnel 级别连接数、目标地址规则和 CIDR 限制，确有现役使用的池级值落实到对应 Tunnel。连接器发现、授予和续租均校验所属用户和区域。
- 同机 Edge 直接调用内置转发器。异机 Edge 复用 Mesh 走已验证的路径。转发授权绑定操作类型、目标 Tunnel 与有效期，终点核对同用户、站点或服务授权和有效附着。入口与附着 Edge 可处于不同区域。HTTP/WS 继续流式传输并传播取消和反压。Tunnel、Pages、Compute 各自保留有界的流额度。
- 用真实 Mesh 路径判断入口能否使用某个附着。主连接可用时使用主连接，已明确请求尚未交给上游且该路径不可用时尝试备连接。已经交付的请求由原链路处理至完成，发生断线时由客户端按协议重连。 [Edge Mesh 路由校验](../../components/edge/src/mesh/route.rs#L94)

## 稳定连接、探测和主备

每个 Connector 维护最多 `n` 条已认证、可承载流量的稳定连接，以及最多 `m` 条轮换探测连接。复用 Edge Mesh 的渐进探测和先建后拆方式。Connector 从单一接入端口主动发起会话，Edge 之间复用现有 Mesh 图。探测使用真实接入协议，观测 RTT、探测失败和会话健康。探测连接在正式附着前只产生测量数据。 `n` 沿用有效的 Tunnel 连接目标，`m` 首期沿用 Mesh 的一个并发探测槽。两个额度按不同 Edge 计，候选不足时按实际建立数运行。替换连接在探测槽完成确认，再进入稳定集合，旧连接退出备选并排空。 [现有附着切换规则](../../components/tunnel/flared/src/discovery.rs#L211) · [Mesh 连接额度](../../internal/apps/openflare/agent/ofc.go#L24) · [Cloudflare Tunnel 多连接](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/tunnel-availability/)

启动时选第一条健康、可转发的稳定连接服务。其余稳定连接作备选。每 60 秒从稳定连接里按近期测量复评，质量接近时保留当前主连接，按已有防抖规则在优势持续时更换。探测候选须先成为稳定连接，再参与下一次复评。主连接断开、失去授权或不可用时立即从有效备连接中切换，新连接接力新请求，原连接上仍可完成的请求继续排空。重连后重新参与探测与复评。Connector 上报当前主、备、探测状态，由现有路由数据发布可用附着。Edge 发现主路径失效时可就地尝试已验证的备用路径。

## 节点详情和接口

Edge 节点详情新增「内网穿透」页签，使用现有节点详情壳。页签显示开关、一个接入端口、监听状态、使用中的 Tunnel 和连接器数量，以及「停止接收新连接」操作。停接新连接时保留旧连接至排空。节点基本信息、升级和整机隔离仍在已有入口。禁用或修改端口前显示影响的连接和所需重连。保存后区分「等待节点应用」「已监听」「端口占用或监听失败」。节点离线时展示上次应用结果。旧中继页签、独立中继详情、安装命令和池管理入口在切换完成后移除。 [节点详情][edge-detail-ui] · [旧中继与池页签][tunnel-tabs-ui]

Tunnel 创建、站点绑定、连接器列表、服务列表、密钥轮换和吊销继续走 Tunnel 页面与现有资源。编辑中的「中继池」替换为「区域」。Edge Agent 使用现有配置同步承载中继配置。连接器的 `/api/v1/tunnel` 接口保留已有资源和凭证，新增可选的接入描述与能力标识。仍依赖独立 HTTP 探活的旧连接器在升级窗口使用原候选和原端口，直到能从同一接入端口建立有效附着。主控按客户端能力生成对应响应。 [Tunnel 路由注册](../../internal/router/v1/openflare_tunnel.go#L42) · [连接器配置](../../internal/apps/openflare/tunnel/protocol_connector.go#L152)

## Tunnel 透明性的验收口径

| 对象 | 透明的条件 |
| --- | --- |
| 已有 Tunnel | 保留 Tunnel ID、令牌、Connector ID、用户站点域名、目标地址与代理规则。原链接和部署令牌继续可用。正常升级无须重建 Tunnel。 |
| HTTP 和 WebSocket | 切换后用相同域名和请求验证 HTTP、流式正文和 WS。已有 WS 可在旧中继继续服务至排空或维护时限。同机同端口接管需要旧监听释放端口，跨越切换时刻的连接需要重连。 |
| 已有 TCP/UDP 服务 | 保留原 `IP:端口`，由相同地址上的 Edge 接管，或先完成地址级切换。若服务绑定的是旧 Relay IP 且 IP 无法保留，客户端要改地址，不能算透明。 |
| 已有 `openflared` | 客户端自动同步新候选。需要协议升级的实例通过既有通道替换 `openflared`，保留令牌和状态目录。依赖旧端口、特定代理或旧传输的节点通过实际连接确认可用后再关闭旧监听。 |

## 配置与运行记录

| 记录 | 切换方向 |
| --- | --- |
| Edge 节点 | 延用节点 ID、Agent Token、IP、健康状态和升级渠道。节点详情下的中继配置只保存启用、接入端口、接入密钥和排空状态等中继特有值。 |
| Tunnel | `pool_id` 由区域引用替代。临时从被移除的池读取既有有效参数，只将仍影响该 Tunnel 连接行为的值落实到 Tunnel 配置。区域直接使用新模型。 |
| 附着和 L4 服务 | 运行附着在新 Edge 上重新建立，过渡期按旧 Relay ID 和新 Edge ID 区分实际会话。绑定具体旧 Relay 的 L4 服务要明确映射到接管节点，端口地址验收通过后才撤原映射。 |
| Agent 配置 | 使用 Edge 配置清单和心跳发布中继配置与实际监听状态。升级期使用带能力声明的路由描述，旧 Edge 按 `tunnel-routing.v1` 继续收到旧网关。新 Edge 使用同机接收端或有授权的 Mesh 路由。 |

## 实施阶段

| 阶段 | 实施项 | 验收结果 |
| --- | --- | --- |
| 2.1 盘点并验证单端口 | 列出已有 Tunnel、旧 Relay、公网地址、端口、传输、出站代理与 L4 映射。测试候选接入模式与实际客户端。记录旧池有效的 Tunnel 级设置及新区域对应关系。 | 明确每条现役连接的接管地址、传输和所属区域。证明所选接入方式能满足现役客户端，列出需要更新或维护的连接。 |
| 2.2 Edge 内置接入 | 将原 Relay 接入运行部分并入 Edge，由 Edge 下发配置并启停，接上区域候选、探测和附着验证。 | 每台启用 Edge 只增加一个公网连接端口。旧令牌的 Connector 能自动接入，关闭旧网关探活地址后仍可建连。 |
| 2.3 转发与管理切换 | 接入同机转发和 Mesh 异机转发。增加节点详情页签，按区域导入现有 Tunnel 候选，发布主备状态。 | 主区域显示所有可接入 Edge。跨子区域 Mesh 路径可用，跨用户启动会话被拒绝。按原域名、原令牌、原 TCP/UDP 地址测试，验证主备和探测数量。 |
| 2.4 退役旧中继 | Tunnel 和任务三的 Compute 全部接管、原附着排空后，撤掉独立 Relay 服务、端口、安装脚本、发布任务和 API。用 PostgreSQL、SQLite 成对迁移删除旧表和列。`openflared` 继续独立发布。 | 独立 Relay 进程、公开网关和池入口消失。新库和升级库均通过结构检查，按原域名、令牌和部署地址再次验证。 |

切换前保存 Tunnel、Connector 与 L4 端口分配。先保留旧中继服务接纳原连接，按已验证附着切换新请求。旧 Agent 在迁移窗口通过同一套 Tunnel 授权继续运行。新 Edge 中继故障时将声明撤回，恢复仍可用的旧候选和路由。相同 IP 与端口只能由一个进程占用，原地址接管需按服务依次转移，已有 TCP/WS 长连接尽量排空。退役后的回退需要原端口和部署资料，因此关闭旧发布物前应完成恢复演练。

## 验收场景

| 编号 | 准备与操作 | 通过条件 |
| --- | --- | --- |
| 1A | 升级一个现役 Tunnel。进入「节点 → Edge 详情 → 内网穿透」查看端口，再到 Tunnel 编辑依次选择主区域与子区域。用原令牌重连。 | 内网穿透模块只管理逻辑隧道及其连接器，节点设置归 Edge。主区域能看到所有本用户具有有效接入监听的 Edge，子区域仅显示标签匹配结果。原 ID、域名、代理规则及已接管的 L4 地址仍可使用。 |
| 1B | 用 3 台候选 Edge，设测试值 `n=2`、`m=1`。先让 RTT 在两条稳定连接之间轻微波动，再持续改善备连接，最后断开主连接。 | 稳态有两条稳定连接和最多一条探测连接。轻微波动不换主。质量持续改善后在 60 秒复评时换主，故障时不等复评即切到可用备连接。探测连接无业务流。原 HTTP/WS、TCP/UDP 按协议继续或重连。 |
| 2A | 在含旧 Relay、池、Tunnel、L4 服务及 Compute 中继附着的数据副本上，分别执行 PostgreSQL、SQLite 完整升级，再以全新数据库执行安装。 | 两类数据库都不存在 `of_tunnel_relays`、`of_tunnel_relay_pools`、`of_compute_relay_attachments`。清理 Tunnel 的 `pool_id`、附着和服务的 `relay_id`、节点的 `compute_relay_pool_id`，以及引用旧 Relay 的路径观测、网关配置和凭证。保留 Tunnel、Connector、服务和 Compute 应用数据。 [旧表定义](../../internal/model/openflare_tunnel.go) · [Compute 旧附着与观测](../../internal/infra/persistence/migrator/goose/postgres/202612010002_add_compute_onboarding_and_observations.sql) |
| 2B | 关闭原进程与端口，核对宿主机监听、防火墙与发布物，再用原域名、令牌和 L4 地址做请求。 | 接入和业务转发不依赖旧进程或旧网关，Edge 只有一个额外公网连接入口。旧 Relay API、页面、安装命令与发布任务已移除。 |

扩展既有 Linux Tunnel 端到端测试。让 Connector 与站点入口分别连接不同的 Edge，以此验证 Mesh 转发和单端口接入。 [Tunnel 端到端测试](../../components/tunnel/flared/tests/e2e_tunnel.rs)

[edge-detail-ui]: <../../frontend/app/(main)/nodes/components/edge-node-detail.tsx>

[tunnel-tabs-ui]: <../../frontend/app/(main)/tunnels/page-client.tsx>
