#!/usr/bin/env bash
set -euo pipefail

repo=Rain-kl/OpenFlare
service=openflare-compute
install_dir=/opt/openflare-compute
config_dir=/etc/openflare-compute
run_dir=/run/openflare-compute
unit=/etc/systemd/system/openflare-compute.service
binary="$install_dir/openflare-compute"
channel=stable
version=
mode=install
server_url=
token_file=
service_user=openflare
runtime_args=()
stable_pattern='^compute-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
release_pattern="${stable_pattern%?}(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$"

log() { printf '[openflare-compute] %s\n' "$*"; }
die() { printf '[openflare-compute] %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Install or update the OpenFlare Compute systemd service (Linux amd64/arm64).

Usage:
  install-openflare-compute.sh [--install-or-update] [canary | --version TAG] \
    --server-url URL --token-file PATH [-- COMPUTE_ARGS...]
  install-openflare-compute.sh --update [canary | --version TAG]

The default channel is stable. Pass runtime options such as --direct-listen,
--direct-url, --tls-cert, --tls-key, or --host-fingerprint after --.
--install-or-update uses the installation arguments only on a new host.
Update refreshes the managed systemd unit and preserves its startup arguments and node token.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    canary|--canary) channel=canary; shift ;;
    --install-or-update) mode=auto; shift ;;
    --update) mode=update; shift ;;
    --version) version="${2:?--version requires a release tag}"; shift 2 ;;
    --server-url) server_url="${2:?--server-url requires a URL}"; shift 2 ;;
    --token-file) token_file="${2:?--token-file requires a path}"; shift 2 ;;
    --) shift; runtime_args=("$@"); break ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

compute_release_candidates() {
  awk -F '"' -v arch="$arch" '
    /^  \{$/ { tag = draft = prerelease = published = ""; in_assets = has_asset = 0; next }
    /^    "tag_name": / { tag = $4 }
    /^    "draft": false,?$/ { draft = "false" }
    /^    "prerelease": true,?$/ { prerelease = "true" }
    /^    "prerelease": false,?$/ { prerelease = "false" }
    /^    "published_at": / { published = $4 }
    /^    "assets": \[$/ { in_assets = 1; next }
    in_assets && /^      \{$/ { asset_name = asset_state = ""; next }
    in_assets && /^        "name": / { asset_name = $4; next }
    in_assets && /^        "state": / { asset_state = $4; next }
    in_assets && /^      \},?$/ {
      expected = "openflare-compute_" tag "_linux_" arch ".tar.gz"
      if (asset_name == expected && asset_state == "uploaded") has_asset = 1
      next
    }
    in_assets && /^    \],?$/ { in_assets = 0; next }
    /^  \},?$/ {
      if (draft == "false" && published != "" && has_asset) {
        if (prerelease == "true" && tag ~ /^compute-v[0-9]+\.[0-9]+\.[0-9]+-canary\.[0-9]+$/) {
          print published, tag, prerelease
        } else if (prerelease == "false" && tag ~ /^compute-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/) {
          print published, tag, prerelease
        }
      }
    }
  '
}

if [[ -n "$version" ]]; then
  [[ "$version" =~ $release_pattern ]] || die "invalid Compute release tag: $version"
  [[ "$channel" == stable ]] || die "use either canary or --version"
