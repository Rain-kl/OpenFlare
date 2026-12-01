#!/usr/bin/env bash
set -euo pipefail

die() { printf '[openflare] %s\n' "$*" >&2; exit 1; }
[[ "$EUID" == 0 ]] || die "run this script as root"
[[ $# == 0 ]] || die "usage: migrate-openflare-runtime-user.sh"

if ! id openflare >/dev/null 2>&1; then
  useradd --system --user-group --no-create-home --shell /usr/sbin/nologin openflare
fi
[[ "$(id -u openflare)" != 0 ]] || die "openflare must be an unprivileged user"

transfer_state() {
  local path="$1" old_uid="$2"
  [[ "$path" == /* && "$path" != / && ! -L "$path" && -d "$path" ]] ||
    die "invalid state directory: $path"
  # Transfer files owned by the previous service, preserving root-owned files
  # and avoiding symlink target traversal or separate mounted filesystems.
  find -P "$path" -xdev -uid "$old_uid" -exec chown -h openflare:openflare -- {} +
}

for service in openflare-compute openflare-edge openflare-relay openflared openflare-dns; do
  unit="$service.service"
  [[ "$(systemctl show "$unit" -p LoadState --value)" == loaded ]] || continue
  old_user="$(systemctl show "$unit" -p User --value)"
  [[ "$old_user" != openflare ]] || continue
  [[ -n "$old_user" ]] || die "$unit has no configured service user"
  old_uid="$(id -u "$old_user")" || die "$unit user does not exist"
  [[ "$old_uid" != 0 ]] || die "$unit must already run as an unprivileged user"
  if [[ "$old_user" != "$service" && "$service" != openflare-compute ]]; then
    die "$unit uses a custom account. Migrate its state and unit explicitly."
  fi

  paths=()
  if [[ "$service" == openflare-compute ]]; then
    paths+=(/etc/openflare-compute)
  else
    paths+=("$(systemctl show "$unit" -p WorkingDirectory --value)")
    if [[ "$service" == openflare-dns ]]; then
      read -ra write_paths <<< "$(systemctl show "$unit" -p ReadWritePaths --value)"
      for path in "${write_paths[@]}"; do
        if [[ "$path" != "${paths[0]}" && "$path" != "${paths[0]}/"* ]]; then
          paths+=("$path")
        fi
      done
    fi
  fi
  for path in "${paths[@]}"; do
    [[ "$path" == /* && "$path" != / && ! -L "$path" && -d "$path" ]] ||
      die "invalid state directory for $unit: $path"
  done

  active=false
  if systemctl is-active --quiet "$unit"; then
    active=true
    systemctl stop "$unit"
  fi
  for path in "${paths[@]}"; do
    transfer_state "$path" "$old_uid"
  done
  if [[ "$service" == openflare-compute ]]; then
    chgrp openflare /etc/openflare-compute
  fi

  overrides="/etc/systemd/system/$unit.d"
  install -d -m 0755 "$overrides"
  printf '[Service]\nUser=openflare\nGroup=openflare\n' > "$overrides/90-openflare-runtime-user.conf"
  systemctl daemon-reload
  [[ "$(systemctl show "$unit" -p User --value)" == openflare ]] ||
    die "another systemd override is setting the user for $unit"
  if [[ "$active" == true ]]; then
    systemctl start "$unit"
  fi
  printf '[openflare] migrated %s to openflare\n' "$unit"
done
