# Valkey recovery and persistence boundaries

- Preserve the v4 Rust Edge snapshot, OFC disk cache and telemetry implementations. This change does not restore the retired Go Agent or OpenResty.
- Cap redemption requires a live issuance record consumed atomically. A lost broker database invalidates outstanding challenges rather than allowing proof replay.
- Local object replacement stages and validates the complete payload before rename. A failed transfer preserves the existing object; this is not a host-wide quota or a power-loss durability guarantee.
- The task subsystem owns reconciliation of missing executions. A dedicated broker recovery marker triggers coordinated shutdown of the fused server, then reconciliation before consumers start. A compare-and-delete acknowledges the same marker only after database updates. Missing executions have unknown external outcomes and must not be replayed automatically.
- The optional Compose overlay is restricted to a dedicated rebuildable standalone broker with DB 0 and one fused server. The `all --recover-valkey` flag explicitly enables reconciliation and runtime observation; ordinary roles do not read the unprefixed marker.
- The native acceptance runner uses disposable PostgreSQL and Valkey instances and scoped ENOSPC injection. It covers the server recovery contract, not Docker image builds. A separate opt-in test under tests/integration exercises the native Rust Edge against the actual API handlers and migrated SQLite, including WSS and memory-only TLS recovery.

- Rust Edge: a scoped ENOSPC injection at snapshot fsync reproduced a permanently blocked valid revision on edge-v1.2.3 while the old HTTPS route remained active. Classify disk-space and quota exhaustion (including serde_json write errors) as retryable; invalid snapshot checksums and JSON remain non-retryable. The native regression uses a dedicated temporary directory, not host disk filling.

- The cold-start regression also reproduced process exit after restoring HTTP when ready.json fsync fails with ENOSPC. Normal startup retries the readiness write with the restored data plane still running. Trial-update readiness failures and the external service-manager timeout retain their existing semantics.

- Startup: the original PostgreSQL initialization exited on the first failed GORM automatic ping. Construct the pool once and use a shared context-bounded readiness gate for PostgreSQL and Redis. Configured replica pools share the PostgreSQL budget and are passed to dbresolver only after readiness. Migrations, bootstrap and consumers retain their existing ordering.
- Full-stack native acceptance covers delayed PostgreSQL and Valkey, a live database outage, a crashed Control Plane and two offline Edge restarts, then convergence through ordinary heartbeats/publication without forced sync. The physical replication topology is outside the fixture scope.

- Full native acceptance with Valkey 8.0.11, PostgreSQL 17.7, Control Plane and two Rust Edges passed 10/10 on 2026-12-07 after aligning the SQL-backed Cap outage assertion with the new store boundary. The first run failed because the PostgreSQL 17 sharedir was passed incorrectly and the test still assumed Cap issuance depended on Redis; both causes were corrected and the complete suite rerun to PASS.
