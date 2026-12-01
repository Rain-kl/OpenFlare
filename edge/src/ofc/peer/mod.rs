pub(crate) mod archive;
pub(crate) mod compute;
pub(crate) mod fill;
pub(crate) mod graph;
pub(crate) mod http_cache;
mod identity;
mod route;

use anyhow::{ensure, Context, Result};
use async_trait::async_trait;
use base64::{engine::general_purpose::STANDARD, Engine};
use bytes::Bytes;
use identity::{Identity, SERVER_NAME};
use lru::LruCache;
use quinn::{Connection, Endpoint};
use rustls::pki_types::CertificateDer;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    collections::HashMap,
    net::{Ipv4Addr, Ipv6Addr, SocketAddr},
    num::NonZeroUsize,
    sync::{Arc, Mutex, OnceLock},
    time::{Duration, Instant},
};
use tokio::{
    io::AsyncReadExt,
    sync::{mpsc, Semaphore},
    time::timeout,
};

const MAX_NEIGHBORS: usize = 4;
const MAX_INBOUND_HANDSHAKES: usize = MAX_NEIGHBORS + 1;
const MAX_CERTIFICATE_BYTES: usize = 768;
const MAX_PARTS: usize = 4;
const MAX_REQUEST: usize = 8192;
const PEER_BUDGET: Duration = Duration::from_millis(75);
const MIN_FIRST_RESPONSE_BUDGET: Duration = Duration::from_millis(20);
const FIRST_RESPONSE_MARGIN: Duration = Duration::from_millis(12);
const THREE_HOP_ATTEMPT_BUDGET: Duration = Duration::from_millis(60);
const BACKBONE_ATTEMPT_BUDGET: Duration = Duration::from_millis(70);
const BACKBONE_MAX_RTT: Duration = Duration::from_millis(55);
const SERVER_BUDGET: Duration = Duration::from_millis(300);
const DRAIN_BUDGET: Duration = SERVER_BUDGET;
const DIRECTORY_LEASE: Duration = Duration::from_secs(30);
const CONNECT_TIMEOUT: Duration = Duration::from_secs(2);
const MAX_DIAL_BACKOFF: Duration = Duration::from_secs(30);
const MISS_LIFETIME: Duration = Duration::from_secs(2);
const HIT_LIFETIME: Duration = Duration::from_secs(30);
pub(crate) const ORIGIN_JOIN_BUDGET: Duration = Duration::from_millis(25);

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub(crate) struct Neighbor {
    node_id: String,
    address: SocketAddr,
    certificate: String,
    #[serde(skip)]
    probe: bool,
    #[serde(skip)]
    staging: bool,
    #[serde(skip)]
    backbone: bool,
}

#[derive(Default, Deserialize)]
pub(crate) struct TopologyDirectory {
    neighbors: Vec<Neighbor>,
    staging: Option<Neighbor>,
    #[serde(default)]
    drain_link: String,
}

impl From<Vec<Neighbor>> for TopologyDirectory {
    fn from(neighbors: Vec<Neighbor>) -> Self {
        Self {
            neighbors,
            ..Self::default()
        }
    }
}

#[derive(Serialize)]
pub(crate) struct Advertisement {
    port: u16,
    certificate: String,
    probe_supported: bool,
    topology_supported: bool,
    topology_graph_supported: bool,
    three_hop_supported: bool,
    backbone_supported: bool,
    compute_supported: bool,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    links: Vec<LinkObservation>,
}

