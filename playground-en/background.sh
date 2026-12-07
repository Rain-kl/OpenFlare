#!/usr/bin/env bash
set -euo pipefail

DEMO_DIR="/root/openflare-demo"
STATUS_FILE="/tmp/openflare-init.status"
EVENTS_FILE="/tmp/openflare-init.events"
FAILED_FILE="/tmp/openflare-init.failed"
READY_FILE="/tmp/openflare-ready"
LOG_FILE="/tmp/openflare-init.log"

rm -f "$READY_FILE" "$FAILED_FILE" "$STATUS_FILE" "$EVENTS_FILE"
exec > >(tee -a "$LOG_FILE") 2>&1

CURRENT_PHASE="init"
set_status() {
  CURRENT_PHASE="$1"
  printf '%s\n' "$CURRENT_PHASE" > "$STATUS_FILE"
  printf '%s\n' "$CURRENT_PHASE" >> "$EVENTS_FILE"
}

on_error() {
  local line_no="$1"
  local exit_code="$2"
  printf 'phase=%s line=%s exit=%s\n' "$CURRENT_PHASE" "$line_no" "$exit_code" > "$FAILED_FILE"
  echo "[OpenFlare Init] FAILED at phase=${CURRENT_PHASE} line=${line_no} exit=${exit_code}"
  exit "$exit_code"
}
trap 'on_error "$LINENO" "$?"' ERR

# 1. Wait for Docker daemon and uploaded Killercoda assets.
set_status "waiting-assets"
for _ in $(seq 1 60); do
  if docker info >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
docker info >/dev/null 2>&1

for _ in $(seq 1 30); do
  if [ -f "${DEMO_DIR}/docker-compose.yaml" ] && [ -f "${DEMO_DIR}/demo-nginx.conf" ] && [ -f "${DEMO_DIR}/demo-index.html" ]; then
    break
  fi
  sleep 1
done
test -f "${DEMO_DIR}/docker-compose.yaml"
# Nginx runs its workers without root privileges inside the container.
chmod 0644 "${DEMO_DIR}/demo-nginx.conf" "${DEMO_DIR}/demo-index.html"

# 2. Detect Docker Compose v2 or fallback.
set_status "checking-compose"
COMPOSE_FILE="${DEMO_DIR}/docker-compose.yaml"
if docker compose version >/dev/null 2>&1; then
  COMPOSE=(docker compose -f "$COMPOSE_FILE")
elif command -v docker-compose >/dev/null 2>&1; then
  COMPOSE=(docker-compose -f "$COMPOSE_FILE")
else
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq docker-compose-v2 || apt-get install -y -qq docker-compose-plugin
  COMPOSE=(docker compose -f "$COMPOSE_FILE")
fi

# 3. Resolve Killercoda dynamic URLs and generate runtime .env.
set_status "preparing-config"
CONSOLE_URL="http://127.0.0.1:3000"
EDGE_URL="http://127.0.0.1:8080"
if [ -r /etc/killercoda/host ]; then
  CONSOLE_URL="$(sed 's/PORT/3000/g' /etc/killercoda/host)"
  EDGE_URL="$(sed 's/PORT/8080/g' /etc/killercoda/host)"
fi

if command -v openssl >/dev/null 2>&1; then
  SESSION_SECRET="$(openssl rand -hex 32)"
else
  SESSION_SECRET="$(python3 -c 'import secrets; print(secrets.token_hex(32))')"
fi

write_env_file() {
  local edge_token="${1:-}"
  umask 077
  cat > "${DEMO_DIR}/.env" <<EOF
APP_SESSION_SECRET=${SESSION_SECRET}
OPENFLARE_EDGE_TOKEN=${edge_token}
EOF
}

write_env_file ""

# 4. Pull and start Valkey, OpenFlare Server, and Demo Origin.
set_status "starting-server"
cd "$DEMO_DIR"
"${COMPOSE[@]}" up -d valkey openflare demo-origin

for i in $(seq 1 90); do
  if curl -fsS http://127.0.0.1:3000/api/health >/dev/null 2>&1; then
    break
  fi
  if [ "$i" -eq 90 ]; then
    echo "[OpenFlare Init] openflare-server health check timed out"
    "${COMPOSE[@]}" logs --tail=60 openflare || true
    on_error "$LINENO" 1
  fi
  sleep 2
done

# 5. Bootstrap control-plane data via OpenFlare HTTP API using Python stdlib.
set_status "seeding-demo"
BOOTSTRAP_OUT="$(
  CONSOLE_URL="$CONSOLE_URL" EDGE_URL="$EDGE_URL" python3 - <<'PY'
import http.cookiejar
import ipaddress
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

BASE = "http://127.0.0.1:3000"
cj = http.cookiejar.CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))


def api(method, path, payload=None):
    data = None
    headers = {}
    if payload is not None:
        data = json.dumps(payload).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with opener.open(req, timeout=15) as resp:
            raw = resp.read().decode("utf-8")
    except urllib.error.HTTPError as err:
        body = err.read().decode("utf-8", errors="replace")
        raise RuntimeError(f"{method} {path} HTTP {err.code}: {body}") from err
    parsed = json.loads(raw)
    if parsed.get("error_msg"):
        raise RuntimeError(f"{method} {path} error: {parsed['error_msg']}")
    return parsed.get("data")


