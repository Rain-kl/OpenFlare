# Temporary Edge protocol patches

Normal Cargo builds and Docker builds use the released crates in the checked-in
Edge lockfile. The following commands opt into the additional fixes from #87.
Run them at the repository root with Git, Python 3.12+ and the Edge build tools.

```sh
stage=$(python3 components/edge/patches/prepare.py) || exit 1
cargo build --locked --release --manifest-path "$stage/Cargo.toml"
# The binary is in "$stage/target/release/" unless CARGO_TARGET_DIR is set.
```

Copy out the binary before deleting the printed staging directory. For Docker use

```sh
docker build -f docker/Dockerfile.edge --build-arg EDGE_PROTOCOL_PATCHES=1 -t openflare-edge:protocol-patches .
```

## Source and scope

[manifest.toml](manifest.toml) lists the exact crates and patch order. Each
archive comes from the crates.io Cargo cache or static.crates.io and must match
the SHA-256 in [Cargo.lock](../Cargo.lock). Preparation copies Edge into a new
ignored sibling directory to preserve its relative path dependencies. Git
applies diffs there. Only that copy gets Cargo path overrides, the matching
source/checksum removals and the two Edge adapters. A version mismatch, bad
checksum, failed hunk or stale dependency graph stops preparation or the locked
build. No registry checkout, shared Cargo configuration or release lock is edited.

| Modified release | Temporary change | Regression to keep |
| --- | --- | --- |
| h3 0.0.9 | HTTP/3 framing, headers, control streams, GOAWAY, QPACK and request metadata | h3 tests, h3spec, wire vectors, empty DATA and probe cases |
| h3-quinn 0.0.12 | Deliver STOP_SENDING immediately while a receive is pending | Pending-read cancellation in the h3 tests |
| pingora-core 0.9.1 | Bound the H2 preface and preserve stream deadlines across cancelled polls | Preface, idle upload, response stall and progressing siblings |
| rustls 0.23.46 | Require the final QUIC transport parameter extension on both peers | QUIC/TLS vectors against Edge |

The patches modify the listed releases under their [upstream licenses](../../../THIRD_PARTY_LICENSES.md).
Archive license files stay with the staged sources. The other rustls line is
unchanged. The Edge H2 adapter uses 80% of the selected origin's response-header timeout
(capped at 60 seconds, also 60 seconds when disabled). Before selecting an
origin, the node default applies, including while buffering for WAF. The 8 MiB limit for
undeclared H3 uploads and the policy disabling 0-RTT remain in effect.

## Verify and retire

On Linux x86_64 with Go, OpenSSL and the normal Edge prerequisites, run

```sh
python3 -m venv .local/edge-rfc
. .local/edge-rfc/bin/activate
python3 -m pip install -r components/edge/tests/requirements-http3-conformance.txt
sh components/edge/patches/check.sh
```

On native Linux ARM64, run `sh components/edge/patches/check.sh --runtime-only`.
This covers the patched locked Edge build and tests plus loopback HTTP/3,
including empty DATA. The dedicated HTTP/2 deadline checks, UDP translation and
loss, and the full conformance suite still run on amd64; h3spec has no Linux
ARM64 binary for the pinned release.

The runner removes its own staging directory. It uses a separate Cargo target
by default. The localhost suite downloads and verifies the pinned h3spec binary
on first use and writes evidence to `.local/http3/evidence/`. The 0-RTT case
is pending when early data is disabled. The standalone h3 test suite uses its
published development lockfile. Edge integration tests use the Edge lockfile.

For each release update, run the relevant regression against the stock build
first. When the release passes, remove the corresponding diff and manifest
entry, move any still-needed adapter code into Edge, and keep the regression
enabled on the stock path. The h3 tests use the sibling h3-quinn source, so
migrate that fixture before removing either entry. Refresh the normal lockfile
and license inventory, then run both build paths. Once all entries are retired,
remove the staging script, Docker argument and extra CI step.
