# Migrate standalone tunnel relays

The control plane retires standalone relays, relay pools, and the public relay gateway. Upgrades keep tunnels, tokens, connector IDs, site bindings, and TCP or UDP services already assigned to an Edge node. Services assigned only to a legacy relay are removed.

1. Back up the primary database. For any legacy TCP or UDP service you plan to recreate, record its public address, listening port, and private target.
2. Upgrade the control plane. When one active non-system administrator exists, unowned tunnels are assigned to that administrator. Existing regions are preserved. In installations with multiple administrators, assign each unowned tunnel before attaching it.
3. Upgrade the ingress nodes to a version of `openflare-edge` with tunnel support. Open **Nodes → Edge details → Tunnels** and confirm the listening port. The default Noise port is `19944/TCP`. Connectors must be able to reach it.
4. Upgrade [OpenFlared](./openflared.md) to a version that supports `tunnel-ingress-v1`. Reuse the connector token and state directory. Sites that use a tunnel resume once the upgraded connector attaches to an Edge node.
5. Recreate each legacy TCP or UDP service on the chosen Edge. Move its old public address to the Edge or forward that address to the Edge.

In the tunnel details, confirm a verified Edge attachment. Test HTTP and WebSocket traffic on the original domain and each TCP or UDP service on its actual public address and port. Then stop the standalone `openflare-relay` service.

Restoring standalone relay service requires the pre-upgrade database backup and the former service configuration.
