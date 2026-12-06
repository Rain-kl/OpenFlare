OpenFlare Edge uses shared-memory incremental configuration synchronization so route updates apply without restarting proxy processes or dropping connections.

### 1. Add a Custom Upstream Request Header

1. In OpenFlare Console, open **Proxy Routes**.
2. Select **Killercoda Demo Site** to open its route settings, and scroll to **Custom request headers** in the reverse proxy section.
3. Add the following header line (`Key: Value` format) and save:

```text
X-OpenFlare-Demo: hello-openflare
```{{copy}}

> Edge nodes pick up configuration changes over WebSocket push or high-frequency polling within seconds.

---

### 2. Verify Zero-Reload Synchronization

Run the command below to verify that `demo-origin` now receives the injected `X-OpenFlare-Demo` header:

```bash
curl -s -H "Host: demo.example.com" http://127.0.0.1:8080/headers
```{{exec}}

Check the uptime of `openflare-edge` to confirm the container did not restart during configuration rollout:

```bash
docker ps --filter name=openflare-edge --format "table {{.Names}}\t{{.Status}}"
```{{exec}}

Click **Check** at the bottom of this step to complete automated verification.

---

### 3. Further Exploration (Optional)

Feel free to test additional OpenFlare features in this sandbox before your session expires:

- Enable client-side **PoW** challenge or rate limiting under the route's security and WAF settings.
- Create additional upstreams in **Origins** and route policies in **Proxy Routes**.
- Stream edge sync logs with `docker logs openflare-edge`{{exec}}.
