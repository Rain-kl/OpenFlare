# 部署 OpenFlare Compute

`openflare-compute` 从主控领取部署，在 Wasmtime 中运行 WASI HTTP 应用。在控制台依次选择 **边缘计算 → 实例管理 → 新增实例**。实例详情的 **概览** 可查看执行器容量和主机资源，**部署与设置** 可复制 Linux 安装命令，或查看专属令牌并将其保存到本地文件。节点使用 HTTP 或 HTTPS 连接主控，公网 Edge 通过认证 HTTPS 或现有 Tunnel 访问执行器。Wasm 应用和部署版本在 **边缘计算 → 应用管理** 中维护。

## Linux 主机安装

安装包适用于 Debian 12、Ubuntu 24.04 或使用兼容 glibc 的 amd64、arm64 Linux 主机。系统需运行 systemd，并提供 `curl`、`tar`、`flock`、`sha256sum`、`awk`、`sed` 和 `sort`。Canary 和正式版选择直接读取 GitHub Release API，无需安装 JSON 工具。

公网或可直达私网节点可使用下列命令安装。TLS 证书须覆盖节点地址并受调用方 Edge 信任，PEM 证书和私钥须允许服务账户 `openflare-compute` 读取。

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh |
  sudo bash -s -- --server-url https://control.example.com \
    --token-file ./compute-node.token -- \
    --direct-listen 0.0.0.0:9443 \
    --tls-cert /etc/openflare-tls/fullchain.pem \
    --tls-key /etc/openflare-tls/privkey.pem
```

在同一节点的配置中填写直连地址，例如 `https://compute.example.com:9443`。安装脚本默认选正式版，执行器参数放在 `--` 之后。安装 Canary 时在 `--` 之前加 `canary`，安装指定版本时加 `--version compute-v0.1.0`。

节点位于 NAT 后方时，按[内网计算接入流程](../guide/automation.md#将内网计算节点接入公网-edge)绑定计算 Tunnel。使用 systemd 安装的 OpenFlared 时，让两个服务使用同一个 `openflared` 账户，并将以下执行器参数传给安装脚本。

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh |
  sudo bash -s -- --server-url https://control.example.com \
    --token-file ./compute-node.token --user openflared -- \
    --tunnel-id 42 --tunnel-call-key '<COMPUTE_CALL_KEY>'
```

在 `openflared.service` 的现有启动参数后添加 `--compute-invoke-socket /run/openflare-compute/function.sock`，再重启 `openflared`。计算节点令牌与 Tunnel 引导令牌分别提供给两个服务。

脚本安装并启用 `openflare-compute.service`。节点令牌保存在 `/etc/openflare-compute/node.token`，执行器位于 `/opt/openflare-compute/openflare-compute`。用 `systemctl status openflare-compute` 检查服务，随后在主控确认节点上线并上报资源。

## 更新与回滚

```bash
# 更新至最高版本号的正式版
sudo /opt/openflare-compute/install-openflare-compute.sh --update

# 切换到最近发布的 Canary
sudo /opt/openflare-compute/install-openflare-compute.sh --update canary

# 切换到指定发行版
sudo /opt/openflare-compute/install-openflare-compute.sh --update --version compute-v0.1.0
```

脚本校验归档和二进制版本后重启执行器，保留令牌和 systemd 配置。新进程启动失败或控制 socket 未就绪时，脚本恢复旧二进制并重新启动。Compute 重启后会向主控重新领取部署。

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

## 发布流程

| 触发方式 | 产物 |
| --- | --- |
| Compute 相关 PR 或 `main` 推送 | Linux 编译和现有 Rust 测试 |
| `canary` 分支推送包含 Compute、共享依赖或发布脚本改动 | GitHub 预发布 `compute-vX.Y.Z-canary.N`，镜像更新 `:canary` |
| 推送 `compute-vX.Y.Z` | GitHub 正式发布，镜像更新 `:latest` |
| 在 `main` 或 `canary` 手动运行发布流程 | 留空生成 Canary，填写已有 `compute-v*` 标签重建该版本 |

两个架构分别构建安装包，镜像使用相同的二进制。Compute 发布不会替换仓库的 Server Latest Release。正式标签决定二进制、归档和镜像的版本，无需修改 Cargo 版本。首次 Canary 基于 `compute/Cargo.toml` 中的初始版本，后续以当前提交可达的最高正式标签递增补丁号。

首次发布镜像后，在 GitHub Packages 将 `openflare-compute` 包设为 Public，公开节点才能匿名拉取。
