# Pages 静态托管设计

全量部署同步的后续调整见 [Pages 与边缘计算资源按需分发设计](./edge-artifact-cache-design.md)。

OpenFlare Pages 将「预构建静态产物导入」与「反向代理域名绑定」统一纳入控制面管理：控制面接收本地归档上传或从外部来源拉取预构建包，经统一安全性与入口校验后持久化为不可变部署（Deployment）；`openflare-edge` 通过 `sites.v1` 项目锚点按需同步当前激活包的最新哈希与内容，在本地直接提供支持 `ETag`、`Range`、SPA Fallback 与内嵌 API 代理的静态服务。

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
    Edge -->|"读取 Pages 项目当前映射"| Disk["$STATE_DIR/pages/projects/{project_id}/releases/{hash}"]

    Admin["管理员 / 定时巡检"] -->|上传 / Remote URL / GitHub Release| Server["OpenFlare Server 控制面"]
    Server -->|upload.Ingest| UploadStore[("平台文件存储")]
    Server -->|"心跳 / WebSocket config_changed"| Sup["openflare-edge 控制监督环路"]
    Sup -->|"站点快照与 TLS 配置"| Edge
    Sup -->|"唤醒"| PagesSync["独立 Pages 同步循环"]
    PagesSync -->|"查询 latest/hash"| Server
    PagesSync -->|"按摘要下载、校验、解压、原子切换"| Disk
    PagesSync -->|"更新 pages/releases.json 中的版本指针"| Edge
```

### 控制面实体（`internal/apps/openflare/pages`）

| 表名 | 核心职责 |
| :--- | :--- |
| `of_pages_projects` | 项目名称、Slug、启用状态、子目录 `root_dir`、入口文件（默认 `index.html`）、`spa_fallback_enabled` / `spa_fallback_path` 与 API 反代规则（`api_proxy_enabled` / `api_proxy_path` / `api_proxy_pass` / `api_proxy_rewrite`） |
| `of_pages_project_sources` | 可变外部来源配置（`source_type`、`config_version` 防旧任务覆盖；完整远程 URL 仅保存在服务端配置中，不泄露至对外响应或日志） |
| `of_pages_project_source_runtime` | 与来源 1:1 关联运行态游标（ETag、已见/已应用 revision、退避与租约，状态为 `idle` / `checking` / `update_available` / `syncing` / `failed` / `attention`） |
| `of_pages_deployments` | 不可变部署事实（项目内递增部署号、整包 SHA-256 `checksum`、`upload_id`、文件数与总字节数、来源 provenance 快照） |
| `of_pages_deployment_files` | 常规文件路径与实际字节数清单 |

### 双轨版本关系

主配置版本（`sites.v1`）携带稳定的 Pages 项目锚点及入口、SPA 和 API 代理策略。项目激活或回滚后，独立同步循环读取 `latest/hash`，等资源就绪后原子切换项目版本。站点快照应用和冷启动恢复独立于本地归档状态。尚无可用版本的静态资源请求返回 `503`，应用过的版本继续服务至替代版本就绪。

---

## 3. 安全校验、容量边界与生命周期

### 3.1 控制面入库约束

* **支持格式**：`zip`、`tar.gz`/`tgz`、`tar.xz`/`txz`、`tar.bz2`/`tbz2`、`tar`、`7z`。
* **体积与数量限制**：压缩包上限由 `pages_max_package_size_mb`（默认 `100 MiB`，可调范围 `1–2048`）控制；展开后单文件及总大小上限为「包上限 × 4」（不低于 `100 MiB`）；常规文件数不超过 `1,000` 个。校验过程采用流式读取实际字节，不一次性将归档读入内存。
* **安全防御**：拒绝任何软链接（symlink）、`..` 路径逃逸与绝对路径，自动剥离打包产生的单一公共根目录前缀，并校验配置的入口文件确实存在于解包目录。
* **历史版本裁剪**：`pages_max_history_count`（默认 `20`，`0` 表示不限制）在部署后自动裁剪超出上限的非激活部署，并通过 `upload.Remove` 幂等清理关联上传记录（`history_count=1` 时保留当前激活与最新候选版本）。

### 3.2 边缘节点同步与服务（`edge/src/pages/`）

1. **下载前后校验。** `PagesSyncer` 拉取 `/api/v1/agent/pages/projects/{project_id}/latest/hash`。本地版本尚未就绪时，用强 `If-Match` 流式下载 `/latest/package`（节点硬上限 `2 GiB`）。下载后检查整包 SHA-256 并再次查询 `latest/hash`，避免把下载期间已被替代的版本设为本机现役。
2. **隔离解压与复核。** 归档在同卷随机临时目录解压，拒绝链接、特殊文件和路径逃逸。核对文件数、总字节和入口文件后写入 `.openflare-pages.json`，再原子移动到 `releases/{hash}`。后台一次准备一个归档，失败项目按独立退避重试。
3. **请求执行路径（`edge/src/pages/serving.rs`）**：
   * 在 Pingora 请求管线完成 Site Auth、WAF 与 PoW 校验后，优先判定 `pages_api_target`；若命中 `api_proxy_path`，按 `api_proxy_rewrite` 改写 URI 与查询串并转发至 `api_proxy_pass` 上游（兼容 WebSocket 升级）；
   * 静态请求先过滤 `..`、`\`、`\0` 与 `.openflare-pages.json` 等非法片段；命中目录且缺少末尾 `/` 时响应 `301` 补全斜杠；文件不存在且启用 `spa_fallback_enabled` 时回退渲染 `spa_fallback_path`（默认 `index.html`）；非 `GET`/`HEAD` 请求返回 `405`；
   * 响应自动生成强 `ETag`（`"{mtime:x}-{size:x}"`）与 `Last-Modified`（支持 `304 Not Modified`），完整支持 `Accept-Ranges: bytes`、`If-Range` 与单段 `Range`（`206 Partial Content` / `416 Range Not Satisfiable`），以 `64 KiB` 分块流式写出。开启站点认证时强制附加 `Cache-Control: private, no-store`。
4. **旧目录迁移。** 按需 OFPD 取件上线并确认现役和回滚版本可读后，再按节点回收旧 `releases/*`。
