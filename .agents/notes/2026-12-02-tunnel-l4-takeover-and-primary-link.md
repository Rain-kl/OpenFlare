# Tunnel/Edge Takeover & Primary/Backup Link (Batch 1)

## Root Causes Fixed

1. **L4 Edge Readiness & Scoped Port Conflict Checks**
   - `internal/apps/openflare/tunnel/tunnel_service.go` (`validateL4Edge`, `checkEdgeNodePortConflict`, `validateFloatingL4Port`), `internal/apps/openflare/tunnel/tunnel_logics.go` (`UpdateTunnel` -> `validateRegionServiceBindings`), and `internal/apps/openflare/node/logics.go` (`SetTunnelIngressPort`) now validate Edge readiness (`TunnelIngressLivePort == TunnelIngressPort`, online heartbeat, usable ingress address, `tunnel-ingress-v1` capability) and check port collisions without full-table scans or N+1 queries.
   - `internal/repository/openflare_tunnel_edge.go` adds `ListEnabledOwnerTunnelServicesByPort`, `ListOwnerEdgeNodes`, `EdgeHasRegionConflictWithServices`, and `WithTunnelPortLock`:
     - Conflict queries are scoped by `(owner_user_id, service_type, listen_port)` against enabled non-quarantined tunnels.
     - Floating L4 validation catches overlapping distinct regions (`Region A` vs `Region B`) when both share at least one owner Edge, while allowing disjoint regions to reuse `(protocol, port)`.
     - `WithTunnelPortLock` serializes concurrent L4 service / region / `TunnelIngressPort` port reservations in-process to close TOCTOU write races cleanly without adding distributed locks.
   - `internal/apps/openflare/tunnel/edge_ingress.go` (`DescribeEdgeTunnelIngress`) reserves `OFCPeerListenPort` UDP and logs skipped L4 collisions via `logger.ErrorF`; `ListEdgeTunnelServices` avoids empty `IN ()`.

2. **Explicit Legacy Relay L4 Cutover (`protocol_relay.go` & `protocol_connector.go`)**
   - Removed HTTP-attachment-based L4 readiness inference (`relayServesMigratingL4Service`), auto-withdrawal timers/scans, and global WS broadcast in `VerifyEdgeTunnelReport`.
   - `collectRelayL4Services` keeps legacy Relay serving L4 while `svc.RelayID != 0` (`relayServesTunnelL4`), skipping only native regional services (`tun.RegionID != nil && svc.RelayID == 0`).
   - **Different-IP cutover**: keep `relay_id` + set `edge_node_id` so Edge serves in parallel; verify `<Edge IP>:<port>`, switch DNS/VIP, then explicitly clear `relay_id = 0`. Rollback: point DNS/VIP back to Relay IP (and clear `edge_node_id`).
   - **Same-IP:port cutover**: parallel bind is impossible on `0.0.0.0:port`. Operator verifies Edge Noise readiness, connector attachment, and non-overlapping Noise port first, then explicitly clears `relay_id = 0` (`UpdateTunnelService` triggers `bumpTunnelAndNotify` -> WS wakes old Relay to release port, Edge binds it), and tests `<Edge IP>:<port>`. Rollback: restore `relay_id` (and clear `edge_node_id`) so `openflare-relay` re-binds the original port.

