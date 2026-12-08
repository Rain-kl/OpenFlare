# 部署 OpenFlare Edge

OpenFlare Edge（`openflare-edge`）是 OpenFlare 的边缘代理与安全网关，支持 Linux `amd64`/`arm64` 主机与 Docker 容器部署。双进程模型、全内存态 TLS 私钥、配置同步与自更新机制见 [OpenFlare Edge 架构设计](../design/pingora-edge-design.md)。

## 接入条件

- **控制端连通**：节点须能通过 HTTP 或 HTTPS 访问 OpenFlare Server 地址。
- **入站端口**：Linux 主机开放 `80/tcp` 与 `443/tcp`；Docker 容器内默认监听 `8080` 与 `8443`，需映射到宿主机 `80` 与 `443`。启用 Edge 互联时开放节点配置指定的 UDP 端口，默认 `19943`。内网穿透使用节点配置的 TCP 接入端口，默认 `19944`。控制台生成的 Docker 命令会映射所配置的端口。已有容器启用穿透或修改端口后，需要更新端口映射。Edge 为 Mesh UDP Socket 请求 2 MiB 接收缓冲，实际值受操作系统上限约束。
- **认证令牌**（在控制台 **边缘节点** 打开节点详情，在 **部署与设置** 的 **节点操作** 上方找到 **边缘节点部署**，可复制预填命令）：
  - **专属令牌（`node`）**：在 **边缘节点 → 节点列表** 新增节点后获取，绑定特定节点配置，推荐生产使用。
  - **发现令牌（`discovery`）**：在 **系统设置** > **OpenFlare** 获取，首次启动时自动登记为新节点。

节点详情的 **概览** 展示主机资源与 Ping 探测记录。磁盘 IO 趋势按小时展示近 24 小时的读写速率，图表上方显示这段时间的平均速率。**代理** 展示配置同步、请求趋势、请求结构、代理流量与健康事件。代理流量按 HTTP 访问日志中的请求和响应字节数汇总。证书密钥下发审计和运行消息位于 **部署与设置**，该页底部的 **节点操作** 提供强制同步、紧急隔离和删除。编辑、更新和重启入口位于详情页顶部。

## Linux 主机安装

### 一键安装

使用专属令牌（`--token-type node`）安装并启动 `openflare-edge.service`：

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-edge.sh -o install-openflare-edge.sh
sudo bash install-openflare-edge.sh \
  --server-url https://control.example.com \
  --token-type node \
  --ofc-peer-port 19943 \
  --token '<NODE_TOKEN>' \
  --http-listen 0.0.0.0:80 \
  --tls-listen 0.0.0.0:443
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
| `--http-listen ADDR` | HTTP 监听地址 | `0.0.0.0:80` |
| `--tls-listen ADDR` | HTTPS/TLS 监听地址（传 `none` 禁用 TLS） | `0.0.0.0:443` |
| `--http3-listen ADDR` | 可选 HTTP/3 UDP 地址，通常与 `--tls-listen` 共用端口号但使用 UDP；需要 HTTPS/TCP | 不启用 |
| `--http3-advertise-port PORT` | 经 NAT 映射时 `Alt-Svc` 使用的外部 UDP 端口 | 监听端口 |
| `--install-dir DIR` | 二进制安装目录 | `/opt/openflare-edge` |
| `--state-dir DIR` | 状态与快照目录 | `/var/lib/openflare-edge` |
| `--offline-tls-key-file PATH` | 指向独立的 32 字节密钥文件，启用加密的离线 HTTPS 恢复 | 不启用 |
| `--offline-tls-lease-secs SEC` | 离线信任期限（1–604800 秒），需与密钥文件配合使用 | `3600` |
| `--no-service` | 仅安装文件，不创建 systemd 服务 | `false` |

## 实验性 HTTP/3（QUIC）接入

