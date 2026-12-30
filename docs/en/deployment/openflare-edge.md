# Deploy OpenFlare Edge

OpenFlare Edge (`openflare-edge`) is OpenFlare's edge proxy and security gateway for Linux `amd64`/`arm64` hosts and Docker containers. For the dual-process model, default in-memory TLS keys, optional encrypted offline recovery, configuration sync, and self-update internals, see [OpenFlare Edge Architecture Design](../design/pingora-edge-design.md).

## Prerequisites

- **Control plane reachability**: Outbound HTTPS access from the edge host to OpenFlare Server.
- **Inbound ports**: `80/tcp` and `443/tcp` on Linux hosts; containers listen on `8080` and `8443` internally and map to host ports `80` and `443`.
- **Authentication token** (copy a prefilled install command from **Edge nodes** > **Node List** > node details > **Edge Node Deployment**):
  - **Node token (`node`)**: Bound to a pre-created node in **Edge nodes** > **Node List** (recommended for production).
  - **Discovery token (`discovery`)**: Configured under **System Settings** > **OpenFlare** to auto-register new nodes on startup.

## Select a release channel

Copy the Linux or Docker command from **Edge nodes → Node details → Deployment and settings**. Both default to the controller channel. Changing the deployment version updates both commands. The discovery command under **System settings → OpenFlare** also follows the controller.

| Controller | Linux installer | Docker tag |
| --- | --- | --- |
| Stable | Latest stable by default | `:latest` |
| Canary, other prereleases or `dev` | `sudo bash install-openflare-edge.sh canary` followed by the install arguments | `:canary` |

The examples below use stable releases. For a manual install, choose either `canary` or a pinned tag with `--version edge-vX.Y.Z`.

## Linux host installation

### Installer commands

Install with a dedicated node token (`--token-type node`) to start `openflare-edge.service`:

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-edge.sh -o install-openflare-edge.sh
sudo bash install-openflare-edge.sh \
  --server-url https://control.example.com \
  --token-type node \
  --token '<NODE_TOKEN>'
```

To auto-register with a global discovery token, pass `--token-type discovery`:

```bash
sudo bash install-openflare-edge.sh \
  --server-url https://control.example.com \
  --token-type discovery \
  --token '<DISCOVERY_TOKEN>'
