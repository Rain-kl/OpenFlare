# 升级与维护

升级前先备份主关系数据库，并确认在线边缘节点已同步当前站点配置。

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

### 更新服务

```bash
# Docker Compose
docker compose pull && docker compose up -d

# 源码部署
git fetch --tags && git checkout <TARGET_VERSION_TAG>
make build-embedded && ./bin/openflare-server all
```

Server 启动时自动执行未运行的 goose 迁移并重编站点快照。

### 平台版本升级框架与通知弹窗

Server 在数据库迁移与子系统装配完成后会自动执行平台版本升级核对（`internal/platform/upgrade`）：

1. **按序升级与断点续升**：将 `w_app_versions` 中未应用的版本按语义化版本从低到高依次执行（例如从 `4.1` 跨版本升级到 `4.3` 时依次处理 `4.2`、`4.3` 的 Go 升级逻辑并逐条标记已应用）。若中间某一版本执行失败，服务会记录错误信息并拒绝启动；修复后重启将从失败版本继续，不会重复执行已成功的版本。
2. **多进程互斥与全新安装识别**：PostgreSQL 通过会话级咨询锁防止多副本或 `api` / `worker` 并发重复升级；全新空库初始化时自动将升级型历史版本标记为已应用与已确认，避免新部署首次登录弹出升级成功提示。
3. **升级弹窗与协议确认**：升级完成后，管理员登录控制台将看到聚合的升级成功弹窗（可查看版本说明或稍后提醒，确认后记录状态不再弹出），历史升级记录可在 **系统设置 → 系统信息** 查看；同一机制也支持为后续版本配置全员可见的隐私许可或使用说明同意弹窗（`notice_kind = 'consent'`、`notice_scope = 'all_users'`、`require_consent = TRUE`），记录按用户落盘至 `w_app_version_acks`。

## OpenFlare Edge 更新

- **控制台远程更新**：在 **节点管理** 节点详情点击 **更新边缘节点** 选择稳定版或 Canary 标签，或开启 **自动更新节点**（每 6 小时自动检测稳定版）。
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

- **控制台远程更新**：已启用 `openflare-dns-update.path` 的 systemd 主机可在 **DNS 管理** > **SmartDNS** > **权威实例** 执行单台或批量更新（启动失败时自动回滚）。
- **主机脚本更新**：保留 `identity.json`、`last-snapshot.bin` 与 GeoIP 库：

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflare-dns.sh | sudo bash
  # 预览版附加 canary；指定版本附加 --version dns-vX.Y.Z
  ```

- **Docker 更新**：保留 `openflare_dns_data` 数据卷，拉取 `:latest`（或 `:canary`）并重建容器。

## OpenFlared 更新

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

各组件在启动失败时均会保留既有健康配置或自动回退上一版本；如需手动回滚至历史标签，使用对应更新脚本传入 `--version <TAG>` 即可，无需重设令牌或状态目录。
