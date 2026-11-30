pub(crate) mod archive;
mod identity;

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
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};
use tokio::{
    sync::{mpsc, Semaphore},
    time::timeout,
};

const MAX_NEIGHBORS: usize = 4;
const MAX_CERTIFICATE_BYTES: usize = 768;
const MAX_PARTS: usize = 4;
const MAX_REQUEST: usize = 4096;
const PEER_BUDGET: Duration = Duration::from_millis(75);
const MIN_FIRST_RESPONSE_BUDGET: Duration = Duration::from_millis(20);
const FIRST_RESPONSE_MARGIN: Duration = Duration::from_millis(12);
const SERVER_BUDGET: Duration = Duration::from_millis(300);
const DIRECTORY_LEASE: Duration = Duration::from_secs(30);
const CONNECT_TIMEOUT: Duration = Duration::from_secs(2);
const MISS_LIFETIME: Duration = Duration::from_secs(2);
const HIT_LIFETIME: Duration = Duration::from_secs(30);

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub(crate) struct Neighbor {
    node_id: String,
    address: SocketAddr,
    certificate: String,
}

#[derive(Serialize)]
pub(crate) struct Advertisement {
    port: u16,
    certificate: String,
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
}

#[derive(Deserialize)]
#[serde(untagged)]
enum Message {
    BatchRead(Request),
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
                    .all(|part| (1..=max_size as u32).contains(&part.length))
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
    async fn read_local(&self, object: Object, parts: &[Part], output: mpsc::Sender<Option<Bytes>>);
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
}

struct State {
    neighbors: Vec<Neighbor>,
    connections: HashMap<String, PeerConnection>,
    expires: Option<Instant>,
    epoch: u64,
    hints: LruCache<(usize, Object, Part), Hint>,
}

struct PeerConnection {
    connection: Connection,
    first_response: Option<Duration>,
    first_byte: Option<Duration>,
    retry_after: Option<Instant>,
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
    complete: bool,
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
            expires: None,
            epoch: 0,
            hints: LruCache::new(NonZeroUsize::new(1024).expect("positive OFC hint capacity")),
        }
    }
}

