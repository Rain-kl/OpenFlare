# 部署 OpenFlare Edge

OpenFlare Edge（`openflare-edge`）是 OpenFlare 的边缘代理与安全网关，支持 Linux `amd64`/`arm64` 主机与 Docker 容器部署。双进程模型、全内存态 TLS 私钥、配置同步与自更新机制见 [OpenFlare Edge 架构设计](../design/pingora-edge-design.md)。

## 接入条件

- **控制端连通**：节点须能通过 HTTP 或 HTTPS 访问 OpenFlare Server 地址。
- **入站端口**：Linux 主机开放 `80/tcp` 与 `443/tcp`；Docker 容器内默认监听 `8080` 与 `8443`，需映射到宿主机 `80` 与 `443`。启用 Edge 互联时开放节点配置指定的 UDP 端口，默认 `19943`。内网穿透使用节点配置的 TCP 接入端口，默认 `19944`。控制台生成的 Docker 命令会映射所配置的端口。已有容器启用穿透或修改端口后，需要更新端口映射。Edge 为 Mesh UDP Socket 请求 2 MiB 接收缓冲，实际值受操作系统上限约束。
- **认证令牌**（在控制台 **边缘节点** 打开节点详情，在 **部署与设置** 的 **节点操作** 上方找到 **边缘节点部署**，可复制预填命令）：
  - **专属令牌（`node`）**：在 **边缘节点 → 节点列表** 新增节点后获取，绑定特定节点配置，推荐生产使用。
  - **发现令牌（`discovery`）**：在 **系统设置** > **OpenFlare** 获取，首次启动时自动登记为新节点。

节点详情的 **概览** 展示主机资源与 Ping 探测记录。磁盘 IO 趋势按小时展示近 24 小时的读写速率，图表上方显示这段时间的平均速率。**代理** 展示配置同步、请求趋势、请求结构、代理流量与健康事件。代理流量按 HTTP 访问日志中的请求和响应字节数汇总。证书密钥下发审计和运行消息位于 **部署与设置**，该页底部的 **节点操作** 提供强制同步、紧急隔离和删除。编辑、更新和重启入口位于详情页顶部。

## 选择安装渠道

在 **边缘节点 → 节点详情 → 部署与设置** 复制 Linux 或 Docker 命令。两条命令默认跟随主控渠道，切换「部署版本」会同时更新两条命令。**系统设置 → OpenFlare** 里的发现令牌部署命令也跟随主控。

| 主控版本 | Linux 安装脚本 | Docker 镜像 |
| --- | --- | --- |
| 正式版 | 默认安装最新正式版 | `:latest` |
| Canary、其他预发布版或 `dev` | `sudo bash install-openflare-edge.sh canary` 后接安装参数 | `:canary` |

下方示例使用正式版。独立执行脚本时，传入 `canary` 可安装预览版，传入 `--version edge-vX.Y.Z` 可指定标签，两者不能同时使用。已部署节点的更新方式见[升级与维护](./upgrade.md)。

## Linux 主机安装

### 一键安装

使用专属令牌（`--token-type node`）安装并启动 `openflare-edge.service`：

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-edge.sh -o install-openflare-edge.sh
sudo bash install-openflare-edge.sh \
  --server-url https://control.example.com \
  --token-type node \
  --ofc-peer-port 19943 \
  --token '<NODE_TOKEN>'
```

使用全局发现令牌自动注册时，将 `--token-type` 设为 `discovery`：

```bash
sudo bash install-openflare-edge.sh \
  --server-url https://control.example.com \
  --token-type discovery \
  --token '<DISCOVERY_TOKEN>'
