#!/usr/bin/env bash
set -euo pipefail

VERSION=""
CHANNEL=stable
SERVER_URL=""
TOKEN_TYPE="discovery"
TOKEN=""
TOKEN_FILE=""
STATE_DIR="/var/lib/openflare-edge"
INSTALL_DIR="/opt/openflare-edge"
HTTP_LISTEN="0.0.0.0:80"
TLS_LISTEN="0.0.0.0:443"
EXPLICIT_LISTEN=false
HTTP3_LISTEN=""
HTTP3_ADVERTISE_PORT=""
OFC_PEER_PORT="19943"
OFFLINE_TLS_KEY_FILE=""
OFFLINE_TLS_LEASE_SECS="3600"
REPO="Rain-kl/OpenFlare"
CREATE_SERVICE=true

log() { printf '[openflare-edge] %s\n' "$*"; }
die() { printf '[openflare-edge] ERROR: %s\n' "$*" >&2; exit 1; }
is_release_tag() { [[ "$1" =~ ^edge-v[0-9]+(\.[0-9]+){2}(-[0-9A-Za-z.-]+)?$ ]]; }
usage() {
  cat <<'EOF'
OpenFlare Edge Installer

Usage:
  install-openflare-edge.sh [canary] [OPTIONS]

Required:
  --server-url URL               OpenFlare Server URL
  --token TOKEN                  Discovery or node token
  --token-file PATH              Read token from PATH (alternative to --token)

Options:
  --token-type TYPE              discovery or node (default: discovery)
  canary                         Install the latest published Edge Canary
  --version TAG                  Install a specific release tag (default: latest stable)
  --repo OWNER/NAME              Release repository (default: Rain-kl/OpenFlare)
  --install-dir DIR              Default: /opt/openflare-edge
  --state-dir DIR                Default: /var/lib/openflare-edge
  --http-listen ADDR             Default: wildcard port 80 (dual stack when available)
  --tls-listen ADDR              Default: wildcard port 443 (dual stack when available); use "none" to disable TLS
  --http3-listen ADDR            Opt-in HTTP/3 UDP listener (requires HTTPS/TCP)
  --http3-advertise-port PORT    Public UDP port for Alt-Svc behind NAT (optional)
  --ofc-peer-port PORT          OFC QUIC UDP listener (default: 19943)
  --offline-tls-key-file PATH   Existing per-node 32-byte key outside state dir (opt-in)
  --offline-tls-lease-secs SEC  Offline TLS trust lease (default: 3600, max: 604800)
  --no-service                   Do not create or restart systemd service
  -h, --help                     Show this help
EOF
}

render_service() {
  local state_dir="$1" exec_start="$2"
  cat <<SERVICE_EOF
[Unit]
Description=OpenFlare Edge
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
Type=notify
NotifyAccess=main
User=openflare
Group=openflare
AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_RAW
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
RestrictNamespaces=true
SystemCallFilter=@system-service
LimitCORE=0
UMask=0077
ReadWritePaths=$state_dir
ExecStart=$exec_start
WorkingDirectory=$state_dir
Restart=always
RestartSec=5
KillSignal=SIGTERM
TimeoutStartSec=90
TimeoutStartFailureMode=kill
TimeoutStopSec=300

[Install]
WantedBy=multi-user.target
SERVICE_EOF
}

