# Deploy OpenFlare Compute

`openflare-compute` claims deployments from the control plane and runs WASI HTTP applications in Wasmtime. Open **Compute → Instances → Add instance**, then set the instance name and tags. The instance's **Deployment & settings** tab provides the install command and instance credentials.

Same-host invocations prefer the Unix socket. A Compute node on another host automatically discovers an Edge node where the same user has enabled tunnel ingress and opens a Noise session to it. Requests from other Edge nodes reach the verified ingress Edge over the Mesh.

Compute exposes no public direct listener. If an existing instance's systemd unit or start command still passes `--direct-listen`, `--direct-url`, `--tls-cert`, or `--tls-key`, those flags are rejected after the upgrade and the service fails to start, so remove them first. Enable the ingress port under **Nodes → Edge details → Tunnels**, upgrade the instance, and confirm it can be called through an Edge before upgrading the control plane; upgrading the control plane clears legacy public endpoint configuration and standalone relay records.

When a backup path exists, the entry confirms that the target Edge accepts the stream before sending the request, so it can switch if ingress fails. With a single path, the entry sends authorization and the request on the same QUIC stream. The target Edge verifies the authorization, connects the socket, and hands over the request. If the connection drops after the entry sends the request, that forwarding attempt ends and the caller decides how to proceed.

## Linux host installation

The installer supports Debian 12, Ubuntu 24.04, and amd64 or arm64 Linux hosts with a compatible glibc. The host must run systemd and provide `curl`, `tar`, `flock`, `sha256sum`, `awk`, `sed`, and `sort`. Canary and stable selection reads the GitHub Release API directly, so no JSON tooling is required.

In the instance's **Deployment & settings** tab, choose a release and click **Copy script**, then run the copied one-line command on the target host. The first install uses the control-plane URL and instance token provided by the console. An installed host updates to the selected release, restarts the service, and keeps its existing configuration.

The installer enables the same-host invocation socket at `/run/openflare-compute/function.sock` by default. Edge and Compute on the same host run as the Linux account `openflare`. The installer selects the stable channel by default; executor arguments go after `--`. Add `canary` before `--` to install Canary.

```bash
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh |
  sudo bash -s -- --server-url https://control.example.com \
    --token-file ./compute-node.token
```

The script installs and enables `openflare-compute.service`. The node token is stored at `/etc/openflare-compute/node.token` and the executor at `/opt/openflare-compute/openflare-compute`. Check the service with `systemctl status openflare-compute`, then confirm in the console that the node is online and reporting resources.

## Updates and rollbacks

```bash
# Update to the highest stable release
curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh |
  sudo bash -s -- --update

# Switch to the latest Canary
sudo /opt/openflare-compute/install-openflare-compute.sh --update canary

# Switch to a specific release
sudo /opt/openflare-compute/install-openflare-compute.sh --update --version compute-v0.1.0
```

The script verifies the archive and binary version, then rewrites the main unit from the install template while preserving start arguments, systemd drop-ins, and the node token. If the new process fails to start or the control socket does not become ready, the script restores the previous binary and unit before starting the service. After a restart, Compute claims its deployments from the control plane again.

## Docker deployment

The `ghcr.io/rain-kl/openflare-compute` image provides `latest`, `canary`, and `compute-v*` tags. First make sure UID `10001` inside the container can read `node.token` in `./compute-config`.

```yaml
services:
  compute:
    image: ghcr.io/rain-kl/openflare-compute:${COMPUTE_TAG:-latest}
    restart: unless-stopped
    volumes:
      - ./compute-config:/etc/openflare-compute:ro
    command:
      - --server-url
      - https://control.example.com
      - --token-file
      - /etc/openflare-compute/node.token
      - --control-socket
      - /run/openflare-compute/control.sock
```

Run `docker compose up -d`. To update, run `docker compose pull compute && docker compose up -d compute` in the same directory. Set `COMPUTE_TAG=canary` or a `compute-v*` tag in the Compose `.env` to switch releases.

## Deploy an application

1. Open **Compute → Applications**, open the application, and click **Import package** in the page header. Choose **Import and choose deployment target** to configure a target immediately, or **Import only** to keep the package in the version list.
2. Select an execution region, then choose every execution node in that region or tick specific nodes, and click **Deploy**. An existing package can also be deployed from its row in **Deployment history**.
3. **Deployments** lists package history, the active regions, and the number of serving instances, with a deploy action on each row. **Overview** shows the version each instance actually serves, by region. **Current deployment targets** on the **Settings** page manages the node scope of each configured region. Choose an execution region when binding a site on the **Domains** page.

An instance downloads, verifies, and loads its assigned target on its own. Instances that load successfully start receiving new requests for that version; instances that fail or are still syncing keep serving the previous version, and calls already issued for the old version can drain before their short-lived authorization expires. If the first deployment region has no ready instance yet, the site returns `503` until the first instance finishes loading.

**Settings** changes the application name and the execution nodes of each configured region. When switching to specific nodes, only the selected nodes receive new requests, and instances removed from the target drain calls already issued. A selected node that comes back online syncs automatically.

**Settings** can permanently delete the application, its deployment history, and its packages. If a site is already bound, open that site from the **Domains** page and change its origin settings first.

The application header can stop, start, or restart the whole application. Stopping withdraws service routes from every region while keeping deployment versions, target nodes, and domain bindings. Targets can be adjusted while stopped, and **Start application** loads the current targets. Restarting makes target nodes reload their versions and may briefly return `503`. Compute nodes apply the operation on their next sync.

On the application's **Runtime logs** page, click **Start streaming** and then request the application domain to see the `stdout` and `stderr` the application writes in Wasmtime. Each record carries the compute node, deployment version, and timestamp; the control plane only relays it live. The executor uses a bounded memory buffer, so output may be dropped under load. To inspect the startup or connection logs of a shared Docker executor, run `docker compose logs -f compute` on the deployment host.

Application runtime logs require an upgraded executor and its management agent. A standalone Compute deployment only needs `openflare-compute`; an executor managed by an Edge also needs `openflare-edge`.

When a replaced package is no longer referenced by any region or draining instance, the control plane reclaims the package file during system cleanup while keeping deployment history and digests. Upload the package again to deploy a reclaimed version.

After upgrading the Edge nodes that host a Compute site to a release with region-aware rolling routing, sub-regions and zero-blocking switches become available. Older Edge nodes keep receiving routes from instances that already switched in the primary region (`region_id = 0`). Existing Compute connection settings are unchanged.

## Release process

| Trigger | Output |
| --- | --- |
| A Compute-related PR or a push to `main` | Linux build and existing Rust tests |
| A push to the `canary` branch that includes Compute, shared dependency, or release script changes | GitHub prerelease `compute-vX.Y.Z-canary.N`; image updates `:canary` |
| A push of `compute-vX.Y.Z` | GitHub stable release; image updates `:latest` |
| A manual release run on `main` or `canary` | Empty input produces a Canary; an existing `compute-v*` tag rebuilds that release |

Both architectures build installer archives; the image uses the same binary. A Compute release does not replace the repository's Server Latest Release. The stable tag determines the version of the binary, archive, and image, so no Cargo version bump is required. The first Canary is based on the initial version in `components/compute/Cargo.toml`; later ones increment the patch number from the highest stable tag reachable from the current commit.

After the first image release, set the `openflare-compute` package to Public in GitHub Packages so public nodes can pull it anonymously.
