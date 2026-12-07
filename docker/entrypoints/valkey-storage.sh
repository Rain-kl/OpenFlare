#!/bin/sh
# Valkey persistence selection for the upstream Compose stacks.
# Keep the persistent default and never silently sacrifice Asynq queues.
set -eu

mode="${OPENFLARE_VALKEY_MODE:-AOF}"
case "$mode" in
  AOF|MEMORY) ;;
  *)
    printf '%s\n' 'OPENFLARE_VALKEY_MODE must be AOF or MEMORY.' >&2
    exit 2
    ;;
esac

if [ "${1:-}" = healthcheck ]; then
  if [ -n "${REDIS_PASSWORD:-}" ]; then
    REDISCLI_AUTH="$REDIS_PASSWORD"
    export REDISCLI_AUTH
  fi
  [ "$(valkey-cli --raw ping)" = PONG ] || exit 1
  if [ "$mode" = AOF ]; then
    persistence=$(valkey-cli --raw info persistence) || exit 1
    printf '%s\n' "$persistence" | tr -d '\r' | grep -qx 'aof_last_write_status:ok' || exit 1
  fi
  exit 0
fi

case "$mode" in
  AOF)
    # Match the existing production/default Valkey behavior.
    set -- --appendonly yes
    ;;
  MEMORY)
    # Explicit memory mode drops queues and sessions at restart.
    # Default memory cap is 2048 MiB; explicit zero disables the cap.
    limit="${OPENFLARE_VALKEY_MAXMEMORY_MIB:-2048}"
    case "$limit" in
      *[!0-9]*|??????*)
        printf '%s\n' 'OPENFLARE_VALKEY_MAXMEMORY_MIB must be a whole number of MiB.' >&2
        exit 2
        ;;
    esac
    if [ "$limit" -ne 0 ] && { [ "$limit" -lt 64 ] || [ "$limit" -gt 65536 ]; }; then
      printf '%s\n' 'OPENFLARE_VALKEY_MAXMEMORY_MIB must be 0 (unlimited) or between 64 and 65536.' >&2
      exit 2
    fi
    # A unique empty tmpfs directory prevents both accidental RDB loading
    # and the official entrypoint's ownership fixups traversing unrelated
    # /dev/shm files. Never read or alter an existing /data AOF.
    # A finite noeviction cap rejects writes instead of evicting queue keys.
    # With a zero cap, Valkey may exhaust container/host memory.
    runtime_dir=$(mktemp -d /dev/shm/openflare-valkey.XXXXXX)
    cd "$runtime_dir"
    if [ "$limit" -eq 0 ]; then
      memory_limit=0
    else
      memory_limit="${limit}mb"
    fi
    set -- --appendonly no --save '' --dir "$runtime_dir" \
      --maxmemory "$memory_limit" --maxmemory-policy noeviction
    ;;
esac

if [ -n "${REDIS_PASSWORD:-}" ]; then
  set -- "$@" --requirepass "$REDIS_PASSWORD"
fi

# The official image's first entrypoint receives /bin/sh. Re-enter it with
# valkey-server as argv[1] to retain its privilege drop to the Valkey user.
exec docker-entrypoint.sh valkey-server "$@"
