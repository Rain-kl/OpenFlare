use anyhow::{ensure, Result};
use petgraph::{algo::dijkstra, graph::DiGraph, visit::EdgeRef, Direction::Incoming};
use serde::Deserialize;
use std::{
    collections::{BTreeMap, HashMap, HashSet},
    time::{Duration, SystemTime, UNIX_EPOCH},
};

const MAX_TWO_HOP_EDGES: usize = super::MAX_NEIGHBORS * super::MAX_NEIGHBORS;
const MAX_THREE_HOP_EDGES: usize = 52;
// A full local three-hop view, one bridge at the root with two more hops,
// and one at a local neighbor with one more hop.
const MAX_BACKBONE_EDGES: usize = MAX_THREE_HOP_EDGES + (1 + 4 + 12) + (1 + 4);
pub(crate) const MAX_GRAPH_BYTES: usize = 48 << 10;
const MAX_BACKBONE_SOURCES: usize = 34;
const MAX_RTT_MICROS: u64 = 10_000_000;
const MAX_GRAPH_AGE_SECONDS: u64 = 30;

#[derive(Clone, Debug, Deserialize)]
pub(crate) struct Edge {
    a: String,
    b: String,
    pub(super) connection_id: String,
    rtt_micros: u64,
    #[serde(default)]
    valid_until_unix: u64,
    #[serde(default)]
    a_certificate_sha256: String,
    #[serde(default)]
    b_certificate_sha256: String,
    #[serde(default)]
    adaptive: bool,
    #[serde(default)]
    topology_graph: bool,
    #[serde(default)]
    three_hop: bool,
    #[serde(default)]
    pub(super) backbone: bool,
    #[serde(default)]
    backbone_route: bool,
    #[serde(default)]
    pub(super) compute: bool,
}

#[derive(Default)]
pub(crate) struct Graph {
    edges: Vec<Edge>,
    pub(super) two_hop: bool,
    three_hop: bool,
    pub(super) extended: Vec<super::route::Path>,
    sources: Vec<String>,
}

#[derive(Deserialize)]
pub(crate) struct BackboneGraph {
    edges: Vec<Edge>,
    sources: Vec<String>,
}

impl Graph {
    pub(crate) fn backbone(resource: BackboneGraph, origin: &str) -> Result<Self> {
        ensure!(
            resource.sources.len() <= MAX_BACKBONE_SOURCES
                && resource
                    .sources
                    .iter()
                    .all(|id| (1..=64).contains(&id.len()))
                && resource.sources.windows(2).all(|pair| pair[0] < pair[1]),
            "invalid OFC backbone sources"
        );
        let mut graph = Self::new(resource.edges, "backbone.v1", origin)?;
        graph.sources = resource.sources;
        Ok(graph)
    }

    pub(super) fn knows_source(&self, node: &str) -> bool {
        self.sources
            .binary_search_by(|id| id.as_str().cmp(node))
            .is_ok()
    }

    pub(super) fn len(&self) -> usize {
        self.edges.len()
    }

    pub(super) fn same_topology(&self, other: &Self) -> bool {
        self.two_hop == other.two_hop
            && self.three_hop == other.three_hop
            && self.edges.len() == other.edges.len()
            && self.edges.iter().zip(&other.edges).all(|(left, right)| {
                left.a == right.a
                    && left.b == right.b
                    && left.connection_id == right.connection_id
                    && left.adaptive == right.adaptive
                    && left.topology_graph == right.topology_graph
                    && left.three_hop == right.three_hop
                    && left.backbone == right.backbone
                    && left.backbone_route == right.backbone_route
                    && left.compute == right.compute
            })
    }

