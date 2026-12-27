---
title: CLI and MCP
description: Authorize OpenFlare CLI and MCP via OAuth or personal access tokens to manage sites and edge nodes.
---

# CLI and MCP

Connect `openflare` CLI and MCP clients over OAuth or personal access tokens to automate sites, WAF policies, edge nodes, and probes.

## 1. Enable MCP Connections

Open **Admin** > **System settings** > **MCP**, save a client-reachable HTTP or HTTPS Server URL (HTTPS recommended in production; clear and save to disable), and select an auth mode:

| Method | Setup & Scope Rules |
| :--- | :--- |
| OAuth (Recommended) | Requires RFC 7591 dynamic registration and S256 PKCE; authorize as an admin and toggle Read/Write scopes (`15m` access / `30d` refresh tokens; click **Revoke all OAuth grants** to invalidate immediately) |
| Access Token | Create an admin token under **Settings** > **Personal access tokens** and send `Authorization: Bearer TOKEN` for read-only MCP tools. Write operations require the corresponding OAuth scopes |

Call `openflare_connection_info` to verify the instance ID and granted scopes. Reverse proxies must forward `/mcp`, `/.well-known/`, `/oauth/automation/`, `/automation/`, and API prefixes while preserving `Host`; multi-replica deployments must share the database and a 32+ byte `session_secret` (see [Rotate the Session Secret](./session-secret-rotation.md)).

## 2. Install & Authenticate CLI

Download `openflare_cli_*` from [OpenFlare Releases](https://github.com/Rain-kl/OpenFlare/releases) into `PATH` (or build with `go build -o bin/openflare ./cmd/openflare`; Linux requires an active Secret Service keyring):

```sh
openflare auth login --server https://openflare.example.com
openflare connection info
openflare operations list
openflare site create --help
```

Isolate multiple environments with `--profile <name>`; pass JSON values for object/array flags and strings for numeric IDs.

## 3. Common Operations

| Task | CLI Command (aligned 1:1 with MCP tools prefixed `openflare_`) |
| :--- | :--- |
| Create website | Resolve `zone_id` (`zone list`/`zone create`) and `domain create`, then run `site create` (direct upstreams or `upstream_type` for Compute/Pages/Tunnel; HTTPS requires matching `certificate list` entry) |
| Inspect & patch site | Read target bindings, proxy settings, PoW, and WAF IDs via `site get`; atomically add domains (`--add-domain-record-ids`), change upstreams, or patch HTTPS/cache/headers/limits via `site update` |
| Bind WAF flows | List via `waf list --site-id SITE_ID`, then bind, unbind, or replace ordered flows with `site set-waf` (`--add-flow-id`, `--remove-flow-id`, or `--flow-ids`) |
| Configure PoW & auth | Inspect via `site get`; switch `off` / `basic` / `site` (`site` requires HTTPS) via `site set-auth`; manage independent PoW via `site set-pow` |
| Attack logs & rules | Query `whitelist list`/`save`/`delete` and `waf attack-logs` (`--view=events|logs|request`); manage attack and IP groups via `attack-group list`/`save` and `ip-group list`/`save`/`sync`/`delete` |
| Site traffic overview | Run `site overview` (`openflare_site_overview`) for top hosts, totals, and status codes (`--hours 168` for 7 days), `metrics traffic` (`--zone-id` supported), or `logs ip-stats` |
| Nodes, metrics & logs | Run `node list --include-health` (or `--node-record-id`), `node control`, `node metrics --include-ping`, `node-tag list`, `logs list`, and `apply-logs list` |
| Edge remote exec | After enabling webshell in [Server deployment](../deployment/server.md), run `exec run` and poll with `exec list --task-id TASK_ID` (`exec:write` / `exec:read`) |
| Origins, probes & routing | Run `origin *`, `performance *`, `ping *`, `tunnel *`, `smartdns policies`/`policy-save`/`policy-delete`/`policy-default`/`simulate`/`instances`/`instance-control`/`overview`, `cf *`, `topology get`, `nettools matrix`, and `nettools predict` across CLI and MCP alike |

## 4. Key Flags & Scope Rules

```sh
openflare site list --search www.example.com
openflare waf list --site-id "$SITE_ID"
openflare site set-waf --site-id "$SITE_ID" --add-flow-id "$FLOW_ID"
openflare site update --site-id "$SITE_ID" --limits '{"limit_req_per_ip":"20r/s","limit_conn_per_ip":10}'
openflare node list --node-type edge_node --status online --include-health
```

- Site writes do not modify public DNS or issue certificates; inspect `detail.config_sync` and compare `current_version` against `desired_site_version` in `openflare node list --node-record-id "$ID"`.
- `site set-waf` accepts exactly one of `flow_ids`, `add_flow_id`, or `remove_flow_id`; `attack-group save` (`openflare_attack_group_save`) retains existing `rule_overrides` when omitted and clears them on `{}`.
- Inside `site update --limits`, `0` or `""` inherits instance defaults while `-1` / `"-1"` disables the limit; `site set-auth` supports `--password-stdin` and wipes stored credentials when switched to `off`.
- WAF, attack groups, IP groups, and PoW require `security:read` / `security:write` scopes; re-authorize existing OAuth grants after upgrades.
- `site overview` returns the top 50 sites over 24 hours by default (paginate via `until` + `next_offset`) and reports unbound traffic in `unmatched_requests`.
