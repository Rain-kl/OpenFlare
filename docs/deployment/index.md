# 部署概览

OpenFlare 将控制面与数据面拆分为独立组件，可按业务场景按需组合部署。

## 组件分工

| 组件 | 定位 | 核心职责 | 端口与依赖 | 文档 |
| --- | --- | --- | --- | --- |
| OpenFlare Server | 控制面 | 控制台、管理 API、配置编译、任务调度与指标聚合 | 默认 `:3000`；依赖 Redis；主库支持 SQLite 或 PostgreSQL；可选 ClickHouse | [Server 部署](./server.md) |
| OpenFlare Edge | 数据面网关 | TLS 终结、WAF 过滤、缓存、Pages 托管、主动探测与反代 | `80/tcp`、`443/tcp`（容器内 `8080`/`8443`）；出网访问 Server | [部署 OpenFlare Edge](./openflare-edge.md) |
| OpenFlare Compute | Wasm 应用执行器 | 准备部署版本，通过 Wasmtime 运行 WASI HTTP 应用，上报执行指标 | Unix socket 或认证 HTTPS。内网可与 OpenFlared 同机部署 | [部署 OpenFlare Compute](./openflare-compute.md) |
| OpenFlare DNS | 权威 DNS（SmartDNS） | 基于网络质量与 ECS 的权威 DNS 解析与离线快照容灾 | `53/udp`、`53/tcp`（容器内 `5353`）；出网访问 Server | [部署 OpenFlare DNS](./openflare-dns.md) |
| OpenFlare Relay | 隧道中继（`openflare-relay`） | 终结加密隧道、运行 Relay Gateway 并转发 L4 TCP/UDP 流量 | `7443/tcp`、`7444/tcp`、`8443/tcp` 及已分配 L4 端口 | [部署 OpenFlare Relay](./relay.md) |
| OpenFlared | 隧道连接器（`openflared`） | 在内网主动连接健康中继并将流量转发至内网服务 | 无入站端口；出网访问 Server 与 Relay | [部署 OpenFlared](./openflared.md) |

## 部署路径与顺序

```mermaid
flowchart TD
    Start["评估业务场景"] --> Mode{"公网代理或内网穿透"}
    Mode -->|"公网反代 / CDN / WAF"| DeployServer["1. 部署 OpenFlare Server"]
    Mode -->|"无公网 IP 服务穿透"| DeployTunnel["部署隧道组件"]

    DeployServer --> ServerDB{"选择数据库规模"}
    ServerDB -->|"测试 / 轻量单机"| ServerLite["SQLite + Redis"]
    ServerDB -->|"标准生产"| ServerProd["PostgreSQL + Redis"]
    ServerDB -->|"大流量观测与追踪"| ServerCluster["PostgreSQL + Redis + ClickHouse + Jaeger"]

    ServerLite --> DeployEdge["2. 部署 OpenFlare Edge"]
    ServerProd --> DeployEdge
    ServerCluster --> DeployEdge

    DeployTunnel --> DeployRelay["部署 OpenFlare Relay（公网主机）"]
    DeployRelay --> DeployClient["部署 OpenFlared（内网主机）"]
    DeployClient --> Finish["验证流量与节点状态"]
    DeployEdge --> Finish
```

1. **部署控制面**：按 [Server 部署](./server.md) 启动 OpenFlare Server（测试用 SQLite，生产用 PostgreSQL 与 Redis）。
2. **部署边缘网关**：按 [部署 OpenFlare Edge](./openflare-edge.md) 接入边缘节点，并在控制台分配性能策略。
3. **部署权威 DNS（可选）**：按 [部署 OpenFlare DNS](./openflare-dns.md) 部署独立解析节点并配置 NS 委派。
4. **部署隧道组件（可选）**：在公网主机部署 [OpenFlare Relay](./relay.md)，在内网主机部署 [OpenFlared](./openflared.md)。
5. **部署边缘计算（可选）**：按 [Compute 部署指南](./openflare-compute.md) 安装节点，再[导入 Wasm 并绑定域名](../guide/automation.md#6-准备和激活边缘函数部署)。
6. **规划与维护**：端口与资源规划见 [部署规划与基线](./deployment.md)，更新与回滚见 [升级与维护](./upgrade.md)。


## 节点服务账号

新版 Linux 安装脚本让 Edge、Compute、Relay、连接器和 SmartDNS 使用同一系统账号 `openflare`。同机 Edge 可以通过 Compute 私有的 Unix Socket 调用执行器。各服务仍使用原有节点凭证。

已有 Edge 和 Compute 使用新版[主机更新脚本](./upgrade.md#openflare-edge-更新)时会应用新的服务账号。其他原生安装的节点可在维护窗口执行账号迁移。脚本保留节点令牌和状态，逐个更新服务并恢复原先运行的服务。SmartDNS 已启用远程更新时，先安装新版 SmartDNS 更新脚本，以便它按 systemd 中的实际账号读取更新请求。

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/migrate-openflare-runtime-user.sh -o migrate-openflare-runtime-user.sh
sudo bash migrate-openflare-runtime-user.sh
```