HTTP/3 默认关闭。仅使用单独的 `openflare-edge run --http3-listen 0.0.0.0:443` 或 Linux 安装器的 `--http3-listen 0.0.0.0:443` 显式开启（同时必须有 `--tls-listen 0.0.0.0:443`）。为保证仅本机可用的 H3 → HTTPS/HTTP/2 中继，启用 HTTP/3 时 `--tls-listen` 必须绑定通配地址（`0.0.0.0` 或 `[::]`）或回环地址（`127.0.0.1` 或 `[::1]`）；绑定指定的非回环 IP 会导致 Edge 拒绝启动。Linux 热更新期间共享状态目录中的 `http3-relay-capability.json` 权限为 `0600`，升级进程复用该能力令牌，普通启动重新生成。TLS 1.3 使用当前节点已授权的证书与内存私钥；0-RTT 禁用。QUIC 的 UDP 443 与现有 HTTPS 的 TCP 443 可以共用端口号，但必须单独允许 UDP 入站。启用后 HTTPS 响应会发出短期 `Alt-Svc` 通告，客户端不支持 QUIC 时仍使用 HTTP/2 或 HTTP/1.1。

只有在站点启用 HTTPS 和 HTTP/2 时，HTTP/3 才会为该域名协商 TLS 并发布 `Alt-Svc`；禁用站点 HTTP/2 会同时关闭其 HTTP/3 接入。流量通过经过本地认证的 HTTPS HTTP/2 回环进入原有 Pingora 安全/缓存管线，不在 QUIC 层单独维护第二套 WAF。仅接受由本地进程随机令牌认证的来源 IP，清理内部验证头部；声明长度的请求体最多允许 256 MiB 并按流转发；未声明 `Content-Length` 的请求体最多允许 8 MiB，使用全局 32 MiB 有界内存缓冲，超过上限返回 `413`，以免跨 HTTP/2 到 HTTP/1 源站时丢失正文。当前不支持 HTTP/3 的 Extended CONNECT / WebTransport、Datagrams 和客户端的 HTTP/3 Trailers；正常终止时 UDP 入口停止接收新连接，向已连接客户端发送 GOAWAY，在最多 8 秒内排空已有请求；超过时限会关闭残留连接。此机制不保证 `SO_REUSEPORT` 重叠更新时 QUIC 连接无损迁移。高负载、节点热升级与实际部署验收仍需在受控测试环境完成，勿直接在生产系统启用。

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
  -p 80:8080 -p 443:8443 \
  -v openflare-edge-data:/var/lib/openflare-edge \
  -e OPENFLARE_EDGE_SERVER_URL=https://control.example.com \
  -e OPENFLARE_EDGE_TOKEN_TYPE=node \
  -e OPENFLARE_EDGE_TOKEN='<NODE_TOKEN>' \
  ghcr.io/rain-kl/openflare-edge:latest
```

容器关键选项：

- **必须保留 `--cap-add=NET_RAW`**：用于隔离探测子进程执行原生 ICMP Ping 与路由追踪。
- **令牌文件挂载**：可用 `OPENFLARE_EDGE_TOKEN_FILE`（默认 `/run/secrets/openflare-edge-token`，需对 UID `10001` 可读）替代明文 `OPENFLARE_EDGE_TOKEN`，两者互斥。
- **可选离线 TLS**：只读挂载容器 UID 10001 可读取的独立 32 字节文件，并设置 `OPENFLARE_EDGE_OFFLINE_TLS_KEY_FILE=/run/secrets/openflare-edge-offline-tls`；可选 `OPENFLARE_EDGE_OFFLINE_TLS_LEASE_SECS=3600`。入口脚本将变量传递给二进制，默认不自动生成凭证。
- **监听与状态目录**：`OPENFLARE_EDGE_HTTP_LISTEN`（默认 `0.0.0.0:8080`）、`OPENFLARE_EDGE_TLS_LISTEN`（默认 `0.0.0.0:8443`，设为 `none` 禁用）与 `OPENFLARE_EDGE_STATE_DIR`（默认 `/var/lib/openflare-edge`）可按需覆盖；数据卷持久化节点身份与快照。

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

## 本地验证边缘函数执行器

在 Linux 上构建独立的 WASI HTTP 执行器。使用 [OpenFlare CLI](../guide/automation.md#5-生成边缘函数部署包) 生成 `deployment.zip`，用部署记录的 `package_sha256` 指定获准运行的 ZIP 摘要。

```bash
make build-compute