3. **Connector Primary/Backup Selection, L4 Edge Pinning & `m=1` Probe Boundary**
   - `components/tunnel/flared/src/discovery.rs` (`select_closest_k_with_required`, `edge_probe_batch`, `RebalanceTracker::decide_with_required`) and `internal/apps/openflare/tunnel/protocol_connector.go` (`edgeAttachmentCandidates`) now always include, probe, select, and retain L4-pinned Edges (`svc.relay_id >= EDGE_TARGET_BASE`), preventing RTT Top-K (`ha_relay_count`) or rotating probe sampling from evicting an L4 takeover Edge.
   - `components/tunnel/flared/src/control.rs` preserves kept legacy Relay grants (`< EDGE_TARGET_BASE`) in memory, resets/syncs `last_committed_primary` on negotiation failures, and wakes sync immediately if an active Edge attachment task drops.
   - **Verified Link & Probe Boundary**:
     - `n` stable connections are full verified `rathole` Noise sessions (`RatholeClientPool`) confirmed by Edge control channel (`http_ingress` active).
     - `m=1` rotating probe (`probe_noise`) executes a short Noise handshake purely for RTT health measurement; it does **not** carry traffic or consume a stable `n` slot. Keeping short handshake probing avoids connection/credential churn.
     - `PrimarySelection::select` reviews primary promotion at a 60s cadence (switching only when materially faster: `>= 25%` and `>= 15ms`) and immediately switches to an already-verified backup when primary becomes unverified/lost.
   - **Legacy Connector Capability Boundary**: Connectors lacking `tunnel-ingress-v1` (in `/api/v1/tunnel/config?edge_ingress=true` and `/api/v1/tunnel/attachments` capability list) only probe `gateway_port != 0` and attach to legacy `RelayID < 1<<31`; they must be upgraded before Edge takeover.

## Verification Status & Host Environment Constraint

- **Verified**: Go tests (`internal/apps/openflare/tunnel`, `node`, `agent`, `compute`, etc.), `golangci-lint`, and Rust `components/tunnel` tests (unit + 3 `e2e_tunnel` integration tests using Noise single-port listeners and `openflare_relay` gateway test harness as control-plane/relay mocks in unit/e2e).
- **Host Blocker**: `components/edge` (`openflare-edge`) build & `components/edge/tests/runtime_smoke.py` require `cmake` (for `libz-ng-sys v1.1.33`), which is absent in this macOS environment (`cmake not found`). Full live `openflare-edge` process smoke must run in a Linux/CI environment with `cmake` installed.

## Batch 2 Deletion & Interface Takeover Dependencies (Do NOT Remove in Batch 1)

Before retiring `openflare-relay` tables (`of_tunnel_relays`, `of_tunnel_relay_pools`, `of_compute_relay_attachments`), `Tunnel.PoolID`, `TunnelService.RelayID`, and `network_group` columns, Batch 2 must complete cutover and removal for:

1. **Legacy Compute Relay Onboarding & Proxying**:
   - `internal/apps/openflare/compute/relays.go` (`EvaluateComputeOnboarding`, `NegotiateComputeRelays`, `listEligibleComputeRelays`, `NotifyComputeRelayTopologyChanged`)
   - `internal/repository/openflare_compute_onboarding.go` (`of_compute_relay_attachments`, `computeRelayGatewayJoin`)
   - `internal/apps/openflare/node/logics.go` (`applyComputeConnection`, `ComputeRelayPoolID`, `ComputeConnectionMode == "relay"`)
   - `internal/apps/openflare/tunnel/protocol_relay.go` (`collectRelayComputeServices`, `UpdateRelayHeartbeatComputeStates`)
   - `internal/apps/openflare/topology/logics.go` (`compute-edge-relay`)
   - `components/tunnel/relay/src/gateway.rs` (`forward_compute`)
2. **Legacy Relay Data Models & Routes**:
   - `internal/model/openflare_tunnel.go` (`TunnelRelay`, `TunnelRelayPool`, `Tunnel.PoolID`, `TunnelService.RelayID`)
   - `internal/router/v1/openflare_edge.go` (`/api/v1/relay/*`)
   - `internal/router/v1/openflare_tunnel.go` (`GET /api/v1/d/tunnel-relays`)
   - `internal/apps/openflare/tunnel/relay_logics.go`
3. **Legacy `network_group` Callers (Migrate to `OwnerUserID` + `of_node_tags`)**:
   - `internal/repository/openflare_node.go` (`ListNodesByNetworkGroup`)
   - `internal/repository/openflare_ofc_topology.go` (`ofcGraphColumns` referencing `network_group`)
   - `internal/apps/openflare/agent/` (`ofc_backbone.go` / `ofc.go` / `ofc_graph.go`)
   - `internal/apps/openflare/smartdns/scoring.go` (`filters.network_groups`)
   - `internal/apps/openflare/netquality/predictor_infer.go`
