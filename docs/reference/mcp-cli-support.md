# MCP 与 CLI 操作支持矩阵

本文记录 OpenFlare MCP Server（`/mcp`）与运维 CLI（`openflare`）当前支持的操作清单、协议与认证差异，以及相对控制面全部功能域的覆盖情况，供集成评估与后续演进对照维护。

| 基线项 | 源码位置 / 统计 |
| :--- | :--- |
| 契约唯一真源 | [`internal/automationcontract/catalog.json`](../../internal/automationcontract/catalog.json)（由 `internal/apps/openflare/automation/` 中的 `@x-automation` Swagger 注解生成） |
| CLI 实现入口 | [`cmd/openflare/`](../../cmd/openflare/) |
| 控制面基线对照 | [`internal/router/v1/`](../../internal/router/v1/) |
| 核对日期 | 2026-12-07（基于源码静态核对：契约共 41 个操作，含 23 个只读、18 个写入，另有 6 个 CLI 扩展命令） |

> 关于 `openflare` CLI、MCP 的接入配置与常见操作示例，参见[CLI 与 MCP 自动化](../guide/automation.md)；关于服务端及边缘节点二进制（`openflare-server`、`openflare-edge`、`openflare-dns`、`openflared`）的启动与构建命令，参见[命令与脚本参考](./cli.md)。

---

## 1. 控制面功能域覆盖概览

OpenFlare 控制面包含 16 个主要功能域。当前 MCP 与 `openflare` CLI 通过同一份自动化契约暴露 **41** 个远程操作，整体覆盖集中在**站点反向代理、基础域名、WAF/PoW、节点观测、延迟探测、远程执行与性能策略** 7 个核心运维域；边缘计算（仅本地打包/校验）、Pages、隧道、SmartDNS、Cloudflare 自动指向、网络诊断工具与平台系统管理尚未接入。

