# Upgrades & maintenance

Back up the primary relational database and verify site configuration sync before upgrading components.

## Edge report schema v3

The controller and Edge must use the same report schema. **Stage the entire release before switching.** The new controller rejects older registration and heartbeat requests (HTTP 400). Older clients may log only the status code. The new Edge ignores receipts and update instructions from older responses. A node that can no longer send heartbeats cannot rely on the console to upgrade itself.

1. Inventory all roles, including offline nodes. Stage matching release artifacts and rollback packages on each host or through an independent deployment channel. Do not let an old image rejoin automatically. The `access-log-receipts-v1` capability alone does not establish schema v3.
2. Drain traffic in a maintenance window. While the old stack is still running, drain all unreceipted legacy queues and reconcile uncertain database writes. If any such queue cannot be verified, postpone the upgrade. Stop writers and cleanup jobs. Back up both databases and the private Edge state directory, including `identity.json`, `access-logs.jsonl` and `access-logs.inflight.json` when present. Keep the original node identity, permissions and frozen batch bytes.
3. With old processes stopped, start one new controller to finish migrations and verify the log writer. Start all other roles and Edge nodes from the same release before restoring traffic. Check registration, heartbeat, configuration sync and a test request through to its matching database receipt. HTTP 200 alone is not a receipt. The seven-day receipt window and local buffer limits still apply.
4. On failure, keep traffic drained, stop the new writers and preserve current state. Reconcile writes and receipts before reverting the controller, all Edge nodes and other roles together. Restore a consistent database and spool checkpoint only after accounting for any later writes. Never clear the spool, regenerate batch IDs or revert just one side.

## Upgrading to configuration contract v4 (in-memory TLS keys)

Contract v4 (`tls-memory-keys-v1`) removes TLS private keys from edge disk snapshots:

1. Upgrade Server and all `openflare-edge` nodes together to versions supporting `POST /api/v1/agent/tls/keys`.
2. Migration `202611230002_scrub_config_version_private_keys.sql` automatically strips legacy private keys from stored snapshots and triggers recompilation.
3. During control-plane outages, cold-restarted edge nodes recover HTTP routes immediately from `snapshot.json` and hydrate HTTPS keys into memory automatically once connectivity returns, with no restart needed.

## OpenFlare Server upgrades

### Back up the database

```bash
# PostgreSQL
docker compose exec postgres pg_dump -U openflare openflare > openflare_backup_$(date +%Y%m%d).sql

# SQLite
cp ./openflare-data/openflare.db ./openflare-data/openflare_backup_$(date +%Y%m%d).db
```

### Update the service

```bash
# Docker Compose
docker compose pull && docker compose up -d

# Source build
git fetch --tags && git checkout <TARGET_VERSION_TAG>
make build-embedded && ./bin/openflare-server all
```

On startup, the Server applies pending goose migrations and recompiles site snapshots.

## OpenFlare Edge updates

Console updates require a working heartbeat on the same protocol.

- **Console remote update**: Open **Nodes** > node details and click **Update Edge Node** for a stable or Canary tag, or enable **Auto-update Node** (checks stable tags every 6 hours).
- **Host script update**: Preserves tokens, snapshots, and GeoIP databases, and adds `CAP_NET_RAW` if missing:

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflare-edge.sh | sudo bash
  # Append canary for prereleases, or --version edge-vX.Y.Z to pin
  ```

- **Docker update**: Pull `:latest` (or `:canary`) and recreate the container while keeping the `openflare-edge-data` volume.

## OpenFlare DNS updates

Console updates require a working heartbeat on the same protocol.

- **Console remote update**: Linux systemd hosts with `openflare-dns-update.path` enabled support single or batch updates (with automatic rollback on failed readiness) under **DNS** > **SmartDNS** > **Authoritative Instances**.
- **Host script update**: Preserves `identity.json`, `last-snapshot.bin`, and GeoIP files:

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflare-dns.sh | sudo bash
  # Append canary for prereleases, or --version dns-vX.Y.Z to pin
  ```

- **Docker update**: Pull `:latest` (or `:canary`) and recreate the container keeping the `openflare_dns_data` volume.

## OpenFlared connector updates

Console updates require a working heartbeat on the same protocol.

- **Console remote update**: On non-root Linux systemd hosts, trigger staged updates or enable 6-hour stable checks (`next -> trial -> active`) from Tunnel details under **Tunnels**.
- **Host script update**:

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/update-openflared.sh | sudo bash
  # Append canary for prereleases, or --version tunnel-vX.Y.Z to pin
  ```

- **Docker update**: Pull the latest image and recreate the container with the existing volume and environment variables.

## Rollbacks and troubleshooting

If a component fails to start after an update, inspect service logs:

```bash
sudo journalctl -u openflare-edge -n 100 --no-pager
sudo journalctl -u openflare-dns -n 100 --no-pager
sudo journalctl -u openflared -n 100 --no-pager
```

To roll back across protocol versions, follow the coordinated rollback procedure above. To pin or roll back manually, rerun the component updater with `--version <TAG>`; existing tokens and state directories stay intact.
