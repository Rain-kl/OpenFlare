# 部署 OpenFlare Compute

`openflare-compute` 从主控领取部署，在 Wasmtime 中运行 WASI HTTP 应用。进入 **边缘计算 → 实例管理 → 新增实例** 并选择连接方式。实例详情的 **部署与设置** 可修改连接方式、复制 Linux 安装命令和查看实例凭证。

| 连接方式 | 使用条件 |
| --- | --- |
| 接入本机 Edge（默认） | Compute 通过 Unix Socket 接入同机 Edge。其他入口可经 Edge 互联的 QUIC 会话转发调用，并在最多三跳的已授权链路中选择可用的低时延路径。 |
| 直连 | 启用 Compute 的 HTTP(S) 监听。可在控制台指定 Edge 可达的地址，留空时使用实例上报的直连地址。 |
| 中继转发 | 选择与 Tunnel 共用的中继组。Compute 主动向组内支持 Compute 接入的在线 Relay 建立 Noise 会话。Edge 使用 Relay 的 Tunnel 网关转发。 |

升级前创建的实例继续在本机和直连路径之间自动选择。已有中继实例需在实例设置中选择「中继转发」并指定中继组。

跨 Edge 调用要求主控和路径上的 Edge 均支持 Compute 转发，各跳 QUIC 链路已建立且获得授权。已配置的骨干链路可承载获准的跨组调用。Compute 继续使用本机 Socket，沿用现有安装参数。

新版 Compute 会自动发现同一用户已启用内网穿透并支持 Compute 接入的 Edge。可在「节点 → Edge 详情 → 内网穿透」设置接入端口。Compute 在异机部署时只需配置主控地址和令牌。它向接入 Edge 发起 Noise 连接，其他入口复用 Mesh 转发。同机调用优先走 Unix Socket。升级期间，可先启用并验证新接入，再撤掉独立 Relay 或直连设置。

有备路时，入口先确认目标 Edge 接受流，再发送请求，因此可以在接入失败时切备。只剩一条路径时，入口在同一 QUIC 流上发送授权和请求。目标 Edge 验证授权并接通 Socket 后转交请求，入口发送请求后遇到断线会结束本次转发，由调用方决定如何处理。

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

## 部署应用

1. 进入「边缘计算 → 应用管理 → 部署」，导入运行包。运行包入库后可用于任何属于应用所有者的执行区域。
2. 点击该运行包所在行的「部署」，选择执行区域并确认。主区域匹配没有区域标签的 Compute 实例，也可以选一个子区域标签。
3. 在应用的「域名」页绑定站点时选择执行区域。部署表列出每个版本正在服务的实例数，应用概览显示各区域的目标版本。

实例收到目标后自行下载并加载，加载成功的实例开始接收该版本的新请求。仍在加载的实例继续运行旧版，已经签发的旧版调用可以在授权到期前完成。某入口只连得上仍在运行旧版的实例时，该入口继续使用旧版。若首次部署的区域尚无可用实例，站点会在首个实例就绪前返回 `503`。

当旧包已被替换、各区域均不再引用、实例调用已排空后，主控在系统清理任务中回收运行包。部署历史仍显示版本和摘要。需要再次部署已清理的版本时，重新上传运行包。

先将承载 Compute 站点的 Edge 升级到支持按区域路由的版本，再用「部署」切换应用。旧版 Edge 只能读取旧路由。现有 Compute 实例的连接设置继续用于接入。

## 发布流程

| 触发方式 | 产物 |
| --- | --- |
| Compute 相关 PR 或 `main` 推送 | Linux 编译和现有 Rust 测试 |
| `canary` 分支推送包含 Compute、共享依赖或发布脚本改动 | GitHub 预发布 `compute-vX.Y.Z-canary.N`，镜像更新 `:canary` |
| 推送 `compute-vX.Y.Z` | GitHub 正式发布，镜像更新 `:latest` |
| 在 `main` 或 `canary` 手动运行发布流程 | 留空生成 Canary，填写已有 `compute-v*` 标签重建该版本 |

两个架构分别构建安装包，镜像使用相同的二进制。Compute 发布不会替换仓库的 Server Latest Release。正式标签决定二进制、归档和镜像的版本，无需修改 Cargo 版本。首次 Canary 基于 `components/compute/Cargo.toml` 中的初始版本，后续以当前提交可达的最高正式标签递增补丁号。

首次发布镜像后，在 GitHub Packages 将 `openflare-compute` 包设为 Public，公开节点才能匿名拉取。
