#!/bin/sh
# Protect the existing AOF volume. Quarantine only confirmed corruption.
set -eu

# The quarantine/reconciliation wrapper operates only on persistent AOF.
# Never silently override an explicit MEMORY selection from the base Compose.
if [ "${OPENFLARE_VALKEY_MODE:-AOF}" != AOF ]; then
    echo '[valkey-lifecycle] recovery overlay requires OPENFLARE_VALKEY_MODE=AOF' >&2
    exit 2
fi

# Stop below 5% or 1 GiB, resume above 6% and 2 GiB.
# Reserve both rewrite/shutdown headroom and hysteresis on a shared filesystem.
space_ok() {
    stats=$(df -Pk .) || return 1
    printf '%s\n' "$stats" | awk -v mode="$1" '
        NR == 2 && $2 ~ /^[0-9]+$/ && $4 ~ /^[0-9]+$/ {
            min = (mode == "resume" ? 2097152 : 1048576)
            pct = (mode == "resume" ? 0.06 : 0.05)
            if ($2 * pct > min) min = $2 * pct
            ok = ($4 >= min)
        }
        END { exit !ok }
    '
}

if [ "${1:-}" = healthcheck ]; then
    space_ok stop || exit 1
    [ "$(valkey-cli --raw ping)" = PONG ] || exit 1
    persistence=$(valkey-cli --raw info persistence) || exit 1
    printf '%s\n' "$persistence" | tr -d '\r' | grep -qx 'aof_last_write_status:ok' || exit 1
    printf '%s\n' "$persistence" | tr -d '\r' | grep -qx 'rdb_last_bgsave_status:ok'
    exit
fi

# The fixed paths are the native Valkey defaults in this dedicated /data volume.
pending=./.openflare-recovery-pending
recovery_key=openflare:valkey:recovery
recovery_socket="$(pwd)/.openflare-recovery.sock"

pid=
stop() {
    trap '' TERM INT
    if [ -n "$pid" ]; then
        kill -TERM "$pid" 2>/dev/null || :
        wait "$pid" || exit $?
    fi
    exit 0
}
trap stop TERM INT

wait_for_space() {
    if space_ok "$1"; then return; fi
    echo '[valkey-lifecycle] disk reserve below threshold; waiting without starting Valkey' >&2
    until space_ok resume; do sleep 5; done
    echo '[valkey-lifecycle] disk reserve restored' >&2
}

# Only explicit format/checksum failures permit reset. Missing files, I/O,
# permission errors and unsupported formats are not proof of corruption.
confirmed_corruption() {
    if [ -f appendonlydir/appendonly.aof.manifest ]; then
        checker=valkey-check-aof
        file=appendonlydir/appendonly.aof.manifest
    elif [ -f appendonly.aof ]; then
        checker=valkey-check-aof
        file=appendonly.aof
    elif [ -f dump.rdb ]; then
        checker=valkey-check-rdb
        file=dump.rdb
    else
        return 1
    fi
    if report=$("$checker" "$file" 2>&1); then return 1; fi
    # A generic "is not valid" can also follow a short read caused by EIO.
    # Quarantine only explicit format/signature/checksum or RESP prefix errors.
    printf '%s\n' "$report" | grep -Eq '^AOF .* format error|Invalid AOF manifest file format|RDB CRC error|Wrong signature trying to load DB from file' ||
        printf '%s\n' "$report" | grep -Eq "^0x[[:xdigit:] ]+: Expected prefix '[*$]', got: '[^']+'$"
}

# A completed quarantine marker proves that any files back at the active
# paths belong only to an unpublished recovery attempt. Preserve these files
# separately on resume; never overwrite the original quarantined store.
quarantine_unpublished_store() {
    attempt=
    for file in appendonlydir appendonly.aof dump.rdb; do
        if [ -e "$file" ]; then
            if [ -z "$attempt" ]; then
                attempt=$(mktemp -d "$pending/recovery-attempt.XXXXXX") || return 1
            fi
            mv "$file" "$attempt/$file" || return 1
        fi
    done
    if [ -n "$attempt" ]; then
        sync "$attempt" "$pending" . || return 1
        echo "[valkey-lifecycle] preserved unpublished recovery attempt in $attempt" >&2
    fi
}

