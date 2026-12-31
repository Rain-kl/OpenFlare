# 常见故障排查

按症状定位控制面、Edge 节点、证书、缓存、观测与隧道接入问题。

## 快速定位表

| 现象 | 首选排查点 |
| :--- | :--- |
| 节点始终离线 | Server 公网地址可达性、Token 状态、防火墙出站端口与 `/var/lib/openflare-edge/identity.json` |
| 配置保存后 Edge 未更新 | 控制面日志、WebSocket 推送连通性，以及轮询同步周期 |
| 访问返回 `502` / `504` | Edge 到源站的连通性、`Host` 头、协议匹配（HTTP/HTTPS）与超时设置 |
| TLS 握手或浏览器证书警告 | 站点覆盖证书是否已绑定、ACME 验证路径可达性及源站验证模式 |
| 静态或半静态资源不命中缓存 | 源站 `Cache-Control: no-store` / `Set-Cookie` 响应头，及节点缓存规则 |
| 访问分析页面无数据 | Server 与 Edge 时间同步、节点异步日志发送与日志库写入状态 |
| 重定向循环（Too many redirects） | 源站与 Edge 的 HTTPS 强制跳转冲突 |

## 节点注册失败与离线

1. 在节点主机测试到控制面地址的 HTTPS 连通性：`curl -I https://your-openflare-server.com/api/v1/health`。
2. 核对 `/var/lib/openflare-edge/bootstrap-token` 与状态文件（`identity.json`、`ready.json`），必要时在 **边缘节点** > **节点列表** 检查是否被禁用或删除，并按 [OpenFlare Edge 部署](../deployment/openflare-edge.md) 检查服务日志。
3. 若使用 Discovery Token 批量接入，确认节点网络出口与服务日志存在正常心跳。

## 配置未同步到 Edge 节点

- 控制面默认通过 `/api/v1/agent/ws` 推送变更；若反向代理位于控制面之前，须放行 WebSocket `Upgrade` / `Connection` 请求头。
- 在 **边缘节点** > **节点列表** 对比节点 `current_version` 与目标版本，或使用 CLI `openflare node list --include-health` 检查 `config_sync` 是否为 `synced`。

## 访问源站报 `502` / `504` 或重定向循环

- **协议与证书**：若源站使用自签 HTTPS 证书，关闭源站证书严格校验或配置可信 CA 链；确保负载均衡/Cloudflare 与 OpenFlare 之间未同时开启相互冲突的“强制 HTTPS 跳转”。
- **Host 与连接池**：源站校验域名时保持原 `Host` 透传；若偶发上游断连超时，可在 [性能策略配置](./performance-policies.md) 调高读取超时或调整连接池复用。

## 边缘缓存命中率异常

在「访问日志」中找到目标请求，将指针悬停在「未缓存」标签上，或展开请求查看「缓存」一栏。升级主控和 Edge 后，新请求会记录原因，无需开启详情采集。

- **未缓存**。根据原因检查站点与节点缓存开关、路径规则、排除规则及源站响应头。常见新增原因包括：`shared_cache_not_declared`（源站未声明 `public` 或 `s-maxage`）、`content_type_mismatch`（扩展名与响应 `Content-Type` 不符）、`vary_cookie` / `vary_client_ip` / `vary_unsupported`（源站返回了不支持共享的 `Vary`）、`cache_excluded`（命中排除缓存规则）与 `origin_auth_required`（源站返回 `401`/`403` 或请求携带非标准凭据头）。
- **反复回源**。在同一节点上，用两个账号依次请求同一份公开 JS。保持资源地址、`Origin` 请求头和源站 `Vary` 指定的请求头一致。来源页面可以不同，只要协议、主机名和端口相同。如果源站返回 `Vary: Referer`，完整的 `Referer` 也必须一致。首次请求显示 `MISS`，写入完成后，另一个账号通常会看到 `HIT`。浏览器强制刷新可能要求重新验证。
- **静态资源在默认策略下不命中缓存**。采用[保守默认共享缓存策略](../design/edge-cache-design.md)时，仅明确返回 `public` 或 `s-maxage` 的响应会自动跨用户共享；若源站无法补齐响应头且目录确实不含私有数据，请在站点缓存页签将「共享范围」切换为「指定公开资源范围」并添加对应目录前缀。

## 访问分析页面无数据

