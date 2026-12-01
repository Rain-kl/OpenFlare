use super::{ProxyService, RequestLogContext};
use crate::control::compute_probe::{classify_http_reply, PathObservationReport};
use crate::control::compute_routing::{RemotePath, RemoteRoute, PATH_KIND_EDGE_MESH};
use crate::{compute::Hop, mesh::Mesh};
use http::{Method, StatusCode};
use lru::LruCache;
use pingora::{proxy::Session, Error};
use rand::Rng;
use std::{
    collections::{HashMap, VecDeque},
    fmt,
    net::SocketAddr,
    num::NonZeroUsize,
    path::PathBuf,
    sync::{Arc, Mutex},
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

const MAX_PATHS: usize = 1024;
const MAX_FAILED_ADDRESSES: usize = 8;
const SAMPLE_TTL: Duration = Duration::from_secs(120);
const FAILURE_COOLDOWN: Duration = Duration::from_secs(10);
const CONNECT_BUDGET: Duration = Duration::from_secs(2);

type PathKey = (u64, u64, u8, u64, Arc<str>, Arc<str>);

#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) enum ComputeTargetAddr {
    Socket(SocketAddr),
    Unix(PathBuf),
    Mesh(Arc<Hop>),
}

impl fmt::Display for ComputeTargetAddr {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Socket(addr) => write!(f, "{addr}"),
            Self::Unix(path) => write!(f, "unix:{}", path.display()),
            Self::Mesh(hop) => write!(f, "{hop}"),
        }
    }
}

#[derive(Clone)]
pub(crate) struct PathQuality(Arc<Mutex<LruCache<PathKey, Health>>>);

impl Default for PathQuality {
    fn default() -> Self {
        Self(Arc::new(Mutex::new(LruCache::new(
            NonZeroUsize::new(MAX_PATHS).unwrap(),
        ))))
    }
}

#[derive(Default)]
struct Health {
    failed_at: Option<Instant>,
    probe_failed_at: Option<Instant>,
    failed_addresses: VecDeque<(ComputeTargetAddr, Instant)>,
    last_success: Option<(ComputeTargetAddr, Instant)>,
    latency: Option<Latency>,
    probe: Option<Latency>,
    last_probe: Option<Instant>,
    last_demand: Option<Instant>,
}

struct Latency {
    at: Instant,
    average: Duration,
    count: u8,
}

impl Latency {
    fn current(&self, now: Instant) -> bool {
        now.duration_since(self.at) < SAMPLE_TTL
    }

    fn update(previous: Option<&Self>, sample: Duration, now: Instant) -> Self {
        match previous.filter(|previous| previous.current(now)) {
            Some(previous) => Self {
                at: now,
                average: (previous.average * 3 + sample) / 4,
                count: previous.count.saturating_add(1),
            },
            None => Self {
                at: now,
                average: sample,
                count: 1,
            },
        }
    }
}

fn in_cooldown(at: Option<Instant>, now: Instant) -> bool {
    at.is_some_and(|at| now.duration_since(at) < FAILURE_COOLDOWN)
}

fn path_key(route: &RemoteRoute, path: &RemotePath) -> PathKey {
    (
        route.deployment_id,
        path.node_id,
        path.effective_priority(),
        path.relay_id,
        path.socket_path.clone(),
        path.url.clone(),
    )
}

