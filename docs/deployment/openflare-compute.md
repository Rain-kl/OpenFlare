# 部署 OpenFlare Compute

`openflare-compute` 从主控领取部署，在 Wasmtime 中运行 WASI HTTP 应用。进入 **边缘计算 → 实例管理 → 新增实例**，设置实例名称和标签。实例详情的 **部署与设置** 提供安装命令和实例凭证。

同机调用优先使用 Unix Socket。异机 Compute 自动发现同一用户已启用内网穿透的 Edge，并主动向它建立 Noise 连接。来自其他 Edge 的请求经 Mesh 转到已验证的接入 Edge。

Compute 不提供公网直连监听。若旧实例的 systemd unit 或启动命令仍带 `--direct-listen`、`--direct-url`、`--tls-cert`、`--tls-key`，升级后这些参数会被拒绝并导致启动失败，须先移除。请先在「节点 → Edge 详情 → 内网穿透」启用接入端口，升级实例并确认它可经 Edge 调用，再升级主控；主控升级会清除旧公网端点配置和独立 Relay 接入记录。

有备路时，入口先确认目标 Edge 接受流，再发送请求，因此可以在接入失败时切备。只剩一条路径时，入口在同一 QUIC 流上发送授权和请求。目标 Edge 验证授权并接通 Socket 后转交请求，入口发送请求后遇到断线会结束本次转发，由调用方决定如何处理。

## Linux 主机安装

安装包适用于 Debian 12、Ubuntu 24.04 或使用兼容 glibc 的 amd64、arm64 Linux 主机。系统需运行 systemd，并提供 `curl`、`tar`、`flock`、`sha256sum`、`awk`、`sed` 和 `sort`。Canary 和正式版选择直接读取 GitHub Release API，无需安装 JSON 工具。

在实例详情的 **部署与设置** 中选择部署版本，点击 **复制脚本**，然后在目标主机执行复制的单行命令。首次安装使用控制台提供的主控地址和实例令牌。已安装的主机会按所选版本更新并重启服务，沿用现有配置。

安装脚本默认在 `/run/openflare-compute/function.sock` 启用同机调用 Socket。同机的 Edge 和 Compute 以 Linux 账号 `openflare` 运行。安装脚本默认选正式版，执行器参数放在 `--` 之后。安装 Canary 时在 `--` 之前加 `canary`。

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

镜像 `ghcr.io/rain-kl/openflare-compute` 提供 `latest`、`canary` 和 `compute-v*` 标签。请先让镜像内的 UID `10001` 能读取 `./compute-config` 中的 `node.token`。

```yaml
services:
  compute:
    image: ghcr.io/rain-kl/openflare-compute:${COMPUTE_TAG:-latest}
    restart: unless-stopped
    volumes:
      - ./compute-config:/etc/openflare-compute:ro
    command:
      - --server-url
      - https://control.example.com
      - --token-file
      - /etc/openflare-compute/node.token
      - --control-socket
      - /run/openflare-compute/control.sock
```

运行 `docker compose up -d`。更新时在同一目录运行 `docker compose pull compute && docker compose up -d compute`。在 Compose 的 `.env` 中设置 `COMPUTE_TAG=canary` 或某个 `compute-v*` 标签可切换版本。

## 本地构建与验证执行器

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