```

From a cloned repository or extracted archive, run `sudo bash scripts/install-openflare-edge.sh ...`.

### Installer options

| Option | Description | Default |
| --- | --- | --- |
| `--server-url URL` | OpenFlare Server URL (required) | None |
| `--token TOKEN` | Node or discovery token (alternative to `--token-file`) | None |
| `--token-file PATH` | Read token from a local file | None |
| `--token-type TYPE` | Token type: `node` or `discovery` | `discovery` |
| `--version TAG` | Specific `edge-v*` release tag (e.g. `edge-v0.1.6`) | Latest stable |
| `--repo OWNER/NAME` | GitHub release repository | `Rain-kl/OpenFlare` |
| `--http-listen ADDR` | HTTP listen address | `[::]:80` with IPv4 fallback |
| `--tls-listen ADDR` | HTTPS/TLS listen address (`none` disables TLS) | `[::]:443` with IPv4 fallback |
| `--http3-listen ADDR` | Optional experimental HTTP/3 UDP listener; requires HTTPS/TCP, may share its port number | Disabled |
| `--http3-advertise-port PORT` | External UDP port announced in `Alt-Svc` when NAT maps the listener | UDP listener port |
| `--install-dir DIR` | Binary installation directory | `/opt/openflare-edge` |
| `--state-dir DIR` | State and snapshot directory | `/var/lib/openflare-edge` |
| `--offline-tls-key-file PATH` | Opt in to sealed offline HTTPS using a separate 32-byte key file | Disabled |
| `--offline-tls-lease-secs SEC` | Offline trust lease (1–604800 seconds), requires key file | `3600` |
| `--no-service` | Install files without creating systemd units | `false` |

### Automatic dual-stack listeners

New Linux installations and upgrades using the legacy wildcard pair on TCP ports 80 and 443 try dual-stack sockets at startup. If either check fails, both listeners stay on IPv4. Review IPv6 firewall rules before upgrading. Legacy service arguments cannot distinguish the old defaults from explicitly configured identical addresses. To keep IPv4 only, pass `--http-listen 0.0.0.0:80 --tls-listen 0.0.0.0:443` to the new installer. Custom addresses, custom ports, disabled TLS and HTTP/3 settings are preserved.

## HTTP/2 timeouts

After TLS negotiates HTTP/2, the client has 60 seconds to send the connection preface, including the first SETTINGS frame. Otherwise Edge closes the connection. When h2c is enabled, protocol detection counts toward the same deadline. The deadline ends once Edge receives the complete preface.

Before upstream proxying begins (WAF body inspection and site-auth login POSTs), an HTTP/2 stream that delivers no non-empty body data for 60 seconds before response headers are sent receives `408`, while other streams continue on the same connection. Proxied HTTP/2 request-body reads remain on Pingora 0.9.1's native session path until upstream read-timeout support lands.

An individual HTTP/2 response write defaults to a 60-second limit; matching site performance rules may override it with `downstream_write_timeout`. A stalled write cancels only its stream. The entire download can take longer than the per-write limit. Local policy responses and Pages files use chunks of at most 16 KiB, each with a fresh deadline. Partial flow-control credit does not reset a pending write. Pages OFPD blocks retain their separate 15-second limit.

## Experimental HTTP/3 ingress (QUIC)

HTTP/3 is disabled by default. To opt in on a test node, pass `--http3-listen 0.0.0.0:443` to `openflare-edge run` or to the Linux installer, alongside an enabled `--tls-listen 0.0.0.0:443`. QUIC negotiates TLS 1.3/ALPN `h3` and uses the existing node-authorized TLS keys. Early data (0-RTT) is disabled; the current Pingora HTTP/1.1/HTTP/2 listeners stay available. The UDP and TCP sockets may share port 443, but the firewall and any container port mapping must explicitly expose **443/udp**. `Alt-Svc` is advertised only when HTTP/3 ingress is enabled.

HTTP/3 is offered only for sites with both HTTPS and HTTP/2 enabled: disabling HTTP/2 for a site also disables HTTP/3 and its Alt-Svc advertisement for that site. QUIC requests enter the **existing Pingora HttpProxy directly through its Custom Session interface**, sharing the same SCEF/WAF, authentication, rate limits, Pages, upstream connector, and cache. There is no separate loopback HTTPS/HTTP/2 relay, extra local TLS handshake or process-shared relay capability. The original client IP comes from the authenticated QUIC peer, not an HTTP forwarding header; untrusted internal identity headers are stripped. Declared HTTP/3 request bodies up to 256 MiB are streamed; undeclared bodies are buffered up to 8 MiB under a shared 32 MiB memory budget (larger undeclared bodies receive `413`). Early successful upstream responses can be held in bounded anonymous temporary storage until the incoming H3 request body, FIN and trailers have been validated; the temporary response spool is limited to 64 MiB per request and four concurrent requests. Extended CONNECT/WebTransport, H3 datagrams and client request trailers are not supported. During graceful shutdown the UDP listener stops accepting new connections, sends GOAWAY on existing HTTP/3 connections and drains in-flight requests for up to eight seconds. Already established QUIC sessions are not guaranteed to survive overlapping SO_REUSEPORT upgrades. Verify public UDP/NAT, extended concurrency and rolling upgrades on an isolated staging node before production enablement.

For Docker, additionally map `-p 443:8443/udp` and set `OPENFLARE_EDGE_HTTP3_LISTEN=0.0.0.0:8443` and `OPENFLARE_EDGE_HTTP3_ADVERTISE_PORT=443`; the default image does not expose UDP 443. Validate with a QUIC-enabled client using `curl --http3-only https://<site-host>/`, as well as an HTTP/2 fallback request.

## Optional offline HTTPS after a cold start

This mode is disabled unless an independent key file is supplied. The key must contain exactly 32 random **binary** bytes; it must not be derived from the node/discovery token or kept inside the Edge state directory. Create one unique key per node, provision it through a separate protected read-only mount, and grant read access only to the Edge service account. For example, on a dedicated Linux host after the unprivileged service account has been created:

```bash
sudo install -d -o openflare -g openflare -m 0750 /etc/openflare-edge
sudo sh -c 'umask 077; openssl rand 32 > /etc/openflare-edge/offline-tls.key'
sudo chown openflare:openflare /etc/openflare-edge/offline-tls.key
sudo chmod 0400 /etc/openflare-edge/offline-tls.key
```

