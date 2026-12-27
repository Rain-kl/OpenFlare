# CLI 与 MCP 自动化

通过 OAuth 或个人访问令牌接入 `openflare` CLI 与 MCP Server，自动化管理站点、WAF、节点与监控任务。

## 1. 启用 MCP 连接

进入 **系统设置** > **MCP**，保存客户端可访问的 HTTP/HTTPS Server 地址（公网建议 HTTPS；清空保存即停用）并选择一种认证方式：

| 方式 | 配置与权限规则 |
| :--- | :--- |
| OAuth（推荐） | 客户端需支持 RFC 7591 动态注册与 S256 PKCE；首次由管理员授权并勾选 Read/Write 权限组（访问令牌 15 分钟有效、刷新令牌 30 天，可点击 **撤销所有 OAuth 授权** 立即失效） |
| 个人访问令牌 | 在 **个人设置** > **访问令牌** 创建管理员令牌并附带 `Authorization: Bearer TOKEN`，可以调用 MCP 只读工具。执行写操作需要通过 OAuth 授权对应权限 |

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

### 写入重试与安全审计

CLI 的每条写命令都会携带幂等键。遇到连接中断、HTTP 408、429、500、502、503、504 或同键写入仍在执行时，CLI 最多尝试三次，每次使用同一个键。收到 429 或 503 的 `Retry-After` 时，CLI 至少等待指定时间。等待超过 10 秒时，CLI 返回该响应，由调用方决定何时重试。

同一管理员、同一操作 ID 和同一个键在首次使用后的 24 小时内共用一条写入记录。参数相同且首次结果已保存时，服务端重放该结果。参数不同时，服务端返回 `409 IDEMPOTENCY_KEY_CONFLICT`。如果收到 `OUTCOME_UNKNOWN`，请先核对目标资源和审计记录。进程崩溃、操作部分完成或结果未能保存时，同键请求仍受保护，控制面不会按超时自动重做原写入。超过 24 小时后，同一个键可以被视作新写入。

需要让 CI 在进程重启后继续同一次操作时，请在首次发送前保存随机键，后续执行时复用该键与原始参数。

```sh
openflare zone create --root-domain example.com --idempotency-key "$OPENFLARE_OPERATION_KEY"
```

使用支持幂等写入的 CLI 前，请先升级控制面。REST 客户端应发送 `Idempotency-Key`（1 到 128 个字母、数字、点、下划线或短横线），并把原操作契约的版本写成 `X-OpenFlare-Contract: idempotency-v1:<revision>`，同时保留实例校验头。重放响应带有 `X-OpenFlare-Idempotent-Replayed: true`，可使用 `X-OpenFlare-Request-Id` 查询本次尝试。

MCP 客户端可在具体的 `tools/call` HTTP 请求上携带 `Idempotency-Key`，并在重试时复用该键与参数。请先确认所有接收请求的控制面副本均已升级且代理会转发该头。成功工具结果的 `_meta` 提供 `net.arctel.openflare/request-id` 供查询，重放时还会提供 `net.arctel.openflare/idempotent-replayed: true`。

在左侧 **管理** 分组中，选择 **通知推送** 下方的 **安全审计**。这里可查询 CLI/REST 和 MCP 的写请求及失败请求，并按来源、操作 ID、状态码、重放情况和时间范围筛选。打开记录详情可查看请求 ID、授权、目标摘要和耗时。连接 IP 取自控制面直接收到的连接，经过反向代理时显示代理地址。审计记录保留 30 天，数据库中的过期记录由计划任务清理。审计保存的是允许展示的元数据、键摘要与结果状态。成功结果的重放快照单独加密保存。

## 3. 常用任务速查

> 全部 **96** 个同步对齐的 MCP 工具与 CLI 契约命令、6 个 CLI 扩展命令以及 242 原接口精简对照台账，参见 [MCP 与 CLI 操作支持矩阵](../reference/mcp-cli-support.md)。

