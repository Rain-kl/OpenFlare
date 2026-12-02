pub(crate) mod graph;
mod identity;
pub(crate) mod route;

use anyhow::{ensure, Context, Result};
use async_trait::async_trait;
use base64::{engine::general_purpose::STANDARD, Engine};
use identity::{Identity, SERVER_NAME};
use quinn::{Connection, Endpoint, EndpointConfig, RecvStream, SendStream, TokioRuntime};
use rustls::pki_types::CertificateDer;
use serde::{Deserialize, Serialize};
use socket2::{Domain, Protocol, Socket, Type};
use std::{
    collections::HashMap,
    io,
    net::{Ipv4Addr, Ipv6Addr, SocketAddr},
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};
use tokio::{
    io::AsyncReadExt,
    sync::Semaphore,
    time::{timeout, timeout_at},
};

const MAX_NEIGHBORS: usize = 4;
const MAX_INBOUND_HANDSHAKES: usize = MAX_NEIGHBORS + 1;
const MAX_CERTIFICATE_BYTES: usize = 768;
const HEADER_TIMEOUT: Duration = Duration::from_millis(300);
const DRAIN_BUDGET: Duration = HEADER_TIMEOUT;
pub(crate) const DIRECTORY_LEASE: Duration = Duration::from_secs(30);
const CONNECT_TIMEOUT: Duration = Duration::from_secs(2);
const MAX_DIAL_BACKOFF: Duration = Duration::from_secs(30);
const UDP_RECEIVE_BUFFER: usize = 2 * 1024 * 1024;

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
    pub(crate) port: u16,
    pub(crate) certificate: String,
    probe_supported: bool,
    topology_supported: bool,
    topology_graph_supported: bool,
    three_hop_supported: bool,
    backbone_supported: bool,
    pub(crate) compute_supported: bool,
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

pub(crate) struct Incoming {
    pub(crate) peer: String,
    pub(crate) connection: Connection,
    pub(crate) send: SendStream,
    pub(crate) receive: RecvStream,
    pub(crate) prefix: u8,
    pub(crate) deadline: tokio::time::Instant,
}

#[async_trait]
pub(crate) trait Handler: Send + Sync + 'static {
    async fn handle(&self, mesh: &Mesh, incoming: Incoming) -> Result<()>;
}

pub(crate) struct Mesh {
    node_id: String,
    identity: Identity,
    endpoint: Endpoint,
    state: Mutex<Topology>,
}

#[derive(Default)]
pub(crate) struct Topology {
    neighbors: Vec<Neighbor>,
    connections: HashMap<String, PeerConnection>,
    probe: Option<PeerConnection>,
    draining: Option<PeerConnection>,
    dial_failures: HashMap<String, DialFailure>,
    pub(crate) graph: graph::Graph,
    expires: Option<Instant>,
    pub(crate) epoch: u64,
}

struct DialFailure {
    delay: Duration,
    retry_at: Instant,
}

pub(crate) struct PeerConnection {
    pub(crate) connection: Connection,
    pub(crate) connection_id: String,
    staging: bool,
    pub(crate) backbone: bool,
}

impl Mesh {
    pub(crate) fn topology<T>(&self, read: impl FnOnce(&Topology) -> T) -> Option<T> {
        let state = self.state.lock().expect("Edge mesh lock poisoned");
        state.active().then(|| read(&state))
    }

    pub(crate) fn sign<T: Serialize>(&self, intent: T) -> Result<route::Signed<T>> {
        route::Signed::new(&self.identity, intent)
    }

    pub(crate) fn session_backbone(&self, peer: &str, connection: &Connection) -> Result<bool> {
        self.topology(|state| {
            let session = state
                .connection(peer)
                .into_iter()
                .chain(state.draining.as_ref())
                .find(|known| known.connection.stable_id() == connection.stable_id())
                .context("Edge session is no longer authorized")?;
            ensure!(
                !session.backbone
                    || state
                        .graph
                        .edge(&self.node_id, peer, &session.connection_id)
                        .is_some_and(|edge| edge.backbone),
                "Edge backbone session has no confirmed link"
            );
            Ok(session.backbone)
        })
        .context("Edge mesh membership expired")?
    }

