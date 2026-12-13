use crate::{
    error::MeshError,
    identity::PeerDirectory,
    quality::{operation_timeout, QualityTracker},
    transport::{ChannelKind, TransportKind},
};
use anyhow::{ensure, Result};
use petgraph::{
    graph::{EdgeIndex, NodeIndex, UnGraph},
    visit::EdgeRef,
};
use serde::{Deserialize, Serialize};
use std::{
    collections::{HashMap, HashSet},
    num::NonZeroU64,
    sync::{Arc, RwLock},
    time::{Duration, Instant},
};

pub const MAX_LSDB_BYTES: usize = 256 << 10;
const HOP_PENALTY_MICROS: u64 = 500;
const DEFAULT_LSDB_TTL_SECS: u64 = 45;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Capability {
    Cache,
    Compute,
    Tunnel,
}

/// Directed-by-pair undirected edge inside the control-plane quantized LSDB.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct LsdbEdge {
    pub a: String,
    pub b: String,
    pub rtt_micros: u64,
    #[serde(default)]
    pub a_certificate_sha256: String,
    #[serde(default)]
    pub b_certificate_sha256: String,
    #[serde(default = "default_true")]
    pub cache: bool,
    #[serde(default)]
    pub compute: bool,
    #[serde(default)]
    pub tunnel: bool,
}

fn default_true() -> bool {
    true
}

impl LsdbEdge {
    fn supports(&self, cap: Option<Capability>) -> bool {
        match cap {
            None => true,
            Some(Capability::Cache) => self.cache,
            Some(Capability::Compute) => self.compute,
            Some(Capability::Tunnel) => self.tunnel,
        }
    }

    fn cert_sha256(&self, node_id: &str) -> Option<&str> {
        if node_id == self.a && !self.a_certificate_sha256.is_empty() {
            Some(&self.a_certificate_sha256)
        } else if node_id == self.b && !self.b_certificate_sha256.is_empty() {
            Some(&self.b_certificate_sha256)
        } else {
            None
        }
    }
}

/// Versioned LSDB snapshot delivered from the control plane.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct LsdbSnapshot {
    #[serde(default)]
    pub version: String,
    #[serde(default)]
    pub ttl_secs: u64,
    #[serde(default)]
    pub edges: Vec<LsdbEdge>,
}

/// Parameterized route query passed by business layers (`ofc`, `compute`, `tunnel`) to `openflare-mesh`.
#[derive(Clone, Debug)]
pub struct RouteFilter {
    pub channel: ChannelKind,
    /// Optional explicit destination node IDs. When `None`, returns all eligible destinations.
    pub targets: Option<Vec<String>>,
    /// Smooth RTT threshold enforced via [`QualityTracker`] hysteresis (e.g. `Some(20ms)` for OFC).
    pub max_rtt: Option<Duration>,
    /// Maximum allowed hop count (`1` for single-hop OFC cache, `1..=3` for Compute/Tunnel relays).
    pub max_hops: usize,
    /// Capability required along every traversed link.
    pub required_capability: Option<Capability>,
}

/// Resolved route returned by `RoutingTable` and passed back to `Mesh::invoke_rpc` / `open_relay`.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct RouteCandidate {
    pub destination: String,
    pub first_hop: String,
    pub path: Vec<String>,
    pub estimated_rtt: Duration,
    pub hops: usize,
    pub transport: TransportKind,
}

impl RouteCandidate {
    /// Computes an operation deadline that adds network RTT headroom to `op_budget`.
    pub fn operation_timeout(
        &self,
        op_budget: Duration,
        min_timeout: Duration,
        max_timeout: Duration,
    ) -> Duration {
        operation_timeout(self.estimated_rtt, op_budget, min_timeout, max_timeout)
    }
}

// Built only on LSDB replacement. Route queries share the same topology without copying
// certificate hashes or rebuilding the graph on each cache read / SPF backup attempt.
#[derive(Default)]
struct Topology {
    graph: UnGraph<String, LsdbEdge>,
    nodes: HashMap<String, NodeIndex>,
    links: HashMap<(NodeIndex, NodeIndex), EdgeIndex>,
    certificates: HashMap<NodeIndex, String>,
}

