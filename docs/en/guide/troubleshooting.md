# Troubleshooting

Diagnose common control-plane, `openflare-edge`, TLS, caching, analytics, and tunnel connectivity issues.

## Quick Symptom Lookup

| Symptom | First Check |
| :--- | :--- |
| Node remains offline | Control-plane reachability, active token, outbound firewall rules, and `/var/lib/openflare-edge/identity.json` |
| Route edits fail to reach edge | Server logs, reverse-proxy WebSocket pass-through, and polling sync interval |
| HTTP `502` / `504` | Connectivity from edge to origin, forwarded `Host` header, origin scheme, and timeouts |
| TLS handshake error or browser warning | Route certificate binding, ACME validation path reachability, and origin TLS verify mode |
| Edge cache never hits | Origin `Cache-Control: no-store` or `Set-Cookie` headers, plus route cache rules |
| Access analytics empty | Clock sync (`NTP`) between Server and Edge, edge spool shipping, and logstore DB health |
| Redirect loop (`ERR_TOO_MANY_REDIRECTS`) | Conflicting HTTPS redirects between Edge and origin |

## Node Registration Failures & Offline Nodes

1. Verify control-plane reachability from the edge host: `curl -I https://your-openflare-server.com/api/v1/health`.
2. Inspect `/var/lib/openflare-edge/bootstrap-token`, `identity.json`, and `ready.json`, then check node logs via [Deploy OpenFlare Edge](../deployment/openflare-edge.md).
3. For discovery-token enrollment, confirm outbound network access and clean heartbeats in systemd/container logs.

## Config Changes Do Not Propagate

- Control-plane pushes run over `/api/v1/agent/ws`; any reverse proxy in front of Server must forward WebSocket `Upgrade` and `Connection` headers.
- Compare `current_version` against target version in **Nodes** or check `config_sync: synced` via `openflare node list --include-health`.

## Origin `502` / `504` or Redirect Loops

- **TLS & redirects**: Disable strict origin verification (or supply a CA) for self-signed origins, and ensure only one layer (Edge or origin) forces HTTPS redirects.
- **Host & timeouts**: Forward the expected `Host` header when origins enforce virtual hosting; tune read timeouts and connection reuse in [Performance Policies](./performance-policies.md).

## Edge cache hit rate anomalies

- **Low or zero hits**: Confirm route **Edge Cache** is enabled; origins sending `Cache-Control: private`, `no-store`, or `Set-Cookie` bypass caching by default.
- **Premature eviction or cache poisoning**: Review cache TTLs, query-string normalization toggles, and path exclusions on dynamic endpoints.

## Access analytics empty

