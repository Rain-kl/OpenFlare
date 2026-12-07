# 2026-12-07 Distributed OFC Extraction & Reverse-Proxy HTTP Cache

## Summary
- **Milestone 2 (`d6482e67`)**: Extracted shared cache core into `components/shared/ofc` (`openflare-ofc`), removed legacy archive storage code (`ArchiveReader`/`ArchiveWriter`), fixed writer contention by moving `write_all_at` outside the `write_retry` mutex with `inflight_segments` tracking for `trim_segment`, added cold-capacity probation fallback in `reserve_slot`, cleared broken singleflight entries in `Fill::drop`, and bounded `ofpd::admission` and `HttpStorage::hits` semaphores/block pins strictly to active lookup/block-read windows.
- **Milestone 3**:
  - Added `openflare_mesh::RpcRouter` (`http-cache.v1` + `ofc.v1` multiplexed over `ChannelKind::CacheRpc`).
  - Removed node-local `max_object_bytes` from HTTP `CacheKey` and enforced per-node limits via `LookupPolicy` on admission/lookup.
  - Added `<20ms` 1-hop distributed HTTP cache read & async write-invalidation broadcast with clock-skew-safe relative `remaining_ttl_ms`/`age_ms` metadata reconstruction, `Vary` preservation, `Content-Length` checks, and strict exclusion of `Cookie`/`Authorization`/`Proxy-Authorization`/`Set-Cookie`/`private`/`no-store`.
  - Fixed SWR stale-serving boundaries for request `no-cache`/`no-store`/`max-age=0` and response `must-revalidate`/`proxy-revalidate`.
  - Added hot-reloadable `cache_distributed_enabled` across Go `performance.Parameters`, Edge `runtime::performance::Cache`, and Frontend i18n fragments (while keeping `ofc_archive_capacity_mib` retired/ignored for compatibility).
  - Removed `if !pages_api` bypass in `components/edge/src/proxy/request.rs` and stripped site Basic Auth `Authorization` before upstream proxy in `components/edge/src/proxy/upstream.rs`.

## Verification
- Rust: `openflare-ofc` (5/5), `openflare-mesh` (8/8), `openflare-edge` (76/76) all passed with zero warnings.
- Go: `internal/openflare/performance/...`, `internal/controlplane/...`, `internal/apps/openflare/...` all passed.
- Frontend: `tsc --noEmit`, `vitest run tests/openflare/performance-policy-editor.test.tsx` (8/8), `eslint`, and i18n checks (`6708` keys across 3 locales) all passed.