impl PathQuality {
    pub(super) fn start(
        &self,
        route: Arc<RemoteRoute>,
        explore: bool,
        mesh: Option<&Mesh>,
    ) -> RemoteRequest {
        let now = Instant::now();
        struct ReadyCandidate {
            index: usize,
            priority: u8,
            call: Option<Duration>,
            probe: Option<Duration>,
            mesh_cost: Option<Duration>,
        }
        let mut ready: Vec<ReadyCandidate> = Vec::with_capacity(route.paths.len());
        let mut cooling = Vec::new();
        let mut busy = Vec::new();
        let mut mesh_addresses = HashMap::new();
        let mut samples = self.0.try_lock().ok();
        for (index, path) in route
            .paths
            .iter()
            .enumerate()
            .filter(|(_, path)| path.valid())
        {
            let priority = path.effective_priority();
            let mut mesh_cost = None;
            if path.path_kind() == PATH_KIND_EDGE_MESH {
                let Some(mesh) = mesh else { continue };
                let hops = crate::compute::paths(mesh, &path.mesh_peers);
                let Some(shortest) = hops.first() else {
                    continue;
                };
                mesh_cost = Some(shortest.cost);
                mesh_addresses.insert(
                    index,
                    hops.into_iter()
                        .map(|hop| ComputeTargetAddr::Mesh(Arc::new(hop)))
                        .collect(),
                );
            }
            let health = samples
                .as_mut()
                .map(|samples| samples.get_or_insert_mut(path_key(&route, path), Health::default));
            let health = health.map(|health| {
                health.last_demand = Some(now);
                &*health
            });
            if health.is_some_and(|health| {
                in_cooldown(health.failed_at, now)
                    || health
                        .probe_failed_at
                        .is_some_and(|at| now.duration_since(at) < SAMPLE_TTL)
            }) {
                cooling.push((priority, mesh_cost, index));
                continue;
            }
            if path.busy() {
                busy.push((priority, mesh_cost, index));
                continue;
            }
            let measured = |latency: Option<&Latency>| {
                latency
                    .filter(|latency| latency.count >= 3 && latency.current(now))
                    .map(|latency| latency.average)
            };
            ready.push(ReadyCandidate {
                index,
                priority,
                call: health.and_then(|health| measured(health.latency.as_ref())),
                probe: health.and_then(|health| measured(health.probe.as_ref())),
                mesh_cost,
            });
        }
        drop(samples);

        ready.sort_by_key(|candidate| (candidate.priority, candidate.mesh_cost, candidate.index));
        busy.sort_unstable();
        cooling.sort_unstable();

        if let Some(best_priority) = ready.first().map(|item| item.priority) {
            let tier_len = ready
                .iter()
                .take_while(|item| item.priority == best_priority)
                .count();
            if tier_len > 1 && ready[0].mesh_cost.is_none() {
                let tier = &ready[..tier_len];
                let preferred = if tier.iter().filter(|item| item.call.is_some()).count() >= 2
                    && tier.first().is_some_and(|item| item.call.is_some())
                {
                    preferred_path(tier.iter().map(|item| item.call))
                } else {
                    preferred_path(tier.iter().map(|item| item.probe))
                };
                if let Some(offset) = preferred {
                    ready[..=offset].rotate_right(1);
                }
                if explore && rand::random::<u8>() < 16 {
                    let offset = rand::thread_rng().gen_range(1..tier_len);
                    ready[..=offset].rotate_right(1);
                }
            }
        }

        let mut candidates: VecDeque<_> = ready.into_iter().map(|item| item.index).collect();
        let has_available_path = !candidates.is_empty();
        candidates.extend(busy.into_iter().map(|(_, _, index)| index));
        candidates.extend(cooling.into_iter().map(|(_, _, index)| index));
        RemoteRequest {
            route,
            candidates,
            has_available_path,
            addresses: VecDeque::new(),
            deferred_addresses: VecDeque::new(),
            mesh_addresses,
            active_path: None,
            attempt: None,
            deadline: now + CONNECT_BUDGET,
        }
    }

    pub(crate) fn reserve_probe(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        interval: Duration,
    ) -> bool {
        let Ok(mut samples) = self.0.try_lock() else {
            return false;
        };
        let Some(health) = samples.get_mut(&path_key(route, relay)) else {
            return false;
        };
        let now = Instant::now();
        if !health
            .last_demand
            .is_some_and(|demand| now.duration_since(demand) < SAMPLE_TTL)
            || health
                .last_probe
                .is_some_and(|last| now.duration_since(last) < interval)
        {
            return false;
        }
        health.last_probe = Some(now);
        true
    }

    pub(crate) fn observed_probe(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        observed: Option<Duration>,
    ) {
        let Ok(mut samples) = self.0.try_lock() else {
            return;
        };
        let Some(health) = samples.get_mut(&path_key(route, relay)) else {
            return;
        };
        let now = Instant::now();
        if let Some(elapsed) = observed {
            health.probe = Some(Latency::update(health.probe.as_ref(), elapsed, now));
            health.probe_failed_at = None;
            health.failed_at = None;
        } else {
            health.probe = None;
            health.probe_failed_at = Some(now);
        }
    }

