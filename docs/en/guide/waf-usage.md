# WAF Protection

Build request inspection graphs, tune attack rule sets, configure global allowlists, and bind WAF policies to proxy routes.

## Core Concepts

| Component | Purpose |
| :--- | :--- |
| WAF Flow | Visual DAG mapping incoming requests through conditions, rule sets, and actions |
| Attack Protection | Managed OWASP CRS 4.30 rule sets (17 request categories, SCEF v2.1 layered evidence scoring with a default block boundary of `70`) with `off` / `observe` / `essential` / `balanced` / `strict` tiers and per-rule overrides |
| Attack Logs | Filterable hit records by edge node, host, client IP, action, and time range, with risk scores, matched rule IDs, and request previews in record details for tuning false positives |
| Global Allowlist | Exempts trusted domains and paths from attack protection while other checks stay enforced; see [Configure the Global Allowlist](#3-configure-the-global-allowlist) |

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

1. Open **Security** > **Attack Protection** and pick a preset (Strict / Balanced / Essential) or create a custom group spanning 17 OWASP CRS categories.
2. Place uncertain categories or individual rules in `observe` mode (logged for auditing only) before enabling blocking tiers (`essential` / `balanced` / `strict`; evidence is deduplicated by semantic group and aggregated with a default block boundary of `70`).
3. Disable noisy individual rules (such as `942100`) via rule overrides instead of disabling the entire group.

Request inspection uses a `64 KiB` bounded window; larger bodies continue streaming upstream after the leading portion is checked and no longer return HTTP 413. For the exact handling of compressed bodies, binary media types, and signed policy snapshots, see [WAF Orchestration Rule Design](../design/waf-orchestration-design.md#1-security-boundaries-and-evaluation-order).

![Attack protection rule group editor](../../assets/images/attack-protection-group.png)

## 3. Configure the Global Allowlist

Under **WAF Protection** > **Global Allowlist**, allowlist internal callbacks, health probes, or webhook paths by domain and path pattern (exact, prefix, suffix, or whole-path anchored RE2 regex). Matched requests bypass Attack Protection (`attack_protection`) nodes and request-body attack parsing while keeping IP, Geo, UA, and PoW rules enforced; paths containing traversal indicators (`.`, `..`, backslashes, or null bytes, including percent-encoded forms) never match.

## 4. Bind to Routes & Verify

1. Attach one or more WAF flows to a site under **Proxy Routes** (or designate a default flow for new routes).
2. Send a test request and check **WAF Protection** > **Logs** to verify route matching, action, and rule IDs.
