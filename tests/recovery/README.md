# Native recovery acceptance

Run on a disposable Linux test environment with Go, Python 3, a C compiler, Valkey 8.0.11 and PostgreSQL 17 binaries. The suite creates temporary databases and loopback listeners; it does not require Docker or use an existing service.

As an unprivileged user, point the runner at the binaries and PostgreSQL share directory:

```sh
export VALKEY_TEST_BIN=/path/to/valkey/bin
export POSTGRES_TEST_BIN=/path/to/postgresql/bin
export POSTGRES_TEST_SHARE=/path/to/postgresql/share
tests/recovery/run_native_acceptance.sh
```

For unpacked PostgreSQL distributions, `POSTGRES_TEST_LD_LIBRARY_PATH` can specify the matching shared libraries. `POSTGRES_TEST_NSS_WRAPPER` is available for isolated environments without a passwd entry for the current UID. `NATIVE_TEST_CC` selects the C compiler.

The runner builds the current Control Plane, injects ENOSPC for fixture AOF writes and exercises cold-start space waiting, an unhealthy but still running broker during disk pressure, corruption quarantine, disk-verified recovery markers, interrupted recovery and task reconciliation with PostgreSQL. Disk-pressure tests use controlled fixtures rather than filling the host filesystem.

The optional root-level Compose overlay is not required for these tests. It is for a dedicated rebuildable broker and a single fused server started with `all --recover-valkey` only; see the troubleshooting guide for constraints. The native server suite does not validate container builds.

## Optional Valkey memory-only launcher (non-destructive)

The upstream Compose stack defaults to durable AOF. Explicit
`OPENFLARE_VALKEY_MODE=MEMORY` disables AOF/RDB and uses container tmpfs
instead of the retained `/data` volume. The default `maxmemory=2048mb`
sets a finite RAM limit; `OPENFLARE_VALKEY_MAXMEMORY_MIB` can override
it or be set explicitly to 0 for unlimited Valkey RAM. Under a finite cap,
`noeviction` rejects writes rather than silently dropping Asynq keys.
Because the broker also owns scheduled/queued jobs and transient sessions,
this is **not** an automatic production recovery mechanism.
Do not enable it against existing jobs or combine it with the recovery overlay.

Run the bounded argument/healthcheck/Compose-fixture tests without Docker or
a real broker:

```sh
python3 -m unittest -v tests/recovery/test_valkey_storage_modes.py
```

These tests verify launcher arguments and settings only. For real persistence
behavior, compile or install a disposable Valkey 8.0.11 (server and CLI) and run:

```sh
VALKEY_TEST_BIN=/path/to/valkey-8.0.11/src \
  python3 -m unittest -v tests/recovery/test_valkey_native_modes.py
```

This suite starts Valkey on a random loopback port using the actual launcher
and an official-entrypoint shim, backed by an isolated temporary AOF volume.
It uses a real Asynq client and Inspector to demonstrate that **AOF retains
queued work after restart**, **MEMORY loses it**, and **MEMORY never reads or
changes the saved AOF**. Reverting to the old AOF demonstrably resurrects
old queued jobs; do not treat a mode switch as an automatic safe rollback.
The test also checks default 2048 MiB RAM and explicit 1024 MiB/0 overrides.
No Docker daemon or existing deployment is involved. Official-container
entrypoint behavior, PostgreSQL 17 integration and destructive AOF-corruption
acceptance remain separate gates.

## Edge protocol integration

Run the optional Go integration test with a locally runnable Edge executable:

```sh
OPENFLARE_TEST_EDGE_BIN=/absolute/path/to/openflare-edge \
  go test ./tests/integration -run '^TestNativeEdgeRecovery$' -v -count=1
```

The test uses production HTTP/WSS handlers, a migrated disposable SQLite
database, a fixture CA, and a real Edge process. It verifies enrollment,
origin proxying, transport loss, offline HTTP recovery, memory-only TLS
key hydration, and node identity preservation. It complements the native
Control Plane/Valkey/PostgreSQL suite; it is not a full deployment or a
substitute for the upstream Rust runtime suite.

For the Linux Edge snapshot disk-pressure regression, run a locally built,
dynamically linked Edge with the C compiler and curl available:

```sh
python3 components/edge/tests/snapshot_disk_pressure.py /absolute/path/to/openflare-edge
```

The fixture injects ENOSPC during temporary snapshot file fsync and verifies
that the previous HTTPS route still works, then that the same valid target
revision activates after the fault is removed. It then cold-starts offline
and verifies that the HTTP route remains available while readiness cannot
be persisted, followed by readiness and HTTPS recovery. It does not fill
the disk or exercise a real systemd startup deadline.

## Optional encrypted offline HTTPS

Build a native Rust Edge binary from the exact candidate revision. Run the
isolated local-controller test; it creates disposable certificates and a separate
32-byte file, keeps all credentials in a temporary directory, and does not
contact a live deployment:

    python3 components/edge/tests/offline_tls.py /absolute/path/to/openflare-edge

The test exercises authenticated sealing without plaintext on disk, cold-start
HTTPS while the controller is offline, lease expiration and reauthorization,
corrupted ciphertext, a shorter configured lease, certificate rotation and
quarantine persistence. It uses a short test lease; production default is
3600 seconds when the optional mode is enabled. The existing
components/edge/tests/snapshot_disk_pressure.py additionally injects scoped
ENOSPC during encrypted-bundle staging and ready-file persistence with the
offline mode enabled. These are native tests, not a systemd timeout or physical
disk/clock rollback guarantee.

## Full-stack startup and convergence

Set `OPENFLARE_TEST_EDGE_BIN` to an absolute path to a native Rust Edge
executable and run `tests/recovery/run_native_acceptance.sh`. With this
opt-in, the suite also starts two real Edge processes against the actual
Control Plane and PostgreSQL/Valkey fixtures. It covers both dependency
startup orders, a live database outage, a Control Plane crash, offline
Edge restarts from saved snapshots, and eventual convergence after missed
publication notifications. Routes are created and updated through the actual
API; the isolated admin and domain are seeded in the fixture database.

The full-stack test checks HTTP data-plane responses and stable node
identities. The separate TLS/WSS integration test covers the memory-only
key contract. These tests are not a physical replica/failover or continuous
production availability test.
