# Pages 静态托管设计

OpenFlare Pages 通过控制面导入预构建静态产物并绑定域名。主控接收上传或从外部来源拉取归档，完成安全性与入口校验后保存为不可变部署。`openflare-edge` 从 `sites.v1` 确定域名绑定的项目，并通过独立的 Pages 同步循环更新发布指针。 [Pages 与边缘计算资源按需分发设计](./edge-artifact-cache-design.md)

已转换的部署使用 [OFPD](./ofpd-ofc-design.md)。Edge 持有发布描述，直接按路径定位索引和数据块。启动时无需准备静态归档，首块验证通过后即可流式响应。旧归档同步用于尚未发布 OFPD 的项目。

---

## 1. 核心定位与部署源

* **三类部署源**：每个项目可保持纯手工上传（`manual`），或绑定单个可变来源（`Remote URL` / `GitHub Release`）。变更或移除来源配置不影响既有的不可变部署与现役线上版本。
* **产物流水线统一**：本地上传与外部同步统一走「下载 / 接收归档 → 流式内容与路径安全校验 → `upload.Ingest` 入库 → 创建或复用 Deployment」。手工上传默认停留在候选态（`candidate`），需管理员显式激活；外部源手动同步与 GitHub `latest` 自动更新（启用 `auto_update_enabled` 后）在同一业务事务内创建并激活新部署，支持一键原子回滚历史版本。
* **后台来源巡检**：内置系统任务 `openflare:pages_source_scan`（默认每 5 分钟运行一次，每批最多串行检查 20 个启用自动检查的 GitHub `latest` 来源）按「恢复过期租约 → 补偿孤儿上传 → 扫描到期来源」执行；手动同步与自动同步通过 `config_version` 与租约机制互斥防重。

---

## 2. 系统架构与数据流

```mermaid
flowchart TD
    Visitor["访客 / 浏览器"] -->|HTTPS / HTTP| Edge["openflare-edge 数据面<br/>TLS / WAF / PoW / 站点认证"]
    Edge -->|"命中 api_proxy_path (重写 URI)"| Backend["后端动态 API 服务"]
    Edge -->|"按路径定位已发布版本的索引和数据块"| OFC["OFC 内存 / 磁盘"]
    OFC -->|"已授权的不可变数据块"| Peer["同组 Edge"]
    OFC -->|"以短期地址直读区间"| UploadStore
    OFC -->|"固定版本区间代理"| Server
    Edge -->|"项目尚无 OFPD 时使用旧版本目录"| Disk["本机旧展开目录"]

    Admin["管理员 / 定时巡检"] -->|上传 / Remote URL / GitHub Release| Server["OpenFlare Server 控制面"]
    Server -->|upload.Ingest| UploadStore[("平台文件存储")]
    Server -->|"心跳 / WebSocket config_changed"| Sup["openflare-edge 控制监督环路"]
    Sup -->|"站点快照与 TLS 配置"| Edge
    Sup -->|"交付目录摘要"| PagesSync["独立 Pages 同步循环"]
    PagesSync -->|"摘要变更后拉取 pages-delivery.v1"| Server
    PagesSync -->|"尚无 OFPD 时下载、校验并展开"| Disk
    PagesSync -->|"持久化已就绪的 OFPD 发布指针"| Edge
```

### 控制面实体（`internal/controlplane/pages`）

Pages 模块负责项目、部署来源、归档、OFPD 和保留期。手动激活与来源同步在各自的来源校验通过后，使用同一部署切换操作推进现役指针。站点绑定按项目 ID 顺序加锁。项目删除持有同一项目锁，检查所有站点引用，包括已停用的路由。

| 表名 | 核心职责 |
| :--- | :--- |
| `of_pages_projects` | 项目名称、Slug、启用状态、子目录 `root_dir`、入口文件（默认 `index.html`）、`spa_fallback_enabled` / `spa_fallback_path` 与 API 反代规则（`api_proxy_enabled` / `api_proxy_path` / `api_proxy_pass` / `api_proxy_rewrite`） |
| `of_pages_project_sources` | 可变外部来源配置（`source_type`、`config_version` 防旧任务覆盖；完整远程 URL 仅保存在服务端配置中，不泄露至对外响应或日志） |
| `of_pages_project_source_runtime` | 与来源 1:1 关联运行态游标（ETag、已见/已应用 revision、退避与租约，状态为 `idle` / `checking` / `update_available` / `syncing` / `failed` / `attention`） |
| `of_pages_deployments` | 不可变部署事实（项目内递增部署号、整包 SHA-256 `checksum`、`upload_id`、文件数与总字节数、来源 provenance 快照） |
| `of_pages_deployment_files` | 常规文件路径与实际字节数清单 |

