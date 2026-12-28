# Unreleased Upgrade Notes (`unrelease`)

## Migrating from embedded SmartDNS to standalone `openflare-dns`

Versions after `v4.4.2` remove the embedded Go DNS engine, managed subprocess startup logic, and `smartdns.*` / `SMARTDNS_*` startup configuration from `openflare-server`. The controller no longer listens on port `53`. The database system setting `smartdns_enabled` (default `true`) only toggles the SmartDNS feature and is separate from the removed `SMARTDNS_ENABLED` environment variable.

If you currently rely on embedded SmartDNS, migrate in this order:

1. Deploy a standalone `openflare-dns` instance by following [Deploy OpenFlare DNS](../../deployment/openflare-dns.md), register it with the controller, and confirm it shows **Online** under **DNS** > **SmartDNS** > **Instances**. When connecting to an HTTPS controller, use a release that includes the Rustls provider fix (such as `dns-v1.2.2-canary.334` or later, or the corresponding stable release) and verify that the logs print `connected SmartDNS control WebSocket`.
2. Move host `53/udp` and `53/tcp` port mappings from the controller container to `openflare-dns`. If the authoritative IP changes, update the parent-zone `A`/`AAAA` records referenced by the delegated `NS` hosts.
3. Upgrade the controller, remove obsolete `SMARTDNS_*` / `smartdns.*` entries from `.env` or `config.yaml`, and delete legacy `embedded (retired)` rows from the instances list.
4. Verify authoritative answers with `dig @<SMARTDNS_IP> <DELEGATION_DOMAIN> NS` and `dig @<SMARTDNS_IP> <HOST>.<DELEGATION_DOMAIN> A`.
