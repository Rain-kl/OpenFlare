# 部署 OpenFlare Compute

`openflare-compute` 从主控领取部署，在 Wasmtime 中运行 WASI HTTP 应用。进入 **边缘计算 → 实例管理 → 新增实例** 并选择连接方式。实例详情的 **部署与设置** 可修改连接方式、复制 Linux 安装命令和查看实例凭证。

| 连接方式 | 使用条件 |
| --- | --- |
| 接入本机 Edge（默认） | Compute 通过 Unix Socket 接入同机 Edge。其他入口可经 Edge 互联的 QUIC 会话转发调用，并在最多三跳的已授权链路中选择可用的低时延路径。 |
| 直连 | 启用 Compute 的 HTTP(S) 监听。可在控制台指定 Edge 可达的地址，留空时使用实例上报的直连地址。 |
| 中继转发 | 选择与 Tunnel 共用的中继组。Compute 主动向组内支持 Compute 接入的在线 Relay 建立 Noise 会话。Edge 使用 Relay 的 Tunnel 网关转发。 |

升级前创建的实例继续在本机和直连路径之间自动选择。已有中继实例需在实例设置中选择「中继转发」并指定中继组。

跨 Edge 调用要求主控和路径上的 Edge 均支持 Compute 转发，各跳 QUIC 链路已建立且获得授权。已配置的骨干链路可承载获准的跨组调用。Compute 继续使用本机 Socket，沿用现有安装参数。

已绑定启用站点的应用必须至少有一个就绪副本能从当前在线 Edge 访问，才能激活新版本。同机执行器通过已上报的 Socket 接入，直连和中继使用最近成功的入口探测。仍在准备时，可在「网络连通性」确认路径再重试激活。

有同版本备路时，入口先确认目标 Edge 接受流，再发送请求，因此可以在接入失败时切备。只剩一条路径时，入口在同一 QUIC 流上发送授权和请求。目标 Edge 验证授权并接通 Socket 后转交请求，入口发送请求后遇到断线不会自动重放。

## Linux 主机安装

安装包适用于 Debian 12、Ubuntu 24.04 或使用兼容 glibc 的 amd64、arm64 Linux 主机。系统需运行 systemd，并提供 `curl`、`tar`、`flock`、`sha256sum`、`awk`、`sed` 和 `sort`。Canary 和正式版选择直接读取 GitHub Release API，无需安装 JSON 工具。

在实例详情的 **部署与设置** 中选择部署版本，点击 **复制脚本**，然后在目标主机执行复制的单行命令。首次安装使用控制台提供的主控地址和实例令牌。已安装的主机会按所选版本更新并重启服务，沿用现有配置。

安装脚本默认在 `/run/openflare-compute/function.sock` 监听同机调用 socket。同机的 Edge 和 Compute 以 Linux 账号 `openflare` 运行。旧部署使用新版主机脚本分别更新 Edge 和 Compute，更新时会刷新服务账号。主控匹配主机指纹后，由 Edge 探测本机调用 socket。如需开放跨节点直连，可在 `--` 之后传入 `--direct-listen` 和 `--direct-url`（使用 HTTPS 时一并传入 `--tls-cert` 与 `--tls-key`）。

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh |
  sudo bash -s -- --server-url https://control.example.com \
    --token-file ./compute-node.token -- \
    --direct-listen 0.0.0.0:9443 \
    --direct-url https://compute.example.com:9443 \
    --tls-cert /etc/openflare-tls/fullchain.pem \
    --tls-key /etc/openflare-tls/privkey.pem
```

选择「直连」后，可以在实例编辑界面补充或覆盖上报地址。安装脚本默认选正式版，执行器参数放在 `--` 之后。安装 Canary 时在 `--` 之前加 `canary`，安装指定版本时加 `--version compute-v0.1.0`。

使用「中继转发」时，请确保所选组内的 Relay 已上线，且 Edge 能访问该 Relay 的 Tunnel 网关。主控使用 Relay 的网关地址、端口和协议下发路径，网关地址留空时使用 Relay 当前的公网地址。Compute 安装时可直接使用控制台的命令：

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh |
  sudo bash -s -- --server-url https://control.example.com \
    --token-file ./compute-node.token
```