    pub(crate) fn node_id(&self) -> &str {
        &self.node_id
    }

    pub(crate) fn bind(node_id: &str, port: u16) -> Result<Arc<Self>> {
        let identity = Identity::new(node_id)?;
        let socket = bind_udp(SocketAddr::from((Ipv6Addr::UNSPECIFIED, port)))
            .or_else(|_| bind_udp(SocketAddr::from((Ipv4Addr::UNSPECIFIED, port))))?;
        let endpoint = Endpoint::new(
            EndpointConfig::default(),
            None,
            socket.into(),
            Arc::new(TokioRuntime),
        )?;
        Ok(Arc::new(Self {
            node_id: node_id.to_owned(),
            identity,
            endpoint,
            state: Mutex::default(),
        }))
    }

    pub(crate) fn advertisement(&self) -> Option<Advertisement> {
        let state = self.state.lock().expect("Edge mesh lock poisoned");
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
            compute_supported: false,
            links,
        })
    }

    pub(crate) fn directory_epoch(&self) -> u64 {
        self.state.lock().expect("Edge mesh lock poisoned").epoch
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
        ensure!(
            neighbors.len() <= MAX_NEIGHBORS,
            "too many Edge mesh neighbors"
        );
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
                "invalid Edge mesh neighbor"
            );
        }
        let mut state = self.state.lock().expect("Edge mesh lock poisoned");
        if state.epoch != epoch {
            return Ok(());
        }
        if state.draining.as_ref().is_some_and(|peer| {
            peer.connection_id != drain_link || peer.connection.close_reason().is_some()
        }) {
            state.close_drain(b"Edge mesh drain authorization ended");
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
            let Topology {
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
                        close.close(0u32.into(), b"Edge mesh link drained");
                    });
                    *draining = Some(PeerConnection {
                        connection,
                        connection_id: peer.connection_id.clone(),
                        staging: false,
                        backbone: peer.backbone,
                    });
                } else {
                    peer.connection
                        .close(0u32.into(), b"Edge mesh membership changed");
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
                    peer.connection
                        .close(0u32.into(), b"Edge mesh probe changed");
                }
            }
        }
        state.expires = Some(Instant::now() + DIRECTORY_LEASE);
        Ok(())
    }

    pub(crate) fn revoke(&self) {
        let mut state = self.state.lock().expect("Edge mesh lock poisoned");
        self.endpoint.set_server_config(None);
        state.expires = None;
        state.epoch += 1;
        state.clear(b"Edge mesh membership revoked");
    }

    pub(crate) fn reconcile_graph(&self, epoch: u64, graph: graph::Graph) {
        let mut state = self.state.lock().expect("Edge mesh lock poisoned");
        if state.epoch == epoch && state.active() {
            if !graph.same_topology(&state.graph) {
                tracing::debug!(edges = graph.len(), "Edge mesh link graph applied");
            }
            state.graph = graph;
        }
    }

    pub(crate) async fn run(self: Arc<Self>, handler: Arc<dyn Handler>) {
        let dialing = self.dial_loop(handler.clone(), LinkRole::Regional);
        let probing = self.dial_loop(handler.clone(), LinkRole::Probe);
        let backbone = self.dial_loop(handler.clone(), LinkRole::Backbone);
        let accepting = self.accept_loop(handler);
        let expiring = self.expire_loop();
        tokio::join!(dialing, probing, backbone, accepting, expiring);
    }

    async fn expire_loop(&self) {
        loop {
            tokio::time::sleep(Duration::from_secs(1)).await;
            let mut state = self.state.lock().expect("Edge mesh lock poisoned");
            if !state.active() && !state.neighbors.is_empty() {
                self.endpoint.set_server_config(None);
                state.clear(b"Edge mesh membership expired");
            }
        }
    }

    async fn accept_loop(self: &Arc<Self>, handler: Arc<dyn Handler>) {
        let handshakes = Arc::new(Semaphore::new(MAX_INBOUND_HANDSHAKES));
        while let Some(incoming) = self.endpoint.accept().await {
            if !incoming.remote_address_validated() {
                if let Err(error) = incoming.retry() {
                    tracing::debug!(%error, "could not validate Edge mesh address");
                }
                continue;
            }
            let Ok(permit) = handshakes.clone().try_acquire_owned() else {
                incoming.refuse();
                continue;
            };
            let mesh = self.clone();
            let handler = handler.clone();
            tokio::spawn(async move {
                if let Ok(Ok(connection)) = timeout(CONNECT_TIMEOUT, incoming).await {
                    mesh.establish(connection, None, handler);
                }
                drop(permit);
            });
        }
    }

    async fn dial_loop(self: &Arc<Self>, handler: Arc<dyn Handler>, role: LinkRole) {
        loop {
            let pending = {
                let mut state = self.state.lock().expect("Edge mesh lock poisoned");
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
                    let state = self.state.lock().expect("Edge mesh lock poisoned");
                    state.active() && state.neighbors.contains(&peer)
                };
                if !still_allowed {
                    continue;
                }
                if let Err(error) = self.dial(&peer, handler.clone()).await {
                    self.record_dial_failure(&peer);
                    tracing::debug!(node_id = %peer.node_id, %error, "Edge mesh peer connection failed");
                }
            }
            tokio::time::sleep(Duration::from_millis(rand::random::<u64>() % 500 + 500)).await;
        }
    }

    async fn dial(self: &Arc<Self>, peer: &Neighbor, handler: Arc<dyn Handler>) -> Result<()> {
        let config = self.identity.client(peer.certificate()?, peer.probe)?;
        let handshake = self
            .endpoint
            .connect_with(config, peer.address, SERVER_NAME)?;
        let connection = timeout(CONNECT_TIMEOUT, handshake).await??;
        self.establish(connection.clone(), Some(peer), handler);
        if peer.probe {
            // The remote directory can change while TLS is in flight.
            if let Ok(reason) = timeout(CONNECT_TIMEOUT, connection.closed()).await {
                return Err(reason.into());
            }
            self.state
                .lock()
                .expect("Edge mesh lock poisoned")
                .dial_failures
                .remove(&peer.node_id);
        }
        Ok(())
    }

    fn record_dial_failure(&self, peer: &Neighbor) {
        let mut state = self.state.lock().expect("Edge mesh lock poisoned");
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
        handler: Arc<dyn Handler>,
    ) {
        let certificate = connection
            .peer_identity()
            .and_then(|identity| identity.downcast::<Vec<CertificateDer<'static>>>().ok())
            .and_then(|certificates| certificates.first().cloned());
        let mut state = self.state.lock().expect("Edge mesh lock poisoned");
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
            connection.close(0u32.into(), b"Edge mesh peer not authorized");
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
            connection.close(0u32.into(), b"Edge mesh duplicate connection");
            return;
        }
        let mut session = [0; 16];
        if connection
            .export_keying_material(&mut session, b"openflare-ofc-link-id-v1", b"")
            .is_err()
        {
            connection.close(0u32.into(), b"Edge mesh connection identity unavailable");
            return;
        }
        let peer = PeerConnection {
            connection: connection.clone(),
            connection_id: hex::encode(session),
            staging: peer.staging,
            backbone: peer.backbone,
        };
        if probe {
            tracing::debug!(node_id = %id, "Edge mesh probe connected");
            connection.set_max_concurrent_bi_streams(0u32.into());
            state.probe = Some(peer);
            return;
        }
        tracing::debug!(node_id = %id, "Edge mesh peer connected");
        state.dial_failures.remove(&id);
        state.connections.insert(id.clone(), peer);
        drop(state);
        let mesh = self.clone();
        tokio::spawn(async move {
            mesh.serve(id, connection, handler).await;
        });
    }

    async fn serve(
        self: Arc<Self>,
        peer: String,
        connection: Connection,
        handler: Arc<dyn Handler>,
    ) {
        while let Ok((send, mut receive)) = connection.accept_bi().await {
            let allowed = {
                let state = self.state.lock().expect("Edge mesh lock poisoned");
                state.active()
                    && state
                        .connection(&peer)
                        .is_some_and(|peer| peer.connection.stable_id() == connection.stable_id())
            };
            if !allowed {
                drop((send, receive));
                continue;
            }
            // Quinn bounds open streams per authenticated connection. Service
            // budgets apply after demultiplexing, independently of this prefix read.
            let handler = handler.clone();
            let connection = connection.clone();
            let mesh = self.clone();
            let peer = peer.clone();
            tokio::spawn(async move {
                let deadline = tokio::time::Instant::now() + HEADER_TIMEOUT;
                let result = async {
                    let prefix = timeout_at(deadline, receive.read_u8()).await??;
                    handler
                        .handle(
                            &mesh,
                            Incoming {
                                peer,
                                connection,
                                send,
                                receive,
                                prefix,
                                deadline,
                            },
                        )
                        .await
                }
                .await;
                if let Err(error) = result {
                    tracing::debug!(%error, "Edge peer request failed");
                }
            });
        }
    }
}

