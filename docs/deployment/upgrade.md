# 升级与维护

升级前先备份主关系数据库，并确认在线边缘节点已同步当前站点配置。

## Edge 上报协议 v3

**先给所有组件备好同一发布批次的安装包，再统一切换。** 新主控拒绝旧版 Edge 注册和心跳（HTTP 400），旧客户端日志可能只显示状态码。新版 Edge 拒绝使用旧主控返回的回执和更新指令。心跳失败后，不能指望控制台远程更新旧节点。

1. 盘点所有角色，包括离线节点。提前在各主机或独立部署通道准备好新包和回滚包，防止旧镜像自动重连。仅有 `access-log-receipts-v1` 标记无法确认节点已升级到 v3。
2. 在维护窗口摘流。旧组件仍运行时，排空没有逐批回执的旧日志队列，核对数据库中结果待确认的写入。旧队列无法核实时暂缓切换。停写并暂停清理，备份主库、日志库和 Edge 私有状态目录，包括已有的 `identity.json`、`access-logs.jsonl` 和 `access-logs.inflight.json`。保留原节点身份、文件权限和冻结批次原文。
3. 停妥旧进程后，先启动一个新主控完成迁移，检查日志写入器。再启动同一发布批次的其余角色和全部 Edge。逐个核对注册、心跳、配置同步，并用测试请求确认数据库回执能释放对应批次，再恢复流量。HTTP 200 本身不确认日志入库，七天接收窗口及本地缓冲上限仍然有效。
4. 若切换失败，保持摘流，停止新版本写入并保全现场。核对新增写入和回执后，主控、全部 Edge 及其余角色一起回滚。只有核实备份之后的写入都已妥善处理，才能恢复同一检查点的数据库与节点状态。不要清空缓冲、重建批次 ID 或只回退一端。

Edge 的 `performance.v1` 不再包含 `cache_capacity_mib`。即使策略未修改，升级后资源摘要也会变化。按旧摘要拉取会收到 HTTP 409，请使用下次心跳中的新摘要。OFC 配额和 `cache_max_object_mib` 单对象上限沿用原值，无需清空缓存。

## 升级至配置契约 v4（TLS 私钥内存态）

配置契约 v4（`tls-memory-keys-v1`）不再将 TLS 私钥写入快照文件：

1. 将 Server 与所有 `openflare-edge` 同步升级至支持 `POST /api/v1/agent/tls/keys` 的兼容版本。
2. 迁移 `202611230002_scrub_config_version_private_keys.sql` 会自动清除历史快照中残留的私钥字段并触发重编。
3. 离线冷重启期间，节点立即从本地快照恢复 HTTP 服务，待控制端恢复连通后自动拉取内存私钥恢复 HTTPS，无需重启。

## 独立 Relay 迁入 Edge

升级主控会清除旧 Relay、中继池和仅由旧 Relay 监听的 TCP/UDP 服务。现有逻辑隧道、令牌和站点绑定继续使用。按[迁移独立内网穿透中继](./relay.md)启用 Edge 接入并更新连接器。站点会在新版连接器建立 Edge 会话后恢复。

## OpenFlare Server 升级

### 备份数据库

```bash
# PostgreSQL
docker compose exec postgres pg_dump -U openflare openflare > openflare_backup_$(date +%Y%m%d).sql

# SQLite
cp ./openflare-data/openflare.db ./openflare-data/openflare_backup_$(date +%Y%m%d).db
```

也可以在控制台打开「数据管理 → 功能区 → 数据库备份导出」。点击「开始导出」后，Worker 会生成 SQLite `.db` 或 PostgreSQL `.sql` 并保存到当前存储。完成后在同一区域点击「下载备份」，关闭页面不会中断导出。管理员可下载这些临时文件，已生成超过一小时的备份由下一次每日系统垃圾清理回收。用于升级或恢复的备份请先下载并保存到独立位置。

Worker 需要足够的临时磁盘空间生成备份。API 与 Worker 分开部署且使用本地存储时，两者需访问同一个上传目录。使用对象存储时，控制台从存储源站读取备份，桶和 CDN 自身的访问权限由存储配置决定。

### 首次升级威胁情报中心

