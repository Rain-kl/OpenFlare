# Agent Note: Compute 调用路径：本机 Socket、直连与 Mesh

Status: implemented

## Problem

执行器可能和入口 Edge 同机，也可能在另一台内网节点上；入口可能拿不到执行器的公网地址，也可能只能通过 Noise 中继。每条路径的授权、超时与"能不能重放"都不同，早期实现让它们各自演进，结果是同一份调用授权在不同路径上校验口径不一致，且"发送失败后重试"会重复执行函数。

## Decision

### 三种接入方式，一条自检顺序

`openflare-compute` 启动后按 **本机 Unix Socket（priority 1）→ 直连 HTTP(S)（priority 2）→ 中继内网穿透（priority 3）** 主动自检并上报 `host_fingerprint`、`invoke_socket_path` / `invoke_socket_ready`、`direct_url` / `direct_self_probe_ok` 与已建连的 `connected_relays`。

控制面依据在线 Edge 与观测结果通过 `compute_onboarding.v1` 下发 `relay_required` 与候选 Relay；**仅当在线 Edge 无法被同机 Unix Socket 或直连 HTTP(S) 覆盖时**，Compute 才探测 Relay 并经 `/api/v1/agent/compute/relays/negotiate` 建立直接到 Relay 的 Rathole Noise 会话（`of_compute_relay_attachments`）。覆盖恢复后自动回收进入待机。

Compute 与常规内网穿透彻底剥离：移除 `of_tunnels.compute_node_id`、`of_tunnels.compute_call_seed`、`internal/apps/openflare/tunnel/compute.go` 与执行器的 `--tunnel-id` / `--tunnel-call-key`。

新建实例默认本机 Unix Socket；直连可用管理端地址或节点上报地址；中继方式绑定现有 Tunnel 中继组，候选 Relay 沿用组内在线、隔离、排空规则并要求支持 Compute 接入。既有实例的空连接方式保留本机与直连自动选路，Relay 只接受显式绑定中继组的实例。

### 授权是独立签名，不是会话

Relay、Connector 与执行器复用 Ed25519 验签。授权签名原文为 `of-compute-v1:<tunnel_id>:<deployment_id>:<caller_node_id>:<expiry_unix>`，随后是点号与无填充 base64url 签名，公钥同样无填充 base64url。收到重复调用标头、越权部署或过期授权时拒绝。

直连授权用从节点令牌按用途派生的独立签名密钥；Edge 验证目标 TLS 证书，执行器校验签名、节点、版本与期限。节点令牌与部署管理接口留在控制链路。

**探测授权与调用授权分离**：主控给本机 Unix Socket 路径签发独立 `of-compute-probe-v1` 授权，只允许无正文的固定 `HEAD`，不能用于执行函数；执行器查已驻留版本并返回就绪标记。`deployment_id = 0` 只可用于探测授权，并在进入 Wasm 调用前返回。接入与 Mesh 路径不签发探测授权：它们的就绪状态由附件会话与对端就绪租约反映，签名时按 `path.Kind` 决定是否附探测授权，调用方必须先填好 Kind 再签名。

Edge 只有接入配置（`DescribeEdgeTunnelIngress`）需要附件自身的调用密钥，因此 `EdgeSession.ComputeCallKey` 只在按单个 Edge 作用域读取附件时填充；跨 Edge 的拓扑与选路读取留空，避免为不验签的调用多读一次节点令牌。

### 传输有界

Compute、Relay 与 Connector 复用 `http_body_util::Limited` 与流期限。链路持有转发槽位直到请求结束，断开连接时释放槽位并取消关联任务。两处转发先取得并发名额，再按实际字节读请求体；前置读包限时 2 秒，每跳最多缓冲 8 个请求，请求与结果均限 1 MiB，转发结果缓冲持有名额直到正文释放。

**启动上游 HTTP 交互后终止自动重试**，防止响应丢失时重复执行。发送后的传输中断只更新后续请求的选路状态，不在其他路径重试。

Wasmtime 把请求体交给 WASI HTTP 流；响应在 guest 设置 outparam 后发送，正常终止等待 guest 运行结束。响应中的 `Content-Length` 改由传输层确定，避免"已写完声明字节的响应"掩盖随后的 guest trap。

