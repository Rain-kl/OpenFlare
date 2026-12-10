# Tunnel & Intranet Penetration Design

A logical tunnel belongs to its owner's primary region or to one sub-region. The primary region covers every enabled Edge node that actually listens for that user, while a sub-region filters by region tag. Connectors open Noise sessions outbound, and site entry nodes reach the ingress node through the same user's Edge Mesh. For migrating a standalone relay deployment, see [Migrate standalone tunnel relays](../deployment/relay.md).

## How requests reach a private service

```mermaid
flowchart LR
    Browser[Site visitor] -->|HTTPS or WebSocket| Entry[Site entry Edge]
    Entry -->|Same-user QUIC Mesh| Ingress[Ingress Edge]
    L4[TCP or UDP client] -->|Service port| Ingress
    Connector[openflared connector] -->|Single TCP Noise port| Ingress
    Connector --> Origin[Private target]
    Server[OpenFlare Server] -.->|Ingress config and routes| Entry
    Server -.->|Region candidates and attachment leases| Connector
```

When entry and ingress are the same Edge node, the connector is reached through that node's local forwarding address. Otherwise the site entry finds an authorized path to the ingress Edge in the Mesh. A public TCP/UDP service keeps its own service port on the assigned ingress Edge, while the connector still carries every transport over one Noise port. `openflared` validates the private target against the CIDR policy; a rejected target returns `403` for HTTP and is never connected for TCP/UDP.

## Control-plane configuration and connection selection

| Table | Responsibility |
| --- | --- |
| `of_tunnels` | Logical tunnel, owner and region, token, connection count, and target address policy. |
| `of_tunnel_connectors` | Connector identity, version, heartbeat, and online lease. |
| `of_tunnel_attachments` | Connector attachment to an ingress Edge, primary-link marker, and verification state. |
| `of_tunnel_services` | Listening node, listen port, and private target for TCP/UDP services. |

1. The connector uses its existing tunnel token to fetch candidate Edge nodes, site routes, and service configuration. The control plane filters candidates by region and listening state.
2. The connector keeps `n` stable sessions and probes one candidate with a short Noise handshake each round. A node that carries an explicit TCP/UDP service stays within the attachment scope.
3. The primary link compares verified paths every 60 seconds. It switches only when a backup is materially better, and moves immediately to a verified backup when the primary fails.
4. The ingress Edge checks local attachments and reports verification results with its heartbeat. The control plane only publishes valid attachments to site entries. A site entry prefers the local node; remaining candidates are ordered by primary-link state and observed latency.

The node module exposes online listening nodes and their region membership, the tunnel module derives routes from the same user's valid leases, and the publication module produces the `tunnel-routing.v1` snapshot that Edge nodes pull. A site-binding change bumps the revision of the affected tunnels and notifies connectors. A TCP/UDP service change also wakes Edge nodes to pull ingress configuration.

Sub-regions of the same user share the Mesh, but forwarding still requires a currently usable path. The current Mesh topology allows at most four stable neighbors per Edge and at most three hops per route. The region candidate list describes which nodes a connector may choose; Mesh link state determines which ingress nodes an entry can actually reach.

## Updates and troubleshooting

Connectors keep syncing configuration over heartbeats and WebSockets and update on the `tunnel-v*` release train. Disconnecting an ingress node requires existing TCP or WebSocket connections to reconnect. Other entries can accept new requests from attachments that remain valid. For management entry points, token rotation, and verification steps, see [Private network tunnels](../guide/tunnel-usage.md).
