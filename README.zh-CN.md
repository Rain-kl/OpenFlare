<div align="center">

<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./docs/assets/brand/openflare-horizontal-white.svg">
    <img src="./docs/assets/brand/openflare-horizontal-black.svg" alt="OpenFlare" width="320">
  </picture>
</h1>

**轻量、安全、高性能，搭建属于你的专属 CDN。**  
*Lightweight, Secure, High-Performance. Build Your Own Self-Hosted CDN.*

**[简体中文](./README.zh-CN.md) | [English](./README.md)**

**[在线演示](https://killercoda.com/openflare/scenario/playground-zh)**

<p align="center">
  <a href="https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/LICENSE">
    <img src="https://img.shields.io/github/license/Rain-kl/OpenFlare?color=brightgreen" alt="license">
  </a>
  <a href="https://github.com/Rain-kl/OpenFlare/releases/latest">
    <img src="https://img.shields.io/github/v/release/Rain-kl/OpenFlare?color=brightgreen&include_prereleases" alt="release">
  </a>
  <a href="https://github.com/Rain-kl/OpenFlare/pkgs/container/openflare">
    <img src="https://img.shields.io/badge/GHCR-ghcr.io%2Frain--kl%2Fopenflare-brightgreen" alt="ghcr">
  </a>
  <a href="https://t.me/OpenFlareCDN">
    <img src="https://img.shields.io/badge/Telegram-%40OpenFlareCDN-26A5E4?logo=telegram&logoColor=white" alt="Telegram">
  </a>
</p>

</div>

---

## 📖 什么是 OpenFlare？

OpenFlare 是一套完全开源的 CDN 平台, 它能提供分布式缓存、DNS 调度、边缘 WAF 与内网穿透等能力：

* **高性能的轻量边缘节点**：基于Pingora开发, 占用低, 性能强, 可以随意删除新增节点, 配置会自动从主控同步。
* **SmartDNS**：提供独立的权威 DNS 服务端，支持可视化调度规则编排, 通过ns委派/cname一键接入, 可以通过网络质量矩阵自动选择合适的边缘节点。
* **边缘安全防护**：内置 WAF 规则引擎、GeoIP 访问控制，以及 PoW 人机验证，阻止爬虫和恶意攻击。
* **加密内网穿透**：无需公网 IP ，直接与边缘节点建立多点加密隧道。
* **Pages**：将静态前端资源发布到边缘节点, 支持SPA路由以及反向代理。
* **证书管理**：全自动申请, 续费TLS证书。

---


## 📊 横向对比：传统 Nginx vs Nginx Proxy Manager vs OpenFlare

| 维度 | 传统 Nginx (`nginx.conf`) | Nginx Proxy Manager (NPM) | **OpenFlare** |
| :--- | :--- | :--- | :--- |
| **集群架构** | 每台机器独立维护，频繁 SSH | 仅支持单机，无法多节点协同 | 集中控制面 + 分布式边缘节点集群 |
| **智能 DNS 与流量调度** | 不支持 | 不支持 | 内置权威 SmartDNS（延迟、ASN、地域与可视化调度规则） |
| **配置生效方式** | 每次需 `nginx -s reload`，连接可能抖动 | 每次变更均需重载 | 共享内存差分热同步（Zero-Reload） |
| **防 CC / 爬虫人机验证** | 仅支持基础 `limit_req` 限流 | 不支持 | 内置类似 Turnstile 的 PoW 客户端挑战 |
| **内网穿透 (Tunnels)** | 需要额外集成第三方工具 | 不支持 | 内置 `openflared` 穿透隧道，无需开放入站端口 |
| **WAF 与安全防护** | 需要自行编译和配置 ModSecurity | 仅基础 Exploits 规则 | 动态 WAF、国家级 GeoIP、基于校验和同步的 IP 组 |
| **静态 Pages 托管** | 手动上传并配置静态目录 | 仅静态文件代理 | 自动拉取 GitHub Release 并支持版本回滚 |

---

## 🏗️ 架构拓扑

```mermaid
flowchart TD
    subgraph Visitors ["公网访客与客户端"]
        User["公网访客 / 移动端"]
        CF["Cloudflare CDN (可选代理层)"]
    end

    subgraph DNSPlane ["智能权威 DNS 平面"]
        SmartDNS["OpenFlare DNS (SmartDNS 权威解析节点)"]
    end

    subgraph EdgePlane ["边缘数据面 (OpenFlare Edge 节点)"]
        Edge1["边缘节点 A (OpenFlare Edge)"]
        Edge2["边缘节点 B (OpenFlare Edge)"]
    end

    subgraph ControlPlane ["控制面 (Control Plane)"]
        Server["OpenFlare Server (Web 控制台)"]
        DB[("PostgreSQL + Redis")]
    end

    subgraph Backend ["源站与内网服务"]
        Origin["公网源站 Web 服务"]
        subgraph PrivateNet ["私有网络 / Homelab"]
            NAS["私有应用 / NAS"]
            Client["OpenFlared 穿透客户端"]
        end
    end

    User -.->|1. 携带 ECS / 网络质量感知查询| SmartDNS
    User -->|2. 直连最优边缘节点 HTTPS| Edge1
    User -->|经 Cloudflare 代理| CF
    CF -->|安全回源| Edge2

    Server <-->|规则快照 / 网络质量同步| SmartDNS
    Server <-->|差分热同步 / 指标上报| Edge1
    Server <-->|差分热同步 / 指标上报| Edge2
    Server --- DB

    Edge1 -->|反向代理| Origin
    Edge2 -->|反向代理| Origin

    Client <-->|加密穿透隧道| Edge1
    NAS --- Client
```

---


## 🖥️ 界面预览

### 仪表盘与实时观测
![OpenFlare 仪表盘总览](./docs/assets/images/dashboard-overview.png)

### 边缘 WAF 与访问控制
![OpenFlare WAF 防护](./docs/assets/images/waf-rule-graph.png)

### 访问日志与流量观测
![OpenFlare 访问日志概览](./docs/assets/images/access-logs.png)

---

## ⚡ 快速开始

### 1. 启动 Server 控制端

使用 `docker-compose` 启动主控：

```bash
# 获取环境变量模板
curl -o .env.example https://raw.githubusercontent.com/Rain-kl/OpenFlare/refs/heads/main/.env.example
cp .env.example .env
```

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
      POSTGRES_PASSWORD: ${DB_PASSWORD:-replace-with-strong-password}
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

* **访问控制台**：`http://localhost:3000`
* **默认账号密码**：`admin` / `12345678`


### 2. 部署边缘节点

在支持 systemd 的 Linux `amd64` 或 `arm64` 边缘服务器上安装 OpenFlare Edge，并开放 TCP 入站端口 `80` 和 `443`。在控制台「系统设置 → OpenFlare → Discovery Token 与部署」中复制 Discovery Token，然后替换命令中的控制端地址和令牌：

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-edge.sh | sudo bash -s -- --server-url 'https://openflare.example.com' --token-type discovery --token '<Discovery Token>'
```

安装脚本会下载最新正式版 Edge 并启动 `openflare-edge` 服务。若要接管已有节点，请使用该节点的专属令牌，并将 `--token-type` 设为 `node`。

更新节点：

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflare-edge.sh | sudo bash
```

## 📚 官方文档

完整配置与部署说明见官方文档：**[https://openflare.cc](https://openflare.cc)**


<details>
<summary><b>🔍 查看各组件最低硬件配置要求</b></summary>

| 组件 | 最低硬件配置 | 说明 |
| :--- | :--- | :--- |
| **Server 主控** | 1 核 CPU / 2 GB 内存 / 20 GB 磁盘 | 按访问日志存储时长和吞吐量扩展 |
| **Edge 节点** | 1 核 CPU / 512 MB 内存 / 2 GB 磁盘 | 取决于并发代理量与 WAF 规则量 |
| **OpenFlare DNS (SmartDNS)** | 1 核 CPU / 256 MB 内存 / 1 GB 磁盘  | 独立权威解析节点，支持离线快照容灾 |
| **OpenFlared 客户端** | 1 核 CPU / 256 MB 内存 / 1 GB 磁盘  | 内存占用低，保持网络连接畅通即可 |

</details>

---

## 💬 社区交流

* **Telegram 群组**：[https://t.me/OpenFlareCDN](https://t.me/OpenFlareCDN) —— 使用交流、部署答疑与社区反馈。
* **GitHub Issues**：[Rain-kl/OpenFlare/issues](https://github.com/Rain-kl/OpenFlare/issues) —— 缺陷反馈与功能建议。

---

## 📄 许可协议

本项目采用 [Elastic License 2.0 (ELv2)](./LICENSE) 协议发布。

允许个人及企业免费使用、修改、自建部署并用于经营自有商业网站，但禁止将 OpenFlare 或其衍生版本作为托管或受管服务提供给第三方使用。

## ⭐ Star History

<a href="https://www.star-history.com/?repos=Rain-kl%2FOpenFlare&type=date&legend=bottom-right">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=Rain-kl/OpenFlare&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=Rain-kl/OpenFlare&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=Rain-kl/OpenFlare&type=date&legend=top-left" />
 </picture>
</a>
