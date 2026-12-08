# WAF Orchestration Rule Design

OpenFlare WAF uses a visual directed acyclic graph (DAG) to compose request filtering policies. The control plane validates and compiles rule graphs into runtime topologies, while `openflare-edge` executes request matching, `zentinel-modsec` OWASP CRS attack inspection, and PoW challenges in memory—independently refreshing IP groups over `config_sync v1`.

---

## 1. Security Boundaries and Evaluation Order

Before entering rate limiting, caching, upstream proxying, or static Pages delivery, `openflare-edge` evaluates security controls in deterministic order:

1. **Internal PoW static and verification endpoints**: Requests to `/.within.website/x/cmd/anubis/{static,api}/...` on PoW-enabled or WAF-PoW routes are served directly before WAF evaluation so PoW query parameters (such as `id`) cannot collide with strict RCE rules.
2. **Global request whitelist (`waf-request-whitelist-v1`)**: Delivered alongside the site snapshot and precompiled into exact, prefix, suffix, and full-string anchored (`\A(?:...)\z`) RE2 regex path matchers (keyed by exact Host or single-level `*.suffix`). Paths containing traversal indicators (`.`, `..`, `\`, or `\0` either raw or after up to two percent-decoding passes) are rejected from whitelist matching. Clean matches bypass `attack_protection` nodes and body attack parsing while keeping `ip_match`, `geo_match`, `ua_check`, and `pow` enforcement active.
3. **Global enabled WAF rule groups**: Executed first on every site without per-route reordering.
4. **Route-bound WAF rule groups**: Executed in the route's configured binding sequence.
   * Reaching a `block` node terminates the request immediately with its configured HTTP status and HTML body (`Content-Type: text/html; charset=utf-8`, omitted body on `HEAD`) and records a `WafAudit` entry.
   * Reaching an `allow` node completes the current rule and advances to the next bound rule; traffic proceeds to `site_auth`, rate limiting, caching, and upstream proxying only after every active rule reaches `allow`. (`POST /.openflare/site-auth` skips request-body attack parsing so complex passwords do not trigger false positives while still enforcing IP, Geo, UA, and header checks.)
   * During two-phase `precheck`, if an earlier rule group returns `NeedsBody`, subsequent rule groups still run so trailing IP, Geo, UA, PoW, or header-level blocks terminate before connecting upstream.
   * On any invalid graph state (missing target, unknown port, or step overflow), the executor fails closed and logs an error rather than allowing uninspected traffic through.
5. **Standalone PoW policy**: Evaluated via [PoW Protection Design](./pow-design.md). Legacy inline PoW nodes inside WAF graphs automatically skip when a standalone route PoW policy is configured.

### GeoIP Resilience and Shared IP Matching

* **Weak GeoIP dependency**: `openflare-edge` loads `GeoLite2-City.mmdb` and `GeoLite2-Country.mmdb` from `$STATE_DIR` with 24-hour background refresh (15-minute retry on failure, `128 MiB` file cap), preferring City for country + ISO 3166-2 subdivisions and falling back to Country. If MMDB files are unavailable or an IP has no geo record, `geo_match` evaluates to non-matching without disrupting IP matching or proxying.
* **Canonical, precompiled IP / CIDR matching**: Ingress (`RequestLogContext`, `cf-connecting-ip`), GeoIP lookup, PoW, and WAF normalize IPv4-mapped IPv6 (`::ffff:x.x.x.x`) and textual IPv6 forms into canonical `IpAddr` values. Inline WAF matchers and dynamic IP groups are precompiled into `CompiledIpSet` (`HashSet<IpAddr>` + parsed `IpCidr`) at snapshot compile, IP group merge, and snapshot restore time to avoid linear per-request scans.

---

## 2. DAG Node Types and Runtime Semantics

Creating a WAF rule requires only a name, initializing a valid `start → allow` default graph edited in React Flow. Loops, arbitrary script nodes, subgraphs, and cross-rule jumps are prohibited.

| Node Type | Cardinality | Inputs | Outputs | Configuration & Behavior |
| :--- | :--- | :--- | :--- | :--- |
| **`start`** | Exactly 1 | None | `next` | Graph entry point |
| **`allow`** | Exactly 1 | `>= 1` | None | Pass exit for the current rule graph |
| **`block`** | Multiple | `>= 1` | None | HTTP status code (default `403`) and optional HTML response body |
| **`ip_match`** | Multiple | `>= 1` | `true`, `false` | Inline IPs, CIDRs, and referenced IP group IDs |
| **`geo_match`** | Multiple | `>= 1` | `true`, `false` | Country ISO codes and ISO 3166-2 subdivision codes |
| **`ua_check`** | Multiple | `>= 1` | `true`, `false` | Evaluation order: require non-empty UA → block bots/abnormal UA/RE2 custom patterns (`RegexSet`) → browser & OS allowlists (`and`/`or`); bot keywords take priority over browser/OS classification |
| **`attack_protection`** | Multiple | `>= 1` | `true`, `false` | Binds an attack protection group (17 OWASP CRS 4.30 categories, `off`/`observe`/`essential`/`balanced`/`strict` levels + per-rule overrides); `zentinel-modsec` runs two-phase or bounded streaming inspection with rule-ID-deduplicated CRS anomaly scoring (`CRITICAL=5`, `ERROR=4`, `WARNING=3`, `NOTICE=2`, block threshold `5`; `observe` hits add `0` points). Requests below threshold take `true` (auditing any hits, including header observations followed by PoW takeovers); requests meeting threshold take `false` |
| **Legacy `pow`** | Retained | `>= 1` | `next` | Algorithm, difficulty, session TTL, challenge TTL; bypassed if standalone route PoW exists |

> [!NOTE]
> `attack_protection` loads request-phase OWASP CRS 4.30 rules plus hardened XXE (`11071`/`11072`, exempting standard W3C/OASIS `PUBLIC` DTDs) and CSRF (`11151`/`11152`, evaluating `Sec-Fetch-Site` first, honoring `X-Forwarded-Proto` within `trusted_proxy_cidrs`, and ignoring built-in Edge cookies) checks across 17 active categories (retiring only `asp_injection` and `11131`/`11132` while preserving read compatibility). Matched rules are deduplicated by rule ID before summing anomaly points (`>= 5` threshold), and rule `100001` disables `921150` alongside word-boundary trimming on `text/plain` so multiline or truncated plain text does not false-block in `Strict`. Within a snapshot, nodes sharing identical preset/override combinations share compiled `EnginePool` instances, while legacy `security_check` graphs map to `Balanced`. Precheck evaluates leading branches and Phase 1 plus empty-body Phase 2 rules for active and observe-only detectors; body bytes buffer up to `64 KiB` only when an active detector requires body inspection. Compressed payloads (`Content-Encoding` `gzip`/`x-gzip`/`deflate`/`zstd`/`br`, up to 2 layers) decode bounded to `64 KiB`, and truncated JSON or XML prefixes are safely closed before inspection while forwarding raw bytes upstream. Control-plane validation enforces RE2 instruction budgets (`8192` per pattern, `24576` cumulative per `ua_check` node) matching the frontend Go RE2 validator. Header stripping runs only on `prepare_upstream_request`, leaving `session.req_header()` immutable for deferred WAF and audit previews.

---

## 3. Control-Plane Validation, Compilation, and IP Group Sync

### 3.1 Authoring vs. Runtime Models

* **Authoritative graph validation**: The React Flow editor saves graph JSON with optimistic-lock `revision` checks (returning HTTP 409 on conflict). `CompileRuleGraph` strips canvas coordinates and compiles exits into ID lookup maps while enforcing limits of `128` nodes, `256` edges, and `256 KiB` editor JSON per rule:
  * Strictly acyclic (no self-loops or cycles);
  * Exactly one `start`, one `allow`, and every node reachable from `start` with a valid path to `allow` or `block`;
  * Conditional nodes must wire both `true` and `false` ports cleanly without multi-target fanout per port.

### 3.2 Independent IP Group Refresh (`waf.ip-group.v1/<id>`)

* Supports `manual` lists, `automatic` behavioral blocking (`expr-lang` window rules), and `subscription` feeds (text or JSON extraction).
* While graph topologies deploy inside `sites.v1`, IP group memberships update independently via `waf.ip-group.v1/<id>` under `config_sync v1`, bounded by a **`20 MiB`** runtime snapshot cap (`protocol.MaxWAFIPGroupSnapshotBytes`).
* `openflare-edge` verifies SHA-256 digests and swaps IP groups atomically in memory; if snapshot validation or rule compilation fails, the node keeps serving the previous healthy configuration.

---

## 4. API, Editor, and Audit Integration

* Management APIs under `internal/apps/openflare/waf/` isolate rule metadata, `revision`-guarded graph saves, ordered route bindings, global request whitelists, attack protection groups, and IP group syncs.
* Audit details (`action`, `reason`, `anomaly_score`, `flow_id`, `flow_node_id`, `attack_group_id`, matched CRS `rules`, and truncated request previews) report back with access logs into `of_node_access_logs` (`waf_action` and `waf_audit`), and the rule editor validates custom `ua_check` regexes with Go RE2 syntax directly in the browser.