1. 安排维护窗口，暂停写入并备份主库和日志库。若主库的 `log_database` 是 `clickhouse`，升级时仍需启用并连接原 ClickHouse 实例；禁用它会阻止主控启动。另见[日志库升级与切换](../design/logstore.md#访问小时首次升级和切库)。
2. 从早于 `202612120036` 的版本升级时，在主库执行以下只读检查。若返回键名，说明自定义配置占用了新版保留键。先备份并迁移原有配置及其引用，再升级。不要沿用原值开启详情采集，也不要跳过迁移。

   ```sql
   SELECT key FROM w_system_configs
   WHERE key IN ('request_detail_capture_enabled', 'request_detail_retention_days');
   ```

3. 按 [Edge 上报协议 v3](#edge-上报协议-v3) 切换全部组件，验证迁移和回执后恢复服务。

### 更新服务

```bash
# Docker Compose
docker compose pull && docker compose up -d

# 源码部署
git fetch --tags && git checkout <TARGET_VERSION_TAG>
make build-embedded && ./bin/openflare-server all
```

Server 启动时自动执行未运行的 goose 迁移并重编站点快照。低于 `v3.5.0` 的旧部署须先升级至 `v3.5.0`，再继续升级至当前版本（`v3.5.0` 及之前的历史迁移已合并为基线脚本）。

### 平台版本升级框架与通知弹窗

Server 在数据库迁移与子系统装配完成后会自动执行平台版本升级核对（`internal/platform/upgrade`）：

1. **按序升级与断点续升**：将 `w_app_versions` 中未应用的版本按语义化版本从低到高依次执行（例如从 `4.1` 跨版本升级到 `4.3` 时依次处理 `4.2`、`4.3` 的 Go 升级逻辑并逐条标记已应用）。若中间某一版本执行失败，服务会记录错误信息并拒绝启动；修复后重启将从失败版本继续，不会重复执行已成功的版本。
2. **多进程互斥与全新安装识别**：使用 PostgreSQL 主库时，`all`、`api`、`worker` 和 `scheduler` 在读取 Goose 版本之前取得同一把会话级咨询锁，关系库与已启用的 ClickHouse 迁移结束后释放。应用版本核对阶段重新获取同一把锁。每个启动中的进程需为锁预留一个连接，使用直连或会话级连接池。该锁不阻止旧版写入，SQLite 仍需单进程升级。全新空库初始化时自动将已有版本标记为已应用与已确认，避免新部署首次登录弹出升级成功提示。
3. **管理员升级弹窗与历史审计**：升级完成后，管理员登录控制台将看到聚合的升级成功弹窗（可查看各版本说明或稍后提醒，确认后记录 `is_confirmed = TRUE` 不再重复弹出），在 **系统设置 → 系统信息**，版本卡片右侧显示升级记录（窄屏时在下方），可在卡片内滚动查看版本、更新说明与升级时间。

## OpenFlare Edge 更新

以下远程更新方式要求当前主控和节点的注册与心跳协议一致。

- **自动更新**：在 **边缘节点 > 节点列表** 编辑节点，开启 **自动更新节点** 并保存。支持托管更新的 Linux systemd 节点首次启用时检查一次，此后每 6 小时检查一次。心跳发现主控版本变化时，节点会立即检查，无需等到下个周期。
  - 正式版主控对应 Edge 正式版。Canary、其他预发布版和 `dev` 主控对应 Edge 开发版。主控版本名固定为 `canary` 或 `dev` 时，节点也会比较主控返回的构建时间。
  - 节点选择对应渠道中适合本机架构的最新 Edge 版本，只有比当前版本新才安装。切换渠道不会自动降级。关闭自动更新后，节点仍可接受手动更新。
  - 主控和节点都升级到支持此功能的版本后，节点才能跟随主控渠道。旧主控未返回版本时，自动更新仍检查正式版。
- **手动更新**：在节点详情点击 **更新边缘节点**，选择正式版或 Canary 标签。手动指定的版本优先。
- **主机脚本更新**：更新程序并按安装模板重写主 unit。脚本保留现有启动参数、systemd drop-in、令牌、快照与 GeoIP 库。

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflare-edge.sh | sudo bash
  # 预览版附加 canary；指定版本附加 --version edge-vX.Y.Z
  ```

- **Docker 更新**：保留 `openflare-edge-data` 数据卷，拉取 `:latest`（或 `:canary`）并重建容器。

主机脚本以 root 运行，可应用 systemd 配置变更。控制台的 Edge 自更新由服务进程运行，只更新程序。需要同步 unit 时，使用主机脚本。

## OpenFlare Compute 更新

- **控制台命令更新**：在计算实例的 **部署与设置** 中选择部署版本，点击 **复制脚本**，然后在已安装的主机上执行这条命令。脚本同步主 unit，沿用现有主控地址和节点令牌。
- **主机脚本更新**：使用 [Compute 更新命令](./openflare-compute.md#更新与回滚) 下载当前安装脚本并执行 `--update`。追加 `canary` 可切换到预览版，追加 `--version compute-vX.Y.Z` 可指定版本。
- **Docker 更新**：保留配置文件挂载，拉取对应标签并重建容器。命令与参数见 [Compute 部署指南](./openflare-compute.md#docker-部署)。

## OpenFlare DNS 更新

以下远程更新方式要求当前主控和节点的注册与心跳协议一致。

- **控制台远程更新**：已启用 `openflare-dns-update.path` 的 systemd 主机可在 **DNS 管理** > **SmartDNS** > **权威实例** 执行单台或批量更新（启动失败时自动回滚）。
- **主机脚本更新**：保留 `identity.json`、`last-snapshot.bin` 与 GeoIP 库：

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflare-dns.sh | sudo bash
  # 预览版附加 canary；指定版本附加 --version dns-vX.Y.Z
  ```

- **Docker 更新**：保留 `openflare_dns_data` 数据卷，拉取 `:latest`（或 `:canary`）并重建容器。

## OpenFlared 更新

以下远程更新方式要求当前主控和节点的注册与心跳协议一致。

- **控制台远程更新**：非 root 的 systemd 主机可在 **内网穿透** 隧道详情页触发更新或开启每 6 小时的稳定版自动检查（双槽位 `next -> trial -> active` 试运行切换）。
- **主机脚本更新**：

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflared.sh | sudo bash
  # 预览版附加 canary；指定版本附加 --version tunnel-vX.Y.Z
  ```

- **Docker 更新**：保留原数据卷与环境变量，拉取最新镜像重建容器。

## 回滚与排障

升级后若服务未就绪，先检查日志：

```bash
sudo journalctl -u openflare-edge -n 100 --no-pager
sudo journalctl -u openflare-dns -n 100 --no-pager
sudo journalctl -u openflared -n 100 --no-pager
```

跨协议回滚请先按上面的整套回滚流程核对数据。手动指定各组件历史标签时，使用对应更新脚本传入 `--version <TAG>` 即可，无需重设令牌或状态目录。
