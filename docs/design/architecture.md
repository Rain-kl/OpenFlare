# 系统架构

OpenFlare 由 Server 控制面、OpenFlare Edge 数据面、OpenFlare DNS 权威节点、内网连接器 `openflared` 及管理端前端组成。边缘节点同步与运行细节见 [OpenFlare Edge 架构设计](./pingora-edge-design.md)。

## 流量路径概览

OpenFlare 支持四类核心数据面流量路径：

### 1. 标准反向代理路径

```text
Browser
  | HTTPS / HTTP
  v
OpenFlare Edge (TLS / WAF / PoW / Rate Limit / EdgeCache / 可选源站错误页)
  | HTTP / HTTPS
  v
Origin Server (公网或局域网直连上游)
```

### 2. L7 内网穿透路径（入口 Edge + 接入 Edge）

```text
Browser
  | HTTPS / HTTP / WS
  v
站点入口 Edge (tunnel-routing.v1, TLS / WAF / PoW)
  | 同用户 QUIC Mesh（节点认证与路径校验，同机时走本机转发）
  v
接入 Edge (tunnel-ingress.v1, 默认 :19944/TCP)
  | TCP Noise 会话
  v
openflared (内嵌 rathole client + CIDR SSRF 校验)
  |
  v
Internal Service (内网 HTTP / HTTPS / WS 服务)
```

### 3. L4 TCP/UDP 内网穿透路径

```text
TCP / UDP Client
  |
  v
接入 Edge (已分配的业务 TCP/UDP 服务端口)
  | TCP Noise 会话（与 L7 共用同一接入端口）
  v
openflared (CIDR SSRF 校验)
  |
  v
Internal TCP / UDP Target
```

### 4. Pages 静态托管路径

```text
Browser
  | HTTPS / HTTP
  v
OpenFlare Edge (TLS / WAF / PoW / 站点认证)
  |
  +---> [静态文件] 本地解压目录 (ETag / Range / SPA Fallback)
  |
  +---> [API 反代] 命中 api_proxy_path ---> 后端 API 服务
```

## 组件职责

| 组件 | 核心职责 | 设计参考 |
| --- | --- | --- |
| **OpenFlare Server** | 控制台 UI/API、状态持久化、站点与隧道清单编译同步、DNS 账号与多云指向调度、SmartDNS 快照与网络质量矩阵、Pages 存储、访问日志聚合、Uptime Kuma 同步与登录验证码 | [OpenFlare Edge 架构设计](./pingora-edge-design.md) / [SmartDNS 系统架构设计](./smartdns-design.md) / [多云 DNS 指向与故障切换设计](./cloudflare-pointing.md) / [边缘可观测性与流量统计架构](./observability-design.md) / [Uptime Kuma 监控同步设计](./kuma-design.md) / [登录验证码设计](./login-captcha.md) |
| **OpenFlare Edge** | 承载代理与安全管线：TLS 终结、WAF DAG 规则与 `openflare-security`（CRS 检测及 SCEF v2.1 风险评估）、PoW 挑战、站点认证、TinyUFO 缓存、Pages 服务、源站错误页与主动探测 | [OpenFlare Edge 架构设计](./pingora-edge-design.md) / [WAF 可编排规则设计](./waf-orchestration-design.md) / [PoW 防护设计](./pow-design.md) / [边缘缓存策略设计](./edge-cache-design.md) / [Pages 静态托管设计](./pages-design.md) / [源站错误页设计](./origin-error-page.md) |
| **OpenFlare DNS** | 基于 `hickory-server` 与 `zen-engine` 的独立权威解析节点，支持 ECS 感知、RRL 限流、离线快照与网络质量加权选点 | [SmartDNS 系统架构设计](./smartdns-design.md) / [网络情报与链路质量感知架构](./network-quality-design.md) |
| **OpenFlared** | 内网连接器，向所属用户的接入 Edge 建立 Noise 会话，执行接入节点选择、Make-Before-Break 切换与 CIDR SSRF 防护 | [内网穿透隧道设计](./tunnel-design.md) |

## 控制面与数据面交互

### 1. 配置编译与同步

发布模块从主库的一致性快照读取站点绑定、WAF、PoW、证书和 Pages 输入，提交时检查源修订是否仍有效。发布摘要与当前版本一致时只推进编译修订。新版本提交后唤醒节点，周期心跳仍可发现该版本。节点应用回报由发布模块记录，并在同一事务更新符合版本条件的节点摘要。

```text
控制台保存配置 -> 编译 sites.v1 / tunnel-routing.v1 / dns snapshot
                       |
     +-----------------+-----------------+
     | (WebSocket 唤醒或周期心跳)           |
     v                                   v
[OpenFlare Edge]                  [OpenFlare DNS / OpenFlared]
按 SHA-256 拉取增量清单             拉取最新权威快照与隧道拓扑
校验并原子切换内存态配置             进程内热更新解析引擎与 Noise 接入
```

### 2. 核心持久化表

| 领域 | 数据表 |
| --- | --- |
| **站点与路由** | `of_zones`、`of_zone_domains`、`of_proxy_routes`、`of_origins` |
| **配置发布** | `of_config_versions`、`of_edge_snapshot_state`、`of_apply_logs` |
| **证书** | `of_tls_certificates`、`of_node_cert_deliveries` |
| **多云 DNS 指向** | `of_dns_accounts`、`of_cf_connections`、`of_cf_pointing_groups`、`of_cf_pointing_members` |
| **SmartDNS 与网络质量** | `of_dns_instances`、`of_dns_policies`、`of_network_quality_matrix`、`of_as_topology_edges`、`of_traceroute_records`、`of_probe_targets`、`of_probe_target_states` |
| **Pages 静态托管** | `of_pages_projects`、`of_pages_project_sources`、`of_pages_project_source_runtime`、`of_pages_deployments`、`of_pages_deployment_files` |
| **节点与穿透** | `of_nodes`、`of_node_tags`、`of_node_tag_bindings`、`of_node_system_profiles`、`of_tunnels`、`of_tunnel_connectors`、`of_tunnel_attachments`、`of_tunnel_services` |
| **WAF 与安全** | `of_waf_rule_groups`、`of_waf_ip_groups`、`of_waf_rule_group_bindings`、`of_waf_request_whitelist`、`of_attack_groups`、`of_pow_policies` |
| **观测与日志库 (`logstore`)** | `of_node_access_logs`、`of_node_metric_snapshots`、`of_node_ping_records`、`of_network_quality_samples`、`of_dns_metric_snapshots`、`w_user_access_logs` |

## 关键设计决策

| 决策 | 原因 |
| --- | --- |
| 完整版本化快照 | 为摘要校验、内存原子切换与本地冷启动恢复提供一致边界 |
| 节点主动拉取 | 控制面无需节点 SSH 权限，通过 HTTP 与 WebSocket 协同保持最终一致 |
| Zone 域名与路由分离 | Zone 管理根域与证书归属，多域名可共用同一站点路由策略 |
| 多云 DNS 账号统一适配 | `of_dns_accounts` 统一承接 ACME DNS-01、父区委派与多厂商指向记录同步 |
| Edge 内嵌隧道接入 | 无需独立 Relay 进程，Edge 直接承载 Noise 接入并复用 Edge Mesh 选路与 CIDR 防护 |
| 运行时与控制库解耦 | 边缘与 DNS 节点均在内存运行快照，控制面故障时数据面不中断 |
| 访问日志为流量唯一真相 | 禁止边缘预聚合流量，所有看板与 Zone 统计在 Server 统一查询聚合 |