### 路径观测与切备

主控授权的候选与部署在每次调用开始时固定。Edge 用本地、限容量的首响应观测更新候选顺序；少量无请求体的 `GET` / `HEAD` 访问其他候选以获得样本，每次只执行一次。路径失败降低后续调用的优先级。DNS 与 TLS 建连共享 2 秒上限，并受 Pingora 重试次数限制。

公网 Edge 只探测最近有需求的路径，单节点串行，单路径间隔至少 15 秒，单次限时 750 ms。真调用与探测样本分别进入原路径观察表；真调用样本充足时优先使用，否则可比较至少三个探测样本的路径。

双栈 Gateway 可能返回一个不可用的地址族；最近成功的地址先于无观测地址，避免把紧张的重试预算消耗在已验证不通的地址上。

### Mesh 与 OFC 转发

主控按就绪部署与同机指纹发布执行器的本机路径及 Edge 候选。OFC 图谱只标记双方均支持 `ofc-compute.v1` 的链路；入口用 OFC 图谱、链路 ID 与节点证书选最多三跳的可用路径，通过 Pingora 的自定义 L4 接口在现有 QUIC 会话上开流。目标 Edge 用已同步的部署、执行器、就绪租约与验签公钥检查调用，确认后访问本机 Unix Socket。QUIC 流连接阶段可切路，发出 HTTP 请求后禁止重放。

Edge 在现有 QUIC 双向流上依次写入签名调用信息与 HTTP 请求；中间节点透传目标节点的确认字节，入口读取 HTTP 响应时先消费该字节。混合版本可通；路径经过旧版中继时，该中继仍会等下一跳确认再发送请求。

异机 Compute 使用现有 Noise 连接池，在已监听、同用户且声明能力的 Edge 上建立接入。Edge 下发的认证会话配置绑定执行器，收到健康证明后才发布路径。入口与附着 Edge 不同主机时继续用签名的 Compute Mesh 流；接收端同时检查部署授权与本地会话存活。

### 公网监听的退役

新执行器只启动 Unix Socket 与连接 Edge 所需的回环接收端。旧 systemd unit 传入的公网监听参数仅用于启动兼容，运行时忽略，以便原地升级。新版实例声明自动接入能力后，主控停止生成该实例的直连路由，停止发布公网直连候选，也停止接收并保存旧公网监听上报；数据库升级删除公网端点列与直连探测记录。

**已上线的公网直连实例须先接上同机 Socket 或 Edge，再升级主控**——否则升级后该实例既没有直连路由也没有接入会话。

## Alternatives considered

**统一走 Mesh，不做本机 Socket**。路径唯一、授权唯一，但同机调用要绕一圈 QUIC，且入口与执行器同机时完全没有理由付这个成本。本机 Socket 优先级最高。

**让 Compute 复用常规 Tunnel 表**。能少一套表，但常规 Tunnel 的语义是"用户配置的内网穿透服务"，Compute 附着是"执行器自检后向主控申请的接入"，两者生命周期与授权完全不同；剥离后 `of_compute_relay_attachments` 独立存在。

**探测与调用共用一套授权**。少一种签名用途，但探测授权会被拿来执行函数——`HEAD` 限制与独立用途是必要的隔离。

**发送失败自动换路径重试**。能提高成功率，但函数可能有副作用，重试等于重复执行。只在"尚未发送 HTTP 请求"阶段切路。

## Consequences

收益：同机调用走 Unix Socket（零网络开销），远端调用按可用路径择优，中继只在必要时建立；探测与调用授权分离后，健康检查不会被执行器当作真实调用；公网监听退役后执行器不再暴露公网端口。

代价：三种接入方式 × 三种授权 × 两类观测（真调用/探测）构成较大的状态空间，任何一处路径判定错误都表现为"调用超时"而非明确错误；`compute_onboarding.v1` 的候选 Relay 与覆盖恢复逻辑需要主控持续计算。

已知边界：所有验收都在隔离容器内（1–2 vCPU / 512–768 MiB）用两台 Edge、两个 HTTPS Gateway、两个 Noise 附着完成，真实 NAT、跨区域时延与异构放置仍未验证。
