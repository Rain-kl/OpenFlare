#!/usr/bin/env bash
set -euo pipefail

VERSION=""
CHANNEL=stable
REPO="Rain-kl/OpenFlare"
INSTALL_DIR="/opt/openflare-edge"
STATE_DIR="/var/lib/openflare-edge"
SERVICE_NAME="openflare-edge"
SERVICE_PATH="/etc/systemd/system/${SERVICE_NAME}.service"
INSTALL_DIR_EXPLICIT=false
STATE_DIR_EXPLICIT=false

log() { printf '[openflare-edge] %s\n' "$*"; }
die() { printf '[openflare-edge] ERROR: %s\n' "$*" >&2; exit 1; }
is_release_tag() { [[ "$1" =~ ^edge-v[0-9]+(\.[0-9]+){2}(-[0-9A-Za-z.-]+)?$ ]]; }

canary_releases() {
  # Read release fields at the top level of each object in GitHub's formatted response.
  awk -F '"' '
    /^  \{$/ { tag = draft = prerelease = published = "" }
    /^    "tag_name": / { tag = $4 }
    /^    "draft": false,?$/ { draft = "false" }
    /^    "prerelease": true,?$/ { prerelease = "true" }
    /^    "published_at": / { published = $4 }
    /^  \},?$/ {
      if (tag ~ /^edge-v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$/ &&
          draft == "false" && prerelease == "true" && published != "") {
        print published, tag
      }
    }
  '
}

usage() {
  cat <<'EOF'
OpenFlare Edge Updater

Usage:
  update-openflare-edge.sh [canary] [OPTIONS]

Updates the installed openflare-edge binary and refreshes its managed systemd unit.
Existing startup arguments, tokens, snapshots, and GeoIP databases are preserved.
No arguments are required for standard installations.

Options:
  canary              Update to the most recently published Edge prerelease
  --version TAG       Update to a specific release tag (default: latest stable)
  --repo OWNER/NAME   Release repository (default: Rain-kl/OpenFlare)
  --install-dir DIR   Override install directory (auto-detected from systemd)
  --state-dir DIR     Override state directory (auto-detected from systemd)
  -h, --help          Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    canary) CHANNEL=canary; shift ;;
    --version) VERSION="$2"; shift 2 ;;
    --repo) REPO="$2"; shift 2 ;;
    --install-dir) INSTALL_DIR="$2"; INSTALL_DIR_EXPLICIT=true; shift 2 ;;
    --state-dir) STATE_DIR="$2"; STATE_DIR_EXPLICIT=true; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done
[[ "$CHANNEL" != canary || -z "$VERSION" ]] || die "canary and --version are mutually exclusive"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "unsupported architecture: $ARCH" ;;
esac
[[ "$OS" == "linux" ]] || die "this updater supports Linux only"

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v tar >/dev/null 2>&1 || die "tar is required"
command -v sha256sum >/dev/null 2>&1 || die "sha256sum is required"
command -v install >/dev/null 2>&1 || die "install is required"
command -v flock >/dev/null 2>&1 || die "flock is required"

if [[ -f "$SERVICE_PATH" ]]; then
  exec_start="$(sed -nE 's/^ExecStart=//p' "$SERVICE_PATH" | head -n1)"
  exec_bin="${exec_start%% *}"
  if [[ "$INSTALL_DIR_EXPLICIT" != true && "$exec_bin" == */current ]]; then
    INSTALL_DIR="${exec_bin%/current}"
  fi
  if [[ "$STATE_DIR_EXPLICIT" != true && "$exec_start" =~ [[:space:]]--state-dir[[:space:]]([^[:space:]]+) ]]; then
    STATE_DIR="${BASH_REMATCH[1]}"
  fi
fi

BIN="$INSTALL_DIR/current"
[[ -e "$BIN" || -L "$BIN" ]] ||
  die "openflare-edge is not installed in ${INSTALL_DIR}; run install-openflare-edge.sh first"

HAS_SYSTEMD_SERVICE=false
if [[ -f "$SERVICE_PATH" ]] && command -v systemctl >/dev/null 2>&1; then
  HAS_SYSTEMD_SERVICE=true
fi