    pub(super) fn order_addresses(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        addresses: &mut VecDeque<ComputeTargetAddr>,
    ) {
        let Ok(samples) = self.0.try_lock() else {
            return;
        };
        let now = Instant::now();
        if let Some(health) = samples.peek(&path_key(route, relay)) {
            addresses.make_contiguous().sort_by_key(|address| {
                let failed = health
                    .failed_addresses
                    .iter()
                    .any(|(failed, at)| failed == address && in_cooldown(Some(*at), now));
                let succeeded = health.last_success.as_ref().is_some_and(|(known, at)| {
                    known == address && now.duration_since(*at) < SAMPLE_TTL
                });
                (
                    failed,
                    relay.path_kind() != PATH_KIND_EDGE_MESH && !succeeded,
                )
            });
        }
    }

    pub(super) fn failed(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        address: Option<ComputeTargetAddr>,
        path_exhausted: bool,
    ) {
        let Ok(mut samples) = self.0.try_lock() else {
            return;
        };
        let health = samples.get_or_insert_mut(path_key(route, relay), Health::default);
        let now = Instant::now();
        if path_exhausted {
            health.failed_at = Some(now);
            health.latency = None;
            health.probe = None;
        }
        if let Some(address) = address {
            health
                .failed_addresses
                .retain(|(known, _)| known != &address);
            if health.failed_addresses.len() == MAX_FAILED_ADDRESSES {
                health.failed_addresses.pop_front();
            }
            health.failed_addresses.push_back((address, now));
        }
    }

    pub(super) fn completed(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        address: ComputeTargetAddr,
        latency: Option<Duration>,
    ) {
        let Ok(mut samples) = self.0.try_lock() else {
            return;
        };
        let health = samples.get_or_insert_mut(path_key(route, relay), Health::default);
        let now = Instant::now();
        health.failed_at = None;
        health.probe_failed_at = None;
        health.last_success = Some((address.clone(), now));
        health
            .failed_addresses
            .retain(|(known, _)| known != &address);
        if let Some(observed) = latency {
            health.latency = Some(Latency::update(health.latency.as_ref(), observed, now));
        }
    }
}

fn preferred_path(mut ready: impl Iterator<Item = Option<Duration>>) -> Option<usize> {
    let baseline = ready.next()??;
    let threshold = (baseline / 8).max(Duration::from_millis(10));
    ready
        .enumerate()
        .filter_map(|(offset, latency)| {
            let latency = latency?;
            (latency + threshold < baseline).then_some((offset + 1, latency))
        })
        .min_by_key(|(_, latency)| *latency)
        .map(|(offset, _)| offset)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn active_probes_select_faster_same_tier_and_strictly_prefer_higher_priority_tiers() {
        let expiry = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_secs()
            + 60;
        let relay = |id| {
            json!({
                "kind": "relay",
                "priority": 3,
                "relay_id": id,
                "url": format!("https://relay-{id}.example"),
                "relay_secret": "fixture",
                "grant": "call",
                "probe_grant": "probe",
                "expires_at": expiry
            })
        };
        let direct = |node| {
            json!({
                "kind": "direct",
                "priority": 2,
                "relay_id": 0,
                "url": format!("http://direct-{node}.example:8443"),
                "grant": "call",
                "probe_grant": "probe",
                "expires_at": expiry
            })
        };
        let local_unix = json!({
            "kind": "local_unix",
            "priority": 1,
            "relay_id": 0,
            "socket_path": "/run/openflare/compute-invoke.sock",
            "grant": "call",
            "probe_grant": "probe",
            "expires_at": expiry
        });

        let routes = crate::control::compute_routing::RemoteRoutes::default();
        let release: crate::control::compute_routing::ActiveRelease = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1}),
        )
        .unwrap();
        let route_json: RemoteRoute = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1,
            "replicas": [
                {"node_id": 3, "paths": [relay(1), relay(2)]},
                {"node_id": 4, "paths": [direct(4), relay(1)]}
            ]}),
        )
        .unwrap();
        routes.replace(vec![release.clone()], Some(vec![route_json]));
        let route = routes.get(1).unwrap().remote.unwrap();
        let quality = PathQuality::default();
        // Priority 2 direct (node 4) must win over Priority 3 relay even if relay probe is faster.
        assert_eq!(route.paths[1].path_kind(), "direct");
        for _ in 0..3 {
            quality.observed_probe(&route, &route.paths[0], Some(Duration::from_millis(5)));
            quality.observed_probe(&route, &route.paths[1], Some(Duration::from_millis(40)));
        }
        assert_eq!(
            quality.start(route.clone(), false, None).candidates.front(),
            Some(&1)
        );

        // Once direct enters cooldown, faster relay within priority 3 wins.
        quality.failed(&route, &route.paths[1], None, true);
        assert_eq!(
            quality.start(route.clone(), false, None).candidates.front(),
            Some(&0)
        );

        // When local_unix is also present, priority 1 local_unix strictly wins over both direct and relay.
        let unix_route: RemoteRoute = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 3, "release_sequence": 1,
            "replicas": [
                {"node_id": 5, "paths": [local_unix, direct(5), relay(1)]}
            ]}),
        )
        .unwrap();
        let release_unix: crate::control::compute_routing::ActiveRelease = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 3, "release_sequence": 1}),
        )
        .unwrap();
        routes.replace(vec![release_unix], Some(vec![unix_route]));
        let unix_active = routes.get(1).unwrap().remote.unwrap();
        assert_eq!(unix_active.paths[0].path_kind(), "local_unix");
        assert_eq!(
            quality
                .start(unix_active.clone(), false, None)
                .candidates
                .front(),
            Some(&0)
        );
        quality.failed(&unix_active, &unix_active.paths[0], None, true);
        assert_eq!(
            quality.start(unix_active, false, None).candidates.front(),
            Some(&1)
        );
    }
}

