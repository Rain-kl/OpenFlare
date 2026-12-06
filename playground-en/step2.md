### 1. Send Traffic Through OpenFlare Edge

The initialization script has preconfigured an upstream origin (`Demo Origin` -> `demo-origin:80`), domain bindings, and an active proxy route named **Killercoda Demo Site**, served by `openflare-edge` on port `8080`.

Open the proxied demo site in a new tab:

[Open Edge Proxy Demo Site]({{TRAFFIC_HOST1_8080}})

You can also inspect how `openflare-edge` forwards headers to the upstream by running `curl` directly in the terminal:

```bash
curl -i -H "Host: demo.example.com" http://127.0.0.1:8080/headers
```{{exec}}

---

### 2. Observe Live Logs and Metrics

After refreshing the demo page or running `curl` a few times, switch back to OpenFlare Console:

- Open **Access Logs** to inspect status codes, matched proxy routes, and upstream latency.
- Open **Dashboard** to see updated request counters and trends.