if [[ -z "$VERSION" ]]; then
  log "resolving latest ${CHANNEL} Edge release from ${REPO}"
  latest_canary=""
  for ((page = 1; ; page++)); do
    releases_json="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases?per_page=100&page=${page}")"
    mapfile -t release_tags < <(printf '%s' "$releases_json" | sed -nE 's/^[[:space:]]*"tag_name"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p')
    if [[ "$CHANNEL" == canary ]]; then
      candidate="$(printf '%s' "$releases_json" | canary_releases | LC_ALL=C sort -r | sed -n '1p')"
      if [[ "$candidate" > "$latest_canary" ]]; then
        latest_canary="$candidate"
        VERSION="${candidate#* }"
      fi
    else
      VERSION="$(printf '%s\n' "${release_tags[@]}" | grep -E '^edge-v[0-9]+(\.[0-9]+){2}$' | sort -Vr | sed -n '1p' || true)"
      if [[ -n "$VERSION" ]]; then break; fi
    fi
    if [[ ${#release_tags[@]} -lt 100 ]]; then break; fi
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

TMP_DIR="$(mktemp -d "/tmp/openflare-edge-update.XXXXXX")"
STAGED_BIN=""
ROLLBACK_DIR=""
ROLLBACK_REQUIRED=false
RESTORE_SERVICE=false
cleanup() {
  if [[ "$ROLLBACK_REQUIRED" == true && -n "$ROLLBACK_DIR" && -e "$ROLLBACK_DIR/current" ]]; then
    log "restoring the previous Edge executable"
    mv -Tf -- "$ROLLBACK_DIR/current" "$BIN" || log "could not restore the previous executable from $ROLLBACK_DIR/current"
  fi
  if [[ "$RESTORE_SERVICE" == true ]]; then
    log "restoring ${SERVICE_NAME}.service"
    if [[ -f "$TMP_DIR/service-owned-files" ]]; then
      xargs -0 -r chown -h -- "$old_uid" < "$TMP_DIR/service-owned-files" || log "could not restore service file ownership"
    fi
    if cp -a --remove-destination "$TMP_DIR/previous.service" "$SERVICE_PATH" && systemctl daemon-reload 9>&-; then
      systemctl start "$SERVICE_NAME" 9>&- || log "could not restart the restored service"
    else
      log "could not restore ${SERVICE_NAME}.service; backup retained at $TMP_DIR/previous.service"
      return
    fi
  elif [[ "$ROLLBACK_REQUIRED" == true && "$HAS_SYSTEMD_SERVICE" == true ]]; then
    systemctl restart "$SERVICE_NAME" 9>&- || log "could not restart restored service"
  fi
  if [[ -n "$ROLLBACK_DIR" ]]; then rm -rf -- "$ROLLBACK_DIR"; fi
  if [[ -n "$STAGED_BIN" ]]; then rm -f -- "$STAGED_BIN"; fi
  rm -rf -- "$TMP_DIR"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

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

exec 9>"$INSTALL_DIR/.install.lock"
flock -n 9 || die "another Edge installation or update holds $INSTALL_DIR/.install.lock"
STAGED_BIN="$INSTALL_DIR/.openflare-edge.new"
install -m 0755 "$PACKAGE_DIR/openflare-edge" "$STAGED_BIN"

if [[ "$HAS_SYSTEMD_SERVICE" == true ]]; then
  [[ "$EUID" == 0 ]] || die "run the systemd update as root"
  [[ "$STATE_DIR" == /* && "$STATE_DIR" != / && -d "$STATE_DIR" && ! -L "$STATE_DIR" ]] || die "invalid Edge state directory"
  mapfile -t exec_starts < <(sed -n 's/^ExecStart=//p' "$SERVICE_PATH")
  [[ ${#exec_starts[@]} == 1 && -n "${exec_starts[0]}" && "${exec_starts[0]}" != *\\ ]] || die "expected one ExecStart line in $SERVICE_PATH"
  installer="$PACKAGE_DIR/scripts/install-openflare-edge.sh"
  if ! grep -Eq '^[[:xdigit:]]{64}[[:space:]]+\*?scripts/install-openflare-edge\.sh$' "$PACKAGE_DIR/SHA256SUMS"; then
    installer="$TMP_DIR/install-openflare-edge.sh"
    curl -fsSL -o "$installer" "https://raw.githubusercontent.com/${REPO}/main/scripts/install-openflare-edge.sh"
  fi
  bash "$installer" --render-systemd-unit "$STATE_DIR" "${exec_starts[0]}" > "$TMP_DIR/openflare-edge.service" 9>&-
  old_user="$(systemctl show "$SERVICE_NAME" -p User --value)"
  old_uid="$(id -u "${old_user:-root}")"
  if ! id openflare >/dev/null 2>&1; then
    useradd --system --user-group --no-create-home --shell /usr/sbin/nologin openflare 9>&-
  fi
  service_uid="$(id -u openflare)"
  [[ "$service_uid" != 0 && "$old_uid" != 0 ]] || die "Edge requires an unprivileged service account"
  cp -a -- "$SERVICE_PATH" "$TMP_DIR/previous.service"
  ROLLBACK_DIR="$(mktemp -d "$INSTALL_DIR/.rollback.XXXXXX")"
  cp -a -- "$BIN" "$ROLLBACK_DIR/current"
  ROLLBACK_REQUIRED=true
  log "stopping ${SERVICE_NAME}"
  systemctl stop "$SERVICE_NAME" 9>&- || die "could not stop ${SERVICE_NAME}"
  RESTORE_SERVICE=true
  install -m 0644 "$TMP_DIR/openflare-edge.service" "${SERVICE_PATH}.tmp"
  mv -Tf -- "${SERVICE_PATH}.tmp" "$SERVICE_PATH"
  systemctl daemon-reload 9>&-
  [[ "$(systemctl show "$SERVICE_NAME" -p User --value)" == openflare &&
    "$(systemctl show "$SERVICE_NAME" -p Group --value)" == openflare ]] ||
    die "a systemd override sets a different Edge service account"
  if [[ "$old_uid" != "$service_uid" ]]; then
    find -P "$STATE_DIR" -xdev -uid "$old_uid" -print0 > "$TMP_DIR/service-owned-files"
    xargs -0 -r chown -h -- openflare < "$TMP_DIR/service-owned-files"
  fi
fi

log "replacing ${BIN} with ${VERSION}"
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

if [[ "$HAS_SYSTEMD_SERVICE" == true ]]; then
  log "starting ${SERVICE_NAME}"
  if ! systemctl start "$SERVICE_NAME" 9>&- || ! systemctl is-active --quiet "$SERVICE_NAME"; then
    journalctl -u "$SERVICE_NAME" -n 50 --no-pager 9>&- || true
    die "${SERVICE_NAME} did not start cleanly with ${VERSION}; rolled back"
  fi
  RESTORE_SERVICE=false
  ROLLBACK_REQUIRED=false
else
  log "restart your openflare-edge process manually"
fi

log "updated to ${VERSION} at ${BIN}"