```

本地源码仓库或解压包内可直接执行 `sudo bash scripts/install-openflare-edge.sh ...`。

### 常用安装参数

| 参数 | 说明 | 默认值 |
| --- | --- | --- |
| `--server-url URL` | OpenFlare Server 控制端地址（必填） | 无 |
| `--token TOKEN` | 节点或发现令牌（与 `--token-file` 二选一） | 无 |
| `--token-file PATH` | 从本地文件读取令牌 | 无 |
| `--token-type TYPE` | 令牌类型：`node` 或 `discovery` | `discovery` |
| `--version TAG` | 指定 `edge-v*` 发布标签（如 `edge-v0.1.6`） | 最新稳定版 |
| `--repo OWNER/NAME` | GitHub 发布仓库 | `Rain-kl/OpenFlare` |
| `--http-listen ADDR` | HTTP 监听地址 | 双栈可用时使用 `[::]:80`，否则 `0.0.0.0:80` |
| `--tls-listen ADDR` | HTTPS/TLS 监听地址（传 `none` 禁用 TLS） | 双栈可用时使用 `[::]:443`，否则 `0.0.0.0:443` |
| `--http3-listen ADDR` | 可选 HTTP/3 UDP 地址，通常与 `--tls-listen` 共用端口号但使用 UDP；需要 HTTPS/TCP | 不启用 |
| `--http3-advertise-port PORT` | 经 NAT 映射时 `Alt-Svc` 使用的外部 UDP 端口 | 监听端口 |
| `--install-dir DIR` | 二进制安装目录 | `/opt/openflare-edge` |
| `--state-dir DIR` | 状态与快照目录 | `/var/lib/openflare-edge` |
| `--offline-tls-key-file PATH` | 指向独立的 32 字节密钥文件，启用加密的离线 HTTPS 恢复 | 不启用 |
| `--offline-tls-lease-secs SEC` | 离线信任期限（1–604800 秒），需与密钥文件配合使用 | `3600` |
| `--no-service` | 仅安装文件，不创建 systemd 服务 | `false` |

### 自动双栈监听

默认安装和旧节点常规升级均在 Edge 启动时判断。原参数为 `0.0.0.0:80` 和 `0.0.0.0:443` 且系统允许双栈时，Edge 尝试同时绑定 `[::]:80` 和 `[::]:443`。任一端口预检失败就保留原 IPv4 监听。指定具体 IP、自定义端口、禁用 TLS 或使用仅 IPv6 策略时保留原配置。HTTP/3 的 UDP 监听独立配置。

旧安装无法区分手动填写的同一组通配地址和默认值。升级可能让 IPv6 客户端直接访问这两个端口，请先检查 IPv6 防火墙。若需保持 IPv4 单栈，用新版安装器显式传入 `--http-listen 0.0.0.0:80 --tls-listen 0.0.0.0:443`。直接运行新版二进制时可在 `run` 后添加 `--keep-ipv4-listeners`。自更新不会改写 systemd 服务或防火墙。

## HTTP/2 超时

TLS 协商出 HTTP/2 后，客户端须在 60 秒内发完连接前言和首个 SETTINGS 帧，否则 Edge 会关闭连接。启用 h2c 时，协议识别也计入这 60 秒。握手完成后，该时限不再限制连接寿命。

在回源之前的 HTTP/2 正文预读阶段（WAF 正文检查与站点认证登录 POST），连续 60 秒未收到非空正文数据且尚未发出响应头时，Edge 将对该流返回 408，同一连接上的其他请求可继续执行。已进入回源代理阶段的请求正文读取仍由发布版 Pingora 0.9.1 原生处理，独立读超时有待上游支持。

HTTP/2 单次响应写入的默认时限为 60 秒，匹配的站点性能规则可通过 `downstream_write_timeout` 覆盖该值。超时后 Edge 取消当前流，同一连接上的其他请求仍可继续。下载总时长可以超过单次写入时限。Edge 将本地策略响应和 Pages 静态文件拆成最多 16 KiB 的块，每次写完一块后重新计时。单次写入期间，即使客户端释放了部分流控窗口，计时也不会重置。Pages 的 OFPD 数据块仍受原有的 15 秒写入时限约束。

## 实验性 HTTP/3（QUIC）接入

HTTP/3 默认关闭。通过 `openflare-edge run --http3-listen 0.0.0.0:443` 或 Linux 安装器的 `--http3-listen 0.0.0.0:443` 显式开启；同时保留独立的 HTTPS/TCP 监听器，以提供 HTTP/2/HTTP/1.1 回退。UDP 与 TCP 可以使用相同端口号，但必须单独允许 UDP 入站。QUIC 使用当前节点已授权的 TLS 证书和内存私钥进行 TLS 1.3 握手，禁止 0-RTT。不需要为 H3 请求建立新的 HTTPS/HTTP/2 回环连接，也不需要共享的本地中继令牌；因此 HTTPS/TCP 监听地址不再因 H3 而强制限定为通配或回环地址。

只有启用 HTTPS 与 HTTP/2 的站点才允许 HTTP/3 接入并发布短期 `Alt-Svc` 通告。每个 H3 请求通过 Pingora 的 Custom Session 直接进入现有路由、SCEF/WAF、认证、Pages、缓存和源站代理组件；真实来源 IP 由 QUIC 握手确认，无须依赖私有 HTTP 头部。

声明长度的正文上限为 256 MiB，超过 64 KiB 时按流读取。Edge 校验长度后才发送成功响应。未声明长度的上传上限为 8 MiB，源站可以提前返回响应头。开启正文检查时，WAF 可能要等到收到超过 64 KiB 的数据或上传结束才放行。预读的小正文共享 32 MiB 暂存额度，最后一个切片释放时归还。

Edge 根据实际上传情况设置回源报文长度，忽略站点自定义请求头中的 `Content-Length` 和 `Transfer-Encoding`。合法的请求尾部字段会在 Edge 丢弃。长度不符或尾部含连接控制、长度、主机字段时，Edge 以 `H3_MESSAGE_ERROR` 复位请求流。读取正文超时且尚未发出响应时返回 408，超过正文上限时返回 413。若响应头已经发出，Edge 只能中止仍在传输的响应。

当前不支持 Extended CONNECT、WebTransport 和 Datagrams；停止服务时最多排空 8 秒，旧 QUIC 会话不能保证跨 `SO_REUSEPORT` 重叠更新无损迁移。启用前需在受控 staging 环境验证真实 UDP/NAT、防火墙策略和热升级行为，勿直接在生产系统启用。

Docker 容器需额外映射 `-p 443:8443/udp`，并设置 `OPENFLARE_EDGE_HTTP3_LISTEN=0.0.0.0:8443`、`OPENFLARE_EDGE_HTTP3_ADVERTISE_PORT=443`；默认部署模板**不会**自动开放 UDP 443。先在测试节点使用支持 QUIC 的客户端执行 `curl --http3-only https://<站点域名>/`，核对实际返回码、证书与访问策略；确保不支持 QUIC 时 TCP 仍能正常访问。