run_dir="$(mktemp -d)"
bin/openflare-compute \
  --package ./deployment.zip \
  --sha256 "$PACKAGE_SHA256" \
  --socket "$run_dir/function.sock"
```

从同一用户的另一终端向该 socket 发送请求，将 `run_dir` 设为上一条命令使用的目录。

```bash
curl --unix-socket "$run_dir/function.sock" http://localhost/hello
```

执行器在实例化成功后创建 socket，进程正常退出时清理 socket。此命令用于本机验证部署包。

如需从源码生成 Linux 归档，在同架构 Linux 构建机运行 `make package-compute VERSION=compute-v0.1.0`。归档位于 `dist/openflare-compute_compute-v0.1.0_linux_<arch>.tar.gz`，包含执行器、安装脚本、版本文件与 `SHA256SUMS`。正式版和 Canary 的安装方式见 [Compute 部署指南](./openflare-compute.md)。

```bash
sha256sum -c SHA256SUMS
sudo install -m 0755 openflare-compute /usr/local/bin/openflare-compute
```

### 在同一执行进程准备多个版本

使用 `--control-socket` 启动版本管理模式。`--socket` 接收调用，`--control-socket` 接收准备与回收指令。两个 socket 只供同一部署服务账户在本机访问。

```bash
bin/openflare-compute \
  --control-socket "$run_dir/control.sock" \
  --socket "$run_dir/function.sock"
```

用管理 socket 为部署 ID `42` 加载指定部署包，然后用调用 socket 向该版本发起请求。

```bash
curl --fail-with-body --unix-socket "$run_dir/control.sock" \
  -H "X-OpenFlare-Package-SHA256: $PACKAGE_SHA256" \
  --upload-file deployment.zip http://localhost/v1/deployments/42

curl --unix-socket "$run_dir/function.sock" \
  -H 'X-OpenFlare-Compute-Deployment: 42' http://localhost/hello
```

管理 socket 的 `GET /v1/deployments` 返回已加载的部署 ID。`GET /v1/deployments/{id}` 返回该版本的摘要，`DELETE /v1/deployments/{id}` 停止接收该版本的新调用，已开始的请求可在原期限内完成。默认最多驻留四个版本，同一时刻准备一个。

### 由 Edge Agent 自动准备版本

指定计算节点上的 `openflare-edge run` 可以追加 `--compute-control-socket /绝对路径/control.sock`，与版本管理模式的执行器使用同一服务账户。主控登记准备意图后，Agent 领取任务并按授权下载部署包，执行器完成编译和实例化后由 Agent 上报就绪。Agent 定期查询已加载版本并续租，执行器重启后重新领取和加载。主控撤销分配后，Agent 回收相应版本。默认代理节点无需配置执行器。

入口与自管 `openflare-compute` 部署在同一台主机时，只要双方主机指纹一致且 Compute 已启用调用 socket，Edge 会自动通过主控下发的签名路径经本机 Unix socket 调用，无需绑定隧道。若使用 Edge Agent 托管本机执行器，则另加 `--compute-invoke-socket /绝对路径/function.sock`，再将站点绑定到计算项目。两条路径分别对应执行器的 `--control-socket` 与 `--socket`。站点请求经 Pingora 校验后，使用本机调用 socket 访问处于现役且租约有效的部署。 [站点绑定与请求限制](../guide/automation.md#将站点绑定到计算项目)

如需其他 Edge 调用此节点上的版本，在节点设置中填写 Compute 直连地址，再为 `openflare-compute` 配置 `--token-file`、`--direct-listen`、`--direct-url`（使用 HTTPS 时加 `--tls-cert` 与 `--tls-key`）。令牌使用本机 Edge 的节点专属令牌，保存在仅运行账户可读的文件中。部署继续由 Edge Agent 管理。关闭直连监听后，下一次心跳上报会自动撤下直连能力。 [直连参数](../guide/automation.md#接入可直连或同机调用的计算节点)