#[derive(Debug)]
pub(super) struct RemoteRequest {
    pub(super) route: Arc<RemoteRoute>,
    pub(super) candidates: VecDeque<usize>,
    pub(super) has_available_path: bool,
    pub(super) addresses: VecDeque<ComputeTargetAddr>,
    pub(super) deferred_addresses: VecDeque<(usize, VecDeque<ComputeTargetAddr>)>,
    pub(super) mesh_addresses: HashMap<usize, VecDeque<ComputeTargetAddr>>,
    pub(super) active_path: Option<usize>,
    pub(super) attempt: Option<Attempt>,
    deadline: Instant,
}

impl RemoteRequest {
    pub(super) fn path(&self) -> Option<&RemotePath> {
        self.active_path.map(|index| &self.route.paths[index])
    }

    pub(super) fn remaining(&self) -> Duration {
        self.deadline.saturating_duration_since(Instant::now())
    }

    pub(super) fn has_fallback(&self) -> bool {
        !self.remaining().is_zero()
            && ((!self.addresses.is_empty() && self.path().is_some_and(RemotePath::valid))
                || self
                    .candidates
                    .iter()
                    .any(|&index| self.route.paths[index].valid())
                || self
                    .deferred_addresses
                    .iter()
                    .any(|(index, _)| self.route.paths[*index].valid()))
    }

    pub(super) fn defer_address_fallback(&mut self) {
        if self.addresses.is_empty()
            || !self
                .candidates
                .iter()
                .any(|&index| self.route.paths[index].valid())
        {
            return;
        }
        if let Some(index) = self.active_path.take() {
            self.deferred_addresses
                .push_back((index, std::mem::take(&mut self.addresses)));
        }
    }
}

#[derive(Debug)]
pub(super) struct Attempt {
    pub(super) address: ComputeTargetAddr,
    pub(super) started: Instant,
    pub(super) connected: Option<Duration>,
    pub(super) reused: bool,
    pub(super) first_response: Option<(Duration, StatusCode)>,
    pub(super) probe_reply: Option<String>,
    pub(super) relay_error: Option<String>,
    pub(super) transport_error: bool,
}

impl Attempt {
    pub(super) fn new(address: ComputeTargetAddr) -> Self {
        Self {
            address,
            started: Instant::now(),
            connected: None,
            reused: false,
            first_response: None,
            probe_reply: None,
            relay_error: None,
            transport_error: false,
        }
    }
}

pub(super) fn latency_sample(method: &Method) -> bool {
    matches!(*method, Method::GET | Method::HEAD)
}

fn unix_now_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_or(0, |d| i64::try_from(d.as_secs()).unwrap_or(0))
}

impl ProxyService {
    pub(super) fn record_compute_connect_failure(&self, path: &RemotePath, detail: String) {
        if !report_transport(path) {
            return;
        }
        self.compute_observations.record(PathObservationReport {
            compute_node_id: path.node_id,
            path_kind: path.path_kind().to_owned(),
            relay_id: path.relay_id,
            source: "call".to_owned(),
            outcome: "unreachable".to_owned(),
            diagnostic_code: "connection_failed".to_owned(),
            rtt_ms: 0.0,
            http_code: 0,
            detail,
            observed_at_unix: unix_now_secs(),
        });
    }

