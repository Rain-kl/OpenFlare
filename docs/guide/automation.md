# CLI 与 MCP 自动化

通过 OAuth 或个人访问令牌接入 `openflare` CLI 与 MCP Server，自动化管理站点、WAF、节点与监控任务。

## 1. 启用 MCP 连接

进入 **系统管理** > **系统设置** > **MCP**，保存客户端可访问的 HTTP/HTTPS Server 地址（公网建议 HTTPS；清空保存即停用）并选择一种认证方式：

| 方式 | 配置与权限规则 |
| :--- | :--- |
| OAuth（推荐） | 客户端需支持 RFC 7591 动态注册与 S256 PKCE；首次由管理员授权并勾选 Read/Write 权限组（访问令牌 15 分钟有效、刷新令牌 30 天，可点击 **撤销所有 OAuth 授权** 立即失效） |
| 个人访问令牌 | 在 **个人设置** > **访问令牌** 创建管理员令牌并附带 `Authorization: Bearer TOKEN`，默认拥有全部 MCP 工具权限 |

调用 `openflare_connection_info` 可校验实例 ID 与当前权限。反向代理须将 `/mcp`、`/.well-known/`、`/oauth/automation/`、`/automation/` 及 API 前缀转发至控制面并保留 `Host` 头；多副本部署须共享数据库与至少 32 字节的 `session_secret`（详见 [轮换 Session Secret](./session-secret-rotation.md)）。

## 2. 安装并登录 CLI

