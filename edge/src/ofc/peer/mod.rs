pub(crate) mod archive;
pub(crate) mod fill;
pub(crate) mod http_cache;
mod route;

use crate::mesh::{route::Path, Incoming, Mesh, Topology, DIRECTORY_LEASE};
use anyhow::{ensure, Context, Result};
use async_trait::async_trait;
use bytes::Bytes;
use lru::LruCache;
use quinn::Connection;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    num::NonZeroUsize,
    sync::{Arc, Mutex, OnceLock},
    time::{Duration, Instant},
};
use tokio::{
    sync::{mpsc, Semaphore},
    time::{timeout, timeout_at},
};

const MAX_PARTS: usize = 4;
const MAX_REQUEST: usize = 8192;
const PEER_BUDGET: Duration = Duration::from_millis(75);
const MIN_FIRST_RESPONSE_BUDGET: Duration = Duration::from_millis(20);
const FIRST_RESPONSE_MARGIN: Duration = Duration::from_millis(12);
const THREE_HOP_ATTEMPT_BUDGET: Duration = Duration::from_millis(60);
const BACKBONE_ATTEMPT_BUDGET: Duration = Duration::from_millis(70);
const BACKBONE_MAX_RTT: Duration = Duration::from_millis(55);
const SERVER_BUDGET: Duration = Duration::from_millis(300);
const MISS_LIFETIME: Duration = Duration::from_secs(2);
const HIT_LIFETIME: Duration = Duration::from_secs(30);
pub(crate) const ORIGIN_JOIN_BUDGET: Duration = Duration::from_millis(25);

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
    route: Option<Path>,
    owners: Option<String>,
    source_priority: SourcePriority,
    unknown: bool,
    cost: Duration,
    first_response_budget: Duration,
    backbone: bool,
}

impl Candidate {
    fn is_three_hop(&self) -> bool {
        self.route.as_ref().is_some_and(Path::is_three_hop)
    }
}

#[derive(Deserialize)]
#[serde(untagged)]
enum Message {
    HttpCache(http_cache::Request),
    HttpInvalidate(http_cache::InvalidateRequest),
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

pub(crate) type CachePeers = Arc<OnceLock<Arc<RegionalCache>>>;

pub(crate) struct RegionalCache {
    mesh: Arc<Mesh>,
    state: Mutex<State>,
    archive_uploads: Arc<Semaphore>,
    forwards: Semaphore,
    origin_joins: Semaphore,
    http_source: Option<&'static dyn http_cache::Source>,
    http_exports: Semaphore,
}

struct State {
    owners: Option<fill::Owners>,
    backbone_sources: Vec<String>,
    epoch: u64,
    hints: LruCache<(PathKey, Object, Part), Hint>,
    reads: LruCache<PathKey, ReadQuality>,
}

#[derive(Clone, PartialEq, Eq, Hash)]
struct PathKey {
    first: usize,
    downstream: Vec<String>,
    fill: bool,
}

impl PathKey {
    fn direct(first: usize) -> Self {
        Self {
            first,
            downstream: Vec::new(),
            fill: false,
        }
    }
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
            owners: None,
            backbone_sources: Vec::new(),
            epoch: 0,
            hints: LruCache::new(NonZeroUsize::new(1024).expect("positive OFC hint capacity")),
            reads: LruCache::new(NonZeroUsize::new(32).expect("positive OFC route capacity")),
        }
    }
}

impl RegionalCache {
    pub(crate) fn new(
        mesh: Arc<Mesh>,
        http_source: Option<&'static dyn http_cache::Source>,
    ) -> Self {
        Self {
            mesh,
            state: Mutex::default(),
            archive_uploads: Arc::new(Semaphore::new(1)),
            forwards: Semaphore::new(2),
            origin_joins: Semaphore::new(4),
            http_source,
            http_exports: Semaphore::new(4),
        }
    }