impl Regional {
    pub(crate) fn bind(node_id: &str, port: u16) -> Result<Arc<Self>> {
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
        }))
    }

    pub(crate) fn advertisement(&self) -> Option<Advertisement> {
        Some(Advertisement {
            port: self.endpoint.local_addr().ok()?.port(),
            certificate: STANDARD.encode(self.identity.certificate.as_ref()),
        })
    }

    pub(crate) fn directory_epoch(&self) -> u64 {
        self.state
            .lock()
            .expect("OFC regional state lock poisoned")
            .epoch
    }

    pub(crate) fn reconcile(&self, epoch: u64, neighbors: Vec<Neighbor>) -> Result<()> {
        ensure!(neighbors.len() <= MAX_NEIGHBORS, "too many OFC neighbors");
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
        if state.neighbors != neighbors {
            let config = if neighbors.is_empty() {
                None
            } else {
                let certificates = neighbors
                    .iter()
                    .map(Neighbor::certificate)
                    .collect::<Result<Vec<_>>>()?;
                Some(self.identity.server(certificates.into_iter())?)
            };
            self.endpoint.set_server_config(config);
            let previous = std::mem::replace(&mut state.neighbors, neighbors);
            let State {
                connections,
                neighbors,
                ..
            } = &mut *state;
            connections.retain(|id, peer| {
                let retained = neighbors
                    .iter()
                    .find(|peer| &peer.node_id == id)
                    .is_some_and(|peer| previous.contains(peer));
                if !retained {
                    peer.connection
                        .close(0u32.into(), b"OFC membership changed");
                }
                retained
            });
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
        state.hints.clear();
    }

    pub(crate) async fn run(self: Arc<Self>, source: Arc<dyn Source>) {
        let dialing = self.dial_loop(source.clone());
        let accepting = self.accept_loop(source);
        tokio::join!(dialing, accepting);
    }

    async fn accept_loop(self: &Arc<Self>, source: Arc<dyn Source>) {
        let handshakes = Arc::new(Semaphore::new(MAX_NEIGHBORS + 1));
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

    async fn dial_loop(self: &Arc<Self>, source: Arc<dyn Source>) {
        loop {
            let pending = {
                let mut state = self.state.lock().expect("OFC regional state lock poisoned");
                if !state.active() && !state.neighbors.is_empty() {
                    self.endpoint.set_server_config(None);
                    state.neighbors.clear();
                    for (_, peer) in state.connections.drain() {
                        peer.connection
                            .close(0u32.into(), b"OFC membership expired");
                    }
                }
                state
                    .connections
                    .retain(|_, peer| peer.connection.close_reason().is_none());
                state
                    .neighbors
                    .iter()
                    .filter(|peer| {
                        self.node_id < peer.node_id
                            && !state.connections.contains_key(&peer.node_id)
                    })
                    .cloned()
                    .collect::<Vec<_>>()
            };
            futures_util::future::join_all(pending.into_iter().map(|peer| {
                let source = source.clone();
                async move {
                    let result = async {
                        let config = self.identity.client(peer.certificate()?)?;
                        let handshake = self.endpoint.connect_with(config, peer.address, SERVER_NAME)?;
                        let connection = timeout(CONNECT_TIMEOUT, handshake).await??;
                        self.establish(connection, Some(&peer.node_id), source);
                        Ok::<_, anyhow::Error>(())
                    }.await;
                    if let Err(error) = result {
                        tracing::debug!(node_id = %peer.node_id, %error, "OFC peer connection failed");
                    }
                }
            })).await;
            tokio::time::sleep(Duration::from_secs(2)).await;
        }
    }

    fn establish(
        self: &Arc<Self>,
        connection: Connection,
        target: Option<&str>,
        source: Arc<dyn Source>,
    ) {
        let certificate = connection
            .peer_identity()
            .and_then(|identity| identity.downcast::<Vec<CertificateDer<'static>>>().ok())
            .and_then(|certificates| certificates.first().cloned());
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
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
                    && match target {
                        Some(target) => target == peer.node_id && self.node_id < peer.node_id,
                        None => peer.node_id < self.node_id,
                    }
            });
        let Some(peer) = peer else {
            connection.close(0u32.into(), b"OFC peer not authorized");
            return;
        };
        let id = peer.node_id.clone();
        if state
            .connections
            .get(&id)
            .is_some_and(|previous| previous.connection.close_reason().is_none())
        {
            connection.close(0u32.into(), b"OFC duplicate connection");
            return;
        }
        tracing::debug!(node_id = %id, "OFC peer connected");
        state.connections.insert(
            id,
            PeerConnection {
                connection: connection.clone(),
                first_byte: None,
                first_response: None,
                retry_after: None,
            },
        );
        drop(state);
        let regional = self.clone();
        tokio::spawn(async move {
            regional.serve(connection, source).await;
        });
    }

    async fn serve(self: Arc<Self>, connection: Connection, source: Arc<dyn Source>) {
        while let Ok((send, receive)) = connection.accept_bi().await {
            if !self
                .state
                .lock()
                .expect("OFC regional state lock poisoned")
                .active()
            {
                connection.close(0u32.into(), b"OFC membership expired");
                break;
            }
            let Ok(permit) = self.requests.clone().try_acquire_owned() else {
                drop((send, receive));
                continue;
            };
            let source = source.clone();
            let connection = connection.clone();
            let archive_uploads = self.archive_uploads.clone();
            tokio::spawn(async move {
                let _permit = permit;
                if let Err(error) =
                    serve_request(source, connection, archive_uploads, send, receive).await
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
                .filter(|peer| peer.connection.close_reason().is_none())
                .min_by_key(|peer| peer.first_byte.unwrap_or_else(|| peer.connection.rtt()))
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
        mut publish: impl FnMut(usize, Bytes) + Send,
    ) {
        let now = Instant::now();
        let mut connections = {
            let state = self.state.lock().expect("OFC regional state lock poisoned");
            if !state.active() {
                return;
            }
            state
                .connections
                .iter()
                .filter(|(_, peer)| {
                    peer.connection.close_reason().is_none()
                        && peer.retry_after.is_none_or(|until| until <= now)
                })
                .filter_map(|(id, peer)| {
                    let connection = &peer.connection;
                    let hint = |part| {
                        state
                            .hints
                            .peek(&(connection.stable_id(), object, part))
                            .filter(|hint| hint.expires > now)
                    };
                    let useful = parts
                        .iter()
                        .filter(|part| hint(**part).is_none_or(|hint| hint.hit))
                        .count();
                    let known = parts
                        .first()
                        .is_some_and(|part| hint(*part).is_some_and(|hint| hint.hit));
                    (useful != 0).then(|| {
                        (
                            id.clone(),
                            connection.clone(),
                            !known,
                            peer.first_byte.unwrap_or_else(|| connection.rtt()),
                            first_response_budget(connection.rtt(), peer.first_response),
                        )
                    })
                })
                .collect::<Vec<_>>()
        };
        connections.sort_by_key(|(_, _, unknown, cost, _)| (*unknown, *cost));
        let two_candidates = connections.len() > 1;
        let mut needed = parts.iter().copied().enumerate().collect::<Vec<_>>();
        let budget = Instant::now() + PEER_BUDGET;
        for (attempt, (node, connection, _, _, first_response_budget)) in
            connections.into_iter().take(2).enumerate()
        {
            let deadline = if attempt == 0 && two_candidates {
                budget
                    .saturating_duration_since(Instant::now())
                    .min(PEER_BUDGET / 2)
            } else {
                budget.saturating_duration_since(Instant::now())
            };
            if needed.is_empty() || deadline.is_zero() {
                break;
            }
            let request = Request {
                object,
                parts: needed.iter().map(|(_, part)| *part).collect(),
            };
            let started = Instant::now();
            let mut observation = FetchObservation::default();
            let result = timeout(
                deadline,
                read_request(
                    &connection,
                    &request,
                    first_response_budget,
                    || observation.first_response = Some(started.elapsed()),
                    |position, bytes| {
                        observation
                            .first_byte
                            .get_or_insert_with(|| started.elapsed());
                        observation.hits[position] = true;
                        publish(needed[position].0, bytes);
                    },
                ),
            )
            .await;
            if let Ok(Err(error)) = &result {
                tracing::debug!(%error, "OFC peer read failed");
            }
            observation.complete = matches!(result, Ok(Ok(())));
            self.record(&node, &connection, &request, &observation);
            let mut index = 0;
            needed.retain(|_| {
                let missed = !observation.hits[index];
                index += 1;
                missed
            });
        }
    }

    fn record(
        &self,
        node: &str,
        connection: &Connection,
        request: &Request,
        observation: &FetchObservation,
    ) {
        let now = Instant::now();
        let mut state = self.state.lock().expect("OFC regional state lock poisoned");
        let Some(peer) = state
            .connections
            .get_mut(node)
            .filter(|peer| peer.connection.stable_id() == connection.stable_id())
        else {
            return;
        };
        update_latency(&mut peer.first_response, observation.first_response);
        update_latency(&mut peer.first_byte, observation.first_byte);
        if !observation.complete && observation.first_byte.is_none() {
            peer.retry_after = Some(now + Duration::from_millis(500));
        }
        for (part, hit) in request.parts.iter().zip(&observation.hits) {
            if observation.complete || *hit {
                let lifetime = if *hit { HIT_LIFETIME } else { MISS_LIFETIME };
                state.hints.put(
                    (connection.stable_id(), request.object, *part),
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
    fn certificate(&self) -> Result<CertificateDer<'static>> {
        ensure!(
            self.certificate.len() <= MAX_CERTIFICATE_BYTES.div_ceil(3) * 4,
            "oversized OFC certificate"
        );
        Ok(STANDARD.decode(&self.certificate)?.into())
    }
}

impl State {
    fn active(&self) -> bool {
        self.expires.is_some_and(|until| Instant::now() < until)
    }
}

async fn serve_request(
    source: Arc<dyn Source>,
    connection: Connection,
    archive_uploads: Arc<Semaphore>,
    send: quinn::SendStream,
    mut receive: quinn::RecvStream,
) -> Result<()> {
    let message = timeout(SERVER_BUDGET, receive.read_to_end(MAX_REQUEST)).await??;
    match serde_json::from_slice(&message)? {
        Message::BatchRead(request) => {
            timeout(SERVER_BUDGET, serve_batch(source, send, request)).await?
        }
        Message::Archive(request) => {
            archive::serve(request, source, connection, send, archive_uploads).await
        }
    }
}

async fn serve_batch(
    source: Arc<dyn Source>,
    mut send: quinn::SendStream,
    request: Request,
) -> Result<()> {
    request.validate()?;
    let (output, mut blocks) = mpsc::channel(1);
    let read = async {
        source
            .read_local(request.object, &request.parts, output)
            .await;
        Ok(())
    };
    let transmit = async {
        for part in &request.parts {
            match blocks
                .recv()
                .await
                .flatten()
                .filter(|data| data.len() == part.length as usize)
            {
                Some(data) => {
                    send.write_all(&[1]).await?;
                    send.write_chunk(data).await?;
                }
                None => send.write_all(&[0]).await?,
            }
        }
        send.finish()?;
        Ok::<_, anyhow::Error>(())
    };
    tokio::try_join!(read, transmit)?;
    Ok(())
}

async fn read_request(
    connection: &Connection,
    request: &Request,
    first_response_budget: Duration,
    first_response: impl FnOnce(),
    mut publish: impl FnMut(usize, Bytes),
) -> Result<()> {
    request.validate()?;
    let (mut receive, first_marker) = timeout(first_response_budget, async {
        let (mut send, mut receive) = connection.open_bi().await?;
        send.write_all(&serde_json::to_vec(request)?).await?;
        send.finish()?;
        let mut marker = [0];
        receive.read_exact(&mut marker).await?;
        Ok::<_, anyhow::Error>((receive, marker))
    })
    .await
    .context("OFC peer did not start a response within its budget")??;
    ensure!(first_marker[0] <= 1, "invalid OFC response");
    first_response();
    for (index, part) in request.parts.iter().enumerate() {
        let marker = if index == 0 {
            first_marker
        } else {
            let mut marker = [0];
            receive.read_exact(&mut marker).await?;
            marker
        };
        match marker[0] {
            0 => (),
            1 => {
                let mut data = vec![0; part.length as usize];
                receive.read_exact(&mut data).await?;
                let digest: [u8; 32] = Sha256::digest(&data).into();
                ensure!(digest == part.digest, "OFC peer digest mismatch");
                publish(index, Bytes::from(data));
            }
            _ => anyhow::bail!("invalid OFC response"),
        }
    }
    ensure!(
        receive.read(&mut [0]).await?.is_none(),
        "OFC peer response has trailing data"
    );
    Ok(())
}
