# Note: Network Quality Matrix & Intelligence Datasets Master Switch (2026-11-30)

## Context & Goal
Loading full intelligence datasets (GeoIP/ASN MMDB, `bgp.tools` prefixes & tags, optional CAIDA AS relationships) and maintaining passive/active quality matrix aggregation consumes substantial control-plane RAM even on deployments that only need basic diagnostics or load/geo-based SmartDNS routing. We introduced a global business config switch (`network_quality_enabled`, default `"false"`, `visibility=1`) to toggle the entire quality/intelligence pipeline on and off cleanly.

## Key Design Decisions

1. **Default-Off Business Option (`network_quality_enabled`)**:
   - Seeded in both PostgreSQL and SQLite goose migrations (`202611300005_seed_network_quality_enabled_config.sql`) with `value='false'`, `type='business'`, `visibility=1`, so the frontend reads it via `usePublicConfig()` without extra API calls and backend checks use `repository.IsNetworkQualityEnabled(ctx)` (safely defaulting to `false` when DB/config is unavailable).
   - Updated via `/admin/openflare/options` (single/batch) and `/admin/system-configs/:key`; validates boolean strings (`"true"`/`"false"`), invalidates visible config caches, and emits `listener.NetworkQualityToggled`.

2. **Zero Control-Plane Memory & Runtime Memory Reclamation**:
   - On startup (`bootstrap`), when disabled, `netintel.Init` registers only the Redis `netintel:reloaded` subscriber and skips `LoadFromDir`, and `netquality.StartPassiveCollector` is not started.
   - Toggling OFF at runtime calls `netintel.Unload(ctx)` (swapping the atomic manager snapshot to empty, publishing `:unload` to controller replicas, and invoking `debug.FreeOSMemory()`) plus `netquality.ReleaseMemory()` (dropping passive buckets, node ASN cache, prediction cache, auto-probe metadata, and live `QualityProvider` snapshots).
   - Passive sampling (`agent` access logs + `netquality.RecordPassiveSampleInput`), `FlushNow`, `RunRollup`, `RunAutoProbe`, `QualityProvider`, and `IngestProbeResult` all short-circuit when disabled.

3. **Preserved Diagnostic Tools & Single Middleware Boundary**:
   - `nettools.RequireNetworkQualityEnabledMiddleware()` wraps the 9 quality/NetIntel/AS-path routes in `internal/router/v1/openflare_network_tools.go` to return HTTP `403`.
   - `/network-tools/ping`, `/traceroute` (manual traceroute still persists history records via `ingestTracerouteResult(..., false)` while skipping `of_as_topology_edges`, backoff state, and quality samples), `/dns`, and `/network-tools/asn` remain active.
   - `pkg/netintel.Manager.LookupIP` returns a non-nil struct with `ASN == 0` and `CountryISO == ""` even when unloaded; `nettools/ripestat_fallback.go` enriches IP/ASN/prefix lookups on-demand via RIPEstat and `ofgeoip` when `netintel` is unloaded, without keeping datasets resident in RAM.

4. **Uniform Baseline Quality for SmartDNS (No Rust/Protocol Changes)**:
   - When disabled, `netquality.QualityProvider` returns uniform baseline estimates (`qualityapi.FallbackProvider` / empty `CompactQualitySnapshot`: `EffectiveRTTMs=120`, `S_lat=0.4`) for every node without hitting DB quality rows.
   - Because all nodes receive the identical constant `S_lat`, both embedded Go SmartDNS and standalone Rust `openflare-dns` automatically rank purely by node load and geolocation without adding `quality_disabled` flags or branching in Rust `dns/` or `protocol/smartdns.go`.
   - Only lightweight GeoIP / country-centroid fallbacks (`fillClientGeoFallback`, `lookupNodeCountry`) were added in `smartdns` so client/node coordinates remain available for `S_geo` when `netintel` is unloaded.