| 控制面功能域 | 控制面接口前缀 | 支持状态 | MCP 工具 | `openflare` CLI | 已有能力与主要缺口 |
| :--- | :--- | :--- | :---: | :---: | :--- |
| 连接与契约发现 | `/api/v1/automation/*` | **已覆盖** | 1 | 5 | 共享 `connection info`；CLI 额外提供 `auth login/logout` 与 `operations list/describe`。缺少审计日志查询与 OAuth 授权吊销操作 |
| 域名区与域名（Zones & Domains） | `/api/v1/d/zones` | **部分支持** | 4 | 4 | 支持 Zone/Domain 查询与创建；**缺少** Zone 编辑/删除/概览统计，以及 Domain 更新（换绑/解绑证书）、删除与未绑定域名清理 |
| 站点与源站（Sites & Origins） | `/api/v1/d/proxy-routes`、`/d/origins` | **部分支持** | 7 | 7 | 支持列表、流量概览、直连站点创建、追加绑定域名、直连上游替换、设置读取与增量修改；**仅支持 `direct` 站点**，**缺少**站点删除、域名解绑、Tunnel/Pages/Compute 站点创建及共享源站池（`origins`）CRUD |
| TLS 证书、ACME 与 DNS 账号 | `/api/v1/d/tls-certificates`、`/d/dns-accounts` | **极少支持** | 1 | 1 | 仅支持 `certificate list`（不含私钥与 PEM 内容）；**缺少**证书详情/内容、创建/导入/删除、ACME 申请/续期/吊销轮换及 DNS 托管账号 CRUD |
| 安全防护（WAF、攻击组、IP 组、PoW、认证） | `/api/v1/d/waf`、`/d/pow` | **部分支持** | 11 | 11 | 支持攻击组完整 CRUD、WAF 流列表与单流绑定、PoW 读写、站点认证配置及 IP 组只读查看；**缺少** WAF 流创建/图编排/删除、IP 组写入与同步、全局请求白名单 CRUD 及攻击事件/日志查询 |
| 边缘节点与远程执行（Nodes & Exec） | `/api/v1/d/nodes`、`/d/remote-exec`、`/d/node-tags` | **部分支持** | 7 | 7 | 支持节点列表/详情/健康检查、`node metrics` 与 `exec run/list/get`；`node_type` 过滤枚举仅开放 `edge_node`。**缺少**节点创建/编辑/删除、引导令牌轮换、隔离/解封、强制同步/重启/Agent 升级、实时运行日志流、区域标签及 Exec 任务删除 |
| 延迟探测（Ping Tasks & Metrics） | `/api/v1/d/ping-tasks`、`/d/nodes/:id/ping-records` | **基本覆盖** | 6 | 6 | 支持探测任务完整 CRUD、排序及单节点 Ping 统计查询（`node ping`）；**缺少**批量更新与批量删除 |
| 访问日志与流量指标 | `/api/v1/d/access-logs`、`/d/apply-logs`、`/d/dashboard` | **部分支持** | 2 | 2 | 支持 `logs list`（剥离 query 与 User-Agent）与 `metrics traffic`；**缺少**日志折叠、IP 聚合/趋势/分析、日志清理、下发记录（`apply-logs`）及控制台实时事件流 |
| 性能策略（Performance Policies） | `/api/v1/d/performance-policies` | **部分支持** | 2 | 2 | 支持策略与参数元数据查看、单参数修改；**缺少**策略创建/删除及策略向节点的分配（`assign`） |
| 边缘计算（Edge Compute） | `/api/v1/d/compute` | **仅本地工具** | 0 | 2 | CLI 提供离线 `compute pack` 与 `compute verify`；**缺少**计算项目 CRUD、部署包上传/拉取、部署/回滚/撤销、运行时配置与执行日志/指标 |
| Pages 静态托管 | `/api/v1/d/pages` | **未支持** | 0 | 0 | 无项目、源码同步、部署上传/激活/删除及文件列表能力 |
| 内网穿透与隧道（Tunnels） | `/api/v1/d/tunnels` | **未支持** | 0 | 0 | 无隧道 CRUD、令牌轮换、隔离/更新、连接器吊销、拓扑及 L4/L7 服务管理能力 |
| SmartDNS 智能权威解析 | `/api/v1/d/smartdns` | **未支持** | 0 | 0 | 无全局设置、NS 委派校验、实例管理、调度策略 CRUD 及解析模拟能力 |
| Cloudflare 集成与指向 | `/api/v1/d/cloudflare` | **未支持** | 0 | 0 | 无连接配置、指向分组与成员管理、批量迁移及代理开关能力 |
| 网络诊断与质量情报 | `/api/v1/d/network-tools` | **未支持** | 0 | 0 | 无 Ping/Traceroute/Compute Probe 一次性任务、DNS 诊断、IP/ASN 拓扑、质量矩阵及 NetIntel 同步 |
| 自定义响应、监控同步与平台管理 | `/api/v1/d/option`、`/d/uptimekuma`、`/api/v1/admin/*`、`/api/v1/user/*` | **未支持** | 0 | 0 | 无错误页/离线页/PoW/认证页模板、Uptime Kuma 同步、用户/认证源、系统配置、推送通知、异步任务、数据库/缓存/升级及安全审计查询 |

---

## 2. 传输协议与行为差异（MCP vs CLI）

除共享的 41 个契约操作外，MCP Server、REST Automation API 与 `openflare` CLI 在认证、幂等、输出处理和本地能力上存在以下实现差异：