    fn state_at(&self, epoch: u64) -> std::sync::MutexGuard<'_, State> {
        let mut state = self.state.lock().expect("OFC cache peer lock poisoned");
        if state.epoch != epoch {
            *state = State {
                epoch,
                ..State::default()
            };
        }
        state
    }

    pub(crate) fn reconcile_directory(
        &self,
        epoch: u64,
        owners: Option<fill::Owners>,
        backbone_sources: Vec<String>,
    ) {
        self.mesh.topology(|topology| {
            if topology.epoch != epoch {
                return;
            }
            let mut state = self.state_at(epoch);
            if state.owners.as_ref().map(fill::Owners::revision)
                != owners.as_ref().map(fill::Owners::revision)
            {
                tracing::debug!(
                    enabled = owners.is_some(),
                    "OFC fill owner directory updated"
                );
            }
            state.owners = owners;
            state.backbone_sources = backbone_sources;
        });
    }

    pub(crate) async fn offer_archive(&self, archive: archive::Archive) {
        let connection = self
            .mesh
            .topology(|topology| {
                let state = self.state_at(topology.epoch);
                topology
                    .peers()
                    .map(|(_, peer)| peer)
                    .filter(|peer| !peer.backbone)
                    .min_by_key(|peer| {
                        state
                            .reads
                            .peek(&PathKey::direct(peer.connection.stable_id()))
                            .and_then(|quality| quality.first_byte)
                            .unwrap_or_else(|| peer.connection.rtt())
                    })
                    .map(|peer| peer.connection.clone())
            })
            .flatten();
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
        let Some(mut connections) = self.mesh.topology(|topology| {
            let state = self.state_at(topology.epoch);
            let node = self.mesh.node_id();
            let demand = &parts[..required.max(1).min(parts.len())];
            let mut candidates = state.candidates(topology, node, object, demand, now);
            candidates.extend(state.fill_candidate(topology, node, object, now));
            candidates
        }) else {
            return;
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
                Some(path) => route::encode(&self.mesh, path, &request, deadline),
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
        self.mesh.topology(|topology| {
            if !topology
                .connection(&path.node)
                .is_some_and(|peer| peer.connection.stable_id() == path.key.first)
            {
                return;
            }
            let mut state = self.state_at(topology.epoch);
            let quality = state
                .reads
                .get_or_insert_mut(path.key.clone(), ReadQuality::default);
            update_latency(&mut quality.first_response, observation.first_response);
            update_latency(&mut quality.first_byte, observation.first_byte);
            if request.object.kind == Kind::Data {
                quality.observe_tail(observation, now);
            }
            if (!observation.complete || path.owners.is_some()) && observation.first_byte.is_none()
            {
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
        });
    }
}

fn update_latency(latency: &mut Option<Duration>, sample: Option<Duration>) {
    if let Some(sample) = sample {
        *latency = Some(latency.map_or(sample, |previous| previous * 3 / 4 + sample / 4));
    }
}

impl State {
    fn candidates(
        &self,
        topology: &Topology,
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
        for (node, peer) in topology.peers() {
            let first = peer.connection.stable_id();
            let rtt = peer.connection.rtt();
            let edge = topology.graph.edge(origin, node, &peer.connection_id);
            let cost = edge.map_or(rtt, |edge| edge.cost().max(rtt));
            let mut add = |key: PathKey,
                           route: Option<Path>,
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
                let source_priority = if backbone || route.as_ref().is_some_and(Path::is_three_hop)
                {
                    if backbone
                        && self
                            .backbone_sources
                            .binary_search_by(|id| id.as_str().cmp(destination))
                            .is_ok()
                    {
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
                let key = PathKey::direct(first);
                add(
                    key.clone(),
                    None,
                    cost,
                    peer.backbone,
                    self.reads.peek(&key),
                );
            }
            if !topology.graph.two_hop || object.kind != Kind::Data {
                continue;
            }
            let Some(edge) = edge.filter(|edge| edge.backbone == peer.backbone) else {
                continue;
            };
            for (target, downstream) in topology.graph.adjacent(node) {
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
                let path = Path::new(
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
                    self.reads.peek(&key),
                );
            }
            for path in topology
                .graph
                .extended
                .iter()
                .filter(|path| path.links[0] == peer.connection_id)
            {
                let Ok(edges) = topology.graph.authorized_path(path) else {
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
                    self.reads.peek(&key),
                );
            }
        }
        candidates
    }
}

impl RegionalCache {
    pub(crate) async fn serve(&self, source: Arc<dyn Source>, incoming: Incoming) -> Result<()> {
        let Incoming {
            peer,
            connection,
            send,
            mut receive,
            prefix,
            deadline,
        } = incoming;
        let mut message = timeout_at(deadline, receive.read_to_end(MAX_REQUEST - 1)).await??;
        message.insert(0, prefix);
        let backbone = self.mesh.session_backbone(&peer, &connection)?;
        match serde_json::from_slice(&message)? {
            Message::HttpCache(request) => {
                ensure!(!backbone, "OFC HTTP cache is scoped to its network group");
                let permit = self.http_exports.try_acquire().ok();
                let source = permit.as_ref().and(self.http_source);
                http_cache::serve(request, source, send).await
            }
            Message::HttpInvalidate(request) => {
                ensure!(
                    !backbone,
                    "OFC HTTP invalidation is scoped to its network group"
                );
                let invalidation = request.http_invalidate;
                ensure!(
                    invalidation.remaining_hops < http_cache::INVALIDATION_HOPS
                        && invalidation.version != [0; 16],
                    "invalid HTTP cache invalidation"
                );
                let relay = self
                    .http_source
                    .and_then(|source| source.invalidate_http(&invalidation))
                    .context("HTTP cache invalidation is not authorized")?;
                if relay {
                    self.notify_http_write(invalidation, Some(&peer)).await;
                }
                let mut send = send;
                send.write_all(&[1]).await?;
                send.finish()?;
                Ok(())
            }
            Message::Routed(envelope) => {
                self.serve_route(&peer, &connection, source, send, &message, envelope)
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
                let authorized = self
                    .mesh
                    .topology(|topology| {
                        topology.connection(&peer).is_some_and(|known| {
                            known.connection.stable_id() == connection.stable_id()
                        }) && self
                            .state_at(topology.epoch)
                            .owners
                            .as_ref()
                            .is_some_and(|owners| owners.authorizes(self.mesh.node_id(), &fill))
                    })
                    .unwrap_or_default();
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
