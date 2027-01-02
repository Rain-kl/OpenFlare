#!/usr/bin/env bash
# Unified shell entrypoint for downloading OpenFlare-Data release assets.
# Core download, retry, verification, and manifest logic lives in tools/fetch-resource (Go).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

if [[ -n "${FETCH_RESOURCE_BIN:-}" ]]; then
  exec "$FETCH_RESOURCE_BIN" "$@"
fi

for candidate in \
  "${SCRIPT_DIR}/fetch-resource" \
  "${ROOT}/fetch-resource" \
  "${ROOT}/bin/fetch-resource"; do
  if [[ -x "$candidate" ]]; then
    exec "$candidate" "$@"
  fi
done

if command -v go >/dev/null 2>&1 && [[ -f "${ROOT}/tools/fetch-resource/cmd/fetch-resource/main.go" ]]; then
  tmp_bin="$(mktemp "${TMPDIR:-/tmp}/fetch-resource.XXXXXX")"
  cleanup() {
    rm -f -- "$tmp_bin"
  }
  trap cleanup EXIT
  # Build in a temp path so relative flags (e.g. --out-dir) keep resolving against the caller's cwd.
  (cd "$ROOT" && go build -o "$tmp_bin" ./tools/fetch-resource/cmd/fetch-resource)
  "$tmp_bin" "$@"
  exit $?
fi

echo "[fetch-resource] ERROR: neither prebuilt fetch-resource binary nor Go toolchain found" >&2
exit 1