| 维度 | MCP Server (`POST /mcp`) | `openflare` CLI (`/api/v1/automation/*` + 本地命令) |
| :--- | :--- | :--- |
| **认证机制** | 1. OAuth 2.0（RFC 7591 动态注册 + S256 PKCE，支持读写）<br>2. 管理员个人访问令牌（`at_*`，**仅允许 `*:read` 只读工具**，写工具不可见） | 仅支持 OAuth 2.0（Authorization Code + S256 PKCE，`client_id=openflare-cli`）；服务端明确拒绝 `at_*` 个人访问令牌 |
| **凭据存储** | 由外部 MCP 客户端自行管理 | 使用系统凭据库（`net.arctel.openflare.cli`），通过 `--profile` 隔离多实例 |
| **写操作幂等与重试** | 需客户端在 `tools/call` HTTP 请求头显式携带 `Idempotency-Key`；服务端不自动重试，重放时在 `_meta` 返回 `net.arctel.openflare/idempotent-replayed: true` | 每条写命令自动生成 UUID 作为 `Idempotency-Key`（支持 `--idempotency-key` 指定），携带 `X-OpenFlare-Instance-Id` 与 `X-OpenFlare-Contract`，针对网络中断/408/429/5xx/进行中冲突最多重试 3 次 |
| **参数与输入校验** | 使用闭集 JSON Schema（`additionalProperties: false`），拒绝未知参数与重复键；数字 ID 使用十进制字符串 | 将下划线参数转为 `--kebab-case` 标志；对象/数组传 JSON 字符串；`site set-auth` 额外支持 `--password-stdin` |
| **输出大小限制** | `openflare_exec_get` 与 `openflare_exec_list` 对返回的节点 `result` 总字节数限制为 **64 KiB**，截断时在 `_meta` 设置 `net.arctel.openflare/output-truncated: true` | 不受 64 KiB 截断限制，受客户端单次 HTTP 响应 **4 MiB** 读取上限约束 |
| **本地 / 非契约命令** | 无（仅提供标准 MCP `tools/list` 与 `tools/call`） | 提供 `auth login`、`auth logout`、`operations list`、`operations describe`、`compute pack`、`compute verify` |
| **运行模式限制** | 未配置 `automation_public_url` 或 `session_secret < 32` 字节时返回 `404`/`503`；`DEMO_MODE=true` 时拦截 `/mcp`、`/oauth/*`、`/.well-known/*`、`*/automation/*`；`enable_webshell=false` 时 `exec run` 返回 `403 WEBSHELL_DISABLED` | 同左（`operations describe`、`compute pack/verify` 为离线本地执行，不受服务端模式影响） |

> 另需区分：控制面与数据面各自独立的进程生命周期 CLI（`openflare-server` 的 `all`/`api`/`worker`/`scheduler`/`reset-passwd`/`rotate-credentials`，以及 `openflare-edge`、`openflare-dns`、`openflared`、`openflare-compute`）不属于 `openflare` 运维自动化契约范畴，其参数说明见[命令与脚本参考](./cli.md)。

---

## 3. 已支持操作明细

### 3.1 契约操作清单（41 个，MCP 与 CLI 共有）

以下按功能域与 Scope 列出全部已注册的自动化契约操作。带 `*` 的参数为必填项；CLI 标志名由参数名中的 `_` 替换为 `-`（例如 `site_id` 对应 `--site-id`）。

#### 连接与实例校验

| Operation ID（MCP 工具名） | CLI 命令 | REST 路径 | 权限 Scope | 类型 | 参数与行为约束 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `openflare_connection_info` | `openflare connection info` | `GET /connection` | `connection:read` | read | 无参数；返回 `instance_id`、`instance_name` 与当前有效 `scopes` |

#### 域名区、域名与证书

| Operation ID（MCP 工具名） | CLI 命令 | REST 路径 | 权限 Scope | 类型 | 参数与行为约束 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `openflare_zone_list` | `openflare zone list` | `GET /zones` | `sites:read` | read | `root_domain`（可选，精确匹配根域名） |
| `openflare_zone_create` | `openflare zone create` | `POST /zones` | `sites:write` | write | `root_domain`*；仅在控制面注册 Zone，不修改公网 DNS |
| `openflare_domain_list` | `openflare domain list` | `GET /zones/{zone_id}/domains` | `sites:read` | read | `zone_id`*；返回域名记录及证书、站点绑定关系 |
| `openflare_domain_create` | `openflare domain create` | `POST /zones/{zone_id}/domains` | `sites:write` | write | `zone_id`*、`hostname`*、`certificate_id`（可选）；支持精确域名或 `*.` 通配符 |
| `openflare_certificate_list` | `openflare certificate list` | `GET /certificates` | `sites:read` | read | 无参数；仅返回元数据与签发状态，不返回私钥或 PEM 原文 |

