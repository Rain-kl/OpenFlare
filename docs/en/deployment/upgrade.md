# Upgrades & maintenance

This guide covers the general upgrade, update, and rollback workflow for OpenFlare Server and its components. Before upgrading across breaking changes or protocol revisions, review the matching version notes under [Changelog](../changelog/index.md) (unreleased changes live in `unrelease`).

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

To roll back across protocol or breaking versions, review the matching version notes in the [Changelog](../changelog/index.md). To pin or roll back manually, rerun the component updater with `--version <TAG>`; existing tokens and state directories stay intact.