### 双轨版本关系

Edge 只接收与其所属用户相同的 Pages 项目交付。归属校验覆盖目录、旧包、OFPD 区间、直读授权和预热租约。处于不同区域的同用户 Edge 可以在 Mesh 上复用已验证的项目数据块。

主配置版本（`sites.v1`）携带稳定的 Pages 项目锚点及入口、SPA 和 API 代理策略。项目激活或回滚后，Edge 通过心跳获得绑定当前站点修订的 `pages-delivery.v1` 摘要，摘要变化时在后台拉取目录。主控按不可变站点快照缓存项目授权集合，交付目录批量读取现役归档、已发布 OFPD 和旧版读期限。旧版主控继续提供 `latest/hash`。Edge 将预检通过的 OFPD 与静态根目录、入口和 SPA 规则一起持久化。旧版本续读以主控发布的 15 分钟期限为准。目录超过 15 分钟未确认时，Edge 暂停使用依赖该目录的 OFPD。节点重启后先确认目录，再继续服务此类 OFPD。

---

## 3. 安全校验、容量边界与生命周期

### 3.1 控制面入库约束

* **支持格式**：`zip`、`tar.gz`/`tgz`、`tar.xz`/`txz`、`tar.bz2`/`tbz2`、`tar`、`7z`。
* **体积与数量限制**：压缩包上限由 `pages_max_package_size_mb`（默认 `100 MiB`，可调范围 `1–2048`）控制；展开后单文件及总大小上限为「包上限 × 4」（不低于 `100 MiB`）；常规文件数不超过 `1,000` 个。校验过程采用流式读取实际字节，不一次性将归档读入内存。
* **安全防御**：拒绝任何软链接（symlink）、`..` 路径逃逸与绝对路径，自动剥离打包产生的单一公共根目录前缀，并校验配置的入口文件确实存在于解包目录。
* **历史版本裁剪**：`pages_max_history_count`（默认 `20`，`0` 表示不限制）在部署后自动裁剪超出上限的非激活部署，并通过 `upload.Remove` 幂等清理关联上传记录（`history_count=1` 时保留当前激活与最新候选版本）。

### 3.2 边缘节点同步与服务（`components/edge/src/pages/`）

1. **同步发布指针。** Edge 核对目录的站点修订、摘要和内容索引，将最后就绪的 OFPD 与静态路径设置一起持久化。新包准备期间，旧包在许可期限内继续服务。请求固定指针，并校验所用索引页和数据块。
2. **兼容原始归档。** 项目尚无 OFPD 时，用强 `If-Match` 流式下载 `/latest/package`。节点校验整包 SHA-256，隔离解压、复核文件数及入口后发布本地目录，再核对当前版本未在下载期间被替换。后台一次准备一个归档，失败项目独立退避重试。
3. **请求执行路径（`components/edge/src/pages/serving.rs`）**：
   * 在 Pingora 请求管线完成 Site Auth、WAF 与 PoW 校验后，优先判定 `pages_api_target`；若命中 `api_proxy_path`，按 `api_proxy_rewrite` 改写 URI 与查询串并转发至 `api_proxy_pass` 上游（兼容 WebSocket 升级）；
   * 静态请求先过滤 `..`、`\`、`\0` 与 `.openflare-pages.json` 等非法片段；命中目录且缺少末尾 `/` 时响应 `301` 补全斜杠；文件不存在且启用 `spa_fallback_enabled` 时回退渲染 `spa_fallback_path`（默认 `index.html`）；非 `GET`/`HEAD` 请求返回 `405`；
   * OFPD 使用文件 SHA-256 生成强 `ETag`，旧展开目录使用修改时间和文件长度。支持 `Last-Modified`、条件请求、`If-Range` 与单段 `Range`，按最多 64 KiB 的块流式写出。开启站点认证时强制附加 `Cache-Control: private, no-store`。
4. **旧目录迁移。** 本机首次切换 OFPD 后等待 15 分钟，核验根索引后撤下旧发布指针。节点每 5 秒最多回收一份旧展开目录或中断暂存。
