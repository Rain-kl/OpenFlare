#!/bin/sh
# Linux native. Run from the repository root; the full gate requires the x86_64 conformance venv.
set -eu
case "${1:-}" in
  '') runtime_only=0 ;;
  --runtime-only) runtime_only=1 ;;
  *) printf 'usage: %s [--runtime-only]\n' "$0" >&2; exit 2 ;;
esac
stage=$(python3 components/edge/patches/prepare.py)
trap 'rm -rf -- "$stage"' EXIT
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$PWD/.local/edge-patched-target}"
tests=components/edge/tests
edge="$CARGO_TARGET_DIR/debug/openflare-edge"
probe="$CARGO_TARGET_DIR/debug/examples/http3_probe"

if [ "$runtime_only" -eq 0 ]; then
  cargo test --locked --manifest-path "$stage/crates/h3/Cargo.toml" -- --test-threads=2
fi
cargo test --locked --manifest-path "$stage/Cargo.toml" -- --test-threads=1
cargo build --locked --manifest-path "$stage/Cargo.toml" --bin openflare-edge --example http3_probe
if [ "$runtime_only" -eq 1 ]; then
  OPENFLARE_H3_EMPTY_DATA=1 OPENFLARE_H3_NETWORK_TESTS=0 python3 "$tests/http3_runtime.py" "$edge" "$probe"
  exit
fi
python3 "$tests/http3_rfc_conformance.py" --edge "$edge" --probe "$probe" --install-h3spec --wire-vectors
OPENFLARE_H3_EMPTY_DATA=1 OPENFLARE_H3_NETWORK_TESTS=1 python3 "$tests/http3_runtime.py" "$edge" "$probe"
OPENFLARE_H2_READ_DEADLINES=1 python3 "$tests/http2_write_timeout.py" "$edge"
OPENFLARE_H2_READ_DEADLINES=0 python3 "$tests/http2_write_timeout.py" "$edge"
