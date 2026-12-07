use crate::{
    error::MeshError,
    identity::PeerDirectory,
    quality::{operation_timeout, QualityTracker},
    transport::{ChannelKind, TransportKind},
};
use anyhow::{ensure, Result};
use petgraph::{algo::dijkstra, graph::UnGraph, visit::EdgeRef};
use serde::{Deserialize, Serialize};
use std::{
    collections::{HashMap, HashSet},
    sync::RwLock,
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

struct StoredLsdb {
    version: String,
    edges: Vec<LsdbEdge>,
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
        let mut seen = HashSet::with_capacity(snapshot.edges.len());
        for edge in &snapshot.edges {
            ensure!(
                !edge.a.is_empty()
                    && !edge.b.is_empty()
                    && edge.a != edge.b
                    && edge.a.len() <= 64
                    && edge.b.len() <= 64
                    && (1..=10_000_000).contains(&edge.rtt_micros),
                "invalid mesh LSDB edge"
            );
            let pair = if edge.a < edge.b {
                (&edge.a, &edge.b)
            } else {
                (&edge.b, &edge.a)
            };
            ensure!(seen.insert(pair), "duplicate mesh LSDB edge");
        }
        let ttl = if snapshot.ttl_secs == 0 {
            DEFAULT_LSDB_TTL_SECS
        } else {
            snapshot.ttl_secs.clamp(15, 300)
        };
        let mut guard = self.lsdb.write().expect("mesh LSDB lock poisoned");
        *guard = Some(StoredLsdb {
            version: snapshot.version,
            edges: snapshot.edges,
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
        lsdb.edges
            .iter()
            .find_map(|edge| edge.cert_sha256(node_id).map(str::to_owned))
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
            if let Some(edge) = lsdb
                .edges
                .iter()
                .find(|edge| (edge.a == a && edge.b == b) || (edge.a == b && edge.b == a))
            {
                return edge.supports(Some(cap));
            }
        }
        // 1-hop fallback if direct peer is authorized (before first LSDB cycle finishes).
        cap == Capability::Cache && peers.get(a).is_some()
    }

    /// Selects shortest loop-free paths matching `filter` via Dijkstra SPF (`petgraph`).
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
        if peers.is_empty() {
            return Err(MeshError::NoEligiblePeer);
        }

        let now = Instant::now();
        let lsdb_edges = {
            let guard = self.lsdb.read().expect("mesh LSDB lock poisoned");
            guard
                .as_ref()
                .filter(|lsdb| now < lsdb.expires_at)
                .map(|lsdb| lsdb.edges.clone())
                .unwrap_or_default()
        };

        // 1-hop fast path (used by OFC CacheRpc <20ms): direct neighbors screened by EWMA+hysteresis.
        if filter.max_hops == 1 {
            let mut out = Vec::new();
            for peer in peers.peers() {
                if !is_connected(&peer.node_id) {
                    continue;
                }
                if let Some(targets) = &filter.targets {
                    if !targets.iter().any(|target| target == &peer.node_id) {
                        continue;
                    }
                }
                if let Some(cap) = filter.required_capability {
                    if let Some(edge) = lsdb_edges.iter().find(|edge| {
                        (edge.a == self_id && edge.b == peer.node_id)
                            || (edge.b == self_id && edge.a == peer.node_id)
                    }) {
                        if !edge.supports(Some(cap)) {
                            continue;
                        }
                    } else if cap != Capability::Cache && !lsdb_edges.is_empty() {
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
                    path: vec![self_id.to_owned(), peer.node_id],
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

        // Multi-hop SDN hybrid SPF via petgraph::algo::dijkstra.
        let mut eligible_direct: HashMap<String, Duration> = HashMap::new();
        for peer in peers.peers() {
            if !is_connected(&peer.node_id) {
                continue;
            }
            if let Some(rtt) = quality.evaluate_link(&peer.node_id, transport, None) {
                eligible_direct.insert(peer.node_id, rtt);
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
        // newly discovered first_hop per pass so multi-target queries do not starve alternate relays.
        let mut excluded_first_hops: HashSet<String> = HashSet::new();
        for _pass in 0..3 {
            let Some(root_paths) = spf_tree(
                self_id,
                &lsdb_edges,
                &eligible_direct,
                &excluded_first_hops,
                filter,
            ) else {
                break;
            };
            let mut pass_added: Vec<RouteCandidate> = Vec::new();
            for candidate in root_paths {
                if candidate.hops > filter.max_hops {
                    continue;
                }
                if let Some(limit) = filter.max_rtt {
                    if candidate.estimated_rtt > limit {
                        continue;
                    }
                }
                if let Some(targets) = &target_set {
                    if !targets.contains(candidate.destination.as_str()) {
                        continue;
                    }
                }
                let path = RouteCandidate {
                    destination: candidate.destination,
                    first_hop: candidate.first_hop,
                    path: candidate.path,
                    estimated_rtt: candidate.estimated_rtt,
                    hops: candidate.hops,
                    transport,
                };
                if !candidates
                    .iter()
                    .chain(pass_added.iter())
                    .any(|existing: &RouteCandidate| existing.path == path.path)
                {
                    pass_added.push(path);
                }
            }
            if pass_added.is_empty() {
                break;
            }
            pass_added.sort_unstable_by(|a, b| {
                (a.estimated_rtt, a.hops, &a.path).cmp(&(b.estimated_rtt, b.hops, &b.path))
            });
            if let Some(best) = pass_added.first() {
                excluded_first_hops.insert(best.first_hop.clone());
            }
            candidates.extend(pass_added);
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

struct SpfCandidate {
    destination: String,
    first_hop: String,
    path: Vec<String>,
    estimated_rtt: Duration,
    hops: usize,
}

fn spf_tree(
    self_id: &str,
    lsdb_edges: &[LsdbEdge],
    direct_rtts: &HashMap<String, Duration>,
    excluded_first_hops: &HashSet<String>,
    filter: &RouteFilter,
) -> Option<Vec<SpfCandidate>> {
    let mut graph = UnGraph::<String, u64>::new_undirected();
    let mut indices = HashMap::new();
    let mut node_idx = |name: &str, graph: &mut UnGraph<String, u64>| {
        *indices
            .entry(name.to_owned())
            .or_insert_with(|| graph.add_node(name.to_owned()))
    };
    let origin_idx = node_idx(self_id, &mut graph);

    for edge in lsdb_edges {
        if !edge.supports(filter.required_capability) {
            continue;
        }
        let touches_self = edge.a == self_id || edge.b == self_id;
        let peer_rtt = if touches_self {
            let neighbor = if edge.a == self_id { &edge.b } else { &edge.a };
            if excluded_first_hops.contains(neighbor) {
                continue;
            }
            match direct_rtts.get(neighbor) {
                Some(rtt) => u64::try_from(rtt.as_micros()).unwrap_or(u64::MAX).max(100),
                None => continue, // Only traverse self-incident links that are actually live.
            }
        } else {
            edge.rtt_micros.max(100)
        };
        let u = node_idx(&edge.a, &mut graph);
        let v = node_idx(&edge.b, &mut graph);
        if let Some(existing) = graph.find_edge(u, v) {
            if graph[existing] > peer_rtt {
                graph[existing] = peer_rtt;
            }
        } else {
            graph.add_edge(u, v, peer_rtt);
        }
    }

    let costs = dijkstra(&graph, origin_idx, None, |edge| {
        edge.weight().saturating_add(HOP_PENALTY_MICROS)
    });

    // Reconstruct shortest paths iteratively via predecessor relaxation matching Dijkstra costs.
    let mut parent: HashMap<petgraph::graph::NodeIndex, petgraph::graph::NodeIndex> = HashMap::new();
    let mut sorted_nodes: Vec<_> = costs.iter().collect();
    sorted_nodes.sort_unstable_by_key(|(idx, cost)| (**cost, graph[**idx].as_str()));

    for (idx, total_cost) in &sorted_nodes {
        if *idx == &origin_idx {
            continue;
        }
        for edge in graph.edges(**idx) {
            let prev = if edge.source() == **idx {
                edge.target()
            } else {
                edge.source()
            };
            if let Some(prev_cost) = costs.get(&prev) {
                if prev_cost.saturating_add(edge.weight().saturating_add(HOP_PENALTY_MICROS))
                    == **total_cost
                {
                    parent.insert(**idx, prev);
                    break;
                }
            }
        }
    }

    let mut out = Vec::new();
    for (&dest_idx, &total_cost) in &costs {
        if dest_idx == origin_idx {
            continue;
        }
        let mut rev_path = Vec::new();
        let mut cursor = dest_idx;
        let mut guard = 0usize;
        while cursor != origin_idx {
            rev_path.push(graph[cursor].clone());
            let Some(&prev) = parent.get(&cursor) else {
                rev_path.clear();
                break;
            };
            cursor = prev;
            guard += 1;
            if guard > filter.max_hops + 1 {
                rev_path.clear();
                break;
            }
        }
        if rev_path.is_empty() {
            continue;
        }
        rev_path.push(self_id.to_owned());
        rev_path.reverse();
        let hops = rev_path.len() - 1;
        let first_hop = rev_path[1].clone();
        let raw_rtt_micros = total_cost.saturating_sub(HOP_PENALTY_MICROS * hops as u64);
        out.push(SpfCandidate {
            destination: graph[dest_idx].clone(),
            first_hop,
            path: rev_path,
            estimated_rtt: Duration::from_micros(raw_rtt_micros),
            hops,
        });
    }
    Some(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::identity::{NodeIdentity, PeerEntry};
    use std::net::SocketAddr;

    #[test]
    fn dijkstra_picks_two_hop_shortcut_over_high_rtt_direct_link() {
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
