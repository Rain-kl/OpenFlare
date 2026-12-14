# 配置项

OpenFlare Server、前端构建、`openflare-edge`、`openflare-dns` 与 `openflared` 支持的配置来源、字段、环境变量与默认值说明。

---

## 配置来源

### 1. Server 配置来源
- **配置文件**：启动时默认读取同级目录下的 `config.yaml`（可通过 `CONFIG_PATH` 环境变量指定）。
- **环境变量**：配置文件字段支持通过大写蛇形（`UPPER_SNAKE_CASE`）环境变量覆盖（环境变量优先级高于 `config.yaml`）。
- **系统运行时配置**：保存在关系数据库 `w_system_configs` 表中，支持通过管理端界面或 API 热更新生效。

### 2. 数据面与边缘组件配置来源
- **命令行参数与环境变量**：`openflare-edge`、`openflare-dns` 与 `openflared` 均为 Rust 原生二进制，通过 CLI 参数与环境变量（如 `--server-url`、`OPENFLARE_*`）配置启动参数；除凭证文件外不依赖本地 JSON/YAML 主配置文件。
- **持久化状态目录**：运行时由组件自动在 `--state-dir` / `--cache-dir` 下维护节点身份与快照状态文件。

---

## 配置文件与状态文件位置

| 组件 | 默认路径 / 目录 | 说明 |
| --- | --- | --- |
| Server 配置文件 | `./config.yaml` | 可通过 `CONFIG_PATH` 修改 |
| Server SQLite 库 | `openflare.db` | 可通过 `database.sqlite_path` / `SQLITE_PATH` 修改 |
| Edge 状态目录 | `/var/lib/openflare-edge` | 由 `--state-dir` / `OPENFLARE_EDGE_STATE_DIR` 指定，内含 `identity.json`、`snapshot.json`、`bootstrap-token`、`ready.json` |
| SmartDNS 状态目录 | `/var/lib/openflare-dns`（容器） / `data/smartdns` | 由 `--cache-dir` / `OPENFLARE_DNS_CACHE_DIR` 指定，内含 `identity.json`、`last-snapshot.bin`、`ready.json` |
| SmartDNS GeoIP 目录 | `/var/lib/openflare-dns/geoip`（容器） / `data/netintel` | 由 `--geoip-dir` / `OPENFLARE_DNS_GEOIP_DIR` 指定 |
| OpenFlared 状态目录 | `/var/lib/openflared` | 由 `--state-dir` / `OPENFLARE_TUNNEL_STATE_DIR` 指定，内含 `connector-id`、`connector_identity.json`、`bootstrap-token` |

---

## Server 命令行参数

```bash
# 启动 Server 时指定配置文件
CONFIG_PATH=/path/to/custom-config.yaml ./bin/openflare-server all
```