impl Topology {
    fn node(&mut self, name: &str, certificate: Option<&str>) -> NodeIndex {
        let idx = *self
            .nodes
            .entry(name.to_owned())
            .or_insert_with(|| self.graph.add_node(name.to_owned()));
        if let Some(hash) = certificate {
            self.certificates
                .entry(idx)
                .or_insert_with(|| hash.to_owned());
        }
        idx
    }

    fn pair(a: NodeIndex, b: NodeIndex) -> (NodeIndex, NodeIndex) {
        if a < b {
            (a, b)
        } else {
            (b, a)
        }
    }

    fn link(&self, a: &str, b: &str) -> Option<&LsdbEdge> {
        let pair = Self::pair(*self.nodes.get(a)?, *self.nodes.get(b)?);
        Some(&self.graph[*self.links.get(&pair)?])
    }
}

struct StoredLsdb {
    version: String,
    topology: Arc<Topology>,
    expires_at: Instant,
}

pub struct RoutingTable {
    lsdb: RwLock<Option<StoredLsdb>>,
}

impl Default for RoutingTable {
    fn default() -> Self {
        Self {
            lsdb: RwLock::new(None),
        }
    }
}

impl RoutingTable {
    /// Applies a validated LSDB snapshot using a local monotonic expiry clock (immune to wall-clock drift).
    pub fn update_lsdb(&self, snapshot: LsdbSnapshot) -> Result<()> {
        let mut topology = Topology::default();
        for edge in snapshot.edges {
            ensure!(
                !edge.a.is_empty()
                    && !edge.b.is_empty()
                    && edge.a != edge.b
                    && edge.a.len() <= 64
                    && edge.b.len() <= 64
                    && (1..=10_000_000).contains(&edge.rtt_micros),
                "invalid mesh LSDB edge"
            );
            let a = topology.node(&edge.a, edge.cert_sha256(&edge.a));
            let b = topology.node(&edge.b, edge.cert_sha256(&edge.b));
            let id = topology.graph.add_edge(a, b, edge);
            ensure!(
                topology.links.insert(Topology::pair(a, b), id).is_none(),
                "duplicate mesh LSDB edge"
            );
        }
        let ttl = if snapshot.ttl_secs == 0 {
            DEFAULT_LSDB_TTL_SECS
        } else {
            snapshot.ttl_secs.clamp(15, 300)
        };
        let mut guard = self.lsdb.write().expect("mesh LSDB lock poisoned");
        *guard = Some(StoredLsdb {
            version: snapshot.version,
            topology: Arc::new(topology),
            expires_at: Instant::now() + Duration::from_secs(ttl),
        });
        Ok(())
    }

    pub fn renew_lsdb(&self, ttl: Duration) {
        let mut guard = self.lsdb.write().expect("mesh LSDB lock poisoned");
        if let Some(lsdb) = guard.as_mut() {
            lsdb.expires_at = Instant::now() + ttl;
        }
    }

    pub fn clear(&self) {
        *self.lsdb.write().expect("mesh LSDB lock poisoned") = None;
    }

    pub fn lsdb_version(&self) -> Option<String> {
        let now = Instant::now();
        self.lsdb
            .read()
            .expect("mesh LSDB lock poisoned")
            .as_ref()
            .filter(|lsdb| now < lsdb.expires_at)
            .map(|lsdb| lsdb.version.clone())
    }

    /// Resolves a node's expected certificate SHA-256 from active peers or the unexpired LSDB.
    pub fn cert_sha256_for_node(&self, node_id: &str, peers: &PeerDirectory) -> Option<String> {
        if let Some(hash) = peers.cert_sha256(node_id) {
            return Some(hash);
        }
        let now = Instant::now();
        let guard = self.lsdb.read().expect("mesh LSDB lock poisoned");
        let lsdb = guard.as_ref().filter(|lsdb| now < lsdb.expires_at)?;
        lsdb.topology
            .certificates
            .get(lsdb.topology.nodes.get(node_id)?)
            .cloned()
    }