- 检查控制面与 Edge 节点系统时间是否经 NTP 对齐；Edge 会将未实时送达的访问日志先缓冲在本地 spool，待链路恢复后重传（机制详见 [OpenFlare Edge 架构设计](../design/pingora-edge-design.md#53-访问日志缓冲与磁盘-spool)）。
- 确认控制台访问日志查询后端（ClickHouse / PostgreSQL / SQLite）可用且无写入报错。

## 管理员忘记密码与登录异常

- **重置管理员密码**（在 Server 主机或容器内执行交互式命令）：

```sh
./bin/openflare-server reset-passwd
# Docker Compose 环境：
docker compose exec openflare openflare-server reset-passwd
```

- **Auth / 人机验证异常**：核对 **系统设置** > **安全设置** > **人机验证配置** 的开关与难题参数；多实例部署需保证 `app.session_secret` 一致，否则已签发的登录会话与 PoW 凭证无法互相校验。
- **附件/文件上传失败**：平台通用上传单文件上限为 `32 MiB`，Pages 部署包另受 **系统设置** > **OpenFlare** 的 `pages_max_package_size_mb` 控制；同时检查存储后端配额与目录写权限。

## Valkey 持久化模式与磁盘压力

标准和开发用 Compose 默认继续使用 `OPENFLARE_VALKEY_MODE=AOF`，保留 Valkey 8 原有 AOF 数据卷，不需要修改现有配置。健康检查除 `PING` 外还核对 `aof_last_write_status:ok`；Valkey 容器日志轮转上限为三份 10 MiB 文件。这并非宿主机整体磁盘配额。

隔离测试环境或明确认可数据丢失的可抛弃 broker 可选用纯内存模式：

```dotenv
OPENFLARE_VALKEY_MODE=MEMORY
# 默认 2048 MiB；可调整，或显式设为 0 取消限额
# OPENFLARE_VALKEY_MAXMEMORY_MIB=4096
```

显式选择 `MEMORY` 已足够，不需要额外的确认变量。该模式使用 `valkey-server --appendonly no --save ""`，每次启动在 `/dev/shm` 下创建独立的空运行目录，默认 `maxmemory=2048mb`；可配置 64–65536 MiB 的正数限额。达到限额时由 `noeviction` 拒绝新写入，而不是悄悄淘汰队列键。显式配置 `OPENFLARE_VALKEY_MAXMEMORY_MIB=0` 才会取消 Valkey 的 RAM 限额，这可能使容器或宿主机发生 OOM。关闭 AOF 和 RDB 后不会读写持久化数据集；旧 `/data` 卷保留但不用于当前运行。Docker 日志、其他容器的磁盘读写与内存不足仍可能导致故障，因此无法保证整台主机不使用磁盘。

**未经明确接受队列数据丢失风险，不得在现有 Control Plane 上启用纯内存模式。** Valkey 不只是缓存，还负责 Asynq worker/scheduler 队列、OAuth 状态和临时会话。重启会丢失排队及正在处理任务；数据库中的执行记录无法自动恢复全部任务，也无法保证外部操作恰好执行一次。Cap 的 broker 回滚防护依赖关系型数据库存储和相应迁移；必须先核对正在运行的 Control Plane 版本，不能仅凭源码存在就认为部署已受保护。

**切回 AOF 也不能直接恢复旧数据卷**：保留的 AOF 可能包含早已执行的旧队列记录，导致重放风险。应先暂停消费者、备份并核对数据库与外部执行结果，使用全新持久化数据集恢复，而不是直接加载旧 AOF。AOF 故障恢复脚本会直接拒绝 MEMORY 模式；此模式不能与 `docker-compose.recovery.yaml` 的隔离恢复包装器混用。若需要生产环境缓存不落盘但又不丢任务，应拆分可抛弃缓存与持久化队列（或将任务执行迁至事务性 outbox），仅让缓存实例使用纯内存模式。

`python3 -m unittest -v tests/recovery/test_valkey_storage_modes.py` 检查启动参数、默认 2048 MiB 限额、可调内存、健康检查和 Compose 映射。独立测试 `tests/recovery/test_valkey_native_modes.py` 在本地 Valkey 8.0.11 和真实 Asynq 上验证重启数据行为，并证明切回旧 AOF 会恢复陈旧队列记录。正式切换前仍须检查官方容器启动环境、AOF 损坏及完整任务恢复链路。

## Redis / Valkey 恢复

控制面启动时等待 PostgreSQL（含已配置的副本）就绪，最长 90 秒；启用 Redis 时再等待其就绪，最长 90 秒。每次探测均有超时限制。依赖就绪并完成原有迁移及初始化后，才启动 API 和任务消费者。启动等待超时则以错误退出，由服务管理器按重启策略处理。如果无法连接，请检查服务状态、连接配置和磁盘空间。普通断开连接不会触发任务恢复。Cap 挑战和兑换凭证保存在主关系数据库中，以原子操作消费。Redis 数据丢失或回滚不会使已消费的凭证重新生效。升级前通过 Redis 签发的凭证不迁移，客户端需重新获取挑战。若主关系数据库恢复至更早时间点，则需另行作废此前签发的 Cap 凭证。

仓库提供可选的 `docker-compose.recovery.yaml`，仅供使用独占、可重建的 Valkey DB 0（默认容器网络内无密码配置）且只有一个 `all` 控制面进程的部署使用。不要将该方案用于共享 Redis、集群、Sentinel 或独立 API / Worker / Scheduler 部署。覆盖配置显式启动 `all --recover-valkey`；普通启动模式不读取或处理恢复标记。默认 Compose 不启用该方案。启用前备份并确认可接受缓存、会话及队列数据丢失，同时核对可用磁盘空间。

Valkey 冷启动时若磁盘可用空间不足，恢复脚本会等待空间释放。已运行的 Valkey 遇到磁盘压力时不会被主动终止，以免丢失已确认但尚未写入 AOF 的任务；健康检查会报告异常，直到空间恢复。仅当格式、签名或校验和明确表明持久化文件损坏时才隔离旧文件，无法区分磁盘读取错误与文件截断的通用报错不触发自动重建。新实例发布前会从磁盘重新加载其 AOF 并验证恢复事件确实存在；否则保留待恢复文件并拒绝发布。恢复标记存在时，控制面停止服务，在下一次启动时核对数据库中的未完成任务。丢失的任务标记为失败且禁止自动重试，其外部执行结果需要人工确认。隔离文件应在确认备份及恢复结果后由管理员处理。

此方案不提供整个主机的磁盘配额，也不保证外部操作恰好执行一次。
