#!/bin/sh
set -eu

if [ "$#" -gt 0 ]; then
  exec openflare-edge "$@"
fi

: "${OPENFLARE_EDGE_SERVER_URL:?OPENFLARE_EDGE_SERVER_URL is required}"
state_dir="${OPENFLARE_EDGE_STATE_DIR:-/var/lib/openflare-edge}"
token_file="${OPENFLARE_EDGE_TOKEN_FILE:-/run/secrets/openflare-edge-token}"
tls_listen="${OPENFLARE_EDGE_TLS_LISTEN:-0.0.0.0:8443}"

umask 077
mkdir -p "$state_dir"
rm -f "$state_dir/ready.json"
if [ -n "${OPENFLARE_EDGE_TOKEN:-}" ]; then
  if [ -n "${OPENFLARE_EDGE_TOKEN_FILE:-}" ]; then
    printf '%s\n' 'Specify either OPENFLARE_EDGE_TOKEN or OPENFLARE_EDGE_TOKEN_FILE.' >&2
    exit 1
  fi
  token_file="$(mktemp "$state_dir/.bootstrap-token.XXXXXX")"
  printf '%s\n' "$OPENFLARE_EDGE_TOKEN" > "$token_file"
  mv -f "$token_file" "$state_dir/bootstrap-token"
  token_file="$state_dir/bootstrap-token"
  unset OPENFLARE_EDGE_TOKEN
fi

set -- run --server-url "$OPENFLARE_EDGE_SERVER_URL" \
  --state-dir "$state_dir" --token-type "${OPENFLARE_EDGE_TOKEN_TYPE:-discovery}" \
  --token-file "$token_file" --http-listen "${OPENFLARE_EDGE_HTTP_LISTEN:-0.0.0.0:8080}"
# Only upgrade the image defaults. Explicit binds keep their original scope.
if [ -z "${OPENFLARE_EDGE_HTTP_LISTEN:-}" ] && [ -z "${OPENFLARE_EDGE_TLS_LISTEN:-}" ]; then
  set -- "$@" --auto-dual-stack
elif [ "${OPENFLARE_EDGE_HTTP_LISTEN:-}" = 0.0.0.0:80 ] && [ "$tls_listen" = 0.0.0.0:443 ]; then
  set -- "$@" --keep-ipv4-listeners
fi
if [ "$tls_listen" != none ]; then
  set -- "$@" --tls-listen "$tls_listen"
fi
if [ -n "${OPENFLARE_EDGE_HTTP3_LISTEN:-}" ]; then
  if [ "$tls_listen" = none ]; then
    printf '%s\n' 'HTTP/3 requires an enabled HTTPS/TCP listener.' >&2
    exit 1
  fi
  set -- "$@" --http3-listen "$OPENFLARE_EDGE_HTTP3_LISTEN"
  if [ -n "${OPENFLARE_EDGE_HTTP3_ADVERTISE_PORT:-}" ]; then
    set -- "$@" --http3-advertise-port "$OPENFLARE_EDGE_HTTP3_ADVERTISE_PORT"
  fi
elif [ -n "${OPENFLARE_EDGE_HTTP3_ADVERTISE_PORT:-}" ]; then
  printf '%s\n' 'HTTP/3 advertised port requires an enabled HTTP/3 listener.' >&2
  exit 1
fi
if [ -n "${OPENFLARE_EDGE_OFFLINE_TLS_KEY_FILE:-}" ]; then
  set -- "$@" --offline-tls-key-file "$OPENFLARE_EDGE_OFFLINE_TLS_KEY_FILE"
fi
if [ -n "${OPENFLARE_EDGE_OFFLINE_TLS_LEASE_SECS:-}" ]; then
  set -- "$@" --offline-tls-lease-secs "$OPENFLARE_EDGE_OFFLINE_TLS_LEASE_SECS"
fi
exec openflare-edge "$@"
