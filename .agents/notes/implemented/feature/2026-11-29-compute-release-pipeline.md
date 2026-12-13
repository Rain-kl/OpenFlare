# Agent Note: Compute 部署包、发布权威与区域收敛

Status: implemented

## Problem

Compute 的发布最初把"现役版本"存在应用行上（`pending_deployment_id`、`active_deployment_id`、`release_sequence`、`executor_node_id`、`placement`、`draining_until`、`reserved_until`），只支持"一个应用一个现役版本、固定一台执行器"。按区域部署引入后，同一应用在不同区域可以有不同目标版本，同一实例可以同时持有新旧两个包的就绪租约，应用行上的单一指针无法表达这些状态。

部署包本身也没有校验契约：ZIP 里两个成员、压缩/解压上限、成员类型、Component 文件头、精确长度、SHA-256 与 JSON 清单，全靠摄取入口自觉检查。

## Decision

### 部署包与校验

`openflare compute pack` 在开发机或 CI 把已编译的 WASI HTTP Component 封装为 ZIP，写入版本化 `openflare.json`，归档完成后才发布目标文件（已有文件保持原状）。`openflare compute verify` 与摄取入口共用 `computepackage.Inspect`：校验根目录两个成员、压缩与解压上限、成员类型、Component 文件头、精确长度、SHA-256 与无歧义 JSON 清单。

**包校验与执行就绪是两个阶段**：控制面摄取复用前者，执行器仍须检查 WASI HTTP 世界、链接与宿主资源权限。

部署来源（上传 / URL / GitHub Release 产物）都经同一 Component 封装、部署包校验与 `upload.Ingest`。GitHub Release 复用 Pages 的 `githubrelease` 集成；公网 HTTPS 直链与 GitHub 共用地址解析、校验与固定地址拨号，直链来源只保存协议与主机。

### 发布权威收敛到区域目标

`of_compute_targets`（`region_id = 0` 为主区域，`> 0` 为区域节点标签）是唯一持久化发布权威。应用级全局发布状态、旧 `prepare` / `activate` 接口、全在线入口前置校验与固定选机/placement 分组逻辑全部移除。

迁移 `202612020012_adopt_compute_regional_targets.sql`：仅接管 `owner_user_id > 0` 且已绑定现役版本的项目，写入 `of_compute_targets (region_id = 0)` 并回填 `of_compute_replicas (region_id = 0, serving = TRUE)` 与 `retire_at` 排空截止时间；在**同一事务内确认全部现役应用均可接管**后，才清理遗留 `region_id IS NULL` 的副本行。归属待确认时修正归属后可重跑迁移。

迁移 `202612020013_retire_legacy_compute_release_columns.sql` + `verifyComputeTakeover`：校验不存在未接管的 `active_deployment_id IS NOT NULL` 后删除旧发布列与 `idx_of_compute_deployments_executor`，并把 `of_compute_replicas.region_id` 收紧为 `NOT NULL DEFAULT 0`。

[Edge 心跳](../simplification/2026-12-12-edge-heartbeat-protocol.md)与历史部署迁移验收都走 `BuildRollingComputeRouting`。`ListRoutingSnapshot(ctx, ownerID, now)` 从 `of_compute_targets` 读取各区域的目标版本，从 `of_compute_replicas` 读取每个副本实际就绪的版本。主区域（`region_id = 0`）也按区域发布，切换目标时保留仍在服务的旧版本副本。

查询顺序也是发布契约的一部分：目标按项目、区域排序，副本在同一区域内再按执行器 ID 排序，探针按节点 ID 排序。控制面按此顺序过滤并合并相邻副本；若调整查询或并行取数，须先恢复这个顺序，否则同一项目的同一区域可能被拆成多条路由。

### 滚动、排空与回收

实例为目标包上报就绪后，主控在同一事务中停止给该实例的旧包签发新调用；其他实例继续服务其已就绪包；旧包保留到已签发调用的授权到期。Edge 用副本的**实际包 ID** 构造调用授权与请求头；滚动部署期间跳过 Compute 响应缓存。

已有目标被替换时记录原包最近被引用的时间。系统清理只回收已部署过的包，保留其他区域的目标、仍有有效租约的旧包与等待排空的调用。更新目标与解除旧包引用使用同一个应用行锁；清理后保留版本历史与摘要。

上传进入删除状态后才尝试回收对象；仍有任何有效上传引用同一存储路径时保留对象，后续清理重试。通用文件秒传不再从 Compute 专用上传复用对象。

### 发布链路

`make package-compute VERSION=…` 与 CI 共用同一打包入口，在 amd64/arm64 Linux 生成独立归档（剥离符号的二进制、版本文件、许可证、SHA-256 清单），现有 Edge 构建无需引入 Wasmtime。`compute-v*` 是发布版本来源；手动重建指定标签不移动镜像通道。仓库原有的预发布清理按已知组件收集 Git 标签再删除表外 Release，Compute 显式跳过该清理，使正式版与 Canary 保持可安装。

安装脚本按 GitHub Release 与本机架构选包，更新只替换程序及随包安装脚本，保留 systemd 单元与节点令牌；切换后在本机检查控制 socket，启动失败时恢复旧二进制。Tunnel 模式沿用 `openflared` 账户访问 `0600` 的 Unix socket。控制台复制的单行命令通过 `--install-or-update` 选择自动模式；安装器取得安装锁后检查 systemd 单元，复用原有安装与更新流程。

### 表结构清理

Compute 初始迁移直接创建副本表。`64c9efe3` 的已上线迁移不涉及 Compute，后续未发布版本的单节点准备表、数据回填与反向映射已删除；OFPD 仍保留从已上线 Pages ZIP 生成 OFPD 的升级路径。

## Alternatives considered

**保留应用行上的现役指针，另加区域表**。能少改迁移，但两套权威同时存在时必须回答"冲突时以谁为准"，而按区域部署的语义要求每个区域独立推进版本。单一权威是唯一能让"某区域已切到 v2、另一区域仍在 v1"成立的设计。

**迁移直接删除旧列**。简单，但存量实例里只要有未接管的 `active_deployment_id`，删除就等于丢发布状态。先接管、事务内确认、再删列，是唯一可回滚的顺序。

**部署包只校验 SHA-256**。够用但不够：ZIP 里的路径穿越、成员类型、解压炸弹、JSON 清单歧义都会在解包阶段造成问题；`Inspect` 在摄取入口一次性把所有结构性约束检查完。

**让 Compute 也走统一的预发布清理**。会让正式版与 Canary 的 Release 被误删，破坏安装脚本的版本发现；显式跳过是必要的例外。

## Consequences

收益：同一应用可按区域推进不同版本，滚动期间旧包保留到授权到期，实例实际运行的包 ID 决定调用授权；部署包在摄取入口就有结构级校验；发布权威从 7 个字段收敛为一张表。

代价：迁移必须一次性接管全部现役项目，归属不确定的项目会让迁移停在"确认"这一步；`ComputeDeploymentView` 不再含 `preparation` 与 `reserved_until`，Swagger 与前端文案需要同步清理；`region_id` 收紧为 `NOT NULL` 后，任何仍按 `region_id == null` 判断的查询都会失效。

已知坑：复用同一 `*gorm.DB` 连续执行多条 `Where` 更新时必须用 `Session(&gorm.Session{})` 隔离状态，否则前序表别名或条件会泄漏到后续语句；测试并发写 `:memory:` SQLite 时需 `SetMaxOpenConns(1)`，避免多连接各自打开独立的空内存库。