# A recovery is resumable: all old files are moved before the new store is
# initialized. No TCP listener is exposed until the reset event is durable.
recover() {
    wait_for_space resume
    if [ ! -d "$pending" ]; then
        mkdir -m 700 "$pending" || return 1
        sync "$pending" . || return 1
    fi
    if [ ! -f "$pending/quarantined" ]; then
        for file in appendonlydir appendonly.aof dump.rdb; do
            if [ -e "$file" ]; then
                [ ! -e "$pending/$file" ] || return 1
                mv "$file" "$pending/$file" || return 1
            fi
        done
        sync "$pending" . || return 1
        touch "$pending/quarantined" || return 1
        sync "$pending/quarantined" "$pending" || return 1
    else
        quarantine_unpublished_store || return 1
    fi
    if [ ! -s "$pending/event" ]; then
        # The random directory name is reserved once and reused on interruption.
        archive=$(mktemp -d ./.openflare-quarantine.XXXXXX) || return 1
        printf '%s\n' "$archive" > "$pending/event.tmp" || return 1
        sync "$pending/event.tmp" || return 1
        mv "$pending/event.tmp" "$pending/event" || return 1
        sync "$pending" . || return 1
    fi
    archive=$(cat "$pending/event") || return 1
    case "$archive" in
        ./.openflare-quarantine.??????) ;;
        *) return 1 ;;
    esac
    [ -d "$archive" ] || return 1
    # The upstream entrypoint still owns uid/gid initialization.
    docker-entrypoint.sh valkey-server --appendonly yes --aof-load-truncated no \
        --shutdown-on-sigterm nosave --port 0 --unixsocket "$recovery_socket" \
        --unixsocketperm 700 &
    pid=$!
    attempts=0
    until [ "$(timeout 3 valkey-cli -s "$recovery_socket" --raw ping 2>/dev/null || :)" = PONG ]; do
        if ! kill -0 "$pid" 2>/dev/null || [ "$attempts" -ge 60 ]; then
            return 1
        fi
        attempts=$((attempts + 1))
        sleep 1
    done
    [ "$(timeout 5 valkey-cli -s "$recovery_socket" -e --raw SET "$recovery_key" "$archive")" = OK ] || return 1
    timeout 30 valkey-cli -s "$recovery_socket" -e SHUTDOWN NOSAVE || return 1
    wait "$pid" || return 1
    pid=
    sync appendonlydir . || return 1
    # A successful SET and shutdown do not prove the event was durably
    # persisted. Reload the private AOF from disk before publishing it.
    docker-entrypoint.sh valkey-server --appendonly yes --aof-load-truncated no \
        --shutdown-on-sigterm nosave --port 0 --unixsocket "$recovery_socket" \
        --unixsocketperm 700 &
    pid=$!
    attempts=0
    until [ "$(timeout 3 valkey-cli -s "$recovery_socket" --raw ping 2>/dev/null || :)" = PONG ]; do
        if ! kill -0 "$pid" 2>/dev/null || [ "$attempts" -ge 60 ]; then
            return 1
        fi
        attempts=$((attempts + 1))
        sleep 1
    done
    actual=$(timeout 5 valkey-cli -s "$recovery_socket" -e --raw GET "$recovery_key") || return 1
    if [ "$actual" != "$archive" ]; then
        echo '[valkey-lifecycle] recovery event missing from reloaded AOF; refusing publication' >&2
        return 1
    fi
    timeout 30 valkey-cli -s "$recovery_socket" -e SHUTDOWN NOSAVE || return 1
    wait "$pid" || return 1
    pid=
    sync appendonlydir . || return 1
    # Keep the original persistence and event together, on the same filesystem.
    # An empty reserved archive is replaced atomically by the pending directory.
    mv -T "$pending" "$archive" || return 1
    sync . || return 1
    echo "[valkey-lifecycle] corruption recovery complete; original files quarantined in $archive" >&2
}

recovery_failed() {
    echo '[valkey-lifecycle] recovery failed; retaining quarantine and pending state' >&2
    if [ -n "$pid" ]; then
        kill -TERM "$pid" 2>/dev/null || :
        wait "$pid" || :
    fi
    sleep 30
    exit 1
}

wait_for_space stop
if [ -d "$pending" ]; then
    recover || recovery_failed
fi
while :; do
    # Keep upstream user/volume initialization and native AOF recovery.
    docker-entrypoint.sh valkey-server --appendonly yes \
        --shutdown-on-sigterm nosave --aof-load-truncated no &
    pid=$!
    pressure=false
    while kill -0 "$pid" 2>/dev/null; do
        if ! space_ok stop; then
            if [ "$pressure" = false ]; then
                echo '[valkey-lifecycle] disk reserve low; leaving Valkey running to preserve buffered AOF writes' >&2
                pressure=true
            fi
        elif [ "$pressure" = true ]; then
            echo '[valkey-lifecycle] disk reserve restored' >&2
            pressure=false
        fi
        # Never proactively terminate a live broker under ENOSPC. Valkey may
        # exit 0 even when it cannot flush previously acknowledged AOF writes.
        sleep 5
    done
    status=0
    wait "$pid" || status=$?
    pid=
    if [ "$status" -ne 0 ]; then
        if confirmed_corruption; then
            echo '[valkey-lifecycle] confirmed persistence corruption; entering quarantine recovery' >&2
            recover || recovery_failed
        else
            # Unknown failure: keep every byte, and avoid a fast restart loop.
            sleep 30
            exit "$status"
        fi
    else
        # Explicit clean stops are managed by the caller. Restart only after
        # a non-zero fault with confirmed corruption and reconciled ownership.
        exit 0
    fi
    wait_for_space resume
done