    pub(crate) fn new(edges: Vec<Edge>, revision: &str, origin: &str) -> Result<Self> {
        let backbone = revision == "backbone.v1";
        let three_hop = backbone || revision == "three-hop.v1";
        let two_hop = three_hop || revision == "two-hop.v1";
        let limit = if backbone {
            MAX_BACKBONE_EDGES
        } else if three_hop {
            MAX_THREE_HOP_EDGES
        } else {
            MAX_TWO_HOP_EDGES
        };
        ensure!(edges.len() <= limit, "OFC graph exceeds its edge limit");
        let mut seen = HashSet::with_capacity(edges.len());
        let mut degree = HashMap::new();
        let mut backbone_nodes = HashSet::new();
        for edge in &edges {
            ensure!(
                !edge.a.is_empty()
                    && edge.a < edge.b
                    && edge.b.len() <= 64
                    && edge.a.len() <= 64
                    && is_hex(&edge.connection_id, 32)
                    && (!two_hop
                        || (edge.valid_until_unix != 0
                            && is_hex(&edge.a_certificate_sha256, 64)
                            && is_hex(&edge.b_certificate_sha256, 64)))
                    && (1..=MAX_RTT_MICROS).contains(&edge.rtt_micros),
                "invalid OFC graph edge"
            );
            ensure!(seen.insert((&edge.a, &edge.b)), "duplicate OFC graph edge");
            if edge.backbone {
                ensure!(
                    backbone
                        && edge.backbone_route
                        && edge.three_hop
                        && backbone_nodes.insert(&edge.a)
                        && backbone_nodes.insert(&edge.b),
                    "invalid OFC backbone edge"
                );
            } else if three_hop {
                for node in [&edge.a, &edge.b] {
                    let count = degree.entry(node).or_insert(0);
                    *count += 1;
                    ensure!(
                        *count <= super::MAX_NEIGHBORS,
                        "OFC graph exceeds its node degree limit"
                    );
                }
            }
        }
        let mut graph = Self {
            edges,
            two_hop,
            three_hop,
            extended: Vec::new(),
            sources: Vec::new(),
        };
        if three_hop {
            graph.extended = graph.three_hop_paths(origin);
        }
        Ok(graph)
    }

    pub(super) fn authorized_path(&self, path: &super::route::Path) -> Result<Vec<&Edge>> {
        let edges = path
            .nodes
            .windows(2)
            .zip(&path.links)
            .map(|(pair, link)| {
                self.edge(&pair[0], &pair[1], link)
                    .ok_or_else(|| anyhow::anyhow!("OFC route link expired"))
            })
            .collect::<Result<Vec<_>>>()?;
        ensure!(
            edges.windows(2).all(|pair| pair[0].can_route_with(pair[1])),
            "OFC route uses an incompatible topology graph"
        );
        ensure!(
            edges.len() <= 2 || (self.three_hop && edges.iter().all(|edge| edge.three_hop)),
            "OFC three-hop routing is disabled"
        );
        ensure!(
            allows_backbone_path(edges.iter().copied()),
            "OFC backbone route is not authorized"
        );
        Ok(edges)
    }

    fn three_hop_paths(&self, origin: &str) -> Vec<super::route::Path> {
        let mut paths = Vec::new();
        for (first, incoming) in self.adjacent(origin).filter(|(_, edge)| edge.three_hop) {
            // Use separate hop layers. Reaching a vertex cheaply at one depth
            // must not erase a route with a different remaining hop allowance.
            let mut graph = DiGraph::new();
            let start = graph.add_node(first);
            let mut destinations = BTreeMap::new();
            for (via, middle) in self.adjacent(first) {
                if via == origin || !middle.three_hop || !incoming.can_route_with(middle) {
                    continue;
                }
                let transit = graph.add_node(via);
                graph.add_edge(start, transit, middle);
                for (target, last) in self.adjacent(via) {
                    if target == origin
                        || target == first
                        || !last.three_hop
                        || !middle.can_route_with(last)
                        || !allows_backbone_path([incoming, middle, last])
                    {
                        continue;
                    }
                    let end = *destinations
                        .entry(target)
                        .or_insert_with(|| graph.add_node(target));
                    graph.add_edge(transit, end, last);
                }
            }
            let costs = dijkstra(&graph, start, None, |edge| edge.weight().cost());
            for (target, end) in destinations {
                let Some(last) = graph
                    .edges_directed(end, Incoming)
                    .find(|edge| costs[&edge.source()] + edge.weight().cost() == costs[&end])
                else {
                    continue;
                };
                let via = last.source();
                let middle = graph
                    .edges_directed(via, Incoming)
                    .next()
                    .expect("OFC route has one middle edge");
                paths.push(super::route::Path {
                    nodes: [origin, first, graph[via], target]
                        .map(str::to_owned)
                        .into(),
                    links: vec![
                        incoming.connection_id.clone(),
                        middle.weight().connection_id.clone(),
                        last.weight().connection_id.clone(),
                    ],
                });
            }
        }
        paths
    }

    pub(super) fn edge(&self, from: &str, to: &str, connection_id: &str) -> Option<&Edge> {
        let now = unix_time();
        self.edges.iter().find(|edge| {
            edge.active(now) && edge.other(from) == Some(to) && edge.connection_id == connection_id
        })
    }

