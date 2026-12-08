# WAF Protection

Build request inspection graphs, tune attack rule sets, configure global allowlists, and bind WAF policies to proxy routes.

## Core Concepts

| Component | Purpose |
| :--- | :--- |
| WAF Flow | Visual DAG mapping incoming requests through conditions, rule sets, and actions |
| Attack Protection | Managed OWASP CRS 4.30 rule sets (15 request categories, anomaly scoring threshold `5`) with `off` / `observe` / `essential` / `balanced` / `strict` tiers and per-rule overrides |
| Attack Logs | Searchable hit records by route, action, anomaly score, client IP, and rule ID for tuning false positives |
| Global Allowlist | Exempts trusted IP groups, domains, or paths (including anchored RE2 regex) from attack protection while keeping IP, Geo, UA, and PoW checks enforced |

## 1. Create a WAF Flow

Open **Security** > **WAF** > **Create Rule**, wire the required nodes, and save:

| Node Type | Purpose |
| :--- | :--- |
| Condition nodes | Branch by IP group, region, network group, or HTTP attributes (`Path`, `Header`, `Method`, `User-Agent`) |
| Attack Protection node | Evaluates an assigned Attack Protection rule set against the request |
| Rate Limit / Action nodes | Apply rate limits, allow traffic, block requests, or serve a custom response page |

![Visual WAF rule flow graph editor](../../assets/images/waf-rule-graph.png)

> WAF-flow PoW nodes are retained for legacy graphs only; configure new protections using route-level [PoW Challenge Protection](./pow-usage.md). For dynamic IP filtering expressions, see [Auto IP Group Rule Syntax](./waf-ip-group-expr.md).

## 2. Tune Attack Rule Sets

1. Open **Security** > **Attack Protection** and pick a preset (Strict / Balanced / Essential) or create a custom group spanning 15 OWASP CRS categories.
2. Place uncertain categories or individual rules in `observe` mode (logged for auditing, 0 blocking anomaly points) before enabling blocking tiers (`essential` / `balanced` / `strict`; non-observe hits accumulate CRS anomaly points with threshold `5`).
3. Disable noisy individual rules (such as `942100`) via rule overrides instead of disabling the entire group.

![Attack protection rule group editor](../../assets/images/attack-protection-group.png)

See [WAF Orchestration Rule Design](../design/waf-orchestration-design.md) for rule engine and CRS level details.

## 3. Configure the Global Allowlist

Under **WAF Protection** > **Global Allowlist**, allowlist internal callbacks, health probes, or webhook paths by IP group, domain, or path pattern (exact, prefix, suffix, or whole-path anchored RE2 regex). Matched requests bypass Attack Protection (`attack_protection`) nodes and request-body attack parsing while keeping IP, Geo, UA, and PoW rules enforced; paths containing traversal indicators (`.`, `..`, backslashes, or null bytes, including percent-encoded forms) never match.

## 4. Bind to Routes & Verify

1. Attach one or more WAF flows to a site under **Proxy Routes** (or designate a default flow for new routes).
2. Send a test request and check **WAF Protection** > **Logs** to verify route matching, action, and rule IDs.
