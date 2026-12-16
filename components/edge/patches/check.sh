#!/bin/sh
# Linux x86_64. Run from the repository root with the conformance venv active.
set -eu
stage=$(python3 components/edge/patches/prepare.py)
trap 'rm -rf -- "$stage"' EXIT
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$PWD/.local/edge-patched-target}"
tests=components/edge/tests
edge="$CARGO_TARGET_DIR/debug/openflare-edge"
probe="$CARGO_TARGET_DIR/debug/examples/http3_probe"

cargo test --locked --manifest-path "$stage/crates/h3/Cargo.toml" -- --test-threads=2
cargo test --locked --manifest-path "$stage/Cargo.toml" -- --test-threads=1
cargo build --locked --manifest-path "$stage/Cargo.toml" --bin openflare-edge --example http3_probe
python3 "$tests/http3_rfc_conformance.py" --edge "$edge" --probe "$probe" --install-h3spec --wire-vectors
OPENFLARE_H3_EMPTY_DATA=1 OPENFLARE_H3_NETWORK_TESTS=1 python3 "$tests/http3_runtime.py" "$edge" "$probe"
OPENFLARE_H2_READ_DEADLINES=1 python3 "$tests/http2_write_timeout.py" "$edge"
OPENFLARE_H2_READ_DEADLINES=0 python3 "$tests/http2_write_timeout.py" "$edge"
