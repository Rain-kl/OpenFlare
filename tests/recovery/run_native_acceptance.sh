#!/bin/sh
# Native Control Plane and Valkey acceptance; no Docker or live services.
set -eu
tests=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
source_dir=$(CDPATH='' cd -- "$tests/../.." && pwd)
: "${VALKEY_TEST_BIN:?directory containing Valkey 8.0.11 binaries}"
: "${POSTGRES_TEST_BIN:?directory containing PostgreSQL 17 binaries}"
: "${POSTGRES_TEST_SHARE:?PostgreSQL 17 share directory}"
test "$(id -u)" -ne 0
if [ -n "${OPENFLARE_TEST_EDGE_BIN:-}" ]; then
    test -x "$OPENFLARE_TEST_EDGE_BIN"
fi
for cmd in postgres initdb pg_ctl psql createdb; do
    test -x "$POSTGRES_TEST_BIN/$cmd"
done
for cmd in valkey-server valkey-cli valkey-check-aof valkey-check-rdb; do
    test -x "$VALKEY_TEST_BIN/$cmd"
done
out=$(mktemp -d "${TMPDIR:-/tmp}/openflare-native-acceptance.XXXXXX")
trap 'rm -rf -- "$out"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
export CGO_ENABLED=0 GOMAXPROCS=2 PYTHONDONTWRITEBYTECODE=1
(
    cd "$source_dir"
    go build -tags sqlite_modernc -p 2 -ldflags='-s -w' -o "$out/openflare-server" ./cmd/server
)
"${NATIVE_TEST_CC:-cc}" -shared -fPIC -Wall -Wextra -Werror -O2 \
    "$tests/inject_aof_enospc.c" -o "$out/inject_aof_enospc.so"
export OPENFLARE_TEST_BIN="$out/openflare-server"
export OPENFLARE_TEST_ENOSPC_SO="$out/inject_aof_enospc.so"
export OPENFLARE_TEST_POSTGRES=1
python3 -u "$tests/test_valkey_lifecycle.py" -v
echo NATIVE_ACCEPTANCE=PASS