Then use the normal installer with `--offline-tls-key-file /etc/openflare-edge/offline-tls.key --offline-tls-lease-secs 3600`, or add these two arguments to an existing managed Edge service using the operator's approved systemd procedure. The update script retains the systemd ExecStart arguments. Do not copy this credential into the node state volume, the Git repository, environment values or logs.

Authorization expires at the earliest of: its persisted expiration; the last successful authenticated Controller authorization plus the local configured lease; and the active certificate's NotAfter. Restart does not renew the lease. A shorter local lease applies immediately; a longer value requires a fresh authenticated Controller response. After expiry, the Edge rejects new TLS handshakes and HTTPS requests; already active streams are not terminated. TLS session resumption is disabled when sealed offline mode is active.

Quarantine or an explicitly invalid node token revokes cached authorization and removes encrypted bundles when disk writes permit. No offline node can learn about a new remote revocation until it reconnects or its lease expires. Offline key custody, host clock/storage rollback, and durable revocation under read-only/full disk remain operator trust boundaries; a separate monotonic hardware trust source would be needed to guarantee resistance to simultaneous clock and disk rollback. To disable the mode, remove the key file argument and retire the separately provisioned key; the memory-only default remains unchanged.

## Docker container deployment

Run the static container image `ghcr.io/rain-kl/openflare-edge` (`:latest` or `:canary`):

```bash
docker run -d --pull always --name openflare-edge --restart unless-stopped \
  --cap-add=NET_RAW \
  -p 19943:19943/udp -p 19944:19944/tcp \
  -p 80:8080 -p 443:8443 \
  -v openflare-edge-data:/var/lib/openflare-edge \
  -e OPENFLARE_EDGE_SERVER_URL=https://control.example.com \
  -e OPENFLARE_EDGE_TOKEN_TYPE=node \
  -e OPENFLARE_EDGE_TOKEN='<NODE_TOKEN>' \
  ghcr.io/rain-kl/openflare-edge:latest
```

The default entrypoint tries dual-stack TCP sockets on ports 8080 and 8443 and keeps IPv4 on both if either check fails. Setting either listener explicitly disables automatic selection. Recreate existing containers with the updated image and keep the original volume. Adjust the mesh and tunnel ports to match the console command.

IPv6 ingress depends on the host and Docker network. Edge sees the container’s interfaces. If the bridge has no public IPv6 address, SmartDNS cannot automatically publish the host’s IPv6 address. After verifying port forwarding, specify the public IPv6 address in the node editor if needed.

Container options:

- **Keep `--cap-add=NET_RAW`**: Required for the isolated probe worker to run native ICMP ping and traceroute checks.
- **Mounted token file**: Set `OPENFLARE_EDGE_TOKEN_FILE` (default `/run/secrets/openflare-edge-token`, readable by UID `10001`) instead of `OPENFLARE_EDGE_TOKEN`. The two are mutually exclusive.
- **Optional offline TLS**: Mount a separate read-only 32-byte file readable by container UID 10001, and set `OPENFLARE_EDGE_OFFLINE_TLS_KEY_FILE=/run/secrets/openflare-edge-offline-tls` plus optional `OPENFLARE_EDGE_OFFLINE_TLS_LEASE_SECS=3600`. Both values are forwarded to Edge CLI. No additional credential is created by the entrypoint.
- **Listeners and state path**: Override `OPENFLARE_EDGE_HTTP_LISTEN`, `OPENFLARE_EDGE_TLS_LISTEN` (`none` disables TLS), and `OPENFLARE_EDGE_STATE_DIR` (`/var/lib/openflare-edge`) as needed; mount a volume at `/var/lib/openflare-edge` to persist identity and snapshots.

## Verification and uninstallation

Check host or container status:

```bash
# Linux systemd host
/opt/openflare-edge/current --version
sudo systemctl status openflare-edge
sudo journalctl -u openflare-edge -n 50 --no-pager

# Docker container
docker logs -f openflare-edge
```

In the console, confirm the node appears online under **Nodes** > **Node List** with its active configuration version, then bind a policy under **Performance policies**.

Stop and remove the systemd service and binary (append `--remove-state` to also delete state files and GeoIP databases):

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/uninstall-openflare-edge.sh | sudo bash
```

For upgrades and rollbacks, see [Upgrades & maintenance](./upgrade.md).
