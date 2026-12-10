# OpenFlare 控制面架构调整计划

> [!IMPORTANT]
> 本方案记录的模块化单体改造已落地：`internal/controlplane/` 下的目标模块、模块私有 `internal/store`、`internal/repository` 退役为仅保留 `logstore`，以及包依赖 DAG 约束均已在 `main` 与 `canary` 生效。现行分层规则与职责以仓库根目录 `AGENTS.md` 和[产品边界与仓库结构](./index.md#server-控制面分层cmdserver--internal)为准。本文保留 2026-12-04 的方案基线与取舍依据，供追溯决策背景。

方案基线为 `main` 的 `096c20bb0cb6a96e992d96351c648613650da862`，核对日期为 2026-12-04。范围沿用当前单团队自建边缘平台的定位，覆盖站点、安全、区域计算、DNS、隧道和观测。

## 目录

- [架构决定](#架构决定)
- [当前实现与迁移动因](#当前实现与迁移动因)
- [目标模块与数据归属](#目标模块与数据归属)
- [允许的依赖与一致性规则](#允许的依赖与一致性规则)
- [迁移、验收与回退](#迁移验收与回退)
- [旧实现退役清单](#旧实现退役清单)
- [两年内的容量与演进判断](#两年内的容量与演进判断)

## 架构决定

将 Go 控制面的顶层组织从全局 `apps → repository → model` 改为**按业务能力组织的模块化单体**。每个业务模块拥有自己的状态转换、查询接口和持久化实现。配置编译、版本发布与节点应用回报构成独立职责。现有 Rust Edge、DNS、Compute、Relay 与连接器继续承载各自的运行时。

新模块建议放在 `internal/controlplane/<业务模块>`，包根暴露用例和少量读取类型。需要隔离的持久化实现放在模块自己的 `internal/store` 内，利用 Go 的导入限制。模块内按现有复杂度组织代码，简单 CRUD 可保留操作与私有持久化的直接调用，复杂流程再提取状态规则。Go 仍然使用根模块。API、Worker、Scheduler 和融合模式继续由 `internal/platform/bootstrap` 装配。

这个决定从第一批迁移开始生效。先定好模块、数据与依赖规则，再按完整业务链路替换现有实现。共享 PostgreSQL 或 SQLite 物理库，第一批迁移沿用现有表、索引、ID 和发布协议。模块边界改变的是谁能读写及如何交互，因此不依赖拆数据库才能实施。 [当前部署拓扑](./architecture.md) · [Server 装配入口](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/platform/bootstrap/bootstrap.go#L90)

| 结构选择 | 收益与代价 | 采用时机 |
| --- | --- | --- |
| 保留全局技术分层 | 普通 CRUD 路径短。跨模块访问 GORM 模型和全局仓储仍可发生，新增调度或发布需求会继续扩大共同修改面 | 技术分层作为模块内部选择，退役全局业务访问方式 |
| 业务模块化单体 | 共享进程内调用和事务，能增量替换。需要维护公开读取类型、跨模块一致性与依赖检查 | 现在采用 |
| 控制面拆成多个服务 | 获得独立发布、扩容或故障域。调用失败、消息重投、数据一致性和兼容运维成本会增加 | 依据容量与故障数据单独决策 |

## 当前实现与迁移动因

| 当前调用链 | 已确认的耦合 | 调整结果 |
| --- | --- | --- |
| Agent 心跳 → `repository.ReconcileComputeTargets` → 分配、排空及清理副本 | 传输入口直接触发仓储内的调度规则。路由查询 `ListComputeRouting` 同时联查站点绑定、节点资格、发布目标和就绪副本 | Agent 调用 Compute 的调度用例。Compute 写目标和副本，发布组合站点绑定、节点资格及 Compute 结果 |
| Pages 手动激活、远端来源同步、项目变更 → `repository.WithPagesTx` | `*gorm.DB` 穿出仓储边界，应用代码执行锁、读写和来源隔离。手动与自动路径共享底层切换，也各自编排前置条件与事务 | Pages 用例负责统一的激活规则。手动覆盖与自动来源保护分别作为明确的业务条件 |
| `config_version` ← 路由、WAF、PoW、证书、Pages 和多项全局设置 | 站点编译器直接从公共仓储获取多域数据，Agent 的清单层又组装按节点分发的其他资源 | 模块提供明确的编译输入。发布模块拥有快照格式、内容摘要、修订与应用结果 |
| `agent.ReportApplyLog` → `CreateOpenFlareApplyLogAndUpdateNode` | 应用结果和节点摘要在同一操作内更新，后续拆分时容易产生两处权威状态 | 应用回报归发布模块。节点列表通过公开读取接口取得摘要。兼容期保留同事务更新现有摘要列 |
| SmartDNS → `qualityapi.Provider` → 网络质量 | 已有接口与 `TestAntiCorruptionBoundary` 检查，SmartDNS 可以通过公开结果使用质量预测 | 延续现有调用契约，作为模块边界迁移的参考 |

代码证据见 [Agent 心跳](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/agent/compute.go#L103)、[Compute 联查](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/repository/openflare_compute_targets.go#L334)、[Pages 手动事务](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/pages/pages_activation.go#L91)、[Pages 自动事务](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/pages/source_sync.go#L385)、[站点编译](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/config_version/snapshot.go#L100)、[应用回报](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/agent/logics.go#L289)与 [SmartDNS 边界检查](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/smartdns/imports_test.go#L15)。

## 目标模块与数据归属

表中的目录是当前源码落点。目标模块名是调整方案。数据归属指定唯一业务写入方，外部调用方通过该模块的操作修改状态。表名是本次计划所涉及的现有主表，分区、索引和历史表沿各存储后端的现有迁移管理。

### 产品业务与节点控制

| 目标模块 | 当前目录（相对 `internal/apps/openflare/`） | 权威数据和规则 | 对外提供 |
| --- | --- | --- | --- |
| 站点与路由 `site` | `zone`、`proxy_route`、`origin` | `of_zones`、`of_zone_domains`、`of_proxy_routes`、`of_origins` 与上游关联。管理站点绑定及直连、Tunnel、Pages、Compute 上游互斥。一条路由引用哪个应用或区域由站点写入 | 启用站点、域名和上游绑定的批量读取。反向引用查询，供停用或删除应用前校验 |
| 边缘安全 `security` | `waf`、`pow` | `of_waf_rule_groups`、`of_waf_rule_group_bindings`、`of_waf_ip_groups`、`of_waf_request_whitelist`、`of_attack_groups`、`of_pow_policies`。管理规则顺序、图校验、白名单与策略绑定 | 可编译策略、IP 组内容及站点策略引用。攻击事件由观测入口接收，安全模块消费事件作规则判断 |
| Pages `pages` | `pages` | `of_pages_projects`、`of_pages_deployments`、`of_pages_deployment_files`、`of_pages_project_sources`、`of_pages_project_source_runtime`。拥有项目现役指针、来源修订、来源任务租约、OFPD 及部署保留语义 | 激活、同步、清理和文件读取操作，现役部署及经授权的取件描述 |
| 边缘计算 `compute` | `compute`，以及 `agent` 与仓储中的调度、准备和副本逻辑 | `of_compute_projects`、`of_compute_deployments`、`of_compute_targets`、`of_compute_target_nodes`、`of_compute_replicas`、`of_compute_edge_attachments`。拥有目标版本、区域放置、准备修订、就绪租约和排空 | 目标变更、节点到达及就绪上报用例，按项目、区域批量读取的可用副本与调用路径输入 |
| 节点管理 `node` | `node`、`topology` 的节点查询、`agent` 中注册及心跳事实写入 | `of_nodes`、`of_node_tags`、`of_node_tag_bindings`、`of_node_system_profiles`。拥有注册、节点身份、隔离、标签、节点报告的能力和可用范围。Compute 从这里取得执行资格，区域发布目标仍归 Compute | 节点身份、归属、角色、能力、区域、隔离及新鲜度的批量读取。鉴权材料只通过原有受限鉴权或签发路径使用 |
| 隧道 `tunnel` | `tunnel`、`agent` 中隧道接入适配 | `of_tunnels`、`of_tunnel_connectors`、`of_tunnel_attachments`、`of_tunnel_services`、`of_tunnel_relay_pools`、`of_tunnel_relays`。管理中继、连接器、服务、允许路径、排水和授权 | 按节点生成的已授权隧道拓扑。站点与 Compute 保留各自的绑定选择和发布规则 |
| DNS `dns` | `smartdns`、`dnsaccount`、`cloudflare` | SmartDNS 子模块管理 `of_dns_instances`、`of_dns_policies`。DNS 账号子模块管理 `of_dns_accounts`。多云指向子模块拥有 `of_cf_connections`、`of_cf_pointing_groups`、`of_cf_pointing_members`。保留三者各自用例和写入边界 | 权威策略与节点快照输入，DNS 服务商操作及指向状态。ACME 复用账号提供的能力 |
| 证书与凭据 `certificate` | `tls`、`credential` | `of_tls_certificates`、`of_acme_accounts` 与证书下发记录 `of_node_cert_deliveries`。站点持有证书关联，证书模块负责证书、签发续期与可交付材料 | 站点绑定校验需要的证书元数据、面向目标节点的受限交付材料 |

`of_compute_edge_attachments` 已由历史表 `of_compute_relay_attachments` 更名，两个数据库方言都有对应迁移。后续代码归属变更以现行表为基线。对于仍混存于 `of_nodes` 的历史字段，节点事实继续由节点模块写入。配置应用相关字段在迁移期仅由发布回报用例更新，其他入口经节点读取接口取得兼容视图。 [现行 Compute 模型](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/model/openflare_compute.go) · [附件更名迁移](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/infra/persistence/migrator/goose/postgres/202612020045_use_compute_edge_attachments.sql) · [Pages 数据模型](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/model/openflare_pages.go)

### 发布、读模型和平台能力

| 目标职责 | 当前落点 | 权威数据与消费规则 |
| --- | --- | --- |
| 配置编译与发布 `publication` | `config_version`、`apply_log`、`agent/config_sync.go` 中的资源组装和分发逻辑 | 拥有 `of_config_versions`、`of_edge_snapshot_state`、`of_apply_logs` 的发布状态、修订和结果语义。分别维护 Edge 站点、Pages 取件、计算、隧道、DNS 等资源的编译与交付规则。业务模块提供数据和领域判断 |
| 网络情报与链路质量 `networkquality` | `netintel`、`netquality`、`qualityapi` | 拥有派生矩阵、拓扑、主动探测及质量预测结果，代表性表为 `of_network_quality_matrix`、`of_as_topology_edges`、`of_probe_targets`、`of_probe_target_states`、`of_traceroute_records`。SmartDNS 通过 `qualityapi.Provider` 获取质量输入 |
| 观测与查询 `observability` | `observability`、`logwriter`、`dashboard`、`topology` 的聚合视图及 `repository/logstore` | 接收访问、指标和链路观测，持有查询视图。访问日志、节点/DNS/Compute 指标和计算路径样本由观测写入链路管理，Compute 消费所需的路径结果。沿用 `logstore` 已有路由，路径观测从现有业务库迁往分析库须另有独立评审和迁移证据 |
| 节点运维 `nodeops` | `exec`、`ping`、`nettools`，`agent` 中对应结果入口 | 任务发起和结果各归现有运维业务，涉及 `of_ping_tasks`；`exec` 执行历史已迁至 Redis 有界存储（上限 20 条）并退役原 `of_exec_tasks` / `of_exec_task_results` 表。探测样本使用现有日志链路。设备授权由节点及鉴权接口提供 |
| 资产和平台服务 | `internal/apps/upload`、`internal/apps/config`、`internal/apps/oauth`、`internal/apps/user`、`internal/apps/admin`、`internal/infra`、`internal/platform` | 上传模块继续拥有 `w_uploads`、`w_upload_stats` 与字节流生命周期。Pages、Compute 持有资产 ID、摘要和业务引用。设置、鉴权、任务、通知、数据库连接与迁移由原有平台能力承接。平台业务按同样的所有权规则在收尾阶段消除全局业务仓储依赖 |
| 接入适配 | `internal/router/v1/openflare_*.go`、`agent`、`automation`、`websocket` | 管理 HTTP、自动化、节点接入和任务调用同一业务操作。协议封送、身份校验、唤醒及响应留在适配层。自动化会话和授权仍归现有自动化模块 |

性能相关能力按写入对象归属。站点的缓存与源站策略归站点，`of_performance_policies` 及节点绑定沿现有 `performance`、`node` 业务保留明确接口，节点清单只消费结果。全局系统设置继续使用现有设置来源。 [节点清单与资源实现](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/agent/config_sync.go#L25) · [日志存储](./logstore.md)

## 允许的依赖与一致性规则

```mermaid
flowchart LR
    accTitle: OpenFlare 目标控制面依赖
    accDescr: HTTP、Agent 和任务入口调用业务模块。发布模块读取业务公开数据并通过版本协议提供节点配置。节点应用结果回传发布模块，业务写入通过各自的私有持久化访问现有数据库。
    Ingress["HTTP、Agent、任务入口"] -->|"业务命令与查询"| Domain["站点、Pages、Compute、DNS 等业务模块"]
    Ingress -->|"清单拉取与应用回报"| Publication["配置编译与发布"]
    Publication -->|"公开的批量编译输入"| Domain
    Domain -->|"模块私有持久化"| Database["PostgreSQL 或 SQLite"]
    Publication -->|"发布状态、快照、回报"| Database
    Runtime["Edge、DNS、Compute、Relay、连接器"] -->|"按协议拉取及回报"| Ingress
```

箭头描述 Go 调用或网络请求方向。业务数据通过公开读取接口进入编译器。节点的请求处理依靠已应用的本地配置、连接和租约。

| 调用方 | 可依赖 | 约束与检查 |
| --- | --- | --- |
| Router、Agent、Worker、Scheduler | 业务模块公开用例，发布及平台接口，节点协议 | 入口处理身份与参数后调用操作。禁止新入口直调业务仓储、直接传数据库句柄或复刻规则。保留现有 URL、协议字段、错误映射、任务名及负载直到对应契约退役 |
| 业务模块 | 自身私有持久化、公共平台能力、其他模块明确公开的命令或读取接口 | 通过显式的 ID 和最小读取类型跨模块。避免以 GORM 实体作为接口。跨模块依赖应为有向无环图，双向调用优先上提到已有的操作编排处 |
| 模块私有持久化 | 自身表、平台数据库连接、参与同事务的公开操作或读取投影 | 普通业务写入仅由所属模块执行。批量读取可在兼容期通过公开投影的联查完成，编译器和 Agent 退出对其他模块私有表结构的依赖 |
| 发布模块 | 各模块提供的批量编译输入、版本化协议、发布自己的仓储 | 快照生命周期集中在发布。具体的域名、规则、放置、授权、租约校验由数据所属模块定义。业务模块通过现有源修订、显式装配的通知等提交后机制把变化交给发布 |
| `internal/platform/bootstrap`、`internal/infra` | 装配层引用业务公开入口，基础设施提供底层能力 | `bootstrap` 保持显式注册。共享基础设施避免反向导入业务模块。各业务模块负责人维护自己拥有的表迁移，SQL 仍由统一 Goose 迁移入口运行 |
| 数据面与跨端协议 | 版本化清单、资产摘要及应用回报 | 协议包只表达线格式与兼容能力。运行时根据各资源的重载和过期规则执行，继续通过现有身份及权限校验 |

### 关键依赖与跨模块写入

| 场景 | 调用方向及数据归属 | 需要维护的约束 |
| --- | --- | --- |
| 绑定或撤销站点上游 | 站点用例读取 Pages、Compute 或 Tunnel 的公开绑定资格，站点写 `of_proxy_routes`。删除或撤销目标应用需要检查站点引用时，由独立于双方实现的用例编排调用两边 | 保持原有绑定校验、删除语义及事务边界。编排可以由现有入口调用，双方模块无需互相导入 |
| 发布计算路由 | 发布分别读取站点绑定、节点资格、Compute 目标和就绪副本。Compute 的调度用例读取节点公开能力 | 保留节点隔离、归属、准备修订、可用租约和调用授权。以批量结果或公开投影联查，避免逐节点重复查库 |
| 编译站点快照 | 发布读取站点、边缘安全、证书及 Pages 的公开编译输入。各模块拥有自己的源数据和校验。发布写快照及应用状态 | 保留同一站点快照内路由、策略、证书和部署引用的版本关系。独立下发的资源按其协议处理 |
| 处理配置应用回报 | Agent 校验节点身份后调用发布用例。发布写应用记录，兼容期调用节点公开操作更新节点摘要 | 在同一事务内提交这两项写入。节点连接状态仍归节点模块，成功的状态提交后再触发既有事件 |
| 下发 DNS 快照与续期证书 | DNS 快照消费 `qualityapi.Provider` 和节点公开的可用信息。证书模块调用 DNS 账号能力。DNS 账号只暴露记录操作 | 保留 DNS 的冷启动和质量缺口行为、服务商侧失败重试，以及证书与节点授权缓存的失效契约 |

跨模块事务只用于原有一致性约束需要覆盖多个所有者的用例。需要同时读写的模块由编排方调用。一个模块的私有仓储无法写入另一个模块的表。读取侧若确需数据库联查，使用明确定义的投影并把一致性、授权过滤和性能用例写进验收。

### 一致性和失败恢复

1. **模块内的强一致操作**。Pages 的现役指针、来源控制和部署保留条件，Compute 的目标切换、修订和副本状态，各由所属模块封装事务。错误返回和事务回滚在同一用例内处理。替换现有锁路径前，以 PostgreSQL 和 SQLite 验证并发、重复请求及失败场景。
2. **跨模块时先找出原有原子条件**。例如站点绑定 Pages 时，`lockPagesProjectsForRouteMutation` 与 Pages 项目删除互相防护。迁移时由站点用例和 Pages 的公开绑定校验在同一事务执行，保留加锁顺序及反向引用检查。共享事务放在平台的已有事务能力或最小事务接口内，业务调用方不持有 `*gorm.DB`。对于允许延迟的派生结果，使用批量接口、提交后通知及可重试读取。 [现有站点绑定锁](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/proxy_route/logics.go#L208)
3. **发布提交与通知分离**。站点现有 `SourceRevision` 和 `CompiledRevision` 通过 `StoreEdgeSnapshot` 检查源修订仍有效后提交。保留修订比较、内容摘要去重和周期扫描。通知丢失时走现有拉取或重试路径。涉及多种资源的发布保留各资源的版本和一致性要求，避免把高频的 IP 组、租约或指标变化并入每次站点全量发布。 [现有发布事务](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/repository/openflare_edge_snapshot.go#L44)
4. **版本结果分三层看**。源修订代表已提交配置，已发布版本代表可取得的有效资源，已应用结果代表节点确认有效。应用失败允许记录目标版本和错误，同时保留最后已确认的成功版本。过期回报和重复回报依据节点、资源、版本及已有序号语义处理。现有节点只报告其支持的字段。无法可靠判定某资源的生效状态时显示未知，并用现有版本能力协商演进协议。
5. **保留权限和数据面的时效判断**。路由候选仍需满足身份归属、隔离、角色、区域、授权及就绪条件。批量或缓存读取要保留这些约束，过期授权、路径和租约按各自规则失效。Edge 可继续使用最后一份有效站点配置，计算副本和隧道连接继续受运行时可用性约束。

## 迁移、验收与回退

### 阶段 0 · 固化规则与基线

**迁移**。评审本计划后更新 `AGENTS.md`，允许按模块私有持久化，并明确旧全局入口的关闭顺序。梳理 Compute 首批链路的生产调用方、SQL 表和事务、注册位置、公开 HTTP、`sites.v1` 与 `compute.v1` 能力差异。保存现网对应 Server、Edge、Compute 的版本及一套脱敏测试数据。整理复用测试和节点联调场景。CI 从首批包开始检查依赖，只记录迁移所需的既有边，后续逐条收紧。

**验收**。可以从 `cmd/server` 定位 API、Worker、Scheduler 与融合模式的现有装配。用 `go list -json ./internal/...` 查看正常构建的包依赖，实例化两种关系数据库的测试环境，并记录同一场景的 API 状态、清单响应和节点应用基线。CI 能识别一个人为构造的越权导入，既有依赖例外清单中的每一项都对应退役阶段。阶段 0 无生产切换，撤回新规则和检查即可回到原基线。

### 阶段 1 · 迁移站点到 Compute 的完整链路

1. 先定义三个现有语义的批量读取口。站点提供启用的 Compute 绑定与区域约束，节点提供运行资格和必要的归属数据，Compute 提供目标修订、就绪副本和路径输入。把读取过滤条件与当前联合查询对照，优先使用同一数据库视图或同一读取快照保持一致。公开投影只暴露实际调用方需要的数据。
2. 把目标变更、心跳驱动的分配以及就绪写入收进 Compute 用例和私有持久化。两个 Agent 心跳入口在保存节点事实后调用同一 Compute 操作。先保持心跳与分配的现有时序，待测量证实有收益后再考虑改变调度触发方式。
3. 将 `BuildComputeRouting` 和 `BuildRollingComputeRouting` 的跨域组装迁入发布读取链路。保留旧 Edge 的主区域语义和支持滚动发布的 Edge 的区域、副本版本语义。计算路由或调用授权在组装时复查现有资格、绑定与就绪条件。
4. 在同一变更切换正式调用方，关闭全局仓储的 Compute 调度入口与旧联查入口。若需要对照，使用同一脱敏输入执行两个只读编译器并核对归一后的结果。核对过程不写入状态、不下发资源，切换后删除临时验证路径。

**验收**。从现有 `TestComputeReleaseAPI`、`TestPrivateComputeAgentReceivesOnlyAssignedDeployments`、`TestComputeEdgeIngressRoutesOnlyVerifiedOwnerAttachments` 延伸关键覆盖。真实 Server、Edge、Compute 上验证普通发布、支持和不支持区域滚动的 Edge、节点离线重连、就绪过期、迟到或重复回报、节点隔离、站点绑定撤销。应用版本、候选节点及原 API 返回与基线语义一致。变化仅涉及放置规则时，改动可以落在 Compute。 [Compute API 回归](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/router/v1/openflare_compute_test.go#L34) · [Compute 接入回归](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/compute/onboarding_test.go#L45)

**回退**。保持数据库格式与协议兼容，回退到已验证的上一 Server 版本，使用现有目标修订和就绪状态继续协调。多实例环境先停止受影响的旧/新任务领取和写入口，再恢复同一行为版本，避免两个实现同时执行业务写入。节点沿用最近有效配置，计算流量仍受租约约束。

### 阶段 2 · 收回 Pages 生命周期

1. 逐条迁移手动激活、Remote URL、公开 GitHub Release 同步、来源设置、项目编辑、包替换和清理入口。定义 Pages 内部的激活规则与事务读写。保留来源身份、配置修订、租约、最后应用修订、历史保留及同版本重复激活行为。
2. 统一站点引用 Pages 的检查和锁顺序。项目停用、删除、清理与站点绑定并发时，使用同一事务约束。上传继续通过 `upload.Ingest`、`upload.Remove` 等平台接口，保留未引用产物补偿和活动部署可读性。
3. 将 Pages 现役部署、OFPD 可用性及授权取件数据通过公开读取口交给编译发布。明确 `RebindSnapshotPagesToCurrentActive`、`pages-delivery.v1` 和站点快照各自的引用语义，以现有数据面行为决定复用位置。
4. 从 Pages 各应用入口退役 `WithPagesTx` 和跨层 `SwitchPagesDeploymentTx` 用法，保留有用的底层写入算法在 Pages 私有仓储。旧包的生产调用方全部切走后移除对应拥有者。

**验收**。复用 `TestSyncRemoteSourceAtomicallyActivatesAndReusesChecksum`、`TestSyncRemoteSourceFinalFenceCompensatesIngest`、`TestGitHubSyncActivatesWithMetadataRevisionAndPackageChecksum`、`TestHistoryCountOnePreservesFreshCandidateUntilActivation`、`TestRebindSnapshotPagesToCurrentActive`。补齐手动激活与自动来源并发、绑定与删除并发、OFPD 失败、无效包和读权限。验收需包含真实 Edge 读取已发布 Pages 的首页及静态资源，失败的来源切换仍保有最后一次成功的部署及其产物。 [来源同步回归](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/pages/source_sync_test.go#L100) · [部署重绑定回归](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/pages/rebind_test.go#L17)

**回退**。使用兼容表结构回退 Server，保留项目现役指针、来源租约、产物 ID 和已提交结果。若工作进程仍持有来源租约，按现有任务恢复规则等待释放或到期。已提交的用户激活仍是有效业务结果。

### 阶段 3 · 收敛站点、WAF、证书与节点发布

**迁移**。把站点编译器对路由、WAF/PoW、证书、设置和 Pages 的直接仓储查询替换为公开批量读取。由发布负责 `sites.v1` 版本、摘要、编译修订、分发和应用回报。节点认证及 HTTP/WebSocket 传输留在 Agent。将 `ReportApplyLog` 中的业务更新交给发布用例，保留各引擎现有的回报去重行为和权限校验。将直接唤醒改为提交后分发，保留轮询。迁移期间复用现有发布序号、条件写入和摘要去重。

**验收**。复用 `TestRefreshSiteSnapshotCreatesAlignedPingoraPayload`、`TestBuildSnapshotReadsZoneDomainCertificates`、`TestWAFGraphSnapshotPreservesOrderAndGraphReferences` 和 `TestAgentReportApplyLogErrorMappingAndDBSanitization`。验证同输入得到等价清单、并发编译只发布当前修订、丢唤醒仍能拉取已提交版本、同内容不会重复发布、旧/新 Edge 都能校验应用。给单节点提供无效新配置，验证仍服务旧的有效配置，控制面显示该节点对应版本的应用错误。 [站点资源回归](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/config_version/pingora_payload_test.go#L31) · [应用结果回归](https://github.com/Rain-kl/OpenFlare/blob/096c20bb0cb6a96e992d96351c648613650da862/internal/apps/openflare/agent/routers_test.go#L42)

**回退**。先收口编译和发布写入实例，回退到协议兼容的上一版 Server，通过正常发布修订恢复所需配置。保留历史应用结果，避免把已下发或已应用的版本号向后改写。实际回退资格取决于上一 Server 能否读取已提交状态及已发布协议。

### 阶段 4 · 迁移 DNS、Tunnel、节点与观测的其余入口

| 迁移项 | 切换与旧入口收口 | 验收及回退重点 |
| --- | --- | --- |
| SmartDNS 与网络质量 | 保留 `qualityapi.Provider`，将 DNS 实例、策略和节点资格读取收进对应模块。SmartDNS 的编译周期、JDM 语义和 DNS 快照兼容沿现有路径迁入发布职责。清理 SmartDNS 对节点及观测内部模型的直接访问 | 执行 `TestAntiCorruptionBoundary`，对比同一拓扑和策略的实际解析结果。验证旧 DNS 节点注册、心跳、拉取、ETag、质量数据缺口及离线运行。回退时保留最近有效的 DNS 快照及源策略 |
| DNS 账号、多云指向和证书续期 | DNS 账号统一处理服务商差异，Zone 和 TLS 通过明确的查询和操作处理委派、指向和续期。替换 Zone 对多云指向成员的直接仓储查询，记录增删继续由指向模块完成 | 用可控的服务商测试账号验证记录增删和失败重试。校验证书续期及现有站点引用。回退前核对第三方已生效记录，按操作幂等性处理重试 |
| Tunnel | 隧道模块生成受限拓扑输入，Agent 负责身份与传输，发布封送 `tunnel-routing.v1`。迁走站点保存时直接处理隧道分发的技术细节，保留会改变拓扑内容的业务通知 | 复用 `TestAgentFlaredProtocol`，实测 HTTP/WebSocket 与 TCP/UDP、断线重连、跨 Relay 切换、禁用及授权失效。回退前核对双方的拓扑及租约有效期 |
| 节点、观测与运维入口 | 节点注册、隔离、角色和心跳事实通过节点公开用例。访问日志和指标沿现有 `logstore`、批量写入和访问权限，聚合结果由查询接口交给 Dashboard、Topology 及业务模块。迁走 Agent 手写的业务持久化调用 | 正常节点与不同归属节点分别验证鉴权、隔离、能力变更、区域读取及统计窗口。验证启用与关闭可选 ClickHouse 两种路径，关注丢写、重复计数和字段兼容。回退保留队列任务身份与已提交日志 |

各链路分别完成切换和发布验收。DNS 节点和 Tunnel 节点的协议矩阵分别验证。任一链路达到旧实现退役条件后关闭其兼容桥，其他链路按自己的发布兼容范围推进。 [SmartDNS 架构](./smartdns-design.md) · [隧道设计](./tunnel-design.md) · [观测数据模型](./observability-data-model.md)

### 阶段 5 · 清除全局业务仓储与兼容桥

Go 生产包已退出全局 `internal/repository` 根包。身份、自动化 OAuth、上传、通知、模板和任务各有存储入口，架构检查会拒绝重新导入旧根包。日志与分析数据继续通过 `internal/repository/logstore` 访问。剩余共享模型的迁移和发布验收单独核对。

**迁移**。按归属表梳理全局 `internal/repository` 和 `internal/model` 尚存的生产符号。OpenFlare 域已用私有入口后，迁移仍依赖全局业务仓储的用户、系统配置、上传、自动化等平台业务，保持它们的对外契约。保留公共基础设施，包括数据库连接、迁移器、`logstore`、共享查询与纯内存通用规则。同步收紧 `AGENTS.md`、CI 例外、构建、Go 生成器、任务注册与 Swagger 引用。

**验收**。生产包导入图可检查，模块之外直接访问已迁移私有表的调用均已清除，阅读和修改功能通向业务模块的唯一操作。历史任务负载可由新 Worker 处理，Server 主要运行模式均可启动。已支持的旧二进制继续握手和拉取。兼容桥、无人调用的旧仓储函数及仅对应它们的测试随最终切换退役。用于现行协议互通、升级与跨进程回归的测试继续纳入交付。

**回退**。用同一份迁移后数据启动上一阶段的 Server 和 Worker，验证任务回放及节点同步后，将该版本作为回退点。涉及旧协议或物理表列删除时分开发版，根据实际协议覆盖与备份演练确定回退窗口。

### 所有阶段的发布与回退检查

| 检查 | 交付证据 |
| --- | --- |
| 数据一致性 | 在 PostgreSQL 和 SQLite 复用代表性生产形状的数据。核对活跃路由、站点引用、Pages 现役及来源状态、Compute 区域目标与副本、节点已应用版本。逐键比对关键状态及关联，抽样验证可读产物的摘要。涉及 Goose 变更时另行演练空库安装与已有数据升级 |
| 真实链路 | 源码测试之外，至少完成受影响组件的真实节点联调。对应发布保存 Server 和节点版本、资源修订、期望与实际生效、关键操作结果及测试时间 |
| 版本兼容 | 阶段 0 从实际发布与部署记录确定支持的旧节点版本。矩阵覆盖旧 Server 配现行节点的回退组合、新 Server 配最低受支持节点、当前组合。验证握手、资源拉取、权限、缺字段和实际应用 |
| 作业切换 | 保持单一写入路径。API、Worker、Scheduler 采用同一阶段兼容的代码。若新旧同时运行会改变写入或任务语义，先暂停相关入口并等在途事务或任务完成，再切换、验证并恢复。重启后通过现有持久化事实恢复 |
| 回退演练 | 每阶段在测试环境用实际迁移数据演练回退。保留切换前备份，线上二进制回退优先使用兼容数据继续服务。恢复整库只适用于经确认的数据恢复，须核算切换后的写入和可重放记录 |
| 性能与故障 | 比较同一数据和节点规模的心跳 p95/p99、数据库连接及查询、配置保存至发布的延迟、发布至节点应用的延迟。失败注入覆盖编译中断、节点拒绝、重复任务、控制面短时不可达。任何明显退化先定位后决定是否切换 |

## 旧实现退役清单

| 退役对象 | 替代位置 | 删除条件 |
| --- | --- | --- |
| 全局 `apps → repository → model` 作为新增业务代码的唯一依赖规则 | 顶层业务模块及私有持久化 | 阶段 0 确立新规则，阶段 5 移除共享业务仓储及模型的最后一批导入。平台数据库、分析存储和公共工具继续按各自职责提供能力 |
| `agent/compute.go`、`agent/logics.go` 对仓储调度入口的直接调用，及全局 `ReconcileComputeTargets` | Compute 用例与私有状态更新 | 两处心跳入口都复用新用例，重连、隔离、失效回报和并发已验证 |
| 全局 `ListComputeRouting` 的私有表联查，`compute/routing.go` 中跨域资源组装职责 | 公开批量读取、发布编译以及模块拥有的查询投影 | 新发布链路覆盖区域与主区域两种协议行为，运行时结果对照通过。原有计算授权与路径算法复用在其所属模块 |
| 应用层对 `repository.WithPagesTx` 及裸 `*gorm.DB` 的所有 Pages 调用，跨层 `SwitchPagesDeploymentTx` | Pages 用例与私有事务 | 手动、自动、项目绑定及清理切换完成，事务和产物保留回归通过，旧函数无在途任务依赖 |
| `config_version` 从各域内部取数，Agent 内的重复资源组装和应用结果业务更新 | 编译输入接口、发布模块及 Agent 传输适配 | 站点或节点资源全量对照、版本和摘要兼容、拒绝及重试均通过。现有修订、防并发和健康快照机制归新职责继续维护 |
| 各模块迁移过程中的全局 DAO 导出、GORM 类型别名、转发函数、兼容例外 | 单一归属模块的正式入口 | 搜索无生产引用，路由、任务、Bootstrap、序列化和生成物均已核对。兼容桥的删除点由所属迁移阶段管理 |

已发布的旧资源形态按实际节点支持矩阵独立退役。已执行的历史 Goose 迁移继续服务升级路径。物理表或列的删除须有独立迁移、备份、回退演练和已无使用的证据。

## 两年内的容量与演进判断

两年规划以区域滚动发布、更多站点策略、DNS/隧道节点增加和控制面多实例为主要变化。阶段 0 记录实际规模和延迟预算。在每个发布里程碑按同一负载采样。模块独立性用变更范围验证，运行容量用真实节点与查询指标验证。

| 将来的变化 | 用现有目标架构先处理 | 重评进程边界的信号 |
| --- | --- | --- |
| 节点、站点与区域增长 | 先量化批量读取、编译、快照体积和拉取延迟，复用 Worker 运行方式及现有资源范围 | 单独扩容 Worker、缩小查询或快照范围后，仍持续超出已确定的发布或心跳时延预算 |
| Compute 调度量与观测数据上升 | 调度归 Compute，遥测归观测，各自有独立写入和查询入口。先看主库竞争以及队列等待 | 压测或事故证明其中一条链路持续挤占另一条，且需要独立资源、故障恢复或发布节奏 |
| 配置可用性与故障隔离要求提高 | 保留版本化发布、节点最后健康配置和现有权限。评估多控制面实例下的编译去重与写入一致性 | 明确需要跨地域独立运作，且目标恢复时间或隔离范围超出现有主控部署能力 |

容量验收的数值目标由实际节点数量、变更频率、部署版本及服务等级基线确定。评审本计划时先确认模块归属和第一批切换范围，阶段 0 记录容量与升级参数。参考 [Shopify 模块化单体实践](https://shopify.engineering/shopify-monolith) 与 [Kubernetes 控制器的期望状态模型](https://kubernetes.io/docs/concepts/architecture/controller/)。
