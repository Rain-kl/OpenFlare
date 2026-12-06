### 1. Access the Demo Site Through OpenFlare Edge

The initialization script has preconfigured an upstream origin (`Demo Origin` -> `demo-origin:80`), domain bindings, and an active proxy route named **Killercoda Demo Site**, served by `openflare-edge` on port `8080`.

Open the proxied demo site in a new tab:

[Open Edge Proxy Demo Site]({{TRAFFIC_HOST1_8080}})

You can also run `curl` in the terminal to inspect the forwarded `Host` and request headers echoed by the upstream:

```bash
curl -i -H "Host: demo.example.com" http://127.0.0.1:8080/headers
```{{exec}}

---

### 2. Inspect Telemetry and Explore Freely

This environment is yours to experiment with. You can try:

- Opening **Access Logs** and **Dashboard** to inspect status codes, matched proxy routes, latency, and live traffic trends.
- Navigating to **Routes** to edit **Killercoda Demo Site** proxy settings or custom request headers, then re-running the `curl` command above to see live configuration sync take effect.
- Enabling **WAF** rules, **PoW** bot challenges, or rate limiting on the demo site.
- Running `docker logs openflare-edge`{{exec}} in the terminal to inspect Edge sync and runtime logs.