fi
if [[ "$mode" != update ]]; then
  [[ "$server_url" == https://* || "$server_url" == http://* ]] || die "--server-url must be an HTTP or HTTPS URL"
  [[ -f "$token_file" && -s "$token_file" ]] || die "--token-file must point to a nonempty node token file"
else
  [[ -z "$server_url" && -z "$token_file" && ${#runtime_args[@]} == 0 ]] ||
    die "update uses the existing node configuration"
fi

[[ "$EUID" == 0 ]] || die "run this script as root"
case "$(uname -s):$(uname -m)" in
  Linux:x86_64) arch=amd64 ;;
  Linux:aarch64) arch=arm64 ;;
  *) die "requires amd64 or arm64 Linux" ;;
esac
for dependency in curl flock sha256sum systemctl tar; do
  command -v "$dependency" >/dev/null || die "$dependency is required"
done

resolve_version() {
  local page=1 json candidates release_tags
  while :; do
    json="$(curl -fsSL "https://api.github.com/repos/$repo/releases?per_page=100&page=$page")" || return
    candidates="$(printf '%s' "$json" | compute_release_candidates)"
    if [[ -n "$candidates" ]]; then printf '%s\n' "$candidates"; fi
    mapfile -t release_tags < <(printf '%s' "$json" | sed -nE 's/^[[:space:]]*"tag_name"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p')
    if (( ${#release_tags[@]} < 100 )); then break; fi
    page=$((page + 1))
  done
}

if [[ -z "$version" ]]; then
  candidates="$(resolve_version)"
  if [[ "$channel" == canary ]]; then
    version="$(LC_ALL=C sort -r <<< "$candidates" | awk 'NR == 1 { print $2 }')"
  else
    version="$(awk '$3 == "false" { print $2 }' <<< "$candidates" | LC_ALL=C sort -Vr | sed -n '1p')"
  fi
  [[ -n "$version" ]] || die "no $channel Compute release found for $arch"
fi

download="$(mktemp -d)"
stage=
restore=false
cleanup() {
  if [[ "$restore" == true ]]; then
    log "restoring the previous Compute binary and systemd unit"
    if systemctl stop "$service" 9>&- &&
      { [[ "$stage/previous" -ef "$binary" ]] || mv -Tf "$stage/previous" "$binary"; } &&
      cp -a --remove-destination "$stage/previous.service" "$unit" &&
      chgrp "$previous_config_group" "$config_dir" &&
      chown "$previous_token_owner" "$config_dir/node.token" &&
      systemctl daemon-reload 9>&-; then
      systemctl restart "$service" 9>&- || log "could not restart the restored service"
    else
      log "could not restore the previous Compute installation; remaining backup in $stage"
      stage=
    fi
  fi
  rm -rf -- "$download"
  if [[ -n "$stage" ]]; then rm -rf -- "$stage"; fi
}
trap cleanup EXIT
trap 'exit 1' INT TERM

package="openflare-compute_${version}_linux_${arch}"
log "downloading $package"
release_json="$(curl -fsSL "https://api.github.com/repos/$repo/releases/tags/$version")"
release_tag="$(printf '%s' "$release_json" | grep -m1 '"tag_name"' | sed -E 's/.*"tag_name"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/')"
[[ "$release_tag" == "$version" ]] || die "Compute release tag mismatch: $version"
asset="$package.tar.gz"
if ! printf '%s' "$release_json" | grep -Fq "\"name\": \"$asset\""; then
  die "release archive not found for $arch: $asset"
fi
curl -fsSL "https://github.com/$repo/releases/download/$version/$package.tar.gz" -o "$download/release.tar.gz"
tar -xzf "$download/release.tar.gz" -C "$download" \
  "$package/openflare-compute" "$package/VERSION" "$package/SHA256SUMS" "$package/scripts/install-openflare-compute.sh"
source_dir="$download/$package"
[[ "$(cat "$source_dir/VERSION")" == "$version" ]] || die "release archive version mismatch"
(cd "$source_dir" && sha256sum -c SHA256SUMS)
[[ "$("$source_dir/openflare-compute" --version)" == "openflare-compute ${version#compute-v}" ]] ||
  die "Compute binary version mismatch"

install -d -m 0755 "$install_dir"
exec 9>"$install_dir/.install.lock"
flock -n 9 || die "another Compute installation or update is in progress"
if [[ "$mode" == auto ]]; then
  if [[ -e "$unit" || -L "$unit" ]]; then
    mode=update
    log "updating Compute with the existing node configuration"
  else
    mode=install
  fi
fi
stage="$(mktemp -d "$install_dir/.install.XXXXXX")"
install -m 0755 "$source_dir/openflare-compute" "$stage/openflare-compute"

if ! id "$service_user" >/dev/null 2>&1; then
  useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$service_user" 9>&-
fi
uid="$(id -u "$service_user")"
gid="$(id -g "$service_user")"
[[ "$uid" != 0 ]] || die "Compute requires an unprivileged service account"

install_credentials() {
  # The ':' prefix disables environment substitution in ExecStart. Quote
  # each argument independently and keep systemd specifiers literal.
  local argument
  exec_start=":$binary --control-socket $run_dir/control.sock --socket $run_dir/function.sock --token-file $config_dir/node.token"
  for argument in --server-url "$server_url" "${runtime_args[@]}"; do
    [[ "$argument" != *[[:cntrl:]]* ]] || die "Compute arguments cannot contain control characters"
    argument="${argument//\\/\\\\}"
    argument="${argument//\"/\\\"}"
    argument="${argument//%/%%}"
    exec_start+=" \"$argument\""
  done

  install -d -m 0750 -o root -g "$gid" "$config_dir"
  if [[ "$token_file" -ef "$config_dir/node.token" ]]; then
    chmod 0600 "$config_dir/node.token"
    chown "$uid:$gid" "$config_dir/node.token"
  else
    install -m 0600 -o "$uid" -g "$gid" "$token_file" "$config_dir/node.token"
  fi
}

write_service() {
  local exec_start="$1"
  cat > "$stage/compute.service" <<EOF
[Unit]
Description=OpenFlare Compute
Wants=network-online.target
After=network-online.target

[Service]
Type=exec
User=$service_user
Group=$service_user
RuntimeDirectory=openflare-compute
RuntimeDirectoryMode=0700
WorkingDirectory=$run_dir
ExecStart=$exec_start
Restart=on-failure
RestartSec=3s
UMask=0077
LimitCORE=0
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict

[Install]
WantedBy=multi-user.target
EOF
  install -m 0644 "$stage/compute.service" "${unit}.tmp"
  mv -Tf "${unit}.tmp" "$unit"
  systemctl daemon-reload 9>&-
  [[ "$(systemctl show "$service" -p User --value)" == "$service_user" &&
    "$(systemctl show "$service" -p Group --value)" == "$service_user" ]] ||
    die "a systemd override sets a different Compute service account"
}

wait_for_compute() {
  local deadline=$((SECONDS + 15))
  while (( SECONDS < deadline )); do
    if [[ -S "$run_dir/control.sock" ]] && systemctl is-active --quiet "$service" 9>&-; then return 0; fi
    sleep 0.5
  done
  return 1
}

if [[ "$mode" == install ]]; then
  [[ ! -e "$unit" ]] || die "Compute is already installed. Use --update."
  install_credentials
else
  [[ -f "$unit" && -x "$binary" ]] || die "install the Compute systemd service first"
  mapfile -t exec_starts < <(sed -n 's/^ExecStart=//p' "$unit")
  [[ ${#exec_starts[@]} == 1 && -n "${exec_starts[0]}" && "${exec_starts[0]}" != *\\ ]] || die "expected one ExecStart line in $unit"
  exec_start="${exec_starts[0]}"
  [[ -d "$config_dir" && ! -L "$config_dir" && -f "$config_dir/node.token" && ! -L "$config_dir/node.token" ]] ||
    die "the existing Compute configuration directory and token file are required"
  previous_config_group="$(stat -c %g "$config_dir")"
  previous_token_owner="$(stat -c '%u:%g' "$config_dir/node.token")"
  ln "$binary" "$stage/previous"
  cp -a "$unit" "$stage/previous.service"
  systemctl stop "$service" 9>&-
  restore=true
  chgrp "$gid" "$config_dir"
  chown "$uid:$gid" "$config_dir/node.token"
fi

write_service "$exec_start"
mv -Tf "$stage/openflare-compute" "$binary"
if ! systemctl start "$service" 9>&- || ! wait_for_compute; then
  if [[ "$mode" == install ]]; then
    systemctl stop "$service" 9>&-
    unlink "$unit"
    systemctl daemon-reload 9>&-
  fi
  die "Compute failed to start. See journalctl -u $service."
fi
restore=false
if [[ "$mode" == install ]]; then systemctl enable "$service" 9>&-; fi
install -m 0755 "$source_dir/scripts/install-openflare-compute.sh" "$stage/install-openflare-compute.sh"
mv -Tf "$stage/install-openflare-compute.sh" "$install_dir/install-openflare-compute.sh"
log "$service is running $version"