| 任务 | CLI 命令（MCP 工具与 CLI 同步对应，前缀 `openflare_`） |
| :--- | :--- |
| 创建站点 | 先查 `zone list`/`zone create` 与 `domain create`，再执行 `site create`（直连或通过 `upstream_type` 指定 Compute/Pages/Tunnel；HTTPS 需先在 `certificate list` 确认匹配证书） |
| 局部更新与扩缩域名 | 在 `site get` 检查配置后，用 `site update` 单事务原子化执行：`--add-domain-record-ids` 增量绑定域名、`--upstreams` 更新源站，以及 HTTPS/HTTP2/缓存/请求头/限流开关 |
| 绑定 WAF 规则流 | 执行 `waf list --site-id SITE_ID` 后使用 `site set-waf`（传 `--add-flow-id`、`--remove-flow-id` 或有序列表 `--flow-ids`） |
| 配置 PoW 与认证 | 用 `site get` 查看 PoW/认证现状；用 `site set-auth` 切换 `off`/`basic`/`site`；用 `site set-pow` 开关与设置站点 PoW 参数 |
| 攻击日志与规则配置 | 用 `whitelist list`/`save`/`delete` 与 `waf attack-logs`（`--view=events|logs|request`）排查；`attack-group list`/`save` 与 `ip-group list`/`save`/`sync`/`delete` 均已同步至 CLI |
| 站点流量总览 | `site overview` 查看头部站点、请求量与状态码分布（如 `--hours 168` 查近 7 天）；全局与 Zone 流量汇总执行 `metrics traffic`，IP 维度分析执行 `logs ip-stats` |
| 节点健康、日志与监控 | 执行 `node list --include-health`（或 `--node-record-id`）、`node control`、`node metrics --include-ping`、`node-tag list`、`logs list` 与 `apply-logs list` |
| 边缘节点远程执行 | 按 [服务端部署](../deployment/server.md) 开启配置开关后使用 `exec run` 与 `exec list`（传 `--task-id` 轮询结果，需 `exec:write` / `exec:read`） |
| 性能、探测与调度延伸 | 已同步支持 `origin list`/`save`/`delete`、`performance list`/`update`/`assign`、`ping list`/`save`/`delete`、`tunnel *`、`smartdns policies`/`policy-save`/`policy-delete`/`policy-default`/`simulate`/`instances`/`instance-control`/`overview`、`cf *` 及 `topology get`/`nettools matrix`/`nettools predict` |

## 4. 关键参数与权限提示

```sh
openflare site list --search www.example.com
openflare waf list --site-id "$SITE_ID"
openflare site set-waf --site-id "$SITE_ID" --add-flow-id "$FLOW_ID"
openflare site update --site-id "$SITE_ID" --limits '{"limit_req_per_ip":"20r/s","limit_conn_per_ip":10}'
openflare node list --node-type edge_node --status online --include-health
```

- 站点写入不会修改公网 DNS 或自动签发证书；可在 `node list --node-record-id "$ID"` 检查 `detail.node.current_version` 与 `desired_site_version`（或 `config_sync: synced`）确认快照已应用。
- `site set-waf` 一次仅传 `flow_ids`、`add_flow_id` 或 `remove_flow_id` 之一；`attack-group save`（MCP `openflare_attack_group_save`）可设置 `block_threshold`（`1–1000`，默认 `70`，更新省略时保留原阈值），省略 `rule_overrides` 时保留原覆盖配置，传 `{}` 则清空。
- `site update` 的 `limits` 中传 `0` 或 `""` 表示继承默认阈值，传 `-1` / `"-1"` 表示关闭该限流；`site set-auth` 支持 `--password-stdin`，切回 `off` 会清除口令。
- WAF、攻击组、IP 组与 PoW 分别依赖 `security:read` / `security:write` 作用域；升级后已连接 OAuth 须重新授权生效。
- `site overview` 默认返回近 24 小时前 50 个站点（大结果按 `until` + `next_offset` 翻页），并可通过 `unmatched_requests` 排查未绑定域名的访问。
- `smartdns policies --policy-id "$ID"` 在 `detail` 返回完整 `config`（含决策流图与排除项）、`cname_targets` 与编译后 JDM；`smartdns policy-save` 可传 `--config`（`config.graph`）或 `--jdm-json` 创建/更新自定义策略，加 `--dry-run true` 预校验而不落库；启用含外部 CNAME 目标的策略前须确保所有未隔离 `openflare-dns` 实例已连接并支持 CNAME；`smartdns policy-delete` 仅允许删除非默认且未被 Cloudflare 分组引用的策略。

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

## 6. 部署边缘计算应用

接口接受控制台管理员会话或具备管理员权限的 `X-Access-Token`。以下路径以 `/api/v1/d/compute` 为前缀。