#[derive(Serialize)]
struct LinkObservation {
    node_id: String,
    connection_id: String,
    rtt_micros: u64,
    sent_packets: u64,
    lost_packets: u64,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    probe: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    staging: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    backbone: bool,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum LinkRole {
    Regional,
    Probe,
    Backbone,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub(crate) enum Kind {
    Index,
    Data,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub(crate) struct Object {
    pub(crate) project: u64,
    pub(crate) deployment: u64,
    pub(crate) artifact: [u8; 32],
    pub(crate) kind: Kind,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub(crate) struct Part {
    pub(crate) position: u64,
    pub(crate) length: u32,
    pub(crate) digest: [u8; 32],
}

#[derive(Serialize, Deserialize)]
struct Request {
    object: Object,
    parts: Vec<Part>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    join_origin: bool,
}

#[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
enum SourcePriority {
    Located,
    Nearby,
    Backbone,
    Unlocated,
}

struct Candidate {
    node: String,
    connection: Connection,
    key: PathKey,
    route: Option<route::Path>,
    owners: Option<String>,
    source_priority: SourcePriority,
    unknown: bool,
    cost: Duration,
    first_response_budget: Duration,
    backbone: bool,
}

impl Candidate {
    fn is_three_hop(&self) -> bool {
        self.route.as_ref().is_some_and(route::Path::is_three_hop)
    }
}

#[derive(Deserialize)]
#[serde(untagged)]
enum Message {
    HttpCache(http_cache::Request),
    Routed(route::Envelope),
    BatchRead(Request),
    Fill(fill::FillRequest<Request>),
    Archive(archive::Request),
}

impl Request {
    fn validate(&self) -> Result<()> {
        ensure!(
            self.object.project > 0 && self.object.deployment > 0,
            "invalid OFC object"
        );
        let max_size = match self.object.kind {
            Kind::Index => {
                ensure!(self.parts.len() == 1, "invalid OFC index request");
                1 << 20
            }
            Kind::Data => super::BLOCK_SIZE,
        };
        ensure!(
            (1..=MAX_PARTS).contains(&self.parts.len())
                && self
                    .parts
                    .iter()
                    .all(|part| (1..=max_size as u32).contains(&part.length)
                        && part.position < u64::MAX)
                && self
                    .parts
                    .windows(2)
                    .all(|parts| parts[0].position < parts[1].position),
            "invalid OFC batch"
        );
        Ok(())
    }
}

#[async_trait]
pub(crate) trait Source: Send + Sync + 'static {
    async fn read_local(
        &self,
        object: Object,
        parts: &[Part],
        join_origin: bool,
        output: mpsc::Sender<Option<Bytes>>,
    );
    async fn fill_missing(
        &self,
        object: Object,
        parts: &[Part],
        output: mpsc::Sender<Option<Bytes>>,
    );
    fn receive_archive_offer(&self, archive: archive::Archive, connection: Connection);
    fn allow_archive_transfer(&self, archive: archive::Archive) -> bool;
    fn open_cached_archive(&self, archive: archive::Archive) -> Option<super::ArchiveReader>;
}

pub(crate) struct Regional {
    node_id: String,
    identity: Identity,
    endpoint: Endpoint,
    state: Mutex<State>,
    requests: Arc<Semaphore>,
    archive_uploads: Arc<Semaphore>,
    forwards: Semaphore,
    origin_joins: Semaphore,
    http_source: OnceLock<&'static dyn http_cache::Source>,
    http_exports: Semaphore,
    compute_routes: crate::control::compute_routing::RemoteRoutes,
    compute_streams: Semaphore,
}

struct State {
    neighbors: Vec<Neighbor>,
    connections: HashMap<String, PeerConnection>,
    probe: Option<PeerConnection>,
    draining: Option<PeerConnection>,
    dial_failures: HashMap<String, DialFailure>,
    graph: graph::Graph,
    owners: Option<fill::Owners>,
    expires: Option<Instant>,
    epoch: u64,
    hints: LruCache<(PathKey, Object, Part), Hint>,
    routed_reads: LruCache<PathKey, ReadQuality>,
}

#[derive(Clone, PartialEq, Eq, Hash)]
struct PathKey {
    first: usize,
    downstream: Vec<String>,
    fill: bool,
}

struct DialFailure {
    delay: Duration,
    retry_at: Instant,
}

struct PeerConnection {
    connection: Connection,
    connection_id: String,
    quality: ReadQuality,
    staging: bool,
    backbone: bool,
}

#[derive(Default)]
struct ReadQuality {
    first_response: Option<Duration>,
    first_byte: Option<Duration>,
    tail: Option<TailTiming>,
    retry_after: Option<Instant>,
}

struct TailTiming {
    per_block: Duration,
    observed_at: Instant,
}

impl TailTiming {
    fn current(&self, now: Instant) -> bool {
        now.duration_since(self.observed_at) < HIT_LIFETIME
    }
}

impl ReadQuality {
    fn expected_read(&self, rtt: Duration, tail_bytes: u32, now: Instant) -> Duration {
        let first = self.first_byte.unwrap_or(rtt);
        let per_block = self
            .tail
            .as_ref()
            .filter(|sample| sample.current(now))
            .map_or(Duration::ZERO, |sample| sample.per_block);
        let tail = per_block.saturating_mul(tail_bytes) / super::BLOCK_SIZE as u32;
        first.saturating_add(tail)
    }

    fn observe_tail(&mut self, observation: &FetchObservation, now: Instant) {
        if observation.tail_bytes == 0 {
            return;
        }
        let Some((first, last)) = observation.first_byte.zip(observation.last_byte) else {
            return;
        };
        let duration = last.saturating_sub(first);
        let sample = duration.saturating_mul(super::BLOCK_SIZE as u32) / observation.tail_bytes;
        let previous = self.tail.as_ref().filter(|sample| sample.current(now));
        let per_block = previous.map_or(sample, |previous| previous.per_block * 3 / 4 + sample / 4);
        self.tail = Some(TailTiming {
            per_block,
            observed_at: now,
        });
    }
}

fn first_response_budget(rtt: Duration, observed: Option<Duration>) -> Duration {
    let estimate = rtt.saturating_mul(3).saturating_add(FIRST_RESPONSE_MARGIN);
    estimate
        .max(observed.unwrap_or_default().saturating_mul(2))
        .clamp(MIN_FIRST_RESPONSE_BUDGET, PEER_BUDGET)
}

#[derive(Default)]
struct FetchObservation {
    hits: [bool; MAX_PARTS],
    first_response: Option<Duration>,
    first_byte: Option<Duration>,
    last_byte: Option<Duration>,
    tail_bytes: u32,
    complete: bool,
}

impl FetchObservation {
    fn record_part(&mut self, index: usize, length: u32, elapsed: Duration) {
        if self.first_byte.is_some() {
            self.tail_bytes += length;
            self.last_byte = Some(elapsed);
        } else {
            self.first_byte = Some(elapsed);
        }
        self.hits[index] = true;
    }
}

struct Hint {
    hit: bool,
    expires: Instant,
}

impl Default for State {
    fn default() -> Self {
        Self {
            neighbors: Vec::new(),
            connections: HashMap::new(),
            probe: None,
            draining: None,
            dial_failures: HashMap::new(),
            graph: graph::Graph::default(),
            owners: None,
            expires: None,
            epoch: 0,
            hints: LruCache::new(NonZeroUsize::new(1024).expect("positive OFC hint capacity")),
            routed_reads: LruCache::new(
                NonZeroUsize::new(32).expect("positive OFC route capacity"),
            ),
        }
    }
}

impl Regional {
    pub(crate) fn node_id(&self) -> &str {
        &self.node_id
    }

    pub(crate) fn bind(
        node_id: &str,
        port: u16,
        compute_routes: crate::control::compute_routing::RemoteRoutes,
    ) -> Result<Arc<Self>> {
        let identity = Identity::new(node_id)?;
        let endpoint = Endpoint::client(SocketAddr::from((Ipv6Addr::UNSPECIFIED, port)))
            .or_else(|_| Endpoint::client(SocketAddr::from((Ipv4Addr::UNSPECIFIED, port))))?;
        Ok(Arc::new(Self {
            node_id: node_id.to_owned(),
            identity,
            endpoint,
            state: Mutex::default(),
            requests: Arc::new(Semaphore::new(16)),
            archive_uploads: Arc::new(Semaphore::new(1)),
            forwards: Semaphore::new(2),
            origin_joins: Semaphore::new(4),
            http_source: OnceLock::new(),
            http_exports: Semaphore::new(4),
            compute_routes,
            compute_streams: Semaphore::new(compute::MAX_STREAMS),
        }))
    }

    pub(crate) fn advertisement(&self) -> Option<Advertisement> {
        let state = self.state.lock().expect("OFC regional state lock poisoned");
        let mut links = Vec::new();
        if state.active() {
            let probe = state.neighbors.iter().find(|neighbor| neighbor.probe);
            let probe = probe
                .zip(state.probe.as_ref())
                .map(|(neighbor, connection)| (&neighbor.node_id, connection, true));
            for (id, peer, probe) in state
                .connections
                .iter()
                .map(|(id, peer)| (id, peer, false))
                .chain(probe)
            {
                if peer.connection.close_reason().is_none() {
                    let stats = peer.connection.stats().path;
                    links.push(LinkObservation {
                        node_id: id.clone(),
                        connection_id: peer.connection_id.clone(),
                        rtt_micros: stats.rtt.as_micros().try_into().unwrap_or(u64::MAX),
                        sent_packets: stats.sent_packets,
                        lost_packets: stats.lost_packets,
                        probe,
                        staging: peer.staging,
                        backbone: peer.backbone,
                    });
                }
            }
            links.sort_unstable_by(|a, b| a.node_id.cmp(&b.node_id));
        }
        Some(Advertisement {
            port: self.endpoint.local_addr().ok()?.port(),
            certificate: STANDARD.encode(self.identity.certificate.as_ref()),
            probe_supported: true,
            topology_supported: true,
            topology_graph_supported: true,
            three_hop_supported: true,
            backbone_supported: true,
            compute_supported: true,
            links,
        })
    }

    pub(crate) fn directory_epoch(&self) -> u64 {
        self.state
            .lock()
            .expect("OFC regional state lock poisoned")
            .epoch
    }

    pub(crate) fn reconcile(
        &self,
        epoch: u64,
        directory: TopologyDirectory,
        probe: Option<Neighbor>,
        backbone: Option<Neighbor>,
    ) -> Result<()> {
        let TopologyDirectory {
            mut neighbors,
            staging,
            drain_link,
        } = directory;
        ensure!(neighbors.len() <= MAX_NEIGHBORS, "too many OFC neighbors");
        let extra = if let Some(mut staging) = staging {
            staging.staging = true;
            Some(staging)
        } else {
            probe.map(|mut neighbor| {
                neighbor.probe = true;
                neighbor
            })
        };
        if let Some(extra) = extra.filter(|extra| {
            neighbors.iter().all(|neighbor| {
                extra.node_id != neighbor.node_id && extra.certificate != neighbor.certificate
            })
        }) {
            neighbors.push(extra);
        }
        if let Some(mut backbone) = backbone {
            backbone.backbone = true;
            neighbors.push(backbone);
        }
        for (index, neighbor) in neighbors.iter().enumerate() {
            ensure!(
                neighbor.node_id != self.node_id
                    && neighbor.address.port() != 0
                    && !neighbor.address.ip().is_unspecified()
                    && !neighbor.address.ip().is_multicast()
                    && neighbors[..index].iter().all(|previous| {
                        previous.node_id != neighbor.node_id
                            && previous.certificate != neighbor.certificate
                    }),
                "invalid OFC neighbor"
            );
        }
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        if state.epoch != epoch {
            return Ok(());
        }
        if state.draining.as_ref().is_some_and(|peer| {
            peer.connection_id != drain_link || peer.connection.close_reason().is_some()
        }) {
            state.close_drain(b"OFC drain authorization ended");
        }
        if state.neighbors != neighbors {
            let config = if neighbors.is_empty() {
                None
            } else {
                let certificates = neighbors
                    .iter()
                    .map(Neighbor::certificate)
                    .collect::<Result<Vec<_>>>()?;
                Some(self.identity.server(
                    certificates.into_iter(),
                    neighbors.iter().any(|neighbor| neighbor.probe),
                )?)
            };
            self.endpoint.set_server_config(config);
            let previous = std::mem::replace(&mut state.neighbors, neighbors);
            let State {
                connections,
                dial_failures,
                neighbors,
                probe,
                draining,
                ..
            } = &mut *state;
            connections.retain(|id, peer| {
                let next = neighbors
                    .iter()
                    .find(|peer| !peer.probe && &peer.node_id == id)
                    .filter(|next| previous.iter().any(|old| old.same_endpoint(next)));
                if let Some(next) = next {
                    peer.staging = next.staging;
                    return true;
                }
                if peer.connection_id == drain_link && draining.is_none() {
                    let connection = peer.connection.clone();
                    let close = connection.clone();
                    tokio::spawn(async move {
                        tokio::time::sleep(DRAIN_BUDGET).await;
                        close.close(0u32.into(), b"OFC link drained");
                    });
                    *draining = Some(PeerConnection {
                        connection,
                        connection_id: peer.connection_id.clone(),
                        quality: ReadQuality::default(),
                        staging: false,
                        backbone: peer.backbone,
                    });
                } else {
                    peer.connection
                        .close(0u32.into(), b"OFC membership changed");
                }
                false
            });
            dial_failures.retain(|id, _| {
                neighbors
                    .iter()
                    .any(|peer| &peer.node_id == id && previous.contains(peer))
            });
            if !neighbors
                .iter()
                .any(|candidate| candidate.probe && previous.contains(candidate))
            {
                if let Some(peer) = probe.take() {
                    peer.connection.close(0u32.into(), b"OFC probe changed");
                }
            }
        }
        state.expires = Some(Instant::now() + DIRECTORY_LEASE);
        Ok(())
    }

    pub(crate) fn revoke(&self) {
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        self.endpoint.set_server_config(None);
        state.neighbors.clear();
        state.expires = None;
        state.epoch += 1;
        for (_, peer) in state.connections.drain() {
            peer.connection
                .close(0u32.into(), b"OFC membership revoked");
        }
        if let Some(peer) = state.probe.take() {
            peer.connection
                .close(0u32.into(), b"OFC membership revoked");
        }
        state.close_drain(b"OFC membership revoked");
        state.hints.clear();
        state.routed_reads.clear();
        state.dial_failures.clear();
        state.graph = graph::Graph::default();
        state.owners = None;
    }

    pub(crate) fn reconcile_graph(&self, epoch: u64, graph: graph::Graph) {
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        if state.epoch == epoch && state.active() {
            if !graph.same_topology(&state.graph) {
                tracing::debug!(edges = graph.len(), "OFC link graph applied");
            }
            state.graph = graph;
        }
    }

    pub(crate) fn reconcile_fill_owners(&self, epoch: u64, owners: Option<fill::Owners>) {
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        if state.epoch == epoch && state.active() {
            if state.owners.as_ref().map(fill::Owners::revision)
                != owners.as_ref().map(fill::Owners::revision)
            {
                tracing::debug!(
                    enabled = owners.is_some(),
                    "OFC fill owner directory updated"
                );
            }
            state.owners = owners;
        }
    }

    pub(crate) async fn run(self: Arc<Self>, source: Arc<dyn Source>) {
        let dialing = self.dial_loop(source.clone(), LinkRole::Regional);
        let probing = self.dial_loop(source.clone(), LinkRole::Probe);
        let backbone = self.dial_loop(source.clone(), LinkRole::Backbone);
        let accepting = self.accept_loop(source);
        let expiring = self.expire_loop();
        tokio::join!(dialing, probing, backbone, accepting, expiring);
    }

    pub(crate) fn attach_http_cache(&self, cache: &'static dyn http_cache::Source) {
        let _ = self.http_source.set(cache);
    }

    async fn expire_loop(&self) {
        loop {
            tokio::time::sleep(Duration::from_secs(1)).await;
            let mut state = self.state.lock().expect("OFC regional state lock poisoned");
            if !state.active() && !state.neighbors.is_empty() {
                self.endpoint.set_server_config(None);
                state.neighbors.clear();
                state.dial_failures.clear();
                state.graph = graph::Graph::default();
                state.owners = None;
                for (_, peer) in state.connections.drain() {
                    peer.connection
                        .close(0u32.into(), b"OFC membership expired");
                }
                if let Some(peer) = state.probe.take() {
                    peer.connection
                        .close(0u32.into(), b"OFC membership expired");
                }
                state.close_drain(b"OFC membership expired");
            }
        }
    }

    async fn accept_loop(self: &Arc<Self>, source: Arc<dyn Source>) {
        let handshakes = Arc::new(Semaphore::new(MAX_INBOUND_HANDSHAKES));
        while let Some(incoming) = self.endpoint.accept().await {
            if !incoming.remote_address_validated() {
                if let Err(error) = incoming.retry() {
                    tracing::debug!(%error, "could not validate OFC address");
                }
                continue;
            }
            let Ok(permit) = handshakes.clone().try_acquire_owned() else {
                incoming.refuse();
                continue;
            };
            let regional = self.clone();
            let source = source.clone();
            tokio::spawn(async move {
                if let Ok(Ok(connection)) = timeout(CONNECT_TIMEOUT, incoming).await {
                    regional.establish(connection, None, source);
                }
                drop(permit);
            });
        }
    }

    async fn dial_loop(self: &Arc<Self>, source: Arc<dyn Source>, role: LinkRole) {
        loop {
            let pending = {
                let mut state = self.state.lock().expect("OFC regional state lock poisoned");
                state
                    .connections
                    .retain(|_, peer| peer.connection.close_reason().is_none());
                if state
                    .probe
                    .as_ref()
                    .is_some_and(|peer| peer.connection.close_reason().is_some())
                {
                    state.probe = None;
                }
                if state
                    .draining
                    .as_ref()
                    .is_some_and(|peer| peer.connection.close_reason().is_some())
                {
                    state.draining = None;
                }
                let now = Instant::now();
                state
                    .neighbors
                    .iter()
                    .filter(|peer| {
                        let available = if peer.probe {
                            state.probe.is_none()
                        } else {
                            !state.connections.contains_key(&peer.node_id)
                        };
                        peer.role() == role
                            && self.node_id < peer.node_id
                            && (!(peer.probe || peer.staging) || state.draining.is_none())
                            && available
                            && state
                                .dial_failures
                                .get(&peer.node_id)
                                .is_none_or(|failure| failure.retry_at <= now)
                    })
                    .cloned()
                    .collect::<Vec<_>>()
            };
            for peer in pending {
                let still_allowed = {
                    let state = self.state.lock().expect("OFC regional state lock poisoned");
                    state.active() && state.neighbors.contains(&peer)
                };
                if !still_allowed {
                    continue;
                }
                if let Err(error) = self.dial(&peer, source.clone()).await {
                    self.record_dial_failure(&peer);
                    tracing::debug!(node_id = %peer.node_id, %error, "OFC peer connection failed");
                }
            }
            tokio::time::sleep(Duration::from_millis(rand::random::<u64>() % 500 + 500)).await;
        }
    }

    async fn dial(self: &Arc<Self>, peer: &Neighbor, source: Arc<dyn Source>) -> Result<()> {
        let config = self.identity.client(peer.certificate()?, peer.probe)?;
        let handshake = self
            .endpoint
            .connect_with(config, peer.address, SERVER_NAME)?;
        let connection = timeout(CONNECT_TIMEOUT, handshake).await??;
        self.establish(connection.clone(), Some(peer), source);
        if peer.probe {
            // The remote directory can change while TLS is in flight.
            if let Ok(reason) = timeout(CONNECT_TIMEOUT, connection.closed()).await {
                return Err(reason.into());
            }
            self.state
                .lock()
                .expect("OFC regional state lock poisoned")
                .dial_failures
                .remove(&peer.node_id);
        }
        Ok(())
    }

    fn record_dial_failure(&self, peer: &Neighbor) {
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        if !state.active() || !state.neighbors.contains(peer) {
            return;
        }
        let delay = state
            .dial_failures
            .get(&peer.node_id)
            .map_or(Duration::from_secs(1), |failure| {
                failure.delay.saturating_mul(2)
            })
            .min(MAX_DIAL_BACKOFF);
        let jitter = Duration::from_millis(rand::random::<u64>() % 500);
        state.dial_failures.insert(
            peer.node_id.clone(),
            DialFailure {
                delay,
                retry_at: Instant::now() + delay + jitter,
            },
        );
    }

    fn establish(
        self: &Arc<Self>,
        connection: Connection,
        target: Option<&Neighbor>,
        source: Arc<dyn Source>,
    ) {
        let certificate = connection
            .peer_identity()
            .and_then(|identity| identity.downcast::<Vec<CertificateDer<'static>>>().ok())
            .and_then(|certificates| certificates.first().cloned());
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        let probe = identity::is_probe(&connection);
        let peer = certificate
            .and_then(|certificate| {
                let certificate = STANDARD.encode(certificate.as_ref());
                state
                    .neighbors
                    .iter()
                    .find(|peer| peer.certificate == certificate)
            })
            .filter(|peer| {
                state.active()
                    && probe == Some(peer.probe)
                    && (!(peer.probe || peer.staging) || state.draining.is_none())
                    && match target {
                        Some(target) => target == *peer && self.node_id < peer.node_id,
                        None => peer.node_id < self.node_id,
                    }
            });
        let Some(peer) = peer else {
            connection.close(0u32.into(), b"OFC peer not authorized");
            return;
        };
        let id = peer.node_id.clone();
        let probe = peer.probe;
        let previous = if probe {
            state.probe.as_ref()
        } else {
            state.connections.get(&id)
        };
        if previous.is_some_and(|previous| previous.connection.close_reason().is_none()) {
            connection.close(0u32.into(), b"OFC duplicate connection");
            return;
        }
        let mut session = [0; 16];
        if connection
            .export_keying_material(&mut session, b"openflare-ofc-link-id-v1", b"")
            .is_err()
        {
            connection.close(0u32.into(), b"OFC connection identity unavailable");
            return;
        }
        let peer = PeerConnection {
            connection: connection.clone(),
            connection_id: hex::encode(session),
            quality: ReadQuality::default(),
            staging: peer.staging,
            backbone: peer.backbone,
        };
        if probe {
            tracing::debug!(node_id = %id, "OFC probe connected");
            connection.set_max_concurrent_bi_streams(0u32.into());
            state.probe = Some(peer);
            return;
        }
        tracing::debug!(node_id = %id, "OFC peer connected");
        state.dial_failures.remove(&id);
        state.connections.insert(id.clone(), peer);
        drop(state);
        let regional = self.clone();
        tokio::spawn(async move {
            regional.serve(id, connection, source).await;
        });
    }

    async fn serve(self: Arc<Self>, peer: String, connection: Connection, source: Arc<dyn Source>) {
        while let Ok((send, receive)) = connection.accept_bi().await {
            let allowed = {
                let state = self.state.lock().expect("OFC regional state lock poisoned");
                state.active()
                    && state
                        .connection(&peer)
                        .is_some_and(|peer| peer.connection.stable_id() == connection.stable_id())
            };
            if !allowed {
                drop((send, receive));
                continue;
            }
            let Ok(permit) = self.requests.clone().try_acquire_owned() else {
                drop((send, receive));
                continue;
            };
            let source = source.clone();
            let connection = connection.clone();
            let regional = self.clone();
            let peer = peer.clone();
            tokio::spawn(async move {
                let _permit = permit;
                if let Err(error) = regional
                    .serve_request(&peer, connection, source, send, receive)
                    .await
                {
                    tracing::debug!(%error, "OFC peer request failed");
                }
            });
        }
    }

    pub(crate) async fn offer_archive(&self, archive: archive::Archive) {
        let connection = {
            let state = self.state.lock().expect("OFC regional state lock poisoned");
            if !state.active() {
                return;
            }
            state
                .connections
                .values()
                .filter(|peer| peer.usable() && !peer.backbone)
                .min_by_key(|peer| {
                    peer.quality
                        .first_byte
                        .unwrap_or_else(|| peer.connection.rtt())
                })
                .map(|peer| peer.connection.clone())
        };
        if let Some(connection) = connection {
            archive::offer(&connection, archive).await;
        }
    }

    pub(crate) async fn fetch(
        &self,
        object: Object,
        parts: &[Part],
        required: usize,
        mut publish: impl FnMut(usize, Bytes) + Send,
    ) {
        let now = Instant::now();
        let mut connections = {
            let state = self.state.lock().expect("OFC regional state lock poisoned");
            if !state.active() {
                return;
            }
            let demand = &parts[..required.max(1).min(parts.len())];
            let mut candidates = state.candidates(&self.node_id, object, demand, now);
            candidates.extend(state.fill_candidate(&self.node_id, object, now));
            candidates
        };
        connections.sort_by_key(|path| {
            (
                path.unknown,
                path.owners.is_none(),
                path.source_priority,
                path.cost,
                path.route.is_some(),
            )
        });
        let two_candidates = connections.len() > 1;
        if let Some((first, rest)) = connections.split_first_mut() {
            if first.unknown && !first.backbone && first.owners.is_none() {
                if let Some(index) = rest.iter().position(|path| {
                    path.backbone
                        && (!path.unknown || path.source_priority == SourcePriority::Backbone)
                }) {
                    rest[..=index].rotate_right(1);
                }
            }
        }
        let has_backbone_fallback = connections.get(1).is_some_and(|path| path.backbone);
        let mut needed = parts.iter().copied().enumerate().collect::<Vec<_>>();
        let budget = Instant::now() + PEER_BUDGET;
        let mut unresponsive = None;
        for (attempt, path) in connections.into_iter().take(2).enumerate() {
            if unresponsive == Some(path.key.first) {
                continue;
            }
            let remaining = budget.saturating_duration_since(Instant::now());
            let deadline = if path.owners.is_some() {
                remaining.min(fill::FILL_ATTEMPT_BUDGET)
            } else if path.backbone {
                remaining.min(BACKBONE_ATTEMPT_BUDGET)
            } else if path.is_three_hop() && path.source_priority == SourcePriority::Located {
                remaining.min(THREE_HOP_ATTEMPT_BUDGET)
            } else if attempt == 0 && has_backbone_fallback && path.unknown {
                remaining.min(MIN_FIRST_RESPONSE_BUDGET)
            } else if attempt == 0 && two_candidates {
                remaining.min(PEER_BUDGET / 2)
            } else {
                remaining
            };
            if needed.is_empty() || deadline.is_zero() {
                break;
            }
            let request = Request {
                object,
                parts: needed.iter().map(|(_, part)| *part).collect(),
                join_origin: path.route.is_none()
                    && path.owners.is_none()
                    && !path.backbone
                    && object.kind == Kind::Data,
            };
            let message = match path.route.as_ref() {
                Some(route) => route.encode(&self.identity, &request, deadline),
                None => match path.owners.as_ref() {
                    Some(owners) => serde_json::to_vec(&fill::FillRequest {
                        fill: &request,
                        owners: owners.clone(),
                    }),
                    None => serde_json::to_vec(&request),
                }
                .map_err(Into::into),
            };
            let message = match message {
                Ok(message) => message,
                Err(error) => {
                    tracing::debug!(%error, "could not encode OFC request");
                    continue;
                }
            };
            let started = Instant::now();
            let mut observation = FetchObservation::default();
            let mut first_response = None;
            let first_response_budget = if request.join_origin {
                path.first_response_budget
                    .max(ORIGIN_JOIN_BUDGET + FIRST_RESPONSE_MARGIN)
            } else if path.backbone {
                path.first_response_budget.max(BACKBONE_ATTEMPT_BUDGET)
            } else if path.is_three_hop() {
                path.first_response_budget.max(THREE_HOP_ATTEMPT_BUDGET)
            } else {
                path.first_response_budget
            };
            let result = timeout(
                deadline,
                read_request(
                    &path.connection,
                    &request,
                    &message,
                    first_response_budget,
                    || first_response = Some(started.elapsed()),
                    |position, bytes| {
                        observation.record_part(position, bytes.len() as u32, started.elapsed());
                        publish(needed[position].0, bytes);
                    },
                ),
            )
            .await;
            observation.first_response = first_response;
            if let Ok(Err(error)) = &result {
                tracing::debug!(node = %path.node, owner_fill = path.owners.is_some(), %error, "OFC peer read failed");
            }
            observation.complete = matches!(result, Ok(Ok(())));
            if path.route.is_none()
                && path.owners.is_none()
                && observation.first_response.is_none()
                && (!has_backbone_fallback || deadline >= first_response_budget)
            {
                unresponsive = Some(path.key.first);
            }
            self.record(&path, &request, &observation);
            let mut index = 0;
            needed.retain(|_| {
                let missed = !observation.hits[index];
                index += 1;
                missed
            });
        }
    }

    fn record(&self, path: &Candidate, request: &Request, observation: &FetchObservation) {
        let now = Instant::now();
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        let Some(peer) = state
            .connections
            .get_mut(&path.node)
            .filter(|peer| peer.connection.stable_id() == path.key.first)
        else {
            return;
        };
        let quality = if path.route.is_some() || path.owners.is_some() {
            state
                .routed_reads
                .get_or_insert_mut(path.key.clone(), ReadQuality::default)
        } else {
            &mut peer.quality
        };
        update_latency(&mut quality.first_response, observation.first_response);
        update_latency(&mut quality.first_byte, observation.first_byte);
        if request.object.kind == Kind::Data {
            quality.observe_tail(observation, now);
        }
        if (!observation.complete || path.owners.is_some()) && observation.first_byte.is_none() {
            quality.retry_after = Some(now + Duration::from_millis(500));
        }
        for (part, hit) in request.parts.iter().zip(&observation.hits) {
            if observation.complete || *hit {
                let lifetime = if *hit { HIT_LIFETIME } else { MISS_LIFETIME };
                state.hints.put(
                    (path.key.clone(), request.object, *part),
                    Hint {
                        hit: *hit,
                        expires: now + lifetime,
                    },
                );
            }
        }
    }
}

fn update_latency(latency: &mut Option<Duration>, sample: Option<Duration>) {
    if let Some(sample) = sample {
        *latency = Some(latency.map_or(sample, |previous| previous * 3 / 4 + sample / 4));
    }
}

impl Drop for Regional {
    fn drop(&mut self) {
        self.endpoint.close(0u32.into(), b"OFC endpoint closed");
    }
}

impl Neighbor {
    fn role(&self) -> LinkRole {
        if self.backbone {
            LinkRole::Backbone
        } else if self.probe {
            LinkRole::Probe
        } else {
            LinkRole::Regional
        }
    }

    fn same_endpoint(&self, other: &Self) -> bool {
        self.node_id == other.node_id
            && self.address == other.address
            && self.certificate == other.certificate
            && self.probe == other.probe
            && self.backbone == other.backbone
    }

    fn certificate(&self) -> Result<CertificateDer<'static>> {
        ensure!(
            self.certificate.len() <= MAX_CERTIFICATE_BYTES.div_ceil(3) * 4,
            "oversized OFC certificate"
        );
        Ok(STANDARD.decode(&self.certificate)?.into())
    }
}

impl PeerConnection {
    fn usable(&self) -> bool {
        !self.staging && self.connection.close_reason().is_none()
    }
}

impl State {
    fn close_drain(&mut self, reason: &[u8]) {
        if let Some(peer) = self.draining.take() {
            peer.connection.close(0u32.into(), reason);
        }
    }

    fn active(&self) -> bool {
        self.expires.is_some_and(|until| Instant::now() < until)
    }

    fn connection(&self, node: &str) -> Option<&PeerConnection> {
        self.connections.get(node).filter(|peer| peer.usable())
    }

    fn candidates(
        &self,
        origin: &str,
        object: Object,
        parts: &[Part],
        now: Instant,
    ) -> Vec<Candidate> {
        let mut candidates = Vec::new();
        let owner = self
            .owners
            .as_ref()
            .and_then(|owners| owners.owner(object, now));
        for (node, peer) in &self.connections {
            if !peer.usable() {
                continue;
            }
            let first = peer.connection.stable_id();
            let rtt = peer.connection.rtt();
            let edge = self.graph.edge(origin, node, &peer.connection_id);
            let cost = edge.map_or(rtt, |edge| edge.cost().max(rtt));
            let mut add = |key: PathKey,
                           route: Option<route::Path>,
                           rtt,
                           backbone,
                           quality: Option<&ReadQuality>| {
                let hints = |part| {
                    self.hints
                        .peek(&(key.clone(), object, part))
                        .filter(|hint| hint.expires > now)
                };
                if quality
                    .and_then(|quality| quality.retry_after)
                    .is_some_and(|until| until > now)
                {
                    return;
                }
                let mut expected = parts.iter().enumerate().filter_map(|(index, part)| {
                    let hit = hints(*part).map(|hint| hint.hit);
                    (hit != Some(false)).then_some((index, hit, part.length))
                });
                let Some((index, hit, _)) = expected.next() else {
                    return;
                };
                let (available, tail_bytes) = expected
                    .fold((1, 0u32), |(count, bytes), (_, _, length)| {
                        (count + 1, bytes + length)
                    });
                let fallback = if available < parts.len() {
                    MIN_FIRST_RESPONSE_BUDGET
                } else {
                    Duration::ZERO
                };
                let destination = route
                    .as_ref()
                    .and_then(|path| path.nodes.last())
                    .unwrap_or(node);
                let source_priority =
                    if backbone || route.as_ref().is_some_and(route::Path::is_three_hop) {
                        if backbone && self.graph.knows_source(destination) {
                            SourcePriority::Backbone
                        } else if owner == Some(destination.as_str()) {
                            SourcePriority::Located
                        } else {
                            SourcePriority::Unlocated
                        }
                    } else {
                        SourcePriority::Nearby
                    };
                candidates.push(Candidate {
                    node: node.clone(),
                    connection: peer.connection.clone(),
                    key,
                    route,
                    owners: None,
                    source_priority,
                    unknown: index != 0 || hit != Some(true),
                    cost: quality
                        .map_or(rtt, |quality| quality.expected_read(rtt, tail_bytes, now))
                        .saturating_add(fallback),
                    first_response_budget: first_response_budget(
                        rtt,
                        quality.and_then(|quality| quality.first_response),
                    ),
                    backbone,
                });
            };
            if !peer.backbone
                || (object.kind == Kind::Data
                    && cost < BACKBONE_MAX_RTT
                    && edge.is_some_and(|edge| edge.backbone))
            {
                add(
                    PathKey {
                        first,
                        downstream: Vec::new(),
                        fill: false,
                    },
                    None,
                    cost,
                    peer.backbone,
                    Some(&peer.quality),
                );
            }
            if !self.graph.two_hop || object.kind != Kind::Data {
                continue;
            }
            let Some(edge) = edge.filter(|edge| edge.backbone == peer.backbone) else {
                continue;
            };
            for (target, downstream) in self.graph.adjacent(node) {
                if target == origin
                    || !edge.can_route_with(downstream)
                    || (edge.backbone && downstream.backbone)
                {
                    continue;
                }
                let cost = cost + downstream.cost();
                let backbone = edge.backbone || downstream.backbone;
                if cost
                    >= if backbone {
                        BACKBONE_MAX_RTT
                    } else {
                        PEER_BUDGET / 2
                    }
                {
                    continue;
                }
                let key = PathKey {
                    first,
                    downstream: vec![downstream.connection_id.clone()],
                    fill: false,
                };
                let path = route::Path::new(
                    origin,
                    node,
                    target,
                    &edge.connection_id,
                    &downstream.connection_id,
                );
                add(
                    key.clone(),
                    Some(path),
                    cost,
                    backbone,
                    self.routed_reads.peek(&key),
                );
            }
            for path in self
                .graph
                .extended
                .iter()
                .filter(|path| path.links[0] == peer.connection_id)
            {
                let Ok(edges) = self.graph.authorized_path(path) else {
                    continue;
                };
                let estimate = cost + edges[1].cost() + edges[2].cost();
                let backbone = edges.iter().any(|edge| edge.backbone);
                if estimate
                    >= if backbone {
                        BACKBONE_MAX_RTT
                    } else {
                        PEER_BUDGET / 2
                    }
                {
                    continue;
                }
                let key = PathKey {
                    first,
                    downstream: path.links[1..].to_vec(),
                    fill: false,
                };
                add(
                    key.clone(),
                    Some(path.clone()),
                    estimate,
                    backbone,
                    self.routed_reads.peek(&key),
                );
            }
        }
        candidates
    }
}

impl Regional {
    async fn serve_request(
        &self,
        peer: &str,
        connection: Connection,
        source: Arc<dyn Source>,
        send: quinn::SendStream,
        mut receive: quinn::RecvStream,
    ) -> Result<()> {
        let deadline = tokio::time::Instant::now() + SERVER_BUDGET;
        let prefix = tokio::time::timeout_at(deadline, receive.read_u8()).await??;
        if prefix == compute::STREAM_PREFIX {
            return self.serve_compute(peer, &connection, send, receive).await;
        }
        let mut message =
            tokio::time::timeout_at(deadline, receive.read_to_end(MAX_REQUEST - 1)).await??;
        message.insert(0, prefix);
        let backbone = {
            let state = self.state.lock().expect("OFC regional state lock poisoned");
            let session = state
                .connection(peer)
                .into_iter()
                .chain(state.draining.as_ref())
                .find(|known| known.connection.stable_id() == connection.stable_id())
                .context("OFC session is no longer authorized")?;
            ensure!(state.active(), "OFC membership expired");
            if session.backbone {
                ensure!(
                    state
                        .graph
                        .edge(&self.node_id, peer, &session.connection_id)
                        .is_some_and(|edge| edge.backbone),
                    "OFC backbone session has no confirmed link"
                );
            }
            session.backbone
        };
        match serde_json::from_slice(&message)? {
            Message::HttpCache(request) => {
                ensure!(!backbone, "OFC HTTP cache is scoped to its network group");
                let permit = self.http_exports.try_acquire().ok();
                let source = permit
                    .as_ref()
                    .and_then(|_| self.http_source.get().copied());
                http_cache::serve(request, source, send).await
            }
            Message::Routed(envelope) => {
                self.serve_route(peer, &connection, source, send, &message, envelope)
                    .await
            }
            Message::BatchRead(mut request) => {
                ensure!(
                    !backbone || (request.object.kind == Kind::Data && !request.join_origin),
                    "OFC backbone only serves cached body blocks"
                );
                let joining = request
                    .join_origin
                    .then(|| self.origin_joins.try_acquire().ok())
                    .flatten();
                request.join_origin = joining.is_some();
                timeout(SERVER_BUDGET, serve_batch(source, send, request, false)).await?
            }
            Message::Fill(fill) => {
                ensure!(!backbone, "OFC backbone cannot fill origin blocks");
                let authorized = {
                    let state = self.state.lock().expect("OFC regional state lock poisoned");
                    state.active()
                        && state.connection(peer).is_some_and(|known| {
                            known.connection.stable_id() == connection.stable_id()
                        })
                        && state
                            .owners
                            .as_ref()
                            .is_some_and(|owners| owners.authorizes(&self.node_id, &fill))
                };
                ensure!(
                    authorized && !fill.fill.join_origin,
                    "OFC fill owner authorization does not match"
                );
                timeout(
                    fill::FILL_SERVER_BUDGET,
                    serve_batch(source, send, fill.fill, true),
                )
                .await?
            }
            Message::Archive(request) => {
                ensure!(!backbone, "OFC backbone cannot transfer archives");
                archive::serve(
                    request,
                    source,
                    connection,
                    send,
                    self.archive_uploads.clone(),
                )
                .await
            }
        }
    }
}

async fn serve_batch(
    source: Arc<dyn Source>,
    mut send: quinn::SendStream,
    request: Request,
    fill: bool,
) -> Result<()> {
    request.validate()?;
    let (output, mut blocks) = mpsc::channel(1);
    let canceled = send.stopped();
    let read = async {
        if fill {
            source
                .fill_missing(request.object, &request.parts, output)
                .await;
        } else {
            source
                .read_local(request.object, &request.parts, request.join_origin, output)
                .await;
        }
        Ok(())
    };
    let transmit = async {
        for part in &request.parts {
            let bytes = blocks
                .recv()
                .await
                .flatten()
                .filter(|data| data.len() == part.length as usize);
            write_part(&mut send, bytes).await?;
        }
        send.finish()?;
        Ok::<_, anyhow::Error>(())
    };
    tokio::select! {
        result = async { tokio::try_join!(read, transmit) } => { result?; }
        _ = canceled => (),
    }
    Ok(())
}

async fn read_request(
    connection: &Connection,
    request: &Request,
    message: &[u8],
    first_response_budget: Duration,
    first_response: impl FnOnce(),
    mut publish: impl FnMut(usize, Bytes),
) -> Result<()> {
    request.validate()?;
    let (mut receive, first_marker) = timeout(first_response_budget, async {
        let mut receive = open_request(connection, message).await?;
        let marker = read_marker(&mut receive).await?;
        Ok::<_, anyhow::Error>((receive, marker))
    })
    .await
    .context("OFC peer did not start a response within its budget")??;
    first_response();
    for (index, part) in request.parts.iter().enumerate() {
        let marker = if index == 0 {
            first_marker
        } else {
            read_marker(&mut receive).await?
        };
        if let Some(data) = read_part(&mut receive, part, marker).await? {
            publish(index, data);
        }
    }
    check_end(&mut receive).await
}

async fn open_request(connection: &Connection, message: &[u8]) -> Result<quinn::RecvStream> {
    let (mut send, receive) = connection.open_bi().await?;
    send.write_all(message).await?;
    send.finish()?;
    Ok(receive)
}

async fn read_marker(receive: &mut quinn::RecvStream) -> Result<bool> {
    let mut marker = [0];
    receive.read_exact(&mut marker).await?;
    ensure!(marker[0] <= 1, "invalid OFC response");
    Ok(marker[0] == 1)
}

async fn read_part(
    receive: &mut quinn::RecvStream,
    part: &Part,
    present: bool,
) -> Result<Option<Bytes>> {
    if !present {
        return Ok(None);
    }
    let mut data = vec![0; part.length as usize];
    receive.read_exact(&mut data).await?;
    let digest: [u8; 32] = Sha256::digest(&data).into();
    ensure!(digest == part.digest, "OFC peer digest mismatch");
    Ok(Some(Bytes::from(data)))
}

async fn write_part(send: &mut quinn::SendStream, bytes: Option<Bytes>) -> Result<()> {
    send.write_all(&[u8::from(bytes.is_some())]).await?;
    if let Some(bytes) = bytes {
        send.write_chunk(bytes).await?;
    }
    Ok(())
}

async fn check_end(receive: &mut quinn::RecvStream) -> Result<()> {
    ensure!(
        receive.read(&mut [0]).await?.is_none(),
        "OFC peer response has trailing data"
    );
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn prefers_a_faster_first_block_for_small_reads_and_throughput_for_batches() {
        let now = Instant::now();
        let block = super::super::BLOCK_SIZE as u32;
        let measured = |first_ms, second_ms| {
            let mut observation = FetchObservation::default();
            observation.record_part(0, block, Duration::from_millis(first_ms));
            observation.record_part(1, block, Duration::from_millis(second_ms));
            let mut quality = ReadQuality {
                first_byte: observation.first_byte,
                ..Default::default()
            };
            quality.observe_tail(&observation, now);
            quality
        };
        let low_latency = measured(4, 22);
        let high_throughput = measured(9, 11);
        let cost =
            |path: &ReadQuality, tail, instant| path.expected_read(Duration::ZERO, tail, instant);
        assert!(cost(&low_latency, 0, now) < cost(&high_throughput, 0, now));
        assert!(cost(&high_throughput, 3 * block, now) < cost(&low_latency, 3 * block, now));
        let expired = now + HIT_LIFETIME;
        assert!(
            cost(&low_latency, 3 * block, expired) < cost(&high_throughput, 3 * block, expired)
        );
    }
}
