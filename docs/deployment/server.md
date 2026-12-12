# Server 部署

OpenFlare Server 是控制面服务，负责控制台界面、管理 API、节点协议、站点快照编译、任务调度与观测聚合。

> [!IMPORTANT]
> **Redis（或 Valkey）为所有部署模式的必需依赖**。关系主库支持 SQLite（轻量单机）与 PostgreSQL（生产环境），分析日志与追踪可选接入 ClickHouse 与 Jaeger。

## Docker Compose 部署方案

Server 镜像以 UID/GID `10001:10001` 运行。使用宿主机绑定挂载时，先确保上传、数据库和日志目录可由该 UID 写入。升级已有部署时，在宿主机调整原有目录的权限后再启动新镜像。仓库 Compose 使用 `./uploads` 和 `./data/sqlite`，轻量单机示例使用 `./uploads` 和 `./openflare-data`。

API 容器通过 `/api/health` 检查健康状态。自定义监听端口或 API 前缀时，同步设置 `APP_ADDR` 和 `APP_API_PREFIX`，或在 Compose 中覆盖健康检查地址。仅运行 Worker 或 Scheduler 的容器需要关闭 HTTP 健康检查。

仓库 Compose 仅在容器网络内开放 PostgreSQL、Valkey、ClickHouse 和 OTLP 接收端口。Valkey 接受已有的 `REDIS_PASSWORD` 设置。若需从宿主机直连，可额外发布绑定到 `127.0.0.1` 的端口。

### 方案 1：轻量单机（SQLite + Redis）

适用于测试或轻量单机环境。创建 `docker-compose.yaml`：

```yaml
services:
  openflare:
    image: ghcr.io/rain-kl/openflare:latest
    container_name: openflare-server
    restart: unless-stopped
    ports:
      - "3000:3000"
    volumes:
      - ./openflare-data:/data
      - ./uploads:/app/uploads
    environment:
      TZ: Asia/Shanghai
      APP_SESSION_SECRET: 'replace-with-a-long-random-string'
      DB_ENABLED: "false"
      SQLITE_PATH: "/data/openflare.db"
      REDIS_ENABLED: "true"
      REDIS_ADDR: "redis:6379"
    depends_on:
      redis:
        condition: service_healthy

  redis:
    image: valkey/valkey:8.0-alpine
    restart: unless-stopped
    command: ["valkey-server", "--appendonly", "yes"]
    volumes:
      - ./data/valkey:/data
    healthcheck:
      test: ["CMD", "valkey-cli", "ping"]
      interval: 10s
      timeout: 5s
      retries: 5
```

公网暴露前将 `APP_SESSION_SECRET` 替换为强随机密钥，然后启动：

```bash
docker compose up -d
docker compose ps
```

### 方案 2：标准生产（PostgreSQL + Redis）

适用于常规生产环境。创建 `docker-compose.yaml`：

```yaml
services:
  openflare:
    image: ghcr.io/rain-kl/openflare:latest
    restart: unless-stopped
    env_file: .env
    environment:
      TZ: ${TZ:-Asia/Shanghai}
    ports:
      - "3000:3000"
    volumes:
      - openflare_uploads:/app/uploads
    depends_on:
      postgres:
        condition: service_healthy
      redis:
        condition: service_healthy

  postgres:
    image: postgres:17-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: ${DB_NAME:-openflare}
      POSTGRES_USER: ${DB_USERNAME:-openflare}
      POSTGRES_PASSWORD: ${DB_PASSWORD:?Set DB_PASSWORD in .env}
    volumes:
      - openflare_postgres_data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U ${DB_USERNAME:-openflare} -d ${DB_NAME:-openflare}"]
      interval: 10s
      timeout: 5s
      retries: 5

  redis:
    image: valkey/valkey:8.0-alpine
    restart: unless-stopped
    command: ["valkey-server", "--appendonly", "yes"]
    volumes:
      - openflare_redis_data:/data
    healthcheck:
      test: ["CMD", "valkey-cli", "ping"]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 5s

volumes:
  openflare_uploads:
  openflare_postgres_data:
  openflare_redis_data:
```

下载环境变量模板、配置密钥与数据库密码并启动：

