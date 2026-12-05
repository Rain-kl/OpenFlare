# Private network tunnels

`openflared` connectors dial Edge nodes in the tunnel's region and forward HTTP, WebSocket, TCP, and UDP requests to private services.

## 1. Check Edge ingress

Open **Nodes → Edge details → Tunnels** and check the listener, local port, and verified connections. Edge accepts Noise sessions on `19944/TCP` by default. The user's primary region includes all eligible Edge nodes, and other regions select nodes by region tag.

The chosen Noise port must be available on the Edge node. For services already exposed through a standalone relay, follow the [migration guide](../deployment/relay.md).

## 2. Create a tunnel and start a connector

1. Create a tunnel under **Tunnels**, choose its region and connection count, and set the origin CIDR policy.
2. Copy the `oftok1_` token and follow [Deploy OpenFlared](../deployment/openflared.md) to start a connector that supports `tunnel-ingress-v1`.
3. In the tunnel details, confirm the connector is online. Check the eligible Edge nodes and the verified primary and standby connections.

## 3. Publish a service

- For **HTTP and WebSocket**, select **Tunnel** as the site's origin mode, choose the tunnel, and enter the private origin URL.
- For **TCP and UDP**, add an L4 service in the tunnel details. Choose the protocol, ingress Edge, listening port, and private target address. Connect to the public Edge address and listening port.

Use **Network Topology** to inspect verified connections and their observed latency. If a connector remains offline, check outbound connectivity to the control plane and the Edge Noise port. An HTTP 403 can indicate a blocked origin CIDR. An HTTP 502 can indicate an unreachable origin or a failed origin TLS check.