    pub(super) fn adjacent<'a>(
        &'a self,
        node: &'a str,
    ) -> impl Iterator<Item = (&'a str, &'a Edge)> {
        let now = unix_time();
        self.edges.iter().filter_map(move |edge| {
            edge.active(now)
                .then(|| edge.other(node))
                .flatten()
                .map(|to| (to, edge))
        })
    }

    pub(super) fn compute_paths(
        &self,
        origin: &str,
        first: &str,
        link: &str,
        targets: &[String],
        rtt: Duration,
    ) -> Vec<(Duration, super::route::Path)> {
        let Some(edge) = self.edge(origin, first, link).filter(|edge| edge.compute) else {
            return Vec::new();
        };
        let mut candidates = Vec::new();
        let mut path = super::route::Path {
            nodes: vec![origin.into(), first.into()],
            links: vec![link.into()],
        };
        // Enumerate the bounded OFC graph. With at most three hops, each valid
        // alternate can be tried before sending a request to the executor.
        self.extend_compute_paths(&mut path, targets, edge.cost().max(rtt), &mut candidates);
        candidates
    }

    fn extend_compute_paths(
        &self,
        path: &mut super::route::Path,
        targets: &[String],
        cost: Duration,
        candidates: &mut Vec<(Duration, super::route::Path)>,
    ) {
        let node = path.nodes.last().expect("Compute path has a first hop");
        if targets.contains(node) {
            candidates.push((cost, path.clone()));
        }
        if path.links.len() >= if self.three_hop { 3 } else { 2 } {
            return;
        }
        let node = node.clone();
        for (next, edge) in self.adjacent(&node).filter(|(_, edge)| edge.compute) {
            if path.nodes.iter().any(|visited| visited == next) {
                continue;
            }
            path.nodes.push(next.into());
            path.links.push(edge.connection_id.clone());
            if self.authorized_path(path).is_ok() {
                self.extend_compute_paths(path, targets, cost + edge.cost(), candidates);
            }
            path.nodes.pop();
            path.links.pop();
        }
    }
}

impl Edge {
    pub(super) fn can_route_with(&self, next: &Self) -> bool {
        ((!self.adaptive && !next.adaptive) || (self.topology_graph && next.topology_graph))
            && allows_backbone_path([self, next])
    }

    pub(super) fn cost(&self) -> Duration {
        Duration::from_micros(self.rtt_micros)
    }

    pub(super) fn certificate(&self, node: &str) -> &str {
        if node == self.a {
            &self.a_certificate_sha256
        } else {
            &self.b_certificate_sha256
        }
    }

    fn other(&self, node: &str) -> Option<&str> {
        if node == self.a {
            Some(&self.b)
        } else if node == self.b {
            Some(&self.a)
        } else {
            None
        }
    }

    fn active(&self, now: u64) -> bool {
        self.valid_until_unix == 0
            || (self.valid_until_unix > now && self.valid_until_unix <= now + MAX_GRAPH_AGE_SECONDS)
    }
}

fn allows_backbone_path<'a>(edges: impl IntoIterator<Item = &'a Edge>) -> bool {
    let mut crossings = 0;
    let mut authorized = true;
    for edge in edges {
        crossings += usize::from(edge.backbone);
        authorized &= edge.backbone_route;
    }
    crossings == 0 || (crossings == 1 && authorized)
}

pub(super) fn unix_time() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs()
}

fn is_hex(value: &str, length: usize) -> bool {
    value.len() == length && value.bytes().all(|byte| byte.is_ascii_hexdigit())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn chooses_the_lowest_rtt_authorized_route_through_the_same_first_hop() {
        let edge = |a: &str, b: &str, id: u8, rtt_micros, three_hop| Edge {
            a: a.to_owned(),
            b: b.to_owned(),
            connection_id: format!("{id:032x}"),
            rtt_micros,
            valid_until_unix: unix_time() + 20,
            a_certificate_sha256: "1".repeat(64),
            b_certificate_sha256: "1".repeat(64),
            adaptive: false,
            topology_graph: true,
            three_hop,
            backbone: false,
            backbone_route: false,
            compute: true,
        };
        let graph = Graph::new(
            vec![
                edge("a", "b", 1, 1_000, true),
                edge("b", "c", 2, 4_000, true),
                edge("c", "f", 3, 4_000, true),
                edge("b", "d", 4, 2_000, true),
                edge("d", "f", 5, 3_000, true),
                edge("b", "e", 6, 1_000, true),
                edge("e", "f", 7, 1_000, false),
            ],
            "three-hop.v1",
            "a",
        )
        .unwrap();
        let path = graph
            .extended
            .iter()
            .find(|path| path.nodes.last().is_some_and(|id| id == "f"))
            .unwrap();
        assert_eq!(path.nodes, ["a", "b", "d", "f"]);
        assert_eq!(
            graph
                .authorized_path(path)
                .unwrap()
                .iter()
                .map(|edge| edge.cost())
                .sum::<Duration>(),
            Duration::from_millis(6)
        );
    }
}
