# 快速开始

启动 OpenFlare Server 并接入首个 `openflare-edge` 节点。生产环境部署见 [安装部署](../deployment/index.md)。

## 1. 启动 Server

创建 `docker-compose.yaml`（轻量体验使用 SQLite + Valkey；生产 PostgreSQL 与 ClickHouse 编排见 [Server 部署](../deployment/server.md)）：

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

启动服务并确认日志输出 `server listening`：

```bash
docker compose up -d && docker compose logs -f openflare
```

打开 `http://localhost:3000`，使用默认账号 `admin` 与密码 `12345678` 登录。

> [!WARNING]
> 登录后立即修改默认密码，并在公网环境前替换 `APP_SESSION_SECRET`。

## 2. 获取节点令牌

- **发现令牌（自动注册新节点）**：在 **系统设置** > **OpenFlare** > **Discovery Token 与部署** 复制。
- **专属令牌（接入预建节点）**：在 **节点管理** > **节点列表** 新建节点后从详情页复制。

## 3. 安装首个 Edge 节点

在开放 `80/tcp` 与 `443/tcp` 的 Linux 主机执行安装脚本（Docker 用法与全部参数见 [部署 OpenFlare Edge](../deployment/openflare-edge.md)）：

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-edge.sh -o install-openflare-edge.sh
sudo bash install-openflare-edge.sh \
  --server-url https://openflare.example.com \
  --token-type discovery \
  --token '<DISCOVERY_TOKEN>'
```

## 4. 确认节点上线

在 **节点管理** > **节点列表** 确认节点状态为在线后，即可前往 [配置反向代理](./proxy-config.md) 发布首个站点。

![节点列表中的在线 Edge 节点](../assets/images/node-list.png)

站点接入流量后，可在 **数据看板** 查看全集群请求量、独立 IP、状态码分布与来源地域统计。两张 24 小时趋势图分别展示请求量、收发流量与宿主机 CPU 和内存使用率，汇总值列在图表上方。

看板打开后会逐步显示总览、请求压力及域名和 IP 排行，页面可见时每分钟自动更新。请求压力支持最近 24 小时或 3 天，可按域名筛选。切换筛选条件时，已加载的全集群总览仍可查看。

![OpenFlare 数据看板总览](../assets/images/dashboard-overview.png)

### 节点状态通知

进入「通知推送管理 → 事件管理」，编辑「节点连接状态变化」或「节点健康状态变化」，关联已启用的推送通道，再打开事件开关。两个事件默认关闭。

- **节点连接状态变化**覆盖 Edge 和 Compute 节点。首次上线或离线后恢复时发送通知。主控每 5 秒检查一次，超过节点列表使用的 60 秒心跳窗口时判定为下线。
- **节点健康状态变化**跟踪 Edge 上报的运行健康状态，包括 `healthy`（健康）、`unhealthy`（异常）和 `unknown`（未知）。首次节点报告建立健康基线，后续变化触发通知。

两种通知均可在模板中使用 `{{node_id}}`、`{{node_name}}`、`{{node_type}}`、`{{previous_status}}`、`{{status}}` 和 `{{time}}`。