从 [OpenFlare Releases](https://github.com/Rain-kl/OpenFlare/releases) 下载 `openflare_cli_*` 加入 `PATH`（或运行 `go build -o bin/openflare ./cmd/openflare`；Linux 桌面依赖 Secret Service keyring）：

```sh
openflare auth login --server https://openflare.example.com
openflare connection info
openflare operations list
openflare site create --help
```

多环境可通过 `--profile <name>` 隔离凭据；对象或数组参数传入 JSON，ID 字段一律使用字符串。

## 3. 常用任务速查

| 任务 | CLI 命令（MCP 工具统一前缀 `openflare_`） |
| :--- | :--- |
| 创建站点 | 先查 `zone list`/`zone create` 与 `domain create`，再执行 `site create`（HTTPS 需先在 `certificate list` 确认匹配证书） |
| 绑定附加域名 | 查询 `site list` 与 `domain list`/`domain create` 后执行 `site bind-domain` |
| 更新直连回源 | 用 `site set-upstreams` 传入完整上游列表（省略 `origin_host` 保留原值） |
| 局部更新路由配置 | 先执行 `site get-settings`，再用 `site patch-settings` 增量修改开关、TLS、跳转、缓存、请求头或限流 |
| 绑定 WAF 规则流 | 执行 `waf list --site-id SITE_ID` 后使用 `site set-waf` 绑定或解绑 |
| 配置 PoW 与站点认证 | 用 `site get-pow`/`site set-pow` 管理 PoW；用 `site set-auth` 切换 `off` / `basic` / `site`（`site` 需 HTTPS） |
| 管理攻击规则组 | 执行 `attack-group list` / `create` / `update` / `delete`（已被 WAF 流引用的规则组不可删除） |
| 查看 IP 组 | `ip-group list` 检查数量与同步状态，`ip-group get` 读取成员明细 |
| 站点流量总览 | `site overview` 查看头部站点、请求量与状态码分布（如 `--hours 168` 查近 7 天） |
| 查日志与节点监控 | 执行 `logs list`、`metrics traffic`（`--with-trends=false` 仅返回汇总）、`node health`、`node metrics` 与 `node ping` |
| 管理延迟探测任务 | 执行 `ping list` / `create` / `update` / `delete` / `reorder`（需 `ping:read` / `ping:write`） |
| 边缘节点远程执行 | 按 [服务端部署](../deployment/server.md) 开启配置开关后使用 `exec run` / `exec get` / `exec list`（需 `exec:write` / `exec:read`） |
| 调优性能策略 | 执行 `performance list` 查看策略并由 `performance set` 更新参数 |

## 4. 关键参数与权限提示

```sh
openflare site list --search www.example.com
openflare waf list --site-id "$SITE_ID"
openflare site set-waf --site-id "$SITE_ID" --flow-id "$FLOW_ID" --bound=true
openflare site set-pow --site-id "$SITE_ID" --enabled=true
openflare site patch-settings --site-id "$SITE_ID" --limits '{"limit_req_per_ip":"20r/s","limit_conn_per_ip":10}'
openflare node health --node-type edge_node --status online
```

- 站点写入不会修改公网 DNS 或自动签发证书；可在 `node get` 对比 `current_version` 与 `desired_site_version`（或 `node health` 的 `config_sync: synced`）确认快照已应用。
- `site set-waf` 保留现有流顺序且不改动启用状态；`attack-group update` 省略 `rule_overrides` 时保留原覆盖配置，传 `{}` 则清空。
- `site patch-settings` 的 `limits` 中传 `0` 或 `""` 表示继承默认阈值，传 `-1` / `"-1"` 表示关闭该限流；`site set-auth` 支持 `--password-stdin`，切回 `off` 会清除口令。
- WAF、攻击组、IP 组与 PoW 分别依赖 `security:read` / `security:write` 作用域；升级后已连接 OAuth 须重新授权生效。
- `site overview` 默认返回近 24 小时前 50 个站点（大结果按 `until` + `next_offset` 翻页），并可通过 `unmatched_requests` 排查未绑定域名的访问。

## 5. 生成边缘函数部署包

在开发机或现有 CI 编译 `wasi:http/proxy` Component，再使用 OpenFlare CLI 生成 ZIP。两个命令均可离线执行，并将部署清单输出为 JSON。

```sh
openflare compute pack target/wasm32-wasip2/release/handler.wasm deployment.zip
openflare compute verify deployment.zip
```

`pack` 生成包含 `openflare.json` 和 `handler.wasm` 的部署包，目标文件已存在时返回错误。`verify` 检查 ZIP 成员、组件大小和 SHA-256。可调用状态由执行器加载、链接和探测后确认。

### 测量计算节点的单线程性能

使用 WASI SDK 34.0 的 `clang` 在 CoreMark `v1.01` 源码目录构建固定基准件。该源码标签对应提交 `cfa9ab377835911f23d9b0831c7be302ed1f58de`。 [CoreMark 源码](https://github.com/eembc/coremark/tree/v1.01) · [WASI SDK 34.0](https://github.com/WebAssembly/wasi-sdk/releases/tag/wasi-sdk-34)

```sh
"$WASI_SDK_PATH/bin/clang" --target=wasm32-wasip2 -O3 \
  -DSEED_METHOD=SEED_ARG -DITERATIONS=0 -DMULTITHREAD=1 \
  -DFLAGS_STR='"-O3 --target=wasm32-wasip2"' -I. -Ilinux \
  core_list_join.c core_main.c core_matrix.c core_state.c core_util.c \
  linux/core_portme.c -Wl,--strip-all -o coremark.wasm
```

将生成的 `coremark.wasm` 复制到计算节点，在执行器使用的 CPU 配额与亲和性约束下运行。选择节点空闲时测量，避免其他负载占用测试 CPU。

```sh
openflare-compute benchmark --component ./coremark.wasm
```

命令验证基准件 SHA-256，运行 CoreMark 的两组标准种子并验证正确性，每组计时至少 10 秒。输出 JSON 包含 `profile`、`iterations_per_second`、编译耗时和测量时间。比较节点时使用相同的 `profile`。

在执行器账户下使用 `--output /var/lib/openflare-compute/benchmark.json` 保存结果，确保该目录已存在并仅允许受信账户写入。启动受管执行器时传入 `--benchmark-report /var/lib/openflare-compute/benchmark.json`，后续心跳自动加载该文件。基准进程和执行器须在同一台机器上使用相同的亲和性和 CPU 配额。结果超过 7 天，或架构、基准配置、有效毫核和亲和性核数发生变化时，心跳只上报容量。管理员可从节点详情的 `compute_capacity.benchmark` 读取当前有效结果。

## 6. 准备和激活边缘函数部署

发布接口沿用控制台管理员会话，也接受具备管理员权限的 `X-Access-Token`。以下路径以 `/api/v1/d/compute` 为前缀。

| 操作 | 方法与路径 | 参数 |
| --- | --- | --- |
| 新建项目 | `POST /` | JSON `name` |
| 查询项目 | `GET /` | 可选 `limit`、`before`，按 ID 降序 |
| 查看项目 | `GET /{id}` | 返回现役与待发布版本 |
| 导入部署 | `POST /{id}/deployments` | multipart 来源字段，另选 `executor_node_id` 或 `placement` |
| 查询历史与租约 | `GET /{id}/deployments` | 可选 `limit`、`before`，按部署 ID 降序 |
| 查看执行指标 | `GET /{id}/metrics` | 可选 `hours`、`deployment_id`、`node_id` |
| 查看版本与副本 | `GET /{id}/deployments/{deployment_id}` | 返回产物来源及节点准备状态 |
| 准备版本或回滚目标 | `POST /{id}/prepare` | JSON `deployment_id` 和当前 `intent_revision` |
| 激活已就绪版本 | `POST /{id}/activate` | JSON `deployment_id` 和准备操作返回的 `intent_revision` |
| 撤销项目部署 | `POST /{id}/revoke` | JSON `intent_revision`，同时清除候选和现役部署 |

| `source` | 来源字段 |
| --- | --- |
| `upload`（默认） | `file` 为 WASI HTTP Component 或 OpenFlare 部署 ZIP。 |
| `url` | `url` 为可直接获取产物的公网 HTTPS 地址。部署历史只保存来源协议和主机。 |
| `github_release` | `repository` 为公开仓库的 `owner/repo`，`asset` 为完整资产名。`tag` 留空时选择最新发布。 |

导入只创建历史记录。三个入口都保存同一种部署包，后续准备和回滚使用已保存的字节。项目的初始 `intent_revision` 为 `0`。准备指定版本后，获准的节点从 Agent 配置清单读取任务，按项目、部署及 `revision` 下载部署包。执行进程先领取 `attempt`，校验、加载并探测成功后上报 `ready` 和递增的 `sequence`。主控为最新就绪报告续租 30 秒。激活时若准备意图已更新或租约已过期，接口返回 `409`。重新准备历史部署后沿同一流程完成回滚。

可为 [指定节点配置自动准备](../deployment/openflare-edge.md#由-edge-agent-自动准备版本)。`GET /{id}/deployments` 的 `preparation.ready_until` 表示当前租约截止时间。

### 按资源条件选择计算节点

控制台中的「分组」对应 `network_group`。设置后只从指定分组选择实例。留空时可从所有分组中筛选，自动部署多个副本时优先选择不同分组的实例。

上传时把 JSON 写入 multipart 的 `placement` 字段。以下条件从 `compute_node` 中选一台，要求有效 CPU 至少 `1000` 毫核，可用内存至少 `256 MiB`，CoreMark 至少 `12000` 次迭代每秒。

```json
{
  "node_type": "compute_node",
  "min_effective_cpu_millis": 1000,
  "min_memory_available_bytes": 268435456,
  "min_coremark_score": 12000
}
```

`node_type` 可为 `compute_node` 或 `edge_node`。还可设置 `network_group`、`min_affinity_cores`、`min_temporary_free_bytes` 和 `min_temporary_free_inodes`。资源下限省略时为 `0`。独立计算候选须有已启用的计算 Tunnel，或配置直连地址并已上报监听状态。`prepare` 从容量样本有效且有空余版本槽的候选中优先选择可用内存较多的节点。现役部署和有效的准备预留共同占用版本槽。暂时没有合格容量时返回 `409 computeCapacityUnavailable`，发布意图保持原修订号，可直接重试。

两类节点均可设置 `replicas`（`1` 至 `4`），并用 `min_ready` 指定激活所需的就绪副本数。多个 Edge 副本须各自提供已启用的 Compute HTTPS 入口。省略 `min_ready` 时须等全部副本就绪。可用 `executor_node_ids` 指定有序名单。指定名单时，副本数默认为名单长度，显式填写 `replicas` 时须与名单长度一致。`prepare` 必须一次为全部副本预留成功。预留有效期为 `2` 分钟，过期后再次 `prepare` 会生成新的准备修订。部署历史通过 `replicas` 显示各节点的修订、准备尝试及租约，`executor_node_id` 和 `preparation` 继续显示首选节点及其状态。

### 让内网计算节点准备部署

用管理接口 `POST /api/v1/d/nodes` 创建节点，请求包含 `name` 与 `node_type: "compute_node"`。将响应中的节点令牌写入权限为 `0600` 的文件。上传部署时，`executor_node_id` 使用该节点的数字 `id`。在内网节点启动 `openflare-compute`。先创建仅允许执行器账户访问的 socket 目录。

```bash
openflare-compute \
  --server-url https://control.example.com \
  --token-file /etc/openflare/compute-node.token \
  --control-socket /run/openflare-compute/control.sock \
  --socket /run/openflare-compute/function.sock
```

Compute 内置 Agent 上报主机资源、领取和校验部署包、续租就绪状态。主控连接由 Compute 主动建立。

在 Linux cgroup v2 下，`GET /api/v1/d/nodes/{id}` 的 `compute_capacity` 和 `compute_capacity_at` 返回执行器的容量与主控收报时间。`effective_cpu_millis: 500` 表示半个逻辑 CPU 的有效配额。`memory_available_bytes` 取主机可用内存和各级 cgroup 内存余量的最小值。调用与版本槽位分别统计，磁盘空间取执行器临时卷。样本在 `30` 秒后过期，缺少报告的心跳立即清除旧值。带本地执行器的公网 Edge 同样上报这些字段。

### 接入可直连或同机调用的计算节点

`openflare-compute` 启动后会主动自检可用路径，并按 **本机 Unix Socket（优先级最高）→ 直连 HTTP(S) → 中继内网穿透（兜底）** 的顺序接入：

1. **同机 Unix Socket（优先级最高）**：当 Compute 与 Edge 处于同一主机（主机指纹 `host_fingerprint` 一致，可通过 `--host-fingerprint` 覆盖）且 Compute 通过 `--socket`（或 `--invoke-socket`）提供调用 socket 时，Compute 自检通过后上报主控。主控向同机 Edge 下发 `local_unix` 签名路径。
2. **直连 HTTP(S)（次优先级）**：在「边缘计算 → 实例管理」的新增或编辑表单中填写 `compute_direct_url`（支持 HTTP 或 HTTPS），或在启动 `openflare-compute` 时传入 `--direct-listen` 与 `--direct-url`。若使用 HTTPS，可同时配置 `--tls-cert` 与 `--tls-key`（证书须覆盖节点地址并受 Edge 信任）；若使用明文 HTTP，控制台会提示传输加密风险，是否采用由部署环境决定。

```bash
openflare-compute \
  --server-url https://control.example.com \
  --token-file /etc/openflare/compute-node.token \
  --control-socket /run/openflare-compute/control.sock \
  --socket /run/openflare-compute/function.sock \
  --direct-listen 0.0.0.0:9443 \
  --direct-url https://compute-us.example.com:9443 \
  --tls-cert /etc/openflare/compute-fullchain.pem \
  --tls-key /etc/openflare/compute-key.pem
```

以上命令用于独立计算节点。由同机 Edge Agent 管理时，省略 `--server-url`，使用该 Edge 的节点专属令牌，并在 Edge 上指定同一个控制 socket。Compute 上报自检结果并准备版本后，调用方 Edge 收到短期调用授权。控制 socket 仅留在本机。更新节点时将 `compute_direct_url` 设为空字符串并停止 `--direct-listen` 可撤下直连入口。

### 将内网计算节点接入公网 Edge

当存在在线公网 Edge 无法通过同机 Unix Socket 或直连 HTTP(S) 访问该 Compute 实例时（例如未开放直连端口、位于 NAT 后方，或 Edge 实测直连失败），Compute 会自动启用中继内网穿透路径，无需绑定常规 Tunnel 或部署 `openflared`：

1. 在 Relay 主机上为已有 Gateway 配置反代或监听地址。Relay 可用 `--gateway-bind-ip 127.0.0.1` 监听本机，通过 `POST /api/v1/d/tunnel-relays` 或 `/api/v1/d/tunnel-relays/{id}/update` 设置 `compute_gateway_url`（如 `https://relay.example.com:443` 或内网 HTTP 地址）。该字段是对外通告地址，本机 Gateway 端口仍由 Relay 的 `--gateway-port` 指定。
2. 启动内网节点上的 `openflare-compute`，配置 `--control-socket`、`--server-url` 和 `--token-file`（同机需要 Unix socket 时可加 `--socket`）。
3. 主控在心跳中通知 Compute 当前需要中继兜底，并下发具备 `compute-ingress-v1` 能力的候选 Relay 列表。Compute 并发探测各 Relay 的 Noise 传输端口与 Gateway 健康端点后，调用 `POST /api/v1/agent/compute/relays/negotiate` 协商租约，并直接建立到 Relay 的 Rathole Noise 会话。
4. 准备并激活分配到该内网节点的部署，将站点绑定到计算项目。控制面收到 Relay 对该 Noise 会话的存活确认及执行器就绪租约后，向 Edge 下发排序后的可用路径。当后续存在同机 Unix Socket 或直连恢复覆盖全部在线 Edge 时，Compute 会自动停止多余的中继会话。

普通站点代理和 TCP/UDP 服务继续使用常规 `openflared` 隧道。Compute 的每条路径均签发最长 25 秒的独立 Ed25519 调用授权与探测授权，Edge 按健康观测与优先级自动选择路径。

### 将站点绑定到计算项目

通过管理员会话在 `POST /api/v1/d/proxy-routes` 新建站点，或用 `POST /api/v1/d/proxy-routes/{id}/update` 更新现有站点。向站点配置加入 `upstream_type: "compute"` 和 `compute_project_id`，并按现有流程发布站点配置。域名、证书和访问控制沿用站点设置。无需填写外部源站。

```json
{
  "site_name": "my-function",
  "zone_domain_ids": [12],
  "enabled": true,
  "enable_https": true,
  "upstream_type": "compute",
  "compute_project_id": 42
}
```

将该域名的流量送往公网 Edge。Edge 根据现役部署的就绪状态，按本机 Unix Socket、直连 HTTP(S)、中继内网穿透顺序调用执行器。待发布版本完成准备后，使用前面的激活接口切换。部署不可用时入口返回 `503`。请求体和响应体使用流式转发，各限 `1 MiB`。站点可配置更小的请求上限。声明长度超过上限时返回 `413`，传输中发现超限时中断该流。

可为计算站点启用现有的 HTTP 缓存策略。应用返回 `Cache-Control: public, s-maxage=60` 等明确的公开缓存指令后，无身份凭据的匹配请求可命中新鲜响应。OFC 后端和公开响应组共享沿用站点授权。发布或回滚会切换缓存代次。