#### 站点管理与代理设置

| Operation ID（MCP 工具名） | CLI 命令 | REST 路径 | 权限 Scope | 类型 | 参数与行为约束 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `openflare_site_list` | `openflare site list` | `GET /sites` | `sites:read` | read | `search`（可选，按站点名或域名子串不区分大小写匹配） |
| `openflare_site_overview` | `openflare site overview` | `GET /sites/overview` | `sites:read`、`metrics:read` | read | `hours`、`until`、`node_id`、`limit`、`offset`；需同时具备两个读权限，返回站点库存、流量统计与 `unmatched_requests` |
| `openflare_site_create` | `openflare site create` | `POST /sites` | `sites:write` | write | `site_name`*、`domain_record_ids`*、`upstreams`*、`enable_https`*、`origin_host`；**仅支持创建已启用的 `direct` 直连站点** |
| `openflare_site_bind_domain` | `openflare site bind-domain` | `POST /sites/{site_id}/domains/{domain_record_id}` | `sites:write` | write | `site_id`*、`domain_record_id`*；向现有站点追加绑定未分配域名 |
| `openflare_site_set_upstreams` | `openflare site set-upstreams` | `PATCH /sites/{site_id}/upstreams` | `sites:write` | write | `site_id`*、`upstreams`*、`origin_host`；全量替换直连上游，Tunnel/Pages/Compute 站点会被拒绝 |
| `openflare_site_get_settings` | `openflare site get-settings` | `GET /sites/{site_id}/settings` | `sites:read` | read | `site_id`*；返回 HTTP/2、跳转、缓存、限流、认证模式与 `custom_header_names`（不返回 Header 值与口令） |
| `openflare_site_patch_settings` | `openflare site patch-settings` | `PATCH /sites/{site_id}/settings` | `sites:write` | write | `site_id`*、`enabled`、`enable_https`、`enable_http2`、`redirect_http`、`cache_enabled`、`cache_policy`、`cache_rules`、`custom_headers`、`limits`；仅更新传入字段 |

#### 安全防护（WAF、攻击组、IP 组、PoW 与站点认证）

| Operation ID（MCP 工具名） | CLI 命令 | REST 路径 | 权限 Scope | 类型 | 参数与行为约束 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `openflare_waf_list` | `openflare waf list` | `GET /waf/flows` | `security:read` | read | `site_id`（可选）；传入 `site_id` 时同时按执行顺序返回 `bound_flow_ids` |
| `openflare_site_set_waf` | `openflare site set-waf` | `PATCH /sites/{site_id}/waf/{flow_id}` | `security:write` | write | `site_id`*、`flow_id`*、`bound`*；追加或移除单个非全局 WAF 流，保留其余绑定顺序 |
| `openflare_attack_group_list` | `openflare attack-group list` | `GET /waf/attack-groups` | `security:read` | read | 无参数；返回攻击防护组及 CRS 分类级别与规则覆盖 |
| `openflare_attack_group_create` | `openflare attack-group create` | `POST /waf/attack-groups` | `security:write` | write | `name`*、`levels`*、`rule_overrides` |
| `openflare_attack_group_update` | `openflare attack-group update` | `PATCH /waf/attack-groups/{group_id}` | `security:write` | write | `group_id`*、`name`*、`levels`*、`rule_overrides`（省略时保留原覆盖，传 `{}` 清空） |
| `openflare_attack_group_delete` | `openflare attack-group delete` | `DELETE /waf/attack-groups/{group_id}` | `security:write` | write | `group_id`*；仍被任何 WAF 流（含停用/全局流）引用时拒绝删除 |
| `openflare_ip_group_list` | `openflare ip-group list` | `GET /waf/ip-groups` | `security:read` | read | 无参数；返回数量、引用计数与同步状态，不返回订阅源 URL |
| `openflare_ip_group_get` | `openflare ip-group get` | `GET /waf/ip-groups/{group_id}` | `security:read` | read | `group_id`*；返回手动条目与同步条目，隐藏订阅源配置 |
| `openflare_site_get_pow` | `openflare site get-pow` | `GET /sites/{site_id}/pow` | `security:read` | read | `site_id`*；读取站点独立 PoW 策略（未配置时返回禁用默认值） |
| `openflare_site_set_pow` | `openflare site set-pow` | `PATCH /sites/{site_id}/pow` | `security:write` | write | `site_id`*、`enabled`*、`config`（可选，传全量对象替换） |
| `openflare_site_set_auth` | `openflare site set-auth` | `PATCH /sites/{site_id}/auth` | `security:write` | write | `site_id`*、`mode`*（`off`/`basic`/`site`）、`username`、`password`、`ttl_hours`；CLI 额外支持 `--password-stdin` |