脚本安装并启用 `openflare-compute.service`。节点令牌保存在 `/etc/openflare-compute/node.token`，执行器位于 `/opt/openflare-compute/openflare-compute`。用 `systemctl status openflare-compute` 检查服务，随后在主控确认节点上线并上报资源。

## 更新与回滚

```bash
# 更新至最高版本号的正式版
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh |
  sudo bash -s -- --update

# 切换到最近发布的 Canary
sudo /opt/openflare-compute/install-openflare-compute.sh --update canary

# 切换到指定发行版
sudo /opt/openflare-compute/install-openflare-compute.sh --update --version compute-v0.1.0
```

脚本校验归档和二进制版本后，按安装模板重写主 unit，保留启动参数、systemd drop-in 和节点令牌。新进程启动失败或控制 socket 未就绪时，脚本恢复旧二进制和 unit，再启动服务。Compute 重启后会向主控重新领取部署。

## Docker 部署

镜像 `ghcr.io/rain-kl/openflare-compute` 提供 `latest`、`canary` 和 `compute-v*` 标签。下面的 Compose 示例使用认证 HTTPS，请先让镜像内的 UID `10001` 能读取 `./compute-config` 中的 `node.token`、`fullchain.pem` 和 `privkey.pem`。

```yaml
services:
  compute:
    image: ghcr.io/rain-kl/openflare-compute:${COMPUTE_TAG:-latest}
    restart: unless-stopped
    ports:
      - "9443:9443"
    volumes:
      - ./compute-config:/etc/openflare-compute:ro
    command:
      - --server-url
      - https://control.example.com
      - --token-file
      - /etc/openflare-compute/node.token
      - --control-socket
      - /run/openflare-compute/control.sock
      - --direct-listen
      - 0.0.0.0:9443
      - --tls-cert
      - /etc/openflare-compute/fullchain.pem
      - --tls-key
      - /etc/openflare-compute/privkey.pem
```

运行 `docker compose up -d`。更新时在同一目录运行 `docker compose pull compute && docker compose up -d compute`。在 Compose 的 `.env` 中设置 `COMPUTE_TAG=canary` 或某个 `compute-v*` 标签可切换版本。

## 激活与恢复副本

站点绑定计算应用后，激活要求上线副本达到部署的就绪门槛，并覆盖所有近期在线的 Pingora Edge。每个入口需要至少一个就绪的本机内嵌执行器，或一条近期探测成功的 Unix Socket、直连或 Relay 路径。Edge 互联仍可承载现役流量，其链路观测仅证明 Edge 之间可达，暂不计入发布覆盖。切换后旧版本继续驻留 40 秒，以承接已签发的调用。撤销会立即撤下新旧版本的分配。

按资源条件放置的现役版本缺少副本时，在「边缘计算 → 应用管理 → 部署版本」选择「补齐副本」。控制面复用现役产物，保留就绪副本，在候选节点有容量时重新分配失效副本。指定执行器的版本继续使用原名单。

## 发布流程

| 触发方式 | 产物 |
| --- | --- |
| Compute 相关 PR 或 `main` 推送 | Linux 编译和现有 Rust 测试 |
| `canary` 分支推送包含 Compute、共享依赖或发布脚本改动 | GitHub 预发布 `compute-vX.Y.Z-canary.N`，镜像更新 `:canary` |
| 推送 `compute-vX.Y.Z` | GitHub 正式发布，镜像更新 `:latest` |
| 在 `main` 或 `canary` 手动运行发布流程 | 留空生成 Canary，填写已有 `compute-v*` 标签重建该版本 |

两个架构分别构建安装包，镜像使用相同的二进制。Compute 发布不会替换仓库的 Server Latest Release。正式标签决定二进制、归档和镜像的版本，无需修改 Cargo 版本。首次 Canary 基于 `components/compute/Cargo.toml` 中的初始版本，后续以当前提交可达的最高正式标签递增补丁号。

首次发布镜像后，在 GitHub Packages 将 `openflare-compute` 包设为 Public，公开节点才能匿名拉取。