    pub fn authorizes_hop_capability(
        &self,
        a: &str,
        b: &str,
        cap: Capability,
        peers: &PeerDirectory,
    ) -> bool {
        let now = Instant::now();
        let guard = self.lsdb.read().expect("mesh LSDB lock poisoned");
        if let Some(lsdb) = guard.as_ref().filter(|lsdb| now < lsdb.expires_at) {
            if let Some(edge) = lsdb.topology.link(a, b) {
                return edge.supports(Some(cap));
            }
        }
        // 1-hop fallback if direct peer is authorized (before first LSDB cycle finishes).
        cap == Capability::Cache && peers.get(a).is_some()
    }

    /// Selects the shortest eligible path within the requested hop and RTT budgets.
    pub fn select_routes(
        &self,
        self_id: &str,
        transport: TransportKind,
        filter: &RouteFilter,
        peers: &PeerDirectory,
        quality: &QualityTracker,
        is_connected: impl Fn(&str) -> bool,
    ) -> Result<Vec<RouteCandidate>, MeshError> {
        if filter.max_hops == 0 {
            return Err(MeshError::InvalidRoute(
                "max_hops must be at least 1".to_owned(),
            ));
        }
        let peer_snapshot = peers.snapshot();
        if peer_snapshot.is_empty() {
            return Err(MeshError::NoEligiblePeer);
        }

        let now = Instant::now();
        let topology = {
            let guard = self.lsdb.read().expect("mesh LSDB lock poisoned");
            guard
                .as_ref()
                .filter(|lsdb| now < lsdb.expires_at)
                .map(|lsdb| Arc::clone(&lsdb.topology))
        };

        // 1-hop fast path (used by OFC CacheRpc <20ms): direct neighbors screened by EWMA+hysteresis.
        if filter.max_hops == 1 {
            let mut out = Vec::new();
            for peer in peer_snapshot.iter() {
                if !is_connected(&peer.node_id) {
                    continue;
                }
                if let Some(targets) = &filter.targets {
                    if !targets.iter().any(|target| target == &peer.node_id) {
                        continue;
                    }
                }
                if let Some(cap) = filter.required_capability {
                    if let Some(edge) = topology
                        .as_ref()
                        .and_then(|db| db.link(self_id, &peer.node_id))
                    {
                        if !edge.supports(Some(cap)) {
                            continue;
                        }
                    } else if cap != Capability::Cache
                        && topology.as_ref().is_some_and(|db| !db.links.is_empty())
                    {
                        // Compute/Tunnel require LSDB edge capability confirmation when LSDB is present.
                        continue;
                    }
                }
                let Some(rtt) = quality.evaluate_link(&peer.node_id, transport, filter.max_rtt)
                else {
                    continue;
                };
                out.push(RouteCandidate {
                    destination: peer.node_id.clone(),
                    first_hop: peer.node_id.clone(),
                    path: vec![self_id.to_owned(), peer.node_id.clone()],
                    estimated_rtt: rtt,
                    hops: 1,
                    transport,
                });
            }
            out.sort_unstable_by(|a, b| {
                (a.estimated_rtt, &a.destination).cmp(&(b.estimated_rtt, &b.destination))
            });
            if out.is_empty() {
                return Err(MeshError::NoEligiblePeer);
            }
            return Ok(out);
        }

        let topology = topology.ok_or(MeshError::NoEligiblePeer)?;
        let origin = *topology
            .nodes
            .get(self_id)
            .ok_or(MeshError::NoEligiblePeer)?;
        let mut eligible_direct = HashMap::new();
        for peer in peer_snapshot.iter() {
            if !is_connected(&peer.node_id) {
                continue;
            }
            if let Some(rtt) = quality.evaluate_link(&peer.node_id, transport, None) {
                if let Some(&idx) = topology.nodes.get(&peer.node_id) {
                    eligible_direct.insert(
                        idx,
                        u64::try_from(rtt.as_micros()).unwrap_or(u64::MAX).max(100),
                    );
                }
            }
        }
        if eligible_direct.is_empty() {
            return Err(MeshError::NoEligiblePeer);
        }

        let mut candidates = Vec::new();
        let target_set: Option<HashSet<&str>> = filter
            .targets
            .as_ref()
            .map(|targets| targets.iter().map(String::as_str).collect());

        // Compute primary SPF and up to 2 backup next-hop SPF runs, excluding only the best
        // available first_hop per pass so multi-target queries do not starve alternate relays.
        // Topology indices are compact and immutable for this query. Reuse
        // one RTT per vertex across passes; valid link costs are positive.
        let mut lowest = vec![None; topology.graph.node_count()];
        let mut seen_routes = HashSet::new();
        for _pass in 0..3 {
            let paths = bounded_spf(
                &topology.graph,
                origin,
                &eligible_direct,
                &mut lowest,
                filter,
                target_set.as_ref(),
                transport,
            );
            // Always advance to a different first hop, even if every result on this
            // pass was already discovered for a different destination.
            let Some(best) = paths.iter().min_by(|a, b| {
                (a.estimated_rtt, a.hops, &a.path).cmp(&(b.estimated_rtt, b.hops, &b.path))
            }) else {
                break;
            };
            eligible_direct.remove(&topology.nodes[&best.first_hop]);
            candidates.extend(paths.into_iter().filter(|path| {
                seen_routes.insert((
                    topology.nodes[&path.destination],
                    topology.nodes[&path.first_hop],
                ))
            }));
            if eligible_direct.is_empty() {
                break;
            }
        }

        candidates.sort_unstable_by(|a, b| {
            (a.estimated_rtt, a.hops, &a.path).cmp(&(b.estimated_rtt, b.hops, &b.path))
        });
        if candidates.is_empty() {
            return Err(MeshError::NoEligiblePeer);
        }
        Ok(candidates)
    }
}