    pub(super) fn observe_compute_call(
        &self,
        session: &Session,
        error: Option<&Error>,
        ctx: &RequestLogContext,
    ) {
        let Some(remote) = &ctx.remote_compute else {
            return;
        };
        let Some((path, attempt)) = remote.path().zip(remote.attempt.as_ref()) else {
            return;
        };
        let total = attempt.started.elapsed();
        if let Some((first, status)) = attempt.first_response {
            let status_u16 = status.as_u16();
            if error.is_none() && (status.is_success() || status.is_redirection()) {
                let sample = (latency_sample(&session.req_header().method)
                    && session.upstream_body_bytes_sent() == Some(0)
                    && total < SAMPLE_TTL)
                    .then_some(first);
                self.compute_paths
                    .completed(&remote.route, path, attempt.address.clone(), sample);
                if report_transport(path) {
                    self.compute_observations.record(PathObservationReport {
                        compute_node_id: path.node_id,
                        path_kind: path.path_kind().to_owned(),
                        relay_id: path.relay_id,
                        source: "call".to_owned(),
                        outcome: "connected".to_owned(),
                        diagnostic_code: String::new(),
                        rtt_ms: first.as_secs_f64() * 1000.0,
                        http_code: status_u16,
                        detail: String::new(),
                        observed_at_unix: unix_now_secs(),
                    });
                }
            } else if status == StatusCode::BAD_GATEWAY
                || status == StatusCode::GATEWAY_TIMEOUT
                || (status == StatusCode::SERVICE_UNAVAILABLE
                    && (attempt.relay_error.is_some()
                        || attempt.probe_reply.as_deref() == Some("not-ready")))
            {
                let (outcome, diag, detail) = classify_http_reply(
                    status_u16,
                    attempt.probe_reply.as_deref(),
                    attempt.relay_error.as_deref(),
                );
                self.compute_paths
                    .failed(&remote.route, path, Some(attempt.address.clone()), true);
                if report_transport(path) {
                    self.compute_observations.record(PathObservationReport {
                        compute_node_id: path.node_id,
                        path_kind: path.path_kind().to_owned(),
                        relay_id: path.relay_id,
                        source: "call".to_owned(),
                        outcome: outcome.to_owned(),
                        diagnostic_code: diag.to_owned(),
                        rtt_ms: 0.0,
                        http_code: status_u16,
                        detail,
                        observed_at_unix: unix_now_secs(),
                    });
                }
            }
        } else if attempt.transport_error {
            // This only affects future calls. Pingora must never replay this invocation.
            self.compute_paths
                .failed(&remote.route, path, Some(attempt.address.clone()), true);
            if report_transport(path) {
                self.compute_observations.record(PathObservationReport {
                    compute_node_id: path.node_id,
                    path_kind: path.path_kind().to_owned(),
                    relay_id: path.relay_id,
                    source: "call".to_owned(),
                    outcome: "unreachable".to_owned(),
                    diagnostic_code: "connection_failed".to_owned(),
                    rtt_ms: 0.0,
                    http_code: 0,
                    detail: error.map_or_else(String::new, ToString::to_string),
                    observed_at_unix: unix_now_secs(),
                });
            }
        }
        tracing::debug!(
            deployment = remote.route.deployment_id,
            node = path.node_id,
            path_kind = path.path_kind(),
            relay = path.relay_id,
            address = %attempt.address,
            connect_ms = ?attempt.connected.map(|elapsed| elapsed.as_millis()),
            reused = attempt.reused,
            first_response_ms = ?attempt.first_response.map(|(elapsed, _)| elapsed.as_millis()),
            status = ?attempt.first_response.map(|(_, status)| status.as_u16()),
            complete_ms = total.as_millis(),
            response_bytes = session.upstream_body_bytes_received(),
            transport_error = attempt.transport_error,
            "observed remote compute invocation"
        );
    }
}

fn report_transport(path: &RemotePath) -> bool {
    // OFC links and the final Unix hop already have their own topology observations.
    path.node_id != 0 && path.path_kind() != PATH_KIND_EDGE_MESH
}