fn bind_udp(address: SocketAddr) -> io::Result<Socket> {
    let socket = Socket::new(
        Domain::for_address(address),
        Type::DGRAM,
        Some(Protocol::UDP),
    )?;
    if address.is_ipv6() {
        if let Err(error) = socket.set_only_v6(false) {
            tracing::debug!(%error, "could not enable dual-stack Edge mesh socket");
        }
    }
    // All peer connections share this socket. A small receive queue can drop UDP bursts
    // before Quinn reads them, even when the network itself has spare capacity.
    if let Err(error) = socket.set_recv_buffer_size(UDP_RECEIVE_BUFFER) {
        tracing::debug!(%error, "could not increase Edge mesh UDP receive buffer");
    }
    socket.bind(&address.into())?;
    Ok(socket)
}

impl Drop for Mesh {
    fn drop(&mut self) {
        self.endpoint
            .close(0u32.into(), b"Edge mesh endpoint closed");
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
            "oversized Edge mesh certificate"
        );
        Ok(STANDARD.decode(&self.certificate)?.into())
    }
}

impl PeerConnection {
    fn usable(&self) -> bool {
        !self.staging && self.connection.close_reason().is_none()
    }
}

impl Topology {
    fn clear(&mut self, reason: &[u8]) {
        self.neighbors.clear();
        self.dial_failures.clear();
        self.graph = graph::Graph::default();
        for peer in self
            .connections
            .drain()
            .map(|(_, peer)| peer)
            .chain(self.probe.take())
        {
            peer.connection.close(0u32.into(), reason);
        }
        self.close_drain(reason);
    }

    pub(crate) fn peers(&self) -> impl Iterator<Item = (&String, &PeerConnection)> {
        self.connections.iter().filter(|(_, peer)| peer.usable())
    }

    fn close_drain(&mut self, reason: &[u8]) {
        if let Some(peer) = self.draining.take() {
            peer.connection.close(0u32.into(), reason);
        }
    }

    fn active(&self) -> bool {
        self.expires.is_some_and(|until| Instant::now() < until)
    }

    pub(crate) fn connection(&self, node: &str) -> Option<&PeerConnection> {
        self.connections.get(node).filter(|peer| peer.usable())
    }
}