```bash
curl -o .env.example https://raw.githubusercontent.com/Rain-kl/OpenFlare/refs/heads/main/.env.example
cp .env.example .env
# 编辑 .env，设置 APP_SESSION_SECRET 与 DB_PASSWORD
docker compose up -d
```

### 方案 3：全功能可观测集群（ClickHouse + Jaeger）

大流量场景下接入 ClickHouse 存储访问日志与时序指标，并接入 Jaeger 收集 OpenTelemetry 链路追踪。仓库提供 `config/clickhouse/performance.xml` 以限制后台 merge/mutation 线程，避免低配主机静置 CPU 偏高或 ClickHouse 25.x 启动校验失败。创建 `docker-compose.yaml`：

```yaml
services:
  openflare:
    image: ghcr.io/rain-kl/openflare:latest
    restart: unless-stopped
    env_file: .env
    environment:
      TZ: ${TZ:-Asia/Shanghai}
      OTEL_EXPORTER_OTLP_ENDPOINT: "http://jaeger:4317"
      OTEL_EXPORTER_OTLP_INSECURE: "true"
      OTEL_SAMPLING_RATE: "0.0"
    ports:
      - "3000:3000"
    volumes:
      - openflare_uploads:/app/uploads
    depends_on:
      postgres:
        condition: service_healthy
      redis:
        condition: service_healthy
      clickhouse:
        condition: service_healthy
      jaeger:
        condition: service_started

  postgres:
    image: postgres:17-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: ${DB_NAME:-openflare}
      POSTGRES_USER: ${DB_USERNAME:-openflare}
      POSTGRES_PASSWORD: ${DB_PASSWORD:?Set DB_PASSWORD in .env}
    volumes:
      - openflare_postgres_data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U ${DB_USERNAME:-openflare} -d ${DB_NAME:-openflare}"]
      interval: 10s
      timeout: 5s
      retries: 5

  redis:
    image: valkey/valkey:8.0-alpine
    restart: unless-stopped
    command: ["valkey-server", "--appendonly", "yes"]
    volumes:
      - openflare_redis_data:/data
    healthcheck:
      test: ["CMD", "valkey-cli", "ping"]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 5s

  jaeger:
    image: jaegertracing/jaeger:2.19.0
    restart: unless-stopped
    environment:
      TZ: ${TZ:-Asia/Shanghai}
    ports:
      - "127.0.0.1:16686:16686"

  clickhouse:
    image: clickhouse/clickhouse-server:25.3-alpine
    restart: unless-stopped
    environment:
      CLICKHOUSE_DB: ${CLICKHOUSE_NAME:-openflare}
      CLICKHOUSE_USER: ${CLICKHOUSE_USERNAME:-default}
      CLICKHOUSE_PASSWORD: ${CLICKHOUSE_PASSWORD:?Set CLICKHOUSE_PASSWORD in .env}
      CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT: 1
      TZ: ${TZ:-Asia/Shanghai}
    ulimits:
      nofile:
        soft: 262144
        hard: 262144
    volumes:
      - openflare_clickhouse_data:/var/lib/clickhouse
      - ./config/clickhouse/performance.xml:/etc/clickhouse-server/config.d/performance.xml:ro
    healthcheck:
      test: ["CMD", "clickhouse-client", "--user", "${CLICKHOUSE_USERNAME:-default}", "--password", "${CLICKHOUSE_PASSWORD:?Set CLICKHOUSE_PASSWORD in .env}", "--query", "SELECT 1"]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 15s

volumes:
  openflare_uploads:
  openflare_postgres_data:
  openflare_redis_data:
  openflare_clickhouse_data:
```

下载配置、在 `.env` 中设置 `CLICKHOUSE_ENABLED=true`、密码及 `APP_SESSION_SECRET` 后启动（启动后在 `http://localhost:16686` 访问 Jaeger）：

```bash
mkdir -p ./config/clickhouse
curl -fsSL -o ./config/clickhouse/performance.xml \
  https://raw.githubusercontent.com/Rain-kl/OpenFlare/refs/heads/main/config/clickhouse/performance.xml
curl -o .env.example https://raw.githubusercontent.com/Rain-kl/OpenFlare/refs/heads/main/.env.example
cp .env.example .env
docker compose up -d
```