#### 节点、远程执行与性能策略

| Operation ID（MCP 工具名） | CLI 命令 | REST 路径 | 权限 Scope | 类型 | 参数与行为约束 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `openflare_node_list` | `openflare node list` | `GET /nodes` | `nodes:read` | read | `page`、`page_size`、`search`、`status`、`node_type`（枚举仅允许 `edge_node`，省略时查全部类型） |
| `openflare_node_get` | `openflare node get` | `GET /nodes/{node_record_id}` | `nodes:read` | read | `node_record_id`*；Edge 节点附带 `desired_site_version` 用于比对同步进度 |
| `openflare_node_health` | `openflare node health` | `GET /nodes/health` | `nodes:read` | read | `page`、`page_size`、`search`、`status`、`node_type`（枚举仅允许 `edge_node`）；返回心跳、运行时健康、`config_sync` 与活动告警事件 |
| `openflare_node_metrics` | `openflare node metrics` | `GET /nodes/{node_record_id}/metrics` | `metrics:read` | read | `node_record_id`*、`hours`、`limit`、`realtime` |
| `openflare_node_ping_metrics` | `openflare node ping` | `GET /nodes/{node_record_id}/ping` | `metrics:read` | read | `node_record_id`*、`task_id`、`hours`、`max_points` |
| `openflare_exec_run` | `openflare exec run` | `POST /exec` | `exec:write` | write | `clients`*（1~200 个 `node_id`）、`command`*、`timeout_seconds`（1~600）；需服务端启用 `enable_webshell` |
| `openflare_exec_list` | `openflare exec list` | `GET /exec/tasks` | `exec:read` | read | `limit`（1~200，默认 50）；MCP 汇总输出限制 64 KiB |
| `openflare_exec_get` | `openflare exec get` | `GET /exec/tasks/{task_id}` | `exec:read` | read | `task_id`*；MCP 汇总输出限制 64 KiB |
| `openflare_performance_list` | `openflare performance list` | `GET /performance` | `performance:read` | read | 无参数；返回策略列表、节点分配与参数取值约束 |
| `openflare_performance_set` | `openflare performance set` | `PATCH /performance/{policy_id}/parameter` | `performance:write` | write | `policy_id`*、`key`*、`value`*；单次修改策略中的单个参数 |

#### 延迟探测（Ping）与可观测性