`openflare-server` 的全部子命令（`all` / `api` / `worker` / `scheduler` / `reset-passwd` / `rotate-credentials`）及参数示例见[命令与脚本](./cli.md#1-命令行子命令与参数)。

---

## Server 环境变量与配置文件对照

下表为 `config.yaml` 中的 Server 启动配置及对应环境变量，环境变量优先。`.env.example` 还包含 Docker Compose 和其他组件使用的变量。

### 1. 应用与安全基本配置 (`enable_webshell` / `demo_mode` / `app:`)
| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `enable_webshell` | `ENABLE_WEBSHELL` | 是否允许服务端向 Edge 节点下发远程 Shell 执行任务（仅启动读取） | `false` |
| `demo_mode` | `DEMO_MODE` | 是否开启只读演示模式白名单，提供免登录只读预览并禁用修改与敏感接口（仅启动读取，开启时强制禁用 `enable_webshell`） | `false` |
| `app.app_name` | `APP_NAME` | 应用程序标识名称 | `openflare` |
| `app.env` | `APP_ENV` | 运行环境（`development` / `testing` / `production`） | `production` |
| `app.addr` | `APP_ADDR` | 服务监听地址与端口 | `:3000` |
| `app.node_id` | `APP_NODE_ID` | Snowflake 算法节点 ID（0-1023），多实例部署须唯一 | `1` |
| `app.api_prefix` | `APP_API_PREFIX` | 管理端与 API 路由前缀 | `/api` |
| `app.graceful_shutdown_timeout` | `APP_GRACEFUL_SHUTDOWN_TIMEOUT` | 优雅停机等待超时（秒） | `30` |
| `app.session_cookie_name` | `APP_SESSION_COOKIE_NAME` | 会话 Cookie 名称 | `openflare_session_id` |
| `app.session_secret` | `APP_SESSION_SECRET` | 会话签名与敏感字段加密密钥，**生产须设为随机长串（MCP 要求 >= 32 字节）** | 无 |
| `app.session_domain` | `APP_SESSION_DOMAIN` | 共享 Session 的 Cookie 作用域域名 | 空 |
| `app.session_age` | `APP_SESSION_AGE` | 浏览器 Session 存活时间（秒） | `86400` (24h) |
| `app.session_http_only` | `APP_SESSION_HTTP_ONLY` | 是否启用 Cookie `HttpOnly` | `true` |
| `app.session_secure` | `APP_SESSION_SECURE` | 是否启用 Cookie `Secure`（HTTPS 下启用） | `false` |

### 2. 关系数据库配置 (`database:`)
| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `database.enabled` | `DB_ENABLED` | 是否启用 PostgreSQL；设为 `false` 回退 SQLite | `true` |
| `database.sqlite_path` | `SQLITE_PATH` | SQLite 数据库文件路径 | `openflare.db` |
| `database.host` | `DB_HOST` | PostgreSQL 地址 | `127.0.0.1` |
| `database.port` | `DB_PORT` | PostgreSQL 端口 | `5432` |
| `database.username` | `DB_USERNAME` | PostgreSQL 用户名 | `openflare` |
| `database.password` | `DB_PASSWORD` | PostgreSQL 密码 | `replace-with-strong-password` |
| `database.database` | `DB_NAME` | PostgreSQL 库名 | `openflare` |
| `database.max_idle_conn` | `DB_MAX_IDLE_CONN` | 连接池最大空闲连接数，设为 `0` 时关闭空闲连接复用 | `16` |
| `database.max_open_conn` | `DB_MAX_OPEN_CONN` | 连接池最大打开连接数 | `128` |
| `database.conn_max_lifetime` | `DB_CONN_MAX_LIFETIME` | 连接最大存活时间（秒） | `1800` |
| `database.conn_max_idle_time` | `DB_CONN_MAX_IDLE_TIME` | 空闲连接最大空闲时间（秒） | `600` |
| `database.log_level` | `DB_LOG_LEVEL` | GORM SQL 日志等级（`info` / `warn` / `error` / `silent`） | `info` |
| `database.ssl_mode` | `DB_SSL_MODE` | PostgreSQL SSL 模式 | `disable` |
| `database.time_zone` | `DB_TIMEZONE` | 数据库会话时区 | `UTC` |
| `database.application_name` | `DB_APPLICATION_NAME` | 数据库连接应用标识 | `openflare-server` |
| `database.search_path` | `DB_SEARCH_PATH` | PostgreSQL Schema 搜索路径 | `public` |
| `database.prefer_simple_protocol` | `DB_PREFER_SIMPLE_PROTOCOL` | 是否优先使用简单查询协议 | `false` |
| `database.statement_cache_capacity` | `DB_STATEMENT_CACHE_CAPACITY` | 预编译 SQL 语句缓存容量 | `256` |
| `database.default_query_exec_mode` | `DB_DEFAULT_QUERY_EXEC_MODE` | 查询默认执行模式 | `cache_statement` |
| `database.slow_threshold` | `DB_SLOW_THRESHOLD` | 慢查询阈值，带时间单位，如 `200ms` | `200ms` |
| `database.replicas` | `DB_REPLICAS` | 只读副本列表，环境变量使用 JSON 数组，元素可包含 `host`、`port`、`username`、`password` | 空 |

主控通过 GORM 的 SQLite 方言使用 `modernc.org/sqlite`，保持原有带时区的时间戳编码，旧数据库无需导出重建。SQLite 文件库启动时自动开启 WAL 模式（内存库保留 `memory` 模式），请确保目录可写以创建 `-wal`/`-shm`；在线备份请使用管理端导出而非直接拷贝运行中 `.db` 文件。

### 3. Redis 配置 (`redis:`)
| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `redis.enabled` | `REDIS_ENABLED` | 是否启用 Redis（异步队列与同步必须开启） | `true` |
| `redis.addrs` | `REDIS_ADDR` | 单机或集群地址列表，环境变量中的多个地址用逗号分隔 | `["127.0.0.1:6379"]` |
| `redis.username` | `REDIS_USERNAME` | Redis 用户名 | 空 |
| `redis.password` | `REDIS_PASSWORD` | Redis 访问密码 | 空 |
| `redis.db` | `REDIS_DB` | Redis 逻辑库编号 | `0` |
| `redis.cluster_mode` | `REDIS_CLUSTER_MODE` | 是否启用 Redis 集群模式 | `false` |
| `redis.master_name` | `REDIS_MASTER_NAME` | Sentinel 主节点名（非空启用哨兵） | 空 |
| `redis.key_prefix` | `REDIS_KEY_PREFIX` | Redis 键前缀 | `openflare:` |
| `redis.pool_size` | `REDIS_POOL_SIZE` | 连接池大小 | `100` |
| `redis.min_idle_conn` | `REDIS_MIN_IDLE_CONN` | 最小空闲连接数 | `10` |
| `redis.dial_timeout` | `REDIS_DIAL_TIMEOUT` | 建连超时（秒） | `5` |
| `redis.read_timeout` | `REDIS_READ_TIMEOUT` | 读超时（秒） | `3` |
| `redis.write_timeout` | `REDIS_WRITE_TIMEOUT` | 写超时（秒） | `3` |
| `redis.max_retries` | `REDIS_MAX_RETRIES` | 失败重试次数 | `3` |
| `redis.pool_timeout` | `REDIS_POOL_TIMEOUT` | 获取连接超时（秒） | `4` |
| `redis.conn_max_idle_time` | `REDIS_CONN_MAX_IDLE_TIME` | 空闲连接最大存活时间（秒） | `300` |
| `redis.maint_notifications` | `REDIS_MAINT_NOTIFICATIONS` | 是否开启 Redis maintenance notifications 自动协商；兼容不明时保持关闭 | `false` |

### 4. ClickHouse 配置 (`clickhouse:`)

> **说明**：以下为 OpenFlare 客户端连接参数；ClickHouse 服务端轻量调优可通过 `./config/clickhouse/performance.xml` 挂载至 `/etc/clickhouse-server/config.d/performance.xml`，详见 [启动 Server](../deployment/server.md)。

| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `clickhouse.enabled` | `CLICKHOUSE_ENABLED` | 是否启用 ClickHouse 存储指标与访问日志（未设或 `false` 时使用主库；设置 `true` 或 `CLICKHOUSE_HOST` 时启用） | `false` |
| `clickhouse.hosts` | `CLICKHOUSE_HOST` | 集群地址列表，环境变量中的多个地址用逗号分隔 | `["127.0.0.1:9000"]` |
| `clickhouse.username` | `CLICKHOUSE_USERNAME` | 用户名 | `default` |
| `clickhouse.password` | `CLICKHOUSE_PASSWORD` | 密码 | `replace-with-clickhouse-password` |
| `clickhouse.database` | `CLICKHOUSE_NAME` | 数据库名称 | `openflare` |
| `clickhouse.max_idle_conn` | `CLICKHOUSE_MAX_IDLE_CONN` | 客户端空闲连接数 | `8` |
| `clickhouse.max_open_conn` | `CLICKHOUSE_MAX_OPEN_CONN` | 客户端最大打开连接数 | `16` |
| `clickhouse.conn_max_lifetime` | `CLICKHOUSE_CONN_MAX_LIFETIME` | 连接最大存活时间（秒） | `3600` |
| `clickhouse.dial_timeout` | `CLICKHOUSE_DIAL_TIMEOUT` | 建连超时（秒） | `5` |
| `clickhouse.block_buffer_size` | `CLICKHOUSE_BLOCK_BUFFER_SIZE` | 原生协议 block 缓冲块数 | `32` |

### 5. 系统日志配置 (`log:`)
| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `log.level` | `LOG_LEVEL` | 日志等级（`debug` / `info` / `warn` / `error` / `fatal`） | `info` |
| `log.format` | `LOG_FORMAT` | 打印格式（`console` / `json`） | `console` |
| `log.output` | `LOG_OUTPUT` | 输出目标（`stdout` / `file`） | `stdout` |
| `log.file_path` | `LOG_FILE_PATH` | `file` 模式持久化路径 | `./logs/app.log` |
| `log.max_size` | `LOG_MAX_SIZE` | 单文件切割阈值（MB） | `100` |
| `log.max_age` | `LOG_MAX_AGE` | 历史日志保留天数 | `30` |
| `log.max_backups` | `LOG_MAX_BACKUPS` | 历史日志最大保留文件数 | `10` |
| `log.compress` | `LOG_COMPRESS` | 是否 gzip 压缩切割日志 | `true` |

Server、`openflare-edge`、调度器与存储任务运行时日志统一采用英文，不随控制台界面语言变化；界面展示的接口错误与任务明细会按语言动态本地化，详见 [运行时语言与国际化](../design/log-language.md)。

### 6. 异步任务 Worker 配置 (`worker:`)
| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `worker.concurrency` | `WORKER_CONCURRENCY` | Asynq Worker 最大并发协程数 | `20` |
| `worker.strict_priority` | `WORKER_STRICT_PRIORITY` | 是否严格按队列优先级调度 | `false` |
| `worker.queues` | `WORKER_QUEUES` | 队列名称与优先级权重，环境变量使用包含 `name` 和 `priority` 的 JSON 数组 | `webhook: 10`, `whitelist_only: 5`, `default: 3` |

### 7. 链路追踪 OpenTelemetry 配置 (`otel:`)
| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `otel.export_protocol` | `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` / `OTEL_EXPORTER_OTLP_PROTOCOL` | OTLP 导出协议（`grpc` 或 `http/protobuf`） | `grpc` |
| `otel.sampling_rate` | `OTEL_SAMPLING_RATE` | 链路采样率（`0.0` 关闭，`1.0` 全量） | `0.0` |
| `otel.tracer_name` | `OTEL_TRACER_NAME` | OTel Tracer 标识名称 | `github.com/Rain-kl/OpenFlare` |

### 8. 内嵌 SmartDNS 配置 (`smartdns:`)
| 配置文件 YAML 路径 | 对应覆盖环境变量 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `smartdns.enabled` | `SMARTDNS_ENABLED` | 是否由 Server 内嵌或托管本地 SmartDNS 服务 | `false` |
| `smartdns.listen_addr` | `SMARTDNS_LISTEN_ADDR` | 本地权威 DNS 监听地址（UDP/TCP） | `:53` |
| `smartdns.binary_path` | `SMARTDNS_BINARY_PATH` | 可选 `openflare-dns` 二进制路径；留空使用内嵌 Go 引擎 | `""` |
| `smartdns.embedded_name` | `SMARTDNS_EMBEDDED_NAME` | 内嵌实例展示名称 | `Embedded SmartDNS` |
| `smartdns.data_dir` | `SMARTDNS_DATA_DIR` | 内嵌 SmartDNS 运行时数据目录 | `data/smartdns` |

---

## 运行时系统配置 (SystemConfig)

存储于主库 `w_system_configs` 表中，修改后通过 Redis 通知各节点与工作进程动态热更新。

### 1. 基础与业务运行时配置
| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `site_name` | `string` | 控制台展示名称 | `OpenFlare` |
| `server_address` | `string` | 控制台公网访问地址（用于 OAuth 回调与接入命令生成） | 空 |
| `automation_public_url` | `string` | CLI / MCP 对外公开访问地址（留空则禁用 MCP 与自动化） | `""` |
| `password_login_enabled` | `bool` | 是否允许账号密码登录 | `true` |
| `registration_enabled` | `bool` | 是否允许自助注册 | `false` |
| `password_register_enabled` | `bool` | 是否允许前端邮箱/密码直接注册 | `false` |
| `oidc_login_enabled` | `bool` | 是否启用 OIDC (SSO) 登录 | `true` |
| `max_api_keys_per_user` | `int` | 单用户最大个人 API 访问令牌数 | `5` |
| `login_session_ttl_hours` | `int` | 会话有效期（小时，`0` 表示关闭浏览器失效） | `0` |
| `upload_allowed_extensions` | `string` | 允许上传的文件扩展名（空为不限） | `jpg,png,webp` |
| `file_access_whitelist` | `json` | 免登录可直接访问的文件业务类型列表 | `["avatar"]` |
| `disk_cache_max_size_mb` | `int` | 平台本地磁盘缓存上限（MB） | `100` |
| `disk_cache_ttl_minutes` | `int` | 磁盘缓存默认 TTL（分钟） | `60` |
| `disk_cache_lru_enabled` | `bool` | 磁盘缓存超限时是否按 LRU 淘汰 | `true` |
| `update_upstream_repository` | `string` | 版本检查 GitHub 仓库 | `Rain-kl/OpenFlare` |
| `storage_config` | `json` | 对象存储配置（支持本地与 S3 兼容存储） | 本地存储 |
| `tunnel_update_repo` | `string` | `openflared` 更新查询仓库 | `"Rain-kl/OpenFlare"` |
| `tunnel_heartbeat_interval` | `int` | 隧道连接器心跳上报间隔（毫秒） | `5000` |
| `tunnel_lease_ttl_seconds` | `int` | 连接器接入租约有效期（秒） | `30` |
| `tunnel_default_ha_relays` | `int` | 新建隧道默认并行接入连接数 | `2` |
| `search_engine_indexing_enabled` | `bool` | 是否允许搜索引擎收录 | `false` |
| `menu_display_config` | `string` | 侧边菜单可见性覆盖（JSON `{url: enabled}`） | `{}` |
| `pages_max_package_size_mb` | `int` | Pages 部署包大小上限（MiB，1–2048） | `100` |
| `pages_max_history_count` | `int` | Pages 单项目保留部署历史上限（0 为不限） | `20` |

### 2. 人机安全校验 (PoW Captcha)
| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `cap_login_enabled` | `bool` | 登录界面是否开启算力人机验证 | `false` |
| `cap_auto_solve` | `bool` | 打开页面后是否自动在后台计算 | `true` |
| `cap_challenge_count` | `int` | 验证难题数量（推荐 1–5） | `1` |
| `cap_challenge_difficulty`| `int` | 前缀难度（推荐 3–5） | `4` |
| `cap_challenge_size` | `int` | 挑战盐值字节长度 | `32` |
| `cap_challenge_ttl_seconds`| `int` | 挑战有效期（秒） | `600` |
| `cap_token_ttl_seconds` | `int` | 通过验证后登录凭证有效期（秒） | `1200` |

### 3. SMTP 邮件推送配置
| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `smtp_host` | `string` | SMTP 服务器地址 | 空 |
| `smtp_port` | `int` | SMTP 端口（常见 `465` SSL / `587` STARTTLS） | `465` |
| `smtp_username` | `string` | SMTP 发信账号 | 空 |
| `smtp_password` | `string` | SMTP 密码或授权码（保存后不回显） | 空 |
| `email_login_verification_enabled` | `bool` | 启用登录邮箱二次验证。需要有效 SMTP 配置和账号邮箱 | `false` |
| `email_register_verification_enabled` | `bool` | 自助注册是否要求邮箱验证码 | `false` |

### 4. 边缘节点、SmartDNS 与网络情报配置
| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `agent_discovery_token` | `string` | `openflare-edge` 首次接入全局发现令牌 | 自动生成 |
| `agent_heartbeat_interval`| `int` | 下发给 `openflare-edge` 的心跳上报间隔（毫秒） | `3000` (3s) |
| `agent_websocket_upgrade_enabled` | `bool` | 是否允许 `openflare-edge` 握手后升级为 WebSocket 长连接 | `true` |
| `node_offline_threshold` | `int` | 判定节点失联并标记离线的无响应阈值（毫秒） | `60000` (60s) |
| `agent_update_repo` | `string` | `openflare-edge` 自动更新查询的 Release 仓库 | `Rain-kl/OpenFlare` |
| `geoip_provider` | `string` | 控制平面查询（如节点地图、SmartDNS、网络工具与网络质量分析）的默认 GeoIP 提供方：`disabled`、`mmdb`、`ip-api`、`geojs`、`ipinfo`、`internetdata` 或 `ip2location`。边缘 WAF 的 `geo_match` 使用本地 GeoLite2 MMDB，此设置不会改变其匹配结果 | `ipinfo` |
| `smartdns_enabled` | `bool` | 是否启用 SmartDNS 权威智能解析功能 | `true` |
| `smartdns_delegation_domain` | `string` | 全局委派主域名（如 `edge.example.com`） | `""` |
| `smartdns_ns_hosts` | `json` | 权威 NS 主机名列表（JSON 数组） | `[]` |
| `smartdns_default_ttl` | `int` | SmartDNS 解析记录默认 TTL（秒） | `60` |
| `smartdns_discovery_token` | `string` | 独立 `openflare-dns` 自动发现注册令牌 | `""` |
| `smartdns_snapshot_interval_seconds` | `int` | 独立实例增量/不可变快照拉取周期（秒） | `10` |
| `smartdns_update_repo` | `string` | `openflare-dns` 版本检查仓库 | `Rain-kl/OpenFlare` |
| `network_quality_enabled` | `bool` | 是否启用网络质量矩阵、情报数据集加载、被动采集与 SmartDNS 延迟预测；关闭时仅按节点负载与地理位置调度 | `false` |
| `netintel_data_dir` | `string` | IP 情报与 GeoIP/BGP 本地缓存目录 | `data/netintel` |
| `netintel_geoip_source` | `string` | 网络情报 GeoIP 数据集变体（`fyralabs` 或 `sapics`，均由 `Rain-kl/OpenFlare-Data` Release 中转拉取） | `fyralabs` |
| `netintel_caida_enabled` | `bool` | 是否启用 CAIDA AS 关系增强 | `false` |
| `netintel_auto_probe_enabled` | `bool` | 是否启用节点间周期自动质量探测 | `true` |

> `ip2location` 无需 API Key 即可调用 IP2Location.io 接口，免 Key 每日限 1,000 次查询。48 小时缓存仅适用于控制平面查询（`GetGeoInfo`）获取的成功结果。管理员查询（`LookupGeoInfoWithProvider`）每次都会直接请求上游，因此重复的管理员查询仍会消耗每日配额。OpenFlare uses IP2Location.io [IP geolocation](https://www.ip2location.io) web service.

### 5. Uptime Kuma 监控联动同步
| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `uptime_kuma_enabled` | `bool` | 是否开启站点到 Uptime Kuma 的差量同步 | `false` |
| `uptime_kuma_url` | `string` | Uptime Kuma 访问 URL | 空 |
| `uptime_kuma_username` | `string` | 管理员账号 | 空 |
| `uptime_kuma_password` | `string` | 管理员密码（保存后脱敏） | 空 |
| `uptime_kuma_monitor_scope`| `string` | 同步范围（`all` / `selected`） | `all` |
| `uptime_kuma_selected_sites`| `string` | 指定站点名称逗号列表 | 空 |
| `uptime_kuma_sync_interval`| `int` | 后台对账同步周期（分钟） | `5` |
| `uptime_kuma_interval` | `int` | HTTP 探测间隔（秒） | `60` |
| `uptime_kuma_retry` | `int` | 失败重试次数 | `0` |
| `uptime_kuma_retry_interval`| `int` | 重试间隔（秒） | `60` |
| `uptime_kuma_timeout` | `int` | 单次探测超时（秒） | `48` |

### 6. 边缘安全、限流与内置响应页
OpenFlare 边缘参数与回源策略主要通过控制台「性能策略」统一下发（见 [OpenFlare Edge 性能策略](../guide/performance-policies.md)）。以下全局默认值与内置页面可在控制台维护并随快照同步到所有边缘节点：

| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `edge_trusted_proxy_cidrs` | `string` | 授权透传 `CF-Connecting-IP` 的可信代理 CIDR JSON 数组（`[]` 表示关闭） | Cloudflare 官方 22 个网段 |
| `edge_default_limit_conn_per_server` | `int` | 默认单站点并发连接上限（`0` 关闭） | `0` |
| `edge_default_limit_conn_per_ip` | `int` | 默认单 IP 并发连接上限（`0` 关闭） | `0` |
| `edge_default_limit_rate` | `string` | 默认单请求限速（如 `512k`，空关闭） | 空 |
| `edge_default_limit_req_per_ip` | `string` | 默认单 IP 请求速率限制（如 `10r/s`，空关闭） | 空 |
| `pow_page` | `json` | PoW 挑战页模板风格与自定义 HTML 配置 | `{"template":"shield","widget":"progress"}` |
| `site_auth_html` | `string` | 站点访问密码/身份认证页自定义 HTML | `""` |
| `sw_offline_enabled` | `bool` | 是否启用 Service Worker 离线兜底页 | `false` |
| `sw_offline_html` | `string` | 离线联系页自定义 HTML（空则用默认） | `""` |
| `sw_offline_domains` | `json` | 启用 Service Worker 离线兜底的域名 JSON 数组 | `[]` |

### 7. 源站错误页 (Origin Error Page)
仅作用于反向代理路由（不影响 Pages）。设计参见 [源站错误页设计](../design/origin-error-page.md)。

| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `origin_error_page_enabled` | `bool` | 是否启用全局源站错误页（保留原始 HTTP 状态码） | `true` |
| `origin_error_page_get_only` | `bool` | 是否仅替换 `GET` 请求响应体 | `false` |
| `origin_error_page_status_codes` | `json` | 触发状态码标签 JSON 数组（单码或 `lo-hi` 区间，范围 `400-599`） | `["500-599"]` |
| `origin_error_page_html` | `string` | 自定义 HTML（支持 `{{status}}`、`{{host}}`，上限 `256 KiB`） | 空 |

### 8. 日志存储（Log Database）
| 配置键 (Key) | 数据类型 | 作用说明 | 默认值 |
| --- | --- | --- | --- |
| `log_database` | `string` | 当前日志主库（`postgres` / `sqlite` / `clickhouse`，**内部受保护，仅迁移任务写入**） | 随主库 / `clickhouse` |
| `log_db_migration` | `string` | 日志库迁移冻结标志（**内部受保护**，置为 `migrating` 期间写日志返回 503） | 空 |
| `log_retention_days_postgres` | `int` | PostgreSQL 访问日志保留天数 | `30` |
| `log_retention_days_sqlite` | `int` | SQLite 访问日志保留天数 | `30` |
| `log_retention_days_clickhouse` | `int` | ClickHouse 访问日志保留天数 | `30` |
| `request_detail_capture_enabled` | `bool` | 加密保存安全命中请求的完整详情，限管理员会话修改 | `false` |
| `request_detail_retention_days` | `int` | 新请求详情保留天数（1 至 30），后续更改不延长已有详情期限 | `3` |
| `metric_retention_days` | `int` | 节点性能指标（CPU/内存/磁盘/网络）保留天数（三库共用） | `3` |
| `ofc_policy` | `json` | OFC 互联拓扑自适应策略（当前仅 `adaptive_topology`），**内部受保护，仅管理 API 写入** | `{}` |

切换日志库时，已开始写入的批次先完成。切换期间，已接受的积压批次保存在内存中，待目标库生效后继续写入。任务失败或取消后会解除冻结。切换前确认 Worker 的任务超时足以复制现有数据，并避免在切换过程中强制终止 Worker。

ClickHouse 的日志与指标原始表按每日清理任务和对应的保留期设置清理。ClickHouse 在后续分片合并时回收已删除数据占用的磁盘空间。


---

## 前端构建环境变量

| 环境变量 | 作用 | 默认值 |
| --- | --- | --- |
| `WAVELET_BACKEND_URL` | 服务端渲染与开发代理访问的后端地址 | `http://localhost:3000` |
| `NEXT_PUBLIC_WAVELET_BACKEND_URL` | 浏览器请求 API 的后端地址；空为同源 | 空 |
| `NEXT_PUBLIC_APP_VERSION` | 前端展示版本号 | `dev` |

---

## OpenFlare Edge 启动参数与环境变量

`openflare-edge run` 通过以下 CLI 参数或容器环境变量启动：

| CLI 参数 | 容器环境变量 | 说明与默认值 |
| --- | --- | --- |
| `--server-url` | `OPENFLARE_EDGE_SERVER_URL` | 控制面访问地址（必填） |
| `--token-type` | `OPENFLARE_EDGE_TOKEN_TYPE` | 令牌类型：`discovery`（默认）或 `node` |
| `--token-file` | `OPENFLARE_EDGE_TOKEN_FILE` | 令牌文件路径（容器中可通过 `OPENFLARE_EDGE_TOKEN` 自动落盘写入） |
| `--state-dir` | `OPENFLARE_EDGE_STATE_DIR` | 状态目录（容器默认 `/var/lib/openflare-edge`） |
| `--http-listen` | `OPENFLARE_EDGE_HTTP_LISTEN` | HTTP 监听地址（二进制默认 `127.0.0.1:8080`，容器 `0.0.0.0:8080`，安装脚本 `0.0.0.0:80`） |
| `--tls-listen` | `OPENFLARE_EDGE_TLS_LISTEN` | HTTPS 监听地址（容器默认 `0.0.0.0:8443`，安装脚本 `0.0.0.0:443`；容器入口设为 `none` 时关闭 HTTPS） |
| `--http3-listen` | `OPENFLARE_EDGE_HTTP3_LISTEN` | 可选 HTTP/3 UDP 监听地址，需同时启用 HTTPS；默认不启用 |
| `--http3-advertise-port` | `OPENFLARE_EDGE_HTTP3_ADVERTISE_PORT` | 经 NAT 映射时 `Alt-Svc` 通告的外部 UDP 端口 |
| `--offline-tls-key-file` | `OPENFLARE_EDGE_OFFLINE_TLS_KEY_FILE` | 独立 32 字节密钥文件，启用加密的离线 HTTPS 冷启动 |
| `--offline-tls-lease-secs` | `OPENFLARE_EDGE_OFFLINE_TLS_LEASE_SECS` | 离线信任期限（秒，默认 `3600`） |
| `--ofc-peer-port` | - | 控制面下发节点策略前的 Edge 互联初始 UDP 端口（默认 `19943`） |
| `--compute-control-socket` | - | 本机执行器控制 socket，仅托管执行器的节点需要 |
| `--compute-invoke-socket` | - | 本机执行器调用 socket，承载站点计算流量 |
| `--host-fingerprint` | - | 与本机 Compute 守护进程匹配的主机指纹覆盖 |
| `--upgrade` | - | 存在本地有效快照时强制以平滑升级方式恢复配置 |

HTTP/3、离线 TLS 与执行器接入的操作步骤、端口映射和验证方式见 [部署 OpenFlare Edge](../deployment/openflare-edge.md)。

---

## OpenFlare DNS 参数与环境变量

`openflare-dns serve` 支持 CLI 参数及同名 `OPENFLARE_DNS_*` 环境变量：

| CLI 参数 | 环境变量 | 说明与默认值 |
| --- | --- | --- |
| `--controller-url` | `OPENFLARE_DNS_CONTROLLER_URL` | 控制面地址（必填，无环境变量回退） |
| `--token` | `OPENFLARE_DNS_TOKEN` | 节点或引导令牌 |
| `--discovery-token` | `OPENFLARE_DNS_DISCOVERY_TOKEN` | 自动发现注册令牌 |
| `--token-file` | `OPENFLARE_DNS_TOKEN_FILE` | 令牌文件路径 |
| `--token-type` | `OPENFLARE_DNS_TOKEN_TYPE` | 令牌类型（默认 `discovery`） |
| `--instance-id` | `OPENFLARE_DNS_INSTANCE_ID` | 指定实例 ID |
| `--name` | `OPENFLARE_DNS_NAME` | 实例展示名称（默认 `Standalone SmartDNS`） |
| `--listen` | `OPENFLARE_DNS_LISTEN` | DNS UDP/TCP 监听地址（默认 `0.0.0.0:53`，非特权容器默认 `0.0.0.0:5353`） |
| `--public-addr` | `OPENFLARE_DNS_PUBLIC_ADDR` | 节点公网 IP/地址上报覆盖 |
| `--geoip-dir` | `OPENFLARE_DNS_GEOIP_DIR` | GeoIP 数据目录（默认 `data/netintel`，容器 `/var/lib/openflare-dns/geoip`） |
| `--cache-dir` | `OPENFLARE_DNS_CACHE_DIR` | 快照与身份状态目录（默认 `data/smartdns`，容器 `/var/lib/openflare-dns`） |
| `--workers` | `OPENFLARE_DNS_WORKERS` | 工作线程数（默认 `0` 自动） |
| `--rrl-qps` / `--rrl-burst` | `OPENFLARE_DNS_RRL_QPS` / `OPENFLARE_DNS_RRL_BURST` | 响应速率限制（默认 `1000` QPS / `2000` burst） |
| `--snapshot-interval-secs` | `OPENFLARE_DNS_SNAPSHOT_INTERVAL_SECS` | 快照轮询间隔（默认 `10` 秒） |

---

## OpenFlared 参数与环境变量

Rust `openflared` 二进制支持的启动参数与环境变量：

| CLI 参数 | 环境变量 | 说明与默认值 |
| --- | --- | --- |
| `--server-url` | `OPENFLARE_SERVER_URL` | 控制面地址；使用 `oftok1_` 引导令牌时可省略（地址已内嵌） |
| `--token` / `--token-file` | `OPENFLARE_TUNNEL_TOKEN` / `OPENFLARE_TUNNEL_TOKEN_FILE` | 隧道令牌或令牌文件 |
| `--bootstrap-token` | `OPENFLARE_TUNNEL_BOOTSTRAP_TOKEN` | 隧道首次引导令牌 |
| `--state-dir` | `OPENFLARE_TUNNEL_STATE_DIR` | 状态目录（默认 `/var/lib/openflared`） |
| `--connector-id` | `OPENFLARE_CONNECTOR_ID` | 可选连接器 ID 覆盖 |
