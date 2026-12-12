# Deployment overview

OpenFlare splits its control plane and data plane across five components that can be deployed incrementally.

## Components

| Component | Role | Responsibilities | Ports and dependencies | Guide |
| --- | --- | --- | --- | --- |
| OpenFlare Server | Control plane | Web console, Admin APIs, node protocols, config compilation, job scheduling, and metric aggregation | `:3000` by default; requires Redis; SQLite or PostgreSQL; optional ClickHouse | [Server deployment](./server.md) |
| OpenFlare Edge | Data plane gateway | TLS termination, WAF, caching, Pages hosting, active probing, and reverse proxying | `80/tcp`, `443/tcp` (`8080`/`8443` in container); `19944/tcp` tunnel ingress; outbound HTTPS to Server | [Deploy OpenFlare Edge](./openflare-edge.md) |
| OpenFlare Compute | Wasm application executor | Prepares assigned deployment versions, runs WASI HTTP applications in Wasmtime, and reports execution metrics | Same-host Unix socket; on other hosts it dials an Edge node outbound | [Deploy OpenFlare Compute](./openflare-compute.md) |
| OpenFlare DNS | Authoritative DNS (SmartDNS) | Quality- and ECS-aware authoritative DNS resolution with offline snapshot failover | `53/udp`, `53/tcp` (`5353` in container); outbound HTTPS to Server | [Deploy OpenFlare DNS](./openflare-dns.md) |
| OpenFlared | Tunnel connector (`openflared`) | Opens outbound Noise sessions from private hosts to the owner's ingress Edge and forwards traffic to private services | No inbound ports; outbound access to Server and Edge | [Deploy OpenFlared](./openflared.md) |

## Deployment path and order

```mermaid
flowchart TD
    Start["Assess workload"] --> Mode{"Public proxy or private tunnel"}
    Mode -->|"Public reverse proxy / CDN / WAF"| DeployServer["1. Deploy OpenFlare Server"]
    Mode -->|"Private host without public IP"| DeployTunnel["Deploy tunnel infrastructure"]

    DeployServer --> ServerDB{"Database scale"}
    ServerDB -->|"Evaluation / single host"| ServerLite["SQLite + Redis"]
    ServerDB -->|"Standard production"| ServerProd["PostgreSQL + Redis"]
    ServerDB -->|"High-volume logs and traces"| ServerCluster["PostgreSQL + Redis + ClickHouse + Jaeger"]

    ServerLite --> DeployEdge["2. Deploy OpenFlare Edge"]
    ServerProd --> DeployEdge
    ServerCluster --> DeployEdge

    DeployTunnel --> DeployIngress["Enable tunnel ingress on an Edge node"]
    DeployIngress --> DeployClient["Deploy OpenFlared (private host)"]
    DeployClient --> Finish["Verify traffic and node status"]
    DeployEdge --> Finish
```

1. **Control plane**: Deploy OpenFlare Server following [Server deployment](./server.md) (SQLite for evaluation; PostgreSQL and Redis for production).
2. **Edge gateways**: Deploy edge nodes following [Deploy OpenFlare Edge](./openflare-edge.md) and assign performance policies in the console.
3. **Authoritative DNS (optional)**: Deploy standalone DNS nodes following [Deploy OpenFlare DNS](./openflare-dns.md) and delegate an NS subdomain.
4. **Tunnel ingress (optional)**: Enable tunnel ingress in the Edge node details and deploy [OpenFlared](./openflared.md) on private hosts; migrate from the legacy standalone relay per [Migrate a Standalone Tunnel Relay](./relay.md).
5. **Edge compute (optional)**: Install Compute nodes following [Deploy OpenFlare Compute](./openflare-compute.md), then import a Wasm package and bind a domain to it.
6. **Planning and lifecycle**: See [Deployment planning & baselines](./deployment.md) for ports and sizing, and [Upgrades & maintenance](./upgrade.md) for updates and rollbacks.

## Node service account

The current Linux installers run Edge, Compute, the connector, and SmartDNS under one system account, `openflare`. A same-host Edge can therefore call the executor through Compute's private Unix socket. Each service keeps its existing node credentials.

Existing Edge and Compute hosts pick up the new account when they run the current [host update script](./upgrade.md#openflare-edge-updates). Other native installations can migrate during a maintenance window. The script keeps node tokens and state, updates services one at a time, and restores whatever was running before. If SmartDNS remote updates are already enabled, install the current SmartDNS update script first so it reads update requests under the actual systemd account.

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/migrate-openflare-runtime-user.sh -o migrate-openflare-runtime-user.sh
sudo bash migrate-openflare-runtime-user.sh
```