# Used by the root updater with the settings from the installed unit.
if [[ "${1:-}" == --render-systemd-unit ]]; then
  [[ $# == 3 && "$2" == /* && "$2" != / && -n "$3" ]] || die "invalid systemd unit arguments"
  render_service "$2" "$3"
  exit
fi

while [[ $# -gt 0 ]]; do
  case "$1" in
    --server-url) SERVER_URL="$2"; shift 2 ;;
    --token) TOKEN="$2"; shift 2 ;;
    --token-file) TOKEN_FILE="$2"; shift 2 ;;
    --token-type) TOKEN_TYPE="$2"; shift 2 ;;
    canary|--canary) CHANNEL=canary; shift ;;
    --version) VERSION="$2"; shift 2 ;;
    --repo) REPO="$2"; shift 2 ;;
    --install-dir) INSTALL_DIR="$2"; shift 2 ;;
    --state-dir) STATE_DIR="$2"; shift 2 ;;
    --http-listen) HTTP_LISTEN="$2"; EXPLICIT_LISTEN=true; shift 2 ;;
    --tls-listen) TLS_LISTEN="$2"; EXPLICIT_LISTEN=true; shift 2 ;;
    --http3-listen) HTTP3_LISTEN="$2"; shift 2 ;;
    --http3-advertise-port) HTTP3_ADVERTISE_PORT="$2"; shift 2 ;;
    --ofc-peer-port) OFC_PEER_PORT="$2"; shift 2 ;;
    --offline-tls-key-file) OFFLINE_TLS_KEY_FILE="$2"; shift 2 ;;
    --offline-tls-lease-secs) OFFLINE_TLS_LEASE_SECS="$2"; shift 2 ;;
    --no-service) CREATE_SERVICE=false; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