/// At the same vertex, a cheaper prefix may already have used too many hops to reach
/// the target. Keep one minimum raw RTT label per (hop count, vertex), then compare
/// feasible complete paths using the hop penalty. All link costs are positive, so a
/// winning path is simple and needs at most |V| - 1 hops.
fn bounded_spf(
    graph: &UnGraph<String, LsdbEdge>,
    origin: NodeIndex,
    direct_rtts: &HashMap<NodeIndex, u64>,
    lowest: &mut [Option<NonZeroU64>],
    filter: &RouteFilter,
    targets: Option<&HashSet<&str>>,
    transport: TransportKind,
) -> Vec<RouteCandidate> {
    let cap = filter.max_hops.min(graph.node_count().saturating_sub(1));
    let mut layers = vec![HashMap::from([(origin, (0u64, origin))])];
    lowest.fill(None);
    let mut best: HashMap<NodeIndex, (u128, usize)> = HashMap::new();
    for hops in 1..=cap {
        let mut next = HashMap::new();
        for (&prev, &(cost, _)) in &layers[hops - 1] {
            for edge in graph.edges(prev) {
                let dest = edge.target();
                if dest == origin || !edge.weight().supports(filter.required_capability) {
                    continue;
                }
                let weight = if prev == origin {
                    let Some(&rtt) = direct_rtts.get(&dest) else {
                        continue;
                    };
                    rtt
                } else {
                    edge.weight().rtt_micros.max(100)
                };
                let Some(rtt) = cost.checked_add(weight) else {
                    continue;
                };
                if filter
                    .max_rtt
                    .is_some_and(|limit| Duration::from_micros(rtt) > limit)
                {
                    continue;
                }
                // An equally fast or faster prefix using fewer hops dominates this one.
                if lowest[dest.index()].is_some_and(|prior| prior.get() <= rtt) {
                    continue;
                }
                let label = next.entry(dest).or_insert((rtt, prev));
                // Stable equal-cost choices, independent of heartbeat/edge order.
                if (rtt, &graph[prev]) < (label.0, &graph[label.1]) {
                    *label = (rtt, prev);
                }
            }
        }
        if next.is_empty() {
            break;
        }
        for (&dest, &(rtt, _)) in &next {
            lowest[dest.index()] = NonZeroU64::new(rtt);
            if targets.is_some_and(|ids| !ids.contains(graph[dest].as_str())) {
                continue;
            }
            let score = (
                u128::from(rtt) + u128::from(HOP_PENALTY_MICROS) * hops as u128,
                hops,
            );
            let entry = best.entry(dest).or_insert(score);
            *entry = (*entry).min(score);
        }
        layers.push(next);
    }
    best.into_iter()
        .map(|(dest, (_, hops))| {
            let mut node = dest;
            let mut path = Vec::with_capacity(hops + 1);
            for layer in (1..=hops).rev() {
                path.push(graph[node].clone());
                node = layers[layer][&node].1;
            }
            path.push(graph[origin].clone());
            path.reverse();
            RouteCandidate {
                destination: graph[dest].clone(),
                first_hop: path[1].clone(),
                path,
                hops,
                estimated_rtt: Duration::from_micros(layers[hops][&dest].0),
                transport,
            }
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::identity::{NodeIdentity, PeerEntry};
    use std::net::SocketAddr;

    #[test]
    fn spf_picks_two_hop_shortcut_over_high_rtt_direct_link() {
        let dir = PeerDirectory::default();
        let id_b = NodeIdentity::generate("b").unwrap();
        let id_c = NodeIdentity::generate("c").unwrap();
        let addr_b: SocketAddr = "1.1.1.2:19943".parse().unwrap();
        let addr_c: SocketAddr = "1.1.1.3:19943".parse().unwrap();
        dir.replace(
            "a",
            vec![
                PeerEntry {
                    node_id: "b".into(),
                    address: addr_b,
                    certificate: id_b.cert_base64().to_owned(),
                    grpc_address: None,
                },
                PeerEntry {
                    node_id: "c".into(),
                    address: addr_c,
                    certificate: id_c.cert_base64().to_owned(),
                    grpc_address: None,
                },
            ],
        )
        .unwrap();
        let quality = QualityTracker::default();
        quality.record_rtt("b", TransportKind::Quic, Duration::from_millis(4));
        quality.record_rtt("c", TransportKind::Quic, Duration::from_millis(120));

        let table = RoutingTable::default();
        table
            .update_lsdb(LsdbSnapshot {
                version: "v1".into(),
                ttl_secs: 45,
                edges: vec![
                    LsdbEdge {
                        a: "a".into(),
                        b: "b".into(),
                        rtt_micros: 4_000,
                        a_certificate_sha256: String::new(),
                        b_certificate_sha256: id_b.cert_sha256().to_owned(),
                        cache: true,
                        compute: true,
                        tunnel: true,
                    },
                    LsdbEdge {
                        a: "a".into(),
                        b: "c".into(),
                        rtt_micros: 120_000,
                        a_certificate_sha256: String::new(),
                        b_certificate_sha256: id_c.cert_sha256().to_owned(),
                        cache: true,
                        compute: true,
                        tunnel: true,
                    },
                    LsdbEdge {
                        a: "b".into(),
                        b: "c".into(),
                        rtt_micros: 5_000,
                        a_certificate_sha256: id_b.cert_sha256().to_owned(),
                        b_certificate_sha256: id_c.cert_sha256().to_owned(),
                        cache: true,
                        compute: true,
                        tunnel: true,
                    },
                ],
            })
            .unwrap();

        let routes = table
            .select_routes(
                "a",
                TransportKind::Quic,
                &RouteFilter {
                    channel: ChannelKind::ComputeRelay,
                    targets: Some(vec!["c".into()]),
                    max_rtt: None,
                    max_hops: 3,
                    required_capability: Some(Capability::Compute),
                },
                &dir,
                &quality,
                |_| true,
            )
            .unwrap();
        assert_eq!(routes[0].path, ["a", "b", "c"]);
        assert_eq!(routes[1].path, ["a", "c"]);
    }

    fn routes_to_e(edges: &[(&str, &str, u64)], budget: Option<Duration>) -> Vec<RouteCandidate> {
        let peers = PeerDirectory::default();
        let quality = QualityTracker::default();
        let entries = edges
            .iter()
            .filter(|&&(from, _, _)| from == "a")
            .map(|&(_, id, micros)| {
                quality.record_rtt(id, TransportKind::Quic, Duration::from_micros(micros));
                let node = NodeIdentity::generate(id).unwrap();
                PeerEntry {
                    node_id: id.to_owned(),
                    address: "127.0.0.1:19943".parse().unwrap(),
                    certificate: node.cert_base64().to_owned(),
                    grpc_address: None,
                }
            })
            .collect();
        peers.replace("a", entries).unwrap();
        let table = RoutingTable::default();
        table
            .update_lsdb(LsdbSnapshot {
                edges: edges
                    .iter()
                    .map(|&(a, b, rtt_micros)| LsdbEdge {
                        a: a.into(),
                        b: b.into(),
                        rtt_micros,
                        a_certificate_sha256: String::new(),
                        b_certificate_sha256: String::new(),
                        cache: true,
                        compute: true,
                        tunnel: true,
                    })
                    .collect(),
                ..Default::default()
            })
            .unwrap();
        table
            .select_routes(
                "a",
                TransportKind::Quic,
                &RouteFilter {
                    channel: ChannelKind::ComputeRelay,
                    targets: Some(vec!["e".into()]),
                    max_rtt: budget,
                    max_hops: 3,
                    required_capability: Some(Capability::Compute),
                },
                &peers,
                &quality,
                |_| true,
            )
            .unwrap()
    }

    #[test]
    fn backup_routes_can_cross_the_primary_first_hop_later_in_the_path() {
        let routes = routes_to_e(
            &[
                ("a", "b", 1000),
                ("a", "d", 2000),
                ("a", "c", 2000),
                ("c", "b", 1000),
                ("d", "b", 1000),
                ("b", "e", 1000),
            ],
            None,
        );
        assert_eq!(routes.len(), 3);
        assert_eq!(routes[0].path, ["a", "b", "e"]);
        assert_eq!(routes[1].path, ["a", "c", "b", "e"]);
        assert_eq!(routes[2].path, ["a", "d", "b", "e"]);
    }

    #[test]
    fn cheaper_four_hop_path_does_not_hide_reachable_three_hop_destination() {
        let routes = routes_to_e(
            &[
                ("a", "b", 1000),
                ("b", "c", 1000),
                ("c", "d", 1000),
                ("d", "e", 1000),
                ("b", "d", 10_000),
            ],
            None,
        );
        assert_eq!(routes.len(), 1);
        assert_eq!(routes[0].path, ["a", "b", "d", "e"]);
        assert_eq!(routes[0].estimated_rtt, Duration::from_millis(12));
    }

    #[test]
    fn rtt_budget_is_applied_before_ranking_with_hop_penalty() {
        let edges = [
            ("a", "b", 1000),
            ("b", "e", 10_000),
            ("b", "c", 5000),
            ("c", "e", 4800),
        ];
        assert_eq!(routes_to_e(&edges, None)[0].path, ["a", "b", "e"]);
        let routes = routes_to_e(&edges, Some(Duration::from_micros(10_900)));
        assert_eq!(routes[0].path, ["a", "b", "c", "e"]);
        assert_eq!(routes[0].estimated_rtt, Duration::from_micros(10_800));
    }

    #[test]
    fn filter_rejects_peers_above_20ms_with_no_eligible_peer_error() {
        let dir = PeerDirectory::default();
        let id_b = NodeIdentity::generate("b").unwrap();
        dir.replace(
            "a",
            vec![PeerEntry {
                node_id: "b".into(),
                address: "1.1.1.2:19943".parse().unwrap(),
                certificate: id_b.cert_base64().to_owned(),
                grpc_address: None,
            }],
        )
        .unwrap();
        let quality = QualityTracker::default();
        quality.record_rtt("b", TransportKind::Grpc, Duration::from_millis(25));
        let table = RoutingTable::default();
        let err = table
            .select_routes(
                "a",
                TransportKind::Grpc,
                &RouteFilter {
                    channel: ChannelKind::CacheRpc,
                    targets: None,
                    max_rtt: Some(Duration::from_millis(20)),
                    max_hops: 1,
                    required_capability: Some(Capability::Cache),
                },
                &dir,
                &quality,
                |_| true,
            )
            .unwrap_err();
        assert!(matches!(err, MeshError::NoEligiblePeer));
    }
}