| Operation ID（MCP 工具名） | CLI 命令 | REST 路径 | 权限 Scope | 类型 | 参数与行为约束 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `openflare_ping_task_list` | `openflare ping list` | `GET /ping-tasks` | `ping:read` | read | 无参数 |
| `openflare_ping_task_create` | `openflare ping create` | `POST /ping-tasks` | `ping:write` | write | `name`*、`type`*（`icmp`/`tcp`/`http`）、`target`*、`interval`、`clients`、`default_on` |
| `openflare_ping_task_update` | `openflare ping update` | `PATCH /ping-tasks/{task_id}` | `ping:write` | write | `task_id`*、`name`*、`type`*、`target`*、`interval`、`clients`、`default_on` |
| `openflare_ping_task_delete` | `openflare ping delete` | `DELETE /ping-tasks/{task_id}` | `ping:write` | write | `task_id`*；同时清理该任务在 logstore 中的历史记录 |
| `openflare_ping_task_reorder` | `openflare ping reorder` | `POST /ping-tasks/order` | `ping:write` | write | `task_ids`*（1~200 个十进制任务 ID） |
| `openflare_logs_list` | `openflare logs list` | `GET /logs` | `logs:read` | read | `node_id`、`host`、`status_code`、`since`、`until`、`page`、`page_size`；自动剥离请求路径 query string 与 User-Agent |
| `openflare_metrics_traffic` | `openflare metrics traffic` | `GET /metrics/traffic` | `metrics:read` | read | `node_id`、`host`、`hours`（1~720，默认 24）、`with_trends`（默认 `true`） |

---

### 3.2 CLI 独有命令清单（6 个，无对应 MCP 工具）

以下子命令仅存在于 `openflare` CLI（`cmd/openflare/`），用于认证、契约自检与边缘计算产物离线处理：

| CLI 命令 | 性质 | 权限要求 | 功能说明 |
| :--- | :--- | :--- | :--- |
| `openflare auth login` | 本地 + 浏览器 OAuth | 管理员浏览器会话 | 通过 `--server` 与可选 `--api-prefix` 发起 PKCE 授权，获取 `instance_id` 并写入系统凭据库（按 `--profile` 隔离） |
| `openflare auth logout` | 本地 + 远端吊销 | 已登录 Profile | 调用 `/oauth/automation/revoke` 吊销 Refresh Token 并删除本地 Profile |
| `openflare operations list` | 远端只读接口 | 任意有效自动化 Token | 调用 `GET /api/v1/automation/operations`，列出当前凭据已获授权的契约清单 |
| `openflare operations describe <OPERATION_ID>` | 本地离线 | 无需登录 | 读取 CLI 内嵌 `catalog.json`，输出指定操作的完整契约 JSON |
| `openflare compute pack <COMPONENT> <OUTPUT>` | 本地离线 | 无需登录 | 将已编译的 `wasi:http/proxy` `.wasm` 组件打包为含 `openflare.json` 的部署 ZIP（输出文件已存在时报错） |
| `openflare compute verify <PACKAGE>` | 本地离线 | 无需登录 | 校验部署 ZIP 成员结构、组件大小与 SHA-256 并输出清单 JSON |

---

## 4. Scope 权限分组统计

OAuth 授权页按 Scope 授予最小权限（共 14 个 Scope：8 个只读、6 个写入）；管理员个人访问令牌（`at_*`）在 `/mcp` 上仅自动映射到所有 `*:read` Scope（共 23 个只读操作）。

| Scope | 读写类型 | 包含操作数 | 覆盖范围 |
| :--- | :---: | :---: | :--- |
| `connection:read` | read | 1 | 实例 ID 与权限校验 |
| `sites:read` | read | 6 | Zone、Domain、Certificate、Site 列表/设置/流量概览（`site_overview` 另需 `metrics:read`） |
| `sites:write` | write | 6 | Zone/Domain 创建、直连站点创建、绑定域名、直连上游替换、代理设置增量修改 |
| `security:read` | read | 5 | WAF 流列表、攻击组列表、IP 组列表/详情、站点 PoW 读取 |
| `security:write` | write | 6 | 站点 WAF 绑定、攻击组增删改、站点 PoW 配置、站点认证设置 |
| `nodes:read` | read | 3 | 节点列表、详情与健康检查 |
| `metrics:read` | read | 3 | 流量指标、节点指标、节点 Ping 指标（亦被 `site_overview` 依赖） |
| `logs:read` | read | 1 | Edge HTTP 访问日志检索 |
| `performance:read` | read | 1 | 性能策略与参数定义读取 |
| `performance:write` | write | 1 | 性能策略单参数修改 |
| `ping:read` | read | 1 | 延迟探测任务列表 |
| `ping:write` | write | 4 | 延迟探测任务创建、更新、删除与排序 |
| `exec:read` | read | 2 | 远程执行任务列表与详情读取 |
| `exec:write` | write | 1 | 向 Edge 节点下发远程 Shell 命令 |