| 操作 | 方法与路径 | 参数 |
| --- | --- | --- |
| 创建项目 | `POST /` | JSON `name` |
| 查询项目 | `GET /` | 可选 `limit`、`before`，按 ID 降序 |
| 查看项目 | `GET /{id}` | 返回各区域的目标版本和 `intent_revision` |
| 保存运行包 | `POST /{id}/deployments` | multipart 来源字段 |
| 查看运行包历史 | `GET /{id}/deployments` | 可选 `limit`、`before` |
| 查看运行包及副本 | `GET /{id}/deployments/{deployment_id}` | 返回产物和实例实际状态 |
| 查看执行指标 | `GET /{id}/metrics` | 可选 `hours`、`deployment_id`、`node_id` |
| 部署或回滚 | `POST /{id}/deploy` | JSON `deployment_id`、`intent_revision` 和可选 `region_id` |
| 撤销部署 | `POST /{id}/revoke` | JSON `intent_revision`，清除所有区域目标 |

| `source` | 来源字段 |
| --- | --- |
| `upload`（默认） | `file` 为 WASI HTTP Component 或 OpenFlare 部署 ZIP。 |
| `url` | `url` 为产物的公网 HTTPS 地址。 |
| `github_release` | `repository` 为公开仓库的 `owner/repo`，`asset` 为完整资产名。`tag` 留空时选择最新发布。 |

调用部署接口时，以 `GET /{id}` 返回的 `intent_revision` 为准。省略 `region_id` 或传 `0` 使用主区域，选择子区域则传同一用户下区域标签的 ID。符合该区域的执行器自行下载、验证和切换。加载失败的在线实例继续服务已就绪的旧包。所有目标和正在运行的实例都释放旧包引用后，后台清理会回收旧包。

### 启动计算实例

用管理接口 `POST /api/v1/d/nodes` 创建节点，请求包含 `name` 与 `node_type: "compute_node"`。将响应中的节点令牌写入权限为 `0600` 的文件。为实例添加区域标签后，就能在应用的部署操作中选择对应区域。在内网节点启动 `openflare-compute`。先创建仅允许执行器账户访问的 socket 目录。

```bash
openflare-compute \
  --server-url https://control.example.com \
  --token-file /etc/openflare/compute-node.token \
  --control-socket /run/openflare-compute/control.sock \
  --socket /run/openflare-compute/function.sock
```

Compute 内置 Agent 上报主机资源、领取和校验部署包、续租就绪状态。主控连接由 Compute 主动建立。

在 Linux cgroup v2 下，`GET /api/v1/d/nodes/{id}` 的 `compute_capacity` 和 `compute_capacity_at` 返回执行器的容量与主控收报时间。`effective_cpu_millis: 500` 表示半个逻辑 CPU 的有效配额。`memory_available_bytes` 取主机可用内存和各级 cgroup 内存余量的最小值。调用与版本槽位分别统计，磁盘空间取执行器临时卷。样本在 `30` 秒后过期，缺少报告的心跳立即清除旧值。带本地执行器的公网 Edge 同样上报这些字段。

### 使用本机 Socket 和 Edge 接入

同机 Compute 与 Edge 的主机指纹一致，且 Edge 有权访问 Compute 的调用 Socket 时，主控下发本机 Unix Socket 路径。不同主机的 Compute 自动发现同一用户已启用单端口内网穿透的 Edge，探测并维持主备 Noise 会话。其他入口通过同一用户的 Mesh 访问这些 Edge。本机 Socket 不可用时，入口可以尝试已验证的 Edge 路径。

内置执行器可由同机 Edge Agent 管理。启动执行器时省略 `--server-url`，使用该 Edge 的节点专属令牌，并在 Edge 上配置相同的控制 Socket。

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

将该域名的流量送往公网 Edge。Edge 按站点的执行区域调用已就绪的实例。省略 `compute_region_id` 时使用主区域。部署不可用时入口返回 `503`。请求体和响应体使用流式转发，各限 `1 MiB`。站点可配置更小的请求上限。声明长度超过上限时返回 `413`，传输中发现超限时中断该流。

可为计算站点启用现有的 HTTP 缓存策略。应用返回 `Cache-Control: public, s-maxage=60` 等明确的公开缓存指令后，无身份凭据的匹配请求可命中新鲜响应。HTTP 响应缓存由各 Edge 独立管理。发布或回滚会切换缓存代次。