# Login with default seeded administrator.
api("POST", "/api/v1/user/login", {"username": "admin", "password": "12345678"})

console_url = os.environ.get("CONSOLE_URL", "").strip()
if console_url.startswith("https://"):
    try:
        api("PUT", "/api/v1/admin/system-configs/server_address", {"value": console_url})
    except Exception as exc:
        print(f"[OpenFlare Init] warning: failed to update server_address: {exc}", file=sys.stderr)

# Create an edge node and keep its token for openflare-edge.
node = api("POST", "/api/v1/d/nodes", {
    "name": "killercoda-edge-01",
    "geo_name": "Killercoda Sandbox",
})
edge_token = node["access_token"]

# Create the demo upstream origin pointing to demo-origin container.
origin = api("POST", "/api/v1/d/origins", {
    "name": "Demo Origin",
    "address": "demo-origin",
    "remark": "Built-in Nginx demo upstream in Killercoda sandbox",
})
origin_id = origin["id"]

# Create demo.example.com zone and domain.
ex_zone = api("POST", "/api/v1/d/zones", {"domain": "example.com"})
demo_domain = api("POST", f"/api/v1/d/zones/{ex_zone['id']}/domains", {"domain": "demo.example.com"})
domain_ids = [demo_domain["id"]]

# Also bind the Killercoda preview hostname so browser traffic works directly.
edge_url = os.environ.get("EDGE_URL", "").strip()
edge_host = urllib.parse.urlparse(edge_url).hostname or ""
is_ip = False
if edge_host:
    try:
        ipaddress.ip_address(edge_host)
        is_ip = True
    except ValueError:
        is_ip = False

if edge_host and not is_ip and "." in edge_host:
    parts = edge_host.split(".")
    root_domain = ".".join(parts[-2:])
    try:
        kc_zone = api("POST", "/api/v1/d/zones", {"domain": root_domain})
        kc_domain = api("POST", f"/api/v1/d/zones/{kc_zone['id']}/domains", {"domain": edge_host})
        domain_ids.insert(0, kc_domain["id"])
    except Exception as exc:
        print(f"[OpenFlare Init] warning: skipped binding Killercoda host {edge_host}: {exc}", file=sys.stderr)

# Create active proxy route forwarding to demo-origin:80.
api("POST", "/api/v1/d/proxy-routes", {
    "site_name": "Killercoda Demo Site",
    "zone_domain_ids": domain_ids,
    "origin_id": origin_id,
    "origin_scheme": "http",
    "origin_port": "80",
    "enabled": True,
    "enable_https": False,
})

print(json.dumps({
    "edge_token": edge_token,
    "edge_host": edge_host,
}))
PY
)"

EDGE_TOKEN="$(printf '%s' "$BOOTSTRAP_OUT" | python3 -c 'import json,sys; print(json.load(sys.stdin)["edge_token"])')"
EDGE_HOST="$(printf '%s' "$BOOTSTRAP_OUT" | python3 -c 'import json,sys; print(json.load(sys.stdin)["edge_host"])')"

if [ -z "$EDGE_TOKEN" ]; then
  echo "[OpenFlare Init] empty edge token after bootstrap"
  exit 1
fi

write_env_file "$EDGE_TOKEN"

cat > /tmp/openflare-demo.env <<EOF
CONSOLE_URL=${CONSOLE_URL}
EDGE_URL=${EDGE_URL}
EDGE_HOST=${EDGE_HOST}
EOF

# 6. Pull and start openflare-edge with the provisioned node token.
set_status "starting-edge"
"${COMPOSE[@]}" --profile edge up -d openflare-edge

# 7. Wait for openflare-edge to pull snapshot and proxy demo.example.com.
set_status "waiting-edge"
for i in $(seq 1 45); do
  if curl -fsS -H "Host: demo.example.com" http://127.0.0.1:8080/ 2>/dev/null | grep -q "OpenFlare"; then
    break
  fi
  if [ "$i" -eq 45 ]; then
    echo "[OpenFlare Init] openflare-edge proxy check timed out"
    "${COMPOSE[@]}" --profile edge logs --tail=60 openflare-edge || true
    on_error "$LINENO" 1
  fi
  sleep 2
done

# Send warm-up requests so Dashboard metrics and Access Logs are populated immediately.
curl -fsS -H "Host: demo.example.com" http://127.0.0.1:8080/ >/dev/null || true
curl -fsS -H "Host: demo.example.com" http://127.0.0.1:8080/headers >/dev/null || true
curl -fsS -H "Host: demo.example.com" http://127.0.0.1:8080/ >/dev/null || true

set_status "ready"
touch "$READY_FILE"
echo "[OpenFlare Init] sandbox ready: console=${CONSOLE_URL} edge=${EDGE_URL}"
