### 1. Verify Running Containers

Click the command below to check that `openflare-server`, `openflare-edge`, `openflare-demo-origin`, and `valkey` are all running:

```bash
docker compose -f /root/openflare-demo/docker-compose.yaml --profile edge ps
```{{exec}}

> Setup logs are written to `/tmp/openflare-init.log`. You can inspect them at any time with `cat /tmp/openflare-init.log`{{exec}}.

---

### 2. Sign In to OpenFlare Console

Open the control plane URL dedicated to this sandbox in a new browser tab:

[Open OpenFlare Console]({{TRAFFIC_HOST1_3000}})

Sign in using the default administrator credentials:

- **Username**: `admin`
- **Password**: `12345678`

---

### 3. Inspect Cluster Telemetry

After signing in, open the left navigation bar and explore:

1. **Dashboard**: Displays warm-up traffic metrics and overall cluster health.
2. **Edge nodes**: Shows `killercoda-edge-01` already connected and healthy, along with host metrics, active configuration version, and apply history.