### 自定义 OpenTelemetry 接收端

链路追踪默认使用 OTLP/gRPC；如需对接 OTLP/HTTP protobuf，设置以下环境变量：

```yaml
OTEL_EXPORTER_OTLP_PROTOCOL: http/protobuf
OTEL_EXPORTER_OTLP_ENDPOINT: https://collector.example.com
OTEL_SAMPLING_RATE: "0.1"
```

标准 SDK 会自动在 `OTEL_EXPORTER_OTLP_ENDPOINT` 后追加 `/v1/traces`；若接收端使用非标准路径，直接设置 `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`。鉴权请求头通过 `OTEL_EXPORTER_OTLP_HEADERS`（`key=value,key2=value2`，特殊字符需百分号编码）或更高优先级的 `OTEL_EXPORTER_OTLP_TRACES_HEADERS` 传入。

## 时区

`TZ` 控制服务进程的本地时区和普通 Cron 表达式的执行时间。官方 Compose 示例默认使用 `Asia/Shanghai`。修改 `.env` 后，用 `docker compose up -d openflare` 应用新的容器环境。分进程部署时，在运行 `scheduler` 的服务上设置 `TZ`。直接运行二进制且未设置 `TZ` 时，使用操作系统的本地时区。

从固定按上海时区调度的版本升级时，自定义了 `TZ` 的部署应检查已有排程。若某条排程需要继续按上海时间运行，可使用 `CRON_TZ=Asia/Shanghai 0 3 * * *`，将执行时间固定为上海当地凌晨 3 点。

访问日志列表、趋势小时标签和筛选使用浏览器时区。管理端用户访问日报按 UTC 日期统计。`DB_TIMEZONE` 设置 PostgreSQL 会话时区。新建日志分区使用 UTC 月界，续建时沿用相邻旧分区的实际边界完成衔接。

## 首次访问与节点远程执行

Server 默认监听 `:3000`（可通过 `app.addr` 或 `APP_ADDR` 修改）。启动后访问 `http://localhost:3000`，使用初始账号 `admin` 与密码 `12345678` 登录。

> [!WARNING]
> 首次登录后立即前往 **设置** > **个人资料** 的 **修改密码** 更换默认密码。

节点远程执行默认关闭。未启用时，控制台「远程执行」页面会直接显示未开启提示及启用配置指引；如需从控制台、CLI 或 MCP 下发 Shell 命令，在 `config.yaml` 顶层设置 `enable_webshell: true` 或注入启动环境变量 `ENABLE_WEBSHELL=true` 后重启所有 Server 实例。远程执行历史仅保存在 Redis 中（最多保留最近 20 条，不写入关系数据库表）；关闭 `enable_webshell` 后仍可通过 CLI / API 查询或删除 Redis 中保留的历史记录（只读演示模式 `demo_mode: true` 下除外）。

### 只读演示模式

如需将控制面作为公开演示环境供访客只读浏览，请先以正常模式完成部署与演示数据配置，再在 `config.yaml` 顶层设置 `demo_mode: true` 或注入启动环境变量 `DEMO_MODE=true` 后重启所有 Server 实例。开启后，服务端在外层路由与鉴权边界启用白名单拦截，自动向访客提供只读预览视图并脱敏节点/路由凭据，同时拦截管理后台、数据修改、远程探测/执行、自动化接口并强制关闭 `enable_webshell`；该开关仅在启动时读取，无法通过控制台或数据库修改。

## 源码编译与多进程拆分

从仓库源码构建嵌入前端资源的单一二进制并运行（Go 版本见根目录 `go.mod`）：

```bash
make build-embedded
cp config.example.yaml config.yaml
export APP_SESSION_SECRET='replace-with-a-long-random-string'
./bin/openflare-server all
```

高可用或多实例场景下可将 Server 拆分为独立进程运行：

```bash
./bin/openflare-server api        # HTTP API 与控制台服务
./bin/openflare-server worker     # Asynq 异步任务消费
./bin/openflare-server scheduler  # Cron 定时调度器
```