[[ "$CHANNEL" != canary || -z "$VERSION" ]] || die "canary and --version are mutually exclusive"
[[ "$OFC_PEER_PORT" =~ ^[0-9]{1,5}$ ]] && (( 10#$OFC_PEER_PORT >= 1 && 10#$OFC_PEER_PORT <= 65535 )) || die "invalid OFC UDP port"
[[ -z "$HTTP3_LISTEN" || "$TLS_LISTEN" != none ]] || die "HTTP/3 requires HTTPS/TCP"
[[ -z "$HTTP3_ADVERTISE_PORT" || -n "$HTTP3_LISTEN" ]] || die "--http3-advertise-port requires --http3-listen"
if [[ -n "$HTTP3_ADVERTISE_PORT" ]]; then
  [[ "$HTTP3_ADVERTISE_PORT" =~ ^[0-9]{1,5}$ ]] &&
    (( 10#$HTTP3_ADVERTISE_PORT >= 1 && 10#$HTTP3_ADVERTISE_PORT <= 65535 )) ||
    die "invalid public HTTP/3 port"
fi
[[ "$OFFLINE_TLS_LEASE_SECS" =~ ^[0-9]{1,6}$ ]] &&
  (( 10#$OFFLINE_TLS_LEASE_SECS >= 1 && 10#$OFFLINE_TLS_LEASE_SECS <= 604800 )) ||
  die "offline TLS lease must be between 1 and 604800 seconds"
[[ -n "$OFFLINE_TLS_KEY_FILE" || "$OFFLINE_TLS_LEASE_SECS" == 3600 ]] ||
  die "--offline-tls-lease-secs requires --offline-tls-key-file"
if [[ -n "$OFFLINE_TLS_KEY_FILE" ]]; then
  [[ "$OFFLINE_TLS_KEY_FILE" == /* && -f "$OFFLINE_TLS_KEY_FILE" && -r "$OFFLINE_TLS_KEY_FILE" ]] ||
    die "--offline-tls-key-file requires an existing readable absolute file"
fi
[[ -n "$SERVER_URL" ]] || die "--server-url is required"
[[ -n "$TOKEN" || -n "$TOKEN_FILE" ]] || die "--token or --token-file is required"
[[ "$TOKEN_TYPE" == "discovery" || "$TOKEN_TYPE" == "node" ]] || die "--token-type must be discovery or node"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "unsupported architecture: $ARCH" ;;
esac
[[ "$OS" == "linux" ]] || die "this installer supports Linux only"

if [[ -n "$TOKEN_FILE" ]]; then
  [[ -r "$TOKEN_FILE" ]] || die "token file is not readable: $TOKEN_FILE"
  TOKEN="$(tr -d '[:space:]' < "$TOKEN_FILE")"
fi
[[ -n "$TOKEN" ]] || die "token is empty"

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v tar >/dev/null 2>&1 || die "tar is required"
command -v sha256sum >/dev/null 2>&1 || die "sha256sum is required"
command -v install >/dev/null 2>&1 || die "install is required"
command -v flock >/dev/null 2>&1 || die "flock is required"
SYSTEMCTL_AVAILABLE=false
if command -v systemctl >/dev/null 2>&1; then SYSTEMCTL_AVAILABLE=true; fi
if [[ "$CREATE_SERVICE" == true && "$SYSTEMCTL_AVAILABLE" != true ]]; then
  die "--no-service is required when systemd is unavailable"
fi

if [[ -z "$VERSION" ]]; then
  log "resolving latest ${CHANNEL} Edge release from ${REPO}"
  tag_pattern='^edge-v[0-9]+(\.[0-9]+){2}$'
  if [[ "$CHANNEL" == canary ]]; then tag_pattern='^edge-v[0-9]+(\.[0-9]+){2}-canary\.[0-9]+$'; fi
  for ((page = 1; ; page++)); do
    releases_json="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases?per_page=100&page=${page}")"
    mapfile -t release_tags < <(printf '%s' "$releases_json" | sed -nE 's/^[[:space:]]*"tag_name"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p')
    VERSION="$(printf '%s\n' "${release_tags[@]}" | grep -E "$tag_pattern" | sort -Vr | sed -n '1p' || true)"
    if [[ -n "$VERSION" || ${#release_tags[@]} -lt 100 ]]; then break; fi
  done
  [[ -n "$VERSION" ]] || die "no ${CHANNEL} Edge release found in ${REPO}"
fi
is_release_tag "$VERSION" || die "invalid Edge release version"
RELEASE_JSON="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/tags/${VERSION}")"
VERSION="$(printf '%s' "$RELEASE_JSON" | grep -m1 '"tag_name"' | sed -E 's/.*"tag_name"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/')"
is_release_tag "$VERSION" || die "invalid Edge release version"
ASSET="openflare-edge_${VERSION}_linux_${ARCH}.tar.gz"
DOWNLOAD_URL="$(printf '%s' "$RELEASE_JSON" | grep '"browser_download_url"' | grep "/${ASSET}\"" | sed -E 's/.*"browser_download_url"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/' | head -n1)"
[[ -n "$DOWNLOAD_URL" ]] || die "release asset not found: $ASSET"

TMP_DIR="$(mktemp -d "/tmp/openflare-edge.XXXXXX")"
STAGED_BIN=""
cleanup() {
  if [[ -n "$STAGED_BIN" ]]; then rm -f -- "$STAGED_BIN"; fi
  rm -rf -- "$TMP_DIR"
}
trap cleanup EXIT
log "downloading ${ASSET}"
curl -fsSL -o "$TMP_DIR/$ASSET" "$DOWNLOAD_URL"
tar -xzf "$TMP_DIR/$ASSET" -C "$TMP_DIR"
PACKAGE_DIR="$(find "$TMP_DIR" -mindepth 1 -maxdepth 1 -type d -name "openflare-edge_${VERSION}_linux_${ARCH}" | head -n1)"
[[ -n "$PACKAGE_DIR" ]] || die "release archive layout is invalid"
[[ -x "$PACKAGE_DIR/openflare-edge" ]] || die "release binary is not executable"
(cd "$PACKAGE_DIR" && sha256sum -c SHA256SUMS)
sync_stderr="$TMP_DIR/config-sync-version.stderr"
sync_status=0
sync_version="$("$PACKAGE_DIR/openflare-edge" config-sync-version 2>"$sync_stderr")" || sync_status=$?
if [[ "$sync_status" -ne 0 ]]; then
  sync_err="$(tr '\r\n' '  ' < "$sync_stderr" | sed -E 's/^[[:space:]]+//; s/[[:space:]]+$//')"
  die "failed to execute ${VERSION} config-sync-version (exit ${sync_status})${sync_err:+: ${sync_err}}"
fi
[[ "$sync_version" == 1 ]] ||
  die "${VERSION} does not support configuration sync protocol v1 (got: ${sync_version})"

mkdir -p "$INSTALL_DIR" "$STATE_DIR"
exec 9>"$INSTALL_DIR/.install.lock"
flock -n 9 || die "another Edge installation or update holds $INSTALL_DIR/.install.lock"
STAGED_BIN="$INSTALL_DIR/.openflare-edge.new"
if [[ -x "$PACKAGE_DIR/scripts/fetch-openflare-data.sh" ]]; then
  log "refreshing GeoIP databases"
  "$PACKAGE_DIR/scripts/fetch-openflare-data.sh" --out-dir "$STATE_DIR" --preset edge-geoip --keep-existing --verify-mmdb 9>&- || die "failed to download GeoIP databases"
fi
ensure_runtime_user() {
  if id openflare >/dev/null 2>&1; then return; fi
  if command -v useradd >/dev/null 2>&1; then
    useradd --system --user-group --no-create-home --shell /usr/sbin/nologin openflare 9>&-
  else
    die "useradd is required to create the openflare service account"
  fi
}
if [[ "$CREATE_SERVICE" == true ]]; then ensure_runtime_user; fi

INSTALL_TOKEN_FILE="${STATE_DIR}/bootstrap-token"
if [[ -n "$TOKEN_FILE" ]]; then
  if [[ "$TOKEN_FILE" -ef "$INSTALL_TOKEN_FILE" ]]; then
    chmod 600 "$INSTALL_TOKEN_FILE"
  else
    install -m 0600 "$TOKEN_FILE" "$INSTALL_TOKEN_FILE"
  fi
else
  printf '%s' "$TOKEN" > "$INSTALL_TOKEN_FILE"
  chmod 600 "$INSTALL_TOKEN_FILE"
fi
chmod 0750 "$STATE_DIR" 2>/dev/null || true

BIN="$INSTALL_DIR/current"

service_ready() {
  local pid
  [[ -r "$STATE_DIR/ready.json" ]] || return 1
  systemctl is-active --quiet openflare-edge || return 1
  pid="$(systemctl show -p MainPID --value openflare-edge)" || return 1
  [[ "$pid" =~ ^[1-9][0-9]*$ ]] || return 1
  [[ "$BIN" -ef "/proc/$pid/exe" ]] &&
    grep -Eq '"pid":'"$pid"'[,}]' "$STATE_DIR/ready.json" &&
    grep -Fq '"binary_version":"'${VERSION#edge-v}'"' "$STATE_DIR/ready.json"
}

for value in "$SERVER_URL" "$INSTALL_TOKEN_FILE" "$STATE_DIR" "$OFFLINE_TLS_KEY_FILE"; do
  [[ "$value" != *[[:space:]\'\"*?\[\]\{\}\$\`\;\&\|\<\>\#]* ]] || die "argument contains unsupported shell or systemd characters: $value"
done
for value in "$HTTP_LISTEN" "$TLS_LISTEN" "$HTTP3_LISTEN"; do
  [[ -z "$value" || "$value" == none || "$value" =~ ^([0-9.]+|\[[0-9a-fA-F:.]+\]):[0-9]+$ ]] || die "invalid listener: $value"
done
RUN_HELP="$("$PACKAGE_DIR/openflare-edge" run --help 2>/dev/null || true)"
RUN_ARGS=(run --server-url "$SERVER_URL" --token-type "$TOKEN_TYPE" --token-file "$INSTALL_TOKEN_FILE" --state-dir "$STATE_DIR" --http-listen "$HTTP_LISTEN")
if [[ "$EXPLICIT_LISTEN" == true && "$HTTP_LISTEN" == 0.0.0.0:80 && "$TLS_LISTEN" == 0.0.0.0:443 && "$RUN_HELP" == *--keep-ipv4-listeners* ]]; then
  RUN_ARGS+=(--keep-ipv4-listeners)
fi
if [[ "$TLS_LISTEN" != "none" ]]; then RUN_ARGS+=(--tls-listen "$TLS_LISTEN"); fi
if [[ -n "$HTTP3_LISTEN" ]]; then RUN_ARGS+=(--http3-listen "$HTTP3_LISTEN"); fi
if [[ -n "$HTTP3_ADVERTISE_PORT" ]]; then RUN_ARGS+=(--http3-advertise-port "$HTTP3_ADVERTISE_PORT"); fi
if [[ -n "$OFFLINE_TLS_KEY_FILE" ]]; then
  RUN_ARGS+=(--offline-tls-key-file "$OFFLINE_TLS_KEY_FILE" --offline-tls-lease-secs "$OFFLINE_TLS_LEASE_SECS")
fi

# Older Edge releases receive this port from the controller's performance resource.
if [[ "$RUN_HELP" == *--ofc-peer-port* ]]; then
  RUN_ARGS+=(--ofc-peer-port "$OFC_PEER_PORT")
fi

install -m 0755 "$PACKAGE_DIR/openflare-edge" "$STAGED_BIN"
if [[ "$CREATE_SERVICE" == true && -f /etc/systemd/system/openflare-edge.service ]]; then
  systemctl stop openflare-edge 9>&- || die "could not stop openflare-edge"
fi
if [[ "$CREATE_SERVICE" == true ]]; then chown -hR openflare:openflare "$STATE_DIR"; fi
mv -Tf -- "$STAGED_BIN" "$BIN"
rm -f -- "$STATE_DIR/edge-update-next" "$STATE_DIR/edge-update-trial" "$STATE_DIR/edge-update-active" "$STATE_DIR/edge-update.json"

# Migrate installations that stored each release in its own directory.
if [[ -d "$INSTALL_DIR/releases" && ! -L "$INSTALL_DIR/releases" ]]; then
  for release in "$INSTALL_DIR"/releases/edge-v*; do
    [[ -d "$release" && ! -L "$release" ]] && is_release_tag "${release##*/}" || continue
    rm -rf -- "$release"
  done
  rmdir -- "$INSTALL_DIR/releases" 2>/dev/null || true
fi
rm -f -- "$INSTALL_DIR/verified-releases" "$INSTALL_DIR/verified-releases.tmp" "$INSTALL_DIR/.current.tmp"

if [[ "$CREATE_SERVICE" == true ]]; then
  SERVICE_PATH="/etc/systemd/system/openflare-edge.service"
  log "writing openflare-edge.service"
  exec_args="${RUN_ARGS[*]}"
  render_service "$STATE_DIR" "$BIN $exec_args" > "${SERVICE_PATH}.tmp"
  chmod 0644 "${SERVICE_PATH}.tmp"
  mv -Tf -- "${SERVICE_PATH}.tmp" "$SERVICE_PATH"
  systemctl daemon-reload 9>&-
  if ! systemctl is-active --quiet openflare-edge; then
    systemctl enable openflare-edge 9>&-
  fi
  log "starting openflare-edge after any running process has stopped (startup timeout: 90 seconds)"
  if ! systemctl restart openflare-edge 9>&- || ! service_ready; then
    journalctl -u openflare-edge -n 50 --no-pager 9>&- || true
    die "${VERSION} is installed at ${BIN}, but openflare-edge did not become ready"
  fi
  log "openflare-edge is ready"
else
  log "manual start command:"
  printf '  %q' "$BIN"
  printf ' %q' "${RUN_ARGS[@]}"
  printf '\n'
fi

log "installed ${VERSION} at ${BIN}"
