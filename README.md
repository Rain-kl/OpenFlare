<div align="center">

<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./docs/assets/brand/openflare-horizontal-white.svg">
    <img src="./docs/assets/brand/openflare-horizontal-black.svg" alt="OpenFlare" width="320">
  </picture>
</h1>

**Lightweight, Secure, High-Performance. Build Your Own Self-Hosted CDN.**

**[English](./README.md) | [简体中文](./README.zh-CN.md)**

**[Live Demo](https://killercoda.com/openflare/scenario/playground-en)**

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

## 📖 What is OpenFlare?

OpenFlare is a fully open-source CDN platform providing distributed caching, DNS traffic steering, edge WAF, and encrypted tunnels:

* **High-Performance Lightweight Edge Nodes**: Built on Pingora with a low footprint and high throughput. Add or remove nodes freely, with configurations synced automatically from the control plane.
* **SmartDNS**: Standalone authoritative DNS server with a visual scheduling rule editor, one-click onboarding via NS delegation or CNAME, and automatic edge node selection powered by a network quality matrix.
* **Edge Security**: Built-in WAF rule engine, GeoIP access control, and PoW bot challenges to block scrapers and malicious attacks.
* **Encrypted Tunnels**: Establish multi-point encrypted tunnels directly to edge nodes without a public IP.
* **Pages**: Deploy static frontend assets to edge nodes with SPA routing and reverse proxy support.
* **Certificate Management**: Fully automated TLS certificate issuance and renewal.

---

## 📊 Comparison: Traditional Nginx vs NPM vs OpenFlare

| Feature | Traditional Nginx (`nginx.conf`) | Nginx Proxy Manager (NPM) | **OpenFlare** |
| :--- | :--- | :--- | :--- |
| **Cluster Architecture** | Manual per-host editing via SSH | Single node only; no cluster sync | Central control plane + distributed edge nodes |
| **SmartDNS & Traffic Steering** | Not supported | Not supported | Built-in authoritative SmartDNS (latency, ASN, GeoIP, visual rules) |
| **Configuration Sync** | Requires `nginx -s reload` (connection churn) | Reloads on every change | Shared-memory incremental sync (zero reload) |
| **Anti-CC / Bot Protection** | Basic `limit_req` rate limiting only | Not supported | Built-in Turnstile-style PoW client challenge |
| **In-Network Tunnels** | Requires separate third-party tools | Not supported | Built-in `openflared` tunnels (no inbound ports) |
| **WAF & Threat Defense** | Requires manual ModSecurity compilation | Basic exploit rules only | Dynamic WAF, GeoIP, and checksum-synced IP lists |
| **Static Pages Hosting** | Manual directory copying and setup | Static file proxying only | Automated GitHub Release deployment and rollbacks |

---

## 🏗️ Architecture

```mermaid
flowchart TD
    subgraph Visitors ["Public Visitors & Clients"]
        User["Public Users / Browsers"]
        CF["Cloudflare CDN (Optional Edge Layer)"]
    end

    subgraph DNSPlane ["Intelligent DNS Plane"]
        SmartDNS["OpenFlare DNS (SmartDNS Authoritative Nodes)"]
    end

    subgraph EdgePlane ["Edge Data Plane (Edge Nodes)"]
        Edge1["Edge Node A (OpenFlare Edge)"]
        Edge2["Edge Node B (OpenFlare Edge)"]
    end

    subgraph ControlPlane ["Control Plane"]
        Server["OpenFlare Server (Web Dashboard)"]
        DB[("PostgreSQL + Redis")]
    end

    subgraph Backend ["Upstream & Internal Services"]
        Origin["Public Origin Web Server"]
        subgraph PrivateNet ["Private Network / Homelab"]
            NAS["Internal Apps / NAS"]
            Client["OpenFlared Tunnel Client"]
        end
    end

    User -.->|1. ECS / Latency-Aware DNS Query| SmartDNS
    User -->|2. Direct HTTPS Request| Edge1
    User -->|Proxied via Cloudflare| CF
    CF -->|Secure Upstream Traffic| Edge2

    Server <-->|Snapshots / Network Quality| SmartDNS
    Server <-->|Dynamic Sync / Metrics| Edge1
    Server <-->|Dynamic Sync / Metrics| Edge2
    Server --- DB

    Edge1 -->|Reverse Proxy| Origin
    Edge2 -->|Reverse Proxy| Origin

    Client <-->|Encrypted Tunnel| Edge1
    NAS --- Client
```

---

## 🖥️ UI Preview

### Dashboard Overview
![OpenFlare Dashboard Overview](./docs/assets/images/dashboard-overview.png)

### Edge WAF & Access Rules
![OpenFlare WAF Protection](./docs/assets/images/waf-rule-graph.png)

### Traffic & Access Logs
![OpenFlare Access Logs Overview](./docs/assets/images/access-logs.png)

---

## ⚡ Quick Start

### 1. Launch OpenFlare Server

Deploy the control plane using `docker-compose`:

```bash
# Download environment template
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

* **Dashboard URL**: `http://localhost:3000`
* **Default Credentials**: `admin` / `12345678`

### 2. Deploy Edge Nodes

Install OpenFlare Edge on a Linux `amd64` or `arm64` edge server with systemd. Allow inbound TCP ports `80` and `443`. In the dashboard, copy the Discovery Token from **System Settings → OpenFlare → Discovery Token & Deployment**. Replace the server URL and token in this command:

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-edge.sh | sudo bash -s -- --server-url 'https://openflare.example.com' --token-type discovery --token '<DISCOVERY_TOKEN>'
```

The installer downloads the latest stable Edge release and starts the `openflare-edge` service. To attach an existing node, use its node token and set `--token-type node`.

Update a node:

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflare-edge.sh | sudo bash
```

## 📚 Documentation

Full configuration and deployment guides are available in the official documentation: **[https://openflare.cc](https://openflare.cc)**

<details>
<summary><b>🔍 Minimum Hardware Requirements</b></summary>

| Component | Minimum Requirements | Note |
| :--- | :--- | :--- |
| **OpenFlare Server** | 1 CPU / 2 GB RAM / 20 GB Disk | Scale disk based on access log retention and throughput |
| **Edge Node** | 1 CPU / 512 MB RAM / 2 GB Disk | Depends on concurrent proxy traffic and WAF rules |
| **OpenFlare DNS (SmartDNS)** | 1 CPU / 256 MB RAM / 1 GB Disk | Standalone authoritative DNS node with offline snapshot failover |
| **OpenFlared Client** | 1 CPU / 256 MB RAM / 1 GB Disk | Low memory footprint; requires a stable network connection |

</details>

---

## 💬 Community

* **Telegram Group**: [https://t.me/OpenFlareCDN](https://t.me/OpenFlareCDN) — usage discussions, deployment questions, and community feedback.
* **GitHub Issues**: [Rain-kl/OpenFlare/issues](https://github.com/Rain-kl/OpenFlare/issues) — bug reports and feature requests.

---

## 📄 License

This project is licensed under the [Elastic License 2.0 (ELv2)](./LICENSE).

Personal and commercial self-hosted use (including operating your own commercial websites) is permitted, while providing OpenFlare or its derivatives to third parties as a hosted or managed service is prohibited.

## ⭐ Star History

<a href="https://www.star-history.com/?repos=Rain-kl%2FOpenFlare&type=date&legend=bottom-right">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=Rain-kl/OpenFlare&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=Rain-kl/OpenFlare&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=Rain-kl/OpenFlare&type=date&legend=top-left" />
 </picture>
</a>