---

## 5. 已知缺口与后续演进参考

从控制台与 `/api/v1/d/*`、`/api/v1/admin/*` 接口对照来看，未覆盖能力可分为三类：

### 5.1 已有部分能力的域内补全缺口

| 功能域 | 缺失能力 |
| :--- | :--- |
| 站点生命周期 | 非直连站点（`compute` / `pages` / `tunnel`）创建与上游切换、站点删除、域名解绑、共享源站池（`origins`）CRUD |
| 域名与证书 | Zone 编辑与删除、Domain 证书换绑与删除、TLS 证书导入、ACME 申请与续期、DNS 托管账号管理 |
| 安全防护 | WAF 规则流创建与图编排、IP 组写入/表达式测试/手动同步、全局请求白名单 CRUD、WAF 攻击事件与攻击日志查询 |
| 节点运维 | 节点创建（获取节点 Token）、隔离/解封、区域标签（`node-tags`）、`force-sync` / `edge-restart` / `agent-update`、非 `edge_node` 类型过滤枚举及性能策略节点分配（`assign`） |
| 可观测性 | `apply-logs` 查询、访问日志 IP 聚合分析与控制台概览聚合 |

### 5.2 整域尚未接入的业务域

| 功能域 | 对应控制面接口前缀 | 当前状态 |
| :--- | :--- | :--- |
| 边缘计算控制面 | `/api/v1/d/compute` | 仅 CLI 提供本地 `compute pack` / `compute verify`；缺少项目 CRUD、部署上传、Rollout/Rollback/Revoke、运行日志与指标 |
| Pages 静态托管 | `/api/v1/d/pages` | 未支持 |
| 内网穿透与隧道 | `/api/v1/d/tunnels` | 未支持 |
| SmartDNS | `/api/v1/d/smartdns` | 未支持 |
| Cloudflare 自动指向 | `/api/v1/d/cloudflare` | 未支持 |
| 网络诊断与质量情报 | `/api/v1/d/network-tools` | 未支持（含一次性探测、DNS/IP/ASN 查询、质量矩阵、NetIntel） |
| 自定义响应模板与监控同步 | `/api/v1/d/option`、`/d/uptimekuma/sync` | 未支持 |

### 5.3 高敏感管理域（暂保持控制台独占）

- 平台管理（`/api/v1/admin/*`）：用户与认证源管理、系统配置、消息模板与推送、定时任务调度、数据库浏览器与导出、缓存清理、版本升级、自动化安全审计与 OAuth 授权吊销。
- 个人账号与密钥（`/api/v1/user/access-tokens`）：个人访问令牌增删轮换、密码与资料修改。

---

## 6. 文档维护约定

每当新增、修改或下线 MCP 工具或 `openflare` CLI 命令时，按以下顺序同步更新：

1. 在 `internal/apps/openflare/automation/` 更新 `@x-automation` 注释与 Handler，或在 `cmd/openflare/` 调整本地子命令。
2. 执行 `make swagger` 重新生成 `api/swagger/*` 与 `internal/automationcontract/catalog.json`，并运行 `make code-check` 确认契约一致性校验通过。
3. 同步更新本文第 1 节（功能域覆盖状态）、第 2 节（渠道差异）、第 3 节（操作明细）与第 4 节（Scope 统计）及页首核对日期。
