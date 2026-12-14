---
sidebar: false
---

# Changelog

This file records the significant changes in each OpenFlare release.

The format is based on [Keep a Changelog](http://keepachangelog.com/), and version numbers follow [Semantic Versioning](http://semver.org/).

## Breaking Changes

> [!IMPORTANT]
>
> [4.0.0] The edge proxy moved to OpenFlare Edge, and the OpenResty runtime and its global performance settings were removed. Existing nodes must migrate with their node-specific tokens. See [v4.0.0](#v400---2026-11-20).
>
> [4.1.0] Node performance monitoring now records fuller host metrics, and earlier history is not retained; the legacy intranet tunnel was removed, so tunnels must be recreated and new clients deployed. See [v4.1.0](#v410---2026-11-25).
>
> [4.3.0] Intranet tunnels are now served directly by edge nodes, and standalone relays and relay pools were retired; legacy node line groups were removed, and nodes without an assigned administrator leave the shared interconnection and distribution network. See [v4.3.0](#v430---2026-12-03).
>
> [4.3.2] Production environments reject empty or default placeholder session secrets, and database credentials must be re-encrypted before the secret is changed. See [v4.3.2](#v432---2026-12-05) and [Rotate the Session Secret](../guide/session-secret-rotation.md).
>
> [4.4.0] Registration and heartbeat are unified as v3 and legacy heartbeats are rejected; the Compute and Tunnel relay protocol and the inter-node cache protocol were updated, so old and new components cannot interoperate and the control plane and all components must be upgraded together. `openflare-compute` no longer accepts the public direct-connection flags, and the automation contract was consolidated from 242 operations to 94. See [v4.4.0](#v440---2026-12-14) and [Upgrades & maintenance](../deployment/upgrade.md#edge-report-schema-v3).

## [v4.4.0] - 2026-12-14

### ✨ New Features

- **Threat intelligence workbench and IP profiles**: Added an IP profile page that searches by address, CIDR range, time window, and protection action, switches between the risk profile and traffic statistics, opens related requests, and exports the current page summary. Attack incidents, request logs, IP profiles, and IP groups are now grouped under a collapsible "Threat Intelligence" menu, and opening a profile from a historical request or incident defaults to the 24 hours up to that record.
- **Unified IP threat scoring**: Source risk is now scored from four signal types — attack blocks, reconnaissance probing, client abuse, and rate abuse — with time decay and multi-signal combination, and the profile page shows the per-signal breakdown plus a mixed-traffic hint. The previous path-scan counters and legacy compatibility fields were removed.
- **Official IP group subscriptions and a built-in high-risk group**: IP groups gain 12 official subscriptions (Cloudflare CDN, WARP ingress, and Google, Apple, Microsoft, and OpenAI crawler and fetcher ranges). Subscriptions are disabled by default and keep the last successful members when a sync fails. The built-in high-risk group collects public addresses scoring above 70 by default, with an adjustable threshold and sync interval. The IP group list supports filtering and preview, and the detail page can filter by source country or region, sort, scroll through members, bulk-remove custom members, export addresses, and jump to and from IP profiles.
- **Temporal evidence and behavior review**: IP profiles, request details, and attack incidents can expand temporal evidence to inspect related requests by scenario. A new offline review tool replays request summaries into blind review sheets and compares several ranking strategies under the same review budget. The analysis engine page supports start, pause, and re-run, showing processing speed and estimated remaining time.
- **Full request detail retention with encrypted storage**: Request details now keep query parameters, all request headers, and the request body (any media type, truncated prefixes preserved, and non-UTF-8 payloads previewable), encrypted before storage. Administrators reading details from the console leave an access audit, and tokens, demo mode, and disabled accounts cannot retrieve details. Security hit details can be enabled in system settings with a retention period of 1 to 30 days (default 3, disabled by default).
- **Per-group block threshold for attack protection**: Each attack protection rule group can configure its own block threshold (1 to 1000, default 70 for both new and existing groups), supported in the group editor, the rule catalog, and the automation interfaces.
- **Global sensitive-field visibility toggle**: A global switch in the console top bar (masked by default and remembered in the browser) controls DNS targets, proxy upstreams and origin addresses, node IPs, tunnel endpoints and targets, access tokens, deployment commands, and certificate private keys.
- **Reliable access log delivery with receipt verification**: Edge nodes keep pending access logs in batches by count and size, and the control plane verifies each node and batch before issuing a receipt, so resubmitting a batch never double-counts. The control plane buffers in memory and writes in the background; when the buffer fills or the process restarts, nodes keep unconfirmed batches and resend them. A new local maintenance command verifies in read-only mode by default and can fill missing records on a single-node deployment.
- **Platform version upgrade management**: Upgrades run version steps in order and record the result, stopping on failure and resuming after the issue is fixed. After an upgrade, administrators see an upgrade result dialog and can review version upgrade and confirmation history under "System settings → System information".
- **Experimental HTTP/3 ingress for OpenFlare Edge**: Disabled by default. After configuring the listener and allowing inbound UDP, sites with HTTPS and HTTP/2 enabled can use HTTP/3 with the existing certificates, WAF, authentication, and cache; clients fall back to HTTP/2 or HTTP/1.1 when UDP is unavailable.
- **Redesigned dashboard, certificate, topology, and request workbench**: The home dashboard adds 24-hour, 3-day, and 7-day range selectors, shows served traffic and the recent success rate, and renders status code and operating system distributions as donut charts. The TLS certificate page adds a status overview, search and filter, and a certificate preview showing SANs, algorithm, bound site count, and renewal policy without reading the private key. The network topology becomes a layered canvas filterable by node type and link status, with node statistics, related links, and available diagnostics on the right. Request logs provide a fixed filter area, incremental loading, and an inline overview with security evidence.
- **Site security posture and consecutive hit aggregation**: The attack incident page shows site posture, consecutive hits, and an entry to open the exact requests, aggregating consecutive security hits by site route, domain, and source IP; posture for enabled sites reports the last hour of blocks and the sources still hitting in the last five minutes.

### 🛠 Fixes

- Fixed repeated failures of hourly capacity statistics, missing trends, and elevated control-plane CPU usage when a node reports several times within the same second; the control plane backfills the backlog after upgrading.
- Fixed missing validation of custom automatic IP group member validity and expired addresses not being cleaned before the next sync cycle, and corrected the "0 minutes" rounding shown when less than 30 seconds remain.
- Fixed Docker image and release package builds failing when CGO is disabled.
- Fixed duplicate migrations when several services start at once against a PostgreSQL primary, and fixed built-in group upgrades failing after importing old IP groups because the sequence lagged, preserving existing group IDs and rule references.
- Fixed missing rows and cleanup boundary records in cross-timezone queries when upgrading SQLite: node access, user audit, and host sample times are converted to UTC using the original offset.
- Fixed scheduled tasks ignoring the deployment timezone: scheduled tasks now follow the deployed TZ, access logs display and filter in the browser timezone, and trend charts show the actual minute of each bucket; deployments outside the Shanghai timezone should review cron schedules that do not set a timezone explicitly.
- Fixed idle connections accumulating on edge nodes: performance policies add a downstream HTTP/1.1 idle timeout, 400 seconds by default, closing idle connections on expiry; set it to 0 to keep connections open.
- Fixed Compute and Tunnel relaying missing available paths when the hop count or round-trip latency is constrained.
- Fixed one slow reader stalling reverse data, cancellation, and timeout handling during cross-node forwarding; after one direction finishes, the other can still complete.
- Fixed edge WAF results changing because of queueing, timeouts, and cancellations, by reserving worker capacity for production checks.
- Fixed historical data issues during log store upgrades and switches: 90 days of hourly access statistics and 30 days of hourly node capacity statistics are retained, both sides are verified before switching, and 0% samples count toward capacity averages.

### ⚡️ Improvements

- **Component protocol upgrade — upgrade the control plane and all components together**: Registration and heartbeat are unified as v3 and legacy heartbeats are rejected; Compute and Tunnel cross-node streams now carry signed payloads directly, so old and new relay protocols cannot interoperate; the inter-node cache protocol was updated as well. Prepare the installation packages for every component before upgrading. See [Upgrades & maintenance](../deployment/upgrade.md#edge-report-schema-v3).
- Consolidated the automation contract and CLI surface: the original 242 operations were merged into 94 strongly typed operations exposed to both the CLI and MCP, while endpoints returning one-time install commands or secrets stay in the web console; existing automation scripts must be adjusted to the new contract.
- Removed all remaining OpenResty compatibility layers: node status, health message, connection count, and restart flag fields were renamed to `edge_status`, `edge_message`, `edge_connections`, and `restart_edge_requested`, and legacy engine migration paths, old agent update branches, and historical config aliases were retired.
- Removed the retired public direct-connection flags from `openflare-compute`; after upgrading, a legacy systemd unit or start command that still passes them fails to start and must be updated first.
- Improved control-plane and edge memory and query efficiency: heartbeats, config manifests, and IP group pulls reuse the same published site data and encoded results, WAF publication loads referenced IP groups in batches and matches precompiled ranges, edge selects sites and certificates through a host index, and the control plane reuses compiled routes and certificates; batched log writes and score backfills avoid repeated scans and temporary memory.
- Improved periodic computation for SmartDNS and network quality: SmartDNS snapshots and quality prediction reload incrementally by data version and reuse unchanged serialized results, and network quality aggregation now accumulates page by page in a streaming manner and writes only the matrix rows that changed, reducing periodic full database reads, repeated serialization, and duplicate writes on the control plane.
- Improved GeoIP and ASN lookup and sync efficiency: databases are read through memory mapping and a read-only compact routing index is prebuilt during sync; each dataset reloads incrementally when its file changes, and unchanged files skip manifest rewrites, index builds, and snapshot broadcasts.
- Improved mesh and cache efficiency: neighbor topology and link indexes are reused, cache lookups keep only the neighbors to be contacted, cross-node cache reads and writes lower peak memory, and cache invalidations are broadcast to neighbors in batches to avoid stale copies.
- Edge reserves a dedicated queue and disk buffer for WAF audit logs so ordinary access logs are less likely to evict audit records during traffic spikes; Pages cross-node cache reads share a single timeout budget so a backup node cannot extend the origin wait.
- Moved online static dataset downloads to the OpenFlare-Data release mirror and retired the unused `netintel_bgptools_user_agent` configuration item.
- The control plane and tests now share the pure Go SQLite driver, with existing database files, timestamp formats, and backup flows unchanged; the minimum build version for the control plane and CLI is Go 1.27.3, and prebuilt binaries do not require Go.

### 💄 Other

- "System information" now places upgrade history beside the version card at equal height, with versions, release notes, and upgrade times scrollable inside the card.
- The English time filter in the request workbench shows explicit numbers for the 1-hour and 1-day options.
- Improved the documentation site layout for tables and long code blocks, and organized the operation support matrix as a four-column ledger.
- Added a generated third-party license inventory.

## [v4.3.5] - 2026-12-09

### 🛠 Fixes

- Fixed edge WAF false positives and missed detection in large request bodies: adjusted rule scoring and presets to reduce false positives on legitimate plain text, command-line, and binary requests (such as images, audio and video, and archives); compressed request bodies and oversized JSON or XML bodies are now inspected within bounds, and IP, region, user-agent, and human verification checks are retained while the global request allowlist is active.
- Fixed edge HTTP cache and Pages route protection boundaries: responses with error status codes or cache prohibitions are no longer cached incorrectly or purged late; concurrency, rate, bandwidth, and access authentication controls are unified for Pages API proxy routes.
- Fixed edge node cache and interconnection stability issues: insufficient disk cache space utilization, slow clients occupying concurrency quotas, and connections not closing promptly after a node is removed.

### ⚡️ Improvements

- Improved edge security detection and risk identification: introduced multidimensional behavioral risk assessment and policy signature verification, ensuring that request bodies requiring inspection are checked before connecting to the origin and passed through unmodified, with risk assessments and rule descriptions shown in console attack logs and the rule catalog.
- Improved edge cache and node interconnection performance: performance policies can enable distributed node caching, chunked cache responses, and Pages static asset pre-compression negotiation; inter-node relay routing and automatic certificate rotation were optimized.
- Strengthened fault recovery in the control plane and edge nodes: startup waits for the database and cache services, insufficient disk space no longer damages existing site configuration and valid certificates, and offline HTTPS can be enabled with independent credentials.
- Expanded MCP and CLI automation coverage and added support for the InternetData and IP2Location GeoIP providers.
- Improved page hints when Remote Execution is disabled or in demo mode, and execution history now keeps only the 20 most recent cached records.

### 💄 Other

- Switched the license to GNU Affero General Public License v3.0 only (`AGPL-3.0-only`) and updated the related documentation.

## [v4.3.3] - 2026-12-06

### 🛠 Fixes

- **Edge WAF streaming inspection for large request bodies (`edge-v1.2.3`)**: fixed an issue where request bodies larger than 64 KiB (such as long-context AI gateway requests, forms, and file uploads) were rejected with HTTP 413 when attack protection was enabled. The two-stage bounded streaming inspection now checks the first 64 KiB and then streams the remainder up to the route limit, while retaining attack blocking and audit records for chunked and HTTP/2 request bodies.

## [v4.3.2] - 2026-12-05

### ⚡️ Improvements

- **Weak `APP_SESSION_SECRET` rejected in production and migration guidance after the key was already changed**: production mode (`APP_ENV=production`) validates `app.session_secret` / `APP_SESSION_SECRET` at startup and rejects empty values and common placeholders. If a weak secret was used before the upgrade and the configuration has already been changed to a new secret (at least 32 bytes), existing ciphertext in the database cannot be decrypted with the new key. In that case the configuration does not need to be reverted: stop the services, back up the primary database, then temporarily supply the **old secret** with `APP_ENV=development` and run `rotate-credentials --apply` to re-encrypt in a single transaction. Full commands and Docker Compose and binary deployment steps are in [Rotate the Session Secret](../guide/session-secret-rotation.md#4-special-case-weak-placeholder-secret-or-config-already-updated). Existing browser sessions and OAuth CLI or MCP authorizations must sign in or authorize again after migration.
- **Security and permission hardening**: editing an administrator profile keeps the existing password, and resetting a password or removing administrator rights immediately revokes existing personal access tokens; administrator personal access tokens can perform only read operations through MCP; email two-factor verification accepts only one-time codes sent to the account mailbox and limits consecutive failures; OAuth login enables one-time state and PKCE, and disabled accounts cannot establish sessions through external authentication; deleting a user also revokes automation authorization sessions; administrator API input limits and error response redaction were tightened, uploads now validate through temporary-file streaming, bulk downloads build a safe single-level archive, and WAF IP group subscriptions and redirects may connect only to public addresses.
- **Edge runtime and tunnel stability**: edge WAF precompiles node configuration, normalizes domain case in allowlists, and inspects chunked and length-less request bodies (up to 64 KiB); PoW matching and memory cache cleanup performance were improved; SmartDNS rate limits by actual peer; OpenFlared adds source address policy validation for L4 services, atomic key file permissions, streaming request body forwarding, and ingress connection limits.
- **Data consistency and container hardening**: SQLite serializes access through the primary connection; log store switching waits for in-flight batches on every instance before moving to the new database; ClickHouse raw logs and metrics are cleaned automatically by the configured retention days; edge compute publish routes and Pages activation or deletion verify bindings under the same database view or project lock, and drained historical deployments can release artifact space separately; site snapshots are read from the same database view and expired node reports stay in the logs; deleting a tunnel or DNS account validates references inside a transaction and disconnects safely; the Server container runs as a non-privileged user (UID/GID `10001`) with a health check, Compose keeps database and trace receiver ports on the container network by default, and release archives include a SHA-256 checksum file.

### ✨ New Features

- Added the `/readyz` readiness probe and the `/metrics` endpoint, filtered redundant trace sampling for health probe routes, and coordinated graceful shutdown of each service stage in order.
- Added an administrator **Security Audit** page (below **Push Notifications**) for reviewing CLI and MCP operations; automation writes support idempotent retries and result replay, and the CLI prompts users to verify resources when an error leaves the result unknown.

### 🛠 Fixes

- Fixed repeated PoW verification loops on edge nodes when an HTTP/2 request contains multiple Cookie headers or duplicate cookies of the same name, and corrected multi-cookie parsing for site authentication and Service Workers.
- Fixed tunnel attachment activation on SQLite deployments in non-UTC time zones, where node heartbeat and tunnel attachment validation timestamps were not normalized.
- Fixed a PostgreSQL syntax error when running `rotate-credentials`, caused by an unquoted reserved-word column name.

### 💄 Other

- Rebuilt the edge compute application detail page and overview workspace to show live runtime status, one-click copy and direct access for the primary endpoint, four key runtime metrics, the current deployment snapshot, 24-hour execution and failure trends, and a node resource topology filterable by region; unpublished applications show a step-by-step launch checklist, **Deployment target settings** moved to the **Settings** page, and deployment history rows mark the currently active region inline.
- The console detects WAF save conflicts and offers a reload action.

## [v4.3.1] - 2026-12-03

### ✨ New Features

- **SmartDNS branch routing and conditional matching (`dns-v1.1.1`)**: the visual flow supports an independent primary and fallback node pool, maximum answer count, and TTL per branch, with multi-select or exclusion by node, tag, and country, switching to the branch fallback pool when overloaded or when the primary pool has no available node. Condition nodes match region, country, continent, province or state, record type, time window, client IP or CIDR, ASN number, and ASN organization name, and policies can return an empty answer for a query type.
- **One-click wildcard certificate request with a DNS account**: when requesting a TLS certificate, selecting a DNS account searches the domains returned by the provider and requests one certificate for the domain and its wildcard in a single action, naming it after the domain; the primary domain and additional domains can also be entered manually.
- **Edge compute application lifecycle and live logs (`compute-v0.1.1`)**: start, stop, and restart edge compute applications, and view standard output and standard error from each compute node live on the application detail page (the control plane does not retain log content); application settings support renaming, changing target nodes, and deleting an application that is no longer bound to a site.

### ⚡️ Improvements

- **Dashboard real-time push optimization**: overview, request pressure, and rankings now load and update over a single real-time connection, reducing first-paint queries and transfer size, and loaded overview content is preserved when switching the time range or domain.
- **Edge compute list and deployment flow**: the application list supports search, filtering, and sorting with direct access to deployment, metrics, and settings pages; the deployment page shows current targets beside deployment history and supports deploying by region or to specific compute nodes.

### 💄 Other

- **Node tag management interaction**: opening node tag management shows the tag list immediately, with search by name, identifier, or description and filtering by type; color, description, and default weight are expanded only when needed during creation or editing.

## [v4.3.0] - 2026-12-03

### ✨ New Features

- **Edge compute**: added edge compute as an experimental feature; upload a packaged Wasm bundle and deploy it to any compute node.
- **Integrated edge tunnel ingress**: intranet tunnels are now served directly by edge nodes (default `19944/TCP`, adjustable or disabled in node details), formally retiring standalone relays and relay pools.
- **Network topology workspace**: added a **Network topology** observation and diagnostic workspace that shows the observed links, status, and latency between the control plane, edge nodes, and compute instances.
- **Global switch for network quality and intelligence datasets**: added a global switch in OpenFlare system settings (disabled by default); when disabled, the control plane does not load local intelligence databases and pauses quality matrix collection and probing, and SmartDNS falls back to load- and location-based scheduling.

### 🛠 Fixes

- Fixed the root page scrolling together with the sidebar and content area during continuous downward scrolling, which displaced the top bar and sidebar.
- Fixed a new PostgreSQL connection being created for each query when the idle connection limit was unset; the default now keeps up to 16 idle connections to reduce control-plane and database CPU overhead.
- Fixed scheduled latency checks and active network probing not running after an edge node self-update on Linux.
- Fixed a security issue where a standalone SmartDNS instance could reuse an existing instance and obtain access credentials when registering repeatedly with a discovery token; repeated registration is now rejected and only the instance's own credential refresh is allowed.
- Fixed passive network quality collection losing samples during brief database errors, expired quality data not being marked invalid promptly, and multi-point Ping samples exceeding the configured limit.
- Fixed external authentication source cache synchronization across nodes and human verification configuration hot reload missing updates during startup or concurrent changes.
- Fixed edge node HTTP cache lifetime calculation ignoring upstream cache time, cache variants not being purged promptly after a successful write request, and some responses or cache-prohibited requests being cached incorrectly.
- Unified the error response boundary for administrator APIs, fixing cases where database or storage errors were reported as parameter or authentication errors and could expose low-level details.

### ⚡️ Improvements

- **Dashboard and 3D global latency view**: merged the home **Overview** and **Global Latency View** into one dashboard area with a header switch; the global latency view was refined; the 24-hour trend chart style is unified across the home page and node resources.
- **Pages edge distribution and cache upgrade**: Pages deployment package sync is decoupled into a background task, so one project's failure does not affect other sites; edge nodes support on-demand chunk reads, segmented memory and disk caching, nearby inter-node chunk coordination, and automatic prewarming of small objects, and reclaim old extracted files to free disk space.
- **Node management and tag system rebuild**: removed legacy line groups in favor of a unified system based on administrator ownership and regular or regional tags; edge nodes and compute instances share one tag editor; node details are split into Overview, Proxy, Deployment & settings, and Logs, the list action bar restores a direct edit entry, and nodes without an assigned administrator are isolated automatically.
- **SmartDNS tag scheduling (`dns-v1.1.0`)**: scheduling policies can filter nodes by regular or regional tags; primary and fallback selection is restricted to matching nodes; switching filters cleans up legacy line group configuration.
- **Network intelligence memory optimization**: restructured control-plane network intelligence data to significantly lower resident memory and peak memory during hot updates.
- **Node status change notifications**: push notifications add **Node connection status changed** and **Node health status changed** events, so administrators can receive alerts when edge nodes and compute instances come online, go offline, or change health.
- **Background database backup and log store migration**: database backups now export asynchronously in the background, can be downloaded from Data Management at any time, and temporary files are cleaned daily; a **Log store migration** entry in Data Management verifies source and target information, confirms the switch, and shows recent migration results.

### 💄 Other

- Switched the license to Elastic License 2.0.

## [v4.2.0] - 2026-11-28

### ✨ New Features

- **SmartDNS intelligent authoritative resolution and OpenFlare DNS (`dns-v1.0.0`)**: added an intelligent authoritative resolution system and a standalone high-performance authoritative DNS server, `OpenFlare DNS`, with one-click Linux deployment, Docker operation, offline snapshot failover, and a built-in fallback resolver in the control plane. Combined with multi-window network quality monitoring and canary validation, it moves traffic away from a node whose latency rises or packet loss worsens during peak hours and re-validates before switching back after recovery.
- **SmartDNS console and node scheduling attributes**: launched the SmartDNS console with cluster query performance monitoring, delegated domain configuration and public NS delegation verification, standalone authoritative instance management (pre-registration or automatic discovery, isolation, and single or batch remote upgrades to stable or preview), a visual scheduling rule editor on its own page (drag nodes, condition search and multi-select, keyboard deletion), and a scheduling decision simulator with client subnet simulation. Node management also adds global route tags, line groups, bandwidth and concurrent connection limits, and capacity weights.
- **Multi-provider DNS account management**: restructured the sidebar **DNS** group and added unified **DNS Accounts** management with configuration and validation for Cloudflare, Alibaba Cloud DNS, and Tencent Cloud DNSPod credentials, automatic discovery of available domain scopes with manual and daily automatic refresh; pointing groups match the provider by domain, a SmartDNS pointing mode was added, Alibaba Cloud and Tencent Cloud records ignore the Cloudflare proxy option, and SmartDNS delegation can call Cloudflare or Alibaba Cloud DNS directly to sync parent-zone NS records.
- **Network tools and network quality matrix (OpenFlare Edge `edge-v1.1.0`)**: the control plane adds a **Network Tools** group with multi-point Ping and TCPing (extracting host and port from a pasted URL), multi-point traceroute, ASN and IP intelligence lookup (including upstream route topology, node path comparison, and a paginated adjacency list), DNS and client subnet diagnostics, the network quality matrix, quality simulation and prediction, and managed probe target administration; edge nodes gain isolated active probing and access-log latency sampling, and combine periodically synchronized geographic and autonomous-system intelligence to build a multidimensional quality matrix with multi-level latency prediction.
- **Dashboard and access-log latency observation**: the dashboard adds a **Global Latency View (2D)** that shows client network latency distribution by source country with sorting, and **Source country ranking** can switch to **Node load ranking**; access log list and detail views show per-request duration and client network latency.

### 🛠 Fixes

- Fixed the close button display in the tunnel deployment dialog.

### ⚡️ Improvements

- Improved DNS management UI and flows: split pointing groups from synced records, support group and domain search, and confirm before deleting records or rotating access tokens.
- Improved how active node connection counts are sampled and stored, significantly reducing log database write pressure and storage while keeping node monitoring pages compatible.
- Improved dashboard view and ranking switch button styles for a cleaner interface.

## [v4.1.1] - 2026-11-25

### 💥 Changes

- Node remote execution is disabled by default. To issue commands, explicitly enable `enable_webshell` in the Server startup configuration and restart the service.

### ✨ New Features

- When a domain is added, the system automatically selects a valid certificate covering that domain and warns when the selected certificate does not match.

## [v4.1.0] - 2026-11-25

### 💥 Breaking Changes

- **Node performance data upgrade**: node performance monitoring now records fuller host metrics (CPU, GPU, memory, swap, load, temperature, disk, network throughput, process count, connection count, and uptime). Earlier performance history is not retained after the upgrade.
- **Legacy intranet tunnel removed**: the upgrade automatically clears legacy tunnel nodes and related historical data. Recreate relays and tunnels on the new **Intranet tunnels** page and deploy the new client afterwards.

### ✨ New Features

- **Intranet tunnels**: a new tunnel feature with its own management page.
  - Supports relay pools, relays, and tunnels; a tunnel can have multiple connector replicas and forwards L4 (TCP/UDP) and L7 (HTTP/WebSocket) traffic.
  - Relays and tunnels support token rotation and one-click isolation and release, and relays drain smoothly.
  - Edge nodes can dispatch requests directly to a healthy relay on the same host or nearby; private HTTPS origins can skip certificate validation.
  - Allowed and blocked address ranges are validated before connecting, and cloud metadata addresses are blocked by default to prevent private network abuse.
- **Node live logs**: node details add a **Logs** tab that streams edge node runtime logs after connecting; log content is not stored on the control plane.
- **Node list monitoring**: list and card views show node status, version, CPU, memory, disk, throughput, and latency trends, with search and 50 nodes per page. Latency is graded green, orange, or red at 120 ms and 250 ms, and clicking opens latency and packet loss charts.
- **Node latency checks**: scheduled ICMP, TCP, and HTTP probes can be assigned per task or per node, tasks can be reordered by dragging, and new nodes can be enabled automatically.
- **Node remote execution**: issue commands to multiple online nodes in bulk with a timeout and view each node's exit code, output, and execution history in real time.
- **Node detail enhancements**: the overview shows hardware, system, storage, and network information with live and historical load, latency, and packet loss charts; the sidebar **Node management** group now contains **Nodes**, **Latency checks**, and **Remote execution**.
- **CLI and MCP**: added operations and permissions for latency checks and remote execution, node performance metrics return fuller system information, and queries support real-time mode and a range of up to 30 days.

### 🛠 Fixes

- Fixed charts losing line and fill areas on hover after switching a custom appearance theme.
- Fixed custom PoW challenge pages not taking effect on edge nodes and page content being corrupted, and corrected status hints on custom pages.
- Fixed WebSocket connection failures when an edge node uses HTTP/2 for HTTPS origins, and prevented long-lived WebSockets from being idle-closed or interrupted during large transfers.

### ⚡️ Improvements

- Improved node detail layout: the four summaries **Run diagnostics**, **Query window requests**, **Capacity pressure**, and **Source signals** moved to the top of the page, and node identity, version, current configuration, and last heartbeat moved to the top of the **Status and deployment** tab.
- Edge nodes no longer validate origin certificates and hostnames by default, so self-signed or private HTTPS origins work without changes; strict validation can be enabled in the performance policy.

## [v4.0.3] - 2026-11-23

### ✨ New Features

- Attack protection adds an **Essential** protection level and a global request allowlist that permits requests by domain and path combination.
- The Edge update script accepts a `canary` argument to install the latest Edge prerelease in one step.
- Edge node TLS private keys are now used only in process memory; the console records certificate delivery and supports emergency node isolation and certificate emergency handling at startup.

### ⚡️ Improvements

- Adjusted balanced protection rules to reduce false positives on legitimate requests and moved rule group editing to a separate page.

## [v4.0.2] - 2026-11-21

### ✨ New Features

- CLI and MCP can modify site reverse proxy and rate limit settings, bind WAF flows, configure PoW and authentication, manage attack protection rule groups, and query IP groups, and can view one page of node online status, active alerts, and site snapshot sync at a time.
- Scheduled tasks add a **Hide successful task logs** switch that records only executions that ultimately fail; OpenFlare Uptime Kuma sync and OpenFlare WAF IP group sync are enabled by default.

### ⚡️ Improvements

- CLI and MCP can query the current site and recent traffic in one call, merge domain statistics by site, and summarize HTTP errors. Hourly trends can be omitted when viewing traffic metrics alone.
- The CLI and MCP OAuth authorization page groups read and write permissions; details are collapsed by default, expand when the group title is clicked, and each group's authorization switch is independent.

## [v4.0.1] - 2026-11-21

### ✨ New Features

- The documentation site supports GitHub-style admonitions and Mermaid ER diagrams; existing Mermaid code fences render as diagrams directly.
- Added the OpenFlare CLI and built-in MCP for site creation, domain binding, upstream and performance tuning, and access log, performance metric, and node status queries. The MCP tab in system settings configures an HTTP or HTTPS endpoint and provides connection instructions; OAuth grants permissions item by item, and existing personal access tokens also work. If the session secret does not meet requirements, the settings page shows the reason.
- Added a session secret migration command that dry-runs and re-encrypts existing credentials in bulk; the MCP settings page provides migration guidance.

### 🛠 Fixes

- When an HTTPS upstream uses an IP and the origin Host is empty, edge nodes now use the actual request domain for the origin TLS handshake and certificate name validation, so multiple subdomains under a wildcard route can share one origin IP.

### ⚡️ Improvements

- Edge node deployment hides access tokens and command previews by default and reveals them with the eye icon; Docker deployment commands offer stable or development channels and update by pulling the image, removing the existing container, and restarting in that order.
- OpenFlare Edge amd64 and arm64 container images now use Alpine and statically linked binaries, reducing pull size.
- The OpenFlare CLI can use the default connection for read and write operations after login, and `--profile` selects another instance when several are managed.

### 💄 Other

- The documentation home page architecture diagram removes the optional Cloudflare node and highlights the core OpenFlare Edge traffic path.
- The documentation home page feature summary replaces versioned releases with WAF edge security protection.
- The console, browser icons, documentation site, and built-in response pages now use the OpenFlare black-and-white mark, switching to an inverted mark in dark mode.
- The documentation site moved to Fumadocs with Next.js static export and can be hosted directly on Cloudflare Pages.
- The documentation site switches between the user guide, deployment, reference, design, and changelog from the section navigation; the sidebar shows only the current section, and duplicate language entries and article titles were removed.

## [v4.0.0] - 2026-11-20

> [!IMPORTANT]
> The edge proxy moved to OpenFlare Edge, and the OpenResty runtime and its global performance settings were removed. Existing nodes can migrate with their node-specific tokens, keeping node IDs and bindings. See the [upgrade guide](../deployment/upgrade.md).

### ✨ New Features

- OpenFlare Edge supports Linux and Docker deployment. The console can start stable or preview updates; Linux nodes with managed updates can install stable automatically and restore the previous version if the new one fails to start.
- Site, certificate, and security configuration sync to edge nodes after saving. A node that fails to apply keeps its last successfully loaded configuration.
- Node performance policies can be assigned in bulk, with a default policy, capacity tuned to node resources, and a persistent disk cache with a memory hot tier.
- WAF adds OWASP Core Rule Set attack detection with per-category protection, rule search and overrides, and rule group site management. Attack logs show matched rules and request previews with common credentials masked.
- Zone details can clean up domains not bound to a proxy route and their Cloudflare DNS records in one action.

### 🛠 Fixes

- Fixed request structure distribution on node details mixing in traffic from other nodes; status code and domain rankings now count only the selected node.

### ⚡️ Improvements

- Request pressure and rate limit rankings moved to the home dashboard, and the global default rate limit moved to **Security → Global settings**.
- GitHub Releases Latest points to the Server stable release, while Edge uses its own release channel.

### 💄 Other

- Adjusted the node overview layout to group system resources and give request structure distribution and health events their own areas.