如需从源码生成 Linux 归档，在同架构 Linux 构建机运行 `make package-compute VERSION=compute-v0.1.0`。归档位于 `dist/openflare-compute_compute-v0.1.0_linux_<arch>.tar.gz`，包含执行器、安装脚本、版本文件与 `SHA256SUMS`。正式版和 Canary 的安装方式见上文 [Linux 主机安装](#linux-主机安装)。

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

管理 socket 的 `GET /v1/deployments` 返回已加载的部署 ID。`GET /v1/deployments/{id}` 返回该版本的摘要，`DELETE /v1/deployments/{id}` 停止接收该版本的新调用，已开始的请求可在原期限内完成。默认最多驻留四个版本，同一时刻准备一个。由 Edge Agent 托管执行器版本时，Edge 侧的 `--compute-control-socket` / `--compute-invoke-socket` 配置见 [本机计算执行器接入](./openflare-edge.md#本机计算执行器接入)。

## 部署应用

1. 进入「边缘计算 → 应用管理」，打开应用，在页头点击「导入运行包」。选择「导入并选择部署目标」可直接配置目标，也可选「仅导入」将运行包留在版本列表中。
2. 选择执行区域，再选择区域内全部执行节点或勾选指定节点，点击「部署」。已有运行包可从「部署历史」的对应行发起部署。
3. 「部署」页列出运行包历史、对应生效区域及服务实例数，可从对应行发起部署。「概览」按执行区域显示每台实例实际服务的版本。「设置」页的「当前部署目标」集中管理每个已配置区域的执行节点范围。在「域名」绑定站点时选择执行区域。

实例收到目标后自行下载、校验并加载；加载成功的实例开始接收该版本的新请求，失败或仍在同步的实例继续服务原有版本，已签发的旧版调用可在短期授权到期前完成排空。若首次部署的区域尚无就绪实例，站点会在首个实例加载完成前返回 `503`。

在「设置」可修改应用名称及每个已配置区域的执行节点。切换为指定节点时，只有所选节点继续接收新请求，移出目标的实例会排空已签发的调用。离线的指定节点恢复后自动同步。

「设置」页可永久删除应用、部署历史和运行包。已有站点绑定时，先从「域名」页打开对应站点并修改回源设置。

在应用页头可停止、启动或重启整个应用。停止会撤出全部区域的服务路由，保留部署版本、目标节点和域名绑定。目标可以在停止期间调整，点击「启动应用」后按当前目标加载。重启会让目标节点重新加载各自版本，期间可能短暂返回 `503`。计算节点会在下一次同步后执行操作。

在应用详情的「运行日志」页点击「开始接收」，然后请求应用域名，即可查看应用在 Wasmtime 中写入的 `stdout` 和 `stderr`。每条记录带有计算节点、部署版本和时间，主控只做实时转发。执行器使用有界内存缓冲，繁忙时可能丢弃部分输出。需要查看共享 Docker 执行器自身的启动或连接日志时，在部署机器执行 `docker compose logs -f compute`。

应用运行日志需要升级计算执行器及其管理 Agent。独立 Compute 部署只需升级 `openflare-compute`，由 Edge 管理的执行器还需升级 `openflare-edge`。

当旧运行包已被替换且不再被任何区域或排空中的实例引用时，主控在系统清理任务中回收包文件，保留部署历史与摘要。需要再次部署已清理版本时，重新上传运行包。

将承载 Compute 站点的 Edge 升级到支持按区域滚动路由的版本后，即可使用子区域与零阻塞滚动切换；旧版 Edge 会基于主区域（`region_id = 0`）已切换成功的实例继续获取路由。现有 Compute 实例连接设置保持不变。

## 发布流程

| 触发方式 | 产物 |
| --- | --- |
| Compute 相关 PR 或 `main` 推送 | Linux 编译和现有 Rust 测试 |
| `canary` 分支推送包含 Compute、共享依赖或发布脚本改动 | GitHub 预发布 `compute-vX.Y.Z-canary.N`，镜像更新 `:canary` |
| 推送 `compute-vX.Y.Z` | GitHub 正式发布，镜像更新 `:latest` |
| 在 `main` 或 `canary` 手动运行发布流程 | 留空生成 Canary，填写已有 `compute-v*` 标签重建该版本 |

两个架构分别构建安装包，镜像使用相同的二进制。Compute 发布不会替换仓库的 Server Latest Release。正式标签决定二进制、归档和镜像的版本，无需修改 Cargo 版本。首次 Canary 基于 `components/compute/Cargo.toml` 中的初始版本，后续以当前提交可达的最高正式标签递增补丁号。

首次发布镜像后，在 GitHub Packages 将 `openflare-compute` 包设为 Public，公开节点才能匿名拉取。