## 可选的离线 HTTPS 冷启动

默认仍使用纯内存 TLS 私钥；只有明确提供独立密钥文件时，才启用加密离线恢复。密钥必须是恰好 32 字节的随机二进制数据，不能使用节点令牌派生，也不能放在 Edge 状态目录中。每台节点应使用独立只读凭证，且只有 Edge 运行账户可读取。例如，在系统服务账户已经创建的主机上准备文件：

```bash
sudo install -d -o openflare -g openflare -m 0750 /etc/openflare-edge
sudo sh -c 'umask 077; openssl rand 32 > /etc/openflare-edge/offline-tls.key'
sudo chown openflare:openflare /etc/openflare-edge/offline-tls.key
sudo chmod 0400 /etc/openflare-edge/offline-tls.key
```

安装 Edge 时附加参数 `--offline-tls-key-file /etc/openflare-edge/offline-tls.key --offline-tls-lease-secs 3600`；已有系统服务应通过受控 systemd 变更流程添加参数。更新脚本保留现有 ExecStart 参数。不得将密钥写入 Git、环境变量或日志，也不得放入节点状态数据卷。

授权期限取持久化期限、最后一次控制端认证时刻加本地配置期限和证书有效期三者的最早值。重启不会延长授权；缩短本地期限立即生效，增大期限需控制端重新认证。到期后拒绝新的 TLS 握手和 HTTPS 请求，已建立的流不会被强制切断；启用此模式时禁用 TLS 会话恢复。

紧急隔离或明确撤销的节点令牌将清除缓存授权，并在可写条件下删除密文。完全离线节点无法立即获取远端撤销通知；若主机时间和磁盘状态同时回滚，或满盘/只读造成撤销标记无法持久化，没有额外可信单调存储就不能保证重启后的撤销状态。关闭功能时移除密钥参数并在独立凭证源吊销密钥，不影响默认内存模式。

## Docker 容器部署

运行官方静态镜像 `ghcr.io/rain-kl/openflare-edge`（支持 `:latest` 与 `:canary`）：

```bash
docker run -d --pull always --name openflare-edge --restart unless-stopped \
  --cap-add=NET_RAW \
  -p 19943:19943/udp -p 19944:19944/tcp \
  -p 80:8080 -p 443:8443 \
  -v openflare-edge-data:/var/lib/openflare-edge \
  -e OPENFLARE_EDGE_SERVER_URL=https://control.example.com \
  -e OPENFLARE_EDGE_TOKEN_TYPE=node \
  -e OPENFLARE_EDGE_TOKEN='<NODE_TOKEN>' \
  ghcr.io/rain-kl/openflare-edge:latest
```