- Ensure NTP clock synchronization across Server and Edge; `openflare-edge` buffers logs in a local disk spool during outages and replays them on recovery (see [OpenFlare Edge Architecture Design](../design/pingora-edge-design.md#53-access-log-buffering-and-spooling)).
- Confirm the active logstore database (ClickHouse, PostgreSQL, or SQLite) is healthy and accepting writes.

## Admin Password Reset & Login Issues

- **Reset admin password** interactively on the Server host or container:

```sh
./bin/openflare-server reset-passwd
# Docker Compose:
docker compose exec openflare openflare-server reset-passwd
```

- **Auth / PoW challenge failures**: Check the toggles and challenge parameters under **System Settings** > **Security** > **CAPTCHA configuration**; replicas must share the same `app.session_secret`, otherwise issued sessions and PoW tokens fail to verify against each other.
- **Upload failures**: General uploads are capped at `32 MiB` per file, and Pages archives additionally follow `pages_max_package_size_mb` under **System Settings** > **OpenFlare**. Also check storage quotas and directory permissions.

## Valkey persistence modes and disk pressure

The upstream standard and development Compose stacks default to `OPENFLARE_VALKEY_MODE=AOF`. This preserves the existing Valkey 8 AOF data volume and requires no configuration change. Readiness now checks `aof_last_write_status:ok` in addition to `PING`; Docker logs for that service rotate after three 10 MiB files. This is not a host-wide disk quota.

For isolated tests or an operator-authorized **disposable** broker, the optional mode is:

```dotenv
OPENFLARE_VALKEY_MODE=MEMORY
# Default: 2048 MiB; change as needed, or explicitly set 0 for no cap.
# OPENFLARE_VALKEY_MAXMEMORY_MIB=4096
```

Selecting `MEMORY` explicitly is sufficient; no additional acknowledgement variable is required. This runs `valkey-server --appendonly no --save ""` with a unique, empty directory under `/dev/shm` with `maxmemory=2048mb` by default and `maxmemory-policy=noeviction`. A configurable positive limit can be set between 64 and 65536 MiB; when reached, writes fail rather than evicting queue keys. Setting `OPENFLARE_VALKEY_MAXMEMORY_MIB=0` explicitly removes Valkey's RAM cap and may cause container or host OOM. No AOF/RDB persistence is written or loaded in this mode. The old `/data` volume is kept intact for operator-controlled recovery, but it is **not part of the active dataset**. The mode still has RAM pressure, Docker logs and other services' disk I/O; it does not make the entire host diskless.

**Do not enable memory mode on a live OpenFlare Control Plane unless queued and in-flight job loss is explicitly accepted.** Valkey holds Asynq worker and scheduler queues, OAuth state and transient sessions as well as caches. Restarting a memory-only instance permanently loses that state. SQL task execution rows do not automatically reconstruct every lost task or guarantee exactly-once external side effects. Broker-rollback protection for Cap requires a Control Plane release with the SQL-backed Cap token store and its database migration; verify the deployed revision before relying on it.

**Switching back to AOF is not a safe one-line rollback:** the retained AOF may contain a stale queue image, including tasks already completed while the volatile instance ran. Freeze consumers, back up and reconcile durable task/external state, and start with a separately initialized persistent dataset rather than blindly reloading the old volume. The optional AOF recovery wrapper refuses a MEMORY mode setting; never combine this mode with the optional `docker-compose.recovery.yaml` quarantine wrapper. For production-grade diskless cache without losing jobs, separate the disposable cache Valkey from the durable queue broker (or migrate queue execution to a transactional outbox); only the cache instance should use this mode.

The fixture `python3 -m unittest -v tests/recovery/test_valkey_storage_modes.py` validates the launcher arguments, the default 2048 MiB limit, configurable and unlimited overrides, healthcheck and Compose wiring. A separate disposable native Valkey 8.0.11 plus real Asynq restart suite is available in `tests/recovery/test_valkey_native_modes.py`; it verifies both modes and demonstrates stale AOF reactivation. Official Valkey-container integration, AOF corruption recovery and full consumer acceptance are still required before operational cutover.

## Redis / Valkey recovery

During startup, the Control Plane waits up to 90 seconds for PostgreSQL (including configured replicas), then up to 90 seconds for Redis when enabled. Each readiness probe is bounded. The API and task consumers start only after dependency readiness and the existing migration/bootstrap steps complete. If the startup deadline expires, the process exits with an error so the service manager can apply its restart policy. Check connectivity, configuration and available disk space if startup fails. An ordinary disconnect does not trigger task reconciliation. Cap challenge and redeem-token records are stored in the primary relational database and consumed atomically. Redis loss or restoration does not resurrect consumed records. After upgrading from the old broker-backed Cap implementation, clients must obtain a fresh challenge; outstanding broker-backed tokens are deliberately not imported. Restoring the relational database to an earlier point is a separate recovery scenario and requires invalidating previously issued Cap state.

The optional `docker-compose.recovery.yaml` overlay is intended only for a dedicated, rebuildable Valkey DB 0 (the default private container network without a broker password) and a single fused `all` Control Plane. Do not use it with shared Redis, Cluster, Sentinel, or split API / Worker / Scheduler deployments. The overlay explicitly starts `all --recover-valkey`; ordinary server roles do not read or act on recovery markers. The default Compose configuration does not enable this overlay. Back up the data, verify disk headroom, and explicitly accept the possible loss of cache, session and queue data before opting in.

On cold start, the wrapper waits for disk headroom. Once running, it leaves Valkey alive during low disk space, reporting unhealthy status rather than terminating a broker with potentially unflushed acknowledged writes. It quarantines only files with clear format, signature or checksum errors (not ambiguous short reads) and publishes a replacement only after reloading the AOF and verifying the exact recovery marker. Unclassified failures do not authorize automatic removal. When a recovery marker is present, the Control Plane stops and reconciles unfinished database task records on its next startup. Missing tasks are marked failed and non-retryable, because their external effects may already have occurred. Review retained quarantine files and backups before manually cleaning them up.

This is not a host-wide disk quota or an exactly-once execution guarantee.