默认容器在 TCP 8080、8443 上尝试双栈，任一端口预检失败则两个端口都保留 IPv4。显式设置任一监听地址会关闭这次自动选择。已有容器需拉取新镜像并重建，保留原数据卷。示例使用默认互联和穿透端口，实际映射以控制台命令为准。

**双栈监听与 AAAA 调度**：宿主机和 Docker 网络均需支持 IPv6 入站。Edge 只能读取容器内的网卡。若桥接网络没有分配公网 IPv6，即使宿主机可通过 IPv6 转发请求，SmartDNS 也不会自动发布宿主机的 IPv6。确认转发可用后，可在[编辑节点](../guide/smartdns.md#边缘节点双栈)中指定实际公网入口。

容器关键选项：

- **必须保留 `--cap-add=NET_RAW`**：用于隔离探测子进程执行原生 ICMP Ping 与路由追踪。
- **令牌文件挂载**：可用 `OPENFLARE_EDGE_TOKEN_FILE`（默认 `/run/secrets/openflare-edge-token`，需对 UID `10001` 可读）替代明文 `OPENFLARE_EDGE_TOKEN`，两者互斥。
- **可选离线 TLS**：只读挂载容器 UID 10001 可读取的独立 32 字节文件，并设置 `OPENFLARE_EDGE_OFFLINE_TLS_KEY_FILE=/run/secrets/openflare-edge-offline-tls`；可选 `OPENFLARE_EDGE_OFFLINE_TLS_LEASE_SECS=3600`。入口脚本将变量传递给二进制，默认不自动生成凭证。
- **监听与状态目录**：`OPENFLARE_EDGE_HTTP_LISTEN` 和 `OPENFLARE_EDGE_TLS_LISTEN` 可指定监听地址（TLS 设为 `none` 可禁用）。`OPENFLARE_EDGE_STATE_DIR` 默认为 `/var/lib/openflare-edge`，数据卷持久化节点身份与快照。

## 验证与卸载

检查本地进程与控制台状态：

```bash
# Linux systemd 主机
/opt/openflare-edge/current --version
sudo systemctl status openflare-edge
sudo journalctl -u openflare-edge -n 50 --no-pager

# Docker 容器
docker logs -f openflare-edge
```

在控制台 **边缘节点 → 节点列表** 确认节点在线并已同步配置版本，再按服务器规格在 **性能策略** 绑定策略。

卸载 systemd 服务与程序文件（追加 `--remove-state` 可同时清除状态目录与 GeoIP 库）：

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/uninstall-openflare-edge.sh | sudo bash
```

节点升级与回滚流程见 [升级与维护](./upgrade.md)。

## 本机计算执行器接入

执行器自身的构建、单包验证与多版本管理见 [Compute 部署指南](./openflare-compute.md#本地构建与验证执行器)。

指定计算节点上的 `openflare-edge run` 可以追加 `--compute-control-socket /绝对路径/control.sock`，与版本管理模式的执行器使用同一服务账户。主控登记准备意图后，Agent 领取任务并按授权下载部署包，执行器完成编译和实例化后由 Agent 上报就绪。Agent 定期查询已加载版本并续租，执行器重启后重新领取和加载。主控撤销分配后，Agent 回收相应版本。默认代理节点无需配置执行器。

入口与自管 `openflare-compute` 部署在同一台主机时，只要双方主机指纹一致且 Compute 已启用调用 socket，Edge 会自动通过主控下发的签名路径经本机 Unix socket 调用，无需绑定隧道。若使用 Edge Agent 托管本机执行器，则另加 `--compute-invoke-socket /绝对路径/function.sock`，再将站点绑定到计算项目。两条路径分别对应执行器的 `--control-socket` 与 `--socket`。站点请求经 Pingora 校验后，使用本机调用 socket 访问处于现役且租约有效的部署。 [站点绑定与请求限制](../guide/automation.md#将站点绑定到计算项目)

如需其他 Edge 调用此节点上的版本，须让该 Edge 与 Compute 处于同一用户并启用内网穿透：Compute 主动向接入 Edge 建立 Noise 会话，其他入口经 Edge Mesh 转发。Compute 不提供公网直连监听，迁移与参数变更见 [Compute 部署指南](./openflare-compute.md)。
